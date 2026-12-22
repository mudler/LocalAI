package application

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/p2pagent"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2ppair"
	"github.com/mudler/LocalAI/core/services/p2pshare"
	"github.com/mudler/LocalAI/core/services/p2prelay"

	"github.com/mudler/LocalAI/core/services/p2psharing"
	"github.com/mudler/LocalAI/core/services/p2psplit"
	"github.com/mudler/LocalAI/core/services/tunnel"
	"github.com/mudler/LocalAI/internal"
	ma "github.com/multiformats/go-multiaddr"
)

// redeemPath is the one route an unpaired peer may call, over P2P only.
const redeemPath = "/api/p2p/redeem"

// routesPath gives a paired device the current routes to the server. It is
// served over P2P only, like redeemPath.
const routesPath = "/api/p2p/routes"

// groupSharesPath tells a paired device what its sharing groups share with
// it. It is served over P2P only, like routesPath.
const groupSharesPath = "/api/p2p/groups/shares"

// p2pReloadInterval is how often a running host reloads its allowlist and the
// pending invites from the store. Another frontend may pair or revoke a
// device, and an invite may expire; a broadcast makes most changes faster.
const p2pReloadInterval = 30 * time.Second

// p2pNet is the P2P layer of the server. It runs at most one host, in the mode
// of the p2p_mode setting:
//
//   - off: nothing runs.
//   - connect: a host that dials out and accepts nobody: no listen address, no
//     gate entries, no listener.
//   - share: a host with an allowlist of the paired devices, the pairing
//     service, the relay manager, the HTTP server over ProtoHTTP, and the
//     in-process relay for paired devices while the host is publicly
//     reachable.
//
// Distributed mode: one frontend runs the host of an identity (frontends with
// separate identities each run their own), and the ones that share it forward
// to it. Devices and invites live in the shared store, and a running host
// reloads its allowlist from it on a broadcast and every 30 seconds.
type p2pNet struct {
	app *Application

	mu      sync.Mutex
	rt      *p2pRuntime
	mode    config.P2PMode
	lastErr string
	// closed is set when the application shuts down; nothing starts after.
	closed bool

	handlers atomic.Pointer[p2pHandlers]
	// tunnel serves the tunnel streams of the workers that joined over P2P.
	tunnel atomic.Pointer[P2PTunnelHandler]

	// tunnels are the forwarders of the remotes over P2P.
	tunnels p2pTunnels

	// groups are the sharing groups, built on first use.
	groups p2pGroups

	// relayFactory builds the relay manager; nil when this build has none
	// (relay operations then answer 503).
	relayFactory func(relayManagerConfig) (relayManager, error)
	newHost      func(context.Context, p2pnet.Config) (*p2pnet.Host, error)
	// restartHook replaces restart for a change of the relays, in tests.
	restartHook func() error
	// relayMu guards appliedRelays, appliedBy and appliedDirty.
	relayMu sync.Mutex
	// appliedRelays is the relay list, as relayDials, that the relay manager
	// of the runtime appliedBy was built on: the addresses it dials. A token
	// is served only while the list of the setting is still that list (see
	// relaysApplied). appliedBy is nil while no runtime manages relays.
	appliedRelays []relayDial
	appliedBy     *p2pRuntime
	// appliedDirty is set when the manager of appliedBy saved a list of its
	// own (the relay API): it may then dial addresses that no start read.
	appliedDirty bool
	// relaySetMu serialises the replacement of the relay list by add-ons.
	relaySetMu sync.Mutex
	// reloadInterval overrides p2pReloadInterval in tests.
	reloadInterval time.Duration
	// isLANAddr overrides p2pnet.IsLANAddr in tests, which have no private
	// address to listen on.
	isLANAddr func(p2pnet.Multiaddr) bool
	// nodeRegistry overrides the node registry of distributed mode in tests.
	nodeRegistry splitNodeRegistry
	// identityLockDB is the database on which a host holds the lock of its
	// peer identity; nil uses the database of distributed mode, and no
	// database (standalone) takes no lock.
	identityLockDB func() *gorm.DB
	// verifyIdentityLock, identityCheckInterval and identityRetryBase
	// override the check of the identity lock and its timing in tests.
	verifyIdentityLock func(*advisorylock.HeldLock, context.Context) bool
	// tryIdentityLock takes the lock in tests; onIdentityLockLost hears of a
	// host stopped for a lost lock, with the error it shows.
	tryIdentityLock       func(context.Context, *advisorylock.HeldLock) (bool, error)
	onIdentityLockLost    func(lastErr string)
	identityCheckInterval time.Duration
	identityRetryBase     time.Duration
	// identityRetry starts P2P again while another frontend holds the
	// identity; identityRetryDelay is its current delay.
	identityRetry      *time.Timer
	identityRetryDelay time.Duration

	// cluster is set on a distributed frontend; clusterSubs are its
	// subscriptions.
	cluster     atomic.Pointer[p2pCluster]
	clusterSubs []messaging.Subscription
	// owner caches which frontend runs the identity of this one.
	owner p2pOwnerCache
	// owned is the identity this frontend is recorded to run.
	owned atomic.Pointer[p2pnet.ID]
	// waitingForIdentity is set while another frontend holds the identity.
	waitingForIdentity bool
}

const (
	p2pIdentityCheckInterval = 15 * time.Second
	p2pIdentityRetryBase     = 10 * time.Second
	p2pIdentityRetryMax      = 5 * time.Minute
)

// p2pHandlers are the HTTP handlers served over P2P.
type p2pHandlers struct {
	main http.Handler
	// only serves the routes that exist over P2P alone.
	only http.Handler
}

