package control

import (
	"strings"
	"testing"
)

func TestPublicControlTrustRejectsMixedMaterials(t *testing.T) {
	cert, key, _, err := SelfSignedTunnelCertificate("agent.example.test")
	if err != nil {
		t.Fatal(err)
	}
	if err = publicCertificatePEM(cert); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"unrelated text\n" + cert, cert + "unrelated text", key + cert, cert + key} {
		if publicCertificatePEM(value) == nil {
			t.Fatal("non-public material accepted")
		}
	}
}

// The optional direct endpoint the panel advertises selects verified TLS or
// test h2c; the install command carries no endpoint or CA at all.
func TestDirectEndpointSelectsHTTPOrTrustedTLSWithoutCA(t *testing.T) {
	v := defaultSettings()
	v.PanelURL = "https://panel.example.test"
	v.AgentHost = "2001:db8::1"
	for mode, want := range map[string]string{"tls": "https://[2001:db8::1]:9443", "plain": "http://[2001:db8::1]:9443"} {
		v.AgentTransport = mode
		if got := controlInstallServer(v); got != want {
			t.Fatalf("%s endpoint %q, want %q", mode, got, want)
		}
	}
	command := installCommand(v.PanelURL, "fixture-node-key")
	if strings.Contains(command, "2001:db8::1") || strings.Contains(command, "--server") || strings.Contains(command, "--ca") || strings.Contains(command, "CERTIFICATE") {
		t.Fatal("install command carries the direct endpoint or a CA:", command)
	}
}

func TestACMERootHasSameSizeBoundAsOtherCertificates(t *testing.T) {
	cert, _, _, err := SelfSignedTunnelCertificate("ca.example.test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultTunnelTLS()
	cfg.ACMERootCA = strings.Repeat(cert, 65536/len(cert)+1)
	if err = cfg.normalize(); err == nil || err.Error() != "证书材料过大" {
		t.Fatal("ACME root size was not bounded")
	}
}
