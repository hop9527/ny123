package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

// diagnosticCooldown is how long one operator waits before the next diagnosis.
const diagnosticCooldown = 30 * time.Second

type diagnosticJob struct {
	ctx  context.Context
	task *pb.RuleDiagnosticTask
	done chan *pb.RuleDiagnosticResult
	sent bool
}

// ruleDiagnostics dispatches Ping tasks to node streams. One task runs per
// server; an answer is matched by task id so a stale one is dropped.
type ruleDiagnostics struct {
	mu       sync.Mutex
	jobs     map[int64]*diagnosticJob
	cooldown map[int64]time.Time
	pruned   time.Time
}

func (d *ruleDiagnostics) allow(actor int64, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cooldown == nil {
		d.cooldown = make(map[int64]time.Time)
	}
	if now.Sub(d.pruned) >= time.Second {
		for user, until := range d.cooldown {
			if !now.Before(until) {
				delete(d.cooldown, user)
			}
		}
		d.pruned = now
	}
	if now.Before(d.cooldown[actor]) || len(d.cooldown) >= 4096 {
		return false
	}
	d.cooldown[actor] = now.Add(diagnosticCooldown)
	return true
}

func (d *ruleDiagnostics) run(ctx context.Context, node int64, task *pb.RuleDiagnosticTask) (*pb.RuleDiagnosticResult, pb.DiagnosticStatus) {
	if ctx.Err() != nil {
		return nil, pb.DiagnosticStatus_DIAGNOSTIC_TIMEOUT
	}
	d.mu.Lock()
	if d.jobs == nil {
		d.jobs = make(map[int64]*diagnosticJob)
	}
	if d.jobs[node] != nil || len(d.jobs) >= 32 {
		d.mu.Unlock()
		return nil, pb.DiagnosticStatus_DIAGNOSTIC_BUSY
	}
	task.Id = Secret()
	job := &diagnosticJob{ctx: ctx, task: task, done: make(chan *pb.RuleDiagnosticResult, 1)}
	d.jobs[node] = job
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.jobs, node)
		d.mu.Unlock()
	}()
	select {
	case result := <-job.done:
		return result, pb.DiagnosticStatus_DIAGNOSTIC_OK
	case <-ctx.Done():
		return nil, pb.DiagnosticStatus_DIAGNOSTIC_TIMEOUT
	}
}

// exchange hands the pending task to the node's stream, or takes the answer
// it reports. A task is sent once; a revision mismatch ends it as changed.
func (d *ruleDiagnostics) exchange(node, revision int64, report *pb.RuleDiagnosticResult) *pb.RuleDiagnosticTask {
	d.mu.Lock()
	defer d.mu.Unlock()
	job := d.jobs[node]
	if job == nil || job.ctx.Err() != nil {
		return nil
	}
	if report.GetId() != "" {
		// The node answered the task it was given. Anything else is stale.
		if job.sent && report.GetId() == job.task.Id {
			select {
			case job.done <- report:
			default:
			}
		}
		return nil
	}
	if job.sent {
		// The task went out once; a repeated request is not answered twice.
		return nil
	}
	if job.task.Revision != revision {
		check := &pb.DiagnosticCheck{Status: pb.DiagnosticStatus_DIAGNOSTIC_CHANGED}
		select {
		case job.done <- &pb.RuleDiagnosticResult{Ingress: check, Target: check}:
		default:
		}
		return nil
	}
	job.sent = true
	return job.task
}

const diagnosticIPMask = "**.**.**.**"

