package control

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/nekopass/nekopass/internal/ddns"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"google.golang.org/grpc/peer"
)

// statusUpdate is a server's latest Agent update task.
type statusUpdate struct {
	Generation int64  `json:"generation"`
	Version    string `json:"version"`
	State      string `json:"state"`
	Error      string `json:"error"`
}

type statusServer struct {
	ID              int64         `json:"id"`
	Name            string        `json:"name"`
	Primary         bool          `json:"primary"`
	Enabled         bool          `json:"enabled"`
	Online          bool          `json:"online"`
	Bound           bool          `json:"bound"`
	Weight          int           `json:"weight"`
	Hostname        string        `json:"hostname"`
	AgentVersion    string        `json:"agent_version"`
	ProtocolVersion int32         `json:"protocol_version"`
	UpdateSupported bool          `json:"update_supported"`
	UpdateStatus    *statusUpdate `json:"update_status"`
	// TerminalSupported: the root terminal helper is installed. Terminal: a
	// terminal can be opened now (see openTerminal).
	TerminalSupported bool `json:"terminal_supported"`
	Terminal          bool `json:"terminal"`
	// Deletable: a member server that is disabled or has been offline long
	// enough to be removed.
	Deletable bool `json:"deletable"`
	// The machine description from the latest probe, kept while offline.
	Arch          string     `json:"arch"`
	Platform      string     `json:"platform"`
	Kernel        string     `json:"kernel"`
	CPUModel      string     `json:"cpu_model"`
	CPUCores      int32      `json:"cpu_cores"`
	PublicAddress string     `json:"public_address"`
	TunnelHost    string     `json:"tunnel_public_host"`
	ReportedIPv4  string     `json:"reported_ipv4,omitempty"`
	ReportedIPv6  string     `json:"reported_ipv6,omitempty"`
	PeerIP        string     `json:"peer_ip,omitempty"`
	CountryCode   string     `json:"country_code,omitempty"`
	LastSeen      *time.Time `json:"last_seen"`
	ProbeReceived *time.Time `json:"probe_received_at"`
	BootTime      *time.Time `json:"boot_time"`
	// Traffic forwarded today (UTC+8): TX upload, RX download. Null until
	// the server reports forwarded traffic.
	TodayTX *int64          `json:"today_tx_bytes"`
	TodayRX *int64          `json:"today_rx_bytes"`
	Metrics json.RawMessage `json:"metrics"`
}

type statusNode struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Server weights only matter on exit nodes.
	Ingress bool           `json:"ingress_enabled"`
	Exit    bool           `json:"tunnel_exit_enabled"`
	Servers []statusServer `json:"servers"`
	// Removable: every server of the node is switched off or has been gone
	// for statusDeletableAfter, so deleting the node drops no running machine.
	Removable bool `json:"removable"`
}

// statusDeletableAfter is how long a member server must have been silent
// before the status page offers to delete it.
const statusDeletableAfter = 60 * time.Second

// nodeStatusQuery lists every server with its logical node. A node's original
// Agent is the first server; its ID and probe history survive migration.
// Optional plan groups do not affect this inventory. $1 is the protocol
// version with web terminals, $2 statusDeletableAfter in seconds.
const nodeStatusQuery = `WITH servers AS (
	SELECT n.id, n.name, n.enabled, n.public_address, n.tunnel_public_host,
		COALESCE(n.parent_node_id,n.id) AS owner_id, (n.parent_node_id IS NULL) AS "primary", n.server_weight AS weight,
		n.hostname, n.agent_version, n.protocol_version, n.update_supported, n.terminal_supported,
		(n.instance_id<>'' OR n.last_seen IS NOT NULL) AS bound,
		ips.ipv4 AS reported_ipv4, ips.ipv6 AS reported_ipv6,
		n.last_seen, n.probe_received_at, COALESCE(n.last_seen > now()-interval '12 seconds', false) AS online,
		(n.enabled AND n.terminal_supported AND n.protocol_version >= $1
			AND COALESCE(n.last_seen > now()-interval '12 seconds', false)) AS terminal,
		-- A server may go once it is switched off or gone. The first server is
		-- the node itself, so it may only go when another machine of the node is
		-- online to take over the node's identity.
		((n.parent_node_id IS NOT NULL AND (NOT n.enabled OR n.last_seen IS NULL
			OR n.last_seen < now()-make_interval(secs => $2)))
			OR (n.parent_node_id IS NULL AND (NOT n.enabled OR n.last_seen IS NULL
			OR n.last_seen < now()-make_interval(secs => $2))
			AND EXISTS(SELECT 1 FROM nodes s WHERE s.parent_node_id=n.id AND s.enabled
			AND COALESCE(s.last_seen > now()-interval '12 seconds', false)))) AS deletable,
		COALESCE(n.probe->>'arch','') AS arch, COALESCE(n.probe->>'platform','') AS platform,
		COALESCE(n.probe->>'kernel','') AS kernel, COALESCE((n.probe->>'cpu_cores')::int,0) AS cpu_cores,
		COALESCE(n.probe->>'cpu_model','') AS cpu_model,
		CASE WHEN u.node_id IS NOT NULL THEN jsonb_build_object('generation',u.generation,'version',u.version,
			'state',CASE WHEN u.state='running' AND u.updated_at<now()-interval '15 minutes' THEN 'unconfirmed' ELSE u.state END,
			'error',CASE WHEN u.state='running' AND u.updated_at<now()-interval '15 minutes'
				THEN '超过 15 分钟未收到更新结果，请检查节点连接及更新日志' ELSE u.error END) END AS update_status,
		CASE WHEN pc.ready THEN COALESCE(d.tx_bytes, 0) END AS today_tx_bytes,
		CASE WHEN pc.ready THEN COALESCE(d.rx_bytes, 0) END AS today_rx_bytes,
		CASE WHEN n.enabled AND n.last_seen > now()-interval '12 seconds'
			AND n.probe_received_at > now()-make_interval(secs => GREATEST(n.probe_interval_seconds*3,15))
			THEN n.probe END AS metrics
	FROM nodes n
	LEFT JOIN node_ip_state ips ON ips.node_id=n.id
	LEFT JOIN node_updates u ON u.node_id=n.id
	LEFT JOIN LATERAL (SELECT true AS ready FROM node_traffic_counters WHERE node_id=n.id LIMIT 1) pc ON true
	LEFT JOIN node_probe_traffic_daily d ON d.node_id=n.id AND d.day=(now() AT TIME ZONE 'Asia/Shanghai')::date
)
SELECT owner.id, owner.name, owner.enabled, owner.ingress_enabled, owner.tunnel_exit_enabled, to_jsonb(s),
 COALESCE((SELECT bool_and(NOT (m.enabled AND COALESCE(m.last_seen>now()-interval '12 seconds',false)))
  FROM nodes m WHERE COALESCE(m.parent_node_id,m.id)=owner.id), false) AS removable
FROM servers s JOIN nodes owner ON owner.id=s.owner_id
ORDER BY owner.id,(s.id=owner.id) DESC,s.id`

