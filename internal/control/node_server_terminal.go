package control

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// The browser visits the host's own terminal. Store only a stable address,
// never a reusable login ticket or the terminal provider's session cookie.
func validTerminalURL(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > 2048 || strings.Contains(raw, "\\") || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Opaque != "" ||
		!ValidTarget(u.Hostname()) || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return false
		}
	}
	return u.Fragment == "" || strings.HasPrefix(u.Fragment, "/") && !strings.ContainsAny(u.Fragment, "?#\\")
}

func (s *Server) nodeServerTerminal(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	if _, err := r.Cookie(s.sessionCookieName(r)); err != nil || r.Header.Get("Authorization") != "" {
		fail(w, 403, "请登录管理员账号后管理服务器终端")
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
	var name, serverName, address string
	if r.Method == http.MethodPut {
		var in struct {
			URL string `json:"url"`
		}
		if !decode(w, r, &in) {
			return
		}
		address = strings.TrimSpace(in.URL)
		if !validTerminalURL(address) {
			fail(w, 400, "请填写终端的固定 HTTPS 地址，移除账号、密码和临时登录参数")
			return
		}
		tag, err := s.Pool.Exec(ctx, "UPDATE nodes SET terminal_url=$3 WHERE id=$2 AND coalesce(parent_node_id,id)=$1", id, member, address)
		if err != nil {
			s.dbError(w, err)
			return
		}
		if tag.RowsAffected() == 0 {
			fail(w, 404, "服务器不属于此节点")
			return
		}
		slog.Info("server terminal address updated", "admin_id", current(r).ID, "node_id", id, "server_id", member)
	}
	err := s.Pool.QueryRow(ctx, `SELECT p.name,m.name,m.terminal_url FROM nodes m JOIN nodes p ON p.id=coalesce(m.parent_node_id,m.id)
		WHERE p.id=$1 AND p.parent_node_id IS NULL AND m.id=$2`, id, member).Scan(&name, &serverName, &address)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "服务器不属于此节点")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"node_name": name, "server_name": serverName, "url": address})
}
