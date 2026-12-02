package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/wsconn"
	"google.golang.org/protobuf/proto"
)

func TestPanelControlEndpoint(t *testing.T) {
	for panel, want := range map[string]string{
		"https://ny333.fluxapi.pro":        "wss://ny333.fluxapi.pro",
		"https://ny333.fluxapi.pro/":       "wss://ny333.fluxapi.pro",
		"https://panel.example.test:8443/": "wss://panel.example.test:8443",
		"http://192.0.2.10:8080":           "ws://192.0.2.10:8080",
		"https://example.test/sub":         "wss://example.test/sub",
		"":                                 "",
		"ftp://example.test":               "",
		"https://user@example.test":        "",
		"https://example.test/?x=1":        "",
	} {
		if got := panelControlEndpoint(panel); got != want {
			t.Errorf("panelControlEndpoint(%q) = %q, want %q", panel, got, want)
		}
	}
}

func TestReportedIdentitySanitising(t *testing.T) {
	if got := reportedHostname("  node-1.example  "); got != "node-1.example" {
		t.Errorf("hostname %q", got)
	}
	for _, bad := range []string{"", "bad\nname", strings.Repeat("a", 254), "\xff"} {
		if got := reportedHostname(bad); got != "" {
			t.Errorf("hostname %q accepted as %q", bad, got)
		}
	}
	if got := reportedMachineID("0123456789ABCDEF0123456789abcdef\n"); got != "0123456789abcdef0123456789abcdef" {
		t.Errorf("machine id %q", got)
	}
	if got := reportedMachineID("not-a-machine-id"); got != "" {
		t.Errorf("bad machine id accepted: %q", got)
	}
}

func TestAdvertisedEndpointPrefersDirectThenPanel(t *testing.T) {
	s := New(nil)
	if got := s.advertisedEndpoint(pb.CurrentVersion); got != "" {
		t.Fatalf("no listener advertised %q", got)
	}
	s.agentListener = &agentListener{plan: agentListenPlan{panelEndpoint: "wss://panel.example.test"}}
	if got := s.advertisedEndpoint(pb.PanelTransportVersion); got != "wss://panel.example.test" {
		t.Fatalf("panel endpoint not advertised: %q", got)
	}
	if got := s.advertisedEndpoint(pb.PanelTransportVersion - 1); got != "" {
		t.Fatalf("old Agent offered a WebSocket endpoint: %q", got)
	}
	s.agentListener.plan.endpoint = "http://192.0.2.10:9443"
	if got := s.advertisedEndpoint(pb.CurrentVersion); got != "http://192.0.2.10:9443" {
		t.Fatalf("direct endpoint not preferred: %q", got)
	}
}

func TestConnectSourcesAllowSameHostWebSocket(t *testing.T) {
	s := New(nil)
	r := httptest.NewRequest("GET", "http://panel.example.test/", nil)
	if got := s.connectSources(r); got != "'self' ws://panel.example.test" {
		t.Fatalf("connect-src %q", got)
	}
	r.Host = "panel.example.test; script-src *"
	if got := s.connectSources(r); got != "'self'" {
		t.Fatalf("hostile Host reached the policy: %q", got)
	}
}

func TestAgentProbeAnswers(t *testing.T) {
	srv := httptest.NewServer(New(nil).Handler(http.NotFoundHandler()))
	defer srv.Close()
	ws, err := wsconn.Dial(context.Background(), strings.Replace(srv.URL, "http", "ws", 1)+"/api/v1/agent/probe", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if data, text, err := wsconn.Receive(ws); err != nil || !text || string(data) != "nekopass-control" {
		t.Fatalf("probe answered %q %v %v", data, text, err)
	}
}

// An Agent reaches the panel through the panel URL, and every report's
// machine details are stored.
func TestAgentControlOverWebSocket(t *testing.T) {
	f := newSecurityFixture(t)
	srv := httptest.NewServer(f.s.Handler(http.NotFoundHandler()))
	defer srv.Close()
	token := Secret()
	var node int64
	if err := f.p.QueryRow(context.Background(), "INSERT INTO nodes(name,token_hash,token) VALUES($1,$2,$3) RETURNING id", Secret(), Hash(token), token).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
	endpoint := strings.Replace(srv.URL, "http", "ws", 1) + "/api/v1/agent/connect"
	dial := func(token string) *wsconn.Conn {
		t.Helper()
		ws, err := wsconn.Dial(context.Background(), endpoint, http.Header{"Authorization": {"Bearer " + token}})
		if err != nil {
			t.Fatal(err)
		}
		ws.MaxPayloadBytes = MaxControlMessageBytes
		return ws
	}
	report := &pb.AgentMessage{InstanceId: Secret(), ProtocolVersion: pb.CurrentVersion, AgentVersion: "dev", Hostname: "edge-1", MachineId: "0123456789abcdef0123456789abcdef", TerminalSupported: true}
	data, _ := proto.Marshal(report)

	ws := dial(token)
	if err := wsconn.SendBinary(ws, data); err != nil {
		t.Fatal(err)
	}
	answer, text, err := wsconn.Receive(ws)
	if err != nil || text {
		t.Fatalf("no configuration: %q text=%v err=%v", answer, text, err)
	}
	config := &pb.ControlMessage{}
	if err = proto.Unmarshal(answer, config); err != nil || config.Node.GetNodeId() != node {
		t.Fatalf("configuration for node %d, err %v", config.Node.GetNodeId(), err)
	}
	ws.Close()
	var hostname, machineID string
	var terminal bool
	if err = f.p.QueryRow(context.Background(), "SELECT hostname,machine_id,terminal_supported FROM nodes WHERE id=$1", node).Scan(&hostname, &machineID, &terminal); err != nil {
		t.Fatal(err)
	}
	if hostname != "edge-1" || machineID != report.MachineId || !terminal {
		t.Fatalf("machine details not stored: %q %q %v", hostname, machineID, terminal)
	}

	bad := dial("not-a-node-token")
	defer bad.Close()
	if err = wsconn.SendBinary(bad, data); err != nil {
		t.Fatal(err)
	}
	refusal, text, err := wsconn.Receive(bad)
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err != nil || !text || json.Unmarshal(refusal, &parsed) != nil || parsed.Code != 16 || parsed.Message != "invalid node token" {
		t.Fatalf("invalid token answered %q text=%v err=%v", refusal, text, err)
	}
}