// p2pRuntime is one running host and what hangs on it.
type p2pRuntime struct {
	net  *p2pNet
	mode config.P2PMode
	cfg  config.P2PSettings

	// Unmanaged (built-in or flag/env) candidates have no gating metadata.
	openCarriers []p2pnet.AddrInfo
	manageRelays bool
	host         *p2pnet.Host
	gate         *p2pnet.Allowlist
	pair         *p2ppair.Service
	relays       relayManager
	split        *p2psplit.Manager
	srv          *http.Server
	sub          messaging.Subscription
	limit        *globalLimiter
	lan          *lanSessions
	// signInLimit counts wrong device credentials per peer only. A paired
	// peer's identity is proven by the connection, so a source bucket
	// (shared by every peer behind one relay or NAT) would only let one
	// peer lock the others out of sign-in and redeem.
	signInLimit p2ppair.Limiter
	// agentChat serves the chats with the agents shared with paired peers.
	agentChat *p2pagent.Server
	// center is the sharing center (see p2pnet_sharing.go); nil without a
	// data path. leases holds the workers this instance lends, borrowed the
	// ones it uses, shareClient asks the peers what they share.
	center      atomic.Pointer[p2psharing.Center]
	leases      *p2psharing.LeaseBook
	borrowed    *borrowBook
	shareClient *p2psharing.Client

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// idLock is held while the host runs, in distributed mode, so that two
	// frontends never run one peer identity (see lockIdentity).
	idLock *advisorylock.HeldLock
	p2pOwnerFields

	// peers is the paired set as last loaded into the gate.
	peersMu sync.Mutex
	peers   map[p2pnet.ID]struct{}
	// workers are the paired peers that redeemed a worker invite.
	workers map[p2pnet.ID]struct{}
	// sharers are the paired devices and remote servers that may open a
	// file share stream (see startFiles).
	sharers map[p2pnet.ID]struct{}
	// files are the folder shares this instance offers, and fileClient pulls
	// the ones it mounts; both are nil without a data path.
	files      *p2pshare.Manager
	fileClient *p2pshare.Client
	// reservers are the paired peers that may reserve on the in-process
	// relay (see reservesOnRelay).
	reservers map[p2pnet.ID]struct{}
	// nodeRelays is the relay admission of the backend nodes that serve
	// split workers, by node ID, as last loaded (see splitRelayCandidates).
	nodeRelays map[string]splitRelayCandidate
	// pending is the number of pending invites as last loaded.
	pending atomic.Int32

	relayMu sync.Mutex
	inproc  io.Closer
	reason  string

	touchMu sync.Mutex
	touched map[p2pnet.ID]time.Time
}

func (a *Application) p2p() *p2pNet {
	a.p2pNetOnce.Do(func() {
		a.p2pNet = &p2pNet{app: a, relayFactory: newRelayManager, newHost: p2pnet.New}
		a.p2pNet.tunnels.n = a.p2pNet
	})
	return a.p2pNet
}

// P2P returns the P2P layer as the HTTP handlers see it.
func (a *Application) P2P() p2papi.Service { return a.routedP2P() }

// P2PEnabled reports whether the P2P layer runs in mode connect or share,
// here or on the frontend that runs the shared identity. A mode that failed to
// start reads as off.
func (a *Application) P2PEnabled() bool {
	n := a.p2p()
	if _, mode := n.runtime(); mode != config.P2PModeOff && mode != "" {
		return true
	}
	// The cached owner record only: no request to the owner.
	instance, _, err := n.route(context.Background())
	return err == nil && instance != ""
}

// StartP2PNet starts the P2P layer in the mode of the settings. Mode off
// starts nothing. An error leaves the layer off; the status reports it.
func (a *Application) StartP2PNet() error { return a.p2p().restart() }

// RestartP2PNet stops the P2P layer and starts it again with the current
// settings. The settings endpoint calls it when a P2P setting changes.
func (a *Application) RestartP2PNet() error { return a.p2p().restart() }

// StopP2PNet stops the P2P layer for good; the application calls it when it
// shuts down.
func (a *Application) StopP2PNet() { a.p2p().stop() }

// P2PTunnelHandler serves one stream of the cluster tunnel that a worker
// opened over P2P, for one lane.
type P2PTunnelHandler func(ctx context.Context, conn net.Conn, lane tunnel.Lane)

// ServeP2PTunnels sets the handler of the tunnel streams of workers over P2P.
// The host listens for them in mode share on a distributed frontend; until
// this is called, a stream is refused as by a frontend that is starting.
func (a *Application) ServeP2PTunnels(h P2PTunnelHandler) {
	a.p2p().tunnel.Store(&h)
}

// IsWorkerPeer reports whether peer is a device of kind worker that is paired
// with this server and not revoked. It is false outside mode share.
func (a *Application) IsWorkerPeer(_ context.Context, peer string) bool {
	rt, mode := a.p2p().runtime()
	if rt == nil || mode != config.P2PModeShare {
		return false
	}
	p, err := p2pnet.DecodePeerID(peer)
	if err != nil {
		return false
	}
	return rt.worker(p)
}

// ServeP2PHTTP sets the handlers served over P2P in mode share: main is the
// application's HTTP handler, which only paired peers reach; only serves the
// routes that exist over P2P alone: POST /api/p2p/redeem, to any admitted
// peer, and GET /api/p2p/routes and POST /api/p2p/device/session, to paired
// peers. Until it is called,
// requests over P2P get 503.
func (a *Application) ServeP2PHTTP(main, only http.Handler) {
	a.p2p().handlers.Store(&p2pHandlers{main: main, only: only})
}

// CheckP2PMode checks a requested p2p_mode against this server: share needs
// authentication, and any mode but off needs a place to keep the identity.
func (a *Application) CheckP2PMode(requested string) error {
	mode, _, err := config.ResolveP2PMode(requested, a.AuthDB() != nil)
	if err != nil || mode == config.P2PModeOff {
		return err
	}
	cfg := a.ApplicationConfig()
	_, err = config.ResolveP2PIdentityPath(cfg.P2P.IdentityPath, cfg.DataPath)
	return err
}

// relayDial is what a relay manager dials for one relay of the list. The
// label is left out: it changes nothing that is sent.
type relayDial struct{ id, addr string }

// relayDials is the list as a relay manager dials it, in a stable order.
func relayDials(relays []config.P2PRelay) []relayDial {
	out := make([]relayDial, 0, len(relays))
	for _, r := range relays {
		out = append(out, relayDial{id: r.ID, addr: r.Addr})
	}
	slices.SortFunc(out, func(a, b relayDial) int {
		return cmp.Or(strings.Compare(a.id, b.id), strings.Compare(a.addr, b.addr))
	})
	return out
}

// setAppliedRelays records that the relay manager of rt is built on relays.
// The caller passes the very list the manager loads, so the record cannot
// differ from what it dials, whatever changed the setting meanwhile.
func (n *p2pNet) setAppliedRelays(rt *p2pRuntime, relays []config.P2PRelay) {
	n.relayMu.Lock()
	defer n.relayMu.Unlock()
	n.appliedRelays, n.appliedBy, n.appliedDirty = relayDials(relays), rt, false
}

