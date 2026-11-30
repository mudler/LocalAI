package p2ppair

import (
	"context"
	"slices"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// Routes are the ways a paired device reaches the server now: the lists of
// an invite link, without the code and the pass. A device asks for them
// while it is connected, so it can still find the server after a relay
// reservation moves or an address changes.
type Routes struct {
	// Addrs are the direct addresses: public ones, then local network ones,
	// as in a link.
	Addrs []ma.Multiaddr
	// Relays are the relays that carry data for a paired device: the gated
	// relays the server knows and any still-authorized open invite carriers.
	Relays []peer.AddrInfo
	// Hints are public relays for hole punch coordination, as in a link.
	Hints []peer.AddrInfo
}

// Routes returns the current routes to the server for the device of peer p.
// They are those of a link minted now with relays "auto": the direct
// addresses, every gated relay the server knows and the hints. That is more
// than the device's invite named when the invite chose its relays or named
// none: the server's gated relays are not secret from a paired device. The
// local network addresses are left out when the invite of the device left
// them out (MintRequest.OmitLANAddrs).
func (s *Service) Routes(ctx context.Context, p peer.ID) (Routes, error) {
	device, err := s.routePolicy(ctx, p)
	if err != nil {
		return Routes{}, err
	}
	relays, err := s.selectRelays(ctx, MintRequest{Relays: RelayAuto})
	if err != nil {
		return Routes{}, err
	}
	// Refresh may change a transport, but must not turn a hint or an old
	// invite into authorization for a new open carrier.
	var permittedHints []string
	if !device.OmitOpenRelays && device.InviteID != "" {
		inv, err := s.st.GetInvite(ctx, device.InviteID)
		if err != nil {
			return Routes{}, err
		}
		if !inv.OmitOpenRelays {
			permittedHints = inv.HintPeerIDs
		}
		if !inv.OmitOpenRelays && s.cfg.Relays != nil {
			for _, c := range s.cfg.Relays.Relays(ctx) {
				if len(relays) >= maxLinkRelays {
					break
				}
				if c.Open && slices.Contains(inv.OpenRelayIDs, c.ID) {
					relays = append(relays, c)
				}
			}
		}
	}
	var r Routes
	r.Addrs, _ = s.directAddrs(device.OmitLANAddrs)
	r.Relays, _ = relayInfos(relays)
	if len(permittedHints) > 0 {
		r.Hints = s.relayHints(ctx, r.Relays, permittedHints)
	}
	return r, nil
}

func (s *Service) routePolicy(ctx context.Context, p peer.ID) (Device, error) {
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		return Device{}, err
	}
	for _, d := range devs {
		if d.PeerID == p.String() && d.Status() == DeviceActive {
			return d, nil
		}
	}
	return Device{}, nil
}
