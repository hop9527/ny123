package terminal

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNonceIsUsableOnce(t *testing.T) {
	store := NonceStore{Dir: filepath.Join(t.TempDir(), "nonces")}
	now := time.Now()
	nonce := strings.Repeat("0f", 16)
	if err := store.Use(nonce, now); err != nil {
		t.Fatal(err)
	}
	if err := store.Use(nonce, now); !errors.Is(err, ErrTicketUsed) {
		t.Fatalf("replayed nonce: %v", err)
	}
	if err := store.Use(strings.Repeat("1f", 16), now); err != nil {
		t.Fatalf("second nonce: %v", err)
	}
	for _, bad := range []string{"", "../" + strings.Repeat("a", 29), strings.Repeat("A", 32), strings.Repeat("a", 33)} {
		if err := store.Use(bad, now); !errors.Is(err, ErrTicketInvalid) {
			t.Errorf("nonce %q: %v", bad, err)
		}
	}
}

func TestConcurrentNonceUseHasOneWinner(t *testing.T) {
	store := NonceStore{Dir: filepath.Join(t.TempDir(), "nonces")}
	nonce := strings.Repeat("2e", 16)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if store.Use(nonce, time.Now()) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d helpers accepted the same ticket", wins.Load())
	}
}

func TestOldNoncesArePruned(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nonces")
	store := NonceStore{Dir: dir}
	old, fresh := strings.Repeat("3a", 16), strings.Repeat("3b", 16)
	for _, n := range []string{old, fresh} {
		if err := store.Use(n, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-nonceRetention - time.Minute)
	if err := os.Chtimes(filepath.Join(dir, old), past, past); err != nil {
		t.Fatal(err)
	}
	if err := store.Use(strings.Repeat("3c", 16), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
		t.Fatalf("old record kept: %v", err)
	}
	if err := store.Use(fresh, time.Now()); !errors.Is(err, ErrTicketUsed) {
		t.Fatalf("recent record pruned: %v", err)
	}
}

func TestNonceDirectoryMustBePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	dir := filepath.Join(t.TempDir(), "nonces")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (NonceStore{Dir: dir}).Use(strings.Repeat("4d", 16), time.Now()); err == nil {
		t.Fatal("shared nonce directory accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if err := (NonceStore{Dir: link}).Use(strings.Repeat("4e", 16), time.Now()); err == nil {
		t.Fatal("symlinked nonce directory accepted")
	}
}
