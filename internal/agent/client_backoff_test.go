package agent

import (
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	bolt "go.etcd.io/bbolt"
)

func TestReconnectBackoffGrowsWithJitterAndResets(t *testing.T) {
	var b reconnectBackoff
	step := reconnectMinDelay
	for attempt := range 12 {
		d := b.delay()
		if d < step/2 || d > step {
			t.Fatalf("attempt %d: delay %v outside [%v, %v]", attempt, d, step/2, step)
		}
		step = min(2*step, reconnectMaxDelay)
	}
	if b.next != reconnectMaxDelay {
		t.Fatalf("backoff stopped at %v, want %v", b.next, reconnectMaxDelay)
	}
	b.reset()
	if d := b.delay(); d > reconnectMinDelay {
		t.Fatalf("delay after reset %v exceeds %v", d, reconnectMinDelay)
	}
	// Jitter spreads simultaneous reconnects instead of aligning them.
	seen := map[time.Duration]bool{}
	for range 20 {
		var fresh reconnectBackoff
		fresh.delay()
		seen[fresh.delay()] = true
	}
	if len(seen) < 2 {
		t.Fatal("reconnect delays carry no jitter")
	}
}

// An unchanged configuration is not rewritten every second, and usage
// acknowledgements are never persisted.
func TestSaveConfigSkipsUnchangedConfiguration(t *testing.T) {
	state, err := OpenState(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	config := &pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}, Rules: []*pb.Rule{{Id: 9, ListenPort: 1234}}}
	if err := state.SaveConfig(config); err != nil {
		t.Fatal(err)
	}
	marker := []byte("unchanged configuration was rewritten")
	overwrite := func() {
		t.Helper()
		if err := state.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("meta")).Put([]byte("config"), marker) }); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() []byte {
		t.Helper()
		var data []byte
		if err := state.db.View(func(tx *bolt.Tx) error {
			data = append([]byte(nil), tx.Bucket([]byte("meta")).Get([]byte("config"))...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return data
	}
	overwrite()
	acked := &pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}, Rules: []*pb.Rule{{Id: 9, ListenPort: 1234}}, AcknowledgedUsage: []*pb.Usage{{UserId: 7, Traffic: 100}}}
	if err := state.SaveConfig(acked); err != nil {
		t.Fatal(err)
	}
	if string(stored()) != string(marker) {
		t.Fatal("configuration differing only in acknowledgements was written again")
	}
	changed := &pb.ControlMessage{Revision: 4, Node: &pb.NodeConfig{NodeId: 1, Enabled: true}, Rules: []*pb.Rule{{Id: 9, ListenPort: 4321}}, AcknowledgedUsage: []*pb.Usage{{UserId: 7, Traffic: 200}}}
	if err := state.SaveConfig(changed); err != nil {
		t.Fatal(err)
	}
	loaded, err := state.Config()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Revision != 4 || len(loaded.Rules) != 1 || loaded.Rules[0].ListenPort != 4321 {
		t.Fatalf("changed configuration not saved: %v", loaded)
	}
	if len(loaded.AcknowledgedUsage) != 0 {
		t.Fatal("usage acknowledgements were persisted")
	}
}

// Terminal tickets and an enrolment credential are one-time and never stored.
func TestSaveConfigLeavesOutOneTimeFields(t *testing.T) {
	state, err := OpenState(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	config := &pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 1, Enabled: true},
		TerminalRequests: []*pb.TerminalRequest{{SessionId: "s", Ticket: "v1.secret", RelayUrl: "wss://panel.example.test/x"}},
		ServerCredential: "server-credential"}
	if err := state.SaveConfig(config); err != nil {
		t.Fatal(err)
	}
	loaded, err := state.Config()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.TerminalRequests) != 0 || loaded.ServerCredential != "" || loaded.Revision != 3 {
		t.Fatalf("stored configuration kept one-time fields: %v", loaded)
	}
	if len(config.TerminalRequests) != 1 || config.ServerCredential == "" {
		t.Fatal("SaveConfig modified the caller's message")
	}
}