// clearAppliedRelays records that no relay manager runs. Nothing asks for a
// token then, and only a later start that builds a relay manager records a
// list again. Every stop and every start calls it, under n.mu.
func (n *p2pNet) clearAppliedRelays() {
	n.relayMu.Lock()
	defer n.relayMu.Unlock()
	n.appliedRelays, n.appliedBy, n.appliedDirty = nil, nil, false
}

// relaysSavedBy records that the relay manager of rt saves relays. When that
// is not the list it was built on, it now holds addresses no start read.
func (n *p2pNet) relaysSavedBy(rt *p2pRuntime, relays []config.P2PRelay) {
	n.relayMu.Lock()
	defer n.relayMu.Unlock()
	if rt == n.appliedBy && !slices.Equal(n.appliedRelays, relayDials(relays)) {
		n.appliedDirty = true
	}
}

// relaysApplied reports that the relay manager of rt dials what current, a
// list read once by the caller, says: rt runs, its manager saved no list of
// its own, and current is the list it was built on. A nil rt stands for the
// runtime that runs, whichever it is.
func (n *p2pNet) relaysApplied(rt *p2pRuntime, current []config.P2PRelay) bool {
	want := relayDials(current)
	n.relayMu.Lock()
	defer n.relayMu.Unlock()
	return n.appliedBy != nil && (rt == nil || rt == n.appliedBy) && !n.appliedDirty && slices.Equal(n.appliedRelays, want)
}

// relaysPending reports that the relay manager that runs does not dial the
// relay list as it is now (or that none runs): no token may be given until a
// start adopted the list.
func (n *p2pNet) relaysPending() bool {
	return !n.relaysApplied(nil, n.app.p2pRelays())
}

// restartForRelays restarts the host after the relay set changed: its static
// relays are fixed when it starts. It runs apart from the caller, so a request
// is not cut by its own restart.
func (n *p2pNet) restartForRelays() {
	restart := n.restart
	if n.restartHook != nil {
		restart = n.restartHook
	}
	go func() {
		if err := restart(); err != nil {
			xlog.Error("P2P: could not restart the host after the relays changed", "error", err)
			// No manager was built on the new list: relaysPending stays
			// true until a later start adopts it.
			return
		}
		// A token set while the host restarted was not seen by the new relay
		// manager, which read none when it started: enrol again now.
		if rt, _ := n.runtime(); rt != nil && rt.relays != nil {
			rt.relays.Resync()
		}
	}()
}

func (n *p2pNet) restart() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	held := n.stopLocked(!n.closed)
	if n.closed {
		return nil
	}
	return n.startLocked(false, held)
}

// startLocked starts the host of the configured mode; n.mu must be held and
// no host run. retry is set when it is a retry of an identity in use; held is
// the identity that the previous host ran, which this call uses or releases.
func (n *p2pNet) startLocked(retry bool, held *heldIdentity) error {
	if n.identityRetry != nil {
		n.identityRetry.Stop()
		n.identityRetry = nil
	}
	if !retry {
		n.identityRetryDelay = 0
	}
	rt, mode, err := n.startRuntime(held)
	n.mode = mode
	n.lastErr = ""
	n.waitingForIdentity = errors.Is(err, errIdentityInUse)
	if err != nil {
		n.lastErr = err.Error()
		n.mode = config.P2PModeOff
		// The identity is in use, or the database that holds its lock
		// cannot be reached (a restart): either can change, so try again.
		var lockErr *identityLockError
		if errors.As(err, &lockErr) {
			n.scheduleIdentityRetryLocked(errors.Is(err, errIdentityInUse))
		}
		switch {
		case retry:
		case n.waitingForIdentity:
			xlog.Info("P2P runs on another frontend", "reason", err)
		default:
			xlog.Error("P2P did not start", "error", err)
		}
		return err
	}
	n.identityRetryDelay = 0
	n.rt = rt
	if rt != nil {
		xlog.Info("P2P started", "mode", string(mode), "peer", rt.host.ID().String())
		n.tunnels.start(rt)
		if rt.idLock != nil {
			n.claimOwner(rt)
			go rt.watchIdentityLock()
		}
	}
	return nil
}

func (n *p2pNet) stop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.identityRetry != nil {
		n.identityRetry.Stop()
		n.identityRetry = nil
	}
	n.stopLocked(false)
	n.mode = config.P2PModeOff
	n.closed = true
	for _, s := range n.clusterSubs {
		_ = s.Unsubscribe()
	}
	n.clusterSubs = nil
}

// stopLocked stops the host. With keep, the lock of its identity, if it still
// holds, is returned instead of released.
func (n *p2pNet) stopLocked(keep bool) *heldIdentity {
	if n.rt == nil {
		return nil
	}
	keep = keep && n.rt.idLock != nil && n.verifyLock(context.Background(), n.rt.idLock)
	n.tunnels.stop()
	n.clearAppliedRelays()
	held := n.rt.close(keep)
	n.rt = nil
	return held
}

func (n *p2pNet) verifyLock(ctx context.Context, l *advisorylock.HeldLock) bool {
	if n.verifyIdentityLock != nil {
		return n.verifyIdentityLock(l, ctx)
	}
	return l.Verify(ctx)
}

// runtime returns the running host, or nil.
func (n *p2pNet) runtime() (*p2pRuntime, config.P2PMode) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.rt, n.mode
}

// p2pHostConfig is the host configuration of a mode other than off. In mode
// share it also returns the allowlist of the host.
func p2pHostConfig(mode config.P2PMode, s config.P2PSettings, idPath string, overrides []string) (p2pnet.Config, *p2pnet.Allowlist, error) {
	boot, err := p2pnet.ParsePeerAddrs(s.BootstrapPeers)
	if err != nil {
		return p2pnet.Config{}, nil, fmt.Errorf("p2p_bootstrap_peers: %w", err)
	}
	static, err := selectedRelayPeers(overrides, s.Relays)
	if err != nil {
		return p2pnet.Config{}, nil, fmt.Errorf("p2p_relays: %w", err)
	}
	pc := p2pnet.Config{
		IdentityPath:   idPath,
		PublicDHT:      !s.DisablePublicDHT,
		BootstrapPeers: boot,
		StaticRelays:   static,
		FixedRelays:    true,
		MDNS:           !s.DisableMDNS,
		UserAgent:      "localai/" + internal.Version,
	}
	var gate *p2pnet.Allowlist
	if mode == config.P2PModeShare {
		// Unmanaged candidates have no gating metadata. Start their reservations
		// only for invites that actually name them as open carriers.
		pc.NoReservations = overrides != nil || len(s.Relays) == 0
		gate = p2pnet.NewAllowlist()
		pc.Gate = gate
		pc.ListenAddrs = s.ListenAddrs
	}
	// Mode connect listens too, on the default addresses with ports that
	// the system picks: a hole punch needs a socket the peer can reach. It
	// still accepts nobody: the host's own empty allowlist refuses every
	// inbound connection after the security handshake. Nobody dials it, so
	// it holds no relay reservation and does not announce itself or connect
	// to the local network with mDNS.
	if mode == config.P2PModeConnect {
		pc.MDNS = false
		pc.NoReservations = true
	}
	return pc, gate, nil
}

