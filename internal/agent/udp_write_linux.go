//go:build linux

package agent

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Only the per-association relay goroutine writes to this connected socket.
func socketDatagramWriter(dst net.Conn) func([]byte) (int, error) {
	if frame, ok := dst.(*framedDatagram); ok {
		if tcp, ok := frame.plainTCPWriter(); ok {
			if raw, err := tcp.SyscallConn(); err == nil {
				return immediateFramedTCPWriter(frame, tcp, raw)
			}
		}
		return nil
	}
	udp, ok := dst.(*net.UDPConn)
	if !ok || udp.RemoteAddr() == nil {
		return nil
	}
	raw, err := udp.SyscallConn()
	if err != nil {
		return nil
	}
	return immediateUDPWriter(udp, raw)
}

func immediateUDPWriter(dst net.Conn, raw syscall.RawConn) func([]byte) (int, error) {
	// Allocate the RawConn callback once per association. Control pins the
	// descriptor against close/reuse; MSG_DONTWAIT prevents a blocking send.
	var packet []byte
	var sendErr error
	send := func(fd uintptr) {
		sendErr = unix.Sendto(int(fd), packet, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL, nil)
	}
	return func(p []byte) (int, error) {
		packet = p
		err := raw.Control(send)
		packet = nil
		if err != nil {
			return 0, err
		}
		switch sendErr {
		case nil:
			return len(p), nil // Datagram sends are atomic, including empty packets.
		case unix.EAGAIN, unix.EINTR:
			// No payload was accepted. Wait on Go's poller with the normal deadline.
			return writeDatagramWithDeadline(dst, p)
		default:
			return 0, sendErr
		}
	}
}

// The two slices remain valid throughout the send and any partial continuation;
// relayDatagrams has one writer per direction and the frame lock also serializes
// regular framedDatagram.Write callers on this stream.
func immediateFramedTCPWriter(frame *framedDatagram, stream net.Conn, raw syscall.RawConn) func([]byte) (int, error) {
	var parts [2][]byte
	var sent int
	var sendErr error
	send := func(fd uintptr) {
		sent, sendErr = unix.SendmsgBuffers(int(fd), parts[:], nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
	}
	return func(p []byte) (int, error) {
		if len(p) > maxDatagram {
			return 0, errors.New("datagram too large")
		}
		frame.writeMu.Lock()
		defer frame.writeMu.Unlock()
		binary.BigEndian.PutUint32(frame.writeHeader[:], uint32(len(p)))
		parts[0], parts[1] = frame.writeHeader[:], p
		err := raw.Control(send)
		parts[1] = nil
		if err != nil {
			return 0, err
		}
		if sendErr != nil && sendErr != unix.EAGAIN && sendErr != unix.EINTR {
			return 0, sendErr
		}
		accepted := max(0, sent)
		if accepted == 4+len(p) {
			return len(p), nil
		}
		return finishPartialFrame(stream, frame.writeHeader[:], p, accepted)
	}
}

// The send may have stopped anywhere, even inside the four-byte length header.
// Write only its unsent tail under a single deadline for the entire frame.
func finishPartialFrame(stream net.Conn, header, p []byte, accepted int) (int, error) {
	var tail net.Buffers
	if accepted < len(header) {
		tail = net.Buffers{header[accepted:], p}
	} else {
		tail = net.Buffers{p[accepted-len(header):]}
	}
	_ = stream.SetWriteDeadline(time.Now().Add(time.Second))
	n, err := tail.WriteTo(stream)
	_ = stream.SetWriteDeadline(time.Time{})
	if err == nil && accepted+int(n) != len(header)+len(p) {
		err = io.ErrShortWrite
	}
	return max(0, accepted+int(n)-len(header)), err
}
