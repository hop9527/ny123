-- A node's join token lets any machine running its connect command enrol as
-- a new server of that node. It is distinct from each server's own token.
ALTER TABLE nodes ADD COLUMN join_token text NOT NULL DEFAULT '',
 ADD COLUMN join_token_hash text NOT NULL DEFAULT '',
 ADD COLUMN hostname text NOT NULL DEFAULT '',
 ADD COLUMN machine_id text NOT NULL DEFAULT '',
 ADD COLUMN terminal_supported boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX nodes_join_token_hash ON nodes(join_token_hash) WHERE join_token_hash<>'';

-- Weight 0 keeps a server connected but out of forwarding.
ALTER TABLE nodes DROP CONSTRAINT nodes_server_weight_check;
ALTER TABLE nodes ADD CONSTRAINT nodes_server_weight_check CHECK (server_weight BETWEEN 0 AND 1000);
CREATE OR REPLACE VIEW rule_server_routes AS
 SELECT o.rule_id,o.egress_node_id,m.server_id,o.weight*m.weight AS weight,o.role
 FROM rule_outbound_routes o
 JOIN node_server_members m ON m.node_id=o.egress_node_id
 JOIN nodes s ON s.id=m.server_id AND s.enabled
 WHERE m.weight>0;

-- Ed25519 seed signing terminal tickets. Never part of the settings JSON.
ALTER TABLE site_settings ADD COLUMN terminal_signing_key bytea;
UPDATE revision SET value=value+1;
INSERT INTO schema_version VALUES(45);
