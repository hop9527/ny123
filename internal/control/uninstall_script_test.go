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
		// A stopped unit is not proof the process is gone; the agent must be
		// terminated and a survivor must fail the run.
		"kill -TERM",
		"kill -KILL",
		"pgrep -u",
		"/proc/[0-9]*",
		"processes still running after SIGKILL",
		`exit "$((FAILED ? 1 : 0))"`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("uninstaller does not handle %q", expected)
		}
	}
	if strings.Contains(body, "\r") {
		t.Fatal("uninstaller contains carriage returns")
	}
	// Detecting a unit must not go through list-unit-files: it can report
	// nothing and used to make stop_unit return without stopping anything.
	if strings.Contains(body, "list-unit-files") {
		t.Fatal("uninstaller still gates on list-unit-files")
	}
	// The updater can restart the agent, so it has to be stopped first.
	order := strings.Index(body, `STOP_ORDER=("$SERVICE-update.path"`)
	stopUse := strings.Index(body, `for unit in "${STOP_UNITS[@]}"; do stop_unit`)
	kill := strings.Index(body, `terminate_pids "$(pids_of_instance)"`)
	removePrograms := strings.Index(body, `remove_tree "/opt/$INSTANCE"`)
	if order < 0 || stopUse < order || kill < stopUse || removePrograms < kill {
		t.Fatalf("order: stop_order=%d stop=%d kill=%d remove=%d", order, stopUse, kill, removePrograms)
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

// TestUninstallKillBackstopStopsAProcess runs the shipped terminate_pids code
// against real processes: one that exits on SIGTERM and one that ignores it.
// This is the regression test for an uninstall that returned "success" while
// the agent kept running.
func TestUninstallKillBackstopStopsAProcess(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}
	body := uninstallScriptBody
	start := strings.Index(body, "pids_alive() {")
	dry := strings.Index(body, `log "Dry run: service=`)
	if start < 0 || dry < start {
		t.Fatal("cannot locate the kill helpers in the uninstaller")
	}
	end := strings.LastIndex(body[:dry], "if ((DRY_RUN)); then")
	if end < start {
		t.Fatal("cannot locate the end of the kill helpers")
	}
	dir := t.TempDir()
	helper := filepath.Join(dir, "kill.sh")
	script := "set -Eeuo pipefail\nSERVICE=nekopass-agent\nDRY_RUN=0\nFOUND=0\nFAILED=0\n" +
		"log() { printf '[nekopass] %s\\n' \"$*\"; }\n" +
		body[start:end] +
		"\nterminate_pids \"$1\"\necho \"failed=$FAILED\"\n"
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	harness := "set -u\n" +
		"sleep 300 &\npid=$!\n" +
		"bash '" + helper + "' \"$pid\"\n" +
		"if kill -0 \"$pid\" 2>/dev/null; then echo RESULT=alive; else echo RESULT=dead; fi\n" +
		"bash -c 'trap \"\" TERM; exec sleep 300' &\npid2=$!\nsleep 0.5\n" +
		"bash '" + helper + "' \"$pid2\"\n" +
		"if kill -0 \"$pid2\" 2>/dev/null; then echo RESULT2=alive; else echo RESULT2=dead; fi\n"
	harnessPath := filepath.Join(dir, "kill_test.sh")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bash, harnessPath).CombinedOutput()
	got := string(out)
	if err != nil {
		t.Fatalf("harness failed: %v\n%s", err, got)
	}
	for _, want := range []string{"failed=0", "RESULT=dead", "RESULT2=dead", "ignored SIGTERM"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in output:\n%s", want, got)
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
