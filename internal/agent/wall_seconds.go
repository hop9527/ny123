package agent

import (
	"sync/atomic"
	"time"
)

// wallClockRefresh bounds how stale wallSeconds and wallMillis may be.
const wallClockRefresh = 100 * time.Millisecond

var wallClock atomic.Int64
var monotonicMillis atomic.Int64

// The refresher starts with the process, outside any test bubble, so the
// values are always real time and never zero.
func init() {
	wallClock.Store(time.Now().Unix())
	monotonicMillis.Store(time.Now().UnixMilli())
	go func() {
		tick := time.NewTicker(wallClockRefresh)
		for now := range tick.C {
			wallClock.Store(now.Unix())
			monotonicMillis.Store(now.UnixMilli())
		}
	}()
}

// wallSeconds returns the current Unix second, at most wallClockRefresh old.
// Tunnel authorization calls it for every forwarded batch. Reading a clock
// can cost tens of microseconds on virtual machines without a fast clock
// source, so one goroutine refreshes a shared value instead.
func wallSeconds() int64 { return wallClock.Load() }

// wallMillis returns the current Unix time in milliseconds, at most
// wallClockRefresh old. Idle timeouts need finer resolution than a second: a
// connection carrying a byte every 100 ms must not look idle to a one second
// timeout, which a whole-second comparison cannot tell apart.
func wallMillis() int64 { return monotonicMillis.Load() }
