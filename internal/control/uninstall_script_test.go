package control

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallScriptIsServedWithoutASourceBuild(t *testing.T) {
	h := New(nil).Handler(http.NotFoundHandler())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://panel.example.test/uninstall.sh", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d", w.Code)
	}
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: %q %q", w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
	}
	body := w.Body.String()
	if body != uninstallScriptBody || !strings.HasPrefix(body, "#!/usr/bin/env bash") {
		t.Fatal("served script is not the embedded uninstaller")
	}
	for _, expected := range []string{
		"/etc/systemd/system/$SERVICE.service",
		"/var/lib/$SERVICE",
		"/etc/nekopass",
		"/opt/fastn3",
		"nekopassctl",
		"userdel",
		"clocksource=tsc",
		"--service-name",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("uninstaller does not handle %q", expected)
		}
	}
	if strings.Contains(body, "\r") {
		t.Fatal("uninstaller contains carriage returns")
	}
}

func TestUninstallCommandQuotesThePanelAndInstance(t *testing.T) {
	if got, want := uninstallCommand("https://panel.example.test", ""), "bash <(curl -fsSL 'https://panel.example.test/uninstall.sh')"; got != want {
		t.Fatalf("default instance: %q", got)
	}
	if got, want := uninstallCommand("https://panel.example.test", defaultAgentService), "bash <(curl -fsSL 'https://panel.example.test/uninstall.sh')"; got != want {
		t.Fatalf("named default instance: %q", got)
	}
	got := uninstallCommand("https://panel.example.test:8443", "nekopass-agent-a1")
	want := "bash <(curl -fsSL 'https://panel.example.test:8443/uninstall.sh') --service-name 'nekopass-agent-a1'"
	if got != want {
		t.Fatalf("named instance: %q", got)
	}
}

func TestUninstallServiceNamesMatchTheInstaller(t *testing.T) {
	for _, name := range []string{"nekopass-agent", "nekopass-agent-a", "nekopass-agent-node1"} {
		if !uninstallServicePattern.MatchString(name) {
			t.Fatalf("%q should be accepted", name)
		}
	}
	for _, name := range []string{"", "nekopass", "nekopass-agent-", "nekopass-agent-A", "nekopass-agent-a_b", "nekopass-agent-" + strings.Repeat("a", 17), "nekopass-agent-a;rm -rf /"} {
		if uninstallServicePattern.MatchString(name) {
			t.Fatalf("%q should be refused", name)
		}
	}
}

// TestUninstallScriptParses keeps the embedded shell honest: the panel serves
// it to root, so a syntax error would be discovered on a production host.
func TestUninstallScriptParses(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}
	path := filepath.Join(t.TempDir(), "uninstall.sh")
	if err := os.WriteFile(path, []byte(uninstallScriptBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bash, "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("bash -n failed: %v\n%s", err, out)
	}
}
