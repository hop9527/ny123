package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nekopass/nekopass/internal/padding"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

func proofFixture(t *testing.T) (*Engine, net.Listener, *pb.Rule, string) {
	t.Helper()
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { target.Close() })
	go func() {
		for {
			c, e := target.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := reservation.Addr().(*net.TCPAddr).Port
	reservation.Close()
	state, err := OpenState(filepath.Join(t.TempDir(), "proof.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	engine, err := NewEngine(state, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	secret := strings.Repeat("a", 64)
	rule := &pb.Rule{Id: 21, IngressNodeId: 2, EgressNodeId: 3, TunnelHost: "127.0.0.1", TunnelPort: int32(port), TunnelToken: secret, TunnelProtocol: "plain_tcp", Targets: []string{target.Addr().String()}, Balance: "random", TunnelProofV2: true}
	config := &pb.ControlMessage{
		Revision:    1,
		Node:        &pb.NodeConfig{NodeId: 3, Enabled: true, TunnelExitEnabled: true, TunnelProtocol: "plain_tcp", TunnelListenHost: "127.0.0.1", TunnelListenPort: int32(port), MaxConnections: 100},
		TunnelLinks: []*pb.TunnelLink{{IngressNodeId: 2, Token: secret}},
		EgressRules: []*pb.EgressRule{{RuleId: 21, IngressNodeId: 2, Targets: []string{target.Addr().String()}}},
	}
	if err = engine.Apply(config); err != nil {
		t.Fatal(err)
	}
	return engine, target, rule, target.Addr().String()
}

// capturedHello returns the exact bytes a proof hello puts on the wire.
func capturedHello(t *testing.T, rule *pb.Rule, target string, padded bool) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	size := proofHeadSize + len(target)
	if padded {
		size += 2
	}
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		buf := make([]byte, size)
		_, err := io.ReadFull(client, buf)
		done <- result{data: buf, err: err}
	}()
	err := writeProofHello(server, rule, target, padded, nil)
	server.Close()
	got := <-done
	if err != nil {
		t.Fatalf("write proof hello: %v", err)
	}
	if got.err != nil {
		t.Fatalf("read proof hello: %v", got.err)
	}
	return got.data
}

func TestProofHelloKeepsTheSecretOffTheWire(t *testing.T) {
	want := strings.Repeat("a", 64)
	rule := &pb.Rule{Id: 7, IngressNodeId: 2, TunnelToken: want}
	hello := capturedHello(t, rule, "example.com:443", false)
	if bytes.Contains(hello, []byte(want)) {
		t.Fatal("proof hello carries the shared secret")
	}
	if len(hello) != proofHeadSize+len("example.com:443") {
		t.Fatalf("unexpected hello length %d", len(hello))
	}
	if bytes.Contains(hello, tunnelMagic[:3]) {
		t.Fatal("proof hello starts with the legacy magic")
	}
}

func TestProofHelloBindsTargetAndIngress(t *testing.T) {
	key := strings.Repeat("b", 64)
	stamp := time.Now().Unix()
	var nonce [proofNonceSize]byte
	copy(nonce[:], strings.Repeat("c", proofNonceSize))
	base := proofHelloMAC(key, 2, 7, stamp, nonce, "a.example:443")
	for _, variant := range []struct {
		ingress, rule int64
		stamp         int64
		target        string
	}{
		{ingress: 3, rule: 7, stamp: stamp, target: "a.example:443"},
		{ingress: 2, rule: 8, stamp: stamp, target: "a.example:443"},
		{ingress: 2, rule: 7, stamp: stamp + 1, target: "a.example:443"},
		{ingress: 2, rule: 7, stamp: stamp, target: "b.example:443"},
	} {
		changed := proofHelloMAC(key, variant.ingress, variant.rule, variant.stamp, nonce, variant.target)
		if changed == base {
			t.Fatalf("proof does not bind %d/%d/%d/%s", variant.ingress, variant.rule, variant.stamp, variant.target)
		}
	}
}

func TestProofHandshakeRelaysThroughAnUpgradedExit(t *testing.T) {
	_, _, rule, target := proofFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialTunnel(ctx, rule, target)
	if err != nil {
		t.Fatalf("proof handshake rejected: %v", err)
	}
	defer conn.Close()
	if _, err = conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err = io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("proof tunnel did not relay bytes: %q %v", buf, err)
	}
}

func TestProofHandshakeRejectsAWrongKey(t *testing.T) {
	_, _, rule, target := proofFixture(t)
	bad := &pb.Rule{Id: rule.Id, IngressNodeId: rule.IngressNodeId, TunnelHost: rule.TunnelHost, TunnelPort: rule.TunnelPort, TunnelToken: strings.Repeat("z", 64), TunnelProtocol: rule.TunnelProtocol, TunnelProofV2: true}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := dialTunnel(ctx, bad, target); err == nil {
		t.Fatal("a connection with the wrong key was accepted")
	}
}

