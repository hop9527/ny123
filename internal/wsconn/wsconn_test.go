package wsconn

import (
	"bufio"
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func echoServer(t *testing.T, opts AcceptOptions) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Accept(w, r, opts, func(ws *Conn) {
			for {
				data, text, err := Receive(ws)
				if err != nil {
					return
				}
				if text {
					err = SendText(ws, "text:"+string(data))
				} else {
					err = SendBinary(ws, append([]byte("bin:"), data...))
				}
				if err != nil {
					return
				}
			}
		})
	}))
	// The panel's server has short timeouts; upgraded connections must outlive them.
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 300*time.Millisecond, 300*time.Millisecond
	return srv
}

func wsURL(srv *httptest.Server, path string) string {
	return strings.Replace(srv.URL, "http", "ws", 1) + path
}

func TestRoundTripKeepsMessageTypesAndOutlivesServerTimeouts(t *testing.T) {
	srv := echoServer(t, AcceptOptions{})
	srv.Start()
	defer srv.Close()
	ws, err := Dial(context.Background(), wsURL(srv, "/echo"), http.Header{"Authorization": {"Bearer x"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	for i := range 3 {
		if i > 0 {
			time.Sleep(400 * time.Millisecond)
		}
		if err := SendBinary(ws, []byte{0, 1, 2}); err != nil {
			t.Fatal(err)
		}
		data, text, err := Receive(ws)
		if err != nil || text || string(data) != "bin:\x00\x01\x02" {
			t.Fatalf("binary round trip %d: %q text=%v err=%v", i, data, text, err)
		}
		if err := SendText(ws, "hi"); err != nil {
			t.Fatal(err)
		}
		data, text, err = Receive(ws)
		if err != nil || !text || string(data) != "text:hi" {
			t.Fatalf("text round trip %d: %q text=%v err=%v", i, data, text, err)
		}
	}
}

func TestSameOriginRefusesOtherSites(t *testing.T) {
	srv := echoServer(t, AcceptOptions{SameOrigin: true})
	srv.Start()
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	try := func(origin string) error {
		conn, err := net.Dial("tcp", host)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		req, _ := http.NewRequest("GET", srv.URL+"/echo", nil)
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		req.Header.Set("Sec-WebSocket-Version", "13")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if err := req.Write(conn); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusSwitchingProtocols {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
	if err := try("http://" + host); err != nil {
		t.Fatalf("same-origin upgrade refused: %v", err)
	}
	for _, origin := range []string{"", "null", "https://evil.example.test"} {
		if err := try(origin); err == nil {
			t.Fatalf("upgrade with Origin %q accepted", origin)
		}
	}
}

// The ingress reaches the panel only through an HTTP CONNECT proxy.
func TestDialTunnelsThroughConnectProxy(t *testing.T) {
	srv := echoServer(t, AcceptOptions{})
	srv.Start()
	defer srv.Close()
	var tunnels atomic.Int32
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()
	go func() {
		for {
			c, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != http.MethodConnect || req.Header.Get("Proxy-Authorization") == "" {
					io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
					return
				}
				upstream, err := net.Dial("tcp", req.Host)
				if err != nil {
					io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer upstream.Close()
				tunnels.Add(1)
				io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
				go io.Copy(upstream, br)
				io.Copy(c, upstream)
			}()
		}
	}()
	previous := proxyForRequest
	proxyForRequest = func(*http.Request) (*url.URL, error) {
		return url.Parse("http://user:secret@" + proxyLn.Addr().String())
	}
	defer func() { proxyForRequest = previous }()
	ws, err := Dial(context.Background(), wsURL(srv, "/echo"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if err := SendBinary(ws, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if data, _, err := Receive(ws); err != nil || string(data) != "bin:x" {
		t.Fatalf("through proxy: %q %v", data, err)
	}
	if tunnels.Load() != 1 {
		t.Fatalf("connection did not use the proxy (%d tunnels)", tunnels.Load())
	}
}

func TestDialWSSVerifiesCertificates(t *testing.T) {
	srv := echoServer(t, AcceptOptions{})
	srv.StartTLS()
	defer srv.Close()
	target := strings.Replace(srv.URL, "https", "wss", 1) + "/echo"
	if _, err := Dial(context.Background(), target, nil); err == nil {
		t.Fatal("untrusted certificate accepted")
	}
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	previous := rootCAs
	rootCAs = pool
	defer func() { rootCAs = previous }()
	ws, err := Dial(context.Background(), target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if err := SendText(ws, "tls"); err != nil {
		t.Fatal(err)
	}
	if data, text, err := Receive(ws); err != nil || !text || string(data) != "text:tls" {
		t.Fatalf("over TLS: %q %v %v", data, text, err)
	}
}

func TestDialHonoursContextAndRejectsBadURLs(t *testing.T) {
	for _, bad := range []string{"http://example.test", "ws://", "wss://user@example.test/", "ftp://example.test"} {
		if _, err := Dial(context.Background(), bad, nil); err == nil {
			t.Errorf("Dial(%q) accepted", bad)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(3 * time.Second) // never answers the upgrade
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := Dial(ctx, "ws://"+ln.Addr().String()+"/", nil); err == nil {
		t.Fatal("silent server accepted")
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("Dial ignored its context for %v", time.Since(started))
	}
}

// A Send blocked on a peer that stopped reading holds the write lock that
// Close needs for its close frame. CloseNow must end the connection anyway,
// so that the Agent's watchdog and shutdown work.
func TestCloseNowEndsASendBlockedOnAStalledPeer(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Accept(w, r, AcceptOptions{}, func(ws *Conn) { <-release }) // never reads
	}))
	defer srv.Close()
	defer close(release)
	ws, err := Dial(context.Background(), wsURL(srv, "/stalled"), nil)
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() {
		chunk := make([]byte, 1<<20)
		for {
			if err := SendBinary(ws, chunk); err != nil {
				sent <- err
				return
			}
		}
	}()
	// Wait until the socket buffers are full and a Send is blocked.
	select {
	case err := <-sent:
		t.Fatalf("send failed before the peer stalled: %v", err)
	case <-time.After(time.Second):
	}
	closed := make(chan error, 1)
	go func() { closed <- CloseNow(ws) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("CloseNow waited for the blocked Send")
	}
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("blocked Send succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked Send did not end")
	}
}
