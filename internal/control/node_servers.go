package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Physical addresses, enrollment credentials, enabled flags, probes and accounting
// belong to each machine. Listener and transport settings belong to its logical node.
const nodePolicyColumns = `listen_host,port_min,port_max,max_connections,dial_timeout_seconds,
	idle_timeout_seconds,udp_idle_timeout_seconds,probe_interval_seconds,disk_path,network_interfaces,
	probe_rx_interfaces,probe_tx_interfaces,
	allow_direct,ingress_enabled,deny_udp_ingress_creation,tunnel_exit_enabled,tunnel_protocol,
	tunnel_listen_host,tunnel_listen_port,ingress_rate,egress_rate,brutal_enabled,client_tcp_brutal_enabled,
	bandwidth_up_mbps,bandwidth_down_mbps,mux_config,random_config,tls_config,tls_certificate,
	tls_private_key,tls_ca,tls_status,tls_error,tls_not_after,tls_generation,tls_inbound_only`

func syncNodeServerPolicy(ctx context.Context, tx pgx.Tx, parentID int64) error {
	_, err := tx.Exec(ctx, `UPDATE nodes AS child SET (`+nodePolicyColumns+`) =
		(SELECT `+nodePolicyColumns+` FROM nodes WHERE id=$1),
		config_revision=(SELECT value+1 FROM revision WHERE id=1)
		WHERE child.parent_node_id=$1`, parentID)
	return err
}

func serverPathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, e := strconv.ParseInt(r.PathValue("serverID"), 10, 64)
	if e != nil || id <= 0 {
		fail(w, 400, "服务器 ID 无效")
		return 0, false
	}
	return id, true
}

func (s *Server) requireLogicalNode(ctx context.Context, tx pgx.Tx, id int64, w http.ResponseWriter) bool {
	var root bool
	err := tx.QueryRow(ctx, "SELECT parent_node_id IS NULL FROM nodes WHERE id=$1", id).Scan(&root)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "节点不存在")
		return false
	}
	if err != nil {
		s.dbError(w, err)
		return false
	}
	if !root {
		fail(w, 409, "请通过所属节点管理这台服务器")
		return false
	}
	return true
}

// serverOffline is true for a server n that has not reported for a minute or
// never did. Such a server, or a disabled one, may be deleted unless it is
// its node's first server.
const serverOffline = `(n.last_seen IS NULL OR n.last_seen<=now()-interval '60 seconds')`

func (s *Server) nodeServers(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	var name, strategy string
	var servers json.RawMessage
	err := s.Pool.QueryRow(r.Context(), `SELECT parent.name,parent.server_strategy,
		(SELECT jsonb_agg(jsonb_build_object('id',n.id,'name',n.name,'primary',n.id=parent.id,
		  'bound',(n.instance_id<>'' OR n.last_seen IS NOT NULL),'enabled',n.enabled,'online',COALESCE(n.last_seen>now()-interval '12 seconds',false),
		  'removable',n.id<>parent.id AND (NOT n.enabled OR `+serverOffline+`),
		  'weight',n.server_weight,'public_address',n.public_address,'tunnel_public_host',n.tunnel_public_host,
		  'tunnel_listen_port',n.tunnel_listen_port,'last_seen',n.last_seen,'hostname',n.hostname,
		  'agent_version',n.agent_version,'protocol_version',n.protocol_version,'terminal_supported',n.terminal_supported,
		  'reported_ipv4',COALESCE(ip.ipv4,''),'reported_ipv6',COALESCE(ip.ipv6,'')) ORDER BY n.id)
		 FROM nodes n LEFT JOIN node_ip_state ip ON ip.node_id=n.id WHERE coalesce(n.parent_node_id,n.id)=parent.id)
		FROM nodes parent WHERE parent.id=$1 AND parent.parent_node_id IS NULL`, id).Scan(&name, &strategy, &servers)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "节点不存在")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "name": name, "strategy": strategy, "servers": servers})
}

type nodeServerInput struct {
	Name             string `json:"name"`
	PublicAddress    string `json:"public_address"`
	TunnelPublicHost string `json:"tunnel_public_host"`
	Enabled          bool   `json:"enabled"`
	Weight           *int   `json:"weight"`
}

func usableServerHost(host string) bool {
	ip := net.ParseIP(host)
	return ValidTarget(host) && (ip == nil || !ip.IsUnspecified() && !ip.IsMulticast())
}

