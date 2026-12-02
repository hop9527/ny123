package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/terminal"
	"github.com/nekopass/nekopass/internal/wsconn"
	"google.golang.org/protobuf/proto"
)

func TestTerminalSigningKeyIsCreatedOnce(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	var original []byte
	if err := f.p.QueryRow(ctx, "SELECT terminal_signing_key FROM site_settings WHERE id=1").Scan(&original); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.p.Exec(context.Background(), "UPDATE site_settings SET terminal_signing_key=$1 WHERE id=1", original)
	})
	if _, err := f.p.Exec(ctx, "UPDATE site_settings SET terminal_signing_key=NULL WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	keys := make([]ed25519.PrivateKey, 8)
	errs := make([]error, len(keys))
	var wg sync.WaitGroup
	for i := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			keys[i], errs[i] = f.s.terminalSigningKey(ctx)
		}()
	}
	wg.Wait()
	for i, key := range keys {
		if errs[i] != nil || !key.Equal(keys[0]) {
			t.Fatalf("creator %d: %v; keys differ: %v", i, errs[i], !key.Equal(keys[0]))
		}
	}
	srv := httptest.NewServer(f.s.Handler(http.NotFoundHandler()))
	defer srv.Close()
	res, err := http.Get(srv.URL + "/api/v1/agent/terminal-key")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	public, err := terminal.ParsePublicKey(body)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") || err != nil || !public.Equal(keys[0].Public()) || !strings.HasSuffix(string(body), "\n") {
		t.Fatalf("public key endpoint: %d %q %v", res.StatusCode, body, err)
	}
	settings := f.request(f.admin, "admin/settings", "GET", nil)
	securityStatus(t, settings, 200)
	if strings.Contains(settings.Body.String(), base64.StdEncoding.EncodeToString(keys[0].Seed())) || strings.Contains(settings.Body.String(), "terminal_signing_key") {
		t.Fatal("settings API exposes the terminal signing key")
	}
}

type terminalFixture struct {
	*securityFixture
	srv          *httptest.Server
	node, server int64
	serverToken  string
	machine      string
}

func newTerminalFixture(t *testing.T) *terminalFixture {
	t.Helper()
	f := &terminalFixture{securityFixture: newSecurityFixture(t), machine: "00112233445566778899aabbccddeeff"}
	ctx := context.Background()
	f.srv = httptest.NewServer(f.s.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") })))
	t.Cleanup(f.srv.Close)
	if _, err := f.p.Exec(ctx, `UPDATE site_settings SET config=config||jsonb_build_object('panel_url',$1::text) WHERE id=1`, f.srv.URL); err != nil {
		t.Fatal(err)
	}
	parentToken := Secret()
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token,token_hash) VALUES($1,$2,$3) RETURNING id", "终端节点", parentToken, Hash(parentToken)).Scan(&f.node); err != nil {
		t.Fatal(err)
	}
	f.serverToken = Secret()
	if err := f.p.QueryRow(ctx, `INSERT INTO nodes(name,token,token_hash,parent_node_id,last_seen,terminal_supported,protocol_version,machine_id,hostname,public_address)
		VALUES('香港 2',$1,$2,$3,now(),true,$4,$5,'edge-2','203.0.113.20') RETURNING id`, f.serverToken, Hash(f.serverToken), f.node, pb.TerminalVersion, f.machine).Scan(&f.server); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", f.server)
		_, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", f.node)
	})
	return f
}

func (f *terminalFixture) path() string {
	return fmt.Sprintf("admin/nodes/%d/servers/%d/terminal", f.node, f.server)
}

func (f *terminalFixture) wsURL(path string) string {
	return strings.Replace(f.srv.URL, "http://", "ws://", 1) + path
}

type openedTerminal struct {
	SessionID  string `json:"session_id"`
	Token      string `json:"token"`
	NodeName   string `json:"node_name"`
	ServerName string `json:"server_name"`
	Hostname   string `json:"hostname"`
	Address    string `json:"address"`
}

func (f *terminalFixture) open(t *testing.T) openedTerminal {
	t.Helper()
	res := f.request(f.admin, f.path(), "POST", map[string]any{})
	securityStatus(t, res, 200)
	var opened openedTerminal
	if err := json.Unmarshal(res.Body.Bytes(), &opened); err != nil || len(opened.SessionID) != 32 || len(opened.Token) != 64 {
		t.Fatalf("opened %s: %v", res.Body.String(), err)
	}
	return opened
}

