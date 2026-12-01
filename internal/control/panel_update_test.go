package control

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nekopass/nekopass/internal/release"
)

func TestPanelUpdatesRequireAdminLatestVersionAndSingleTask(t *testing.T) {
	f := newSecurityFixture(t)
	dir := t.TempDir()
	f.s.SetPanelUpdateDirectory(dir)
	previous := release.Version
	release.Version = "1111111111111111111111111111111111111111"
	defer func() { release.Version = previous }()
	f.s.releaseChecked = time.Now()
	f.s.releaseInfo = release.Info{Version: "2222222222222222222222222222222222222222"}
	path := "admin/updates/panel"
	request := map[string]string{"version": "2222222222222222222222222222222222222222"}
	securityStatus(t, f.request(0, path, "POST", request), 401)
	securityStatus(t, f.request(f.user, path, "GET", nil), 403)
	securityStatus(t, f.request(f.user, path, "POST", request), 403)
	securityStatus(t, f.request(f.admin, path, "POST", request), 409)
	if e := os.WriteFile(filepath.Join(dir, "source-update-ready"), []byte("systemd"), 0600); e != nil {
		t.Fatal(e)
	}
	securityStatus(t, f.request(f.admin, path, "POST", map[string]string{"version": "2222222222222222222222222222222222222222;id"}), 400)
	securityStatus(t, f.request(f.admin, path, "POST", map[string]string{"version": "3333333333333333333333333333333333333333"}), 409)
	securityStatus(t, f.request(f.admin, path, "POST", map[string]any{"version": "2222222222222222222222222222222222222222", "command": "id"}), 400)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := f.request(f.admin, path, "POST", request)
			if w.Code == 202 {
				successes.Add(1)
			} else if w.Code != 409 {
				t.Errorf("unexpected update status %d", w.Code)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("duplicate update tasks accepted", successes.Load())
	}
	var task panelUpdateTask
	if !readUpdateFile(filepath.Join(dir, "source-update-task.json"), &task) || task.ActorID != f.admin || task.State != "queued" {
		t.Fatal("missing durable task")
	}
	var queued map[string]any
	data, e := os.ReadFile(filepath.Join(dir, "source-update-request.json"))
	if e != nil || json.Unmarshal(data, &queued) != nil || len(queued) != 2 || queued["version"] != "2222222222222222222222222222222222222222" {
		t.Fatal("invalid helper request", e)
	}
	result, _ := json.Marshal(map[string]any{"generation": task.Generation, "version": task.Version, "state": "completed"})
	os.WriteFile(filepath.Join(dir, "source-update-result.json"), result, 0600)
	if f.s.currentPanelUpdate().State != "failed" {
		t.Fatal("wrong binary version reported success")
	}
	release.Version = "2222222222222222222222222222222222222222"
	if f.s.currentPanelUpdate().State != "completed" {
		t.Fatal("completed helper update not recognized")
	}
	securityStatus(t, f.request(f.admin, path, "POST", request), 409)
}

func TestPanelUpdateStatusIgnoresForeignResultsAndTimesOut(t *testing.T) {
	s := New(nil)
	dir := t.TempDir()
	s.SetPanelUpdateDirectory(dir)
	task := panelUpdateTask{Generation: 1, Version: "2222222222222222222222222222222222222222", State: "queued", RequestedAt: time.Now()}
	data, _ := json.Marshal(task)
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("source-update-task.json", data)
	write("source-update-result.json", []byte(`{"generation":2,"version":"2222222222222222222222222222222222222222","state":"completed"}`))
	if got := s.currentPanelUpdate(); got == nil || got.State != "queued" {
		t.Fatalf("pending task after a foreign helper result: %+v", got)
	}
	task.RequestedAt = time.Now().Add(-61 * time.Minute)
	data, _ = json.Marshal(task)
	write("source-update-task.json", data)
	if got := s.currentPanelUpdate(); got == nil || got.State != "failed" {
		t.Fatalf("stale task did not time out: %+v", got)
	}
}
