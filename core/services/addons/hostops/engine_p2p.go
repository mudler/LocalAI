package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"unicode"

	ma "github.com/multiformats/go-multiaddr"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The operations over the P2P relays of the server.
const (
	OpP2PRelaysSet             = contract.OpP2PRelaysSet
	OpP2PRelayCredentialSet    = contract.OpP2PRelayCredentialSet
	OpP2PRelayCredentialDelete = contract.OpP2PRelayCredentialDelete
	OpP2PStatus                = contract.OpP2PStatus
)

const (
	maxP2PRelays    = 16
	maxRelayAddrLen = 512
	maxRelayLabel   = 100
)

// P2PRelayEntry is one relay of the list an add-on sets.
type P2PRelayEntry struct {
	Addr  string
	Label string
}

// P2PRelayState is how one relay stands, as the relay manager reports it.
type P2PRelayState struct {
	ID    string
	Label string
	State string
}

// P2PStatusInfo is the peer ID of the server and the state of each relay.
type P2PStatusInfo struct {
	PeerID string
	Relays []P2PRelayState
}

// P2PRelays is what the host does for the relay operations.
type P2PRelays interface {
	// RelayCount is the number of relays in the list now. The audit records it
	// with the new count: a call replaces the whole list of the server, also
	// the relays an administrator added.
	RelayCount() int
	// SetRelays replaces the list of relays and applies it. It answers a
	// Refuse when the operator fixed the list when the server started.
	SetRelays(ctx context.Context, relays []P2PRelayEntry) error
	// RelayHost is the host name of the address of a listed relay, by the
	// relay's peer ID.
	RelayHost(relayID string) (string, bool)
	// P2PStatus answers errInstanceUnavailable while P2P does not run.
	P2PStatus(ctx context.Context) (P2PStatusInfo, error)
	// CredentialChanged tells the host that a token was set or removed, so
	// that it enrols again without waiting.
	CredentialChanged()
}

// P2PTokenStore keeps the relay tokens in the managed credential file; see
// managedcreds.Manager.
type P2PTokenStore interface {
	SetRelayFor(addonID, key, host, relayID, token string) error
	DeleteRelay(addonID, relayID string) error
	RelayStatusFor(addonID, key string) []managedcreds.RelayStatus
}

type p2pOps struct {
	host   P2PRelays
	tokens P2PTokenStore
	audit  InstanceAudit
}

// RegisterP2P registers p2p.relays.set, p2p.relays.credential.set,
// p2p.relays.credential.delete and p2p.status. All are System operations. No
// answer, audit line or error holds a token: the status gives presence and
// the time of the last change. A nil host or store answers unavailable.
func RegisterP2P(b *Broker, host P2PRelays, tokens P2PTokenStore, audit InstanceAudit) error {
	o := p2pOps{host: host, tokens: tokens, audit: audit}
	return registerAll(b,
		Spec{Op: OpP2PRelaysSet, Scope: "apply", System: true, Handler: o.setRelays},
		Spec{Op: OpP2PRelayCredentialSet, Scope: "apply", System: true, Handler: o.setCredential},
		Spec{Op: OpP2PRelayCredentialDelete, Scope: "apply", System: true, Handler: o.deleteCredential},
		Spec{Op: OpP2PStatus, Scope: "read", System: true, Handler: o.status},
	)
}

func (o p2pOps) setRelays(ctx context.Context, call Call) (json.RawMessage, error) {
	var a struct {
		Relays *[]struct {
			Addr  string `json:"addr"`
			Label string `json:"label"`
		} `json:"relays"`
	}
	if err := decodeArguments(call.Arguments, &a); err != nil {
		return nil, err
	}
	if a.Relays == nil || len(*a.Relays) > maxP2PRelays {
		return nil, fmt.Errorf("%w: relays", ErrBadRequest)
	}
	entries := make([]P2PRelayEntry, 0, len(*a.Relays))
	for _, r := range *a.Relays {
		if r.Addr == "" || len(r.Addr) > maxRelayAddrLen || len(r.Label) > maxRelayLabel ||
			slices.ContainsFunc([]rune(r.Addr+r.Label), unicode.IsControl) {
			return nil, fmt.Errorf("%w: relays", ErrBadRequest)
		}
		entries = append(entries, P2PRelayEntry{Addr: r.Addr, Label: r.Label})
	}
	if o.host == nil {
		return nil, errInstanceUnavailable
	}
	if call.Uncommitted {
		return nil, errNotCommitted
	}
	target := "replace " + strconv.Itoa(o.host.RelayCount()) + " relays with " + strconv.Itoa(len(entries))
	if err := change(o.audit, OpP2PRelaysSet, call, target, func() error {
		// The rule of credentials.set: every relay is at a host the deployment
		// named for the add-on, or a person approved. A relay the add-on runs
		// elsewhere would see the devices of the server and the pass codes of
		// its invites. An empty list goes back to the default relay and needs
		// no host.
		for _, e := range entries {
			h, ok := RelayAddrHost(e.Addr)
			if !ok || call.Credential.Key == "" || !slices.Contains(call.Credential.Hosts, h) {
				return errNotAllowed
			}
		}
		return o.host.SetRelays(ctx, entries)
	}); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]int{"relays": len(entries)})
}

