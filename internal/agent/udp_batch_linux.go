//go:build linux

package agent

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// A connected UDP reader keeps room for one maximum-size datagram after every
// datagram it has already read, so a batch never truncates a datagram.
const udpRecvBatchRoom = 16 << 10

func connectedUDP(c net.Conn) (*net.UDPConn, syscall.RawConn, bool) {
	udp, ok := c.(*net.UDPConn)
	if !ok || udp.RemoteAddr() == nil {
		return nil, nil, false
	}
	raw, err := udp.SyscallConn()
	if err != nil {
		return nil, nil, false
	}
	return udp, raw, true
}

// datagramBatchReaderFor returns a batch reader for frame streams and connected
// UDP sockets, or nil when the source must be read one datagram at a time.
func datagramBatchReaderFor(src net.Conn) datagramBatchReader {
	if frame, ok := src.(*framedDatagram); ok {
		return newFrameBatchReader(frame.Conn)
	}
	if _, raw, ok := connectedUDP(src); ok {
		return newUDPRecvBatch(raw)
	}
	return nil
}

// datagramBatchWriterFor returns a batch writer for plain TCP frame streams and
// connected UDP sockets, or nil when the destination needs its own Write.
// TLS, AEAD and padded streams keep their per-datagram records.
func datagramBatchWriterFor(dst net.Conn) datagramBatchWriter {
	if frame, ok := dst.(*framedDatagram); ok {
		tcp, ok := frame.plainTCPWriter()
		if !ok {
			return nil
		}
		raw, err := tcp.SyscallConn()
		if err != nil {
			return nil
		}
		return newFramedBatchWriter(frame, tcp, raw)
	}
	if udp, raw, ok := connectedUDP(dst); ok {
		return newUDPSendBatch(udp, raw)
	}
	return nil
}

// udpRecvBatch drains a connected UDP socket with one non-blocking read per
// datagram inside a single poller wakeup.
type udpRecvBatch struct {
	raw syscall.RawConn
	buf []byte
	out [][]byte
	err error
}

func newUDPRecvBatch(raw syscall.RawConn) *udpRecvBatch {
	return &udpRecvBatch{raw: raw, buf: make([]byte, maxDatagram+udpRecvBatchRoom), out: make([][]byte, 0, datagramBatchSize)}
}

func (b *udpRecvBatch) readBatch() ([][]byte, error) {
	if b.err != nil {
		return nil, b.err
	}
	b.out = b.out[:0]
	var failed error
	err := b.raw.Read(func(fd uintptr) bool {
		off := 0
		for len(b.out) < cap(b.out) && len(b.buf)-off >= maxDatagram {
			n, err := unix.Read(int(fd), b.buf[off:])
			if err == unix.EINTR {
				continue
			}
			if err != nil {
				if err != unix.EAGAIN {
					failed = err
				}
				break
			}
			b.out = append(b.out, b.buf[off:off+n:off+n])
			off += n
		}
		// Wait for readiness only when nothing arrived.
		return len(b.out) > 0 || failed != nil
	})
	if err == nil && failed != nil {
		err = os.NewSyscallError("read", failed)
	}
	if err != nil {
		if len(b.out) == 0 {
			return nil, err
		}
		// Deliver what arrived before the error, then report it.
		b.err = err
	}
	return b.out, nil
}

func sendMmsg(fd uintptr, hdrs []unix.Mmsghdr, flags int) (int, syscall.Errno) {
	for {
		n, _, errno := syscall.Syscall6(unix.SYS_SENDMMSG, fd, uintptr(unsafe.Pointer(&hdrs[0])), uintptr(len(hdrs)), uintptr(flags), 0, 0)
		if errno != unix.EINTR {
			return int(n), errno
		}
	}
}

func sendMsg(fd uintptr, msg *unix.Msghdr, flags int) (int, syscall.Errno) {
	for {
		n, _, errno := syscall.Syscall(unix.SYS_SENDMSG, fd, uintptr(unsafe.Pointer(msg)), uintptr(flags))
		if errno != unix.EINTR {
			return int(n), errno
		}
	}
}

type mmsgBatch struct {
	hdrs []unix.Mmsghdr
	iovs []unix.Iovec
}

func newMmsgBatch() mmsgBatch {
	b := mmsgBatch{hdrs: make([]unix.Mmsghdr, datagramBatchSize), iovs: make([]unix.Iovec, datagramBatchSize)}
	for i := range b.hdrs {
		b.hdrs[i].Hdr.Iov = &b.iovs[i]
		b.hdrs[i].Hdr.SetIovlen(1)
	}
	return b
}

