package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	pb "github.com/nekopass/nekopass/internal/protocol"
)

// joinedServer is the server a joining machine was given.
type joinedServer struct {
	id      int64
	token   string
	created bool
	// fresh: the machine was not bound to this server before, so any
	// accounting it holds belongs to another server.
	fresh bool
}

// joinNode finds or creates the server of node for the machine that sent r
// with the node's join token: the server that machine joined before (same
// Agent instance), else the node's first server while no machine has used it,
// else a new server with its own credential. The node row stays locked until
// the answer is decided, so machines joining at once are served one by one.
// The first server is bound by its first report, like a directly installed
// one; until then joinGuard keeps it for the machine it was given to.
func (s *Server) joinNode(ctx context.Context, node int64, joinToken string, r *pb.AgentMessage, joins *joinGuard) (joined joinedServer, err error) {
	tx, err := s.ruleTx(ctx)
	if err != nil {
		return joined, err
	}
	defer tx.Rollback(ctx)
	var exit, primaryUsed bool
	var primaryToken, primaryHost string
	err = tx.QueryRow(ctx, `SELECT tunnel_exit_enabled,instance_id<>'' OR last_seen IS NOT NULL,token,tunnel_public_host
		FROM nodes WHERE id=$1 AND parent_node_id IS NULL AND join_token_hash=$2 FOR UPDATE`, node, Hash(joinToken)).Scan(&exit, &primaryUsed, &primaryToken, &primaryHost)
	if errors.Is(err, pgx.ErrNoRows) {
		return joined, errJoinTokenChanged
	}
	if err != nil {
		return joined, err
	}
	// Ingress nodes reach an exit server at its --connect-host when given.
	connectHost := ""
	if host := strings.TrimSpace(r.ConnectHost); exit && host != "" && usableServerHost(host) {
		connectHost = host
	}
	hostname := reportedHostname(r.Hostname)
	changed, claimed := false, false
	defer func() {
		if err != nil && claimed {
			joins.releasePrimary(node, r.InstanceId)
		}
	}()
	// A machine that joined before and lost the credential it was given gets
	// it again. Until that server has reported, no accounting the machine
	// holds can be its own: the answer to the first join may have been lost.
	err = tx.QueryRow(ctx, "SELECT id,token,last_seen IS NULL FROM nodes WHERE COALESCE(parent_node_id,id)=$1 AND instance_id=$2 ORDER BY id LIMIT 1", node, r.InstanceId).Scan(&joined.id, &joined.token, &joined.fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
		if !primaryUsed && joins.claimPrimary(node, r.InstanceId, time.Now()) {
			// The first machine to join becomes the node's first server. Its
			// first report binds the server, as for a directly installed one.
			claimed = true
			joined = joinedServer{id: node, token: primaryToken, fresh: true}
			if connectHost != "" && primaryHost == "" {
				changed, err = setTunnelHost(ctx, tx, node, node, connectHost)
			}
		} else {
			joined, err = addJoinedServer(ctx, tx, node, r.InstanceId, hostname, connectHost)
			joined.fresh = true
			changed = true
		}
	}
	if err != nil {
		return joined, err
	}
	if !validNodeToken(joined.token) {
		// Servers created before tokens were kept have only a hash, and
		// Agents refuse a credential outside the token alphabet. Nobody else
		// uses this one: its machine presents the join token now.
		if joined.token, err = newServerToken(ctx, tx); err != nil {
			return joined, err
		}
		if _, err = tx.Exec(ctx, "UPDATE nodes SET token=$2,token_hash=$3,config_revision=(SELECT value+1 FROM revision WHERE id=1) WHERE id=$1", joined.id, joined.token, Hash(joined.token)); err != nil {
			return joined, err
		}
		changed = true
	}
	if changed {
		err = finishRules(ctx, tx)
	} else {
		err = tx.Commit(ctx)
	}
	return joined, err
}

// addJoinedServer inserts a new server of node with its own credential and
// weight 1, bound to the joining Agent instance so that machine finds it
// again, then copies the node's policy to it.
func addJoinedServer(ctx context.Context, tx pgx.Tx, node int64, instance, hostname, connectHost string) (joinedServer, error) {
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM nodes WHERE COALESCE(parent_node_id,id)=$1", node).Scan(&count); err != nil {
		return joinedServer{}, err
	}
	if count >= maxNodeServers {
		return joinedServer{}, errNodeServersFull
	}
	name, err := newServerName(ctx, tx, hostname, count+1)
	if err != nil {
		return joinedServer{}, err
	}
	token, err := newServerToken(ctx, tx)
	if err != nil {
		return joinedServer{}, err
	}
	if connectHost != "" {
		duplicate, err := tunnelHostTaken(ctx, tx, node, 0, connectHost)
		if err != nil {
			return joinedServer{}, err
		}
		if duplicate {
			// Another enabled server already answers at this address; the
			// new one is reached at its reported public IP instead.
			connectHost = ""
		}
	}
	joined := joinedServer{token: token, created: true}
	err = tx.QueryRow(ctx, `INSERT INTO nodes(parent_node_id,name,token,token_hash,server_weight,enabled,tunnel_public_host,hostname,instance_id)
		VALUES($1,$2,$3,$4,1,true,$5,$6,$7) RETURNING id`, node, name, token, Hash(token), connectHost, hostname, instance).Scan(&joined.id)
	if err == nil {
		err = syncNodeServerPolicy(ctx, tx, node)
	}
	return joined, err
}

