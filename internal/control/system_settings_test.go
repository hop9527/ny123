package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/nekopass/nekopass/internal/release"
)

func TestSourceInstallURLDefaults(t *testing.T) {
	previous := release.Version
	release.Version = testUpdateCommit
	t.Cleanup(func() { release.Version = previous })
	server := New(nil)
	v := defaultSettings()
	v.PanelURL = "https://panel.example.test"
	v.InstallerURL, v.ReleaseBaseURL = release.LegacyInstallerURL, release.LegacyDownloadBase
	req := httptest.NewRequest("GET", "https://admin.example.test/api/v1/admin/nodes/5/install-command", nil)
	if err := server.resolveNodeDownloads(&v, req); err != nil {
		t.Fatal(err)
	}
	base := "https://panel.example.test/downloads/ny123"
	if v.ReleaseBaseURL != base || v.InstallerURL != base+"/"+testUpdateCommit+"/install-agent.sh" || v.AgentVersion != testUpdateCommit {
		t.Fatalf("source installer not pinned to the deployed commit: %v", v.InstallerURL)
	}
	v.InstallerURL, v.ReleaseBaseURL, v.AgentVersion = "https://mirror.example.test/install.sh", "https://mirror.example.test/downloads", "v1.2.3"
	if err := server.resolveNodeDownloads(&v, req); err != nil || v.InstallerURL != "https://mirror.example.test/install.sh" || v.ReleaseBaseURL != "https://mirror.example.test/downloads" || v.AgentVersion != "v1.2.3" {
		t.Fatal("custom mirror or version changed", err)
	}
}

func TestInstallSettingsValidation(t *testing.T) {
	previous := release.Version
	release.Version = testUpdateCommit
	t.Cleanup(func() { release.Version = previous })
	v := defaultSettings()
	if e := validateSettings(v); e != nil {
		t.Fatal(e)
	}
	// Nodes connect through the panel URL: no command without one.
	if _, e := nodePanelURL(v); e == nil || !strings.Contains(e.Error(), "HTTPS 面板地址") {
		t.Fatal("install enabled without a panel URL", e)
	}
	// The direct endpoint is optional.
	v.PanelURL = "https://panel.example.test:8443/"
	if e := validateSettings(v); e != nil || v.AgentHost != "" {
		t.Fatal("settings without a direct endpoint refused", e)
	}
	if panel, e := nodePanelURL(v); e != nil || panel != "https://panel.example.test:8443" {
		t.Fatalf("HTTPS panel URL should be sufficient: %q %v", panel, e)
	}
	v.AgentHost = "panel example"
	if e := validateSettings(v); e == nil || !strings.Contains(e.Error(), "节点直连地址") {
		t.Fatal("invalid direct host accepted", e)
	}
	v.AgentHost = "203.0.113.9"
	if e := validateSettings(v); e != nil {
		t.Fatal(e)
	}
	// A plain-HTTP panel URL is a valid setting, but the installer downloads
	// over HTTPS only, so no node command can be issued for it.
	v.PanelURL = "http://192.0.2.10:8080"
	if e := validateSettings(v); e != nil {
		t.Fatal(e)
	}
	if _, e := nodePanelURL(v); e == nil {
		t.Fatal("node command issued for a plain-HTTP panel URL")
	}
	v.PanelURL = "https://panel.example.test/path"
	if validateSettings(v) == nil {
		t.Fatal("panel subpath accepted")
	}
	// /install.sh only exists on source builds.
	v.PanelURL = "https://panel.example.test"
	release.Version = "dev"
	if _, e := nodePanelURL(v); e == nil || !strings.Contains(e.Error(), "hop9527/ny123") {
		t.Fatal("install enabled without node downloads", e)
	}
}

