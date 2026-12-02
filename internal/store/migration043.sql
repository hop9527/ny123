ALTER TABLE rules DROP CONSTRAINT rules_balance_check;
ALTER TABLE rules ADD CONSTRAINT rules_balance_check CHECK (balance IN ('random','round_robin','least_connections','ip_hash'));
ALTER TABLE node_groups DROP CONSTRAINT node_groups_strategy_check;
ALTER TABLE node_groups ADD CONSTRAINT node_groups_strategy_check CHECK (strategy IN ('random','round_robin','least_connections','ip_hash'));
INSERT INTO schema_version VALUES(43);
