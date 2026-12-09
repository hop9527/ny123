package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/tlsinbound"
	"github.com/nekopass/nekopass/internal/tunnel"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const GrantWindow int64 = 256 << 20
const MaxControlMessageBytes = 16 << 20

// probePersistInterval is how often a server's probe row is rewritten while
// the status page still follows every sample through memory.
const probePersistInterval = 5 * time.Second

type StreamServer struct {
	pb.UnimplementedControlServer
	Server *Server
	// connected holds a *nodeStream for each node whose stream this process
	// serves, so a duplicate is refused before it opens a database
	// connection. The advisory lock still decides across processes.
	connected  sync.Map
	rejections rejectionLog
	// duplicates is separate because the connected stream's accepted reports
	// clear rejections.
	duplicates rejectionLog
	// joins paces machines joining nodes with their connect command.
	joins joinGuard
}

// nodeTransport carries one node's control stream, over gRPC or WebSocket.
type nodeTransport interface {
	Recv() (*pb.AgentMessage, error)
	Send(*pb.ControlMessage) error
}

func (s *StreamServer) Connect(stream pb.Control_ConnectServer) error {
	ctx := stream.Context()
	md, _ := metadata.FromIncomingContext(ctx)
	tokens := md.Get("authorization")
	if len(tokens) != 1 || !strings.HasPrefix(tokens[0], "Bearer ") {
		return status.Error(codes.Unauthenticated, "node token required")
	}
	streamPeer, _ := peer.FromContext(ctx)
	return s.serve(ctx, stream, strings.TrimPrefix(tokens[0], "Bearer "), s.Server.directStatusIP(streamPeer))
}

// serve runs one node's control stream. peerIP is the Agent's address when
// known, shown as the node's control connection address.
func (s *StreamServer) serve(ctx context.Context, stream nodeTransport, presentedToken, peerIP string) error {
	node, e := s.Server.nodeForToken(ctx, presentedToken)
	if e != nil {
		// Only a token no node owns is an authentication failure. A database
		// outage must not tell operators to replace a valid token.
		if errors.Is(e, pgx.ErrNoRows) {
			// A node's join token gets a new machine its own credential.
			return s.enroll(ctx, stream, presentedToken, peerIP)
		}
		return controlStoreError(e)
	}
	mine, replaced, e := s.claimNode(ctx, node.ID)
	if e != nil {
		return status.Error(codes.Canceled, "connection closed")
	}
	if mine == nil {
		s.duplicates.record(node.ID, "node already connected", nil)
		return status.Error(codes.AlreadyExists, "node already connected")
	}
	defer s.releaseNode(node.ID, mine)
	// A node holds its advisory lock on a dedicated session, not an API pool slot.
	// Long-lived streams must never exhaust the query pool and block login/config updates.
	conn, e := pgx.ConnectConfig(ctx, streamConnConfig(s.Server.Pool.Config().ConnConfig))
	if e != nil {
		return controlStoreError(e)
	}
	var locked bool
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		// Hand the lock over now rather than when PostgreSQL notices the
		// session ended, so a replacing stream can take it at once.
		if locked {
			_, _ = conn.Exec(closeCtx, "SELECT pg_advisory_unlock($1)", -node.ID)
		}
		_ = conn.Close(closeCtx)
	}()
	for attempt := 0; ; attempt++ {
		if e = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", -node.ID).Scan(&locked); e != nil {
			return controlStoreError(e)
		}
		// The session of a stream just replaced may still be ending.
		if locked || !replaced || attempt == 20 {
			break
		}
		select {
		case <-ctx.Done():
			return status.Error(codes.Canceled, "connection closed")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !locked {
		s.duplicates.record(node.ID, "node already connected", nil)
		return status.Error(codes.AlreadyExists, "node already connected")
	}
	// Reports arrive on their own goroutine so a silent stream can be ended:
	// behind a proxy the panel's keepalive pings are answered by the proxy,
	// and a dead Agent connection would otherwise hold the node for as long as
	// the proxy keeps it open.
	reports := make(chan *pb.AgentMessage)
	received := make(chan error, 1)
	go func() {
		for {
			report, err := stream.Recv()
			if err != nil {
				received <- err
				return
			}
			select {
			case reports <- report:
			case <-ctx.Done():
				return
			}
		}
	}()
	idle := time.NewTimer(streamIdleTimeout)
	defer idle.Stop()
	// The Agent repeats its latest probe sample until the next one is taken.
	// An identical sample changes nothing, so skip its row lock and decoding.
	var lastProbe *pb.Probe
	// A sample is shown as soon as it arrives, but written to the row at most
	// this often: a one-second sample rate must not multiply database writes.
	var lastPersist time.Time
	directIP := peerIP
	publishIP := directIP != ""
	for {
		mine.waiting(true)
		var report *pb.AgentMessage
		select {
		case report = <-reports:
		case e = <-received:
			return e
		case <-mine.takeover:
			return status.Error(codes.Aborted, "replaced by a newer connection from this node")
		case <-idle.C:
			slog.Info("node stream silent; closing it", "node_id", node.ID, "after", streamIdleTimeout)
			return status.Error(codes.DeadlineExceeded, "no report received")
		case <-ctx.Done():
			return status.Error(codes.Canceled, "connection closed")
		}
		mine.waiting(false)
		if report.ProtocolVersion < 5 {
			return s.rejectReport(ctx, conn, node.ID, codes.FailedPrecondition, "upgrade Agent to protocol v5 or newer", nil)
		}
		if len(report.InstanceId) < 16 || len(report.InstanceId) > 128 || len(report.Usage) > 10000 || len(report.RuleUsage) > 100000 || len(report.RequestUsers) > 10000 {
			return s.rejectReport(ctx, conn, node.ID, codes.InvalidArgument, "invalid report", nil)
		}
		probe := report.Probe
		fresh := probe != nil && (lastProbe == nil || !proto.Equal(probe, lastProbe))
		// The page reads this copy, so it shows the sample that just arrived
		// without waiting for a pull to read the row below.
		if fresh && validProbe(probe) {
			if data, err := publicProbeJSON(probe); err == nil {
				s.Server.statusLive.store(node.ID, liveSample{Data: data, At: time.Now(), SampledAt: probe.SampledAt})
			}
		}
		// Persistence is paced: an unchanged sample, or one that arrived before
		// the row's next write, is not stored again. Forwarded traffic is
		// cumulative, so the next stored sample carries the skipped counters.
		if report.Probe != nil && (!fresh || time.Since(lastPersist) < probePersistInterval) {
			report.Probe = nil
		} else if report.Probe != nil {
			lastPersist = time.Now()
		}
		result, e := s.exchangeWithCredential(ctx, conn, node.ID, report, Hash(presentedToken))
		if e != nil {
			if transientExchangeError(e) {
				return controlStoreError(e)
			}
			return s.rejectReport(ctx, conn, node.ID, codes.FailedPrecondition, publicOperationError(e), e)
		}
		lastProbe = probe
		if publishIP {
			s.Server.statusPeers.Store(node.ID, &directIP)
			defer s.Server.statusPeers.CompareAndDelete(node.ID, &directIP)
			publishIP = false
		}
		if report.ProtocolVersion >= 12 {
			result.ControlEndpoint = s.Server.advertisedEndpoint(report.ProtocolVersion)
		}
		if report.ProtocolVersion >= pb.RuleDiagnosticVersion {
			result.RuleDiagnostic = s.Server.diagnostics.exchange(node.ID, result.Revision, report.RuleDiagnostic)
		}
		if report.ProtocolVersion >= pb.TerminalVersion {
			s.Server.terminals.agentFailed(node.ID, report.TerminalFailures)
			result.TerminalRequests = s.Server.terminals.requests(node.ID)
		}
		// gRPC checks its send limit after marshaling. Reject an oversized
		// snapshot here rather than allocating that entire wire buffer on each
		// reconnect before gRPC returns the same size-limit error.
		if size := proto.Size(result); size > MaxControlMessageBytes {
			return s.rejectReport(ctx, conn, node.ID, codes.ResourceExhausted, fmt.Sprintf("node configuration is %d bytes, above the 16 MiB limit; reduce rules or egress group size", size), nil)
		}
		s.rejections.clear(node.ID)
		if e = stream.Send(result); e != nil {
			return e
		}
		idle.Reset(streamIdleTimeout)
	}
}

