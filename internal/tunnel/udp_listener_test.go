package tunnel

import "testing"

// HTTP/3 runs over QUIC, so it holds the node's UDP socket exactly like a raw
// UDP tunnel does. Only one of them may be configured on a node, and the check
// that enforces it has to see both.
func TestUDPListenerSeesHTTP3AndRawUDP(t *testing.T) {
	holders := []string{"tls_h3", "plain_udp", "dtls_udp", "random_udp"}
	for _, mode := range holders {
		if !UDPListener(mode) {
			t.Errorf("%s binds a UDP socket but UDPListener said no", mode)
		}
	}
	free := []string{"plain_tcp", "tls_tcp", "random_tcp", "plain_h2", "tls_h2", "random_h2", ""}
	for _, mode := range free {
		if UDPListener(mode) {
			t.Errorf("%s binds no UDP socket but UDPListener said yes", mode)
		}
	}
}

// UDP() keeps its narrow meaning: a raw UDP transport, not HTTP/3.
func TestUDPStaysRawUDPOnly(t *testing.T) {
	if UDP("tls_h3") {
		t.Fatal("UDP must not claim HTTP/3: callers branch on raw UDP semantics")
	}
	if !UDPListener("tls_h3") {
		t.Fatal("UDPListener must cover HTTP/3")
	}
}
