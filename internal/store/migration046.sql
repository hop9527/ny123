-- Keep each server's contribution for the lifetime of its logical node.
-- A removed member no longer has a nodes row, so only the owner has a FK.
CREATE TABLE node_probe_traffic_totals (
 owner_id bigint NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 server_id bigint NOT NULL,
 total_bytes numeric(38,0) NOT NULL CHECK (total_bytes >= 0),
 PRIMARY KEY (owner_id,server_id)
);

-- Hourly samples overlap the daily rollups. Backfill every remaining daily
-- row once, including older rows on servers that have stopped reporting.
INSERT INTO node_probe_traffic_totals(owner_id,server_id,total_bytes)
 SELECT COALESCE(n.parent_node_id,n.id), n.id,
        COALESCE(SUM(d.rx_bytes::numeric + d.tx_bytes),0)
 FROM nodes n
 LEFT JOIN node_probe_counters pc ON pc.node_id=n.id
 LEFT JOIN node_probe_traffic_daily d ON d.node_id=n.id
 WHERE pc.node_id IS NOT NULL OR d.node_id IS NOT NULL
 GROUP BY n.id;

INSERT INTO schema_version VALUES(46);