func (s *Server) saveNodeServer(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	parentID, ok := resourceID(w, r)
	if !ok {
		return
	}
	var serverID int64
	if r.Method == http.MethodPut {
		serverID, ok = serverPathID(w, r)
		if !ok {
			return
		}
		if serverID == parentID {
			fail(w, 409, "请从节点管理修改首台服务器的基本设置，权重可单独修改")
			return
		}
	}
	in := nodeServerInput{Enabled: true}
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.PublicAddress = strings.TrimSpace(in.PublicAddress)
	in.TunnelPublicHost = strings.TrimSpace(in.TunnelPublicHost)
	if in.Name == "" || len(in.Name) > maxServerName || in.Weight != nil && (*in.Weight < 0 || *in.Weight > 1000) ||
		in.PublicAddress != "" && !usableServerHost(in.PublicAddress) || in.TunnelPublicHost != "" && !usableServerHost(in.TunnelPublicHost) {
		fail(w, 400, "请检查服务器名称、地址和权重（0–1000）")
		return
	}
	ctx := r.Context()
	tx, err := s.ruleTx(ctx)
	if err != nil {
		s.dbError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var exit bool
	err = tx.QueryRow(ctx, "SELECT tunnel_exit_enabled FROM nodes WHERE id=$1 AND parent_node_id IS NULL FOR UPDATE", parentID).Scan(&exit)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "节点不存在")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	if exit && in.TunnelPublicHost == "" {
		in.TunnelPublicHost = in.PublicAddress
	}
	if exit && in.Enabled && in.TunnelPublicHost != "" {
		duplicate, err := tunnelHostTaken(ctx, tx, parentID, serverID, in.TunnelPublicHost)
		if err != nil {
			s.dbError(w, err)
			return
		}
		if duplicate {
			fail(w, 409, "本节点中已有启用的服务器使用此出口地址和端口")
			return
		}
	}
	// Servers normally join with the node's connect command. Creating one
	// here registers it ahead of time for the management API; that machine
	// is then installed with the returned credential instead.
	result := map[string]any{}
	forwarded := false
	if serverID == 0 {
		var count int
		if err = tx.QueryRow(ctx, "SELECT count(*) FROM nodes WHERE COALESCE(parent_node_id,id)=$1", parentID).Scan(&count); err != nil {
			s.dbError(w, err)
			return
		}
		if count >= maxNodeServers {
			fail(w, 409, fmt.Sprintf("每个节点最多 %d 台服务器", maxNodeServers))
			return
		}
		var token string
		if token, err = newServerToken(ctx, tx); err == nil {
			err = tx.QueryRow(ctx, `INSERT INTO nodes(parent_node_id,name,public_address,tunnel_public_host,server_weight,enabled,token,token_hash)
			VALUES($1,$2,$3,$4,coalesce($5::int,1),$6,$7,$8) RETURNING id`, parentID, in.Name, in.PublicAddress, in.TunnelPublicHost, in.Weight, in.Enabled, token, Hash(token)).Scan(&serverID)
		}
		if err == nil {
			err = syncNodeServerPolicy(ctx, tx, parentID)
		}
		result["token"] = token
	} else {
		if forwarded, err = exitForwards(ctx, tx, parentID); err == nil {
			err = tx.QueryRow(ctx, `UPDATE nodes SET name=$3,public_address=$4,tunnel_public_host=$5,server_weight=coalesce($6,server_weight),enabled=$7,
			config_revision=(SELECT value+1 FROM revision WHERE id=1) WHERE id=$2 AND parent_node_id=$1 RETURNING id`,
				parentID, serverID, in.Name, in.PublicAddress, in.TunnelPublicHost, in.Weight, in.Enabled).Scan(&serverID)
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "服务器不属于此节点")
		return
	}
	if err == nil && forwarded && !s.exitStillForwards(ctx, tx, parentID, w) {
		return
	}
	if err == nil {
		err = finishRules(ctx, tx)
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	result["id"] = serverID
	writeJSON(w, 200, result)
}

// exitForwards reports whether node can carry traffic as an exit: it is no
// exit, or one of its servers is enabled with a weight above 0. The first
// server follows the node's own switch, so only its weight counts here.
func exitForwards(ctx context.Context, tx pgx.Tx, node int64) (bool, error) {
	var forwards bool
	err := tx.QueryRow(ctx, `SELECT NOT n.tunnel_exit_enabled OR EXISTS(SELECT 1 FROM nodes s WHERE COALESCE(s.parent_node_id,s.id)=n.id
		AND (s.enabled OR s.id=n.id) AND s.server_weight>0) FROM nodes n WHERE n.id=$1`, node).Scan(&forwards)
	return forwards, err
}

// exitStillForwards refuses a change that left an exit node, which could
// forward before, without a server to forward through. It answers the
// request and returns false then.
func (s *Server) exitStillForwards(ctx context.Context, tx pgx.Tx, node int64, w http.ResponseWriter) bool {
	forwards, err := exitForwards(ctx, tx, node)
	if err != nil {
		s.dbError(w, err)
		return false
	}
	if !forwards {
		fail(w, 409, "出口节点至少要保留一台已启用且权重大于 0 的服务器")
	}
	return forwards
}

// deleteNodeServer removes a server other than its node's first one once the
// server is disabled or offline. Its usage ledger is archived as for a
// deleted node, so its traffic keeps counting and unreturned quota stays
// spent. A machine whose Agent still runs with the connect command joins
// the node again as a new server.
func (s *Server) deleteNodeServer(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	node, ok := resourceID(w, r)
	if !ok {
		return
	}
	server, ok := serverPathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := s.ruleTx(ctx)
	if err != nil {
		s.dbError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = revokeOverlappingAPIKey(ctx, tx); err != nil {
		s.dbError(w, err)
		return
	}
	if !s.requireLogicalNode(ctx, tx, node, w) {
		return
	}
	forwarded, err := exitForwards(ctx, tx, node)
	if err != nil {
		s.dbError(w, err)
		return
	}
	if server == node {
		// The first server is the node itself: its row is the node id that
		// rules, grants and tunnels point at, so it is never dropped. Another
		// machine of the node moves into that row instead, and its own row
		// goes, which removes the machine that stopped reporting.
		if !s.replaceFirstServer(ctx, tx, node, current(r).ID, w) {
			return
		}
	} else {
		// The row lock orders the ledger snapshot after the server's last report.
		var enabled, offline, ledger bool
		err = tx.QueryRow(ctx, `SELECT n.enabled,`+serverOffline+`,
			EXISTS(SELECT 1 FROM grants WHERE node_id=n.id) OR EXISTS(SELECT 1 FROM rule_usage WHERE node_id=n.id)
			FROM nodes n WHERE n.id=$1 AND n.parent_node_id=$2 FOR UPDATE`, server, node).Scan(&enabled, &offline, &ledger)
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, 404, "服务器不属于此节点")
			return
		}
		if err != nil {
			s.dbError(w, err)
			return
		}
		if enabled && !offline {
			fail(w, 409, "服务器已启用且在线：请先停用，或等它离线 1 分钟后再删除")
			return
		}
		if err = deleteNodeRow(ctx, tx, server, current(r).ID, ledger); err != nil {
			s.dbError(w, err)
			return
		}
	}
	if forwarded && !s.exitStillForwards(ctx, tx, node, w) {
		return
	}
	if err = finishRules(ctx, tx); err != nil {
		s.dbError(w, err)
		return
	}
	slog.Info("node server deleted", "node_id", node, "server_id", server, "admin_id", current(r).ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) nodeServerScheduling(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, e := s.ruleTx(ctx)
	if e != nil {
		s.dbError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	var saved int64
	forwarded := false
	if r.PathValue("serverID") != "" {
		member, ok := serverPathID(w, r)
		if !ok {
			return
		}
		var in struct {
			Weight *int `json:"weight"`
		}
		if !decode(w, r, &in) {
			return
		}
		// Weight 0 keeps a server connected but out of forwarding.
		if in.Weight == nil || *in.Weight < 0 || *in.Weight > 1000 {
			fail(w, 400, "权重须为 0–1000")
			return
		}
		if forwarded, e = exitForwards(ctx, tx, id); e == nil {
			e = tx.QueryRow(ctx, `UPDATE nodes SET server_weight=$3 WHERE id=$2 AND coalesce(parent_node_id,id)=$1 RETURNING id`, id, member, *in.Weight).Scan(&saved)
		}
	} else {
		var in struct {
			Strategy string `json:"strategy"`
		}
		if !decode(w, r, &in) {
			return
		}
		if !validBalance(in.Strategy) {
			fail(w, 400, "出口服务器的负载策略无效")
			return
		}
		e = tx.QueryRow(ctx, `UPDATE nodes SET server_strategy=$2 WHERE id=$1 AND parent_node_id IS NULL RETURNING id`, id, in.Strategy).Scan(&saved)
	}
	if errors.Is(e, pgx.ErrNoRows) {
		fail(w, 404, "节点或服务器不存在")
		return
	}
	if e == nil && forwarded && !s.exitStillForwards(ctx, tx, id, w) {
		return
	}
	if e == nil {
		e = finishRules(ctx, tx)
	}
	if e != nil {
		s.dbError(w, e)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": saved})
}

// machineColumns lists the columns of a server row that describe the machine —
// its credential, addresses, probe, state — and leave out the logical node's
// policy, which the node row owns (listeners, tunnel, TLS, rates).
func machineColumns(ctx context.Context, tx pgx.Tx) ([]string, error) {
	policy := map[string]bool{}
	for _, column := range strings.Split(nodePolicyColumns, ",") {
		if column = strings.TrimSpace(column); column != "" {
			policy[column] = true
		}
	}
	// The node keeps its identity: its id, its place in the tree, its name and
	// its load-balancing strategy.
	for _, column := range []string{"id", "parent_node_id", "name", "server_strategy", "created_at"} {
		policy[column] = true
	}
	rows, err := tx.Query(ctx, `SELECT column_name FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='nodes' ORDER BY ordinal_position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, err
		}
		if !policy[name] {
			columns = append(columns, name)
		}
	}
	return columns, rows.Err()
}

// replaceFirstServer removes the machine of a node's first server by moving
// another machine of the same node into the node's own row. The node id never
// changes, so rules, grants, tunnel settings and history keep pointing at the
// same node; only the machine behind it is replaced. The machine that moves
// keeps its own credential, so its Agent keeps reporting without reinstalling.
//
// The first server must be switched off or gone, and the node must run another
// enabled, online machine to take over.
func (s *Server) replaceFirstServer(ctx context.Context, tx pgx.Tx, node, actor int64, w http.ResponseWriter) bool {
	var enabled, offline bool
	err := tx.QueryRow(ctx, `SELECT n.enabled,`+serverOffline+` FROM nodes n WHERE n.id=$1 FOR UPDATE`, node).Scan(&enabled, &offline)
	if err != nil {
		s.dbError(w, err)
		return false
	}
	if enabled && !offline {
		fail(w, 409, "首台服务器已启用且在线：请先停用，或等它离线 1 分钟后再删除")
		return false
	}
	var successor int64
	err = tx.QueryRow(ctx, `SELECT id FROM nodes
		WHERE parent_node_id=$1 AND enabled AND COALESCE(last_seen>now()-interval '12 seconds',false)
		ORDER BY id LIMIT 1 FOR UPDATE`, node).Scan(&successor)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 409, "此节点没有别的在线服务器可以接管节点身份：请先让另一台服务器上线，或删除整个节点")
		return false
	}
	if err != nil {
		s.dbError(w, err)
		return false
	}
	var ledger bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM grants WHERE node_id=$1)
		OR EXISTS(SELECT 1 FROM rule_usage WHERE node_id=$1)`, successor).Scan(&ledger)
	if err != nil {
		s.dbError(w, err)
		return false
	}
	if ledger {
		if err = archiveNodeAccounting(ctx, tx, successor, actor); err != nil {
			s.dbError(w, err)
			return false
		}
	}
	columns, err := machineColumns(ctx, tx)
	if err != nil {
		s.dbError(w, err)
		return false
	}
	if len(columns) == 0 {
		s.dbError(w, errors.New("no machine columns on nodes"))
		return false
	}
	list := strings.Join(columns, ",")
	// The successor's machine is set aside, its row is deleted, and only then
	// is the node row rewritten: the credential exists once at every step, so
	// the unique constraints are never violated.
	if _, err = tx.Exec(ctx, `CREATE TEMP TABLE replaced_machine ON COMMIT DROP AS
		SELECT `+list+` FROM nodes WHERE id=$1`, successor); err != nil {
		s.dbError(w, err)
		return false
	}
	if _, err = tx.Exec(ctx, `DELETE FROM nodes WHERE id=$1`, successor); err != nil {
		s.dbError(w, err)
		return false
	}
	if _, err = tx.Exec(ctx, `UPDATE nodes AS n SET (`+list+`) = (SELECT `+list+` FROM replaced_machine)
		WHERE n.id=$1`, node); err != nil {
		s.dbError(w, err)
		return false
	}
	slog.Info("node first server replaced", "node_id", node, "successor_id", successor, "admin_id", actor)
	return true
}
