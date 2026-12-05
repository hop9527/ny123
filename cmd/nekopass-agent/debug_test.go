package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

// The profiler must serve the pprof endpoints on exactly the address it was
// given and stop when the agent's context ends.
func TestStartDebugServerServesPprofAndStops(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve address: %v", err)
	}
	addr := ln.Addr().String()
	ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := startDebugServer(ctx, addr); err != nil {
		t.Fatalf("start debug server: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/debug/pprof/")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("pprof status = %d", resp.StatusCode)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("debug server never answered: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	deadline = time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err != nil {
			return
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("debug server kept listening after its context ended")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
