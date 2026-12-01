package agent

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
)

// Datagram relays move one datagram per system call unless both sides of a
// direction support batches. Batches never reorder datagrams. Callers authorize
// and account for each batch before writing it.
const (
	// Maximum datagrams moved per batch in either direction.
	datagramBatchSize = 64
	// A frame reader holds one maximum-size frame, or a backlog of smaller ones.
	frameBatchBufferSize = 4 + maxDatagram
)

var errInvalidDatagramLength = errors.New("invalid datagram length")

// datagramBatchReader returns at least one datagram per call. The returned
// slices remain valid only until the next call.
type datagramBatchReader interface {
	readBatch() ([][]byte, error)
}

// datagramBatchWriter writes datagrams in order and reports how many reached
// the destination completely. After an error, partial is the number of payload
// bytes of the next datagram that were written. Whenever a datagram completes
// it sets progress, when not nil, so a long batch keeps its association active.
type datagramBatchWriter interface {
	writeBatch(datagrams [][]byte, progress *atomic.Bool) (complete, partial int, err error)
}

func markProgress(progress *atomic.Bool) {
	if progress != nil && !progress.Load() {
		progress.Store(true)
	}
}

// datagramStream returns the connection that carries a relay's datagrams,
// without the billing wrapper the ingress adds.
func datagramStream(c net.Conn) net.Conn {
	if billed, ok := c.(*billedConn); ok {
		return billed.Conn
	}
	return c
}

// singleDatagramReader keeps the generic one-datagram-per-Read contract.
type singleDatagramReader struct {
	conn net.Conn
	buf  []byte
	one  [1][]byte
}

func newSingleDatagramReader(conn net.Conn) *singleDatagramReader {
	return &singleDatagramReader{conn: conn, buf: make([]byte, maxDatagram)}
}

func (r *singleDatagramReader) readBatch() ([][]byte, error) {
	n, err := r.conn.Read(r.buf)
	if err != nil {
		return nil, err
	}
	r.one[0] = r.buf[:n]
	return r.one[:], nil
}

// datagramReader batches reads from frame streams and, on Linux, connected UDP
// sockets. Other connections keep one datagram per Read.
func datagramReader(src net.Conn) datagramBatchReader {
	if r := datagramBatchReaderFor(datagramStream(src)); r != nil {
		return r
	}
	return newSingleDatagramReader(src)
}

// singleDatagramWriter applies a per-datagram write function to each datagram.
type singleDatagramWriter func([]byte) (int, error)

func (w singleDatagramWriter) writeBatch(datagrams [][]byte, progress *atomic.Bool) (int, int, error) {
	for i, p := range datagrams {
		n, err := w(p)
		if err == nil && n != len(p) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return i, max(0, min(n, len(p))), err
		}
		markProgress(progress)
	}
	return len(datagrams), 0, nil
}

// replyWriter sends datagrams from an unconnected UDP socket to one address.
// Linux batches them; other platforms send one datagram per call.
func replyWriter(conn *net.UDPConn, dst netip.AddrPort) datagramBatchWriter {
	if w := udpReplyBatchWriter(conn, dst); w != nil {
		return w
	}
	return singleDatagramWriter(func(p []byte) (int, error) { return conn.WriteToUDPAddrPort(p, dst) })
}

// frameBatchReader parses length-prefixed datagram frames from a byte stream.
// It reads as much as the stream has available and returns every complete
// frame, so a backlog costs one read per buffer instead of two per frame. The
// stream must have no other reader.
type frameBatchReader struct {
	src        io.Reader
	buf        []byte
	start, end int
	frames     [][]byte
	err        error
}

func newFrameBatchReader(src io.Reader) *frameBatchReader {
	return &frameBatchReader{src: src, buf: make([]byte, frameBatchBufferSize), frames: make([][]byte, 0, datagramBatchSize)}
}

func (r *frameBatchReader) readBatch() ([][]byte, error) {
	r.frames = r.frames[:0]
	for {
		for len(r.frames) < cap(r.frames) && r.end-r.start >= 4 {
			n := int(binary.BigEndian.Uint32(r.buf[r.start:]))
			if n > maxDatagram {
				return nil, errInvalidDatagramLength
			}
			if r.end-r.start-4 < n {
				break
			}
			r.frames = append(r.frames, r.buf[r.start+4:r.start+4+n:r.start+4+n])
			r.start += 4 + n
		}
		if len(r.frames) > 0 {
			return r.frames, nil
		}
		if r.err != nil {
			// A stream ending inside a frame is truncated, as with io.ReadFull.
			if r.err == io.EOF && r.end > r.start {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, r.err
		}
		// Keep the partial frame and make room for the rest of it.
		if r.start > 0 {
			r.end = copy(r.buf, r.buf[r.start:r.end])
			r.start = 0
		}
		for empty := 0; ; empty++ {
			n, err := r.src.Read(r.buf[r.end:])
			r.end += n
			if err != nil {
				r.err = err
				break
			}
			if n > 0 {
				break
			}
			// Tolerate occasional empty reads like bufio does.
			if empty == 99 {
				r.err = io.ErrNoProgress
				break
			}
		}
	}
}

// frameProgress converts the stream bytes accepted for a batch of frames into
// complete datagrams and the payload bytes of the next one.
func frameProgress(datagrams [][]byte, accepted int) (complete, partial int) {
	for i, p := range datagrams {
		size := 4 + len(p)
		if accepted < size {
			return i, max(0, accepted-4)
		}
		accepted -= size
	}
	return len(datagrams), 0
}
