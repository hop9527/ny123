package agent

import (
	"sync/atomic"
	"time"
)

// wallClockRefresh bounds how stale wallSeconds may be.
const wallClockRefresh = 100 * time.Millisecond

var wallClock atomic.Int64

// The refresher starts with the process, outside any test bubble, so the
// value is always real time and never zero.
func init() {
	wallClock.Store(time.Now().Unix())
	go func() {
		tick := time.NewTicker(wallClockRefresh)
		for now := range tick.C {
			wallClock.Store(now.Unix())
		}
	}()
}

// wallSeconds returns the current Unix second, at most wallClockRefresh old.
// Tunnel authorization calls it for every forwarded batch. Reading a clock
// can cost tens of microseconds on virtual machines without a fast clock
// source, so one goroutine refreshes a shared value instead.
func wallSeconds() int64 { return wallClock.Load() }