// load points the message vectors at datagrams and returns how many it set.
func (b *mmsgBatch) load(datagrams [][]byte) int {
	k := min(len(datagrams), len(b.hdrs))
	for i, p := range datagrams[:k] {
		b.iovs[i] = unix.Iovec{}
		if len(p) > 0 {
			b.iovs[i].Base = &p[0]
			b.iovs[i].SetLen(len(p))
		}
		b.hdrs[i].Len = 0
	}
	return k
}

// unload drops references to caller buffers.
func (b *mmsgBatch) unload(k int) {
	for i := range k {
		b.iovs[i] = unix.Iovec{}
	}
}

// udpSendBatch writes to a connected UDP socket with non-blocking sendmmsg.
// When the socket buffer is full, the next datagram takes the bounded write
// path, then batching resumes.
type udpSendBatch struct {
	conn net.Conn
	raw  syscall.RawConn
	mmsgBatch
}

func newUDPSendBatch(conn net.Conn, raw syscall.RawConn) *udpSendBatch {
	return &udpSendBatch{conn: conn, raw: raw, mmsgBatch: newMmsgBatch()}
}

func (w *udpSendBatch) writeBatch(datagrams [][]byte, progress *atomic.Bool) (int, int, error) {
	complete := 0
	// Arm the write deadline at most once for the whole batch: on a host
	// without a fast clock source every time.Now() traps to the hypervisor,
	// and a batch can take the fallback path for several datagrams in a row.
	deadlineSet := false
	defer func() {
		if deadlineSet {
			_ = w.conn.SetWriteDeadline(time.Time{})
		}
	}()
	for complete < len(datagrams) {
		k := w.load(datagrams[complete:])
		var n int
		var errno syscall.Errno
		err := w.raw.Control(func(fd uintptr) {
			n, errno = sendMmsg(fd, w.hdrs[:k], unix.MSG_DONTWAIT)
		})
		w.unload(k)
		if err != nil {
			return complete, 0, err
		}
		switch {
		case errno == 0 && n > 0:
			complete += n
			markProgress(progress)
		case errno == 0 || errno == unix.EAGAIN:
			// Nothing was accepted. Wait for space with the usual bound.
			if !deadlineSet {
				_ = w.conn.SetWriteDeadline(time.Now().Add(time.Second))
				deadlineSet = true
			}
			p := datagrams[complete]
			written, err := w.conn.Write(p)
			if err == nil && written != len(p) {
				err = io.ErrShortWrite
			}
			if err != nil {
				return complete, 0, err
			}
			complete++
			markProgress(progress)
		default:
			return complete, 0, os.NewSyscallError("sendmmsg", errno)
		}
	}
	return complete, 0, nil
}

// udpReplyBatch sends datagrams from a shared, unconnected UDP socket to one
// address. Like WriteToUDPAddrPort, it waits for buffer space without a
// deadline.
type udpReplyBatch struct {
	raw     syscall.RawConn
	name    unix.RawSockaddrInet6 // large enough for either family
	namelen uint32
	mmsgBatch
}

// udpReplyBatchWriter returns nil when the address needs the generic path,
// such as a scoped IPv6 address or a family the socket cannot reach.
func udpReplyBatchWriter(conn *net.UDPConn, dst netip.AddrPort) datagramBatchWriter {
	if conn == nil || !dst.IsValid() || dst.Addr().Zone() != "" {
		return nil
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil
	}
	var family int
	var familyErr error
	if err := raw.Control(func(fd uintptr) {
		family, familyErr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_DOMAIN)
	}); err != nil || familyErr != nil {
		return nil
	}
	w := &udpReplyBatch{raw: raw, mmsgBatch: newMmsgBatch()}
	addr := dst.Addr()
	switch {
	case family == unix.AF_INET && addr.Unmap().Is4():
		sa := (*unix.RawSockaddrInet4)(unsafe.Pointer(&w.name))
		sa.Family = unix.AF_INET
		binary.BigEndian.PutUint16((*[2]byte)(unsafe.Pointer(&sa.Port))[:], dst.Port())
		sa.Addr = addr.Unmap().As4()
		w.namelen = unix.SizeofSockaddrInet4
	case family == unix.AF_INET6:
		w.name.Family = unix.AF_INET6
		binary.BigEndian.PutUint16((*[2]byte)(unsafe.Pointer(&w.name.Port))[:], dst.Port())
		w.name.Addr = addr.As16() // IPv4 destinations use the mapped form.
		w.namelen = unix.SizeofSockaddrInet6
	default:
		return nil
	}
	for i := range w.hdrs {
		w.hdrs[i].Hdr.Name = (*byte)(unsafe.Pointer(&w.name))
		w.hdrs[i].Hdr.Namelen = w.namelen
	}
	return w
}