// controlStoreError reports a database failure to an Agent as retryable,
// without the connection details in err. The panel log keeps the cause.
func controlStoreError(err error) error {
	if errors.Is(err, context.Canceled) {
		return status.Error(codes.Canceled, "connection closed")
	}
	slog.Warn("node control stream unavailable", "error", err)
	return status.Error(codes.Unavailable, "control database unavailable; retrying")
}

func (s *StreamServer) exchange(ctx context.Context, conn interface {
	Begin(context.Context) (pgx.Tx, error)
}, nodeID int64, r *pb.AgentMessage) (*pb.ControlMessage, error) {
	return s.exchangeWithCredential(ctx, conn, nodeID, r, "")
}
func (s *StreamServer) exchangeWithCredential(ctx context.Context, conn interface {
	Begin(context.Context) (pgx.Tx, error)
}, nodeID int64, r *pb.AgentMessage, expectedHash string) (*pb.ControlMessage, error) {
	tx, e := conn.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	var instance, currentHash string
	var previousProtocolVersion int32
	var logicalID int64
	e = tx.QueryRow(ctx, "SELECT instance_id,token_hash,protocol_version,COALESCE(parent_node_id,id) FROM nodes WHERE id=$1 FOR UPDATE", nodeID).Scan(&instance, &currentHash, &previousProtocolVersion, &logicalID)
	if e != nil {
		return nil, e
	}
	if expectedHash != "" && expectedHash != currentHash {
		return nil, errors.New("node token changed; update Agent configuration before reconnecting")
	}
	if r.ProtocolVersion > 0 && r.ProtocolVersion < 6 {
		var requiresTunnel bool
		e = tx.QueryRow(ctx, `SELECT n.tunnel_exit_enabled OR EXISTS(SELECT 1 FROM rules WHERE node_id=$1 AND egress_node_id IS NOT NULL) FROM nodes n WHERE n.id=$1`, nodeID).Scan(&requiresTunnel)
		if e != nil {
			return nil, e
		}
		if requiresTunnel {
			return nil, errors.New("upgrade this Agent to protocol v6 before using node-to-node tunnels")
		}
	}
	if r.ProtocolVersion > 0 && r.ProtocolVersion < 7 {
		var requiresTLS bool
		e = tx.QueryRow(ctx, `SELECT (n.tunnel_exit_enabled AND n.tunnel_protocol='tls_h2') OR EXISTS(SELECT 1 FROM rules r JOIN nodes exit ON exit.id=r.egress_node_id WHERE r.node_id=$1 AND exit.tunnel_protocol='tls_h2') FROM nodes n WHERE n.id=$1`, nodeID).Scan(&requiresTLS)
		if e != nil {
			return nil, e
		}
		if requiresTLS {
			return nil, errors.New("upgrade this Agent to protocol v7 before using TLS HTTP/2 tunnels")
		}
	}
	if e = validateStateRestore(r, expectedHash); e != nil {
		return nil, e
	}
	if instance != "" && instance != r.InstanceId {
		if !r.RestoreState {
			return nil, errors.New("node state identity changed; create a new node instead of deleting or cloning agent state")
		}
	}
	if r.RestoreState {
		if e = settleLostNodeState(ctx, tx, nodeID); e != nil {
			return nil, e
		}
	}
	_, e = tx.Exec(ctx, `UPDATE nodes SET instance_id=$2,last_seen=now(),first_connected_at=COALESCE(first_connected_at,now()),applied_revision=$3,sync_error=$4,active_connections=$5,protocol_version=$6,acme_ack=$7,
 hostname=CASE WHEN $8<>'' THEN $8 ELSE hostname END,machine_id=CASE WHEN $9<>'' THEN $9 ELSE machine_id END,terminal_supported=$10 WHERE id=$1`,
		nodeID, r.InstanceId, r.AppliedRevision, truncate(r.Error, 4000), r.ActiveConnections, r.ProtocolVersion, r.AcmeAck, reportedHostname(r.Hostname), reportedMachineID(r.MachineId), r.TerminalSupported)
	if e != nil {
		return nil, e
	}
	sort.Slice(r.Usage, func(i, j int) bool { return r.Usage[i].UserId < r.Usage[j].UserId })
	if r.ProtocolVersion < 25 {
		var incompatible bool
		if e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM grants WHERE node_id=$1 AND charged_bytes<>traffic)", nodeID).Scan(&incompatible); e != nil {
			return nil, e
		}
		if incompatible && previousProtocolVersion >= 25 {
			return nil, errors.New("upgrade Agent to preserve metered accounting")
		}
		if _, e = tx.Exec(ctx, "UPDATE grants SET charged_bytes=traffic WHERE node_id=$1 AND charged_bytes<>traffic", nodeID); e != nil {
			return nil, e
		}
	}
	for _, u := range r.Usage {
		charged := u.Traffic
		if r.ProtocolVersion >= 25 {
			charged = u.ChargedBytes
		}
		if u.QuotaEpoch < 0 || u.Spent < 0 || u.Released < 0 || u.Traffic < 0 || u.UnlimitedSpent < 0 || u.Spent > math.MaxInt64-u.UnlimitedSpent || charged < 0 || charged > u.Spent+u.UnlimitedSpent {
			return nil, errors.New("invalid usage counters")
		}
		var issued, spent, released, traffic, unlimitedSpent, previousCharged int64
		var unlimitedOpen bool
		e = tx.QueryRow(ctx, "SELECT issued,spent,released,traffic,unlimited_spent,unlimited_open,charged_bytes FROM grants WHERE node_id=$1 AND user_id=$2 AND quota_epoch=$3 FOR UPDATE", nodeID, u.UserId, u.QuotaEpoch).Scan(&issued, &spent, &released, &traffic, &unlimitedSpent, &unlimitedOpen, &previousCharged)
		if errors.Is(e, pgx.ErrNoRows) {
			if u.Spent == 0 && u.Released == 0 && u.Traffic == 0 && u.UnlimitedSpent == 0 {
				continue
			}
			return nil, fmt.Errorf("usage for user %d in quota period %d has no grant on this node; the panel database may have been restored to an earlier state", u.UserId, u.QuotaEpoch)
		}
		if e != nil {
			return nil, e
		}
		if u.UnlimitedSpent < unlimitedSpent || (u.UnlimitedSpent > unlimitedSpent && !unlimitedOpen) || u.Spent < spent || u.Released < released || u.Traffic < traffic || charged < previousCharged || u.Spent > issued || u.Released > issued-u.Spent {
			return nil, fmt.Errorf("usage counters for user %d regressed or exceeded grant; retain the original agent state", u.UserId)
		}
		// Most reports repeat the stored counters; rewriting them would leave a
		// dead row version and WAL for every user every second.
		if u.Spent == spent && u.Released == released && u.Traffic == traffic && u.UnlimitedSpent == unlimitedSpent && charged == previousCharged && (!unlimitedOpen || u.QuotaUnlimited) {
			continue
		}
		_, e = tx.Exec(ctx, "UPDATE grants SET spent=$3,released=$4,traffic=$5,unlimited_spent=$6,unlimited_open=unlimited_open AND $7,charged_bytes=$9 WHERE node_id=$1 AND user_id=$2 AND quota_epoch=$8", nodeID, u.UserId, u.Spent, u.Released, u.Traffic, u.UnlimitedSpent, u.QuotaUnlimited, u.QuotaEpoch, charged)
		if e != nil {
			return nil, e
		}
	}
	// Members added after a rule was created need an independent usage baseline.
	if nodeID != logicalID {
		if _, e = tx.Exec(ctx, `INSERT INTO rule_usage(node_id,rule_id,user_id)
 SELECT $1,r.id,r.user_id FROM rules r WHERE r.node_id=$2
 AND NOT EXISTS(SELECT 1 FROM rule_usage u WHERE u.node_id=$1 AND u.rule_id=r.id)
 ON CONFLICT DO NOTHING`, nodeID, logicalID); e != nil {
			return nil, e
		}
	}
	var ruleIDs, owners, deltas, reportedRules []int64
	for _, u := range r.RuleUsage {
		if u.Traffic < 0 {
			return nil, errors.New("negative rule usage")
		}
		reportedRules = append(reportedRules, u.RuleId)
		var before, owner int64
		e = tx.QueryRow(ctx, "SELECT traffic,user_id FROM rule_usage WHERE node_id=$1 AND rule_id=$2 FOR UPDATE", nodeID, u.RuleId).Scan(&before, &owner)
		if errors.Is(e, pgx.ErrNoRows) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if u.Traffic > before {
			if _, e = tx.Exec(ctx, "UPDATE rule_usage SET traffic=$3 WHERE node_id=$1 AND rule_id=$2", nodeID, u.RuleId, u.Traffic); e != nil {
				return nil, e
			}
			ruleIDs = append(ruleIDs, u.RuleId)
			owners = append(owners, owner)
			deltas = append(deltas, u.Traffic-before)
		}
	}
	if len(deltas) > 0 {
		if _, e = tx.Exec(ctx, `INSERT INTO rule_traffic_minute(bucket_at,node_id,rule_id,user_id,traffic_bytes)
 SELECT date_trunc('minute',now(),'UTC'),$1::bigint,rule_id,user_id,sum(traffic_bytes)::bigint
 FROM unnest($2::bigint[],$3::bigint[],$4::bigint[]) AS delta(rule_id,user_id,traffic_bytes)
 GROUP BY rule_id,user_id
 ON CONFLICT(bucket_at,node_id,rule_id) DO UPDATE SET traffic_bytes=rule_traffic_minute.traffic_bytes+excluded.traffic_bytes`, nodeID, ruleIDs, owners, deltas); e != nil {
			return nil, e
		}
	}
	// Every allocator locks the user row first. Concurrent nodes cannot over-allocate its quota.
	sort.Slice(r.RequestUsers, func(i, j int) bool { return r.RequestUsers[i] < r.RequestUsers[j] })
	seen := map[int64]bool{}
	for _, id := range r.RequestUsers {
		if seen[id] {
			continue
		}
		seen[id] = true
		var quota, speed, epoch, baseline int64
		if _, e = tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", id); e != nil {
			return nil, e
		}
		e = tx.QueryRow(ctx, `SELECT quota_bytes,speed_bps,quota_epoch,traffic_base_bytes FROM user_entitlements WHERE id=$1 AND enabled AND (expires_at IS NULL OR expires_at>now())
   AND EXISTS(SELECT 1 FROM server_user_nodes WHERE user_id=$1 AND server_id=$2)`, id, nodeID).Scan(&quota, &speed, &epoch, &baseline)
		if errors.Is(e, pgx.ErrNoRows) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if quota < 0 {
			continue
		}
		var allocated int64
		e = tx.QueryRow(ctx, "SELECT COALESCE(sum(issued-released+unlimited_spent),0)::bigint FROM current_grants WHERE user_id=$1", id).Scan(&allocated)
		if e != nil {
			return nil, e
		}
		_, e = tx.Exec(ctx, "INSERT INTO grants(node_id,user_id,quota_epoch) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", nodeID, id, epoch)
		if e != nil {
			return nil, e
		}
		var available int64
		e = tx.QueryRow(ctx, "SELECT issued-spent-released FROM grants WHERE node_id=$1 AND user_id=$2 AND quota_epoch=$3", nodeID, id, epoch).Scan(&available)
		if e != nil {
			return nil, e
		}
		window := max(GrantWindow, min(speed*10, 16<<30))
		if speed == 0 {
			window = 16 << 30
		}
		more := min(window-available, quota-baseline-allocated)
		if more > 0 {
			_, e = tx.Exec(ctx, "UPDATE grants SET issued=issued+$3 WHERE node_id=$1 AND user_id=$2 AND quota_epoch=$4", nodeID, id, more, epoch)
			if e != nil {
				return nil, e
			}
		}
	}
	// Unlimited authorization is persisted before sending a policy, so offline
	// reports remain valid after a plan changes. A finite-mode report closes it.
	if _, e = tx.Exec(ctx, `INSERT INTO grants(node_id,user_id,unlimited_open,quota_epoch)
 SELECT $1,u.id,true,u.quota_epoch FROM user_entitlements u JOIN server_user_nodes n ON n.user_id=u.id AND n.server_id=$1 WHERE u.quota_bytes=-1
 ON CONFLICT(node_id,user_id,quota_epoch) DO UPDATE SET unlimited_open=true WHERE NOT grants.unlimited_open`, nodeID); e != nil {
		return nil, e
	}
	if r.ProtocolVersion >= 25 {
		if _, e = tx.Exec(ctx, `INSERT INTO grants(node_id,user_id,quota_epoch) SELECT $1,u.id,u.quota_epoch FROM user_entitlements u JOIN server_user_nodes n ON n.user_id=u.id AND n.server_id=$1 ON CONFLICT DO NOTHING`, nodeID); e != nil {
			return nil, e
		}
	}
	out := &pb.ControlMessage{Node: &pb.NodeConfig{}, AcknowledgedUsage: r.Usage}
	// Counters of deleted rules are recorded above; the Agent may drop them.
	// Rule ids come from a sequence and are never reused. Sorted, so an
	// unchanged list encodes the same way.
	if len(reportedRules) > 0 && r.ProtocolVersion >= pb.ForgetRuleUsageVersion {
		if e = tx.QueryRow(ctx, "SELECT COALESCE(array_agg(id ORDER BY id),'{}') FROM unnest($1::bigint[]) AS reported(id) WHERE NOT EXISTS(SELECT 1 FROM rules WHERE rules.id=reported.id)", reportedRules).Scan(&out.ForgetRuleUsage); e != nil {
			return nil, e
		}
	}
	settings, e := readSystemSettings(ctx, tx)
	if e != nil {
		return nil, e
	}
	out.Node.SecurityConfigured = true
	out.Node.ProxyTrustedCidrs = settings.ProxyTrustedCIDRs
	out.Node.ProxyNyanpassCompat = settings.ProxyNyanpassCompat
	out.Node.TargetDenyCidrs = settings.TargetDenyCIDRs
	var statusIPDue, ddnsEnabled bool
	if e = tx.QueryRow(ctx, `SELECT n.udp_idle_timeout_seconds,
		COALESCE(i.checked_unix < extract(epoch FROM now()-interval '1 hour'), true),
		COALESCE(d.config->>'enabled'='true', false)
		FROM nodes n LEFT JOIN node_ip_state i ON i.node_id=n.id
		LEFT JOIN node_ddns d ON d.node_id=n.id WHERE n.id=$1`, nodeID).Scan(&out.Node.UdpIdleTimeoutSeconds, &statusIPDue, &ddnsEnabled); e != nil {
		return nil, e
	}
	var interfaces, rxInterfaces, txInterfaces []byte
	e = tx.QueryRow(ctx, `SELECT id,enabled AND (parent_node_id IS NULL OR EXISTS(SELECT 1 FROM nodes root WHERE root.id=nodes.parent_node_id AND root.enabled)),listen_host,port_min,port_max,max_connections,dial_timeout_seconds,idle_timeout_seconds,probe_interval_seconds,disk_path,network_interfaces,probe_rx_interfaces,probe_tx_interfaces,tunnel_exit_enabled,tunnel_listen_host,tunnel_listen_port,tunnel_protocol,tunnel_udp_protocol FROM nodes WHERE id=$1`, nodeID).Scan(&out.Node.NodeId, &out.Node.Enabled, &out.Node.ListenHost, &out.Node.PortMin, &out.Node.PortMax, &out.Node.MaxConnections, &out.Node.DialTimeoutSeconds, &out.Node.IdleTimeoutSeconds, &out.Node.ProbeIntervalSeconds, &out.Node.DiskPath, &interfaces, &rxInterfaces, &txInterfaces, &out.Node.TunnelExitEnabled, &out.Node.TunnelListenHost, &out.Node.TunnelListenPort, &out.Node.TunnelProtocol, &out.Node.TunnelUdpProtocol)
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(interfaces, &out.Node.NetworkInterfaces); e != nil {
		return nil, e
	}
	if e = json.Unmarshal(rxInterfaces, &out.Node.ProbeRxInterfaces); e != nil {
		return nil, e
	}
	if e = json.Unmarshal(txInterfaces, &out.Node.ProbeTxInterfaces); e != nil {
		return nil, e
	}
	if r.Probe != nil && validProbe(r.Probe) {
		if e = acceptProbe(ctx, tx, nodeID, r.Probe, time.Now()); e != nil {
			return nil, e
		}
	}

	e = tx.QueryRow(ctx, "SELECT value FROM revision WHERE id=1").Scan(&out.Revision)
	if e != nil {
		return nil, e
	}
	rows, e := tx.Query(ctx, `SELECT u.id,(u.enabled AND (u.quota_bytes<0 OR (u.traffic_base_bytes<u.quota_bytes AND u.traffic_base_bytes+COALESCE((SELECT sum(issued-released+unlimited_spent) FROM current_grants WHERE user_id=u.id),0)<=u.quota_bytes))),COALESCE(extract(epoch FROM LEAST(u.expires_at,u.next_reset_at))::bigint,0),u.speed_bps,COALESCE(g.issued,0),u.max_connections,u.ip_limit,(u.quota_bytes=-1),u.quota_epoch
  FROM user_entitlements u JOIN server_user_nodes n ON n.user_id=u.id LEFT JOIN current_grants g ON g.user_id=u.id AND g.node_id=n.server_id WHERE n.server_id=$1 ORDER BY u.id`, nodeID)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		u := &pb.UserPolicy{}
		if e = rows.Scan(&u.Id, &u.Enabled, &u.ExpiresUnix, &u.SpeedBps, &u.Issued, &u.MaxConnections, &u.IpLimit, &u.QuotaUnlimited, &u.QuotaEpoch); e != nil {
			rows.Close()
			return nil, e
		}
		out.Users = append(out.Users, u)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	rows, e = tx.Query(ctx, `SELECT r.id,r.user_id,nn.listen_host,r.listen_port,r.target_host,r.target_port,r.enabled,r.targets,r.balance,
 COALESCE(LEAST(NULLIF(r.speed_mbps*125000,0),NULLIF(u.rule_speed_bps,0)),0),
 COALESCE(LEAST(NULLIF(r.ip_limit,0),NULLIF(u.rule_ip_limit,0)),0),
	 COALESCE(LEAST(NULLIF(r.connection_limit,0),NULLIF(u.rule_connection_limit,0)),0),r.proxy_accept,r.proxy_send,r.proxy_trusted_cidrs,COALESCE(r.egress_node_id,0),COALESCE(ep.host,''),COALESCE(en.tunnel_listen_port,0),COALESCE(l.token,''),COALESCE(en.tunnel_protocol,''),u.quota_epoch,r.protocol,COALESCE(r.tls_inbound_id,0),r.sni_names,r.tls_alpn,r.origin_tls,CASE WHEN EXISTS(SELECT 1 FROM nodes child WHERE child.parent_node_id=r.egress_node_id) THEN -r.egress_node_id ELSE COALESCE(r.egress_group_id,0) END
 FROM rules r JOIN nodes nn ON nn.id=r.node_id JOIN user_entitlements u ON u.id=r.user_id JOIN user_nodes n ON n.user_id=r.user_id AND n.node_id=r.node_id LEFT JOIN nodes en ON en.id=r.egress_node_id AND en.enabled AND en.tunnel_exit_enabled AND EXISTS(SELECT 1 FROM user_nodes a WHERE a.user_id=r.user_id AND a.node_id=en.id)
 LEFT JOIN node_server_endpoints ep ON ep.server_id=en.id
 LEFT JOIN server_tunnel_links l ON l.ingress_server_id=$1 AND l.egress_server_id=en.id AND ($1=$2 OR en.protocol_version>=$3)
 WHERE r.node_id=$2 AND nn.ingress_enabled ORDER BY r.id`, nodeID, logicalID, pb.NodeServersVersion)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		v := &pb.Rule{}
		var targets, trusted, sni, alpn, origin []byte
		if e = rows.Scan(&v.Id, &v.UserId, &v.ListenHost, &v.ListenPort, &v.TargetHost, &v.TargetPort, &v.Enabled, &targets, &v.Balance, &v.SpeedBps, &v.IpLimit, &v.ConnectionLimit, &v.ProxyAccept, &v.ProxySend, &trusted, &v.EgressNodeId, &v.TunnelHost, &v.TunnelPort, &v.TunnelToken, &v.TunnelProtocol, &v.QuotaEpoch, &v.Protocol, &v.TlsInboundId, &sni, &alpn, &origin, &v.EgressGroupId); e != nil {
			rows.Close()
			return nil, e
		}
		if e = json.Unmarshal(targets, &v.Targets); e != nil {
			rows.Close()
			return nil, e
		}
		if e = json.Unmarshal(trusted, &v.ProxyTrustedCidrs); e != nil {
			rows.Close()
			return nil, e
		}
		var originConfig tlsinbound.OriginTLS
		if e = json.Unmarshal(sni, &v.SniNames); e == nil {
			e = json.Unmarshal(alpn, &v.TlsAlpn)
		}
		if e == nil {
			e = json.Unmarshal(origin, &originConfig)
		}
		if e != nil {
			rows.Close()
			return nil, e
		}
		v.OriginTls = &pb.OriginTLSConfig{Enabled: originConfig.Enabled, ServerName: originConfig.ServerName, RootCa: originConfig.RootCA, Alpn: originConfig.ALPN}
		if v.TlsInboundId != 0 && r.ProtocolVersion < 21 || originConfig.Enabled && r.ProtocolVersion < 20 {
			v.Enabled = false
		}
		v.ProxyTrustedCidrs = settings.ProxyTrustedCIDRs
		if v.ProxyAccept != "off" && len(settings.ProxyTrustedCIDRs) == 0 {
			v.Enabled = false
		}
		v.IngressNodeId = nodeID
		if v.EgressGroupId < 0 {
			// Negative IDs on the wire identify a node's server pool; positive IDs are legacy groups.
			v.EgressNodeId, v.TunnelHost, v.TunnelPort, v.TunnelToken, v.TunnelProtocol = 0, "", 0, "", ""
		}
		// Older Agents cannot detect both PROXY header versions. Keep other rules
		// and the update channel usable, but never downgrade an enabled receiver.
		if v.ProxyAccept == "auto" && r.ProtocolVersion < 10 {
			v.Enabled = false
		}
		if v.EgressNodeId != 0 && (v.TunnelHost == "" || v.TunnelToken == "" || v.TunnelPort == 0) {
			v.Enabled = false
		}
		if v.Protocol != "tcp" && r.ProtocolVersion < 16 {
			v.Enabled = false
		}
		out.Rules = append(out.Rules, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	if e = applyUDPExitProtocols(ctx, tx, out); e != nil {
		return nil, e
	}
	if out.Node.TunnelExitEnabled {
		rows, e = tx.Query(ctx, `SELECT ingress_server_id,token FROM server_tunnel_links WHERE egress_server_id=$1 AND (ingress_server_id=ingress_node_id OR $2) ORDER BY ingress_server_id`, nodeID, r.ProtocolVersion >= pb.NodeServersVersion)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			v := &pb.TunnelLink{}
			if e = rows.Scan(&v.IngressNodeId, &v.Token); e != nil {
				rows.Close()
				return nil, e
			}
			out.TunnelLinks = append(out.TunnelLinks, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
		rows, e = tx.Query(ctx, `SELECT r.id,l.ingress_server_id,r.targets,r.user_id,u.quota_epoch,COALESCE(extract(epoch FROM LEAST(u.expires_at,u.next_reset_at))::bigint,0),r.protocol FROM rules r JOIN user_entitlements u ON u.id=r.user_id JOIN user_nodes ingress ON ingress.user_id=r.user_id AND ingress.node_id=r.node_id JOIN rule_server_routes outbound ON outbound.rule_id=r.id JOIN server_tunnel_links l ON l.ingress_node_id=r.node_id AND l.egress_server_id=outbound.server_id WHERE outbound.server_id=$1 AND (l.ingress_server_id=l.ingress_node_id OR $2) AND r.enabled AND u.enabled AND (u.expires_at IS NULL OR u.expires_at>now()) ORDER BY r.id,l.ingress_server_id`, nodeID, r.ProtocolVersion >= pb.NodeServersVersion)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			v := &pb.EgressRule{}
			var targets []byte
			if e = rows.Scan(&v.RuleId, &v.IngressNodeId, &targets, &v.UserId, &v.QuotaEpoch, &v.ExpiresUnix, &v.Protocol); e != nil {
				rows.Close()
				return nil, e
			}
			if e = json.Unmarshal(targets, &v.Targets); e != nil {
				rows.Close()
				return nil, e
			}
			if v.Protocol != "tcp" && r.ProtocolVersion < 16 {
				continue
			}
			out.EgressRules = append(out.EgressRules, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
	}
	if e = appendTLSInboundControl(ctx, tx, logicalID, out); e != nil {
		return nil, e
	}
	for _, rule := range out.Rules {
		if out.Node.TlsInboundOnly && rule.Protocol == "tcp" && rule.TlsInboundId == 0 {
			rule.Enabled = false
		}
	}
	originalRuleCount := len(out.Rules)
	groupDrafts, groupErr := appendGroupDrafts(ctx, tx, out)
	if groupErr != nil {
		return nil, groupErr
	}
	if e = appendTLSControl(ctx, tx, nodeID, out); e != nil {
		return nil, e
	}
	if e = appendRandomControl(ctx, tx, nodeID, out); e != nil {
		return nil, e
	}
	// Legacy agents terminate TLS. Do not send them shared listener resources.
	if e = appendBrutalControl(ctx, tx, r.ProtocolVersion, out); e != nil {
		return nil, e
	}
	if e = appendMuxControl(ctx, tx, r.ProtocolVersion, out); e != nil {
		return nil, e
	}
	if r.ProtocolVersion >= pb.UDPOverTCPVersion {
		if e = appendUDPOverTCPControl(ctx, tx, nodeID, out); e != nil {
			return nil, e
		}
	}
	if r.ProtocolVersion < 21 {
		out.Node.TlsInbounds = nil
	}

	tlsVersions := map[int64]int{}
	for _, rule := range out.Rules {
		if rule.EgressNodeId != 0 {
			version, known := tlsVersions[rule.EgressNodeId]
			if !known {
				if e = tx.QueryRow(ctx, "SELECT protocol_version FROM nodes WHERE id=$1", rule.EgressNodeId).Scan(&version); e != nil {
					return nil, e
				}
				tlsVersions[rule.EgressNodeId] = version
			}
			if rule.Protocol != "tcp" && version < 16 {
				rule.Enabled = false
			}
			if !encryptedRuleSupported(rule, r.ProtocolVersion, int32(version)) {
				rule.Enabled = false
			}
			if rule.TunnelProtocol == "tls_tcp" && rule.Tls.GetPaddingEnabled() && (r.ProtocolVersion < 23 || version < 23) {
				rule.Enabled = false
			}
			if rule.TunnelProtocol == "tls_h3" && rule.Tls.GetQuicPadding().GetEnabled() && (r.ProtocolVersion < 29 || version < 29) {
				rule.Enabled = false
			}
			if rule.Tls != nil {
				rule.Tls.SequenceAuth = r.ProtocolVersion >= 14 && version >= 14
			}
			// A rule carries its credential to the ingress, which is what
			// decides how to present it. The proof handshake protects the
			// secret on the wire, so it needs both ends to understand it;
			// otherwise the legacy hello stays, and an exit serving both
			// accepts either.
			rule.TunnelProofV2 = tunnelProofAllowed(r.ProtocolVersion, int32(version))
			for _, peer := range rule.EgressPeers {
				peerVersion, peerKnown := tlsVersions[peer.NodeId]
				if !peerKnown {
					if e = tx.QueryRow(ctx, "SELECT protocol_version FROM nodes WHERE id=$1", peer.NodeId).Scan(&peerVersion); e != nil {
						return nil, e
					}
					tlsVersions[peer.NodeId] = peerVersion
				}
				peer.TunnelProofV2 = tunnelProofAllowed(r.ProtocolVersion, int32(peerVersion))
			}
			if len(settings.TargetDenyCIDRs) > 0 && version < 14 {
				rule.Enabled = false
			}
			if r.ProtocolVersion < int32(tunnel.MinimumVersion(rule.TunnelProtocol)) || version < tunnel.MinimumVersion(rule.TunnelProtocol) {
				rule.Enabled = false
			}
		}
	}
	finishGroupDrafts(out, groupDrafts, r.ProtocolVersion, originalRuleCount)
	if r.ProtocolVersion < pb.EncryptedTunnelVersion && encryptedWireRequired(out.Node.TunnelProtocol, out.Node.Tls.GetPaddingEnabled(), out.Node.Mux.GetEnabled()) {
		out.Node.TunnelExitEnabled = false
		out.TunnelLinks = nil
		out.EgressRules = nil
	}
	if out.Node.TunnelProtocol == "tls_tcp" && out.Node.Tls.GetPaddingEnabled() && r.ProtocolVersion < 23 {
		out.Node.TunnelExitEnabled = false
	}
	if out.Node.TunnelProtocol == "tls_h3" && out.Node.Tls.GetQuicPadding().GetEnabled() && r.ProtocolVersion < 29 {
		out.Node.TunnelExitEnabled = false
		out.TunnelLinks = nil
		out.EgressRules = nil
	}
	if out.Node.TunnelExitEnabled && (tunnel.UDP(out.Node.TunnelProtocol) || tunnel.Random(out.Node.TunnelProtocol) || tunnel.H3(out.Node.TunnelProtocol)) && r.ProtocolVersion < int32(tunnel.MinimumVersion(out.Node.TunnelProtocol)) {
		out.Node.TunnelExitEnabled = false
		out.TunnelLinks = nil
		out.EgressRules = nil
	}
	if out.Node.TunnelExitEnabled && (out.Node.TunnelProtocol == "tls_tcp" || out.Node.TunnelProtocol == "plain_h2") && r.ProtocolVersion < 13 {
		out.Node.TunnelExitEnabled = false
		out.TunnelLinks = nil
		out.EgressRules = nil
	}
	// Older agents cannot enforce target ACLs; retain probe/update control, fail forwarding closed.
	if len(settings.TargetDenyCIDRs) > 0 && r.ProtocolVersion < 14 {
		out.Node.Enabled = false
		out.Node.TunnelExitEnabled = false
		for _, rule := range out.Rules {
			rule.Enabled = false
		}
		out.EgressRules = nil
		out.TunnelLinks = nil
	}
	if e = appendMeteringControl(ctx, tx, nodeID, r.ProtocolVersion, out); e != nil {
		return nil, e
	}
	if e = appendIPRecoveryControl(ctx, tx, nodeID, out); e != nil {
		return nil, e
	}
	if e = acceptIPRecoveryReport(ctx, tx, nodeID, r.IpRecoveryStatus); e != nil {
		return nil, e
	}
	if e = appendDDNSControl(ctx, tx, nodeID, out); e != nil {
		return nil, e
	}
	// Existing agents start discovery immediately when this flag is enabled.
	// Once the first sample arrives we turn it off until the next hourly check.
	// Telegram retains its existing minute cadence; DDNS supplies its own data.
	notifyIPs := settings.Telegram.Enabled && settings.Telegram.Token != "" && len(settings.Telegram.NotificationChatIDs) > 0
	out.Node.ReportPublicIp = r.ProtocolVersion >= 18 && !ddnsEnabled &&
		(notifyIPs || (statusIPDue && out.Node.Enabled && r.PublicIp == nil))
	if e = acceptDDNSReport(ctx, tx, nodeID, r.DdnsStatus); e != nil {
		return nil, e
	}
	if e = acceptPublicIPReport(ctx, tx, nodeID, r.PublicIp, settings); e != nil {
		return nil, e
	}
	if e = updateControl(ctx, tx, nodeID, r, out); e != nil {
		return nil, e
	}
	if e = appendStateRestore(ctx, tx, nodeID, r, out); e != nil {
		return nil, e
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	return out, nil
}

// truncate shortens s to at most n bytes without splitting a UTF-8 sequence,
// which PostgreSQL would reject.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
