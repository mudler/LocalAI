package application

import (
	"fmt"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/p2pnet"
)

const publicRelayID = "12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp"

// selectedRelayPeers resolves configuration, not DNS. AutoRelay needs one
// candidate per peer, including all its transports, not one per multiaddr.
func selectedRelayPeers(overrides []string, configured []config.P2PRelay) ([]p2pnet.AddrInfo, error) {
	addrs := overrides
	if addrs == nil {
		for _, r := range configured {
			addrs = append(addrs, r.Addr)
		}
		if len(addrs) == 0 {
			addrs = []string{"/dns4/relay.localai.io/tcp/4001/p2p/" + publicRelayID, "/dns4/relay.localai.io/udp/4001/quic-v1/p2p/" + publicRelayID}
		}
	}
	if len(addrs) == 1 && addrs[0] == "none" {
		return nil, nil
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("empty relay override")
	}
	var peers []p2pnet.AddrInfo
	index := map[p2pnet.ID]int{}
	for _, a := range addrs {
		ai, err := p2pnet.ParsePeerAddr(a)
		if err != nil {
			return nil, err
		}
		if len(ai.Addrs) == 0 {
			return nil, fmt.Errorf("missing transport in relay address %q", a)
		}
		if i, ok := index[ai.ID]; ok {
			peers[i].Addrs = append(peers[i].Addrs, ai.Addrs...)
		} else {
			index[ai.ID] = len(peers)
			peers = append(peers, *ai)
		}
	}
	return peers, nil
}
