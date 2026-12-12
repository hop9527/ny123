package control

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/wsconn"
	"google.golang.org/grpc/peer"
)

// statusTestProbe is a stored probe with the machine description.
const statusTestProbe = `{"sampled_at":1764680000,"uptime_seconds":3600,"uptime_ready":true,"cpu_ready":true,"cpu_percent":42,
	"arch":"arm64","platform":"Debian GNU/Linux 12 (bookworm)","kernel":"6.1.0-nekopass-test","cpu_model":"Neoverse N1","cpu_cores":4,
	"process_count":123,"swap_total":2048,"swap_used":1024,"system_ready":true}`

func TestStatusCountryIP(t *testing.T) {
	for _, tc := range []struct {
		name   string
		member statusServer
		want   string
	}{
		{"reported IPv4 before shared peer", statusServer{ReportedIPv4: "8.8.8.8", PeerIP: "1.1.1.1"}, "8.8.8.8"},
		{"reported IPv6 before shared peer", statusServer{ReportedIPv4: "10.0.0.1", ReportedIPv6: "2001:4860:4860::8888", PeerIP: "1.1.1.1"}, "2001:4860:4860::8888"},
		{"documentation address falls back to peer", statusServer{ReportedIPv4: "192.0.2.1", PeerIP: "1.1.1.1"}, "1.1.1.1"},
		{"mapped IPv4", statusServer{PeerIP: "::ffff:1.1.1.1"}, "1.1.1.1"},
		{"unknown location", statusServer{ReportedIPv4: "10.0.0.1", ReportedIPv6: "2001:db8::1", PeerIP: "100.64.0.1", TunnelHost: "8.8.8.8"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want netip.Addr
			if tc.want != "" {
				want = netip.MustParseAddr(tc.want)
			}
			if got := statusCountryIP(&tc.member); got != want {
				t.Errorf("country lookup address = %v, want %v", got, want)
			}
		})
	}
}

type statusTestServer struct {
	ID                int64
	Primary           bool
	Enabled           bool
	Bound             bool
	Online            bool
	Weight            int
	Hostname          string
	AgentVersion      string        `json:"agent_version"`
	ProtocolVersion   int32         `json:"protocol_version"`
	UpdateSupported   bool          `json:"update_supported"`
	UpdateStatus      *statusUpdate `json:"update_status"`
	TerminalSupported bool          `json:"terminal_supported"`
	Terminal          bool
	Deletable         bool
	Arch              string
	Platform          string
	Kernel            string
	CPUModel          string     `json:"cpu_model"`
	CPUCores          int32      `json:"cpu_cores"`
	CountryCode       string     `json:"country_code"`
	BootTime          *time.Time `json:"boot_time"`
	Metrics           map[string]any
}

type statusTestNode struct {
	ID        int64
	Enabled   bool
	Removable bool
	Ingress   bool `json:"ingress_enabled"`
	Exit      bool `json:"tunnel_exit_enabled"`
	Servers   []statusTestServer
}