func observedStatusIP(value string) string {
	ip, err := netip.ParseAddr(value)
	if err != nil || !ddns.DefaultConfig().AllowsAddress(ip, ip.Is6()) {
		return ""
	}
	return ip.String()
}

// Prefer the server's own reported exit address. Multiple servers can share
// a control connection IP, and configured forwarding endpoints can be remote.
func statusCountryIP(member *statusServer) netip.Addr {
	for _, raw := range [...]string{member.ReportedIPv4, member.ReportedIPv6, member.PeerIP} {
		ip, err := netip.ParseAddr(raw)
		if err == nil && publicCountryIP(ip) {
			return ip.Unmap()
		}
	}
	return netip.Addr{}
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

// probeBootTime is when a server started: the probe's sample time less its
// uptime, both measured on the server.
func probeBootTime(metrics json.RawMessage) *time.Time {
	var p struct {
		SampledAt     int64 `json:"sampled_at"`
		UptimeSeconds int64 `json:"uptime_seconds"`
		UptimeReady   bool  `json:"uptime_ready"`
	}
	// Agents report the sample time; a value far in the future would also
	// make the timestamp unencodable and fail the whole inventory.
	if len(metrics) == 0 || json.Unmarshal(metrics, &p) != nil || !p.UptimeReady || p.SampledAt <= 0 || p.UptimeSeconds < 0 || p.UptimeSeconds >= p.SampledAt ||
		p.SampledAt > time.Now().Add(24*time.Hour).Unix() {
		return nil
	}
	boot := time.Unix(p.SampledAt-p.UptimeSeconds, 0).UTC()
	return &boot
}

// liveStatusMetrics replaces a server's stored sample with the newest one the
// panel holds in memory: the status page shows the interface rates of the
// sample that just arrived, instead of the row the previous one wrote. The
// server must still be enabled and online, so a sample left over from a
// connection that ended is never shown as a live rate.
func (s *Server) liveStatusMetrics(member *statusServer, now time.Time) {
	if !member.Enabled || !member.Online {
		return
	}
	sample, ok := s.statusLive.fresh(member.ID, now)
	if !ok {
		return
	}
	member.Metrics = sample.Data
	received := sample.At
	member.ProbeReceived = &received
}

// loadNodeStatus reads the inventory the status page shows, from the
// database and the connected-Agent registry.
func (s *Server) loadNodeStatus(ctx context.Context) ([]statusNode, error) {
	rows, err := s.Pool.Query(ctx, nodeStatusQuery, pb.TerminalVersion, statusDeletableAfter.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := []statusNode{}
	for rows.Next() {
		var node statusNode
		var member statusServer
		if err = rows.Scan(&node.ID, &node.Name, &node.Enabled, &node.Ingress, &node.Exit, &member, &node.Removable); err != nil {
			return nil, err
		}
		member.PublicAddress = configuredStatusAddress(member.PublicAddress)
		member.TunnelHost = configuredStatusAddress(member.TunnelHost)
		member.ReportedIPv4 = observedStatusIP(member.ReportedIPv4)
		member.ReportedIPv6 = observedStatusIP(member.ReportedIPv6)
		s.liveStatusMetrics(&member, time.Now())
		member.BootTime = probeBootTime(member.Metrics)
		if ip, ok := s.statusPeers.Load(member.ID); ok {
			member.PeerIP = *ip.(*string)
		}
		if ip := statusCountryIP(&member); ip.IsValid() {
			member.CountryCode = s.statusCountries.country(ip)
		}
		if len(nodes) == 0 || nodes[len(nodes)-1].ID != node.ID {
			nodes = append(nodes, node)
		}
		current := &nodes[len(nodes)-1]
		current.Servers = append(current.Servers, member)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return nodes, nil
}

func (s *Server) adminNodeStatus(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	nodes, err := s.loadNodeStatus(r.Context())
	if err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nodes)
}
