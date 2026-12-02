//go:build unix

package terminal

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// privateToSelf reports whether a directory belongs to the user running the
// helper (root in production) and is closed to everyone else.
func privateToSelf(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && info.Mode().Perm()&0o077 == 0
}

// protectedFile checks that only the helper's user (root in production) can
// change the pinned key: whoever can replace it can open root shells. The
// file and its directory must belong to root or to that user and must not
// be writable by group or others.
func protectedFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !ownedSafely(info) {
		return errors.New(path + " must be a regular file owned by root and writable only by root")
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return err
	}
	if !ownedSafely(dir) {
		return errors.New(filepath.Dir(path) + " must be owned by root and writable only by root")
	}
	return nil
}

func ownedSafely(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || int(st.Uid) == os.Geteuid()) && info.Mode().Perm()&0o022 == 0
}
