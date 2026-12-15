package contract

import "slices"

// P2PRelaysFeatureLevel is the feature level of the operations over the P2P
// relays of the server. It adds no manifest field. An add-on that cannot work
// without them declares the level, so an older host refuses to install it.
const P2PRelaysFeatureLevel uint64 = 34

// The operations over the relays this server uses for P2P.
const (
	// OpP2PRelaysSet replaces the list of relays.
	OpP2PRelaysSet = "p2p.relays.set"
	// OpP2PRelayCredentialSet stores the token this server presents to one relay.
	OpP2PRelayCredentialSet = "p2p.relays.credential.set"
	// OpP2PRelayCredentialDelete removes that token.
	OpP2PRelayCredentialDelete = "p2p.relays.credential.delete"
	// OpP2PStatus reads the peer ID of this server and the state of each relay.
	OpP2PStatus = "p2p.status"
)

// CredentialSetOps are the operations bound to the hosts the deployment named
// for the add-on (capabilities.credentialHosts, or the preinstall entry), or a
// person approved: those that store a secret for a host, and the relay list,
// whose relays must be at such a host. Holding any of them makes those hosts
// count.
var CredentialSetOps = []string{CredentialSetOp, OpP2PRelayCredentialSet, OpP2PRelaysSet}

// IsCredentialSetOp reports whether op is one of CredentialSetOps.
func IsCredentialSetOp(op string) bool { return slices.Contains(CredentialSetOps, op) }
