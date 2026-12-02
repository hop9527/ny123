package agent

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type controlRedirect struct{ endpoint string }

func (e *controlRedirect) Error() string { return "control endpoint changed" }

// savedControlEndpoints is stored under meta/control-endpoint. Endpoint is the
// last endpoint a panel answered through, Candidate the last one a panel
// advertised that has not answered yet, Panel the last panel URL (ws:// or
// wss://) a panel answered through. They belong to Origin, the endpoint the
// Agent was installed with; another Origin ignores them.
type savedControlEndpoints struct {
	Origin    string
	Endpoint  string
	Candidate string `json:",omitempty"`
	Panel     string `json:",omitempty"`
}

// loadControlEndpoints returns what was saved for origin; Endpoint is origin
// when nothing was confirmed.
func (e *Engine) loadControlEndpoints(origin string) (savedControlEndpoints, error) {
	var saved savedControlEndpoints
	err := e.state.db.View(func(tx *bolt.Tx) error {
		data := tx.Bucket([]byte("meta")).Get([]byte("control-endpoint"))
		if len(data) == 0 {
			return nil
		}
		return json.Unmarshal(data, &saved)
	})
	if err != nil {
		return savedControlEndpoints{}, err
	}
	if saved.Origin != origin {
		return savedControlEndpoints{Origin: origin, Endpoint: origin}, nil
	}
	if saved.Endpoint == "" {
		saved.Endpoint = origin
	} else if err := validControlEndpoint(saved.Endpoint); err != nil {
		return savedControlEndpoints{}, errors.New("invalid stored control endpoint")
	}
	if saved.Candidate == saved.Endpoint || validControlEndpoint(saved.Candidate) != nil {
		saved.Candidate = ""
	}
	if !webSocketEndpoint(saved.Panel) || validControlEndpoint(saved.Panel) != nil {
		saved.Panel = ""
	}
	// Saved before Panel was: a panel URL that answered is the panel URL.
	if saved.Panel == "" && webSocketEndpoint(saved.Endpoint) {
		saved.Panel = saved.Endpoint
	}
	return saved, nil
}

func (e *Engine) redirectedControlEndpoint(origin string) (string, error) {
	saved, err := e.loadControlEndpoints(origin)
	return saved.Endpoint, err
}

func (e *Engine) saveControlEndpoints(origin, trusted, candidate string) error {
	return e.storeControlEndpoints(savedControlEndpoints{Origin: origin, Endpoint: trusted, Candidate: candidate})
}

func (e *Engine) storeControlEndpoints(saved savedControlEndpoints) error {
	for _, endpoint := range []string{saved.Endpoint, saved.Candidate, saved.Panel} {
		if endpoint == "" {
			continue
		}
		if err := validControlEndpoint(endpoint); err != nil {
			return err
		}
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return e.state.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("meta")).Put([]byte("control-endpoint"), data) })
}

// An endpoint the panel advertises is tried, and remembered as the endpoint to
// use only once the panel answers through it, so a mistyped host, port or
// transport in the panel settings cannot strand the node. The Agent only dials
// endpoints a panel has given it: falling back to an installed address could
// reach an old panel left running after a migration. A panel URL follows the
// panel when it moves, so while a remembered direct endpoint fails, the panel
// URL a panel answered through last (the installed one until then) is tried
// again.
const (
	// An advertised endpoint is given up after this many unanswered sessions
	// spread over at least redirectTrialTime.
	redirectTrialAttempts = 3
	redirectTrialTime     = 30 * time.Second
	// While the remembered endpoint goes unanswered this long, the endpoint
	// the panel advertised last is tried again: the settings change that
	// advertised it may also have disabled the remembered one.
	candidateRetryAfter = 2 * time.Minute
	// A working session ignores an advertised endpoint that failed for this
	// long, doubling up to redirectRetryMax.
	redirectRetryMin = time.Hour
	redirectRetryMax = 24 * time.Hour
)

type controlEndpoints struct {
	origin  string // endpoint the Agent was installed with
	trusted string // last endpoint a panel answered through
	// candidate is the last endpoint a panel advertised that has not answered
	// yet. It is never equal to trusted.
	candidate string
	// panel is the last panel URL a panel answered through; "" until one
	// did.
	panel   string
	current string // endpoint dialled next
	// abandoned is a candidate given up on. It is avoided once trusted
	// answers again, which shows the fault was the candidate's.
	abandoned  string
	failures   int       // unanswered sessions through current
	since      time.Time // when current was chosen
	lastAnswer time.Time
	avoid      map[string]avoidedEndpoint
	now        func() time.Time
	save       func(trusted, candidate, panel string) error
}

type avoidedEndpoint struct {
	until time.Time
	wait  time.Duration
}

func (e *Engine) controlEndpoints(origin string, clock func() time.Time) (*controlEndpoints, error) {
	saved, err := e.loadControlEndpoints(origin)
	if err != nil {
		return nil, err
	}
	now := clock()
	return &controlEndpoints{
		origin: origin, trusted: saved.Endpoint, candidate: saved.Candidate, panel: saved.Panel, current: saved.Endpoint,
		since: now, lastAnswer: now, avoid: map[string]avoidedEndpoint{}, now: clock,
		save: func(trusted, candidate, panel string) error {
			return e.storeControlEndpoints(savedControlEndpoints{Origin: origin, Endpoint: trusted, Candidate: candidate, Panel: panel})
		},
	}, nil
}

func (c *controlEndpoints) moveTo(endpoint string, now time.Time) {
	c.current, c.failures, c.since = endpoint, 0, now
}

