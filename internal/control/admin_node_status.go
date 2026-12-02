package control

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/nekopass/nekopass/internal/ddns"
	"google.golang.org/grpc/peer"
)

type statusServer struct {
	ID                 int64           `json:"id"`
	Name               string          `json:"name"`
	Enabled            bool            `json:"enabled"`
	Online             bool            `json:"online"`
	Bound              bool            `json:"bound"`
	Weight             int             `json:"weight"`
	TerminalConfigured bool            `json:"terminal_configured"`
	PublicAddress      string          `json:"public_address"`
	TunnelHost         string          `json:"tunnel_public_host"`
	ReportedIPv4       string          `json:"reported_ipv4,omitempty"`
	ReportedIPv6       string          `json:"reported_ipv6,omitempty"`
	PeerIP             string          `json:"peer_ip,omitempty"`
	LastSeen           *time.Time      `json:"last_seen"`
	ProbeReceived      *time.Time      `json:"probe_received_at"`
	TodayTX            *int64          `json:"today_tx_bytes"`
	TodayRX            *int64          `json:"today_rx_bytes"`
	Metrics            json.RawMessage `json:"metrics"`
}

type statusNode struct {
	ID      int64          `json:"id"`
	Name    string         `json:"name"`
	Enabled bool           `json:"enabled"`
	Servers []statusServer `json:"servers"`
}

func observedStatusIP(value string) string {
	ip, err := netip.ParseAddr(value)
	if err != nil || !ddns.DefaultConfig().AllowsAddress(ip, ip.Is6()) {
		return ""
	}
	return ip.String()
}

func configuredStatusAddress(value string) string {
	ip, err := netip.ParseAddr(strings.Trim(value, "[]"))
	if err == nil && ip.Unmap().IsUnspecified() {
		return ""
	}
	return value
}

func (s *Server) directStatusIP(p *peer.Peer) string {
	if p == nil || p.Addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil || s.trustedProxy(net.ParseIP(host)) {
		return ""
	}
	return observedStatusIP(host)
}

func (s *Server) adminNodeStatus(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	// A node's original Agent is the first server. Its ID and probe history
	// survive migration. Optional plan groups do not affect this inventory.
	rows, err := s.Pool.Query(r.Context(), `WITH servers AS (
		SELECT n.id, n.name, n.enabled, n.public_address, n.tunnel_public_host,
			COALESCE(n.parent_node_id,n.id) AS owner_id, n.server_weight AS weight,
			(n.terminal_url<>'') AS terminal_configured,
			(n.instance_id<>'' OR n.last_seen IS NOT NULL) AS bound,
			ips.ipv4 AS reported_ipv4, ips.ipv6 AS reported_ipv6,
			n.last_seen, n.probe_received_at, COALESCE(n.last_seen > now()-interval '12 seconds', false) AS online,
			CASE WHEN pc.node_id IS NOT NULL THEN COALESCE(d.tx_bytes, 0) END AS today_tx_bytes,
			CASE WHEN pc.node_id IS NOT NULL THEN COALESCE(d.rx_bytes, 0) END AS today_rx_bytes,
			CASE WHEN n.enabled AND n.last_seen > now()-interval '12 seconds'
				AND n.probe_received_at > now()-make_interval(secs => GREATEST(n.probe_interval_seconds*3,15))
				THEN n.probe END AS metrics
		FROM nodes n
		LEFT JOIN node_ip_state ips ON ips.node_id=n.id
		LEFT JOIN node_probe_counters pc ON pc.node_id=n.id
		LEFT JOIN node_probe_traffic_daily d ON d.node_id=n.id AND d.day=(now() AT TIME ZONE 'Asia/Shanghai')::date
	)
	SELECT owner.id, owner.name, owner.enabled, to_jsonb(s)
	FROM servers s JOIN nodes owner ON owner.id=s.owner_id
	ORDER BY owner.id,(s.id=owner.id) DESC,s.id`)
	if err != nil {
		s.dbError(w, err)
		return
	}
	defer rows.Close()
	nodes := []statusNode{}
	for rows.Next() {
		var node statusNode
		var member statusServer
		if err = rows.Scan(&node.ID, &node.Name, &node.Enabled, &member); err != nil {
			s.dbError(w, err)
			return
		}
		member.PublicAddress = configuredStatusAddress(member.PublicAddress)
		member.TunnelHost = configuredStatusAddress(member.TunnelHost)
		member.ReportedIPv4 = observedStatusIP(member.ReportedIPv4)
		member.ReportedIPv6 = observedStatusIP(member.ReportedIPv6)
		if ip, ok := s.statusPeers.Load(member.ID); ok {
			member.PeerIP = *ip.(*string)
		}
		if len(nodes) == 0 || nodes[len(nodes)-1].ID != node.ID {
			nodes = append(nodes, node)
		}
		current := &nodes[len(nodes)-1]
		current.Servers = append(current.Servers, member)
	}
	if err = rows.Err(); err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nodes)
}
