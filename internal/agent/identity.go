package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"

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
	// terminalKey is the panel key the installer pinned for the helper; the
	// Agent checks terminal requests with it before connecting anything.
	terminalKey string
}

var credentialPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

// SetIdentity configures the machine details sent with every report and the
// terminal helper's socket and pinned key. Call it before Run.
func (e *Engine) SetIdentity(connectHost, terminalSocket, terminalKey string) {
	e.identity = agentIdentity{connectHost: cleanConnectHost(connectHost), terminalSocket: terminalSocket, terminalKey: terminalKey,
		machineID: readMachineID("/etc/machine-id")}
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

// credentialDigest identifies the installed token a credential was issued
// for, without storing the token a second time.
func credentialDigest(installed string) []byte {
	sum := sha256.Sum256([]byte("nekopass-credential\n" + installed))
	return []byte(hex.EncodeToString(sum[:]))
}

// Credential returns the server credential the panel issued when this
// machine joined a node with installed, the installed join token. It is ""
// when there is none or when it was issued for another installed token: a
// machine installed with a new token enrols with that token again. A
// credential stored before credentials named their token is taken as issued
// for installed: an installation with another token resets the state, which
// removes it (see resetAccounting).
func (s *State) Credential(installed string) (string, error) {
	var token string
	err := s.db.Update(func(tx *bolt.Tx) error {
		meta := tx.Bucket([]byte("meta"))
		stored := meta.Get([]byte("credential"))
		switch issuedFor := meta.Get([]byte("credential_for")); {
		case len(stored) == 0:
		case issuedFor == nil:
			token = string(stored)
			return meta.Put([]byte("credential_for"), credentialDigest(installed))
		case bytes.Equal(issuedFor, credentialDigest(installed)):
			token = string(stored)
		}
		return nil
	})
	if err != nil || !credentialPattern.MatchString(token) {
		return "", err
	}
	return token, nil
}

// StoredCredential returns the stored server credential whatever installed
// token it was issued for, or "".
func (s *State) StoredCredential() (string, error) {
	var token string
	err := s.db.View(func(tx *bolt.Tx) error {
		token = string(tx.Bucket([]byte("meta")).Get([]byte("credential")))
		return nil
	})
	return token, err
}

// SaveCredential stores the server credential issued for the installed
// token; "" removes it.
func (s *State) SaveCredential(token, installed string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putCredential(tx.Bucket([]byte("meta")), token, installed)
	})
}

func putCredential(meta *bolt.Bucket, token, installed string) error {
	if token == "" {
		if err := meta.Delete([]byte("credential_for")); err != nil {
			return err
		}
		return meta.Delete([]byte("credential"))
	}
	if err := meta.Put([]byte("credential_for"), credentialDigest(installed)); err != nil {
		return err
	}
	return meta.Put([]byte("credential"), []byte(token))
}

// ErrStateReset ends Run after the Agent joined a new server while holding
// accounting from a previous one. The next start archives that accounting
// before anything is forwarded (see OpenState) and restores the new server's
// baselines from the panel.
var ErrStateReset = errors.New("joined a new server: restart the Agent to archive the previous server's accounting and restore from the panel")

// HasAccounting reports whether the state holds accounting or a stored
// configuration from a server.
func (s *State) HasAccounting() (bool, error) {
	found := false
	err := s.db.View(func(tx *bolt.Tx) error {
		for _, name := range accountingBuckets {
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

// SaveCredentialForNewServer stores the credential of a server this machine
// was not bound to before, together with the request to archive and empty
// the accounting it holds at the next start. One transaction keeps them
// together: a crash in between leaves neither, and the machine joins again.
func (s *State) SaveCredentialForNewServer(token, installed string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		meta := tx.Bucket([]byte("meta"))
		if err := putCredential(meta, token, installed); err != nil {
			return err
		}
		return meta.Put([]byte("reset_pending"), []byte("join"))
	})
}

// accountingBuckets hold usage and configuration that belong to one server.
var accountingBuckets = []string{"users", "rules", "retired_users", "forgotten_rules"}

// resetMarkerSuffix names the file next to the state that the installer
// creates when this machine is installed with another token: the next start
// archives the accounting it holds, as after joining a new server.
const resetMarkerSuffix = ".reset"

// resetReason is why the state at path must be archived and emptied before
// use: "join" (Run joined a new server), "reconfigure" (the installer's
// marker) or "".
func resetReason(tx *bolt.Tx, path string) string {
	if reason := string(tx.Bucket([]byte("meta")).Get([]byte("reset_pending"))); reason != "" {
		return reason
	}
	if _, err := os.Lstat(path + resetMarkerSuffix); err == nil {
		return "reconfigure"
	}
	return ""
}

// resetAccounting copies the state to <path>.before-<reason>-<time>, then
// empties its accounting and stored configuration and marks it for a restore
// from the panel. The instance, credential, endpoints and update state stay.
// It runs before the engine opens, so nothing is forwarded or recorded while
// it runs; a failure leaves the request in place for the next start.
func resetAccounting(db *bolt.DB, path, reason string) (string, error) {
	backup := path + ".before-" + reason + "-" + time.Now().UTC().Format("20060102T150405Z")
	if err := db.View(func(tx *bolt.Tx) error { return tx.CopyFile(backup, 0600) }); err != nil {
		return "", err
	}
	// The archive is the state as it was: put back in place, it must not be
	// reset again.
	if err := clearResetRequest(backup); err != nil {
		return "", err
	}
	err := db.Update(func(tx *bolt.Tx) error {
		for _, name := range accountingBuckets {
			if err := tx.DeleteBucket([]byte(name)); err != nil {
				return err
			}
			if _, err := tx.CreateBucket([]byte(name)); err != nil {
				return err
			}
		}
		meta := tx.Bucket([]byte("meta"))
		keys := []string{"config", "reset_pending"}
		if reason == "reconfigure" {
			// Installed with another token: the credential belongs to the
			// server of the previous one.
			keys = append(keys, "credential", "credential_for")
		}
		for _, key := range keys {
			if err := meta.Delete([]byte(key)); err != nil {
				return err
			}
		}
		return meta.Put([]byte("restore_pending"), []byte("1"))
	})
	if err != nil {
		return "", err
	}
	if err = os.Remove(path + resetMarkerSuffix); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return backup, nil
}

func clearResetRequest(path string) error {
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		if meta := tx.Bucket([]byte("meta")); meta != nil {
			return meta.Delete([]byte("reset_pending"))
		}
		return nil
	})
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	return err
}