// startRuntime starts a host for the configured mode. It returns nil for off.
// held is the identity of the previous host: it is kept when the identity is
// still the same, and released on every other path.
func (n *p2pNet) startRuntime(held *heldIdentity) (*p2pRuntime, config.P2PMode, error) {
	defer func() { n.releaseIdentity(held) }()
	n.clearAppliedRelays()
	appCfg := n.app.ApplicationConfig()
	s := appCfg.P2P
	mode, _, err := config.ResolveP2PMode(s.Mode, n.app.AuthDB() != nil)
	if err != nil {
		return nil, config.P2PModeOff, err
	}
	if mode == config.P2PModeOff {
		return nil, mode, nil
	}
	idPath, err := config.ResolveP2PIdentityPath(s.IdentityPath, appCfg.DataPath)
	if err != nil {
		return nil, mode, err
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(appContext(appCfg)))
	// Take the lock of the identity before the host starts: a host that
	// starts announces itself on the DHT and the relays at once, and two
	// hosts of one identity answer for each other.
	var id heldIdentity
	kept := false
	if held != nil {
		if p, perr := p2pnet.IdentityPeerID(idPath); perr == nil && p == held.peer {
			id, held, kept = *held, nil, true
		} else {
			// Another key: release before the lock of the new one is taken.
			n.releaseIdentity(held)
			held = nil
		}
	}
	if id.lock == nil {
		if id.lock, id.peer, err = n.lockIdentity(ctx, idPath); err != nil {
			cancel()
			return nil, mode, &identityLockError{err}
		}
		// Before the host configuration, which reads the relays.
		if id.lock != nil {
			n.adoptRelays(id.peer)
			s.Relays = slices.Clone(appCfg.P2P.Relays)
		}
	}
	idLock, peerID := id.lock, id.peer
	pc, gate, err := p2pHostConfig(mode, s, idPath, appCfg.P2PRelayOverrides)
	if err != nil {
		n.releaseIdentity(&id)
		cancel()
		return nil, mode, err
	}
	var lan *lanSessions
	if mode == config.P2PModeShare && pc.MDNS && s.LANPairing {
		lan = newLANSessions(cmp.Or(strings.TrimSpace(s.LANName), "LocalAI"))
		pc.LANPair = &p2pnet.LANPairing{Name: lan.name, Version: internal.Version, Begin: lan.begin}
	}
	host, err := n.newHost(ctx, pc)
	if err != nil {
		n.releaseIdentity(&id)
		cancel()
		return nil, mode, err
	}
	if idLock != nil && host.ID() != peerID {
		// The key file changed between the lock and the start.
		_ = host.Close()
		n.releaseIdentity(&id)
		cancel()
		return nil, mode, fmt.Errorf("p2p: the identity in %s changed while P2P started", idPath)
	}
	// Startup overrides shadow the managed setting without rewriting it.
	// Never let the manager probe or sync relays from a shadowed source.
	managed := appCfg.P2PRelayOverrides == nil && len(pc.StaticRelays) != 0
	if !managed {
		s.Relays = nil
	}
	if len(pc.StaticRelays) == 0 {
		s.NoRelayPaired = true
	}
	rt := &p2pRuntime{
		lan:          lan,
		manageRelays: managed,
		net:          n, mode: mode, cfg: s, host: host, gate: gate, ctx: ctx, cancel: cancel, idLock: idLock,
		peers: map[p2pnet.ID]struct{}{}, touched: map[p2pnet.ID]time.Time{},
	}
	rt.peer, rt.kept = peerID, kept
	if appCfg.P2PRelayOverrides != nil || len(s.Relays) == 0 {
		rt.openCarriers = pc.StaticRelays
	}
	// The relay manager loads rt.cfg.Relays, which nothing changes after
	// this: record that list, not the setting, which may have moved since it
	// was copied above. Recorded before the manager exists, so its first
	// enrolment already passes the check.
	if managed {
		n.setAppliedRelays(rt, rt.cfg.Relays)
	}
	if mode == config.P2PModeShare {
		if err := rt.startShare(); err != nil {
			n.clearAppliedRelays()
			rt.close(false)
			return nil, mode, err
		}
	}
	if lan != nil {
		lan.runtime.Store(rt)
	}
	return rt, mode, nil
}

func appContext(cfg *config.ApplicationConfig) context.Context {
	if cfg.Context != nil {
		return cfg.Context
	}
	return context.Background()
}

