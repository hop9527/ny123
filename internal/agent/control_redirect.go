package agent

import (
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	bolt "go.etcd.io/bbolt"
)

type controlRedirect struct{ endpoint string }

func (e *controlRedirect) Error() string { return "control endpoint changed" }

func (e *Engine) redirectedControlEndpoint(origin string) (string, error) {
	var saved struct{ Origin, Endpoint string }
	err := e.state.db.View(func(tx *bolt.Tx) error {
		data := tx.Bucket([]byte("meta")).Get([]byte("control-endpoint"))
		if len(data) == 0 {
			return nil
		}
		return json.Unmarshal(data, &saved)
	})
	if err != nil {
		return "", err
	}
	if saved.Origin != origin || saved.Endpoint == "" {
		return origin, nil
	}
	if _, _, err := controlEndpoint(saved.Endpoint); err != nil {
		return "", errors.New("invalid stored control endpoint")
	}
	return saved.Endpoint, nil
}

func (e *Engine) saveControlEndpoint(origin, endpoint string) error {
	if _, _, err := controlEndpoint(endpoint); err != nil {
		return err
	}
	data, err := json.Marshal(struct{ Origin, Endpoint string }{origin, endpoint})
	if err != nil {
		return err
	}
	return e.state.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("meta")).Put([]byte("control-endpoint"), data) })
}

// A redirect advertised by the panel is tried first and remembered only after
// a configuration has been applied through it, so a mistyped host, port or
// transport in the panel settings cannot strand the node.
const (
	redirectTrialAttempts = 3
	redirectTrialTime     = 30 * time.Second
	redirectRetryMin      = time.Hour
	redirectRetryMax      = 24 * time.Hour
	// originFallbackAfter is how long a remembered endpoint may fail before
	// the endpoint the Agent was installed with is tried again.
	originFallbackAfter = 10 * time.Minute
)

type controlEndpoints struct {
	origin  string // endpoint the Agent was installed with
	trusted string // last endpoint known to deliver configurations
	current string // endpoint dialled next
	// trial is set while current is unconfirmed: an advertised redirect, or a
	// retry of origin after the trusted endpoint stopped answering.
	trial         bool
	trialStart    time.Time
	trialFailures int
	lastSuccess   time.Time
	originTried   time.Time
	avoid         map[string]avoidedEndpoint
	now           func() time.Time
}

type avoidedEndpoint struct {
	until time.Time
	wait  time.Duration
}

func newControlEndpoints(origin, saved string, clock func() time.Time) *controlEndpoints {
	now := clock()
	return &controlEndpoints{origin: origin, trusted: saved, current: saved, lastSuccess: now, originTried: now, avoid: map[string]avoidedEndpoint{}, now: clock}
}

// follow reports whether an advertised endpoint may be tried now.
func (c *controlEndpoints) follow(endpoint string) bool {
	a, ok := c.avoid[endpoint]
	return !ok || c.now().After(a.until)
}

func (c *controlEndpoints) redirect(endpoint string) {
	c.current, c.trial, c.trialStart, c.trialFailures = endpoint, true, c.now(), 0
}

// established records that a configuration was applied through current.
func (c *controlEndpoints) established(e *Engine) error {
	c.lastSuccess = c.now()
	if !c.trial {
		return nil
	}
	if err := e.saveControlEndpoint(c.origin, c.current); err != nil {
		return err
	}
	slog.Info("control endpoint confirmed", "server", c.current, "previous", c.trusted)
	delete(c.avoid, c.current)
	c.trusted, c.trial, c.trialFailures = c.current, false, 0
	return nil
}

// ended records the end of a session through current. answered reports
// whether the panel replied during it, which proves the endpoint reachable.
func (c *controlEndpoints) ended(answered bool) {
	now := c.now()
	if answered {
		c.lastSuccess = now
		return
	}
	if c.trial {
		c.trialFailures++
		if c.trialFailures < redirectTrialAttempts || now.Sub(c.trialStart) < redirectTrialTime {
			return
		}
		if c.current != c.origin {
			wait := redirectRetryMin
			if previous, ok := c.avoid[c.current]; ok {
				wait = min(2*previous.wait, redirectRetryMax)
			}
			c.avoid[c.current] = avoidedEndpoint{until: now.Add(wait), wait: wait}
			slog.Warn("advertised control endpoint unreachable; returning to the previous endpoint", "endpoint", c.current, "server", c.trusted, "retry_after", wait)
		}
		c.current, c.trial = c.trusted, false
		return
	}
	if c.current != c.origin && now.Sub(c.lastSuccess) >= originFallbackAfter && now.Sub(c.originTried) >= originFallbackAfter {
		slog.Warn("remembered control endpoint unreachable; trying the installed endpoint", "endpoint", c.current, "server", c.origin)
		c.originTried = now
		c.current, c.trial, c.trialStart, c.trialFailures = c.origin, true, now, 0
	}
}