func TestNormalizePanelURL(t *testing.T) {
	for raw, want := range map[string]string{
		" Https://Panel.Example.TEST/ ":     "https://panel.example.test",
		"https://panel.example.test:8443//": "https://panel.example.test:8443",
		"HTTP://192.0.2.10:8080":            "http://192.0.2.10:8080",
		"":                                  "",
	} {
		if got := normalizePanelURL(raw); got != want {
			t.Errorf("normalizePanelURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestCopyrightNumberValidation(t *testing.T) {
	settings := defaultSettings()
	for _, value := range []string{"", "测试编号-001", strings.Repeat("字", 64)} {
		settings.CopyrightNumber = value
		if err := validateSettings(settings); err != nil {
			t.Fatalf("rejected valid copyright number: %v", err)
		}
	}
	for _, value := range []string{"编号\n001", "编号\u2028001", strings.Repeat("字", 65)} {
		settings.CopyrightNumber = value
		if err := validateSettings(settings); err == nil {
			t.Fatalf("accepted invalid copyright number %q", value)
		}
	}
}

func TestNodeCommandsUseThePanelURL(t *testing.T) {
	panel := "https://ny333.fluxapi.pro"
	if got, want := joinCommand(panel, "fixture-node-key"), `bash <(curl -fsSL 'https://ny333.fluxapi.pro/install.sh') -t 'fixture-node-key' -u 'https://ny333.fluxapi.pro'`; got != want {
		t.Fatalf("install command\n got %s\nwant %s", got, want)
	}
	if got, want := upgradeCommand(panel), `bash <(curl -fsSL 'https://ny333.fluxapi.pro/install.sh') --upgrade-existing -u 'https://ny333.fluxapi.pro'`; got != want {
		t.Fatalf("upgrade command\n got %s\nwant %s", got, want)
	}
	// Values stay single shell words.
	command := joinCommand("https://panel.example.test/x'$(id)", "key")
	if !strings.Contains(command, `-u 'https://panel.example.test/x'"'"'$(id)'`) || strings.Contains(command, "\n") || strings.Contains(command, "sudo") {
		t.Fatal("unsafe command quoting:", command)
	}
}

func TestSettingsKeyAndInstallTicket(t *testing.T) {
	p := testDB(t)
	ctx := context.Background()
	previous := release.Version
	release.Version = testUpdateCommit
	t.Cleanup(func() { release.Version = previous })
	aid, _ := testUser(t, p, 1<<20, 10, true)
	uid, _ := testUser(t, p, 1<<20, 10, false)
	var original []byte
	var originalHash string
	var originalOwner *int64
	p.QueryRow(ctx, "SELECT config,api_key_hash,api_key_user_id FROM site_settings WHERE id=1").Scan(&original, &originalHash, &originalOwner)
	defer p.Exec(ctx, "UPDATE site_settings SET config=$1,api_key_hash=$2,api_key_user_id=$3 WHERE id=1", original, originalHash, originalOwner)
	sessions := map[int64]string{}
	for _, id := range []int64{aid, uid} {
		token := Secret()
		p.Exec(ctx, "INSERT INTO sessions(token_hash,user_id,expires_at) VALUES($1,$2,now()+interval '1 hour')", Hash(token), id)
		sessions[id] = token
	}
	s := New(p)
	h := s.Handler(http.NotFoundHandler())
	request := func(actor int64, path, method string, body any, bearer string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/api/v1/"+path, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		if actor > 0 {
			r.AddCookie(&http.Cookie{Name: "nekopass_session_http", Value: sessions[actor]})
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
	}
	check(request(uid, "admin/settings", "GET", nil, ""), 403)
	settings := defaultSettings()
	settings.SiteName = "Settings fixture"
	settings.CopyrightNumber = "  测试编号-001  "
	settings.PanelURL = "https://panel.example.test:8443"
	settings.AgentHost = "panel.example.test"
	settings.InstallerURL = "https://oss.example.test/install.sh"
	settings.ReleaseBaseURL = "https://oss.example.test/releases"
	check(request(aid, "admin/settings", "PUT", settings, ""), 200)
	checkPublic := func(wantNumber string) {
		t.Helper()
		public := request(0, "site", "GET", nil, "")
		check(public, 200)
		var fields map[string]string
		if err := json.Unmarshal(public.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		number, present := fields["copyright_number"]
		if len(fields) != 2 || fields["site_name"] != settings.SiteName || !present || number != wantNumber {
			t.Fatal("incorrect public site settings")
		}
	}
	checkPublic("测试编号-001")
	legacyBody, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]json.RawMessage
	if err := json.Unmarshal(legacyBody, &legacy); err != nil {
		t.Fatal(err)
	}
	delete(legacy, "copyright_number")
	check(request(aid, "admin/settings", "PUT", legacy, ""), 200)
	checkPublic("测试编号-001")
	settings.CopyrightNumber = ""
	check(request(aid, "admin/settings", "PUT", settings, ""), 200)
	checkPublic("")
	keyResult := request(aid, "admin/settings/api-key", "POST", map[string]string{}, "")
	check(keyResult, 200)
	var key struct {
		Key string `json:"key"`
	}
	json.Unmarshal(keyResult.Body.Bytes(), &key)
	check(request(0, "admin/nodes", "GET", nil, key.Key), 200)
	check(request(0, "rules", "GET", nil, key.Key), 401)
	masked := request(aid, "admin/settings", "GET", nil, "")
	if strings.Contains(masked.Body.String(), key.Key) || strings.Contains(masked.Body.String(), Hash(key.Key)) {
		t.Fatal("secret returned by settings")
	}
	nodeToken := Secret()
	var node int64
	if e := p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,token) VALUES($1,$2,$3) RETURNING id", Secret(), Hash(nodeToken), nodeToken).Scan(&node); e != nil {
		t.Fatal(e)
	}
	defer p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node)
	check(request(aid, "admin/settings/api-key", "POST", map[string]string{"key": nodeToken}, ""), 400)
	// The direct endpoint is optional; nodes connect through the panel URL.
	noDirect := settings
	noDirect.AgentHost = ""
	check(request(aid, "admin/settings", "PUT", noDirect, ""), 200)
	// The connect command installs from this panel's source build.
	previousVersion := release.Version
	release.Version = testUpdateCommit
	defer func() { release.Version = previousVersion }()
	issued := request(aid, "admin/nodes/"+strconv.FormatInt(node, 10)+"/install-command", "POST", map[string]any{}, "")
	check(issued, 200)
	if strings.Contains(issued.Body.String(), key.Key) || strings.Contains(issued.Body.String(), nodeToken) {
		t.Fatal("admin key or server key included in the connect command")
	}
	var issuedCommand struct {
		Command string `json:"command"`
		NodeID  int64  `json:"node_id"`
	}
	if json.Unmarshal(issued.Body.Bytes(), &issuedCommand) != nil || issuedCommand.NodeID != node ||
		!strings.HasPrefix(issuedCommand.Command, "bash <(curl -fsSL 'https://panel.example.test:8443/install.sh') -t '") ||
		!strings.HasSuffix(issuedCommand.Command, "' -u 'https://panel.example.test:8443'") {
		t.Fatal("connect command missing the panel URL", issuedCommand.Command)
	}
	// Insert a known one-time ticket to test redemption without exposing plaintext storage.
	token := Secret()
	data, _ := json.Marshal(settings)
	p.Exec(ctx, "INSERT INTO node_install_tickets(token_hash,node_id,expires_at,config) VALUES($1,$2,now()+interval '10 minutes',$3)", Hash(token), node, data)
	redeemed := request(0, "node-install/redeem", "POST", map[string]string{}, token)
	check(redeemed, 200)
	var result struct {
		Token  string `json:"token"`
		Server string `json:"server"`
	}
	json.Unmarshal(redeemed.Body.Bytes(), &result)
	if result.Token != nodeToken || result.Server != "https://panel.example.test:9443" {
		t.Fatal("bootstrap missing connection data")
	}
	if strings.Contains(redeemed.Body.String(), "sha256") {
		t.Fatal("bootstrap includes removed checksum settings")
	}
	another := Secret()
	p.Exec(ctx, "INSERT INTO node_install_tickets(token_hash,node_id,expires_at,config) VALUES($1,$2,now()+interval '10 minutes',$3)", Hash(another), node, data)
	second := request(0, "node-install/redeem", "POST", map[string]string{}, another)
	check(second, 200)
	var stable struct {
		Token string `json:"token"`
	}
	json.Unmarshal(second.Body.Bytes(), &stable)
	if stable.Token != nodeToken {
		t.Fatal("repeat installation changed visible node key")
	}
	check(request(0, "node-install/redeem", "POST", map[string]string{}, token), 401)
	p.Exec(ctx, "UPDATE nodes SET instance_id='bound-instance' WHERE id=$1", node)
	upgrade := Secret()
	p.Exec(ctx, "INSERT INTO node_install_tickets(token_hash,node_id,expires_at,config) VALUES($1,$2,now()+interval '10 minutes',$3)", Hash(upgrade), node, data)
	check(request(0, "node-install/redeem", "POST", map[string]string{}, upgrade), 409)
	upgraded := request(0, "node-install/redeem", "POST", map[string]string{"current_token": result.Token}, upgrade)
	check(upgraded, 200)
	var again struct {
		Token string `json:"token"`
	}
	json.Unmarshal(upgraded.Body.Bytes(), &again)
	if again.Token != result.Token {
		t.Fatal("upgrade rotated node identity")
	}
	expired := Secret()
	p.Exec(ctx, "INSERT INTO node_install_tickets(token_hash,node_id,expires_at,config) VALUES($1,$2,now()-interval '1 second',$3)", Hash(expired), node, data)
	check(request(0, "node-install/redeem", "POST", map[string]string{}, expired), 401)
	check(request(aid, "admin/settings/api-key", "DELETE", nil, ""), 200)
	check(request(0, "admin/nodes", "GET", nil, key.Key), 401)
}
