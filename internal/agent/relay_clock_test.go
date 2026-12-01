package agent

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestTunnelWallSeconds(t *testing.T) {
	// After a second boundary, a clock that stopped refreshing stays behind it.
	next := time.Now().Truncate(time.Second).Add(time.Second)
	time.Sleep(time.Until(next) + 5*wallClockRefresh)
	got := wallSeconds()
	after := time.Now().Unix()
	if got < next.Unix() || got > after {
		t.Fatalf("wall seconds %d outside [%d, %d]", got, next.Unix(), after)
	}
}

func TestUDPExitIdleAfterLastSuccessfulWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var e Engine
		e.node.Store(&pb.NodeConfig{UdpIdleTimeoutSeconds: 1})
		client, peer := net.Pipe()
		target, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.relayDatagrams(context.Background(), peer, target, func() bool { return true })
		}()
		synctest.Wait()
		for i := range 4 {
			time.Sleep(750 * time.Millisecond)
			src, dst := client, server
			if i%2 != 0 {
				src, dst = dst, src
			}
			if _, err := src.Write([]byte{byte(i)}); err != nil {
				t.Fatalf("active relay closed: %v", err)
			}
			var got [1]byte
			if n, err := dst.Read(got[:]); err != nil || n != 1 || got[0] != byte(i) {
				t.Fatalf("datagram %d: n=%d data=%v err=%v", i, n, got, err)
			}
			synctest.Wait()
		}
		time.Sleep(900 * time.Millisecond)
		select {
		case <-done:
			t.Fatal("relay expired less than one second after the last write")
		default:
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("relay stayed open after the idle timeout")
		}
	})
}
