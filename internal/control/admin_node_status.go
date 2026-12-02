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
	ID            int64           `json:"id"`
	Name          string          `json:"name"`
	Enabled       bool            `json:"enabled"`
	Online        bool            `json:"online"`
	Role          *string         `json:"role"`
	PublicAddress string          `json:"public_address"`
	TunnelHost    string          `json:"tunnel_public_host"`
	ReportedIPv4  string          `json:"reported_ipv4,omitempty"`
	ReportedIPv6  string          `json:"reported_ipv6,omitempty"`
	PeerIP        string          `json:"peer_ip,omitempty"`
	LastSeen      *time.Time      `json:"last_seen"`
	ProbeReceived *time.Time      `json:"probe_received_at"`
	TodayTX       *int64          `json:"today_tx_bytes"`
	TodayRX       *int64          `json:"today_rx_bytes"`
	Metrics       json.RawMessage `json:"metrics"`
}

type statusServerGroup struct {
	ID      *int64          `json:"id"`
	Name    *string         `json:"name"`
	Enabled *bool           `json:"enabled"`
	Servers []*statusServer `json:"servers"`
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
	// Empty groups and unassigned servers are both useful to an administrator.
	// A server in multiple groups has the same probe but a group-specific role.
	rows, err := s.Pool.Query(r.Context(), `WITH servers AS (
		SELECT n.id, n.name, n.enabled, n.public_address, n.tunnel_public_host,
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
	SELECT g.id, g.name, g.enabled,
		CASE WHEN s.id IS NOT NULL THEN to_jsonb(s) || jsonb_build_object('role', m.role) END
	FROM node_groups g
	LEFT JOIN node_group_members m ON m.group_id=g.id
	FULL JOIN servers s ON s.id=m.node_id
	ORDER BY g.sort_order NULLS LAST, g.id NULLS LAST, s.id`)
	if err != nil {
		s.dbError(w, err)
		return
	}
	defer rows.Close()
	groups := []statusServerGroup{}
	var previousID int64 = -1
	for rows.Next() {
		var g statusServerGroup
		var member *statusServer
		if err = rows.Scan(&g.ID, &g.Name, &g.Enabled, &member); err != nil {
			s.dbError(w, err)
			return
		}
		var id int64 // The unassigned group has no database ID.
		if g.ID != nil {
			id = *g.ID
		}
		if previousID != id {
			g.Servers = []*statusServer{}
			groups = append(groups, g)
			previousID = id
		}
		if member != nil {
			member.PublicAddress = configuredStatusAddress(member.PublicAddress)
			member.TunnelHost = configuredStatusAddress(member.TunnelHost)
			member.ReportedIPv4 = observedStatusIP(member.ReportedIPv4)
			member.ReportedIPv6 = observedStatusIP(member.ReportedIPv6)
			if ip, ok := s.statusPeers.Load(member.ID); ok {
				member.PeerIP = *ip.(*string)
			}
			group := &groups[len(groups)-1]
			group.Servers = append(group.Servers, member)
		}
	}
	if err = rows.Err(); err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, groups)
}