// diagnosticOutput renders the answer as a ping transcript with every address
// masked, or one sentence saying why no Ping ran. A failure names the server
// that owes the upgrade, since a tunnelled rule pings from its exit.
func diagnosticOutput(result *pb.RuleDiagnosticResult) string {
	check := result.GetTarget()
	var origin string
	switch {
	case check != nil && result.GetEgressNodeId() > 0:
		origin = diagnosticExitPrefix
	case check != nil:
		// A rule without a tunnel is probed from its own ingress.
		origin = diagnosticIngressPrefix
	case result.GetTunnel() != nil:
		check, origin = result.GetTunnel(), diagnosticExitPrefix
	default:
		check, origin = result.GetIngress(), diagnosticIngressPrefix
	}
	if check.GetStatus() == pb.DiagnosticStatus_DIAGNOSTIC_OK && len(check.GetPingReplies()) == 4 {
		var output strings.Builder
		if origin == diagnosticExitPrefix {
			output.WriteString("由出口服务器执行：\n")
		}
		fmt.Fprintf(&output, "正在 Ping %s 具有 32 字节的数据:\n", diagnosticIPMask)
		for _, reply := range check.PingReplies {
			if !reply.GetReceived() {
				output.WriteString("\n请求超时。")
				continue
			}
			fmt.Fprintf(&output, "\n来自 %s 的回复: 字节=%d", diagnosticIPMask, min(max(reply.Bytes, 0), 32))
			if reply.ElapsedMs > 0 {
				fmt.Fprintf(&output, " 时间=%dms", min(reply.ElapsedMs, 1000))
			} else {
				output.WriteString(" 时间<1ms")
			}
			if reply.HopLimit > 0 && reply.HopLimit <= 255 {
				fmt.Fprintf(&output, " TTL=%d", reply.HopLimit)
			}
		}
		return output.String()
	}
	return origin + diagnosticReason(check.GetStatus())
}

const (
	diagnosticIngressPrefix = "入口服务器："
	diagnosticExitPrefix    = "出口服务器："
)

func diagnosticReason(status pb.DiagnosticStatus) string {
	switch status {
	case pb.DiagnosticStatus_DIAGNOSTIC_NOT_LISTENING:
		return "规则未监听，无法执行 Ping。"
	case pb.DiagnosticStatus_DIAGNOSTIC_CHANGED:
		return "规则已更新或当前不可用，无法执行 Ping。"
	case pb.DiagnosticStatus_DIAGNOSTIC_TIMEOUT:
		return "诊断超时。"
	case pb.DiagnosticStatus_DIAGNOSTIC_POLICY:
		return "目标地址受安全策略限制，已跳过 Ping。"
	case pb.DiagnosticStatus_DIAGNOSTIC_DNS:
		return "目标域名解析失败。"
	case pb.DiagnosticStatus_DIAGNOSTIC_OLD_AGENT:
		return "节点端需升级后才能执行 Ping。"
	case pb.DiagnosticStatus_DIAGNOSTIC_BUSY:
		return "节点正在诊断，请稍后重试。"
	case pb.DiagnosticStatus_DIAGNOSTIC_PING_UNAVAILABLE:
		return "节点无法执行 ICMP Ping。"
	default:
		return "节点离线或隧道不可用，无法执行 Ping。"
	}
}