func TestProofHandshakeRefusesReplay(t *testing.T) {
	_, _, rule, target := proofFixture(t)
	hello := capturedHello(t, rule, target, false)
	address := net.JoinHostPort(rule.TunnelHost, strconv.Itoa(int(rule.TunnelPort)))
	send := func() (byte, error) {
		conn, err := net.DialTimeout("tcp", address, 2*time.Second)
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		if _, err = conn.Write(hello); err != nil {
			return 0, err
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var reply [1]byte
		if _, err = io.ReadFull(conn, reply[:]); err != nil {
			return 0, err
		}
		return reply[0], nil
	}
	if reply, err := send(); err != nil || reply != 0 {
		t.Fatalf("first hello refused: %d %v", reply, err)
	}
	if reply, err := send(); err == nil {
		t.Fatalf("replayed hello accepted: %d", reply)
	}
}

func TestTunnelNonceGuardRefusesDuplicatesUntilExpiry(t *testing.T) {
	guard := newTunnelNonceGuard()
	now := time.Unix(1_700_000_000, 0)
	guard.nowFunc = func() time.Time { return now }
	var nonce [proofNonceSize]byte
	copy(nonce[:], strings.Repeat("d", proofNonceSize))
	if !guard.take(nonce) {
		t.Fatal("first nonce refused")
	}
	if guard.take(nonce) {
		t.Fatal("replayed nonce accepted")
	}
	now = now.Add(2*proofClockSkew + time.Second)
	if !guard.take(nonce) {
		t.Fatal("nonce still refused after it expired")
	}
}

func TestProofTagDependsOnPadding(t *testing.T) {
	key := strings.Repeat("e", 64)
	if proofTag(key, true) == proofTag(key, false) {
		t.Fatal("padded and plain hellos share a tag")
	}
	if proofTag(key, false) != proofTag(key, false) {
		t.Fatal("tag is not deterministic")
	}
	if proofTag(key, false) == proofTag(strings.Repeat("f", 64), false) {
		t.Fatal("tag does not depend on the key")
	}
}

// The padded hello must frame the same fields and then carry the authentication
// padding length the exit reads before switching the connection to a padding
// wrapper.
func TestProofHelloPaddedFraming(t *testing.T) {
	scheme, err := padding.Parse([]string{"stop=8", "0=30-30"})
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("h", 64)
	rule := &pb.Rule{Id: 9, IngressNodeId: 5, TunnelToken: key}
	target := "example.com:443"
	size, err := scheme.AuthSize()
	if err != nil || size != 30 {
		t.Fatalf("authentication padding size %d %v", size, err)
	}
	client, server := net.Pipe()
	defer client.Close()
	total := proofHeadSize + len(target) + 2 + size
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		buf := make([]byte, total)
		_, err := io.ReadFull(client, buf)
		done <- result{data: buf, err: err}
	}()
	if err := writeProofHello(server, rule, target, true, scheme); err != nil {
		t.Fatalf("write padded proof hello: %v", err)
	}
	server.Close()
	got := <-done
	if got.err != nil {
		t.Fatalf("read padded proof hello: %v", got.err)
	}
	b := got.data
	if ingress := binary.BigEndian.Uint64(b[0:8]); ingress != 5 {
		t.Fatalf("ingress id %d", ingress)
	}
	if !bytes.Equal(b[16:20], func() []byte { tag := proofTag(key, true); return tag[:] }()) {
		t.Fatal("padded hello does not carry the padded tag")
	}
	stamp := int64(binary.BigEndian.Uint64(b[20:28]))
	var nonce [proofNonceSize]byte
	copy(nonce[:], b[28:44])
	if length := int(binary.BigEndian.Uint16(b[76:78])); length != len(target) {
		t.Fatalf("target length %d", length)
	}
	if string(b[78:78+len(target)]) != target {
		t.Fatal("target not carried verbatim")
	}
	want := proofHelloMAC(key, 5, 9, stamp, nonce, target)
	if !bytes.Equal(b[44:76], want[:]) {
		t.Fatal("padded hello proof does not match the framed fields")
	}
	if pad := int(binary.BigEndian.Uint16(b[78+len(target):])); pad != size || !scheme.ValidAuth(pad) {
		t.Fatalf("authentication padding %d", pad)
	}
	if len(b) != 78+len(target)+2+size {
		t.Fatalf("unexpected padded hello length %d", len(b))
	}
}
