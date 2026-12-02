package agent

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
	bolt "go.etcd.io/bbolt"
)

// A credential belongs to the installed token it was issued for: after the
// machine is installed with another connect command it enrols again.
func TestCredentialIsBoundToTheInstalledToken(t *testing.T) {
	state, err := OpenState(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if err = state.SaveCredential("server-credential-1", "node-join-token-1"); err != nil {
		t.Fatal(err)
	}
	if got, err := state.Credential("node-join-token-1"); err != nil || got != "server-credential-1" {
		t.Fatalf("credential for its token: %q %v", got, err)
	}
	if got, _ := state.Credential("node-join-token-2"); got != "" {
		t.Fatalf("credential used with another installed token: %q", got)
	}
	if err = state.SaveCredential("", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := state.Credential("node-join-token-1"); got != "" {
		t.Fatalf("removed credential still returned: %q", got)
	}
}

// openWithAccounting returns a closed state at path that holds a user, a
// rule counter and a stored configuration.
func openWithAccounting(t *testing.T, path string) string {
	t.Helper()
	state, err := OpenState(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = state.SaveUser(424242, DiskUser{Issued: 1000, Spent: 100, Traffic: 80, Charged: 80, Metered: true}); err != nil {
		t.Fatal(err)
	}
	if err = state.SaveConfig(&pb.ControlMessage{Revision: 3, Node: &pb.NodeConfig{NodeId: 7, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	instance := state.Instance
	if pending, _ := state.RestorePending(); pending {
		t.Fatal("configured state still waits for a restore")
	}
	state.Close()
	return instance
}

// checkReset opens the state at path and checks that its accounting was
// archived to exactly one backup named after reason and emptied, keeping the
// instance.
func checkReset(t *testing.T, path, reason, instance string) *State {
	t.Helper()
	state, err := OpenState(path)
	if err != nil {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(path + ".before-" + reason + "-*")
	if len(backups) != 1 {
		t.Fatalf("backups %v", backups)
	}
	users, _ := state.LoadUsers()
	config, _ := state.Config()
	pending, _ := state.RestorePending()
	if len(users) != 0 || config.Node != nil || !pending || state.Instance != instance {
		t.Fatalf("state not reset: users %v, config %v, restore pending %v, instance kept %v", users, config, pending, state.Instance == instance)
	}
	// The archive holds the previous accounting.
	archived, err := OpenState(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	defer archived.Close()
	if users, _ := archived.LoadUsers(); len(users) != 1 {
		t.Fatalf("archive lost the accounting: %v", users)
	}
	return state
}

// Joining a new server while holding another server's accounting stores the
// credential with a reset request; the next start archives and empties the
// state before the engine runs, keeping the instance and the credential.
func TestJoiningANewServerResetsTheStateAtTheNextStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	instance := openWithAccounting(t, path)
	state, err := OpenState(path)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := state.HasAccounting(); err != nil || !held {
		t.Fatalf("accounting not detected: %v %v", held, err)
	}
	if err = state.SaveCredentialForNewServer("new-server-credential", "node-join-token"); err != nil {
		t.Fatal(err)
	}
	// Nothing is archived while the running configuration still records.
	if users, _ := state.LoadUsers(); len(users) != 1 {
		t.Fatal("accounting emptied before the restart")
	}
	state.Close()
	state = checkReset(t, path, "join", instance)
	if got, _ := state.Credential("node-join-token"); got != "new-server-credential" {
		t.Fatalf("credential after the reset: %q", got)
	}
	if held, _ := state.HasAccounting(); held {
		t.Fatal("reset state still holds accounting")
	}
	state.Close()
	// The request is done: the next start keeps the state.
	state = checkReset(t, path, "join", instance)
	state.Close()
}

// The installer leaves a marker when it installs the machine with another
// token; the next start archives the accounting the same way.
func TestInstallerMarkerResetsTheStateAtTheNextStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	instance := openWithAccounting(t, path)
	if err := os.WriteFile(path+resetMarkerSuffix, nil, 0600); err != nil {
		t.Fatal(err)
	}
	state := checkReset(t, path, "reconfigure", instance)
	state.Close()
	if _, err := os.Stat(path + resetMarkerSuffix); !os.IsNotExist(err) {
		t.Fatalf("marker left behind: %v", err)
	}
	state = checkReset(t, path, "reconfigure", instance)
	state.Close()
}

// A credential stored by an Agent from before credentials named their
// token keeps working after the update; installing another token removes it.
func TestCredentialStoredBeforeTheBindingIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	state, err := OpenState(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = state.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("meta")).Put([]byte("credential"), []byte("legacy-server-credential"))
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := state.Credential("node-join-token"); err != nil || got != "legacy-server-credential" {
		t.Fatalf("legacy credential: %q %v", got, err)
	}
	// It is now bound to the token it was used with.
	if got, _ := state.Credential("other-join-token"); got != "" {
		t.Fatalf("legacy credential used with another token: %q", got)
	}
	state.Close()
	// The installer's marker for a new token removes it with the accounting.
	if err = os.WriteFile(path+resetMarkerSuffix, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if state, err = OpenState(path); err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if got, _ := state.StoredCredential(); got != "" {
		t.Fatalf("credential of the previous token kept: %q", got)
	}
}
