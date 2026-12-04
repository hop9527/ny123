-- The status page shows each server one sampling after it reports, so a node
-- may sample every second instead of every two. The panel keeps one-second
-- samples in memory and writes them to the database less often, so a faster
-- sampling rate does not multiply the write load.
ALTER TABLE nodes ALTER COLUMN probe_interval_seconds SET DEFAULT 1;
ALTER TABLE nodes DROP CONSTRAINT IF EXISTS nodes_probe_interval_seconds_check;
ALTER TABLE nodes ADD CONSTRAINT nodes_probe_interval_seconds_check CHECK(probe_interval_seconds BETWEEN 1 AND 60);
-- Nodes that kept the previous default follow it: one sample per second.
UPDATE nodes SET probe_interval_seconds=1 WHERE probe_interval_seconds=5;
INSERT INTO schema_version VALUES(50);
