package control

import (
	"strings"
	"testing"
)

func TestUDPOverTCPDefaultsAreDisabled(t *testing.T) {
	cfg := DefaultUDPOverTCP()
	if cfg.Enabled {
		t.Fatal("a node must opt in to the bridge")
	}
	if cfg.Port != 8443 {
		t.Fatalf("port = %d, want 8443", cfg.Port)
	}
	if cfg.BridgeAddress() != "" {
		t.Fatalf("disabled bridge reported an address: %q", cfg.BridgeAddress())
	}
	if err := cfg.normalize(); err != nil {
		t.Fatalf("disabled configuration must not be rejected: %v", err)
	}
	if cfg.Token != "" {
		t.Fatalf("a disabled bridge must not mint a token: %q", cfg.Token)
	}
}

func TestUDPOverTCPNormalizeMintsToken(t *testing.T) {
	cfg := UDPOverTCPConfig{Enabled: true, Host: "  us.example.com  ", Port: 8443}
	if err := cfg.normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if cfg.Host != "us.example.com" {
		t.Fatalf("host = %q, want trimmed value", cfg.Host)
	}
	if len(cfg.Token) < 16 || strings.ContainsAny(cfg.Token, " \t") {
		t.Fatalf("minted token is unusable: %q", cfg.Token)
	}
	minted := cfg.Token
	if err := cfg.normalize(); err != nil {
		t.Fatalf("second normalize: %v", err)
	}
	if cfg.Token != minted {
		t.Fatalf("re-normalizing rotated the token: %q -> %q", minted, cfg.Token)
	}
}

func TestUDPOverTCPNormalizeRejects(t *testing.T) {
	cases := map[string]UDPOverTCPConfig{
		"empty host":     {Enabled: true, Port: 8443, Token: strings.Repeat("k", 32)},
		"url host":       {Enabled: true, Host: "https://us.example.com", Port: 8443, Token: strings.Repeat("k", 32)},
		"host with port": {Enabled: true, Host: "us.example.com:8443", Port: 8443, Token: strings.Repeat("k", 32)},
		"port zero":      {Enabled: true, Host: "us.example.com", Port: 0, Token: strings.Repeat("k", 32)},
		"port too big":   {Enabled: true, Host: "us.example.com", Port: 70000, Token: strings.Repeat("k", 32)},
		"short token":    {Enabled: true, Host: "us.example.com", Port: 8443, Token: "short"},
		"token space":    {Enabled: true, Host: "us.example.com", Port: 8443, Token: strings.Join([]string{"with", "spaces"}, " ")},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			if err := cfg.normalize(); err == nil {
				t.Fatalf("%s was accepted", name)
			}
		})
	}
}

func TestUDPOverTCPBridgeAddress(t *testing.T) {
	cases := []struct {
		host, want string
	}{
		{"us.example.com", "us.example.com:8443"},
		{"203.0.113.7", "203.0.113.7:8443"},
		{"::1", "[::1]:8443"},
	}
	for _, c := range cases {
		cfg := UDPOverTCPConfig{Enabled: true, Host: c.host, Port: 8443, Token: strings.Repeat("k", 32)}
		if got := cfg.BridgeAddress(); got != c.want {
			t.Errorf("BridgeAddress(%q) = %q, want %q", c.host, got, c.want)
		}
	}
}

func TestUDPOverTCPProtoCarriesEveryField(t *testing.T) {
	cfg := UDPOverTCPConfig{Enabled: true, Host: "us.example.com", Port: 9443, Token: strings.Repeat("k", 32), TLS: true, ServerName: "us.example.com", Insecure: true, FallbackDirect: false}
	msg := cfg.Proto()
	if !msg.GetEnabled() || msg.GetHost() != cfg.Host || msg.GetPort() != 9443 || msg.GetToken() != cfg.Token {
		t.Fatalf("endpoint fields lost: %+v", msg)
	}
	if !msg.GetTls() || msg.GetServerName() != cfg.ServerName || !msg.GetInsecure() || msg.GetFallbackDirect() {
		t.Fatalf("TLS fields lost: %+v", msg)
	}
}
