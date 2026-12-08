-- An exit may publish a UDP tunnel on the same host and port as its TCP one.
-- TCP and UDP listen sockets do not collide, so UDP rules reach the second
-- transport without a second address: their tunnel_protocol is a UDP one and
-- this column says which transport the exit serves over UDP. Empty keeps the
-- older layout, where a UDP tunnel_protocol alone is the UDP tunnel.

ALTER TABLE nodes ADD COLUMN tunnel_udp_protocol text NOT NULL DEFAULT '';

INSERT INTO schema_version VALUES(52);
