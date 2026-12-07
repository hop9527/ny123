package control

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/nekopass/nekopass/internal/release"
)

func TestNodeUninstallCommandNeedsANodeAndAPanelURL(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	previous := release.Version
	release.Version = testUpdateCommit
	t.Cleanup(func() { release.Version = previous })

	reply := f.request(f.admin, "admin/nodes", "POST", map[string]string{"name": Secret()})
	securityStatus(t, reply, 200)
	var node struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", node.ID) })

	securityStatus(t, f.request(f.admin, "admin/nodes/999999999/uninstall-command", "GET", nil), 404)
	path := fmt.Sprintf("admin/nodes/%d/uninstall-command", node.ID)

	var original []byte
	if err := f.p.QueryRow(ctx, "SELECT config FROM site_settings WHERE id=1").Scan(&original); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.p.Exec(context.Background(), "UPDATE site_settings SET config=$1 WHERE id=1", original)
	})
	setPanelURL := func(panel string) {
		t.Helper()
		v := defaultSettings()
		v.PanelURL = panel
		data, _ := json.Marshal(v)
		if _, err := f.p.Exec(ctx, "UPDATE site_settings SET config=$1 WHERE id=1", data); err != nil {
			t.Fatal(err)
		}
	}

	// Without an HTTPS panel URL the panel cannot name the uninstaller.
	setPanelURL("")
	securityStatus(t, f.request(f.admin, path, "GET", nil), 409)
	// A service name is only accepted in the installer's own form.
	setPanelURL("https://panel.example.test")
	securityStatus(t, f.raw(f.admin, path+"?service=nekopass-agent-Bad_Name", "GET", ""), 400)

	check := func(query, wantService, wantCommand string) {
		t.Helper()
		w := f.raw(f.admin, path+query, "GET", "")
		securityStatus(t, w, 200)
		var answer struct {
			Command string `json:"command"`
			Service string `json:"service"`
			NodeID  int64  `json:"node_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Command != wantCommand || answer.Service != wantService || answer.NodeID != node.ID {
			t.Fatalf("unexpected answer: %+v", answer)
		}
	}
	check("", defaultAgentService, "bash <(curl -fsSL 'https://panel.example.test/uninstall.sh')")
	check("?service=nekopass-agent-a1", "nekopass-agent-a1",
		"bash <(curl -fsSL 'https://panel.example.test/uninstall.sh') --service-name 'nekopass-agent-a1'")
	check("?service=", defaultAgentService, "bash <(curl -fsSL 'https://panel.example.test/uninstall.sh')")
}
