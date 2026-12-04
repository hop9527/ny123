-- The status page follows each server one sampling after it reports, so a
-- node may sample every second instead of every two. The panel keeps those
-- samples in memory and writes the row less often, so a faster rate does not
-- multiply database writes.

-- The previous bound is a column check whose name depends on how the column
-- was added, so every check on this column is dropped by definition rather
-- than by name. A constraint left behind would still reject one second.
DO $$
DECLARE existing record;
BEGIN
    FOR existing IN
        SELECT conname FROM pg_constraint
        WHERE conrelid = 'nodes'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) ILIKE '%probe_interval_seconds%'
    LOOP
        EXECUTE format('ALTER TABLE nodes DROP CONSTRAINT %I', existing.conname);
    END LOOP;
END $$;

ALTER TABLE nodes ALTER COLUMN probe_interval_seconds SET DEFAULT 1;
ALTER TABLE nodes ADD CONSTRAINT nodes_probe_interval_seconds_check
    CHECK (probe_interval_seconds BETWEEN 1 AND 60);

-- Nodes that kept the previous default sample every second from now on; an
-- operator who chose another interval keeps it.
UPDATE nodes SET probe_interval_seconds = 1 WHERE probe_interval_seconds = 5;

INSERT INTO schema_version VALUES(50);
