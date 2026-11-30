package p2pnet

import (
	"fmt"

	"github.com/libp2p/go-libp2p/p2p/transport/websocket"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

// ValidateRelayAddr checks that addr names a peer reachable via a direct
// transport. It checks address syntax without resolving DNS or dialing.
func ValidateRelayAddr(addr string) error {
	ai, err := ParsePeerAddr(addr)
	if err != nil {
		return err
	}
	if len(ai.Addrs) != 1 || !dialableRelayAddr(ai.Addrs[0]) {
		return fmt.Errorf("relay %q needs a dialable transport address", addr)
	}
	return nil
}

// Check the direct transport stack, not reachability. DNSADDR is resolved by
// libp2p at dial time and need not include a transport in the input.
func dialableRelayAddr(a ma.Multiaddr) bool {
	if len(a) == 0 || manet.IsIPUnspecified(a) {
		return false
	}
	switch a[0].Protocol().Code {
	case ma.P_DNSADDR:
		return len(a) == 1
	case ma.P_IP4, ma.P_IP6, ma.P_DNS, ma.P_DNS4, ma.P_DNS6:
	default:
		return false
	}
	if len(a) < 2 || a[1].Value() == "0" {
		return false
	}
	switch a[1].Protocol().Code {
	case ma.P_TCP:
		return len(a) == 2 || (&websocket.WebsocketTransport{}).CanDial(a)
	case ma.P_UDP:
		if len(a) < 3 {
			return false
		}
		suffix := a[2:]
		if suffix[0].Protocol().Code == ma.P_QUIC_V1 {
			if len(suffix) == 1 {
				return true
			}
			suffix = suffix[1:]
			if suffix[0].Protocol().Code != ma.P_WEBTRANSPORT {
				return false
			}
		} else if suffix[0].Protocol().Code != ma.P_WEBRTC_DIRECT {
			return false
		}
		// Certificate-based UDP transports need a peer certificate hash to dial.
		for _, c := range suffix[1:] {
			if c.Protocol().Code != ma.P_CERTHASH {
				return false
			}
		}
		return len(suffix) > 1
	}
	return false
}
