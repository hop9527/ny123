package control

import (
	"context"
	"encoding/json"
	"errors"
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
		  'weight',n.server_weight,'public_address',n.public_address,'tunnel_public_host',n.tunnel_public_host,
		  'tunnel_listen_port',n.tunnel_listen_port,'last_seen',n.last_seen,'terminal_configured',n.terminal_url<>'') ORDER BY n.id)
		 FROM nodes n WHERE coalesce(n.parent_node_id,n.id)=parent.id)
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
	if in.Name == "" || len(in.Name) > 80 || in.Weight != nil && (*in.Weight < 1 || *in.Weight > 1000) ||
		in.PublicAddress != "" && !usableServerHost(in.PublicAddress) || in.TunnelPublicHost != "" && !usableServerHost(in.TunnelPublicHost) {
		fail(w, 400, "请检查服务器名称、地址和权重（1–1000）")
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
		var duplicate bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE coalesce(parent_node_id,id)=$1
			AND id<>$2 AND lower(trim(trailing '.' from tunnel_public_host))=lower(trim(trailing '.' from $3::text)) AND enabled)`, parentID, serverID, in.TunnelPublicHost).Scan(&duplicate)
		if err != nil {
			s.dbError(w, err)
			return
		}
		if duplicate {
			fail(w, 409, "本节点中已有启用的服务器使用此出口地址和端口")
			return
		}
	}
	if serverID == 0 {
		token := Secret()
		err = tx.QueryRow(ctx, `INSERT INTO nodes(parent_node_id,name,public_address,tunnel_public_host,server_weight,enabled,token,token_hash)
			VALUES($1,$2,$3,$4,coalesce($5::int,1),$6,$7,$8) RETURNING id`, parentID, in.Name, in.PublicAddress, in.TunnelPublicHost, in.Weight, in.Enabled, token, Hash(token)).Scan(&serverID)
		if err == nil {
			err = syncNodeServerPolicy(ctx, tx, parentID)
		}
	} else {
		err = tx.QueryRow(ctx, `UPDATE nodes SET name=$3,public_address=$4,tunnel_public_host=$5,server_weight=coalesce($6,server_weight),enabled=$7,
			config_revision=(SELECT value+1 FROM revision WHERE id=1) WHERE id=$2 AND parent_node_id=$1 RETURNING id`,
			parentID, serverID, in.Name, in.PublicAddress, in.TunnelPublicHost, in.Weight, in.Enabled).Scan(&serverID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "服务器不属于此节点")
		return
	}
	if err == nil {
		err = finishRules(ctx, tx)
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": serverID})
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
	if r.PathValue("serverID") != "" {
		member, ok := serverPathID(w, r)
		if !ok {
			return
		}
		var in struct {
			Weight int `json:"weight"`
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Weight < 1 || in.Weight > 1000 {
			fail(w, 400, "权重须为 1–1000")
			return
		}
		e = tx.QueryRow(ctx, `UPDATE nodes SET server_weight=$3 WHERE id=$2 AND coalesce(parent_node_id,id)=$1 RETURNING id`, id, member, in.Weight).Scan(&saved)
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
	if e == nil {
		e = finishRules(ctx, tx)
	}
	if e != nil {
		s.dbError(w, e)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": saved})
}