func TestTerminalOpeningIsRefusedWithReasons(t *testing.T) {
	f := newTerminalFixture(t)
	ctx := t.Context()
	securityStatus(t, f.request(0, f.path(), "POST", map[string]any{}), 401)
	securityStatus(t, f.request(f.user, f.path(), "POST", map[string]any{}), 403)
	// The management API key never opens a root shell.
	securityStatus(t, f.raw(f.admin, f.path(), "POST", "{}", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+Secret()) }), 403)
	securityStatus(t, f.request(f.admin, f.path(), "GET", nil), 405)
	securityStatus(t, f.request(f.admin, fmt.Sprintf("admin/nodes/%d/servers/%d/terminal", f.server, f.server), "POST", map[string]any{}), 404)
	for _, c := range []struct{ change, restore, message string }{
		{"enabled=false", "enabled=true", "已停用"},
		{"last_seen=now()-interval '1 minute'", "last_seen=now()", "离线"},
		{"protocol_version=41", fmt.Sprintf("protocol_version=%d", pb.TerminalVersion), "版本过旧"},
		{"terminal_supported=false", "terminal_supported=true", "未启用终端"},
	} {
		if _, err := f.p.Exec(ctx, "UPDATE nodes SET "+c.change+" WHERE id=$1", f.server); err != nil {
			t.Fatal(err)
		}
		res := f.request(f.admin, f.path(), "POST", map[string]any{})
		if res.Code != 409 || !strings.Contains(res.Body.String(), c.message) {
			t.Errorf("%s: %d %s", c.change, res.Code, res.Body.String())
		}
		if _, err := f.p.Exec(ctx, "UPDATE nodes SET "+c.restore+" WHERE id=$1", f.server); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.p.Exec(ctx, `UPDATE site_settings SET config=config||'{"panel_url":""}' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if res := f.request(f.admin, f.path(), "POST", map[string]any{}); res.Code != 409 || !strings.Contains(res.Body.String(), "面板地址") {
		t.Errorf("no panel URL: %d %s", res.Code, res.Body.String())
	}
}

func TestTerminalSessionThroughThePanel(t *testing.T) {
	f := newTerminalFixture(t)
	ctx := t.Context()
	opened := f.open(t)
	if opened.NodeName != "终端节点" || opened.ServerName != "香港 2" || opened.Hostname != "edge-2" || opened.Address != "203.0.113.20" {
		t.Fatalf("session details %+v", opened)
	}
	// The server's next control message offers the session with a ticket the
	// pinned key verifies for this machine.
	control, err := wsconn.Dial(ctx, f.wsURL("/api/v1/agent/connect"), http.Header{"Authorization": {"Bearer " + f.serverToken}})
	if err != nil {
		t.Fatal(err)
	}
	control.MaxPayloadBytes = MaxControlMessageBytes
	report, _ := proto.Marshal(&pb.AgentMessage{InstanceId: Secret(), ProtocolVersion: pb.CurrentVersion, AgentVersion: "dev", MachineId: f.machine, TerminalSupported: true})
	if err = wsconn.SendBinary(control, report); err != nil {
		t.Fatal(err)
	}
	answer, text, err := wsconn.Receive(control)
	control.Close()
	config := &pb.ControlMessage{}
	if err != nil || text || proto.Unmarshal(answer, config) != nil || len(config.TerminalRequests) != 1 {
		t.Fatalf("control message %q text=%v err=%v", answer, text, err)
	}
	request := config.TerminalRequests[0]
	key, err := f.s.terminalSigningKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := terminal.Verify(key.Public().(ed25519.PublicKey), request.Ticket, time.Now(), f.machine)
	if err != nil || claims.SessionID != opened.SessionID || claims.ServerID != f.server || request.SessionId != opened.SessionID {
		t.Fatalf("ticket %+v: %v", claims, err)
	}
	if want := f.wsURL("/api/v1/agent/terminal/" + opened.SessionID); request.RelayUrl != want {
		t.Fatalf("relay URL %q, want %q", request.RelayUrl, want)
	}
	if expires := time.Unix(claims.Expires, 0); time.Until(expires) > 61*time.Second || time.Until(expires) < 50*time.Second {
		t.Fatalf("ticket expires at %v", expires)
	}
	// Only that server's token attaches the Agent.
	if _, err = wsconn.Dial(ctx, request.RelayUrl, http.Header{"Authorization": {"Bearer " + Secret()}}); err == nil {
		t.Fatal("relay accepted an unknown token")
	}
	var parentToken string
	if err = f.p.QueryRow(ctx, "SELECT token FROM nodes WHERE id=$1", f.node).Scan(&parentToken); err != nil {
		t.Fatal(err)
	}
	if _, err = wsconn.Dial(ctx, request.RelayUrl, http.Header{"Authorization": {"Bearer " + parentToken}}); err == nil {
		t.Fatal("relay accepted another server's token")
	}
	agent, err := wsconn.Dial(ctx, request.RelayUrl, http.Header{"Authorization": {"Bearer " + f.serverToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	// The browser endpoint refuses other sites, other tokens and other users.
	browserURL := f.wsURL("/api/v1/admin/terminal/" + opened.SessionID + "/ws?token=")
	cookie := http.Header{"Cookie": {"nekopass_session_http=" + f.tokens[f.admin]}}
	upgrade, _ := http.NewRequest("GET", f.srv.URL+"/api/v1/admin/terminal/"+opened.SessionID+"/ws?token="+opened.Token, nil)
	for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13",
		"Sec-WebSocket-Key": base64.StdEncoding.EncodeToString(make([]byte, 16)), "Origin": "http://attacker.example", "Cookie": cookie.Get("Cookie")} {
		upgrade.Header.Set(k, v)
	}
	if res, err := http.DefaultClient.Do(upgrade); err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site upgrade: %v %v", res, err)
	}
	if _, err = wsconn.Dial(ctx, browserURL+opened.Token, http.Header{"Cookie": {"nekopass_session_http=" + f.tokens[f.user]}}); err == nil {
		t.Fatal("regular user attached")
	}
	wrong, err := wsconn.Dial(ctx, browserURL+Secret(), cookie)
	if err != nil {
		t.Fatal(err)
	}
	if ev := browserEvent(t, wrong); ev["type"] != "error" {
		t.Fatalf("wrong token answered %v", ev)
	}
	wrong.Close()
	browser, err := wsconn.Dial(ctx, browserURL+opened.Token, cookie)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	if ev := browserEvent(t, browser); ev["type"] != "ready" {
		t.Fatalf("browser event %v", ev)
	}
	if err = wsconn.SendBinary(agent, append([]byte{terminal.FrameOutput}, "# "...)); err != nil {
		t.Fatal(err)
	}
	if data, text := receiveTerminal(t, browser); text || string(data) != "# " {
		t.Fatalf("browser output %q", data)
	}
	if err = wsconn.SendBinary(browser, []byte("hostname\r")); err != nil {
		t.Fatal(err)
	}
	if got := agentFrame(t, agent); !bytes.Equal(got, append([]byte{terminal.FrameInput}, "hostname\r"...)) {
		t.Fatalf("agent input %q", got)
	}
	if err = wsconn.SendBinary(agent, append([]byte{terminal.FrameExit}, "会话已结束"...)); err != nil {
		t.Fatal(err)
	}
	if ev := browserEvent(t, browser); ev["type"] != "exit" || ev["message"] != "会话已结束" {
		t.Fatalf("exit %v", ev)
	}
	// The session is gone; the token cannot attach again.
	again, err := wsconn.Dial(ctx, browserURL+opened.Token, cookie)
	if err != nil {
		t.Fatal(err)
	}
	if ev := browserEvent(t, again); ev["type"] != "error" {
		t.Fatalf("reused token answered %v", ev)
	}
	again.Close()
	// Four sessions per server.
	for range terminalPerServer {
		f.open(t)
	}
	if res := f.request(f.admin, f.path(), "POST", map[string]any{}); res.Code != 429 {
		t.Fatalf("fifth session: %d %s", res.Code, res.Body.String())
	}
}

func TestTerminalPageNeedsTheServerOfTheNode(t *testing.T) {
	f := newTerminalFixture(t)
	get := func(path string, actor int64) int {
		r := httptest.NewRequest("GET", "http://panel.example.test"+path, nil)
		if actor != 0 {
			r.AddCookie(&http.Cookie{Name: "nekopass_session_http", Value: f.tokens[actor]})
		}
		w := httptest.NewRecorder()
		f.s.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") })).ServeHTTP(w, r)
		return w.Code
	}
	page := "/" + f.path()
	if code := get(page, f.admin); code != 200 {
		t.Fatalf("terminal page: %d", code)
	}
	if code := get(page, f.user); code != 403 {
		t.Fatalf("regular user: %d", code)
	}
	if code := get(fmt.Sprintf("/admin/nodes/%d/servers/%d/terminal", f.server, f.node), f.admin); code != 404 {
		t.Fatalf("server of another node: %d", code)
	}
}
