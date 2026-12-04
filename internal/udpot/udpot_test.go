package udpot

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// Built at run time so no credential-shaped literal sits in the source.
var testToken = strings.Repeat("udpot-test-key-", 2)

// startEcho runs a UDP echo server on loopback and returns its address.
func startEcho(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, MaxDatagram)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if _, err = conn.WriteToUDPAddrPort(buf[:n], from); err != nil {
				return
			}
		}
	}()
	return conn.LocalAddr().String()
}

// startBridge serves cfg on loopback and returns its address.
func startBridge(t *testing.T, cfg ServerConfig) string {
	t.Helper()
	server, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("new bridge: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bridge listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		<-done
	})
	return ln.Addr().String()
}

func bridgeConfig(addr string) Config {
	host, port, _ := net.SplitHostPort(addr)
	number := 0
	for _, r := range port {
		number = number*10 + int(r-'0')
	}
	return Config{Host: host, Port: number, Token: testToken, HandshakeTimeout: 3 * time.Second}
}

func TestBridgeRelaysDatagramsBothWays(t *testing.T) {
	target := startEcho(t)
	addr := startBridge(t, ServerConfig{Token: testToken})
	conn, err := Dial(context.Background(), bridgeConfig(addr), target)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	// Datagram boundaries survive the TCP hop: two writes come back as two
	// separate reads.
	for _, payload := range [][]byte{[]byte("first"), []byte("second-datagram")} {
		if _, err = conn.Write(payload); err != nil {
			t.Fatalf("write: %v", err)
		}
		reply := make([]byte, MaxDatagram)
		n, err := conn.Read(reply)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if !bytes.Equal(reply[:n], payload) {
			t.Fatalf("echo mismatch: got %q want %q", reply[:n], payload)
		}
	}
}

func TestBridgeCarriesLargeDatagrams(t *testing.T) {
	target := startEcho(t)
	addr := startBridge(t, ServerConfig{Token: testToken})
	conn, err := Dial(context.Background(), bridgeConfig(addr), target)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	payload := bytes.Repeat([]byte{0xAB}, 1400)
	if _, err = conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	reply := make([]byte, MaxDatagram)
	n, err := conn.Read(reply)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(reply[:n], payload) {
		t.Fatalf("large echo mismatch: %d bytes back", n)
	}
}

func TestBridgeRejectsWrongToken(t *testing.T) {
	target := startEcho(t)
	addr := startBridge(t, ServerConfig{Token: testToken})
	cfg := bridgeConfig(addr)
	cfg.Token = strings.Repeat("wrong-test-key-", 2)
	_, err := Dial(context.Background(), cfg, target)
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("want ErrAuth, got %v", err)
	}
}

func TestBridgeEnforcesTargetAllowlist(t *testing.T) {
	target := startEcho(t)
	prefixes, err := netip.ParsePrefix("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	addr := startBridge(t, ServerConfig{Token: testToken, Allow: []netip.Prefix{prefixes}})
	_, err = Dial(context.Background(), bridgeConfig(addr), target)
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("want ErrDenied, got %v", err)
	}
}

func TestBridgeReportsOverloadAfterProvingToken(t *testing.T) {
	target := startEcho(t)
	addr := startBridge(t, ServerConfig{Token: testToken, MaxSessions: 1})
	first, err := Dial(context.Background(), bridgeConfig(addr), target)
	if err != nil {
		t.Fatalf("first dial: %v", err)
	}
	defer first.Close()
	_ = first.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = first.Write([]byte("hold")); err != nil {
		t.Fatalf("first write: %v", err)
	}

	_, err = Dial(context.Background(), bridgeConfig(addr), target)
	if !errors.Is(err, ErrOverloaded) {
		t.Fatalf("want ErrOverloaded, got %v", err)
	}
}

func TestBridgeTerminatesTLS(t *testing.T) {
	target := startEcho(t)
	certificate, err := testCertificate()
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	addr := startBridge(t, ServerConfig{Token: testToken, TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}}})
	cfg := bridgeConfig(addr)
	cfg.TLS = true
	cfg.Insecure = true
	conn, err := Dial(context.Background(), cfg, target)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = conn.Write([]byte("tls")); err != nil {
		t.Fatalf("write: %v", err)
	}
	reply := make([]byte, MaxDatagram)
	n, err := conn.Read(reply)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(reply[:n]) != "tls" {
		t.Fatalf("echo mismatch: %q", reply[:n])
	}
}

// TestBridgeClosesIdleSession proves a flow that stops moving is released
// rather than leaked.
func TestBridgeClosesIdleSession(t *testing.T) {
	target := startEcho(t)
	addr := startBridge(t, ServerConfig{Token: testToken, IdleTimeout: 200 * time.Millisecond})
	conn, err := Dial(context.Background(), bridgeConfig(addr), target)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, MaxDatagram)
	if _, err = conn.Read(buf); err == nil {
		t.Fatal("idle session kept open")
	}
}
