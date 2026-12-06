package control

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
)

func (s *Server) checkUpdates(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	latest, err := s.releaseClient.Latest(r.Context())
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"current_version": release.Version, "latest": latest, "update_available": release.Newer(latest.Version, release.Version)})
}
func (s *Server) updateNode(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	var in struct {
		Version string `json:"version"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !release.ValidCommit(in.Version) {
		fail(w, 400, "更新版本无效")
		return
	}
	latest, err := s.releaseClient.Latest(r.Context())
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	if latest.Version != in.Version {
		fail(w, 409, "站点发布版本已变化，请重新检查更新")
		return
	}
	if release.Version != in.Version {
		fail(w, 409, "请先在系统设置更新面板，以发布同一提交的节点程序")
		return
	}
	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		s.dbError(w, err)
		return
	}
	defer tx.Rollback(r.Context())
	// The node row lock serializes concurrent requests for the same node: a
	// second request sees the task queued by the first and is refused below.
	var exists bool
	err = tx.QueryRow(r.Context(), "SELECT true FROM nodes WHERE id=$1 AND parent_node_id IS NULL FOR UPDATE", id).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "节点不存在")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	// Every server of the node is updated, not only the one holding the node
	// row: a node is one logical host made of several machines.
	var bound, online, eligible, onboarding int
	err = tx.QueryRow(r.Context(), `SELECT
	 count(*) FILTER (WHERE s.instance_id<>'' OR s.last_seen IS NOT NULL),
	 count(*) FILTER (WHERE COALESCE(s.last_seen>now()-interval '12 seconds',false)),
	 count(*) FILTER (WHERE s.enabled AND s.update_supported AND s.protocol_version>=$2 AND s.agent_version ~ '^[0-9a-f]{40}$' AND s.agent_version<>$3),
	 count(*) FILTER (WHERE (s.instance_id<>'' OR s.last_seen IS NOT NULL) AND (NOT s.update_supported OR s.protocol_version<$2 OR s.agent_version !~ '^[0-9a-f]{40}$'))
	 FROM nodes s WHERE COALESCE(s.parent_node_id,s.id)=$1`, id, pb.SourceUpdateProtocol, in.Version).Scan(&bound, &online, &eligible, &onboarding)
	if err != nil {
		s.dbError(w, err)
		return
	}
	if bound == 0 {
		fail(w, 409, "节点下没有已接入的服务器，请先让服务器上线")
		return
	}
	if online == 0 {
		fail(w, 409, "节点当前离线，请让服务器上线后再更新")
		return
	}
	if eligible == 0 {
		if onboarding > 0 {
			fail(w, 409, "此节点需先在节点服务器执行一次接入源码更新命令")
			return
		}
		fail(w, 409, "节点下的服务器已经是该版本或更新版本")
		return
	}
	var generation, queued int64
	rows, err := tx.Query(r.Context(), `INSERT INTO node_updates(node_id,version)
	 SELECT s.id,$2 FROM nodes s WHERE COALESCE(s.parent_node_id,s.id)=$1 AND s.enabled AND s.update_supported
	  AND s.protocol_version>=$3 AND s.agent_version ~ '^[0-9a-f]{40}$' AND s.agent_version<>$2
	 ON CONFLICT(node_id) DO UPDATE SET generation=node_updates.generation+1,version=EXCLUDED.version,state='queued',error='',requested_at=now(),updated_at=now()
	 WHERE node_updates.state NOT IN ('queued','running') OR (node_updates.state='running' AND node_updates.updated_at<now()-interval '15 minutes')
	 RETURNING generation`, id, in.Version, pb.SourceUpdateProtocol)
	if err != nil {
		s.dbError(w, err)
		return
	}
	for rows.Next() {
		var queuedGeneration int64
		if err = rows.Scan(&queuedGeneration); err != nil {
			rows.Close()
			s.dbError(w, err)
			return
		}
		generation = queuedGeneration
		queued++
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		s.dbError(w, err)
		return
	}
	if queued == 0 {
		fail(w, 409, "节点已有更新任务，请等待完成")
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		s.dbError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"generation": generation, "version": in.Version, "state": "queued", "servers": queued})
}

// QueueNodeUpdates runs after a healthy deployment has published the agent binaries.
// Offline nodes keep their task until their next authenticated heartbeat. Re-running
// the same deployment does not restart an agent or overwrite its result.
func QueueNodeUpdates(ctx context.Context, db *pgxpool.Pool) (int64, error) {
	if !release.ValidCommit(release.Version) {
		return 0, errors.New("源码构建缺少提交版本，无法下发节点更新")
	}
	tag, err := db.Exec(ctx, `INSERT INTO node_updates(node_id,version)
		SELECT id,$1 FROM nodes WHERE enabled AND update_supported AND protocol_version >= $2
		  AND agent_version ~ '^[0-9a-f]{40}$' AND agent_version <> $1
		ON CONFLICT(node_id) DO UPDATE SET generation=node_updates.generation+1,
		  version=EXCLUDED.version,state='queued',error='',requested_at=now(),updated_at=now()
		WHERE node_updates.version <> EXCLUDED.version`, release.Version, pb.SourceUpdateProtocol)
	return tag.RowsAffected(), err
}
func updateControl(ctx context.Context, tx pgx.Tx, node int64, report *pb.AgentMessage, out *pb.ControlMessage) error {
	if len(report.AgentVersion) > 64 || (report.AgentVersion != "" && report.AgentVersion != "dev" && !release.ValidVersion(report.AgentVersion)) {
		return errors.New("invalid Agent version")
	}
	supported := report.ProtocolVersion >= pb.SourceUpdateProtocol && release.ValidCommit(report.AgentVersion) && report.UpdateSupported
	if _, err := tx.Exec(ctx, "UPDATE nodes SET agent_version=$2,update_supported=$3 WHERE id=$1", node, report.AgentVersion, supported); err != nil {
		return err
	}
	if r := report.UpdateStatus; r != nil {
		if r.Generation < 1 || !release.ValidVersion(r.Version) || len(r.Error) > 500 || (r.State != "queued" && r.State != "running" && r.State != "completed" && r.State != "failed") {
			return errors.New("invalid Agent update status")
		}
		state, detail := r.State, r.Error
		if state == "completed" && report.AgentVersion != r.Version {
			state = "failed"
			detail = "更新后的节点版本不匹配"
		}
		if _, err := tx.Exec(ctx, `UPDATE node_updates SET state=$4,error=$5,updated_at=CASE WHEN state<>$4 OR error<>$5 THEN now() ELSE updated_at END WHERE node_id=$1 AND generation=$2 AND version=$3 AND state IN ('queued','running') AND NOT(state='running' AND $4='queued')`, node, r.Generation, r.Version, state, detail); err != nil {
			return err
		}
	}
	var generation int64
	var version string
	err := tx.QueryRow(ctx, "SELECT generation,version FROM node_updates WHERE node_id=$1 AND state IN ('queued','running')", node).Scan(&generation, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if supported && release.ValidCommit(version) {
		out.Update = &pb.UpdateRequest{Generation: generation, Version: version}
	}
	return nil
}
