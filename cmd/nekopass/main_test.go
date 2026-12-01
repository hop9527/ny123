package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// captureLog sends the default logger to a buffer until the test ends. Read it
// only after every goroutine that logs has finished.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &out
}

func superviseInBackground(t *testing.T, ctx context.Context, loop func(context.Context)) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		supervise(ctx, "fixture loop", loop)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not return")
	}
}

func TestSuperviseRestartsPanickingLoop(t *testing.T) {
	out := captureLog(t)
	defer func(delay time.Duration) { loopRestartDelay = delay }(loopRestartDelay)
	loopRestartDelay = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs atomic.Int32
	superviseInBackground(t, ctx, func(ctx context.Context) {
		if runs.Add(1) < 3 {
			panic("fixture failure")
		}
		cancel()
	})
	if runs.Load() != 3 {
		t.Fatalf("loop ran %d times, want 3", runs.Load())
	}
	log := out.String()
	if strings.Count(log, "background loop panicked") != 2 || !strings.Contains(log, "fixture failure") || !strings.Contains(log, "TestSuperviseRestartsPanickingLoop") {
		t.Fatalf("panics not logged with their stack:\n%s", log)
	}
}

func TestSuperviseStopsWithContextOrNormalReturn(t *testing.T) {
	captureLog(t)
	ctx, cancel := context.WithCancel(context.Background())
	var runs atomic.Int32
	superviseInBackground(t, ctx, func(context.Context) {
		runs.Add(1)
		cancel()
		panic("during shutdown")
	})
	superviseInBackground(t, context.Background(), func(context.Context) { runs.Add(1) })
	if runs.Load() != 2 {
		t.Fatalf("loops ran %d times, want 2: no restart after shutdown or a normal return", runs.Load())
	}
}

type panickingControl struct{ pb.UnimplementedControlServer }

func (panickingControl) Connect(grpc.BidiStreamingServer[pb.AgentMessage, pb.ControlMessage]) error {
	panic("fixture handler failure")
}

func TestControlServerSurvivesHandlerPanics(t *testing.T) {
	out := captureLog(t)
	ln := bufconn.Listen(1 << 20)
	server := grpc.NewServer(controlServerOptions()...)
	pb.RegisterControlServer(server, panickingControl{})
	go server.Serve(ln)
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///control", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return ln.DialContext(ctx) }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewControlClient(conn)
	// The second stream proves the process and listener survived the first.
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		stream, err := client.Connect(ctx)
		if err == nil {
			_, err = stream.Recv()
		}
		cancel()
		if status.Code(err) != codes.Internal {
			t.Fatalf("panicking handler returned %v, want Internal", err)
		}
	}
	server.Stop()
	log := out.String()
	for _, want := range []string{"gRPC handler panicked", pb.Control_Connect_FullMethodName, "fixture handler failure", "panickingControl.Connect"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log lacks %q:\n%s", want, log)
		}
	}
	_, err = recoverUnary(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/fixture/Unary"}, func(context.Context, any) (any, error) { panic("fixture unary failure") })
	if status.Code(err) != codes.Internal {
		t.Fatalf("panicking unary handler returned %v, want Internal", err)
	}
}
