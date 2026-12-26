package p2pnet

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/routing"
	"github.com/libp2p/go-libp2p/p2p/host/autorelay"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	"github.com/mudler/xlog"
	ma "github.com/multiformats/go-multiaddr"
)

// ProtoHTTP is the protocol of LocalAI's HTTP API over P2P.
const ProtoHTTP protocol.ID = "/localai/http/1"

// ProtoFileShare is the protocol of the read-only folder shares between paired
// instances (see package p2pshare). Only paired peers may open it.
const ProtoFileShare protocol.ID = "/localai/fileshare/1"

// ProtoShare is the protocol of the sharing center: one stream to list what a
// paired peer shares (catalog), to open a share (open) and to end a call
// (cancel). ProtoFileShare and ProtoAgentChat stay as aliases of it.
const ProtoShare protocol.ID = "/localai/share/1"

// ProtoAgentChat is the protocol of the chats with the agents that a paired
// peer shares (see core/services/p2pagent). Only paired peers may open it.
const ProtoAgentChat protocol.ID = "/localai/agentchat/1"

// The protocols of the cluster tunnel over P2P: a worker opens one stream for
// each lane of its tunnel to a frontend. The lanes are separate protocols so
// that the bulk lane can be dialled with a Need of its own.
const (
	ProtoTunnelInference protocol.ID = "/localai/tunnel/1/inference"
	ProtoTunnelBulk      protocol.ID = "/localai/tunnel/1/bulk"
)

// DefaultRelayRetry is the default of Config.RelayRetry.
const DefaultRelayRetry = 30 * time.Second

const (
	defaultUserAgent = "localai"
	mdnsServiceName  = "localai-p2p"
	connectTimeout   = 15 * time.Second
	connLowWater     = 100
	connHighWater    = 400
	connGracePeriod  = time.Minute
)

// DefaultListenAddrs are the addresses a host listens on when
// Config.ListenAddrs is nil: TCP and QUIC on every IPv4 and IPv6 interface,
// on ports that the system picks.
var DefaultListenAddrs = []string{
	"/ip4/0.0.0.0/tcp/0",
	"/ip4/0.0.0.0/udp/0/quic-v1",
	"/ip6/::/tcp/0",
	"/ip6/::/udp/0/quic-v1",
}

// Config configures a Host.
type Config struct {
	// IdentityPath is the file of the host's private key. It is created on
	// the first start (see LoadOrCreateIdentity). Required.
	IdentityPath string
	// ListenAddrs are the multiaddrs to listen on. Nil means
	// DefaultListenAddrs. An empty, non-nil slice means no listener: the
	// host only dials out, and peers reach it through its relays.
	ListenAddrs []string
	// PublicDHT runs a client of the public IPFS DHT, which finds public
	// relays that coordinate hole punching.
	PublicDHT bool
	// BootstrapPeers are connected at start. When empty and PublicDHT is on,
	// the libp2p default bootstrap peers are used.
	BootstrapPeers []peer.AddrInfo
	// StaticRelays are the relays the host keeps a reservation on, so that
	// peers behind a NAT can reach it.
	StaticRelays []peer.AddrInfo
	// FixedRelays makes StaticRelays the entire relay policy, with no DHT
	// candidate fallback. Without carriers or FixedHints, circuits are disabled.
	FixedRelays bool
	// FixedHints adds punch-only peers to a fixed dial policy. These IDs are
	// never passed to AutoRelay or used as implicit carriers.
	FixedHints []peer.ID
	// RelayRetry is how long the host waits before it asks a relay again for
	// a reservation after a failure, and the shortest time between two
	// searches for relay candidates. Zero means DefaultRelayRetry. The
	// libp2p default is one hour, which leaves a host without a relay for an
	// hour after its relay restarts.
	RelayRetry time.Duration
	// MDNS finds peers on the local network.
	MDNS bool
	// LANPair enables local pairing only when MDNS is also on.
	LANPair *LANPairing
	// NoReservations keeps AutoRelay off: the host holds no relay
	// reservation, so no peer can reach it through a relay. It is for hosts
	// that only dial out. A hole punch does not need one on the dialling
	// side: the peer that holds the reservation starts it, and this host
	// needs only its listen addresses and the addresses that its peers
	// observe.
	NoReservations bool
	// PortMapping asks the router for a port mapping (UPnP, NAT-PMP).
	PortMapping bool
	// Gate admits peers and streams. Nil means an empty Allowlist: no
	// inbound connection is admitted.
	Gate Gate
	// UserAgent is sent in the identify protocol. Empty means "localai".
	UserAgent string
	// PrivateHints lets Dial use hint relays at private and loopback
	// addresses. By default Dial uses only the public IP addresses of a
	// hint (see WithHints). Only tests and closed labs set it.
	PrivateHints bool
}

