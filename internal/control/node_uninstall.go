package control

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// nodeUninstallCommand answers the command that removes the Agent from one of
// the node's machines. The command is the same for every server of a node:
// it acts on the installation of the host it is run on. {id} may be any
// server of the node.
//
// The optional service query selects a named instance; the default instance
// needs no argument, so the plain command stays short.
func (s *Server) nodeUninstallCommand(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	service := strings.TrimSpace(r.URL.Query().Get("service"))
	if service != "" && !uninstallServicePattern.MatchString(service) {
		fail(w, 400, "服务实例名须为 nekopass-agent 或 nekopass-agent-<后缀>（后缀为小写字母或数字）")
		return
	}
	var node int64
	err := s.Pool.QueryRow(r.Context(), `SELECT COALESCE(parent_node_id,id) FROM nodes WHERE id=$1`, id).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "节点不存在")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	v, err := s.readSettings(r.Context())
	if err != nil {
		s.dbError(w, err)
		return
	}
	// The uninstaller is served by this panel, so the command needs the same
	// HTTPS panel URL the installer uses.
	panel, err := nodePanelURL(v)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	if service == "" {
		service = defaultAgentService
	}
	writeJSON(w, 200, map[string]any{"command": uninstallCommand(panel, service), "service": service, "node_id": node})
}