// startShare adds what mode share runs on top of the host.
func (rt *p2pRuntime) startShare() error {
	app := rt.net.app
	store, err := app.p2pPairStore()
	if err != nil {
		return err
	}
	rt.limit = newGlobalLimiter(p2ppair.NewLimiter(nil), redeemGlobalMax, redeemGlobalWindow)
	rt.signInLimit = p2ppair.NewLimiter(nil)
	pcfg := p2ppair.Config{
		ServerPeer: rt.host.ID(),
		Addrs:      rt.linkAddrs,
		LANAddrs:   rt.lanAddrs,
		Hints:      rt.relayHints,
		Relays:     rt,
		Limiter:    rt.limit,
		// The credentials of sign-in devices are hashed with the key of the
		// codes; see p2pPairStore.
		HMACSecret: app.ApplicationConfig().Auth.APIKeyHMACSecret,
	}
	if db := app.AuthDB(); db != nil {
		pcfg.Issuer = &clientKeyIssuer{app: app}
		pcfg.OwnerName = app.p2pOwnerName
		pcfg.DeviceLimit = app.p2pDeviceLimit
	}
	if rt.manageRelays && rt.net.relayFactory != nil {
		rm, err := rt.net.relayFactory(relayManagerConfig{
			Host:        rt.host,
			LoadRelays:  func() []config.P2PRelay { return slices.Clone(rt.cfg.Relays) },
			SaveRelays:  rt.saveManagedRelays,
			Credentials: p2pCredentialSource{a: app, rt: rt},
			PairedPeers: rt.pairedPeerStrings,
			NodePeers:   rt.splitNodePeers,
		})
		if err != nil {
			return fmt.Errorf("p2p: relay manager: %w", err)
		}
		rt.relays = rm
		pcfg.Registrar = rm.Registrar()
	}
	svc, err := p2ppair.NewService(store, pcfg)
	if err != nil {
		return err
	}
	rt.pair = svc
	rt.reload()
	if err := rt.startSplit(); err != nil {
		return err
	}

	ln, err := rt.host.Listen(p2pnet.ProtoHTTP, nil)
	if err != nil {
		return err
	}
	rt.srv = &http.Server{
		Handler:           rt.httpHandler(),
		ReadHeaderTimeout: 30 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if p, ok := p2pnet.PeerOf(c); ok {
				return p2papi.WithPeer(ctx, p.String())
			}
			return ctx
		},
	}
	rt.wg.Go(func() {
		if err := rt.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			xlog.Error("P2P HTTP server stopped", "error", err)
		}
	})
	if err := rt.startFiles(); err != nil {
		return err
	}
	if app.Distributed() != nil {
		if err := rt.listenTunnels(); err != nil {
			return err
		}
	}
	if rt.relays != nil {
		if err := rt.relays.Start(rt.ctx); err != nil {
			xlog.Warn("P2P relay manager did not start", "error", err)
		}
	}
	if nc := app.p2pBroadcaster(); nc != nil {
		sub, err := messaging.SubscribeJSON(nc, messaging.SubjectCacheInvalidateP2PPeers, func(messaging.CacheInvalidateEvent) { rt.reload() })
		if err != nil {
			xlog.Warn("P2P: no broadcast of pairing changes; the allowlist reloads every 30 seconds", "error", err)
		} else {
			rt.sub = sub
		}
	}
	rt.wg.Go(rt.reloadLoop)
	rt.startAgentChat()
	if err := rt.startSharing(); err != nil {
		xlog.Warn("P2P: the sharing center is off", "error", err)
	}
	if err := rt.watchReachability(); err != nil {
		return err
	}
	return nil
}

// close stops everything. With keep, the lock of the identity stays taken and
// is returned; otherwise it is released.
func (rt *p2pRuntime) close(keep bool) *heldIdentity {
	rt.cancel()
	if rt.sub != nil {
		_ = rt.sub.Unsubscribe()
	}
	if rt.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := rt.srv.Shutdown(ctx); err != nil {
			_ = rt.srv.Close()
		}
		cancel()
	}
	rt.stopRelayService("")
	rt.stopSplit()
	if rt.relays != nil {
		if err := rt.relays.Close(); err != nil {
			xlog.Warn("P2P relay manager close", "error", err)
		}
	}
	if err := rt.host.Close(); err != nil {
		xlog.Debug("P2P host close", "error", err)
	}
	rt.wg.Wait()
	if rt.idLock == nil {
		return nil
	}
	held := &heldIdentity{lock: rt.idLock, peer: rt.peer}
	if keep {
		return held
	}
	rt.net.releaseIdentity(held)
	return nil
}

// identityLockError is a failure to take the lock of the peer identity:
// another frontend holds it, or the database cannot be reached. P2P tries
// again later (see scheduleIdentityRetryLocked).
type identityLockError struct{ err error }

func (e *identityLockError) Error() string { return e.err.Error() }
func (e *identityLockError) Unwrap() error { return e.err }

// errIdentityInUse says that another frontend runs the peer identity.
var errIdentityInUse = errors.New("p2p: another frontend runs this peer identity")

// lockIdentity takes, in distributed mode, a cluster-wide lock on the peer
// ID of the identity at idPath, before a host starts with it. Two hosts with
// one peer ID (frontends that share a data path, so one identity.key) answer
// for each other on the DHT and the relays, and a paired device reaches either
// one at random. So only one frontend runs it: the others send their P2P
// operations to that one (see route) and try the lock again later (see
// scheduleIdentityRetryLocked). In standalone mode there is no lock.
func (n *p2pNet) lockIdentity(ctx context.Context, idPath string) (*advisorylock.HeldLock, p2pnet.ID, error) {
	var db *gorm.DB
	if n.identityLockDB != nil {
		db = n.identityLockDB()
	} else {
		db = n.app.distributedDB()
	}
	if db == nil {
		return nil, "", nil
	}
	if _, err := p2pnet.LoadOrCreateIdentity(idPath); err != nil {
		return nil, "", err
	}
	peerID, err := p2pnet.IdentityPeerID(idPath)
	if err != nil {
		return nil, "", err
	}
	lock := advisorylock.NewHeldLock(db, advisorylock.KeyFromString("p2p-identity:"+peerID.String()))
	try := n.tryIdentityLock
	if try == nil {
		try = func(ctx context.Context, l *advisorylock.HeldLock) (bool, error) { return l.TryAcquire(ctx) }
	}
	ok, err := try(ctx, lock)
	if err != nil {
		lock.Close()
		return nil, "", fmt.Errorf("p2p: checking that no other frontend runs peer %s: %w", peerID, err)
	}
	if !ok {
		lock.Close()
		// The status of a frontend that forwards is the one of the owner;
		// this text shows when the owner records nothing (an older release).
		return nil, "", fmt.Errorf("%w: peer %s of %s; this frontend forwards P2P requests to it once it has recorded itself, and takes over when it stops", errIdentityInUse, peerID, idPath)
	}
	return lock, peerID, nil
}

// watchIdentityLock checks, while rt runs, that its frontend still holds
// the lock of its identity. The lock lives on a database session; when the
// session is lost (a database restart, a network cut), another frontend can
// take the lock and start the same identity. The host stops then, and P2P
// starts again once the lock can be taken.
func (rt *p2pRuntime) watchIdentityLock() {
	n := rt.net
	interval := n.identityCheckInterval
	if interval <= 0 {
		interval = p2pIdentityCheckInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-rt.ctx.Done():
			return
		case <-t.C:
		}
		// Not rt.ctx: a restart cancels it while it keeps the lock, and a
		// check cut short drops the session that holds it.
		if n.verifyLock(context.WithoutCancel(rt.ctx), rt.idLock) {
			if !rt.claimed.Load() {
				n.mu.Lock()
				if n.rt == rt {
					n.claimOwner(rt)
				}
				n.mu.Unlock()
			}
			continue
		}
		if rt.ctx.Err() != nil {
			return
		}
		xlog.Error("P2P stopped: this frontend lost the lock of its peer identity; it starts again once it can take the lock", "peer", rt.host.ID().String())
		n.mu.Lock()
		stopped := n.rt == rt
		if stopped {
			n.stopLocked(false)
			n.mode = config.P2PModeOff
			n.lastErr = "p2p: this frontend lost the lock of its peer identity; retrying"
			n.scheduleIdentityRetryLocked(false)
		}
		lastErr, hook := n.lastErr, n.onIdentityLockLost
		n.mu.Unlock()
		if stopped && hook != nil {
			hook(lastErr)
		}
		return
	}
}

