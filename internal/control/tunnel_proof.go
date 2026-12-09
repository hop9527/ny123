package control

import pb "github.com/nekopass/nekopass/internal/protocol"

// tunnelProofAllowed reports whether a rule may use the proof handshake.
//
// The ingress presents the credential, so it is the side that must be told
// which form to use; the exit accepts either, which makes a mixed fleet safe:
// an upgraded exit still serves an ingress that has not been told about the
// proof handshake, and an upgraded ingress keeps the legacy hello until the
// exit it dials understands the proof. Both ends therefore have to advertise
// the capability before the panel switches a rule over.
func tunnelProofAllowed(ingress, egress int32) bool {
	return ingress >= pb.TunnelProofVersion && egress >= pb.TunnelProofVersion
}
