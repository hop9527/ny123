package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	_ "net/http/pprof" // registers /debug/pprof on http.DefaultServeMux
	"time"
)

// debugReadHeader bounds how long a debug client may take to send headers.
const debugReadHeader = 10 * time.Second

// startDebugServer serves the pprof endpoints of http.DefaultServeMux on addr
// until ctx ends. It is off unless the operator passes -debug-listen, because
// a profile exposes heap and goroutine contents of the node.
func startDebugServer(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.DefaultServeMux, ReadHeaderTimeout: debugReadHeader}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	slog.Warn("debug profiler listening; anyone who reaches this address can read process memory profiles", "address", ln.Addr().String())
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("debug profiler stopped", "error", err)
		}
	}()
	return nil
}
