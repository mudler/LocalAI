package application

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	ma "github.com/multiformats/go-multiaddr"
)

// p2pCredentialSource gives the relay manager the enrolment token an add-on
// set for a relay. The token lives in the managed credential file and nowhere
// else: the manager asks for it each time it enrols and never keeps it. rt is
// the runtime whose relay manager asks.
type p2pCredentialSource struct {
	a  *Application
	rt *p2pRuntime
}

// RelayCredential implements p2prelaymgr.CredentialSource. It answers false
// when no add-on holds a token for the relay, or when the add-on that set it
// was removed, turned off or lost the grant or the host.
func (s p2pCredentialSource) RelayCredential(_ context.Context, relayID string) (string, bool) {
	if s.a == nil || s.a.addonCredentials == nil || s.rt == nil {
		return "", false
	}
	// The manager dials the list it was built on, which may not be the list
	// now: a token bound to the host of the list now must not go to an
	// address of the old one. The list is read once, so the check and the
	// host below are of the same list; a change after the read only gates
	// the next call.
	relays := s.a.p2pRelays()
	if !s.a.p2p().relaysApplied(s.rt, relays) {
		return "", false
	}
	// The host is the one of the relay's address now. A token set for a relay
	// at one host is not sent to the same peer ID listed at another.
	host, ok := relayHostIn(relays, relayID)
	if !ok {
		return "", false
	}
	return s.a.addonCredentials.RelayToken(relayID, host)
}

// addonP2PHost is what the relay operations of an add-on do on this server.
type addonP2PHost struct{ a *Application }

// SetRelays replaces the relay list of the p2p_relays setting and restarts the
// P2P host once for it, through the path of the relay API. A list set here is
// explicit configuration, so the default relay is no longer used. A relay
// list that the operator gave with a flag or an environment variable wins.
func (h addonP2PHost) SetRelays(_ context.Context, entries []hostops.P2PRelayEntry) error {
	cfg := h.a.ApplicationConfig()
	if cfg.P2PRelayOverrides != nil {
		return hostops.Refuse("the relays were set when the server started; they take precedence")
	}
	relays := make([]config.P2PRelay, 0, len(entries))
	for _, e := range entries {
		ai, err := p2pnet.ParsePeerAddr(e.Addr)
		if err != nil || len(ai.Addrs) == 0 || p2pnet.ValidateRelayAddr(e.Addr) != nil {
			return fmt.Errorf("%w: relays", hostops.ErrBadRequest)
		}
		relays = append(relays, config.P2PRelay{ID: ai.ID.String(), Addr: e.Addr, Label: e.Label})
	}
	if err := config.ValidateP2PRelays(relays); err != nil {
		return fmt.Errorf("%w: relays", hostops.ErrBadRequest)
	}
	n := h.a.p2p()
	n.relaySetMu.Lock()
	defer n.relaySetMu.Unlock()
	if config.P2PRelaysEqual(h.a.p2pRelays(), relays) {
		return nil
	}
	// From this save on, the list differs from the one the running relay
	// manager was built on, and no token is served until a start adopts it.
	if err := h.a.saveP2PRelays(relays); err != nil {
		return err
	}
	h.dropStaleTokens()
	h.a.p2p().restartForRelays()
	return nil
}

// dropStaleTokens removes the relay tokens whose relay left the list or now
// has another host. A failure is logged only: RelayCredential checks the host
// each time, so a token that stays is not used.
func (h addonP2PHost) dropStaleTokens() {
	if h.a.addonCredentials == nil {
		return
	}
	hosts := map[string]string{}
	for _, r := range h.a.p2pRelays() {
		if host, ok := relayAddrHost(r.Addr); ok {
			hosts[r.ID] = host
		}
	}
	n, err := h.a.addonCredentials.DropRelaysWhere(func(relayID, host string) bool { return hosts[relayID] == host })
	if err != nil {
		xlog.Warn("Could not remove the relay tokens of relays that changed", "error", err)
	} else if n > 0 {
		xlog.Info("Removed the relay tokens of relays that left the list or changed host", "count", n)
	}
}

