package agent

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/protobuf/proto"
)

func TestExitSharesRuleIDBetweenAuthenticatedIngressServers(t *testing.T) {
	for _, protocol := range []string{"plain_tcp", "tls_h2"} {
		t.Run(protocol, func(t *testing.T) {
			target, _ := inboundEcho(t, false)
			secondTarget, _ := inboundEcho(t, false)
			engine, transport, config, first := h2Fixture(t, target)
			config.Node.TunnelProtocol = protocol
			first.TunnelProtocol = protocol
			second := proto.Clone(first).(*pb.Rule)
			second.IngressNodeId++
			second.TunnelToken = strings.Repeat("b", 64)
			secondGrant := proto.Clone(config.EgressRules[0]).(*pb.EgressRule)
			secondGrant.IngressNodeId = second.IngressNodeId
			secondGrant.Targets = []string{secondTarget}
			config.EgressRules = append(config.EgressRules, secondGrant)
			config.TunnelLinks = append(config.TunnelLinks, &pb.TunnelLink{IngressNodeId: second.IngressNodeId, Token: second.TunnelToken})
			if err := engine.Apply(config); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			dial := func(r *pb.Rule, addr string) (net.Conn, error) {
				if protocol == "tls_h2" {
					return transport.Dial(ctx, ctx, r, addr)
				}
				return dialTunnel(ctx, r, addr)
			}
			allowed := func(r *pb.Rule, addr string) {
				t.Helper()
				conn, err := dial(r, addr)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if _, err := io.WriteString(conn, "ok"); err != nil {
					t.Fatal(err)
				}
				buf := make([]byte, 2)
				if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ok" {
					t.Fatal("missing forwarded echo", err)
				}
			}
			denied := func(r *pb.Rule, addr string) {
				t.Helper()
				if conn, err := dial(r, addr); err == nil {
					conn.Close()
					t.Fatal("accepted unauthorized ingress identity or target")
				}
			}
			allowed(first, target)
			allowed(second, secondTarget)
			denied(first, secondTarget)
			denied(second, target)
			impostor := proto.Clone(second).(*pb.Rule)
			impostor.TunnelToken = first.TunnelToken
			denied(impostor, secondTarget)
			config.EgressRules = config.EgressRules[1:]
			if err := engine.Apply(config); err != nil {
				t.Fatal(err)
			}
			denied(first, target)
			allowed(second, secondTarget)
		})
	}
}