// scheduleIdentityRetryLocked starts P2P again later, after it could not start
// or stopped for the lock of its identity. While another frontend holds it
// (inUse) the delay is fixed, so that a takeover is quick; for a database that
// cannot be reached it grows. n.mu must be held. A restart from elsewhere
// cancels it.
func (n *p2pNet) scheduleIdentityRetryLocked(inUse bool) {
	if n.closed {
		return
	}
	base := n.identityRetryBase
	if base <= 0 {
		base = p2pIdentityRetryBase
	}
	switch {
	case inUse || n.identityRetryDelay < base:
		n.identityRetryDelay = base
	case n.identityRetryDelay < p2pIdentityRetryMax:
		n.identityRetryDelay = min(2*n.identityRetryDelay, p2pIdentityRetryMax)
	}
	if n.identityRetry != nil {
		n.identityRetry.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(n.identityRetryDelay, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.identityRetry != t || n.closed || n.rt != nil {
			return
		}
		n.identityRetry = nil
		if err := n.startLocked(true, nil); err != nil {
			xlog.Debug("P2P still cannot take its peer identity", "error", err)
		}
	})
	n.identityRetry = t
}

// linkAddrs are the direct addresses an invite carries: the public ones.
func (rt *p2pRuntime) linkAddrs() []p2pnet.Multiaddr {
	var out []p2pnet.Multiaddr
	for _, a := range rt.host.Addrs() {
		if p2pnet.IsPublicAddr(a) && !isCircuit(a) {
			out = append(out, a)
		}
	}
	return out
}

// maxRelayHints is how many public relays an invite names for hole punch
// coordination; the pairing service applies the same cap to its links.
const maxRelayHints = 2

// The pairing service filters by invite and caps the result. Include the
// unmanaged reservations here: today's open carrier can still be an older
// pairing's punch-only hint. Managed relays (including unknown mode) are
// never discovered as hints.
func (rt *p2pRuntime) relayHints() []p2pnet.AddrInfo {
	managed := map[string]bool{}
	for _, r := range rt.relayList() {
		managed[r.ID] = true
	}
	return pickRelayHints(rt.host.Addrs(), managed, 0)
}

// publicReservations lists the relays of the circuit addresses of the host
// that are not relays of the settings, at most limit of them (all when limit
// is zero or less).
func (rt *p2pRuntime) publicReservations(limit int) []p2pnet.AddrInfo {
	carriers := map[string]bool{}
	for _, ai := range rt.openCarriers {
		carriers[ai.ID.String()] = true
	}
	for _, r := range rt.relayList() {
		carriers[r.ID] = true
	}
	return pickRelayHints(rt.host.Addrs(), carriers, limit)
}