// setTunnelHost sets the address ingress nodes use for server of node unless
// another enabled server of the node already uses it. It reports whether the
// address was set.
func setTunnelHost(ctx context.Context, tx pgx.Tx, node, server int64, host string) (bool, error) {
	duplicate, err := tunnelHostTaken(ctx, tx, node, server, host)
	if err != nil || duplicate {
		return false, err
	}
	_, err = tx.Exec(ctx, "UPDATE nodes SET tunnel_public_host=$2,config_revision=(SELECT value+1 FROM revision WHERE id=1) WHERE id=$1", server, host)
	return err == nil, err
}

// tunnelHostTaken reports whether an enabled server of node other than
// server uses host as its tunnel address. All servers share the node's port.
func tunnelHostTaken(ctx context.Context, tx pgx.Tx, node, server int64, host string) (bool, error) {
	var duplicate bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE coalesce(parent_node_id,id)=$1
		AND id<>$2 AND lower(trim(trailing '.' from tunnel_public_host))=lower(trim(trailing '.' from $3::text)) AND enabled)`, node, server, host).Scan(&duplicate)
	return duplicate, err
}

// maxServerName is the longest server name the server form accepts, in bytes.
const maxServerName = 80

// serverNameCandidates lists names for a joining server: its hostname, else
// "服务器 N" for the node's Nth server, then the same with a number added.
func serverNameCandidates(hostname string, ordinal int) []string {
	base := hostname
	if base == "" {
		base = fmt.Sprintf("服务器 %d", ordinal)
	}
	base = strings.TrimSpace(truncate(base, maxServerName-len(" (100)")))
	names := []string{base}
	for i := 2; i <= maxNodeServers+1; i++ {
		names = append(names, fmt.Sprintf("%s (%d)", base, i))
	}
	return names
}

// newServerName picks the first candidate name no node or server uses; names
// are unique across all of them.
func newServerName(ctx context.Context, tx pgx.Tx, hostname string, ordinal int) (string, error) {
	candidates := serverNameCandidates(hostname, ordinal)
	var taken []string
	if err := tx.QueryRow(ctx, "SELECT COALESCE(array_agg(name),'{}') FROM nodes WHERE name=ANY($1)", candidates).Scan(&taken); err != nil {
		return "", err
	}
	used := make(map[string]bool, len(taken))
	for _, name := range taken {
		used[name] = true
	}
	for _, name := range candidates {
		if !used[name] {
			return name, nil
		}
	}
	return strings.TrimSpace(truncate(candidates[0], maxServerName-17)) + " " + Secret()[:16], nil
}

// joinGuard limits how often machines join each node and remembers which
// machine was given a node's unused first server, so a second machine joining
// before the first one reconnected gets a server of its own. It lives in
// memory: a restarted panel starts afresh.
type joinGuard struct {
	mu      sync.Mutex
	recent  map[int64][]time.Time
	primary map[int64]primaryClaim
}

type primaryClaim struct {
	instance string
	at       time.Time
}

// allow records a join attempt on node unless maxJoinsPerMinute attempts were
// made in the minute before now.
func (g *joinGuard) allow(node int64, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.recent == nil {
		g.recent = map[int64][]time.Time{}
	}
	if len(g.recent) >= 1024 {
		for id, attempts := range g.recent {
			// recentJoins compacts in place: keep the slice it returns.
			if kept := recentJoins(attempts, now); len(kept) == 0 {
				delete(g.recent, id)
			} else {
				g.recent[id] = kept
			}
		}
	}
	attempts := recentJoins(g.recent[node], now)
	if len(attempts) >= maxJoinsPerMinute {
		g.recent[node] = attempts
		return false
	}
	g.recent[node] = append(attempts, now)
	return true
}

// recentJoins drops the attempts made more than a minute before now.
func recentJoins(attempts []time.Time, now time.Time) []time.Time {
	kept := attempts[:0]
	for _, at := range attempts {
		if now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	return kept
}

// claimPrimary reserves node's unused first server for instance. It fails
// while another instance holds a claim younger than primaryClaimTTL.
func (g *joinGuard) claimPrimary(node int64, instance string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.primary == nil {
		g.primary = map[int64]primaryClaim{}
	}
	if claim, ok := g.primary[node]; ok && claim.instance != instance && now.Sub(claim.at) < primaryClaimTTL {
		return false
	}
	if len(g.primary) >= 1024 {
		for id, claim := range g.primary {
			if now.Sub(claim.at) >= primaryClaimTTL {
				delete(g.primary, id)
			}
		}
	}
	g.primary[node] = primaryClaim{instance: instance, at: now}
	return true
}

// releasePrimary withdraws instance's claim on node's first server after the
// join failed.
func (g *joinGuard) releasePrimary(node int64, instance string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.primary[node].instance == instance {
		delete(g.primary, node)
	}
}
