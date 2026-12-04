package agent

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nekopass/nekopass/internal/networkpolicy"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/udpot"
)

// Built at run time so no credential-shaped literal sits in the source.
var bridgeTestToken = strings.Repeat("udpot-bridge-key-", 2)

// echoUDP answers every datagram with the same payload on the same socket.
func echoUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	t.Cleanup(func() { _ = socket.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := socket.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if _, err = socket.WriteToUDP(buf[:n], from); err != nil {
				return
			}
		}
	}()
	return socket
}

// serveBridge runs a landing bridge for the duration of the test.
func serveBridge(t *testing.T) (host string, port int) {
	t.Helper()
	bridge, err := udpot.NewServer(udpot.ServerConfig{Token: bridgeTestToken})
	if err != nil {
		t.Fatalf("new bridge: %v", err)
	}
	listener, err := bridge.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen bridge: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = bridge.Serve(ctx, listener)
	}()
	t.Cleanup(func() {
		cancel()
		bridge.Close()
		<-done
	})
	address := listener.Addr().(*net.TCPAddr)
	return address.IP.String(), address.Port
}

func bridgeConfig(host string, port int, fallback bool) *pb.UDPOverTCPConfig {
	return &pb.UDPOverTCPConfig{Enabled: true, Host: host, Port: int32(port), Token: bridgeTestToken, FallbackDirect: fallback}
}

func echoRoundTrip(t *testing.T, conn net.Conn, payload string) {
	t.Helper()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("deadline: %v", err)
	}
	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := string(buf[:n]); got != payload {
		t.Fatalf("echo = %q, want %q", got, payload)
	}
}

func TestDialTargetCarriesUDPThroughBridge(t *testing.T) {
	echo := echoUDP(t)
	host, port := serveBridge(t)
	var e Engine
	e.node.Store(&pb.NodeConfig{UdpOverTcp: bridgeConfig(host, port, false)})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := e.dialTarget(ctx, "udp", echo.LocalAddr().String())
	if err != nil {
		t.Fatalf("dial through bridge: %v", err)
	}
	defer conn.Close()
	echoRoundTrip(t, conn, "bridged datagram")
	// The relay's periodic policy check reads the remote address, which must be
	// the target rather than the bridge.
	if got := conn.RemoteAddr().String(); got != echo.LocalAddr().String() {
		t.Fatalf("remote address = %q, want target %q", got, echo.LocalAddr().String())
	}
}

func TestDialTargetKeepsPolicyOverBridge(t *testing.T) {
	echo := echoUDP(t)
	host, port := serveBridge(t)
	policy, err := networkpolicy.Compile([]string{"127.0.0.1/32"})
	if err != nil {
		t.Fatalf("compile policy: %v", err)
	}
	var e Engine
	e.node.Store(&pb.NodeConfig{UdpOverTcp: bridgeConfig(host, port, true)})
	e.targetPolicy.Store(policy)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err = e.dialTarget(ctx, "udp", echo.LocalAddr().String()); !errors.Is(err, errTargetDenied) {
		t.Fatalf("denied target returned %v, want errTargetDenied", err)
	}
}

func TestDialTargetFallsBackOnlyWhenAllowed(t *testing.T) {
	echo := echoUDP(t)
	// Port 1 on loopback refuses instantly on every supported platform.
	var e Engine
	e.node.Store(&pb.NodeConfig{UdpOverTcp: bridgeConfig("127.0.0.1", 1, false)})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := e.dialTarget(ctx, "udp", echo.LocalAddr().String()); err == nil {
		t.Fatal("an unreachable bridge without fallback must fail the session")
	}

	e.node.Store(&pb.NodeConfig{UdpOverTcp: bridgeConfig("127.0.0.1", 1, true)})
	conn, err := e.dialTarget(ctx, "udp", echo.LocalAddr().String())
	if err != nil {
		t.Fatalf("fallback to native UDP: %v", err)
	}
	defer conn.Close()
	echoRoundTrip(t, conn, "native datagram")
}

func TestUDPOverTCPBridgeIgnoresIncompleteConfig(t *testing.T) {
	cases := map[string]*pb.UDPOverTCPConfig{
		"disabled":  {Enabled: false, Host: "127.0.0.1", Port: 8443, Token: bridgeTestToken},
		"no host":   {Enabled: true, Port: 8443, Token: bridgeTestToken},
		"no port":   {Enabled: true, Host: "127.0.0.1", Token: bridgeTestToken},
		"short key": {Enabled: true, Host: "127.0.0.1", Port: 8443, Token: "short"},
	}
	for name, cfg := range cases {
		var e Engine
		e.node.Store(&pb.NodeConfig{UdpOverTcp: cfg})
		if bridge := e.udpOverTCPBridge(); bridge != nil {
			t.Errorf("%s: bridge should be ignored, got %+v", name, bridge)
		}
	}
}
