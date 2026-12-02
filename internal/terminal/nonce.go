package terminal

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// nonceRetention is how long a used nonce is remembered. It must exceed
// MaxTicketLifetime: by the time a record is pruned its ticket has expired.
const nonceRetention = 10 * time.Minute

// NonceStore records used ticket nonces as files in a directory only the
// helper's user can write (by default /run/<service>-terminal-nonces). Files
// are created with O_EXCL, so of two helpers presenting the same ticket at
// once exactly one succeeds.
type NonceStore struct {
	Dir string
}

// Use consumes a nonce. It fails with ErrTicketUsed if the nonce was used
// before.
func (s NonceStore) Use(nonce string, now time.Time) error {
	if !hex32.MatchString(nonce) {
		return ErrTicketInvalid
	}
	if err := s.prepare(); err != nil {
		return err
	}
	s.prune(now)
	f, err := os.OpenFile(filepath.Join(s.Dir, nonce), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return ErrTicketUsed
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// prepare creates the directory, or checks that an existing one is a private
// directory of this user: another user able to remove records could replay
// tickets.
func (s NonceStore) prepare() error {
	if err := os.Mkdir(s.Dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(s.Dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !privateToSelf(info) {
		return errors.New("terminal nonce directory " + s.Dir + " must be a directory only this user can access")
	}
	return nil
}

// prune removes records older than nonceRetention.
func (s NonceStore) prune(now time.Time) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !hex32.MatchString(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > nonceRetention {
			_ = os.Remove(filepath.Join(s.Dir, entry.Name()))
		}
	}
}
