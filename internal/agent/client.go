package agent

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Run keeps the Agent connected to its panel. server is the installed control
// endpoint and token the installed node token, which may be a node's join
// token: the panel then answers with this server's own credential, which is
// stored and used from then on.
func Run(ctx context.Context, e *Engine, server, token string) error {
	if token == "" || server == "" {
		return errors.New("server and node token required")
	}
	endpoints, err := e.controlEndpoints(server, time.Now)
	if err != nil {
		return err
	}
	// A credential issued for another installed token is not used: the
	// machine was installed with a new connect command and enrols with it
	// again, keeping its instance, so the panel finds the server it joined.
	credential, err := e.state.Credential(token)
	if err != nil {
		return err
	}
	c, err := e.state.Config()
	if err != nil {
		return err
	}
	// A stored configuration that no longer applies must not keep the node away
	// from the panel, which can replace it and shows the error.
	if err = e.Apply(c); err != nil {
		slog.Error("stored configuration not applied; waiting for the panel", "error", err)
	}
	go e.collectProbe(ctx)
	var backoff reconnectBackoff
	redirects := 0
	releaseIdle := false
	for ctx.Err() == nil {
		current := token
		if credential != "" {
			current = credential
		}
		started := time.Now()
		exchanged := false
		stream, err := dialControl(ctx, endpoints.current, current)
		if err == nil {
			exchanged, err = runSession(ctx, e, stream, current, endpoints, releaseIdle)
			stream.Close()
		}
		if ctx.Err() != nil {
			break
		}
		var issued *credentialIssued
		if errors.As(err, &issued) {
			other, err := e.joinedAnotherServer(issued)
			if err != nil {
				return err
			}
			// Accounting kept from a server this machine no longer belongs
			// to would be refused for the new one. The running configuration
			// keeps recording, so the accounting is archived at the next
			// start, before anything is forwarded.
			if other {
				held, err := e.state.HasAccounting()
				if err != nil {
					return err
				}
				if held {
					if err = e.state.SaveCredentialForNewServer(issued.token, token); err != nil {
						return err
					}
					slog.Warn("joined as a new server; restarting to archive the previous server's accounting")
					return ErrStateReset
				}
			}
			if err = e.state.SaveCredential(issued.token, token); err != nil {
				return err
			}
			credential = issued.token
			slog.Info("server joined its node; reconnecting with its own credential")
			continue
		}
		if credential != "" && status.Code(err) == codes.Unauthenticated {
			// The panel no longer knows this server (it was deleted). The
			// installed token can enrol it again if it is a join token.
			slog.Warn("server credential refused; using the installed token", "error", err)
			if err = e.state.SaveCredential("", ""); err != nil {
				return err
			}
			credential = ""
		}
		// A panel that answers and then drops the stream at once must not be
		// redialled every second.
		if exchanged && time.Since(started) >= stableSession {
			backoff.reset()
		}
		endpoints.ended(exchanged)
		// The panel stores a report before refusing a configuration too large
		// to send, so idle allowance can still be returned through it.
		releaseIdle = status.Code(err) == codes.ResourceExhausted
		var redirect *controlRedirect
		if errors.As(err, &redirect) {
			endpoints.redirect(redirect.endpoint)
			slog.Info("panel advertised a new control endpoint; moving to it", "server", redirect.endpoint)
			if redirects++; redirects == 1 {
				continue
			}
		} else {
			redirects = 0
		}
		delay := backoff.delay()
		if redirect == nil {
			slog.Warn("control connection interrupted; retaining configuration and finite allowance", "error", err, "retry_in", delay.Round(100*time.Millisecond))
		}
		// Persist usage even while disconnected, without releasing idle
		// allowance that only the panel could issue again.
		if _, err = e.reportUsage(false); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
	return nil
}

// Reconnect delays double while the panel stays unreachable, so a recovering
// panel is not met by every node at the same moment.
const (
	reconnectMinDelay = time.Second
	reconnectMaxDelay = 30 * time.Second
	// stableSession is how long a session must last before the next reconnect
	// starts again from reconnectMinDelay.
	stableSession = 30 * time.Second
	// reportInterval is how long a session waits between a report and the next
	// one. Every report locks every account and checkpoints the state, so a
	// one-second cadence spent a fixed cost per second on both nodes for
	// allowance and rule counters the panel does not need that often.
	reportInterval = 2 * time.Second
)

type reconnectBackoff struct{ next time.Duration }

func (b *reconnectBackoff) reset() { b.next = 0 }

// delay returns the wait before the next attempt: between half and all of the
// current step, which doubles up to reconnectMaxDelay.
func (b *reconnectBackoff) delay() time.Duration {
	if b.next == 0 {
		b.next = reconnectMinDelay
	} else {
		b.next = min(2*b.next, reconnectMaxDelay)
	}
	return b.next/2 + rand.N(b.next/2+1)
}

// joinedAnotherServer reports whether the server a join gave this machine is
// another server than the one whose accounting the state holds: the panel
// says the server is new to this machine, the stored configuration names
// another server, or the stored credential is another one (the token was
// switched back to a node served before). Equal IDs prove nothing: another
// panel numbers its servers the same way.
func (e *Engine) joinedAnotherServer(issued *credentialIssued) (bool, error) {
	if issued.fresh {
		return true, nil
	}
	config, err := e.state.Config()
	if err != nil {
		return false, err
	}
	if held := config.GetNode().GetNodeId(); held != 0 && issued.server != 0 && held != issued.server {
		return true, nil
	}
	stored, err := e.state.StoredCredential()
	return stored != "" && stored != issued.token, err
}

// credentialIssued ends a session in which the panel issued this server its
// own credential after it connected with its node's join token.
type credentialIssued struct {
	token string
	fresh bool
	// server is the joined server's ID; 0 from panels that do not send it.
	server int64
}

func (c *credentialIssued) Error() string { return "server credential issued" }

type probeResult struct {
	endpoint string
	err      error
}

// runSession reports whether the panel answered at least once before the
// session ended. token authenticated the session; terminal relays present it
// too. releaseIdle lets the first report return idle allowance; later
// reports do once the panel has answered.
func runSession(ctx context.Context, e *Engine, stream controlStream, token string, endpoints *controlEndpoints, releaseIdle bool) (bool, error) {
	exchanged := false
	var applyError, invalidEndpoint, probing string
	probes := make(chan probeResult, 1)
	// A finished rule diagnosis rides on the next report.
	diagnostics := make(chan *pb.RuleDiagnosticResult, 1)
	for {
		select {
		case result := <-probes:
			probing = ""
			switch {
			case result.err != nil:
				wait := endpoints.probeFailed(result.endpoint)
				slog.Warn("advertised control endpoint unreachable; keeping the current one", "endpoint", result.endpoint, "server", endpoints.current, "error", result.err, "retry_after", wait)
			case result.endpoint == endpoints.candidate:
				return exchanged, &controlRedirect{endpoint: result.endpoint}
			}
			// The panel advertised another endpoint meanwhile: the next
			// answer probes that one.
		default:
		}
		// Idle allowance goes back only to a panel that is answering, which
		// can issue it again when the user returns.
		report, err := e.reportUsage(releaseIdle)
		if err != nil {
			return exchanged, err
		}
		select {
		case report.RuleDiagnostic = <-diagnostics:
		default:
		}
		// The administrator learns at once why a terminal cannot open.
		report.TerminalFailures = e.terminals.takeFailures()
		// Close an unresponsive stream rather than trusting TCP keepalive indefinitely.
		watchdog := time.AfterFunc(8*time.Second, stream.Close)
		if err = stream.Send(report); err != nil {
			watchdog.Stop()
			return exchanged, err
		}
		config, err := stream.Recv()
		watchdog.Stop()
		if err != nil {
			return exchanged, err
		}
		if token := config.ServerCredential; token != "" {
			// The answer to a join token carries no configuration: applying
			// it would stop every listener.
			if !credentialPattern.MatchString(token) {
				return exchanged, errors.New("panel issued an invalid server credential")
			}
			return exchanged, &credentialIssued{token: token, fresh: config.FreshServer, server: config.GetNode().GetNodeId()}
		}
		e.acknowledge(report)
		if !exchanged {
			exchanged = true
			slog.Info("control session established", "server", endpoints.current)
			if err := endpoints.answered(); err != nil {
				return exchanged, err
			}
		}
		releaseIdle = true
		if err = e.Apply(config); err != nil {
			if errors.Is(err, errEngineClosed) {
				return exchanged, err
			}
			// Stay connected: the next report carries the error to the panel,
			// which keeps seeing the node and can send a corrected configuration.
			if err.Error() != applyError {
				slog.Warn("configuration not applied; keeping the running configuration", "revision", config.Revision, "error", err)
				applyError = err.Error()
			}
		} else if applyError != "" {
			slog.Info("configuration applied", "revision", config.Revision)
			applyError = ""
		}
		// Terminal sessions outlive this control session: they end with the
		// Agent, not with a reconnect.
		e.startTerminals(ctx, config.TerminalRequests, token)
		if task := config.RuleDiagnostic; task != nil {
			e.startRuleDiagnostic(ctx, task, endpoints.current, diagnostics)
		}
		if endpoint := config.ControlEndpoint; endpoint != "" && endpoint != invalidEndpoint && endpoint != probing {
			if err := validControlEndpoint(endpoint); err != nil {
				slog.Warn("ignoring invalid control endpoint advertised by the panel", "endpoint", endpoint, "error", err)
				invalidEndpoint = endpoint
			} else if move, err := endpoints.advertised(endpoint); err != nil {
				return exchanged, err
			} else if move && probing == "" {
				// Check the new endpoint without leaving the working session.
				probing = endpoint
				go func() { probes <- probeResult{endpoint, probeControlEndpoint(ctx, endpoint)} }()
			}
		}
		select {
		case <-ctx.Done():
			return exchanged, ctx.Err()
		case <-time.After(reportInterval):
		}
	}
}
