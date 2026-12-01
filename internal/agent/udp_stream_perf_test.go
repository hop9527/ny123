package agent

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func loopbackFramedPair(t testing.TB) (*framedDatagram, *framedDatagram) {
	t.Helper()
	server, client := clientTCPPair(t)
	// The plain TCP tunnel keeps its buffered handshake reader for stream data.
	wrap := func(c *net.TCPConn) *framedDatagram {
		return &framedDatagram{Conn: &bufferedConn{Conn: c, reader: bufio.NewReaderSize(c, 8192)}}
	}
	return wrap(client), wrap(server)
}

func BenchmarkFramedDatagramTCPRoundTrip(b *testing.B) {
	for _, size := range []int{64, 1200} {
		b.Run(fmt.Sprintf("%dB", size), func(b *testing.B) {
			client, server := loopbackFramedPair(b)
			done := make(chan error, 1)
			go func() {
				defer server.Close()
				buf := make([]byte, size)
				for {
					n, err := server.Read(buf)
					if err == nil {
						_, err = server.Write(buf[:n])
					}
					if err != nil {
						done <- err
						return
					}
				}
			}()
			b.Cleanup(func() {
				client.Close()
				if err := <-done; !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
					b.Error(err)
				}
			})
			request, response := bytes.Repeat([]byte{0x5a}, size), make([]byte, size)
			b.ReportAllocs()
			b.SetBytes(int64(2 * size))
			for b.Loop() {
				if _, err := client.Write(request); err != nil {
					b.Fatal(err)
				}
				if n, err := client.Read(response); err != nil || n != size {
					b.Fatalf("read %d bytes: %v", n, err)
				}
			}
			if !bytes.Equal(response, request) {
				b.Fatal("echo payload changed")
			}
		})
	}
}

type shortFrameWriter struct {
	net.Conn
	call, shortAt, accept int
	err                   error
}

func (w *shortFrameWriter) Write(p []byte) (int, error) {
	w.call++
	if w.call == w.shortAt {
		return w.accept, w.err
	}
	return len(p), nil
}

func TestFramedDatagramShortWrites(t *testing.T) {
	failure := errors.New("test write failure")
	for _, tc := range []struct {
		name               string
		call, accept, want int
		err, wantErr       error
	}{
		{"header", 1, 2, 0, nil, io.ErrShortWrite},
		{"header-error", 1, 2, 0, failure, failure},
		{"body", 2, 3, 3, nil, io.ErrShortWrite},
		{"body-error", 2, 3, 3, failure, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &shortFrameWriter{shortAt: tc.call, accept: tc.accept, err: tc.err}
			framed := &framedDatagram{Conn: conn}
			n, err := framed.Write([]byte("payload"))
			if n != tc.want || !errors.Is(err, tc.wantErr) || conn.call != tc.call {
				t.Fatalf("payload bytes=%d calls=%d err=%v", n, conn.call, err)
			}
		})
	}
}

func TestFramedDatagramTCPBoundaries(t *testing.T) {
	client, server := loopbackFramedPair(t)
	deadline := time.Now().Add(5 * time.Second)
	client.SetDeadline(deadline)
	server.SetDeadline(deadline)
	if n, err := client.Write(make([]byte, maxDatagram+1)); n != 0 || err == nil {
		t.Fatal("oversized frame accepted", n, err)
	}
	if n, err := client.Write(nil); n != 0 || err != nil {
		t.Fatal("empty frame write", n, err)
	}
	if n, err := server.Read(nil); n != 0 || err != nil {
		t.Fatal("empty frame read", n, err)
	}
	// Writers sharing the same stream must never interleave headers or payloads.
	const writers, packets = 4, 16
	var wg sync.WaitGroup
	for id := 0; id < writers; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seq := 0; seq < packets; seq++ {
				body := bytes.Repeat([]byte{byte(id)}, 1200+seq)
				binary.BigEndian.PutUint16(body, uint16(id*packets+seq))
				if n, err := client.Write(body); err != nil || n != len(body) {
					t.Errorf("write %d/%d bytes: %v", n, len(body), err)
					return
				}
			}
		}()
	}
	defer wg.Wait()
	seen := make([]bool, writers*packets)
	buf := make([]byte, maxDatagram)
	for range seen {
		n, err := server.Read(buf)
		if err != nil || n < 2 {
			t.Fatal("read frame", n, err)
		}
		key := int(binary.BigEndian.Uint16(buf[:2]))
		if key >= len(seen) || seen[key] || n != 1200+key%packets ||
			!bytes.Equal(buf[2:n], bytes.Repeat([]byte{byte(key / packets)}, n-2)) {
			t.Fatal("interleaved frame", key, n)
		}
		seen[key] = true
	}
}
