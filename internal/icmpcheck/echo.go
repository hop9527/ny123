// Package icmpcheck sends a single ICMP echo request to a literal address and
// reports the reply, for Ping diagnostics and reachability checks.
package icmpcheck

import "time"

// Reply describes the echo reply that came back, if any. A request that was
// sent but never answered is reported with Received false and no error.
type Reply struct {
	Received bool
	Elapsed  time.Duration
	HopLimit int
	Bytes    int
}