func TestAdminNodeStatusInventory(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	addServer := func(parent *int64, weight, heartbeatAge, probeAge int) int64 {
		var id int64
		err := f.p.QueryRow(ctx, `INSERT INTO nodes(name, token_hash, last_seen, probe, probe_received_at, probe_interval_seconds, parent_node_id, server_weight)
			VALUES($1, $2, CASE WHEN $3::int >= 0 THEN now()-make_interval(secs=>$3) END, $7::jsonb,
			now()-make_interval(secs=>$4), 5, $5, $6) RETURNING id`, Secret(), Secret(), heartbeatAge, probeAge, parent, weight, statusTestProbe).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", id) })
		return id
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.p.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	version := strings.Repeat("a1", 20)
	parent := addServer(nil, 3, 0, 0)
	stale := addServer(&parent, 0, 0, 60)
	silent := addServer(&parent, 1, 90, 90)
	paused := addServer(&parent, 1, 0, 0)
	offline := addServer(nil, 1, 60, 0)
	recent := addServer(&offline, 1, 30, 0)
	stopped := addServer(&offline, 1, 0, 0)
	pending := addServer(nil, 1, -1, 60)
	exec(`UPDATE nodes SET hostname='edge-1',agent_version=$2,protocol_version=$3,update_supported=true,terminal_supported=true,
		tunnel_exit_enabled=true,ingress_enabled=false WHERE id=$1`, parent, version, pb.TerminalVersion)
	// An old Agent cannot open terminals; a disabled server is not offered one.
	exec("UPDATE nodes SET terminal_supported=true,protocol_version=$2,terminal_url='https://console.example.test/terminal' WHERE id=$1", stale, pb.TerminalVersion-1)
	exec("UPDATE nodes SET enabled=false,terminal_supported=true,protocol_version=$2 WHERE id IN ($1,$3)", paused, pb.TerminalVersion, stopped)
	exec("INSERT INTO node_updates(node_id,version,state,updated_at) VALUES($1,$2,'running',now()-interval '20 minutes')", parent, version)
	exec("INSERT INTO node_updates(node_id,version,state,error) VALUES($1,$2,'failed','下载失败')", silent, version)
	var planGroup int64
	if err := f.p.QueryRow(ctx, "INSERT INTO node_groups(name) VALUES($1) RETURNING id", Secret()).Scan(&planGroup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM node_groups WHERE id=$1", planGroup) })
	exec("INSERT INTO node_group_members(group_id,node_id) VALUES($1,$2),($1,$3)", planGroup, parent, offline)
	const endpoint = "admin/node-status"
	securityStatus(t, f.request(0, endpoint, "GET", nil), 401)
	securityStatus(t, f.request(f.user, endpoint, "GET", nil), 403)
	w := f.request(f.admin, endpoint, "GET", nil)
	securityStatus(t, w, 200)
	for _, secret := range []string{`"token"`, `"token_hash"`, "console.example.test", `"terminal_url"`, `"terminal_configured"`} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("inventory returned %s", secret)
		}
	}
	var result []statusTestNode
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	var foundMembers, foundOffline, foundPending bool
	for _, node := range result {
		switch node.ID {
		case parent:
			if len(node.Servers) != 4 || !node.Exit || node.Ingress || node.Removable {
				t.Fatalf("node %+v", node)
			}
			a, b, c, d := node.Servers[0], node.Servers[1], node.Servers[2], node.Servers[3]
			boot := time.Unix(1764680000-3600, 0)
			if a.ID != parent || !a.Primary || !a.Bound || !a.Online || a.Weight != 3 || a.Metrics["cpu_percent"] != float64(42) ||
				a.Hostname != "edge-1" || a.AgentVersion != version || a.ProtocolVersion != pb.TerminalVersion || !a.UpdateSupported ||
				!a.TerminalSupported || !a.Terminal || a.Deletable || a.BootTime == nil || !a.BootTime.Equal(boot) {
				t.Fatalf("primary server %+v", a)
			}
			if a.UpdateStatus == nil || a.UpdateStatus.State != "unconfirmed" || a.UpdateStatus.Version != version || a.UpdateStatus.Error == "" {
				t.Fatalf("stalled update %+v", a.UpdateStatus)
			}
			// The machine description comes with the live metrics and stays
			// at the top level while the probe is stale.
			if a.Metrics["kernel"] != "6.1.0-nekopass-test" || a.Metrics["process_count"] != float64(123) || a.Metrics["swap_used"] != float64(1024) ||
				b.Arch != "arm64" || b.Platform != "Debian GNU/Linux 12 (bookworm)" || b.Kernel != "6.1.0-nekopass-test" || b.CPUModel != "Neoverse N1" || b.CPUCores != 4 {
				t.Fatalf("machine description %+v / %+v", a, b)
			}
			if b.ID != stale || b.Primary || !b.Online || b.Weight != 0 || b.Metrics != nil || b.BootTime != nil || !b.TerminalSupported || b.Terminal || b.Deletable || b.UpdateStatus != nil {
				t.Fatalf("stale server %+v", b)
			}
			if c.ID != silent || c.Online || !c.Deletable || c.Terminal || c.UpdateStatus == nil || c.UpdateStatus.State != "failed" || c.UpdateStatus.Error != "下载失败" {
				t.Fatalf("silent server %+v", c)
			}
			if d.ID != paused || d.Enabled || !d.Online || !d.Deletable || d.Terminal || d.Metrics != nil {
				t.Fatalf("disabled server %+v", d)
			}
			foundMembers = true
		case offline:
			// A disabled online member and one silent for 30 seconds allow
			// whole-node removal, even during the latter's one-minute grace period.
			s := node.Servers
			foundOffline = len(s) == 3 && s[0].Bound && !s[0].Online && s[0].Metrics == nil && s[0].Primary && !s[0].Deletable &&
				s[1].ID == recent && !s[1].Online && !s[1].Deletable && s[2].ID == stopped && s[2].Online && !s[2].Enabled &&
				!node.Exit && node.Ingress && node.Removable
		case pending:
			s := node.Servers
			foundPending = len(s) == 1 && !s[0].Bound && !s[0].Online && s[0].Metrics == nil && !s[0].Deletable && node.Removable
		case stale, silent, paused, recent, stopped:
			t.Fatal("physical member appeared as its own node")
		}
	}
	if !foundMembers || !foundOffline || !foundPending {
		t.Fatalf("members=%v, offline=%v, pending=%v", foundMembers, foundOffline, foundPending)
	}
	// Users see the probe without the machine description.
	testAuthorize(t, f.p, f.user, parent)
	w = f.request(f.user, "node-status", "GET", nil)
	securityStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), `"cpu_percent"`) {
		t.Fatalf("user probe missing: %s", w.Body.String())
	}
	for _, private := range []string{"6.1.0-nekopass-test", "bookworm", "arm64", "cpu_model", "Neoverse N1", "process_count", "swap_total", "cpu_cores", "system_ready"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("user probe shows %s", private)
		}
	}
}

