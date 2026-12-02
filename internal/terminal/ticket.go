package terminal

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

// A ticket authorizes one terminal session on one machine:
//
//	v1.<base64url(payload)>.<base64url(signature)>
//
// The signature is Ed25519 over ticketContext followed by the payload bytes,
// made with the panel's key; nodes pin the matching public key when the
// installer runs. The payload is the JSON form of Claims.
const ticketContext = "nekopass-terminal-v1\n"

// MaxTicketLifetime bounds how far in the future a ticket may expire, so a
// ticket cannot outlive the record of its nonce (kept for nonceRetention).
const MaxTicketLifetime = 5 * time.Minute

const maxTicketLength = 4096

// Claims is what the panel authorizes.
type Claims struct {
	// SessionID names the panel's session (32 hex digits).
	SessionID string `json:"sid"`
	// ServerID is the panel's ID of the server; logged by the helper.
	ServerID int64 `json:"server"`
	// MachineID binds the ticket to /etc/machine-id; empty when the server
	// never reported one.
	MachineID string `json:"machine"`
	// Expires is a Unix time in seconds.
	Expires int64 `json:"exp"`
	// Nonce makes the ticket usable once (32 hex digits).
	Nonce string `json:"nonce"`
	// Relay is the WebSocket URL the panel asks the Agent to carry the
	// session to. The Agent dials only a relay the ticket names, so whoever
	// can alter its control messages cannot send the shell elsewhere.
	Relay string `json:"relay"`
}

var (
	hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)
	b64   = base64.RawURLEncoding.Strict()
)

// Ticket verification failures. The helper reports each with its own message.
var (
	ErrTicketInvalid = errors.New("invalid terminal ticket")
	ErrTicketExpired = errors.New("terminal ticket expired")
	ErrTicketEarly   = errors.New("terminal ticket expires too far in the future")
	ErrTicketMachine = errors.New("terminal ticket is for another machine")
	ErrTicketUsed    = errors.New("terminal ticket already used")
)

func (c Claims) valid() bool {
	return hex32.MatchString(c.SessionID) && c.ServerID > 0 && c.Expires > 0 && hex32.MatchString(c.Nonce) &&
		(c.MachineID == "" || hex32.MatchString(c.MachineID))
}

// Sign issues a ticket for c.
func Sign(key ed25519.PrivateKey, c Claims) (string, error) {
	if len(key) != ed25519.PrivateKeySize || !c.valid() {
		return "", ErrTicketInvalid
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	signature := ed25519.Sign(key, append([]byte(ticketContext), payload...))
	return "v1." + b64.EncodeToString(payload) + "." + b64.EncodeToString(signature), nil
}

// Verify checks a ticket's signature with the pinned public key, its expiry
// and its machine binding. machineID is this machine's /etc/machine-id. The
// nonce is not consumed here; see NonceStore.
func Verify(public ed25519.PublicKey, ticket string, now time.Time, machineID string) (Claims, error) {
	var c Claims
	if len(public) != ed25519.PublicKeySize || len(ticket) > maxTicketLength {
		return c, ErrTicketInvalid
	}
	parts := strings.Split(ticket, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return c, ErrTicketInvalid
	}
	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return c, ErrTicketInvalid
	}
	signature, err := b64.DecodeString(parts[2])
	if err != nil || len(signature) != ed25519.SignatureSize || !ed25519.Verify(public, append([]byte(ticketContext), payload...), signature) {
		return c, ErrTicketInvalid
	}
	if err = json.Unmarshal(payload, &c); err != nil || !c.valid() {
		return Claims{}, ErrTicketInvalid
	}
	expires := time.Unix(c.Expires, 0)
	if !now.Before(expires) {
		return c, ErrTicketExpired
	}
	if expires.Sub(now) > MaxTicketLifetime {
		return c, ErrTicketEarly
	}
	if c.MachineID != "" && c.MachineID != machineID {
		return c, ErrTicketMachine
	}
	return c, nil
}

// ErrTicketRelay: the request's session or relay is not the one its ticket
// was signed for. ErrTicketUnbound: the ticket names no relay at all, as from
// a panel older than this Agent.
var (
	ErrTicketRelay   = errors.New("terminal ticket is for another session or relay")
	ErrTicketUnbound = errors.New("terminal ticket names no relay: the panel is older than this Agent")
)

// CheckRequest verifies, on the Agent, a terminal request before anything
// is dialled: the ticket must be valid for this machine (as Verify checks)
// and signed for sessionID and relayURL. The nonce is left for the helper.
func CheckRequest(public ed25519.PublicKey, ticket, sessionID, relayURL string, now time.Time, machineID string) error {
	c, err := Verify(public, ticket, now, machineID)
	if err != nil {
		return err
	}
	if c.Relay == "" {
		return ErrTicketUnbound
	}
	if c.SessionID != sessionID || c.Relay != relayURL {
		return ErrTicketRelay
	}
	return nil
}

// EncodePublicKey is the text form of a public key: standard base64 of the
// 32 raw bytes. The panel serves it and the installer pins it.
func EncodePublicKey(public ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(public)
}

// ParsePublicKey reads the text form of a public key.
func ParsePublicKey(text []byte) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("terminal key must be the base64 form of a 32-byte Ed25519 public key")
	}
	return ed25519.PublicKey(raw), nil
}
