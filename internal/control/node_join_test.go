package control

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestJoinCommandFormat(t *testing.T) {
	got := joinCommand("https://ny333.fluxapi.pro", "0123abcd")
	want := `bash <(curl -fsSL 'https://ny333.fluxapi.pro/install.sh') -t '0123abcd' -u 'https://ny333.fluxapi.pro'`
	if got != want {
		t.Fatalf("command\n got %s\nwant %s", got, want)
	}
	// Quoting holds for any value, though panel URLs and tokens never need it.
	if got := joinCommand("https://panel.example.test:8443", "it's"); !strings.Contains(got, `-t 'it'"'"'s'`) {
		t.Fatalf("token not quoted: %s", got)
	}
}

func TestJoinPanelURLRequiresHTTPS(t *testing.T) {
	previous := release.Version
	t.Cleanup(func() { release.Version = previous })
	release.Version = testUpdateCommit
	s := New(nil)
	plain := httptest.NewRequest("POST", "http://panel.example.test/api/v1/admin/nodes/1/install-command", nil)
	secure := httptest.NewRequest("POST", "https://panel.example.test/api/v1/admin/nodes/1/install-command", nil)
	secure.TLS = &tls.ConnectionState{}
	v := defaultSettings()
	for _, c := range []struct {
		panel string
		r     string
		want  string
	}{
		{"https://panel.example.test/", "secure", "https://panel.example.test"},
		{"https://panel.example.test:8443", "plain", "https://panel.example.test:8443"},
		// A test panel without TLS: only a plain HTTP request may use it.
		{"http://192.0.2.10:8080", "plain", "http://192.0.2.10:8080"},
		{"http://192.0.2.10:8080", "secure", ""},
		{"", "secure", ""},
		{"https://user@panel.example.test", "secure", ""},
	} {
		v.PanelURL = c.panel
		r := plain
		if c.r == "secure" {
			r = secure
		}
		got, err := s.joinPanelURL(v, r)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("panel %q over %s: got %q, %v", c.panel, c.r, got, err)
		}
	}
	release.Version = "dev"
	v.PanelURL = "https://panel.example.test"
	if _, err := s.joinPanelURL(v, secure); err == nil || !strings.Contains(err.Error(), "ny123") {
		t.Fatalf("panel without a source build accepted: %v", err)
	}
}

func TestJoinGuardPacesJoinsAndHoldsThePrimary(t *testing.T) {
	var g joinGuard
	start := time.Now()
	for i := range maxJoinsPerMinute {
		if !g.allow(7, start.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("join %d refused", i+1)
		}
	}
	if g.allow(7, start.Add(30*time.Second)) {
		t.Fatal("join above the per-minute limit allowed")
	}
	if !g.allow(8, start.Add(30*time.Second)) {
		t.Fatal("another node was limited")
	}
	// The window slides: the first attempt leaves it after a minute.
	if !g.allow(7, start.Add(time.Minute+500*time.Millisecond)) {
		t.Fatal("join refused after the first attempt left the window")
	}
	if g.allow(7, start.Add(time.Minute+600*time.Millisecond)) {
		t.Fatal("window did not slide one attempt at a time")
	}

	if !g.claimPrimary(7, "machine-a", start) || !g.claimPrimary(7, "machine-a", start.Add(time.Second)) {
		t.Fatal("first machine cannot claim the primary")
	}
	if g.claimPrimary(7, "machine-b", start.Add(time.Minute)) {
		t.Fatal("second machine took a claimed primary")
	}
	if !g.claimPrimary(8, "machine-b", start) {
		t.Fatal("claim spilled over to another node")
	}
	g.releasePrimary(7, "machine-b")
	if g.claimPrimary(7, "machine-b", start.Add(time.Minute)) {
		t.Fatal("another machine released the claim")
	}
	if !g.claimPrimary(7, "machine-b", start.Add(primaryClaimTTL+time.Second)) {
		t.Fatal("expired claim still held")
	}
	g.releasePrimary(7, "machine-b")
	if !g.claimPrimary(7, "machine-c", start.Add(primaryClaimTTL+2*time.Second)) {
		t.Fatal("released claim still held")
	}
}