// RelayCount is the number of relays of the list now.
func (h addonP2PHost) RelayCount() int { return len(h.a.p2pRelays()) }

// RelayHost is the host name in the address of a relay of the list: a name,
// or an address in the spelling of a credential host.
func (h addonP2PHost) RelayHost(relayID string) (string, bool) {
	return relayHostIn(h.a.p2pRelays(), relayID)
}

// relayHostIn is the host of the relay relayID in relays.
func relayHostIn(relays []config.P2PRelay, relayID string) (string, bool) {
	for _, r := range relays {
		if r.ID != relayID {
			continue
		}
		host, ok := relayAddrHost(r.Addr)
		return host, ok
	}
	return "", false
}

// relayAddrHost is the host of the first component of a relay address. An
// address with a second host component, a circuit, or a dnsaddr (resolved
// later to hosts nobody named) has no host here: the dial host must be the one
// that a deployment granted.
func relayAddrHost(addr string) (string, bool) {
	m, err := ma.NewMultiaddr(addr)
	if err != nil || len(m) == 0 {
		return "", false
	}
	hostCodes := []int{ma.P_DNS, ma.P_DNS4, ma.P_DNS6, ma.P_DNSADDR, ma.P_IP4, ma.P_IP6, ma.P_IP6ZONE}
	for _, c := range m[1:] {
		if c.Protocol().Code == ma.P_CIRCUIT || slices.Contains(hostCodes, c.Protocol().Code) {
			return "", false
		}
	}
	first := m[0]
	switch first.Protocol().Code {
	case ma.P_DNS, ma.P_DNS4, ma.P_DNS6, ma.P_IP4:
		return contract.NormalizeCredentialHost(first.Value())
	case ma.P_IP6:
		return contract.NormalizeCredentialHost("[" + first.Value() + "]")
	}
	return "", false
}

// P2PStatus gives the peer ID of the running host and the state of each relay.
func (h addonP2PHost) P2PStatus(context.Context) (hostops.P2PStatusInfo, error) {
	rt, _ := h.a.p2p().runtime()
	if rt == nil || rt.host == nil {
		return hostops.P2PStatusInfo{}, errors.New("P2P does not run")
	}
	info := hostops.P2PStatusInfo{PeerID: rt.host.ID().String()}
	for _, r := range rt.relayList() {
		info.Relays = append(info.Relays, hostops.P2PRelayState{ID: r.ID, Label: r.Label, State: r.State})
	}
	return info, nil
}

// CredentialChanged has the relay manager enrol again, so a token that was
// just set is used, or one that was removed is dropped, without a wait.
func (h addonP2PHost) CredentialChanged() {
	if rt, _ := h.a.p2p().runtime(); rt != nil && rt.relays != nil {
		rt.relays.Resync()
	}
}

// registerAddonP2POps registers the relay operations: p2p.relays.set,
// p2p.relays.credential.set, p2p.relays.credential.delete and p2p.status.
func (a *Application) registerAddonP2POps(b *hostops.Broker) error {
	var audit hostops.InstanceAudit
	if g := a.addonGrants; g != nil && g.audit != nil {
		audit = func(op, addonID, target, operationID, outcome string) error {
			events := map[string]string{
				hostops.OpP2PRelaysSet:             hostgrants.AuditP2PRelaysSet,
				hostops.OpP2PRelayCredentialSet:    hostgrants.AuditP2PCredentialSet,
				hostops.OpP2PRelayCredentialDelete: hostgrants.AuditP2PCredentialDelete,
			}
			// The target is a count or a relay ID, never a token. No By: a
			// System operation is recorded with a zero actor.
			return g.audit.Append(hostgrants.AuditEntry{Event: events[op], AddonID: addonID, Ops: []string{op}, Target: target, OperationID: operationID, Reason: outcome})
		}
	}
	var tokens hostops.P2PTokenStore
	if a.addonCredentials != nil {
		tokens = a.addonCredentials
	}
	return hostops.RegisterP2P(b, addonP2PHost{a}, tokens, audit)
}
