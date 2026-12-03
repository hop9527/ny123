ALTER TABLE nodes ADD COLUMN probe_rx_interfaces jsonb NOT NULL DEFAULT '[]';
ALTER TABLE nodes ADD COLUMN probe_tx_interfaces jsonb NOT NULL DEFAULT '[]';
-- Keep the previous sampling for every node: one card list for both directions.
UPDATE nodes SET probe_rx_interfaces=network_interfaces,probe_tx_interfaces=network_interfaces;
INSERT INTO schema_version VALUES(49);
