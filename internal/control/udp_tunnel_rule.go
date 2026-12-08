package control

import (
	"context"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

// applyUDPExitProtocols points each UDP rule at the UDP tunnel its exit
// publishes. The rule query carries one tunnel protocol per egress node, and
// that value is the node's TCP tunnel: an exit serving both transports would
// otherwise send UDP rules through TCP, losing the datagram path the UDP
// listener exists for.
func applyUDPExitProtocols(ctx context.Context, tx pgx.Tx, out *pb.ControlMessage) error {
	ids := map[int64]bool{}
	for _, rule := range out.Rules {
		if rule.Protocol == "udp" && rule.EgressNodeId != 0 {
			ids[rule.EgressNodeId] = true
		}
	}
	if len(ids) == 0 {
		return nil
	}
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	rows, err := tx.Query(ctx, "SELECT id,tunnel_udp_protocol FROM nodes WHERE id=ANY($1::bigint[])", list)
	if err != nil {
		return err
	}
	defer rows.Close()
	udpProtocols := map[int64]string{}
	for rows.Next() {
		var id int64
		var protocol string
		if err = rows.Scan(&id, &protocol); err != nil {
			return err
		}
		if protocol != "" {
			udpProtocols[id] = protocol
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	assignUDPExitProtocols(out.Rules, udpProtocols)
	return nil
}

// assignUDPExitProtocols rewrites only UDP rules, and only where the exit
// publishes a UDP tunnel; TCP rules keep the exit's main protocol.
func assignUDPExitProtocols(rules []*pb.Rule, udpProtocols map[int64]string) {
	for _, rule := range rules {
		if rule.Protocol != "udp" {
			continue
		}
		if protocol := udpProtocols[rule.EgressNodeId]; protocol != "" {
			rule.TunnelProtocol = protocol
		}
	}
}