// Host is a libp2p host with LocalAI's admission rules. It is safe for
// concurrent use.
type Host struct {
	h     host.Host
	dht   atomic.Pointer[dht.IpfsDHT]
	gate  Gate
	disco *mdnsRunner
	lan   *lanDiscovery
	addrs *addrWatcher
	punch *punchTracer
	hints *hintRelays
	reach atomic.Int32
	sub   event.Subscription
	// redial is nil when the gate cannot name the paired peers.
	redial *redialer

	inviteFinder *autorelay.AutoRelay // protected by mu
	inviteIDs    []peer.ID
	fixedHints   []peer.ID
	fixedRelays  bool
	static       []peer.AddrInfo
	privateHints bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	listeners map[protocol.ID]*listener
	closed    bool
}

// New starts a host. ctx bounds the start only; the host runs until Close.
func New(ctx context.Context, cfg Config) (*Host, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := LoadOrCreateIdentity(cfg.IdentityPath)
	if err != nil {
		return nil, err
	}
	gate := cfg.Gate
	if gate == nil {
		gate = NewAllowlist()
	}
	listen := cfg.ListenAddrs
	if listen == nil {
		listen = DefaultListenAddrs
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = defaultUserAgent
	}
	boot := cfg.BootstrapPeers
	if len(boot) == 0 && cfg.PublicDHT {
		boot = dht.GetDefaultBootstrapPeerAddrInfos()
	}

	hctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	n := &Host{
		gate:         gate,
		punch:        newPunchTracer(),
		hints:        newHintRelays(),
		static:       cfg.StaticRelays,
		fixedRelays:  cfg.FixedRelays,
		fixedHints:   cfg.FixedHints,
		privateHints: cfg.PrivateHints,
		ctx:          hctx,
		cancel:       cancel,
		listeners:    map[protocol.ID]*listener{},
	}
	if cfg.MDNS && cfg.LANPair != nil && cfg.LANPair.Begin != nil {
		self, err := peer.IDFromPrivateKey(key)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("p2pnet: peer ID: %w", err)
		}
		n.lan = newLANDiscovery(*cfg.LANPair, self)
		n.lan.dropLater = n.dropUnpaired
	}
	cm, err := connmgr.NewConnManager(connLowWater, connHighWater, connmgr.WithGracePeriod(connGracePeriod))
	if err != nil {
		cancel()
		return nil, fmt.Errorf("p2pnet: connection manager: %w", err)
	}
	var selected map[peer.ID]bool
	if cfg.FixedRelays {
		selected = make(map[peer.ID]bool, len(n.static))
		for _, id := range cfg.FixedHints {
			selected[id] = true
		}
		for _, r := range n.static {
			selected[r.ID] = true
		}
	}
	opts := []libp2p.Option{
		libp2p.Identity(key),
		libp2p.UserAgent(ua),
		libp2p.ConnectionManager(cm),
		libp2p.ConnectionGater(connGater{lan: n.lan, gate: gate, hints: n.hints, selected: selected}),
		libp2p.EnableNATService(),
		libp2p.EnableAutoNATv2(),
	}
	if cfg.FixedRelays && len(cfg.StaticRelays) == 0 && len(cfg.FixedHints) == 0 {
		opts = append(opts, libp2p.DisableRelay())
	} else {
		opts = append(opts, libp2p.EnableRelay(), libp2p.EnableHolePunching(holepunch.WithTracer(n.punch)))
	}
	if len(listen) == 0 {
		opts = append(opts, libp2p.NoListenAddrs)
	} else {
		opts = append(opts, libp2p.ListenAddrStrings(listen...))
	}
	if cfg.PortMapping {
		opts = append(opts, libp2p.NATPortMap())
	}
	if !cfg.NoReservations && cfg.FixedRelays && len(cfg.StaticRelays) > 0 {
		opts = append(opts, libp2p.EnableAutoRelayWithStaticRelays(cfg.StaticRelays, autoRelayOptions(cfg)...))
	} else if !cfg.NoReservations && !cfg.FixedRelays && (len(cfg.StaticRelays) > 0 || cfg.PublicDHT) {
		opts = append(opts, libp2p.EnableAutoRelayWithPeerSource(n.relayCandidates, autoRelayOptions(cfg)...))
	}
	if cfg.PublicDHT {
		opts = append(opts, libp2p.Routing(func(h host.Host) (routing.PeerRouting, error) {
			d, err := dht.New(hctx, h, dht.Mode(dht.ModeClient), dht.BootstrapPeers(boot...))
			if err != nil {
				return nil, err
			}
			n.dht.Store(d)
			return d, nil
		}))
	}
	h, err := libp2p.New(opts...)
	if err != nil {
		cancel()
		if d := n.dht.Load(); d != nil {
			_ = d.Close()
		}
		return nil, fmt.Errorf("p2pnet: start host: %w", err)
	}
	n.h = h
	if err := n.start(cfg, boot); err != nil {
		_ = n.Close()
		return nil, err
	}
	return n, nil
}

