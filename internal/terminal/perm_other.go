//go:build !unix

package terminal

import (
	"errors"
	"io/fs"
	"os"
)

// The helper runs only on Linux; elsewhere these checks exist for tests.
func privateToSelf(info fs.FileInfo) bool { return info.IsDir() }

func protectedFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New(path + " must be a regular file")
	}
	return nil
}
