package protocol

// CurrentVersion is the configuration capability version advertised by the agent.
const CurrentVersion int32 = 47

// TunnelProofVersion exits accept the proof tunnel handshake: the ingress
// proves the shared secret with an HMAC over a timestamp and nonce instead of
// sending it, and the exit names the connection with a key-derived tag instead
// of a fixed magic. Both ends must support it; the panel keeps the legacy
// handshake for any pair that does not.
const TunnelProofVersion int32 = 47

// RuleDiagnosticVersion agents run the panel's rule Ping diagnostics
// (ControlMessage.rule_diagnostic, AgentMessage.rule_diagnostic) and report
// ICMP replies with byte counts and TTL.
const RuleDiagnosticVersion int32 = 46

// UDPOverTCPVersion exits accept NodeConfig.udp_over_tcp and carry a UDP
// target through a TCP bridge instead of native datagrams, so a throttled
// international UDP path can be avoided.
const UDPOverTCPVersion int32 = 45

// ForwardedTrafficVersion agents report the traffic they forward in each
// probe (Probe.forwarded_*) and no longer send interface counters.
const ForwardedTrafficVersion int32 = 43

// DirectionalNICVersion agents read download (rx_mbps) from
// NodeConfig.probe_rx_interfaces and upload (tx_mbps) from
// probe_tx_interfaces, so servers whose ingress and egress use different
// network cards report each direction from the right card.
const DirectionalNICVersion int32 = 44

// PanelTransportVersion agents accept ws:// and wss:// control endpoints (the
// panel URL) and probe an advertised endpoint before switching to it.
const PanelTransportVersion int32 = 42

// EnrollmentVersion agents store ControlMessage.server_credential and
// reconnect with it, so a node's join token can enrol new servers.
const EnrollmentVersion int32 = 42

// TerminalVersion agents relay ControlMessage.terminal_requests to their root
// terminal helper.
const TerminalVersion int32 = 42

// NodeServersVersion exits distinguish identical rule IDs on different ingress servers.
const NodeServersVersion int32 = 41

// IPHashVersion ingress agents can route by source IP to targets and exit peers.
const IPHashVersion int32 = 40

// ForgetRuleUsageVersion agents send rule counters only when they change and
// drop the counters of deleted rules listed in forget_rule_usage.
const ForgetRuleUsageVersion int32 = 39

// ScopedSyncErrorVersion agents advance their applied revision when every
// error names one rule or user ("rule 5: ...", "UDP rule 5: ...",
// "TLS rule 5: ...", "user 7: ..."), so the panel can fail only what an error
// names. Older agents hold the revision back on any error.
const ScopedSyncErrorVersion int32 = 38

// SourceUpdateProtocol identifies agents using the panel's commit-pinned binary distribution.
const SourceUpdateProtocol int32 = 37

const IPRecoveryProfileVersion int32 = 36

// EncryptedTunnelVersion adds durable handshake replay protection, the DTLS
// metadata envelope, and continuous Mux padding. Both endpoints must support it.
const EncryptedTunnelVersion int32 = 35

const MuxVersion int32 = 34

const ClientTCPBrutalVersion int32 = 33

const BrutalVersion int32 = 32

const DDNSInterfaceVersion int32 = 30
