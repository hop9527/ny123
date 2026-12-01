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
	origin := server
	server, err := e.redirectedControlEndpoint(origin)
	if err != nil {
		return err
	}
	c, err := e.state.Config()
	if err != nil {
		return err
	}
	if err = e.Apply(c); err != nil {
		return err
	}
	go e.collectProbe(ctx)
	var backoff reconnectBackoff
	for ctx.Err() == nil {
		target, transport, err := controlEndpoint(server)
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(transport), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<20), grpc.MaxCallSendMsgSize(16<<20)))
		if err != nil {
			return err
		}
		exchanged, err := runSession(ctx, e, pb.NewControlClient(conn), token, server)
		conn.Close()
		if ctx.Err() != nil {
			break
		}
		if exchanged {
			backoff.reset()
		}
		var redirect *controlRedirect
		if errors.As(err, &redirect) {
			if err := e.saveControlEndpoint(origin, redirect.endpoint); err != nil {
				return err
			}
			server = redirect.endpoint
			slog.Info("control endpoint changed; reconnecting", "server", server)
			continue
		}
		delay := backoff.delay()
		slog.Warn("control connection interrupted; retaining configuration and finite allowance", "error", err, "retry_in", delay.Round(100*time.Millisecond))
		// Persist usage even while disconnected.
		if _, err = e.Report(); err != nil {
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

// runSession reports whether at least one configuration was received and
// applied before the session ended.
func runSession(parent context.Context, e *Engine, client pb.ControlClient, token, server string) (bool, error) {
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(parent, "authorization", "Bearer "+token))
	defer cancel()
	stream, err := client.Connect(ctx)
	if err != nil {
		return false, err
	}
	exchanged := false
	for {
		report, err := e.Report()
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
		if err = e.Apply(config); err != nil {
			return exchanged, err
		}
		exchanged = true
		if config.ControlEndpoint != "" && config.ControlEndpoint != server {
			if _, _, err := controlEndpoint(config.ControlEndpoint); err != nil {
				return exchanged, err
			}
			return exchanged, &controlRedirect{endpoint: config.ControlEndpoint}
		}
		select {
		case <-ctx.Done():
			return exchanged, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
