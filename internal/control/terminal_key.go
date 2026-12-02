package control

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/nekopass/nekopass/internal/terminal"
)

var errTerminalKeyCorrupt = errors.New("stored terminal signing key is not a 32-byte Ed25519 seed")

// terminalSigningKey returns the panel's Ed25519 key for terminal tickets,
// creating it on first use. Nodes pin its public half when the installer
// runs, so it never changes once created; concurrent first uses converge on
// one key because the settings row is locked while the key is stored. The
// key lives in site_settings.terminal_signing_key, outside the settings JSON
// that settings APIs return.
func (s *Server) terminalSigningKey(ctx context.Context) (ed25519.PrivateKey, error) {
	var seed []byte
	if err := s.Pool.QueryRow(ctx, "SELECT terminal_signing_key FROM site_settings WHERE id=1").Scan(&seed); err != nil {
		return nil, err
	}
	if seed == nil {
		tx, err := s.Pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		if err = tx.QueryRow(ctx, "SELECT terminal_signing_key FROM site_settings WHERE id=1 FOR UPDATE").Scan(&seed); err != nil {
			return nil, err
		}
		if seed == nil {
			seed = make([]byte, ed25519.SeedSize)
			if _, err = rand.Read(seed); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, "UPDATE site_settings SET terminal_signing_key=$1 WHERE id=1", seed); err != nil {
				return nil, err
			}
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errTerminalKeyCorrupt
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// terminalPublicKey serves the public key the node installer pins to
// verify terminal tickets: base64 of the 32-byte key and a newline.
func (s *Server) terminalPublicKey(w http.ResponseWriter, r *http.Request) {
	key, err := s.terminalSigningKey(r.Context())
	if err != nil {
		if errors.Is(err, errTerminalKeyCorrupt) {
			slog.Error("terminal signing key unusable", "error", err)
		} else {
			s.logDatabaseError("terminal key", err)
		}
		http.Error(w, "暂时无法读取终端公钥，请稍后重试", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, terminal.EncodePublicKey(key.Public().(ed25519.PublicKey))+"\n")
}
