package control

import (
	"context"
	"strings"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

func TestDiagnosticsAllowCooldown(t *testing.T) {
	var diagnostics ruleDiagnostics
	now := time.Now()
	if !diagnostics.allow(7, now) {
		t.Fatal("first diagnosis must be allowed")
	}
	if diagnostics.allow(7, now.Add(diagnosticCooldown-time.Second)) {
		t.Fatal("a second diagnosis inside the cooldown must be refused")
	}
	if !diagnostics.allow(8, now.Add(time.Second)) {
		t.Fatal("another account has its own cooldown")
	}
	if !diagnostics.allow(7, now.Add(diagnosticCooldown)) {
		t.Fatal("the cooldown must expire")
	}
}

func TestDiagnosticsRefuseSecondTaskOnOneServer(t *testing.T) {
	var diagnostics ruleDiagnostics
	running := &pb.RuleDiagnosticTask{Revision: 4}
	diagnostics.jobs = map[int64]*diagnosticJob{1: {ctx: context.Background(), task: running, done: make(chan *pb.RuleDiagnosticResult, 1)}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, status := diagnostics.run(ctx, 1, &pb.RuleDiagnosticTask{Revision: 4}); status != pb.DiagnosticStatus_DIAGNOSTIC_BUSY {
		t.Fatalf("second task on a busy server: got %v", status)
	}
}

func TestDiagnosticsExchangeSendsOnce(t *testing.T) {
	var diagnostics ruleDiagnostics
	task := &pb.RuleDiagnosticTask{Revision: 4}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan *pb.RuleDiagnosticResult, 1)
	go func() {
		result, _ := diagnostics.run(ctx, 2, task)
		done <- result
	}()
	var sent *pb.RuleDiagnosticTask
	for sent == nil {
		sent = diagnostics.exchange(2, 4, nil)
		if sent == nil {
			if ctx.Err() != nil {
				t.Fatal("the task was never handed to the node")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if sent.Id == "" || diagnostics.exchange(2, 4, nil) != nil {
		t.Fatal("the task must be handed over exactly once")
	}
	diagnostics.exchange(2, 4, &pb.RuleDiagnosticResult{Id: sent.Id})
	if result := <-done; result.GetId() != sent.Id {
		t.Fatalf("delivered %v, want the answer to %q", result, sent.Id)
	}
}

func TestDiagnosticsExchangeEndsOnChangedRevision(t *testing.T) {
	var diagnostics ruleDiagnostics
	task := &pb.RuleDiagnosticTask{Revision: 4}
	diagnostics.jobs = map[int64]*diagnosticJob{3: {ctx: context.Background(), task: task, done: make(chan *pb.RuleDiagnosticResult, 1)}}
	if sent := diagnostics.exchange(3, 5, nil); sent != nil {
		t.Fatal("a stale revision must not be sent")
	}
	result := <-diagnostics.jobs[3].done
	if result.GetIngress().GetStatus() != pb.DiagnosticStatus_DIAGNOSTIC_CHANGED {
		t.Fatalf("changed task answered %v", result.GetIngress())
	}
}

func TestDiagnosticOutputMasksAddresses(t *testing.T) {
	result := &pb.RuleDiagnosticResult{Target: &pb.DiagnosticCheck{
		Status: pb.DiagnosticStatus_DIAGNOSTIC_OK,
		PingReplies: []*pb.DiagnosticPingReply{
			{Received: true, Bytes: 32, ElapsedMs: 12, HopLimit: 51},
			{Received: false},
			{Received: true, Bytes: 32, ElapsedMs: 1, HopLimit: 51},
			{Received: true, Bytes: 32, ElapsedMs: 0, HopLimit: 51},
		},
	}}
	output := diagnosticOutput(result)
	if strings.Contains(output, "203") || strings.Contains(output, "192.168") {
		t.Fatalf("an address leaked into %q", output)
	}
	if !strings.Contains(output, diagnosticIPMask) || !strings.Contains(output, "请求超时") || !strings.Contains(output, "时间<1ms") {
		t.Fatalf("unexpected transcript %q", output)
	}
}

func TestDiagnosticOutputNamesTheServer(t *testing.T) {
	old := &pb.DiagnosticCheck{Status: pb.DiagnosticStatus_DIAGNOSTIC_OLD_AGENT}
	ok := &pb.DiagnosticCheck{Status: pb.DiagnosticStatus_DIAGNOSTIC_OK}
	direct := diagnosticOutput(&pb.RuleDiagnosticResult{Ingress: ok, Target: old})
	if direct != diagnosticIngressPrefix+"节点端需升级后才能执行 Ping。" {
		t.Fatalf("a direct rule pings from its ingress: %q", direct)
	}
	tunnelled := diagnosticOutput(&pb.RuleDiagnosticResult{Ingress: ok, Tunnel: ok, Target: old, EgressNodeId: 5})
	if tunnelled != diagnosticExitPrefix+"节点端需升级后才能执行 Ping。" {
		t.Fatalf("a tunnelled rule pings from its exit: %q", tunnelled)
	}
	offline := diagnosticOutput(&pb.RuleDiagnosticResult{Ingress: ok, Tunnel: old})
	if offline != diagnosticExitPrefix+"节点端需升级后才能执行 Ping。" {
		t.Fatalf("an exit that never ran the Ping must still name itself: %q", offline)
	}
	transcript := diagnosticOutput(&pb.RuleDiagnosticResult{Ingress: ok, Tunnel: ok, EgressNodeId: 5, Target: &pb.DiagnosticCheck{
		Status:      pb.DiagnosticStatus_DIAGNOSTIC_OK,
		PingReplies: make([]*pb.DiagnosticPingReply, 4),
	}})
	if !strings.HasPrefix(transcript, "由出口服务器执行：\n") {
		t.Fatalf("the transcript must say where it ran: %q", transcript)
	}
}

func TestDiagnosticOutputExplainsSkippedPing(t *testing.T) {
	cases := map[pb.DiagnosticStatus]string{
		pb.DiagnosticStatus_DIAGNOSTIC_NOT_LISTENING:    "未监听",
		pb.DiagnosticStatus_DIAGNOSTIC_CHANGED:          "已更新",
		pb.DiagnosticStatus_DIAGNOSTIC_TIMEOUT:          "超时",
		pb.DiagnosticStatus_DIAGNOSTIC_POLICY:           "安全策略",
		pb.DiagnosticStatus_DIAGNOSTIC_DNS:              "解析失败",
		pb.DiagnosticStatus_DIAGNOSTIC_OLD_AGENT:        "升级",
		pb.DiagnosticStatus_DIAGNOSTIC_BUSY:             "正在诊断",
		pb.DiagnosticStatus_DIAGNOSTIC_PING_UNAVAILABLE: "ICMP",
		pb.DiagnosticStatus_DIAGNOSTIC_UNAVAILABLE:      "离线",
	}
	for status, want := range cases {
		got := diagnosticOutput(&pb.RuleDiagnosticResult{Ingress: &pb.DiagnosticCheck{Status: status}})
		if !strings.Contains(got, want) {
			t.Errorf("status %v: %q does not mention %q", status, got, want)
		}
	}
}
