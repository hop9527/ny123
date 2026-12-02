package agent

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func Run(ctx context.Context, e *Engine, server, token string) error {
	if token == "" || server == "" {
		return errors.New("server and node token required")
	}
	endpoints, err := e.controlEndpoints(server, time.Now)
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
		target, transport, err := controlEndpoint(endpoints.current)
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(transport), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<20), grpc.MaxCallSendMsgSize(16<<20)))
		if err != nil {
			return err
		}
		started := time.Now()
		exchanged, err := runSession(ctx, e, pb.NewControlClient(conn), token, endpoints, releaseIdle)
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
		// The panel stores a report before refusing a configuration too large
		// to send, so idle allowance can still be returned through it.
		releaseIdle = status.Code(err) == codes.ResourceExhausted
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

// runSession reports whether the panel answered at least once before the
// session ended. releaseIdle lets the first report return idle allowance;
// later reports do once the panel has answered.
func runSession(parent context.Context, e *Engine, client pb.ControlClient, token string, endpoints *controlEndpoints, releaseIdle bool) (bool, error) {
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(parent, "authorization", "Bearer "+token))
	defer cancel()
	stream, err := client.Connect(ctx)
	if err != nil {
		return false, err
	}
	exchanged := false
	var applyError, invalidEndpoint string
	for {
		// Idle allowance goes back only to a panel that is answering, which
		// can issue it again when the user returns.
		report, err := e.reportUsage(releaseIdle)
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
		if endpoint := config.ControlEndpoint; endpoint != "" && endpoint != invalidEndpoint {
			if _, _, err := controlEndpoint(endpoint); err != nil {
				slog.Warn("ignoring invalid control endpoint advertised by the panel", "endpoint", endpoint, "error", err)
				invalidEndpoint = endpoint
			} else if move, err := endpoints.advertised(endpoint); err != nil {
				return exchanged, err
			} else if move {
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
