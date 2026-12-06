package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/nekopass/nekopass/internal/control"
	pb "github.com/nekopass/nekopass/internal/protocol"
	bolt "go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type State struct {
	db       *bolt.DB
	Instance string
	// savedConfig is the encoding most recently written by SaveConfig. Apply
	// runs it every second, and the configuration rarely changes.
	savedConfig []byte
}
type DiskUser struct {
	Metered        bool
	Charged        int64
	ChargeFraction int64
	Epoch          int64
	Issued         int64
	Spent          int64
	Released       int64
	Traffic        int64
	UnlimitedSpent int64
}

func OpenState(path string) (*State, error) {
	db, e := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if e != nil {
		return nil, e
	}
	s := &State{db: db}
	reset := ""
	e = db.Update(func(tx *bolt.Tx) error {
		for _, n := range []string{"meta", "users", "rules", "retired_users", "handshake_replay", "handshake_replay_expiry", "forgotten_rules"} {
			if _, e := tx.CreateBucketIfNotExists([]byte(n)); e != nil {
				return e
			}
		}
		reset = resetReason(tx, path)
		b := tx.Bucket([]byte("meta"))
		s.Instance = string(b.Get([]byte("instance")))
		if s.Instance == "" {
			s.Instance = control.Secret()
			if e := b.Put([]byte("restore_pending"), []byte("1")); e != nil {
				return e
			}
			return b.Put([]byte("instance"), []byte(s.Instance))
		}
		if b.Get([]byte("config")) == nil && tx.Bucket([]byte("users")).Stats().KeyN == 0 && tx.Bucket([]byte("rules")).Stats().KeyN == 0 && tx.Bucket([]byte("retired_users")).Stats().KeyN == 0 {
			return b.Put([]byte("restore_pending"), []byte("1"))
		}
		return nil
	})
	if e == nil && reset != "" {
		// Accounting of a server this machine no longer belongs to would be
		// refused for its new one.
		var backup string
		if backup, e = resetAccounting(db, path, reset); e == nil {
			slog.Warn("archived the previous server's accounting; restoring this server's state from the panel", "reason", reset, "backup", backup)
		}
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return s, nil
}
func (s *State) Close() error { return s.db.Close() }
func (s *State) Config() (*pb.ControlMessage, error) {
	c := &pb.ControlMessage{}
	e := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("meta")).Get([]byte("config"))
		if b == nil {
			return nil
		}
		return proto.Unmarshal(b, c)
	})
	return c, e
}

// SaveConfig persists the configuration for restarts without the panel. It is
// called after every exchange and skips the disk write when nothing changed.
// Callers must not invoke it concurrently.
func (s *State) SaveConfig(c *pb.ControlMessage) error {
	data, e := storedConfig(c)
	if e != nil {
		return e
	}
	if s.savedConfig != nil && bytes.Equal(data, s.savedConfig) {
		return nil
	}
	e = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("meta"))
		if c.Node != nil || len(c.Users) > 0 || len(c.Rules) > 0 {
			if err := b.Delete([]byte("restore_pending")); err != nil {
				return err
			}
		}
		return b.Put([]byte("config"), data)
	})
	if e == nil {
		s.savedConfig = data
	}
	return e
}

// storedConfig encodes c as it is saved. The one-shot state restore and the
// usage acknowledgements belong to the exchange that carried them, and the
// users bucket already keeps each user's issued allowance, which the panel
// raises whenever an active user uses up a block. Leaving them out keeps the
// encoding stable while only allowance moves. c itself is not modified.
func storedConfig(c *pb.ControlMessage) ([]byte, error) {
	saved := &pb.ControlMessage{}
	src, dst := c.ProtoReflect(), saved.ProtoReflect()
	src.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		dst.Set(field, value)
		return true
	})
	dst.SetUnknown(src.GetUnknown())
	saved.StateRestore = nil
	saved.AcknowledgedUsage = nil
	saved.ForgetRuleUsage = nil
	// A diagnosis is one-off work for the session that carried it.
	saved.RuleDiagnostic = nil
	// One-time terminal tickets and an enrolment credential belong to the
	// exchange that carried them.
	saved.TerminalRequests = nil
	saved.ServerCredential = ""
	if len(c.Users) > 0 {
		saved.Users = make([]*pb.UserPolicy, len(c.Users))
		for i, p := range c.Users {
			if p.Issued != 0 {
				p = proto.Clone(p).(*pb.UserPolicy)
				p.Issued = 0
			}
			saved.Users[i] = p
		}
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(saved)
}

func (s *State) LoadUsers() (map[int64]DiskUser, error) {
	out := map[int64]DiskUser{}
	e := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("users")).ForEach(func(k, v []byte) error {
			id, e := strconv.ParseInt(string(k), 10, 64)
			if e != nil {
				return e
			}
			var d DiskUser
			if e = json.Unmarshal(v, &d); e != nil {
				return e
			}
			if !d.Metered {
				d.Charged = d.Traffic
				d.Metered = true
			}
			if d.Charged < 0 || d.ChargeFraction < 0 || d.ChargeFraction >= 10000 || d.UnlimitedSpent < 0 || d.Traffic < 0 || d.Spent > math.MaxInt64-d.UnlimitedSpent || d.Charged > d.Spent+d.UnlimitedSpent || d.Spent < 0 || d.Released < 0 || d.Issued < d.Spent || d.Issued-d.Spent < d.Released {
				return errors.New("corrupt quota state")
			}
			out[id] = d
			return nil
		})
	})
	return out, e
}
func (s *State) SaveUser(id int64, d DiskUser) error {
	data, e := json.Marshal(d)
	if e != nil {
		return e
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("users"))
		key := []byte(strconv.FormatInt(id, 10))
		if old := b.Get(key); old != nil {
			var previous DiskUser
			if e := json.Unmarshal(old, &previous); e != nil {
				return e
			}
			if d.Epoch < previous.Epoch {
				return errors.New("refusing stale current-period state")
			}
			if d.Epoch > previous.Epoch {
				if e := tx.Bucket([]byte("retired_users")).Put([]byte(epochKey(id, previous.Epoch)), old); e != nil {
					return e
				}
			}
		}
		return b.Put(key, data)
	})
}

