ALTER TABLE nodes ADD COLUMN parent_node_id bigint REFERENCES nodes(id) ON DELETE RESTRICT,
 ADD COLUMN terminal_url text NOT NULL DEFAULT '',
 ADD COLUMN server_weight integer NOT NULL DEFAULT 1 CHECK (server_weight BETWEEN 1 AND 1000),
 ADD COLUMN server_strategy text NOT NULL DEFAULT 'round_robin' CHECK (server_strategy IN ('round_robin','least_connections','random','ip_hash')),
 ADD CHECK (parent_node_id IS DISTINCT FROM id);
CREATE INDEX nodes_logical_server ON nodes ((COALESCE(parent_node_id,id)),id);
CREATE INDEX nodes_parent ON nodes(parent_node_id) WHERE parent_node_id IS NOT NULL;
CREATE INDEX rules_ingress_node ON rules(node_id,id);

-- User and plan grants always select logical nodes, never individual agents.
CREATE OR REPLACE VIEW user_nodes AS
 SELECT DISTINCT u.id AS user_id,n.id AS node_id FROM user_entitlements u
 JOIN user_node_groups ug ON ug.user_id=u.id
 JOIN node_groups g ON g.id=ug.group_id AND g.enabled
 JOIN node_group_members m ON m.group_id=g.id
 JOIN nodes n ON n.id=m.node_id AND n.enabled AND n.parent_node_id IS NULL
 WHERE u.enabled AND (u.expires_at IS NULL OR u.expires_at>now());

-- The original server remains the first member and keeps its ID, agent token,
-- rule history, grants and tunnel credentials. A new server has its own row.
CREATE VIEW node_server_members AS
 SELECT COALESCE(parent_node_id,id) AS node_id,id AS server_id,server_weight AS weight FROM nodes;

CREATE VIEW server_user_nodes AS
 SELECT a.user_id,s.id AS server_id FROM user_nodes a
 JOIN nodes s ON COALESCE(s.parent_node_id,s.id)=a.node_id AND s.enabled;

CREATE VIEW node_server_endpoints AS
 SELECT s.id AS server_id,
 CASE WHEN s.tunnel_public_host NOT IN ('','0.0.0.0','::') THEN s.tunnel_public_host
      ELSE coalesce(nullif(ip.ipv4,''),nullif(ip.ipv6,''),'') END AS host
 FROM nodes s LEFT JOIN node_ip_state ip ON ip.node_id=s.id;

-- Grant one physical route only when its two logical nodes are linked. Keep
-- the original pair's token; other pairs get independently domain-separated
-- credentials bound to both agent identities and to the current link token.
CREATE VIEW server_tunnel_links AS
 SELECT l.ingress_node_id,l.egress_node_id,i.id AS ingress_server_id,e.id AS egress_server_id,
  CASE WHEN i.id=l.ingress_node_id AND e.id=l.egress_node_id THEN l.token
       ELSE encode(sha256(convert_to(concat_ws(':','server-link-v1',l.token,i.id,i.token_hash,e.id,e.token_hash),'UTF8')),'hex') END AS token
 FROM node_tunnel_links l
 JOIN nodes inode ON inode.id=l.ingress_node_id AND inode.parent_node_id IS NULL AND inode.enabled AND inode.ingress_enabled
 JOIN nodes enode ON enode.id=l.egress_node_id AND enode.parent_node_id IS NULL AND enode.enabled AND enode.tunnel_exit_enabled
 JOIN nodes i ON COALESCE(i.parent_node_id,i.id)=inode.id AND i.enabled
 JOIN nodes e ON COALESCE(e.parent_node_id,e.id)=enode.id AND e.enabled;

CREATE VIEW rule_server_routes AS
 SELECT o.rule_id,o.egress_node_id,m.server_id,o.weight*m.weight AS weight,o.role
 FROM rule_outbound_routes o
 JOIN node_server_members m ON m.node_id=o.egress_node_id
 JOIN nodes s ON s.id=m.server_id AND s.enabled;
UPDATE revision SET value=value+1;
INSERT INTO schema_version VALUES(44);
