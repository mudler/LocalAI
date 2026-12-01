package p2pnet

import (
	"context"
	"fmt"
	"slices"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
)

// RelayControl connects a dial-only host with the device's identity to a
// named relay. The fresh peerstore and connection pool are intentional: a
// pass must not go over a cached connection, a DHT route, or a transport
// learned from an invite instead of the selected operator addresses.
// The caller closes the host when it finishes presenting the pass.
func (n *Host) RelayControl(ctx context.Context, r AddrInfo) (host.Host, error) {
	if n.fixedRelays {
		i := slices.IndexFunc(n.static, func(s AddrInfo) bool { return s.ID == r.ID })
		if i < 0 {
			return nil, fmt.Errorf("relay not selected")
		}
		r = n.static[i]
	}
	if len(r.Addrs) == 0 {
		return nil, fmt.Errorf("relay has no address")
	}
	h, err := libp2p.New(libp2p.Identity(n.h.Peerstore().PrivKey(n.ID())), libp2p.NoListenAddrs, libp2p.DisableRelay())
	if err != nil {
		return nil, err
	}
	if err = h.Connect(ctx, r); err != nil {
		_ = h.Close()
		return nil, err
	}
	return h, nil
}

// ExistingRelayConn prevents a control exchange from redialing using
// addresses learned by identify if the selected connection goes away.
func ExistingRelayConn(ctx context.Context) context.Context {
	return network.WithNoDial(ctx, "selected relay connection")
}