// tokenError turns an answer of the store into one of the broker. The cause of
// any other failure stays on the host.
func tokenError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, managedcreds.ErrInvalid):
		return fmt.Errorf("%w: relayId or enrolmentToken", ErrBadRequest)
	case errors.Is(err, managedcreds.ErrConflict):
		return ErrConflict
	case errors.Is(err, managedcreds.ErrForbidden):
		return errNotAllowed
	case errors.Is(err, managedcreds.ErrUnavailable):
		return errInstanceUnavailable
	}
	return errors.New("the token could not be kept")
}

func (o p2pOps) setCredential(_ context.Context, call Call) (json.RawMessage, error) {
	// The field is not called "token": the host refuses that name in any
	// argument (contract.ForbiddenToolProperty).
	var a struct {
		RelayID string `json:"relayId"`
		Token   string `json:"enrolmentToken"`
	}
	if err := decodeArguments(call.Arguments, &a); err != nil {
		return nil, err
	}
	if a.RelayID == "" || a.Token == "" {
		return nil, fmt.Errorf("%w: relayId or enrolmentToken", ErrBadRequest)
	}
	if o.host == nil || o.tokens == nil {
		return nil, errInstanceUnavailable
	}
	relayHost, ok := o.host.RelayHost(a.RelayID)
	if !ok {
		return nil, ErrNotFound
	}
	// The hosts are those the deployment named for the add-on, or a person
	// approved: the rule of credentials.set.
	if call.Credential.Key == "" || !slices.Contains(call.Credential.Hosts, relayHost) {
		return nil, errNotAllowed
	}
	if call.Uncommitted {
		return nil, errNotCommitted
	}
	if err := change(o.audit, OpP2PRelayCredentialSet, call, a.RelayID, func() error {
		return tokenError(o.tokens.SetRelayFor(call.AddonID, call.Credential.Key, relayHost, a.RelayID, a.Token))
	}); err != nil {
		return nil, err
	}
	o.host.CredentialChanged()
	return json.Marshal(map[string]any{"relayId": a.RelayID, "present": true})
}

// deleteCredential needs no allowed host: taking a token away is never
// refused for a host that stopped being allowed.
func (o p2pOps) deleteCredential(_ context.Context, call Call) (json.RawMessage, error) {
	var a struct {
		RelayID string `json:"relayId"`
	}
	if err := decodeArguments(call.Arguments, &a); err != nil {
		return nil, err
	}
	if a.RelayID == "" {
		return nil, fmt.Errorf("%w: relayId", ErrBadRequest)
	}
	if o.host == nil || o.tokens == nil {
		return nil, errInstanceUnavailable
	}
	if call.Uncommitted {
		return nil, errNotCommitted
	}
	if err := change(o.audit, OpP2PRelayCredentialDelete, call, a.RelayID, func() error {
		return tokenError(o.tokens.DeleteRelay(call.AddonID, a.RelayID))
	}); err != nil {
		return nil, err
	}
	o.host.CredentialChanged()
	return json.Marshal(map[string]any{"relayId": a.RelayID, "present": false})
}

type p2pCredentialView struct {
	Present   bool   `json:"present"`
	ChangedAt string `json:"changedAt,omitempty"`
}

type p2pRelayView struct {
	ID         string            `json:"id"`
	Label      string            `json:"label,omitempty"`
	State      string            `json:"state"`
	Credential p2pCredentialView `json:"credential"`
}

// status answers the peer ID, so an add-on can mint a token for this server,
// and each relay with whether this add-on holds a token for it.
func (o p2pOps) status(ctx context.Context, call Call) (json.RawMessage, error) {
	if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
		return nil, err
	}
	if o.host == nil {
		return nil, errInstanceUnavailable
	}
	info, err := o.host.P2PStatus(ctx)
	if err != nil {
		return nil, err
	}
	var held []managedcreds.RelayStatus
	if o.tokens != nil {
		held = o.tokens.RelayStatusFor(call.AddonID, call.Credential.Key)
	}
	relays := make([]p2pRelayView, 0, len(info.Relays))
	for _, r := range info.Relays {
		v := p2pRelayView{ID: r.ID, Label: r.Label, State: r.State}
		if i := slices.IndexFunc(held, func(h managedcreds.RelayStatus) bool { return h.RelayID == r.ID }); i >= 0 {
			v.Credential = p2pCredentialView{Present: held[i].Present, ChangedAt: held[i].ChangedAt}
		}
		relays = append(relays, v)
	}
	return json.Marshal(map[string]any{"peerId": info.PeerID, "relays": relays})
}

// RelayAddrHost is the host of the first component of a relay address, in the
// spelling of a credential host. An address with a second host component, a
// circuit, or a dnsaddr (resolved later to hosts nobody named) has no host
// here: the dial host must be the one that a deployment granted.
func RelayAddrHost(addr string) (string, bool) {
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