func epochKey(id, epoch int64) string {
	return strconv.FormatInt(id, 10) + ":" + strconv.FormatInt(epoch, 10)
}
func (s *State) LoadRetired() (map[string]DiskUser, error) {
	out := map[string]DiskUser{}
	e := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("retired_users")).ForEach(func(k, v []byte) error {
			var d DiskUser
			if e := json.Unmarshal(v, &d); e != nil {
				return e
			}
			if !d.Metered {
				d.Charged = d.Traffic
				d.Metered = true
			}
			out[string(k)] = d
			return nil
		})
	})
	return out, e
}
func (s *State) DropRetired(key string) error {
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("retired_users")).Delete([]byte(key)) })
}
func (s *State) LoadRules() (map[int64]int64, error) {
	out := map[int64]int64{}
	e := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("rules")).ForEach(func(k, v []byte) error {
			id, e := strconv.ParseInt(string(k), 10, 64)
			if e != nil {
				return e
			}
			n, e := strconv.ParseInt(string(v), 10, 64)
			out[id] = n
			return e
		})
	})
	return out, e
}
func (s *State) SaveRules(values map[int64]int64) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("rules"))
		for id, n := range values {
			if e := b.Put([]byte(strconv.FormatInt(id, 10)), []byte(strconv.FormatInt(n, 10))); e != nil {
				return e
			}
		}
		return nil
	})
}

// ForgetRules moves the counters of deleted rules out of the rules bucket,
// which is loaded and reported, into one that is only read back by
// ReviveRule.
func (s *State) ForgetRules(values map[int64]int64) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		rules, forgotten := tx.Bucket(rulesBucket), tx.Bucket(forgottenRulesBucket)
		for id, n := range values {
			key := []byte(strconv.FormatInt(id, 10))
			if err := forgotten.Put(key, []byte(strconv.FormatInt(n, 10))); err != nil {
				return err
			}
			if err := rules.Delete(key); err != nil {
				return err
			}
		}
		return nil
	})
}

// ReviveRule returns the last value of a forgotten counter, moving it back to
// the rules bucket, or 0 if the rule was never forgotten.
func (s *State) ReviveRule(id int64) (int64, error) {
	key := []byte(strconv.FormatInt(id, 10))
	var stored []byte
	if err := s.db.View(func(tx *bolt.Tx) error {
		stored = append([]byte(nil), tx.Bucket(forgottenRulesBucket).Get(key)...)
		return nil
	}); err != nil || len(stored) == 0 {
		return 0, err
	}
	n, err := strconv.ParseInt(string(stored), 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("corrupt forgotten rule counter")
	}
	return n, s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(rulesBucket).Put(key, stored); err != nil {
			return err
		}
		return tx.Bucket(forgottenRulesBucket).Delete(key)
	})
}

func (s *State) Checkpoint(users map[int64]DiskUser, rules map[int64]int64) error {
	return s.checkpoint(users, rules, nil)
}

// checkpoint writes the values that differ from the stored ones and skips the
// commit, with its two fdatasync calls, when none do. Every other writer of
// these buckets holds the engine or account locks the caller holds, so nothing
// changes between the comparison and the commit.
func (s *State) checkpoint(users map[int64]DiskUser, rules map[int64]int64, retired map[string]DiskUser) error {
	type put struct{ bucket, key, value []byte }
	var puts []put
	e := s.db.View(func(tx *bolt.Tx) error {
		changed := func(bucket []byte, key, value []byte) {
			if !bytes.Equal(tx.Bucket(bucket).Get(key), value) {
				puts = append(puts, put{bucket, key, value})
			}
		}
		for id, d := range users {
			data, e := json.Marshal(d)
			if e != nil {
				return e
			}
			changed(usersBucket, []byte(strconv.FormatInt(id, 10)), data)
		}
		for id, n := range rules {
			changed(rulesBucket, []byte(strconv.FormatInt(id, 10)), []byte(strconv.FormatInt(n, 10)))
		}
		for key, d := range retired {
			data, e := json.Marshal(d)
			if e != nil {
				return e
			}
			changed(retiredBucket, []byte(key), data)
		}
		return nil
	})
	if e != nil || len(puts) == 0 {
		return e
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		for _, p := range puts {
			if e := tx.Bucket(p.bucket).Put(p.key, p.value); e != nil {
				return e
			}
		}
		return nil
	})
}

var (
	usersBucket          = []byte("users")
	rulesBucket          = []byte("rules")
	retiredBucket        = []byte("retired_users")
	forgottenRulesBucket = []byte("forgotten_rules")
)
