package agent

import (
	"errors"
	"os"
	"regexp"
	"strings"

	pb "github.com/nekopass/nekopass/internal/protocol"
	bolt "go.etcd.io/bbolt"
)

// agentIdentity is what an Agent tells the panel about its machine in every
// report, besides its usage.
type agentIdentity struct {
	// connectHost is the address ingress nodes should use for this server
	// (installer --connect-host), used when the server joins a node.
	connectHost string
	// machineID binds terminal tickets to this machine.
	machineID string
	// terminalSocket is the root terminal helper's socket.
	terminalSocket string
}

var credentialPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

// SetIdentity configures the machine details sent with every report. Call it
// before Run.
func (e *Engine) SetIdentity(connectHost, terminalSocket string) {
	e.identity = agentIdentity{connectHost: cleanConnectHost(connectHost), terminalSocket: terminalSocket, machineID: readMachineID("/etc/machine-id")}
}

func cleanConnectHost(v string) string {
	v = strings.Trim(strings.TrimSpace(v), "[]")
	if v == "" || len(v) > 253 || strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r == '/' || r == '\\' || r > '~' }) {
		return ""
	}
	return v
}

func readMachineID(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	id := strings.ToLower(strings.TrimSpace(string(data)))
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return ""
	}
	return id
}

// fillIdentity adds the machine details to a report.
func (e *Engine) fillIdentity(r *pb.AgentMessage) {
	if name, err := os.Hostname(); err == nil && len(name) <= 253 {
		r.Hostname = name
	}
	r.ConnectHost = e.identity.connectHost
	r.MachineId = e.identity.machineID
	if path := e.identity.terminalSocket; path != "" {
		info, err := os.Stat(path)
		r.TerminalSupported = err == nil && info.Mode()&os.ModeSocket != 0
	}
}

// Credential returns the server credential the panel issued when this
// machine joined a node with the node's join token, or "".
func (s *State) Credential() (string, error) {
	var token string
	err := s.db.View(func(tx *bolt.Tx) error {
		token = string(tx.Bucket([]byte("meta")).Get([]byte("credential")))
		return nil
	})
	if err != nil || !credentialPattern.MatchString(token) {
		return "", err
	}
	return token, nil
}

// SaveCredential stores the server credential; "" removes it.
func (s *State) SaveCredential(token string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		meta := tx.Bucket([]byte("meta"))
		if token == "" {
			return meta.Delete([]byte("credential"))
		}
		return meta.Put([]byte("credential"), []byte(token))
	})
}

// ErrStateReset ends Run after the Agent archived the accounting it kept
// from a previous server: the process must start again with a clean engine,
// which restores its baselines from the panel.
var ErrStateReset = errors.New("joined a new server: local accounting archived; restart the Agent to restore from the panel")

// HasAccounting reports whether the state holds accounting or a stored
// configuration from a server.
func (s *State) HasAccounting() (bool, error) {
	found := false
	err := s.db.View(func(tx *bolt.Tx) error {
		for _, name := range []string{"users", "rules", "retired_users", "forgotten_rules"} {
			if k, _ := tx.Bucket([]byte(name)).Cursor().First(); k != nil {
				found = true
				return nil
			}
		}
		// A fresh Agent stores the empty configuration it starts with.
		found = len(tx.Bucket([]byte("meta")).Get([]byte("config"))) > 0
		return nil
	})
	return found, err
}

// ResetForNewServer copies the state to backup, then empties its accounting
// and stored configuration and marks it for a restore from the panel. The
// instance, credential, endpoints and update state stay.
func (s *State) ResetForNewServer(backup string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.CopyFile(backup, 0600); err != nil {
			return err
		}
		for _, name := range []string{"users", "rules", "retired_users", "forgotten_rules"} {
			if err := tx.DeleteBucket([]byte(name)); err != nil {
				return err
			}
			if _, err := tx.CreateBucket([]byte(name)); err != nil {
				return err
			}
		}
		meta := tx.Bucket([]byte("meta"))
		if err := meta.Delete([]byte("config")); err != nil {
			return err
		}
		return meta.Put([]byte("restore_pending"), []byte("1"))
	})
}

// Path is the state file's path.
func (s *State) Path() string { return s.db.Path() }