func TestServerNameCandidates(t *testing.T) {
	names := serverNameCandidates("edge-1.example", 3)
	if names[0] != "edge-1.example" || names[1] != "edge-1.example (2)" || len(names) != maxNodeServers+1 {
		t.Fatalf("hostname candidates %q", names[:2])
	}
	if names := serverNameCandidates("", 3); names[0] != "服务器 3" || names[1] != "服务器 3 (2)" {
		t.Fatalf("fallback candidates %q", names[:2])
	}
	long := strings.Repeat("节", 60)
	for _, name := range serverNameCandidates(long, 1) {
		if len(name) > maxServerName || !strings.HasPrefix(name, "节") || !utf8.ValidString(name) {
			t.Fatalf("long hostname produced %q (%d bytes)", name, len(name))
		}
	}
}

// joinTransport plays an Agent on a control stream: it sends its reports,
// then ends the stream.
type joinTransport struct {
	reports chan *pb.AgentMessage
	sent    []*pb.ControlMessage
}

func newJoinTransport(reports ...*pb.AgentMessage) *joinTransport {
	t := &joinTransport{reports: make(chan *pb.AgentMessage, len(reports))}
	for _, r := range reports {
		t.reports <- r
	}
	close(t.reports)
	return t
}

func (t *joinTransport) Recv() (*pb.AgentMessage, error) {
	if r, ok := <-t.reports; ok {
		return r, nil
	}
	return nil, io.EOF
}

func (t *joinTransport) Send(m *pb.ControlMessage) error {
	t.sent = append(t.sent, m)
	return nil
}

// serveJoin presents token with one report and returns the credential the
// panel issued.
func serveJoin(t *testing.T, stream *StreamServer, token string, report *pb.AgentMessage) (string, error) {
	t.Helper()
	transport := newJoinTransport(report)
	if err := stream.serve(t.Context(), transport, token, "198.51.100.7"); err != nil {
		return "", err
	}
	if len(transport.sent) != 1 || transport.sent[0].Node != nil || transport.sent[0].ServerCredential == "" {
		t.Fatalf("join answered %v", transport.sent)
	}
	return transport.sent[0].ServerCredential, nil
}

// serveReport presents a server credential with one report and returns the
// configuration it got.
func serveReport(t *testing.T, stream *StreamServer, credential string, report *pb.AgentMessage) *pb.ControlMessage {
	t.Helper()
	transport := newJoinTransport(report)
	if err := stream.serve(t.Context(), transport, credential, "198.51.100.7"); err != io.EOF {
		t.Fatalf("credential refused: %v", err)
	}
	if len(transport.sent) != 1 || transport.sent[0].Node == nil || transport.sent[0].ServerCredential != "" {
		t.Fatalf("server answered %v", transport.sent)
	}
	return transport.sent[0]
}

func joinReport(instance, hostname, connectHost string) *pb.AgentMessage {
	return &pb.AgentMessage{ProtocolVersion: pb.CurrentVersion, AgentVersion: "dev", InstanceId: instance, Hostname: hostname, ConnectHost: connectHost}
}

func wantCode(t *testing.T, err error, code codes.Code, text string) {
	t.Helper()
	if status.Code(err) != code || !strings.Contains(status.Convert(err).Message(), text) {
		t.Fatalf("got %v, want %s containing %q", err, code, text)
	}
}

// commandToken extracts the join token from a connect command.
func commandToken(t *testing.T, command string) string {
	t.Helper()
	_, rest, ok := strings.Cut(command, " -t '")
	token, _, ok2 := strings.Cut(rest, "'")
	if !ok || !ok2 || len(token) != 64 {
		t.Fatalf("no join token in %q", command)
	}
	return token
}

type joinAnswer struct {
	Command      string `json:"command"`
	NodeID       int64  `json:"node_id"`
	ExistingNode bool   `json:"existing_node"`
}

func decodeJoinAnswer(t *testing.T, w *httptest.ResponseRecorder) joinAnswer {
	t.Helper()
	securityStatus(t, w, 200)
	var answer joinAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}
