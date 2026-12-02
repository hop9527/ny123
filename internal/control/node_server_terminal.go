package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/terminal"
	"github.com/nekopass/nekopass/internal/wsconn"
)

// terminalOnline is how recent a server's last report must be to open a
// terminal on it.
const terminalOnline = 15 * time.Second

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// cookieAdmin allows only an administrator's browser session: a terminal is
// root access, which the management API key must not grant.
func (s *Server) cookieAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !admin(w, r) {
		return false
	}
	if _, err := r.Cookie(s.sessionCookieName(r)); err != nil || r.Header.Get("Authorization") != "" {
		fail(w, 403, "请登录管理员账号后打开服务器终端")
		return false
	}
	return true
}

// openTerminal creates a terminal session on a server of a logical node.
// The server's next control messages carry the request; the browser then
// connects to /api/v1/admin/terminal/{session}/ws with the returned token.
func (s *Server) openTerminal(w http.ResponseWriter, r *http.Request) {
	if !s.cookieAdmin(w, r) {
		return
	}
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	member, ok := serverPathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var nodeName, serverName, hostname, machineID, ipv4, ipv6, tunnelHost, publicAddress string
	var enabled, online, supported bool
	var protocol int32
	err := s.Pool.QueryRow(ctx, `SELECT p.name,m.name,m.hostname,m.machine_id,m.enabled,
			COALESCE(m.last_seen > now()-make_interval(secs => $3), false),m.terminal_supported,m.protocol_version,
			COALESCE(ips.ipv4,''),COALESCE(ips.ipv6,''),m.tunnel_public_host,m.public_address
		FROM nodes m JOIN nodes p ON p.id=coalesce(m.parent_node_id,m.id)
		LEFT JOIN node_ip_state ips ON ips.node_id=m.id
		WHERE p.id=$1 AND p.parent_node_id IS NULL AND m.id=$2`, id, member, terminalOnline.Seconds()).
		Scan(&nodeName, &serverName, &hostname, &machineID, &enabled, &online, &supported, &protocol, &ipv4, &ipv6, &tunnelHost, &publicAddress)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "服务器不属于此节点")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	switch {
	case !enabled:
		fail(w, 409, "服务器已停用，无法打开终端")
		return
	case !online:
		fail(w, 409, "服务器离线，无法打开终端")
		return
	case protocol < pb.TerminalVersion:
		fail(w, 409, "节点端版本过旧，不支持网页终端：请在服务器上重新运行升级命令")
		return
	case !supported:
		fail(w, 409, "未启用终端：请在服务器上重新运行升级命令")
		return
	}
	settings, err := s.readSettings(ctx)
	if err != nil {
		s.dbError(w, err)
		return
	}
	relay := panelControlEndpoint(settings.PanelURL)
	if relay == "" {
		fail(w, 409, "请先在系统设置中填写面板地址：服务器通过它连接终端")
		return
	}
	key, err := s.terminalSigningKey(ctx)
	if errors.Is(err, errTerminalKeyCorrupt) {
		slog.Error("terminal signing key unusable", "error", err)
		fail(w, 500, "终端签名密钥无效")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	hub := s.terminals
	token := Secret()
	session := newTerminalSession(randomHex(16), token)
	session.serverID, session.nodeID, session.adminID, session.clientIP = member, id, current(r).ID, s.clientIP(r)
	session.relayURL = relay + "/api/v1/agent/terminal/" + session.id
	if reportedMachineID(machineID) != machineID {
		machineID = ""
	}
	session.ticket, err = terminal.Sign(key, terminal.Claims{SessionID: session.id, ServerID: member, MachineID: machineID,
		Expires: session.created.Add(hub.offerFor).Unix(), Nonce: randomHex(16), Relay: session.relayURL})
	if err != nil {
		slog.Error("terminal ticket not signed", "error", err)
		fail(w, 500, "无法签发终端授权")
		return
	}
	if err = hub.add(session); err != nil {
		fail(w, 429, err.Error())
		return
	}
	slog.Info("terminal session requested", "session_id", session.id, "admin_id", session.adminID, "node_id", id, "server_id", member, "client_ip", session.clientIP)
	address := ""
	for _, candidate := range []string{observedStatusIP(ipv4), observedStatusIP(ipv6), configuredStatusAddress(tunnelHost), configuredStatusAddress(publicAddress)} {
		if candidate != "" {
			address = candidate
			break
		}
	}
	if peer, ok := s.statusPeers.Load(member); address == "" && ok {
		address = *peer.(*string)
	}
	writeJSON(w, 200, map[string]any{"session_id": session.id, "token": token, "node_name": nodeName, "server_name": serverName,
		"hostname": hostname, "address": address})
}

// terminalAgent attaches a server's Agent to its terminal session. The Agent
// authenticates with that server's own token, as on its control stream.
func (s *Server) terminalAgent(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		fail(w, 401, "node token required")
		return
	}
	node, err := s.nodeForToken(r.Context(), token)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 401, "invalid node token")
		return
	}
	if err != nil {
		s.logDatabaseError("terminal relay authentication", err)
		fail(w, 503, "control database unavailable; retrying")
		return
	}
	sid := r.PathValue("sid")
	if !s.terminals.awaitsAgent(sid, node.ID) {
		fail(w, 404, "terminal session not found")
		return
	}
	wsconn.Accept(w, r, wsconn.AcceptOptions{MaxMessage: terminal.MaxPayload + 1}, func(ws *wsconn.Conn) {
		s.terminals.serveAgent(ws, sid, node.ID)
	})
}

// terminalBrowser attaches the administrator's browser. A WebSocket upgrade
// carries the session cookie from any site, so it must come from the
// panel's own pages; the one-time token ties it to the page that created
// the session.
func (s *Server) terminalBrowser(w http.ResponseWriter, r *http.Request) {
	if !s.cookieAdmin(w, r) {
		return
	}
	sid, token, adminID := r.PathValue("sid"), r.URL.Query().Get("token"), current(r).ID
	cookie, _ := r.Cookie(s.sessionCookieName(r))
	loginHash := Hash(cookie.Value)
	// A database error keeps the session: a terminal is most needed while the
	// panel's database is in trouble. Only a login that is gone, or a user who
	// is no longer an enabled administrator, ends it.
	authorized := func(ctx context.Context) bool {
		session, err := s.query.FindSession(ctx, loginHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return false
		}
		return err != nil || session.User.ID == adminID && session.User.Enabled && session.User.IsAdmin
	}
	wsconn.Accept(w, r, wsconn.AcceptOptions{SameOrigin: true, MaxMessage: 1 << 20}, func(ws *wsconn.Conn) {
		s.terminals.serveBrowser(ws, sid, adminID, token, authorized)
	})
}