// pickRelayHints reads the circuit addresses of addrs and returns their
// relays in the order they first appear, without the relays whose peer ID
// is in carriers and at most limit of them (all when limit is zero or
// less). Each relay keeps one transport address, in this order of
// preference: public IPv4 TCP, public IPv4 QUIC or other UDP, public IPv6,
// then any other address. TCP comes first because some mobile and guest
// networks block UDP.
func pickRelayHints(addrs []p2pnet.Multiaddr, carriers map[string]bool, limit int) []p2pnet.AddrInfo {
	var out []p2pnet.AddrInfo
	rank := map[p2pnet.ID]int{}
	for _, a := range addrs {
		relay, _ := ma.SplitFunc(a, func(c ma.Component) bool { return c.Protocol().Code == p2pnet.ProtocolCircuit })
		if len(relay) == 0 || len(relay) == len(a) {
			continue
		}
		ai, err := p2pnet.ParsePeerAddr(relay.String())
		if err != nil || len(ai.Addrs) != 1 || carriers[ai.ID.String()] {
			continue
		}
		r := hintRank(ai.Addrs[0])
		i := slices.IndexFunc(out, func(h p2pnet.AddrInfo) bool { return h.ID == ai.ID })
		switch {
		case i < 0:
			out = append(out, *ai)
			rank[ai.ID] = r
		case r < rank[ai.ID]:
			out[i].Addrs = ai.Addrs
			rank[ai.ID] = r
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// hintRank orders the transport addresses of a relay hint: lower is better.
func hintRank(a p2pnet.Multiaddr) int {
	r := 4
	if len(a) > 0 {
		switch a[0].Protocol().Code {
		case ma.P_IP4, ma.P_DNS4, ma.P_DNS:
			r = 1
			if _, err := a.ValueForProtocol(ma.P_TCP); err == nil {
				r = 0
			}
		case ma.P_IP6, ma.P_DNS6:
			r = 2
		}
	}
	if !p2pnet.IsPublicAddr(a) {
		r += 10
	}
	return r
}

// lanAddrs are the addresses of the local networks of the host: private,
// not loopback or link-local, TCP before QUIC. They let a device on the same
// network redeem an invite with no relay and no multicast discovery.
func (rt *p2pRuntime) lanAddrs() []p2pnet.Multiaddr {
	isLAN := rt.net.isLANAddr
	if isLAN == nil {
		isLAN = p2pnet.IsLANAddr
	}
	var tcp, other []p2pnet.Multiaddr
	for _, a := range rt.host.Addrs() {
		if !isLAN(a) || isCircuit(a) {
			continue
		}
		if _, err := a.ValueForProtocol(p2pnet.ProtocolTCP); err == nil {
			tcp = append(tcp, a)
		} else {
			other = append(other, a)
		}
	}
	return append(tcp, other...)
}

func (rt *p2pRuntime) reloadLoop() {
	every := rt.net.reloadInterval
	if every <= 0 {
		every = p2pReloadInterval
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-rt.ctx.Done():
			return
		case <-t.C:
			rt.reload()
		}
	}
}

// reload loads the paired set into the gate, revoking peers that left it, and
// opens pairing while an invite is pending.
func (rt *p2pRuntime) reload() {
	ctx, cancel := context.WithTimeout(rt.ctx, 10*time.Second)
	defer cancel()
	devices, err := rt.pair.ListDevices(ctx)
	if err != nil {
		xlog.Warn("P2P: could not load the paired devices", "error", err)
		return
	}
	owners, err := rt.net.app.deviceOwners(ctx, devices)
	if err != nil {
		xlog.Warn("P2P: could not load the owners of the paired devices", "error", err)
		return
	}
	next := make(map[p2pnet.ID]struct{}, len(devices))
	activeOpenInvites := map[string]bool{}
	workers := map[p2pnet.ID]struct{}{}
	reservers := map[p2pnet.ID]struct{}{}
	sharers := map[p2pnet.ID]struct{}{}
	for _, d := range devices {
		if d.Status() != p2ppair.DeviceActive || !admitDevice(d, owners) {
			continue
		}
		p, err := p2pnet.DecodePeerID(d.PeerID)
		if err != nil {
			continue
		}
		next[p] = struct{}{}
		if !d.OmitOpenRelays {
			activeOpenInvites[d.InviteID] = true
		}
		if d.Kind == p2ppair.KindWorker {
			workers[p] = struct{}{}
		}
		if d.Kind == p2ppair.KindDevice || d.Kind == p2ppair.KindRemote {
			sharers[p] = struct{}{}
		}
		if reservesOnRelay(d, owners) {
			reservers[p] = struct{}{}
		}
	}
	rt.peersMu.Lock()
	var gone []p2pnet.ID
	for p := range rt.peers {
		if _, ok := next[p]; !ok {
			gone = append(gone, p)
		}
	}
	var added []p2pnet.ID
	for p := range next {
		rt.gate.Allow(p)
		if _, ok := rt.peers[p]; !ok {
			added = append(added, p)
		}
	}
	rt.peers = next
	rt.workers = workers
	rt.reservers = reservers
	rt.sharers = sharers
	rt.peersMu.Unlock()
	for _, p := range gone {
		rt.revokeFiles(p)
		if c := rt.centerOf(); c != nil {
			c.RevokePeer(p.String())
		}
		rt.host.Revoke(p)
	}
	if c := rt.centerOf(); c != nil {
		c.AudienceChanged() // a device that changed hands changes an audience of people
	}
	// A peer that stays paired but is no longer a device or a remote server
	// loses its file streams too.
	if rt.files != nil {
		for p := range next {
			if _, ok := sharers[p]; !ok {
				rt.revokeFiles(p)
			}
		}
	}

	rt.revokeAgentChats(gone)
	// A newly allowed peer: its pairing connection was identified before it
	// was allowed, and a peer known from an earlier run is dialled now.
	for _, p := range added {
		rt.host.Learn(p)
		rt.host.Redial(p)
	}
	rt.reloadNodeRelays(ctx, devices)
	invites, err := rt.pair.ListInvites(ctx)
	if err != nil {
		xlog.Warn("P2P: could not load the invites", "error", err)
		return
	}
	if len(rt.openCarriers) > 0 {
		selected := inviteReservationPeers(rt.openCarriers, invites, activeOpenInvites, time.Now())
		if err := rt.host.SetInviteReservations(selected); err != nil {
			xlog.Warn("P2P: update invite relay reservations", "error", err)
		}
	}
	pending := 0
	now := time.Now()
	for _, inv := range invites {
		if inv.Status(now) == p2ppair.InvitePending {
			pending++
		}
	}
	rt.pending.Store(int32(pending))
	rt.gate.SetPairing(pending > 0)
	rt.refreshSplit()
}

func (rt *p2pRuntime) pairedPeerStrings() []string {
	rt.peersMu.Lock()
	defer rt.peersMu.Unlock()
	out := make([]string, 0, len(rt.peers))
	for p := range rt.peers {
		out = append(out, p.String())
	}
	return out
}

func (rt *p2pRuntime) paired(p p2pnet.ID) bool {
	rt.peersMu.Lock()
	defer rt.peersMu.Unlock()
	_, ok := rt.peers[p]
	return ok
}

// p2pTunnelLanes maps the protocols of the tunnel to its lanes.
var p2pTunnelLanes = map[p2pnet.Protocol]tunnel.Lane{
	p2pnet.ProtoTunnelInference: tunnel.LaneInference,
	p2pnet.ProtoTunnelBulk:      tunnel.LaneBulk,
}

// listenTunnels accepts the tunnel streams of the paired workers. A paired
// device of another kind may not open one: its stream is reset by the host.
func (rt *p2pRuntime) listenTunnels() error {
	for proto, lane := range p2pTunnelLanes {
		ln, err := rt.host.Listen(proto, rt.worker)
		if err != nil {
			return err
		}
		rt.wg.Go(func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go rt.serveTunnel(conn, lane)
			}
		})
	}
	return nil
}

func (rt *p2pRuntime) serveTunnel(conn net.Conn, lane tunnel.Lane) {
	h := rt.net.tunnel.Load()
	if h == nil {
		_ = tunnel.WriteHelloReply(conn, tunnel.HelloReply{Status: http.StatusServiceUnavailable, Error: "the server is starting"})
		_ = conn.Close()
		return
	}
	(*h)(rt.ctx, conn, lane)
}

// worker reports whether p is a paired worker.
func (rt *p2pRuntime) worker(p p2pnet.ID) bool {
	rt.peersMu.Lock()
	defer rt.peersMu.Unlock()
	_, ok := rt.workers[p]
	return ok
}

// changed is called after this frontend paired or revoked a device: it reloads
// now and tells the other frontends.
func (rt *p2pRuntime) changed(op string) {
	rt.reload()
	if nc := rt.net.app.p2pBroadcaster(); nc != nil {
		if err := nc.Publish(messaging.SubjectCacheInvalidateP2PPeers, messaging.CacheInvalidateEvent{Op: op}); err != nil {
			xlog.Warn("P2P: could not broadcast a pairing change", "error", err)
		}
	}
}

