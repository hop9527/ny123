package control

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// A saved terminal address may only open a stable HTTPS destination.
func validTerminalURL(raw string) bool {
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
		fail(w, 403, "请登录管理员账号后打开服务器终端")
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
	var name, serverName, address string
	err := s.Pool.QueryRow(r.Context(), `SELECT p.name,m.name,m.terminal_url FROM nodes m JOIN nodes p ON p.id=coalesce(m.parent_node_id,m.id)
		WHERE p.id=$1 AND p.parent_node_id IS NULL AND m.id=$2`, id, member).Scan(&name, &serverName, &address)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.dbError(w, err)
		return
	}
	if !validTerminalURL(address) {
		fail(w, 404, "服务器终端不可用")
		return
	}
	writeJSON(w, 200, map[string]any{"node_name": name, "server_name": serverName, "url": address})
}