func (n *Host) start(cfg Config, boot []peer.AddrInfo) error {
	n.reach.Store(int32(network.ReachabilityUnknown))
	sub, err := n.h.EventBus().Subscribe(new(event.EvtLocalReachabilityChanged))
	if err != nil {
		return fmt.Errorf("p2pnet: watch reachability: %w", err)
	}
	n.sub = sub
	n.wg.Go(func() {
		for e := range sub.Out() {
			n.reach.Store(int32(e.(event.EvtLocalReachabilityChanged).Reachability)) // #nosec G115 -- Reachability is a small enum, so the value fits in an int32
		}
	})
	n.h.Network().Notify(&network.NotifyBundle{DisconnectedF: func(nw network.Network, c network.Conn) {
		if len(nw.ConnsToPeer(c.RemotePeer())) == 0 {
			n.punch.forget(c.RemotePeer())
		}
	}})
	if len(cfg.StaticRelays) > 0 && !cfg.NoReservations {
		if err := kickAutoRelay(n.h); err != nil {
			return err
		}
	}
	if d := n.dht.Load(); d != nil {
		if err := d.Bootstrap(n.ctx); err != nil {
			return fmt.Errorf("p2pnet: bootstrap DHT: %w", err)
		}
	}
	w := newAddrWatcher(liveAddrSet(n.h))
	n.addrs = w
	if err := n.startRedial(w); err != nil {
		return fmt.Errorf("p2pnet: start redial: %w", err)
	}
	// Start-up does not wait for bootstrap peers or relays: a slow or dead
	// peer must not delay the server.
	n.connectAll(boot)
	if !cfg.FixedRelays {
		n.connectAll(cfg.StaticRelays)
	}
	if cfg.MDNS {
		// mDNS only finds peers on the local network, so a host that cannot
		// start it still works. A host with no listen address has no address
		// to announce, and discovery waits for one.
		if n.lan != nil {
			n.h.SetStreamHandler(ProtoDiscovery, n.receiveDiscovery)
		}
		n.startMDNS(w)
	}
	return n.watchAddrs(w)
}

