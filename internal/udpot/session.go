package udpot

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// session relays one authenticated TCP stream to one UDP target. Both
// directions share an activity stamp: a flow that only uploads must still keep
// the socket alive, and an idle session must end.
type session struct {
	stream net.Conn
	peer   *Conn
	target *net.UDPConn
	idle   time.Duration
	last   atomic.Int64
	once   sync.Once
}

func newSession(stream net.Conn, target *net.UDPConn, idle time.Duration) *session {
	s := &session{stream: stream, peer: NewConn(stream), target: target, idle: idle}
	s.touch()
	return s
}

func (s *session) touch() { s.last.Store(time.Now().UnixNano()) }

func (s *session) idleFor() time.Duration {
	return time.Since(time.Unix(0, s.last.Load()))
}

// expired reports whether a read timeout means the whole session went quiet,
// rather than only the direction that timed out.
func (s *session) expired() bool { return s.idleFor() >= s.idle }

func (s *session) close() {
	s.once.Do(func() {
		_ = s.stream.Close()
		_ = s.target.Close()
	})
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// run blocks until either direction ends.
func (s *session) run() {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		s.pumpUpload()
		s.close()
	}()
	go func() {
		defer wg.Done()
		s.pumpDownload()
		s.close()
	}()
	wg.Wait()
	s.close()
}

// pumpUpload moves datagrams the client sent toward the target.
func (s *session) pumpUpload() {
	buf := make([]byte, MaxDatagram)
	for {
		_ = s.stream.SetReadDeadline(time.Now().Add(s.idle))
		n, err := s.peer.Read(buf)
		if err != nil {
			if isTimeout(err) && !s.expired() {
				continue
			}
			return
		}
		s.touch()
		if _, err = s.target.Write(buf[:n]); err != nil {
			return
		}
	}
}

// pumpDownload moves datagrams the target sent back toward the client.
func (s *session) pumpDownload() {
	buf := make([]byte, MaxDatagram)
	for {
		_ = s.target.SetReadDeadline(time.Now().Add(s.idle))
		n, err := s.target.Read(buf)
		if err != nil {
			if isTimeout(err) && !s.expired() {
				continue
			}
			return
		}
		s.touch()
		if _, err = s.peer.Write(buf[:n]); err != nil {
			return
		}
	}
}