func TestAdminNodeStatusSocket(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := t.Context()
	var node int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash,hostname,last_seen) VALUES($1,$2,'socket-host',now()-interval '1 hour') RETURNING id",
		Secret(), Secret()).Scan(&node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(context.Background(), "DELETE FROM nodes WHERE id=$1", node) })
	const reportedIP = "8.8.8.8"
	if _, err := f.p.Exec(ctx, "INSERT INTO node_ip_state(node_id,ipv4) VALUES($1,$2)", node, reportedIP); err != nil {
		t.Fatal(err)
	}
	allowLookup := make(chan struct{})
	f.s.statusCountries = newStatusCountryCache(ctx, func(ctx context.Context, ip netip.Addr) (string, time.Duration, error) {
		select {
		case <-allowLookup:
			if ip.String() == reportedIP {
				return "HK", 0, nil // Deliberately differs from the bundled database.
			}
			return "", 0, nil
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
	})
	srv := httptest.NewServer(f.s.Handler(http.NotFoundHandler()))
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/admin/node-status/ws"
	cookie := func(actor int64) http.Header {
		return http.Header{"Cookie": {"nekopass_session_http=" + f.tokens[actor]}}
	}
	for _, header := range []http.Header{nil, cookie(f.user)} {
		if ws, err := wsconn.Dial(ctx, url, header); err == nil {
			ws.Close()
			t.Fatal("status socket opened without an administrator")
		}
	}
	upgrade, _ := http.NewRequest("GET", url, nil)
	upgrade.URL.Scheme = "http"
	for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13",
		"Sec-WebSocket-Key": base64.StdEncoding.EncodeToString(make([]byte, 16)), "Origin": "http://attacker.example",
		"Cookie": cookie(f.admin).Get("Cookie")} {
		upgrade.Header.Set(k, v)
	}
	if res, err := http.DefaultClient.Do(upgrade); err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site upgrade: %v %v", res, err)
	}
	find := func(data []byte) statusTestNode {
		t.Helper()
		var nodes []statusTestNode
		if err := json.Unmarshal(data, &nodes); err != nil {
			t.Fatalf("inventory %s: %v", data, err)
		}
		for _, n := range nodes {
			if n.ID == node {
				return n
			}
		}
		t.Fatalf("node %d missing", node)
		return statusTestNode{}
	}
	// Each pull answers what GET returns.
	ws, err := wsconn.Dial(ctx, url, cookie(f.admin))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if err = wsconn.SendText(ws, "pull"); err != nil {
		t.Fatal(err)
	}
	answer, err := receiveStatus(ws, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := find([]byte(answer))
	if len(got.Servers) != 1 || got.Servers[0].CountryCode != "" {
		t.Fatal("first snapshot should be available while IPinfo is pending")
	}
	close(allowLookup)
	deadline := time.Now().Add(3 * time.Second)
	for {
		w := f.request(f.admin, "admin/node-status", "GET", nil)
		securityStatus(t, w, 200)
		if find(w.Body.Bytes()).Servers[0].CountryCode == "HK" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("REST status did not pick up the provider's country")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = wsconn.SendText(ws, "pull"); err != nil {
		t.Fatal(err)
	}
	if answer, err = receiveStatus(ws, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	got = find([]byte(answer))
	w := f.request(f.admin, "admin/node-status", "GET", nil)
	securityStatus(t, w, 200)
	if want := find(w.Body.Bytes()); !reflect.DeepEqual(got, want) || len(got.Servers) != 1 || got.Servers[0].Hostname != "socket-host" {
		t.Fatalf("socket %+v, GET %+v", got, want)
	}
	// A socket stops once its session ends.
	saved := statusAuthInterval
	statusAuthInterval = 0
	t.Cleanup(func() { statusAuthInterval = saved })
	again, err := wsconn.Dial(ctx, url, cookie(f.admin))
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if err = wsconn.SendText(again, "pull"); err != nil {
		t.Fatal(err)
	}
	if answer, err = receiveStatus(again, 10*time.Second); err != nil || !strings.HasPrefix(answer, "[") {
		t.Fatalf("answer %.80q: %v", answer, err)
	}
	if _, err = f.p.Exec(ctx, "DELETE FROM sessions WHERE token_hash=$1", Hash(f.tokens[f.admin])); err != nil {
		t.Fatal(err)
	}
	if err = wsconn.SendText(again, "pull"); err != nil {
		t.Fatal(err)
	}
	if answer, err = receiveStatus(again, 10*time.Second); err != nil || !strings.Contains(answer, "登录已失效") {
		t.Fatalf("after logout %q: %v", answer, err)
	}
	if more, err := receiveStatus(again, 5*time.Second); err == nil {
		t.Fatalf("socket stayed open after logout: %.80q", more)
	}
}

func TestStatusIPDiscoveryCadence(t *testing.T) {
	f := newSecurityFixture(t)
	ctx := context.Background()
	var id int64
	if err := f.p.QueryRow(ctx, "INSERT INTO nodes(name,token_hash) VALUES($1,$2) RETURNING id", Secret(), Secret()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.p.Exec(ctx, "DELETE FROM nodes WHERE id=$1", id) })
	stream := &StreamServer{Server: f.s}
	report := &pb.AgentMessage{InstanceId: Secret(), ProtocolVersion: 39}
	check := func(want bool) {
		t.Helper()
		out, err := stream.exchange(ctx, f.p, id, report)
		if err != nil || out.Node.ReportPublicIp != want {
			t.Fatalf("want discovery=%v, exchange error=%v", want, err)
		}
	}
	check(true)
	report.PublicIp = &pb.PublicIPStatus{CheckedUnix: 1} // failed discovery, node clock unavailable
	check(false)
	report.PublicIp = nil
	check(false)
	if _, err := f.p.Exec(ctx, "UPDATE node_ip_state SET checked_unix=checked_unix-3601 WHERE node_id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(true)
	report.PublicIp = &pb.PublicIPStatus{Ipv4: "1.1.1.1", CheckedUnix: 2}
	check(false)
	report.PublicIp = nil
	check(false)
	var ipv4 string
	if err := f.p.QueryRow(ctx, "SELECT ipv4 FROM node_ip_state WHERE node_id=$1", id).Scan(&ipv4); err != nil || ipv4 != "1.1.1.1" {
		t.Fatalf("missing inventory address, error=%v", err)
	}
}

func TestStatusIPSources(t *testing.T) {
	s := New(nil)
	for _, addr := range []string{"0.0.0.0", "::", "127.0.0.1", "192.168.4.5", "100.65.6.7"} {
		if got := s.directStatusIP(&peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(addr), Port: 8080}}); got != "" {
			t.Errorf("unexpected public IP for %s", addr)
		}
	}
	if err := s.SetTrustedProxies("1.2.3.0/24"); err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]string{"1.2.3.4": "", "1.1.1.1": "1.1.1.1"} {
		if got := s.directStatusIP(&peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(addr), Port: 8080}}); got != want {
			t.Errorf("directStatusIP(%s) = %s, want %s", addr, got, want)
		}
	}
	if configuredStatusAddress("0.0.0.0") != "" || configuredStatusAddress("[::]") != "" || configuredStatusAddress("exit.example") != "exit.example" {
		t.Fatal("incorrect configured address")
	}
}

// A server reporting a sample time far in the future must not break the
// status inventory, which encodes every server's boot time.
func TestProbeBootTimeIgnoresImplausibleSampleTimes(t *testing.T) {
	now := time.Now().Unix()
	if got := probeBootTime(json.RawMessage(fmt.Sprintf(`{"sampled_at":%d,"uptime_seconds":3600,"uptime_ready":true}`, now))); got == nil || got.Unix() != now-3600 {
		t.Fatalf("boot time %v", got)
	}
	for _, sample := range []int64{253402300800, math.MaxInt64, now + 2*86400} {
		if got := probeBootTime(json.RawMessage(fmt.Sprintf(`{"sampled_at":%d,"uptime_seconds":0,"uptime_ready":true}`, sample))); got != nil {
			t.Fatalf("sample time %d gave boot time %v", sample, got)
		}
	}
	if validProbe(&pb.Probe{SampledAt: now + 2*86400}) {
		t.Fatal("probe from the future accepted")
	}
}
