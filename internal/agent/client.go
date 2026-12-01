package agent

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

func Run(ctx context.Context, e *Engine, server, token string) error {
	if token == "" || server == "" {
		return errors.New("server and node token required")
	}
	saved, err := e.redirectedControlEndpoint(server)
	if err != nil {
		return err
	}
	endpoints := newControlEndpoints(server, saved, time.Now)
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
	for ctx.Err() == nil {
		server := endpoints.current
		target, transport, err := controlEndpoint(server)
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(transport), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<20), grpc.MaxCallSendMsgSize(16<<20)))
		if err != nil {
			return err
		}
		started := time.Now()
		exchanged, err := runSession(ctx, e, pb.NewControlClient(conn), token, controlSession{
			server:      server,
			follow:      endpoints.follow,
			established: func() error { return endpoints.established(e) },
		})
		conn.Close()
		if ctx.Err() != nil {
			break
		}
		// A panel that answers and then drops the stream at once must not be
		// redialled every second.
		if exchanged && time.Since(started) >= stableSession {
			backoff.reset()
		}
		endpoints.ended(exchanged)
		var redirect *controlRedirect
		if errors.As(err, &redirect) {
			endpoints.redirect(redirect.endpoint)
			slog.Info("panel advertised a new control endpoint; trying it", "server", redirect.endpoint)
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

type controlSession struct {
	server string
	// follow reports whether an endpoint advertised by the panel may be tried.
	follow func(endpoint string) bool
	// established runs once, after the first configuration is applied.
	established func() error
}

// runSession reports whether the panel answered at least once before the
// session ended.
func runSession(parent context.Context, e *Engine, client pb.ControlClient, token string, s controlSession) (bool, error) {
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(parent, "authorization", "Bearer "+token))
	defer cancel()
	stream, err := client.Connect(ctx)
	if err != nil {
		return false, err
	}
	exchanged, established, applied := false, false, false
	var applyError, invalidEndpoint string
	for {
		// Idle allowance goes back only while the panel's configurations are
		// being applied, so the panel can issue it again when the user returns.
		report, err := e.reportUsage(applied)
		if err != nil {
			return exchanged, err
		}
		// Cancel an unresponsive stream rather than trusting TCP keepalive indefinitely.
		watchdog := time.AfterFunc(8*time.Second, cancel)
		if err = stream.Send(report); err != nil {
			watchdog.Stop()
			return exchanged, err
		}
		config, err := stream.Recv()
		watchdog.Stop()
		if err != nil {
			return exchanged, err
		}
		exchanged = true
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
			applied = false
		} else {
			if applyError != "" {
				slog.Info("configuration applied", "revision", config.Revision)
				applyError = ""
			}
			applied = true
			if !established {
				established = true
				slog.Info("control session established", "server", s.server)
				if s.established != nil {
					if err := s.established(); err != nil {
						return exchanged, err
					}
				}
			}
		}
		if endpoint := config.ControlEndpoint; endpoint != "" && endpoint != s.server && endpoint != invalidEndpoint && (s.follow == nil || s.follow(endpoint)) {
			if _, _, err := controlEndpoint(endpoint); err != nil {
				slog.Warn("ignoring invalid control endpoint advertised by the panel", "endpoint", endpoint, "error", err)
				invalidEndpoint = endpoint
			} else {
				return exchanged, &controlRedirect{endpoint: endpoint}
			}
		}
		select {
		case <-ctx.Done():
			return exchanged, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
