-- Traffic statistics count the payload each Agent forwards (reported since
-- protocol 43) instead of network interface counters, which also counted
-- every other program on the server. The interface-based history is
-- discarded rather than mixed with forwarded traffic.
DROP TABLE node_probe_counters;
TRUNCATE node_probe_traffic_daily, node_probe_traffic_hourly, node_probe_traffic_totals;

-- The last counters each counting session (Agent process) of a server
-- reported. Traffic is the growth since the same session's previous report,
-- so restarts, stale reports and two Agents wrongly sharing one server's
-- credential neither lose traffic nor count it twice.
CREATE TABLE node_traffic_counters (
 node_id bigint NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 epoch bigint NOT NULL,
 upload_bytes bigint NOT NULL CHECK (upload_bytes >= 0),
 download_bytes bigint NOT NULL CHECK (download_bytes >= 0),
 received_at timestamptz NOT NULL,
 PRIMARY KEY (node_id, epoch)
);

INSERT INTO schema_version VALUES(47);
