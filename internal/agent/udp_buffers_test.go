package agent

import (
	"context"
	"net"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

var loopbackUDP = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}

// defaultUDPReceiveBuffer is what the kernel gives a socket nobody tuned.
func defaultUDPReceiveBuffer(t *testing.T) int {
	t.Helper()
	fresh, err := net.ListenUDP("udp4", loopbackUDP)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	return udpReceiveBuffer(fresh)
}

// The relay's UDP sockets, to targets and for rule listeners, get larger
// kernel buffers than a socket nobody tuned.
func TestRelayUDPSocketsGetLargerBuffers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("kernel buffer sizes are read on Linux")
	}
	base := defaultUDPReceiveBuffer(t)
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	e, err := NewEngine(state, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	target := randomUDPEcho(t)

	conn, err := e.dialTarget(context.Background(), "udp", target)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := udpReceiveBuffer(conn.(*net.UDPConn)); got <= base {
		t.Fatalf("target socket buffer %d, default %d", got, base)
	}

	config := &pb.ControlMessage{Users: []*pb.UserPolicy{{Id: 1, Enabled: true, QuotaUnlimited: true}},
		Rules: []*pb.Rule{{Id: 1, UserId: 1, Enabled: true, Protocol: "udp", ListenHost: "127.0.0.1", Targets: []string{target}}}}
	if err = e.Apply(config); err != nil {
		t.Fatal(err)
	}
	listener := e.udpListeners[1]
	if listener == nil {
		t.Fatal("UDP listener missing")
	}
	if got := udpReceiveBuffer(listener.conn); got <= base {
		t.Fatalf("rule listener buffer %d, default %d", got, base)
	}
}

// A burst the relay cannot read at once overflows a default socket; an
// enlarged one keeps more of it for the relay to read.
func TestEnlargedUDPBufferKeepsMoreOfABurst(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("burst handling is checked on Linux")
	}
	burst := func(enlarge bool) int {
		receiver, err := net.ListenUDP("udp4", loopbackUDP)
		if err != nil {
			t.Fatal(err)
		}
		defer receiver.Close()
		if enlarge {
			setUDPBuffers(receiver, udpSessionBuffer)
		}
		sender, err := net.DialUDP("udp4", nil, receiver.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatal(err)
		}
		defer sender.Close()
		payload := make([]byte, 1200)
		// The receiver reads nothing until the burst is over.
		for range 3000 {
			if _, err := sender.Write(payload); err != nil {
				t.Fatal(err)
			}
		}
		received := 0
		buf := make([]byte, 2048)
		for {
			_ = receiver.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			if _, err := receiver.Read(buf); err != nil {
				return received
			}
			received++
		}
	}
	small, large := burst(false), burst(true)
	if small == 0 || large < small*3/2 {
		t.Fatalf("burst of 3000 datagrams: default socket kept %d, enlarged %d", small, large)
	}
	t.Logf("burst of 3000 datagrams: default socket kept %d, enlarged %d", small, large)
}
