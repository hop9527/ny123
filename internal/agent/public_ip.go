package agent

import (
	"context"
	"sync"
	"time"

	"github.com/nekopass/nekopass/internal/ddns"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

// Services that answer with the caller's public address, tried in order
// until one answers. Not every network reaches every service: api.ipify.org
// refuses connections from mainland China, where icanhazip and ip.sb answer.
// The lookups never use the control connection's proxy, so the address is
// the one this machine reaches the internet from.
var (
	publicIPv4Sources = []string{"https://api.ipify.org", "https://ipv4.icanhazip.com", "https://api-ipv4.ip.sb/ip"}
	publicIPv6Sources = []string{"https://api6.ipify.org", "https://ipv6.icanhazip.com", "https://api-ipv6.ip.sb/ip"}
)

// publicIPAttempt bounds one lookup, so that an unreachable service leaves
// time for the next one within a cycle.
var publicIPAttempt = 5 * time.Second

// publicIPLookup finds this machine's public address of one family. It
// starts with the service that answered last, so a service the network
// cannot reach is not asked again every cycle.
type publicIPLookup struct {
	sources []string
	v6      bool
	first   int
}

// find returns the first address a service answers with, or "".
func (l *publicIPLookup) find(ctx context.Context, client *ddns.Client) string {
	for i := range l.sources {
		index := (l.first + i) % len(l.sources)
		attempt, cancel := context.WithTimeout(ctx, publicIPAttempt)
		address, err := client.Address(attempt, l.sources[index], l.v6)
		cancel()
		if err == nil {
			l.first = index
			return address
		}
		if ctx.Err() != nil {
			break
		}
	}
	return ""
}

// DDNS already reports observations. The controller enables independent
// discovery between samples for inventory and continuously for notifications.
func (e *Engine) configurePublicIP(enabled bool) {
	if enabled == (e.publicIPCancel != nil) {
		return
	}
	if e.publicIPCancel != nil {
		e.publicIPCancel()
		e.publicIPCancel = nil
	}
	e.publicIP.Store(nil)
	if !enabled {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.publicIPCancel = cancel
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		client := e.ddnsClient()
		defer client.Close()
		ipv4 := &publicIPLookup{sources: publicIPv4Sources}
		ipv6 := &publicIPLookup{sources: publicIPv6Sources, v6: true}
		for ctx.Err() == nil {
			// Both families at once; each tries its services in turn.
			cycle, finish := context.WithTimeout(ctx, time.Duration(max(len(publicIPv4Sources), len(publicIPv6Sources)))*publicIPAttempt+5*time.Second)
			var v4, v6 string
			var lookups sync.WaitGroup
			lookups.Add(2)
			go func() { defer lookups.Done(); v4 = ipv4.find(cycle, client) }()
			go func() { defer lookups.Done(); v6 = ipv6.find(cycle, client) }()
			lookups.Wait()
			finish()
			e.mu.Lock()
			if ctx.Err() == nil && !e.closed {
				e.publicIP.Store(&pb.PublicIPStatus{Ipv4: v4, Ipv6: v6, CheckedUnix: time.Now().Unix()})
			}
			e.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			case <-e.publicIPWake:
			}
		}
	}()
}