// httpHandler serves the application over P2P. A peer that is not paired was
// admitted only because an invite is pending: it may call the redeem route and
// nothing else. The redeem, routes and device session routes exist only here.
func (rt *p2pRuntime) httpHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := rt.net.handlers.Load()
		ps, _ := p2papi.PeerFrom(r.Context())
		p, err := p2pnet.DecodePeerID(ps)
		if err != nil {
			http.Error(w, "unknown peer", http.StatusForbidden)
			return
		}
		if h == nil {
			http.Error(w, "the server is starting", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == redeemPath {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			h.only.ServeHTTP(w, r)
			return
		}
		if !rt.paired(p) {
			http.Error(w, "this peer is not paired: redeem an invite first", http.StatusForbidden)
			return
		}
		rt.touch(p)
		if r.URL.Path == routesPath {
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			h.only.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == groupSharesPath {
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			h.only.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == deviceSessionPath {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			h.only.ServeHTTP(w, r)
			return
		}
		h.main.ServeHTTP(w, r.WithContext(auth.WithDeviceSessionCheck(r.Context(), rt.deviceSessionCheck(p))))
	})
}

// touch records that a paired device was seen, at most once a minute.
func (rt *p2pRuntime) touch(p p2pnet.ID) {
	now := time.Now()
	rt.touchMu.Lock()
	if now.Sub(rt.touched[p]) < time.Minute {
		rt.touchMu.Unlock()
		return
	}
	rt.touched[p] = now
	rt.touchMu.Unlock()
	path := string(rt.host.Path(p).Kind)
	rt.wg.Go(func() {
		ctx, cancel := context.WithTimeout(rt.ctx, 5*time.Second)
		defer cancel()
		if err := rt.pair.Touch(ctx, p, path); err != nil {
			xlog.Debug("P2P: could not record a device as seen", "error", err)
		}
	})
}

// watchReachability starts and stops the in-process relay as the host's
// reachability changes.
func (rt *p2pRuntime) watchReachability() error {
	sub, err := rt.host.SubscribeReachability()
	if err != nil {
		return fmt.Errorf("p2p: watch reachability: %w", err)
	}
	rt.updateRelayService(rt.host.Reachability())
	rt.wg.Go(func() {
		defer func() { _ = sub.Close() }()
		for {
			select {
			case <-rt.ctx.Done():
				return
			case e, ok := <-sub.Out():
				if !ok {
					return
				}
				rt.updateRelayService(p2pnet.ReachabilityOf(e))
			}
		}
	})
	return nil
}

// relayServiceWanted says whether the server should relay for its paired
// devices at this reachability, and why not.
func relayServiceWanted(s config.P2PSettings, reach p2pnet.Reachability) (bool, string) {
	switch {
	case s.NoRelayPaired || s.EffectiveRelayMode() == config.P2PRelayOff:
		return false, "off"
	case s.EffectiveRelayMode() == config.P2PRelayOn:
		return true, ""
	case reach != p2pnet.ReachabilityPublic:
		return false, "not_public"
	}
	return true, ""
}

func (rt *p2pRuntime) updateRelayService(reach p2pnet.Reachability) {
	want, reason := relayServiceWanted(rt.cfg, reach)
	if !want {
		rt.stopRelayService(reason)
		return
	}
	rt.relayMu.Lock()
	defer rt.relayMu.Unlock()
	if rt.inproc != nil || rt.ctx.Err() != nil {
		return
	}
	lim := p2prelay.DefaultLimits()
	lim.RateLimit = rt.cfg.RelayRateLimit
	// Only the paired peers that belong to the instance (see
	// reservesOnRelay) may hold a reservation or open a circuit. A sign-in
	// device, or a device of a user who is not an administrator, talks to
	// the server directly and has no use for either.
	c, err := p2prelay.NewInProcess(rt.host.Libp2p(), rt.paired, lim,
		p2prelay.WithReserveAdmit(rt.mayReserve), p2prelay.WithCircuitAdmit(rt.mayReserve))
	if err != nil {
		rt.reason = "error"
		xlog.Warn("P2P: could not relay for paired devices", "error", err)
		return
	}
	rt.inproc, rt.reason = c, ""
	xlog.Info("P2P: this server now relays for its paired devices", "peer", rt.host.ID().String())
}

func (rt *p2pRuntime) stopRelayService(reason string) {
	rt.relayMu.Lock()
	defer rt.relayMu.Unlock()
	rt.reason = reason
	if rt.inproc == nil {
		return
	}
	if err := rt.inproc.Close(); err != nil {
		xlog.Debug("P2P: stop relaying", "error", err)
	}
	rt.inproc = nil
	xlog.Info("P2P: this server no longer relays for its paired devices", "reason", reason)
}

func (rt *p2pRuntime) relayServiceInfo() p2papi.RelayServiceInfo {
	rt.relayMu.Lock()
	defer rt.relayMu.Unlock()
	return p2papi.RelayServiceInfo{Running: rt.inproc != nil, Reason: rt.reason}
}

// p2pBroadcaster is the fan-out between the frontends (NATS or PostgreSQL), or
// nil on a single server.
func (a *Application) p2pBroadcaster() messaging.Broadcaster {
	if c := a.p2p().cluster.Load(); c != nil && c.bus != nil {
		return c.bus
	}
	if a.distributed == nil || a.distributed.Broadcaster == nil {
		return nil
	}
	return a.distributed.Broadcaster
}

// saveManagedRelays is the save of the relay manager of rt (the relay API):
// the manager now dials its own list, so it is recorded first.
func (rt *p2pRuntime) saveManagedRelays(relays []config.P2PRelay) error {
	rt.net.relaysSavedBy(rt, relays)
	return rt.net.app.saveP2PRelays(relays)
}

// p2pRelays reads the p2p_relays setting.
func (a *Application) p2pRelays() []config.P2PRelay {
	return slices.Clone(a.ApplicationConfig().P2P.Relays)
}

// saveP2PRelays stores the relays in the p2p_relays setting, in the config and
// in the settings file. The static relays of the host change at its next
// start; the relay routes restart it after a change.
func (a *Application) saveP2PRelays(relays []config.P2PRelay) error {
	if err := config.ValidateP2PRelays(relays); err != nil {
		return err
	}
	cfg := a.ApplicationConfig()
	next := slices.Clone(relays)
	changed := !config.P2PRelaysEqual(cfg.P2P.Relays, next)
	// No gate to raise here: the relay tokens follow the list itself, compared
	// with the one the running relay manager was built on (relaysApplied).
	// The file first: when it cannot be written, the list in memory stays the
	// one the next start will read.
	if cfg.DynamicConfigsDir != "" {
		persisted, err := cfg.ReadPersistedSettings()
		if err == nil {
			persisted.P2PRelays = &next
			err = cfg.WritePersistedSettings(persisted)
		}
		if err != nil {
			return err
		}
	}
	cfg.P2P.Relays = slices.Clone(next)
	// Only a change: an empty list that was always empty records nothing.
	if changed {
		a.recordRelays(next)
	}
	return nil
}