// diagnoseRule probes the first target of one rule from the server that
// forwards it: the ingress for a direct rule, the exit for a tunnelled one.
func (s *Server) diagnoseRule(w http.ResponseWriter, r *http.Request) {
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64)
	if !decode(w, r, &struct{}{}) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
	defer cancel()
	actor := ruleActor(r)
	task := &pb.RuleDiagnosticTask{RuleId: id, UserId: actor.ID}
	var target, publicHost, tunnelHost string
	var enabled, online, usesTunnel bool
	var version, revision int32
	err := s.Pool.QueryRow(ctx, `SELECT s.id,(SELECT value FROM revision WHERE id=1)::int4,COALESCE(r.targets->>0,''),
 s.public_address,s.tunnel_public_host,s.protocol_version,COALESCE(s.last_seen>now()-interval '12 seconds',false),
 r.enabled AND s.enabled AND s.ingress_enabled AND u.enabled AND (u.expires_at IS NULL OR u.expires_at>now())
   AND EXISTS(SELECT 1 FROM user_nodes un WHERE un.user_id=r.user_id AND un.node_id=r.node_id),
 r.egress_group_id IS NOT NULL OR r.egress_node_id IS NOT NULL
 FROM rules r JOIN user_entitlements u ON u.id=r.user_id
 CROSS JOIN LATERAL (
  SELECT s.* FROM nodes s WHERE COALESCE(s.parent_node_id,s.id)=COALESCE((SELECT COALESCE(n.parent_node_id,n.id) FROM nodes n WHERE n.id=r.node_id),r.node_id)
  ORDER BY s.enabled DESC,COALESCE(s.last_seen>now()-interval '12 seconds',false) DESC,(s.sync_error='') DESC,s.applied_revision DESC,(s.id=r.node_id) DESC,s.id LIMIT 1
 ) s
 WHERE r.id=$1 AND r.user_id=$2`, id, actor.ID).Scan(&task.IngressNodeId, &revision, &target,
		&publicHost, &tunnelHost, &version, &online, &enabled, &usesTunnel)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "规则不存在")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	if !enabled || target == "" {
		fail(w, http.StatusConflict, "规则已暂停或当前没有转发权限")
		return
	}
	if !s.diagnostics.allow(actor.ID, time.Now()) {
		fail(w, http.StatusTooManyRequests, "请间隔 30 秒再诊断")
		return
	}
	task.Revision = int64(revision)
	var result *pb.RuleDiagnosticResult
	var status pb.DiagnosticStatus
	switch {
	case !online:
		status = pb.DiagnosticStatus_DIAGNOSTIC_UNAVAILABLE
	case version < pb.RuleDiagnosticVersion:
		status = pb.DiagnosticStatus_DIAGNOSTIC_OLD_AGENT
	default:
		settings, err := readSystemSettings(ctx, s.Pool)
		if err != nil {
			s.dbError(w, err)
			return
		}
		task.ProtectedHosts = []string{settings.AgentHost, publicHost, tunnelHost}
		if panel, err := url.Parse(settings.PanelURL); err == nil {
			task.ProtectedHosts = append(task.ProtectedHosts, panel.Hostname())
		}
		task.Target = target
		result, status = s.diagnostics.run(ctx, task.IngressNodeId, task)
	}
	if result == nil {
		result = &pb.RuleDiagnosticResult{Ingress: &pb.DiagnosticCheck{Status: status}}
	}
	if usesTunnel {
		result.Target = nil
		if result.GetTunnel().GetStatus() == pb.DiagnosticStatus_DIAGNOSTIC_OK && result.EgressNodeId > 0 {
			result.Target = s.diagnoseRuleExit(ctx, task, result.EgressNodeId, publicHost, tunnelHost)
		}
	}
	var current int64
	err = s.Pool.QueryRow(ctx, "SELECT value FROM revision WHERE id=1").Scan(&current)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		writeJSON(w, http.StatusOK, map[string]string{"output": "诊断超时。"})
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	if current != task.Revision {
		fail(w, http.StatusConflict, "转发配置已更新，请重新诊断")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"output": diagnosticOutput(result)})
}

// diagnoseRuleExit asks the exit server that serves this rule to Ping the
// target, so a landing server on another path is tested from where it runs.
func (s *Server) diagnoseRuleExit(ctx context.Context, ingress *pb.RuleDiagnosticTask, node int64, publicHost, tunnelHost string) *pb.DiagnosticCheck {
	var version int32
	var exitPublic, exitTunnel string
	var online, member bool
	err := s.Pool.QueryRow(ctx, `SELECT n.protocol_version,n.public_address,n.tunnel_public_host,
 COALESCE(n.last_seen>now()-interval '12 seconds',false),
 n.enabled AND (n.id=r.egress_node_id OR n.parent_node_id=r.egress_node_id)
   AND (EXISTS(SELECT 1 FROM rule_server_routes o WHERE o.rule_id=r.id AND o.server_id=n.id) OR n.id=r.egress_node_id)
 FROM nodes n JOIN rules r ON r.id=$1 WHERE n.id=$2 AND (SELECT value FROM revision WHERE id=1)=$3`, ingress.RuleId, node, ingress.Revision).
		Scan(&version, &exitPublic, &exitTunnel, &online, &member)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return &pb.DiagnosticCheck{Status: pb.DiagnosticStatus_DIAGNOSTIC_CHANGED}
	case err != nil || !online || !member:
		return &pb.DiagnosticCheck{Status: pb.DiagnosticStatus_DIAGNOSTIC_UNAVAILABLE}
	case version < pb.RuleDiagnosticVersion:
		return &pb.DiagnosticCheck{Status: pb.DiagnosticStatus_DIAGNOSTIC_OLD_AGENT}
	}
	task := &pb.RuleDiagnosticTask{RuleId: ingress.RuleId, UserId: ingress.UserId, IngressNodeId: ingress.IngressNodeId,
		Revision: ingress.Revision, Target: ingress.Target, TargetOnly: true,
		ProtectedHosts: append(append(append([]string{}, ingress.ProtectedHosts...), publicHost, tunnelHost), exitPublic, exitTunnel)}
	result, status := s.diagnostics.run(ctx, node, task)
	if result == nil {
		return &pb.DiagnosticCheck{Status: status}
	}
	return result.Target
}
