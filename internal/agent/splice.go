package agent

import (
	"io"
	"net"
	"sync/atomic"
)

// Each send consumes exactly n bytes or returns an error. write reports how
// many bytes reached the destination, including when a partial write fails.
type sendStreamChunk func(n int, write func(int) (int, error)) error

// copyTunnelStream relays a tunnelled TCP stream from src to dst and adds
// what it writes to forwarded. The optional activity value is set whenever
// bytes move, so the caller's periodic authorization check can tell an idle
// connection from a busy one without reading the clock itself.
func copyTunnelStream(dst, src net.Conn, forwarded *atomic.Int64, activity ...*atomic.Int64) error {
	var mark *atomic.Int64
	if len(activity) > 0 {
		mark = activity[0]
	}
	handled, err := spliceStream(dst, src, func(n int, write func(int) (int, error)) error {
		written, err := write(n)
		if written > 0 {
			forwarded.Add(int64(written))
			if mark != nil {
				mark.Store(wallSeconds())
			}
		}
		if err == nil && written != n {
			return io.ErrShortWrite
		}
		return err
	})
	if handled {
		return err
	}
	holder := buffers.Get().(*[]byte)
	defer buffers.Put(holder)
	// The standard library may also splice a pair of TCP sockets, outside
	// our pipe budget. Use buffered I/O after this path has declined.
	_, err = io.CopyBuffer(countingWriter{dst, forwarded}, struct{ io.Reader }{src}, *holder)
	return err
}
