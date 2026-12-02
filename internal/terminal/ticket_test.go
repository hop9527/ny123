package terminal

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

const testMachine = "0123456789abcdef0123456789abcdef"

func testClaims(now time.Time) Claims {
	return Claims{SessionID: strings.Repeat("ab", 16), ServerID: 7, MachineID: testMachine, Expires: now.Add(time.Minute).Unix(), Nonce: strings.Repeat("cd", 16)}
}

func testKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func TestTicketSignAndVerify(t *testing.T) {
	public, private := testKey(t)
	now := time.Unix(1_800_000_000, 0)
	claims := testClaims(now)
	ticket, err := Sign(private, claims)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ticket, "v1.") || strings.Count(ticket, ".") != 2 {
		t.Fatalf("ticket format %q", ticket)
	}
	got, err := Verify(public, ticket, now, testMachine)
	if err != nil || got != claims {
		t.Fatalf("verify: %+v %v", got, err)
	}
	// A ticket without a machine binding is accepted on any machine.
	claims.MachineID = ""
	unbound, _ := Sign(private, claims)
	if _, err = Verify(public, unbound, now, ""); err != nil {
		t.Fatalf("unbound ticket: %v", err)
	}
}

func TestTicketRejections(t *testing.T) {
	public, private := testKey(t)
	_, otherPrivate := testKey(t)
	now := time.Unix(1_800_000_000, 0)
	sign := func(key ed25519.PrivateKey, change func(*Claims)) string {
		t.Helper()
		c := testClaims(now)
		change(&c)
		ticket, err := Sign(key, c)
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	good := sign(private, func(*Claims) {})
	parts := strings.Split(good, ".")
	forged, _ := base64.RawURLEncoding.DecodeString(parts[1])
	forged = []byte(strings.Replace(string(forged), `"server":7`, `"server":8`, 1))
	cases := map[string]struct {
		ticket  string
		machine string
		want    error
	}{
		"other key":            {sign(otherPrivate, func(*Claims) {}), testMachine, ErrTicketInvalid},
		"altered payload":      {"v1." + base64.RawURLEncoding.EncodeToString(forged) + "." + parts[2], testMachine, ErrTicketInvalid},
		"wrong version":        {"v2." + parts[1] + "." + parts[2], testMachine, ErrTicketInvalid},
		"extra part":           {good + ".x", testMachine, ErrTicketInvalid},
		"padded base64":        {"v1." + parts[1] + "=." + parts[2], testMachine, ErrTicketInvalid},
		"empty":                {"", testMachine, ErrTicketInvalid},
		"oversized":            {good + strings.Repeat("A", maxTicketLength), testMachine, ErrTicketInvalid},
		"expired":              {sign(private, func(c *Claims) { c.Expires = now.Unix() }), testMachine, ErrTicketExpired},
		"too far ahead":        {sign(private, func(c *Claims) { c.Expires = now.Add(MaxTicketLifetime + time.Second).Unix() }), testMachine, ErrTicketEarly},
		"other machine":        {good, "fedcba9876543210fedcba9876543210", ErrTicketMachine},
		"unknown machine here": {good, "", ErrTicketMachine},
	}
	for name, c := range cases {
		if _, err := Verify(public, c.ticket, now, c.machine); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	if _, err := Verify(public[:31], good, now, testMachine); !errors.Is(err, ErrTicketInvalid) {
		t.Errorf("short public key: %v", err)
	}
}

func TestTicketClaimsValidated(t *testing.T) {
	_, private := testKey(t)
	now := time.Now()
	for name, change := range map[string]func(*Claims){
		"session id": func(c *Claims) { c.SessionID = "../../etc" },
		"server id":  func(c *Claims) { c.ServerID = 0 },
		"nonce":      func(c *Claims) { c.Nonce = "../" + strings.Repeat("a", 29) },
		"machine":    func(c *Claims) { c.MachineID = "not-hex" },
		"expiry":     func(c *Claims) { c.Expires = 0 },
	} {
		c := testClaims(now)
		change(&c)
		if _, err := Sign(private, c); !errors.Is(err, ErrTicketInvalid) {
			t.Errorf("%s: signed invalid claims: %v", name, err)
		}
	}
}

func TestPublicKeyText(t *testing.T) {
	public, _ := testKey(t)
	parsed, err := ParsePublicKey([]byte(EncodePublicKey(public) + "\n"))
	if err != nil || !parsed.Equal(public) {
		t.Fatalf("parse: %v", err)
	}
	for _, bad := range []string{"", "not base64!", base64.StdEncoding.EncodeToString(make([]byte, 31)), base64.StdEncoding.EncodeToString(make([]byte, 64))} {
		if _, err := ParsePublicKey([]byte(bad)); err == nil {
			t.Errorf("accepted key %q", bad)
		}
	}
}