func (w *udpReplyBatch) writeBatch(datagrams [][]byte, progress *atomic.Bool) (int, int, error) {
	complete := 0
	for complete < len(datagrams) {
		k := w.load(datagrams[complete:])
		var n int
		var errno syscall.Errno
		err := w.raw.Write(func(fd uintptr) bool {
			n, errno = sendMmsg(fd, w.hdrs[:k], unix.MSG_DONTWAIT)
			return errno != unix.EAGAIN
		})
		w.unload(k)
		if err != nil {
			return complete, 0, err
		}
		if errno != 0 {
			return complete, 0, os.NewSyscallError("sendmmsg", errno)
		}
		if n == 0 {
			return complete, 0, io.ErrShortWrite
		}
		complete += n
		markProgress(progress)
	}
	return complete, 0, nil
}

// framedBatchWriter writes length-prefixed frames to a plain TCP stream with
// one non-blocking sendmsg per batch. If the socket accepts only part of the
// batch, the rest is written under a one-second deadline that is renewed only
// while whole frames keep completing.
type framedBatchWriter struct {
	frame   *framedDatagram
	stream  net.Conn
	raw     syscall.RawConn
	headers [][4]byte
	iovs    []unix.Iovec
	msg     unix.Msghdr
}

func newFramedBatchWriter(frame *framedDatagram, stream net.Conn, raw syscall.RawConn) *framedBatchWriter {
	return &framedBatchWriter{frame: frame, stream: stream, raw: raw, headers: make([][4]byte, datagramBatchSize), iovs: make([]unix.Iovec, 2*datagramBatchSize)}
}

func (w *framedBatchWriter) writeBatch(datagrams [][]byte, progress *atomic.Bool) (int, int, error) {
	complete := 0
	for complete < len(datagrams) {
		k := min(len(datagrams)-complete, len(w.headers))
		done, partial, err := w.write(datagrams[complete:complete+k], progress)
		complete += done
		if err != nil {
			return complete, partial, err
		}
	}
	return complete, 0, nil
}

func (w *framedBatchWriter) write(datagrams [][]byte, progress *atomic.Bool) (int, int, error) {
	for _, p := range datagrams {
		if len(p) > maxDatagram {
			return 0, 0, errors.New("datagram too large")
		}
	}
	w.frame.writeMu.Lock()
	defer w.frame.writeMu.Unlock()
	total := 0
	for i, p := range datagrams {
		binary.BigEndian.PutUint32(w.headers[i][:], uint32(len(p)))
		w.iovs[2*i] = unix.Iovec{Base: &w.headers[i][0]}
		w.iovs[2*i].SetLen(4)
		w.iovs[2*i+1] = unix.Iovec{}
		if len(p) > 0 {
			w.iovs[2*i+1].Base = &p[0]
			w.iovs[2*i+1].SetLen(len(p))
		}
		total += 4 + len(p)
	}
	w.msg.Iov = &w.iovs[0]
	w.msg.SetIovlen(2 * len(datagrams))
	var sent int
	var errno syscall.Errno
	err := w.raw.Control(func(fd uintptr) {
		sent, errno = sendMsg(fd, &w.msg, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
	})
	clear(w.iovs[:2*len(datagrams)])
	w.msg.Iov = nil
	if err != nil {
		return 0, 0, err
	}
	if errno != 0 && errno != unix.EAGAIN {
		return 0, 0, os.NewSyscallError("sendmsg", errno)
	}
	accepted := 0
	if errno == 0 {
		accepted = sent
	}
	if accepted == total {
		markProgress(progress)
		return len(datagrams), 0, nil
	}
	return w.finish(datagrams, accepted, progress)
}

// finish writes the unsent tail, which may start inside a frame header.
func (w *framedBatchWriter) finish(datagrams [][]byte, accepted int, progress *atomic.Bool) (int, int, error) {
	tail := make(net.Buffers, 0, 2*len(datagrams))
	skip := accepted
	for i, p := range datagrams {
		header := w.headers[i][:]
		if skip >= 4+len(p) {
			skip -= 4 + len(p)
			continue
		}
		if skip < 4 {
			tail = append(tail, header[skip:])
			if len(p) > 0 {
				tail = append(tail, p)
			}
		} else {
			tail = append(tail, p[skip-4:])
		}
		skip = 0
	}
	defer w.stream.SetWriteDeadline(time.Time{})
	if done, _ := frameProgress(datagrams, accepted); done > 0 {
		markProgress(progress)
	}
	for {
		before, _ := frameProgress(datagrams, accepted)
		_ = w.stream.SetWriteDeadline(time.Now().Add(time.Second))
		n, err := tail.WriteTo(w.stream)
		accepted += int(n)
		complete, partial := frameProgress(datagrams, accepted)
		if complete > before {
			markProgress(progress)
		}
		if err == nil {
			return complete, partial, nil
		}
		var timeout interface{ Timeout() bool }
		if !errors.As(err, &timeout) || !timeout.Timeout() || complete == before {
			return complete, partial, err
		}
		// At least one more frame completed within the deadline; keep going.
	}
}
