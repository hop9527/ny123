package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/tunnel"
	"google.golang.org/protobuf/proto"
)

type framedDatagram struct {
	net.Conn
	readMu, writeMu         sync.Mutex
	readHeader, writeHeader [4]byte
	writev                  net.Buffers
}

func (c *framedDatagram) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if _, err := io.ReadFull(c.Conn, c.readHeader[:]); err != nil {
		return 0, err
	}
	n := binary.BigEndian.Uint32(c.readHeader[:])
	if n > maxDatagram || int(n) > len(p) {
		return 0, errors.New("invalid datagram length")
	}
	return io.ReadFull(c.Conn, p[:n])
}
func (c *framedDatagram) plainTCPWriter() (*net.TCPConn, bool) {
	writer := c.Conn
	// The handshake reader buffers reads only; its writes go directly to Conn.
	if b, ok := writer.(*bufferedConn); ok {
		writer = b.Conn
	}
	tcp, ok := writer.(*net.TCPConn)
	return tcp, ok
}

func (c *framedDatagram) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if len(p) > maxDatagram {
		return 0, errors.New("datagram too large")
	}
	binary.BigEndian.PutUint32(c.writeHeader[:], uint32(len(p)))
	if tcp, ok := c.plainTCPWriter(); ok {
		if c.writev == nil {
			c.writev = make(net.Buffers, 2)
		}
		parts := c.writev
		parts[0], parts[1] = c.writeHeader[:], p
		n, err := c.writev.WriteTo(tcp)
		// WriteTo consumes the vector, including on partial writes.
		parts[1] = nil
		c.writev = parts
		if err == nil && n != int64(len(c.writeHeader)+len(p)) {
			err = io.ErrShortWrite
		}
		return max(0, int(n)-len(c.writeHeader)), err
	}
	n, err := c.Conn.Write(c.writeHeader[:])
	if err != nil {
		return 0, err
	}
	if n != len(c.writeHeader) {
		return 0, io.ErrShortWrite
	}
	if len(p) == 0 {
		return 0, nil
	}
	n, err = c.Conn.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	return n, err
}
func dialDatagramTunnel(dialCtx, lifetime context.Context, r *pb.Rule, target string, h2 *h2Transport, queued *atomic.Int64) (net.Conn, error) {
	r = proto.Clone(r).(*pb.Rule)
	r.Protocol = "udp"
	if tunnel.H3(r.TunnelProtocol) {
		if h2 == nil {
			return nil, errors.New("HTTP/3 transport unavailable")
		}
		return h2.h3.Dial(dialCtx, lifetime, r, target, true, queued)
	}
	if tunnel.UDP(r.TunnelProtocol) {
		if tunnel.Random(r.TunnelProtocol) || r.Mux.GetEnabled() {
			if h2 == nil {
				return nil, errors.New("UDP transport unavailable")
			}
			return h2.randomUDP.Dial(dialCtx, lifetime, r, target, queued)
		}
		if h2 != nil {
			return dialNativeDatagram(dialCtx, lifetime, r, target, queued, h2.h3.brutalBudget)
		}
		return dialNativeDatagram(dialCtx, lifetime, r, target, queued)
	}
	if tunnel.H2(r.TunnelProtocol) {
		if h2 == nil {
			return nil, errors.New("HTTP/2 transport unavailable")
		}
		c, err := h2.Dial(dialCtx, lifetime, r, target)
		if err != nil {
			return nil, err
		}
		return &framedDatagram{Conn: c}, nil
	}
	if r.Mux.GetEnabled() && h2 != nil {
		return h2.rawMux.Dial(dialCtx, lifetime, r, target, true)
	}
	return dialRawDatagramTunnel(dialCtx, r, target)
}
