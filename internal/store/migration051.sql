-- An exit may carry UDP business traffic through a TCP bridge next to the
-- target instead of sending native datagrams, so a throttled international
-- UDP path does not decide the rule's speed. The bridge settings live beside
-- the node's other transport options.

ALTER TABLE nodes ADD COLUMN udp_over_tcp jsonb NOT NULL DEFAULT '{}'::jsonb;

INSERT INTO schema_version VALUES(51);
