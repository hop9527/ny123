package agent

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
)

// Weighted rendezvous hashing gives each client a stable order of endpoints.
// Dropping an endpoint only moves its clients; the smallest score wins.
func ipHashScore(clientIP, endpoint string, weight int64) float64 {
	sum := sha256.Sum256([]byte(clientIP + "\x00" + endpoint))
	bits := binary.BigEndian.Uint64(sum[:8]) >> 12
	unit := (float64(bits) + 0.5) / (1 << 52)
	return -math.Log(unit) / float64(weight)
}