// watchAddrs runs w until the host closes. It checks the addresses after
// each EvtLocalAddressesUpdated event and at every poll.
func (n *Host) watchAddrs(w *addrWatcher) error {
	sub, err := n.h.EventBus().Subscribe(new(event.EvtLocalAddressesUpdated))
	if err != nil {
		return fmt.Errorf("p2pnet: watch addresses: %w", err)
	}
	n.wg.Go(func() {
		defer func() { _ = sub.Close() }()
		w.run(n.ctx, sub.Out())
	})
	return nil
}

func (n *Host) connectAll(ais []peer.AddrInfo) {
	for _, ai := range ais {
		n.wg.Go(func() {
			ctx, cancel := context.WithTimeout(n.ctx, connectTimeout)
			defer cancel()
			if err := n.h.Connect(ctx, ai); err != nil {
				xlog.Debug("p2p: connect failed", "peer", ai.ID.String(), "error", err)
			}
		})
	}
}

type mdnsNotifee struct {
	n       *Host
	capable bool
}

func (m mdnsNotifee) HandlePeerFound(ai peer.AddrInfo) {
	if ai.ID == m.n.h.ID() {
		return
	}
	if m.n.lan != nil && !m.n.paired(ai.ID) {
		if m.capable {
			m.n.discover(ai)
		}
		return
	}
	m.n.connectAll([]peer.AddrInfo{ai})
}

// ID returns the host's peer ID.
func (n *Host) ID() peer.ID { return n.h.ID() }

// Addrs returns the host's addresses, each ending in /p2p/<peer ID>.
func (n *Host) Addrs() []ma.Multiaddr {
	addrs, err := peer.AddrInfoToP2pAddrs(&peer.AddrInfo{ID: n.h.ID(), Addrs: n.h.Addrs()})
	if err != nil {
		return nil
	}
	return addrs
}

// Reachability returns what AutoNAT last found out about the host:
// public, private (behind a NAT) or unknown.
func (n *Host) Reachability() network.Reachability {
	return network.Reachability(n.reach.Load())
}

// Gate returns the host's admission gate.
func (n *Host) Gate() Gate { return n.gate }

// Libp2p returns the underlying libp2p host. Only the relay packages and
// tests use it, for example to attach a relay service with its own ACL.
func (n *Host) Libp2p() host.Host { return n.h }

// Revoke stops admitting p (when the gate supports it, as Allowlist does)
// and closes every connection to p, which ends its streams at once.
func (n *Host) Revoke(p peer.ID) {
	if d, ok := n.gate.(interface{ Disallow(peer.ID) }); ok {
		d.Disallow(p)
	}
	if n.redial != nil {
		n.redial.forget(p)
	}
	if err := n.h.Network().ClosePeer(p); err != nil {
		xlog.Debug("p2p: close revoked peer", "peer", p.String(), "error", err)
	}
}

// Close stops the host and waits for its background work.
func (n *Host) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	if n.inviteFinder != nil {
		_ = n.inviteFinder.Close()
	}
	ls := make([]*listener, 0, len(n.listeners))
	for _, l := range n.listeners {
		ls = append(ls, l)
	}
	n.mu.Unlock()
	for _, l := range ls {
		_ = l.Close()
	}
	n.cancel()
	var errs []error
	if n.disco != nil {
		errs = append(errs, n.disco.close())
	}
	if d := n.dht.Load(); d != nil {
		errs = append(errs, d.Close())
	}
	errs = append(errs, n.h.Close())
	if n.sub != nil {
		errs = append(errs, n.sub.Close())
	}
	n.wg.Wait()
	return errors.Join(errs...)
}