// answered records the first answer of a session through current, which
// confirms current as the endpoint to remember.
func (c *controlEndpoints) answered() error {
	now := c.now()
	c.lastAnswer, c.failures = now, 0
	if c.abandoned != "" && c.abandoned != c.current {
		wait := redirectRetryMin
		if previous, ok := c.avoid[c.abandoned]; ok {
			wait = min(2*previous.wait, redirectRetryMax)
		}
		c.avoid[c.abandoned] = avoidedEndpoint{until: now.Add(wait), wait: wait}
		slog.Warn("advertised control endpoint unreachable; staying on the working endpoint", "endpoint", c.abandoned, "server", c.current, "retry_after", wait)
	}
	c.abandoned = ""
	panel := c.panel
	if webSocketEndpoint(c.current) {
		panel = c.current
	}
	if c.current == c.trusted && panel == c.panel {
		return nil
	}
	previous := c.trusted
	candidate := c.candidate
	if candidate == c.current {
		candidate = ""
	}
	if err := c.save(c.current, candidate, panel); err != nil {
		return err
	}
	delete(c.avoid, c.current)
	confirmed := c.current != c.trusted
	c.trusted, c.candidate, c.panel = c.current, candidate, panel
	if confirmed {
		slog.Info("control endpoint confirmed", "server", c.current, "previous", previous)
	}
	return nil
}

// advertised records the endpoint the panel asked for in an answer through
// current and reports whether to move to it now. It must be valid or empty.
func (c *controlEndpoints) advertised(endpoint string) (bool, error) {
	if endpoint == "" {
		return false, nil
	}
	candidate := endpoint
	if endpoint == c.current {
		// The panel is content with current; forget an older request.
		candidate = ""
	}
	if candidate != c.candidate {
		if err := c.save(c.trusted, candidate, c.panel); err != nil {
			return false, err
		}
		c.candidate = candidate
	}
	if candidate == "" {
		return false, nil
	}
	a, avoided := c.avoid[endpoint]
	return !avoided || c.now().After(a.until), nil
}

// redirect moves to the endpoint advertised asked for.
func (c *controlEndpoints) redirect(endpoint string) {
	c.moveTo(endpoint, c.now())
}

// probeFailed records that an advertised endpoint did not reach the panel
// while the current one works: it is left alone for an hour, doubling up to
// a day, and the working session is kept.
func (c *controlEndpoints) probeFailed(endpoint string) time.Duration {
	wait := redirectRetryMin
	if previous, ok := c.avoid[endpoint]; ok {
		wait = min(2*previous.wait, redirectRetryMax)
	}
	c.avoid[endpoint] = avoidedEndpoint{until: c.now().Add(wait), wait: wait}
	return wait
}

// ended records the end of a session through current. answered reports
// whether the panel replied during it.
func (c *controlEndpoints) ended(answered bool) {
	now := c.now()
	if answered {
		c.lastAnswer, c.failures = now, 0
		return
	}
	c.failures++
	if c.failures < redirectTrialAttempts {
		return
	}
	// While nothing answers, the Agent cycles through the remembered
	// endpoint, the advertised candidate and the panel URL.
	failing := now.Sub(c.lastAnswer) >= candidateRetryAfter
	switch fallback := c.fallback(); {
	// An endpoint that is neither remembered nor the panel URL is on trial,
	// like the candidate, also when the panel advertised another since.
	case c.current == c.candidate || c.current != c.trusted && c.current != fallback:
		if now.Sub(c.since) < redirectTrialTime {
			return
		}
		c.abandoned = c.current
		// The settings change that advertised the candidate may have
		// disabled the remembered endpoint too: the panel URL comes first.
		if fallback != "" && fallback != c.candidate && failing {
			slog.Warn("advertised control endpoint unreachable; trying the panel URL", "endpoint", c.current, "server", fallback)
			c.moveTo(fallback, now)
		} else {
			slog.Warn("advertised control endpoint unreachable; returning to the previous endpoint", "endpoint", c.current, "server", c.trusted)
			c.moveTo(c.trusted, now)
		}
	case fallback != "" && c.current == fallback:
		if now.Sub(c.since) >= candidateRetryAfter {
			slog.Warn("panel URL unreachable too; returning to the remembered endpoint", "endpoint", c.current, "server", c.trusted)
			c.moveTo(c.trusted, now)
		}
	case c.current != c.trusted || now.Sub(c.since) < candidateRetryAfter || !failing:
	case c.candidate != "":
		slog.Warn("control endpoint unreachable; trying the endpoint the panel advertised last", "endpoint", c.current, "server", c.candidate)
		c.moveTo(c.candidate, now)
	case fallback != "":
		slog.Warn("control endpoint unreachable; trying the panel URL", "endpoint", c.current, "server", fallback)
		c.moveTo(fallback, now)
	}
}

// fallback is the panel URL tried again while the remembered endpoint, a
// direct one, goes unanswered, or "". It is the panel URL a panel answered
// through last, else the one the Agent was installed with: once a panel moved
// the Agent to another panel URL, the installed one may reach an old panel.
// A direct address is never dialled again unless a panel advertises it.
func (c *controlEndpoints) fallback() string {
	panel := c.panel
	if panel == "" && webSocketEndpoint(c.origin) {
		panel = c.origin
	}
	if panel == "" || panel == c.trusted || webSocketEndpoint(c.trusted) {
		return ""
	}
	// Never from an encrypted endpoint to a plain-text (test) panel URL.
	if strings.HasPrefix(panel, "ws://") && !strings.HasPrefix(c.trusted, "http://") {
		return ""
	}
	return panel
}
