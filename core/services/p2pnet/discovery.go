package p2pnet

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	ma "github.com/multiformats/go-multiaddr"
)

const ProtoDiscovery protocol.ID = "/localai/discovery/1"

// LANPairing ties one authenticated stream to one local approval. Begin
// applies the pairing policy and returns a fresh channel for that session.
// If accepted, finish runs exactly once, including on failure or shutdown.
type LANPairing struct {
	Name, Version string
	Begin         func(local, remote peer.ID, name, version, source string, localNonce, remoteNonce []byte) (approval <-chan bool, finish func(mutual bool), ok bool)
}

type sighting struct {
	addrs          []ma.Multiaddr
	expires, retry time.Time
	active         bool
}

// Sightings and approvals belong only to this host's identity.
type lanDiscovery struct {
	cfg  LANPairing
	self peer.ID
	// dropLater closes an unpaired connection that admit let in.
	dropLater func(peer.ID)
	mu        sync.Mutex
	seen      map[peer.ID]*sighting
	admitted  []admission
	active    int
}

// admission records one unpaired inbound connection that admit let in.
type admission struct {
	ip string
	at time.Time
}

const (
	// Unpaired inbound connections admitted at once, in total and per
	// source address. A flood of made-up peer IDs from one host cannot
	// fill the whole budget.
	maxUnpairedConns         = 8
	maxUnpairedConnsPerIP    = 2
	unpairedConnWindow       = 30 * time.Second
	unpairedConnIdleLifetime = 15 * time.Second
)

func newLANDiscovery(cfg LANPairing, self peer.ID) *lanDiscovery {
	cfg.Name = lanLabel(cfg.Name)
	if cfg.Name == "" {
		cfg.Name = "LocalAI"
	}
	cfg.Version = lanLabel(cfg.Version)
	return &lanDiscovery{cfg: cfg, self: self, seen: make(map[peer.ID]*sighting)}
}

func (n *Host) paired(id peer.ID) bool {
	g, ok := n.gate.(allowed)
	return !ok || g.Allowed(id)
}

func (l *lanDiscovery) matches(id peer.ID, a ma.Multiaddr) bool {
	if isRelayed(a) || !IsLANAddr(a) {
		return false
	}
	ip, _ := AddrIP(a)
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.seen[id]
	return p != nil && time.Now().Before(p.expires) && slices.ContainsFunc(p.addrs, func(addr ma.Multiaddr) bool {
		other, _ := AddrIP(addr)
		return ip.Equal(other)
	})
}

// admit decides whether an unpaired inbound connection may stay at
// connection level. The advert match only filters noise: it proves nothing,
// because anyone on the LAN can advertise a peer ID of its own. The limits
// are what bound the exposure. Only a lower peer ID is admitted (the higher
// one never dials), and the connection is dropped once the exchange is over.
func (l *lanDiscovery) admit(id peer.ID, a ma.Multiaddr) bool {
	if l.self == "" || id >= l.self || !l.matches(id, a) {
		return false
	}
	ip, err := AddrIP(a)
	if err != nil {
		return false
	}
	l.mu.Lock()
	now := time.Now()
	l.admitted = slices.DeleteFunc(l.admitted, func(x admission) bool { return now.Sub(x.at) > unpairedConnWindow })
	perIP := 0
	for _, x := range l.admitted {
		if x.ip == ip.String() {
			perIP++
		}
	}
	ok := len(l.admitted) < maxUnpairedConns && perIP < maxUnpairedConnsPerIP
	if ok {
		l.admitted = append(l.admitted, admission{ip: ip.String(), at: now})
	}
	drop := l.dropLater
	l.mu.Unlock()
	if ok && drop != nil {
		drop(id)
	}
	return ok
}

// dropUnpaired closes the connection of a peer that did not pair, once no
// discovery exchange runs for it. It runs from the gater, before the host
// holds the connection, so it waits and checks from its own goroutine.
func (n *Host) dropUnpaired(id peer.ID) {
	go func() {
		for {
			select {
			case <-n.ctx.Done():
				return
			case <-time.After(unpairedConnIdleLifetime):
			}
			if n.paired(id) {
				return
			}
			n.lan.mu.Lock()
			p := n.lan.seen[id]
			busy := p != nil && p.active
			n.lan.mu.Unlock()
			if !busy {
				_ = n.h.Network().ClosePeer(id)
				return
			}
		}
	}()
}

func (l *lanDiscovery) remember(ai peer.AddrInfo) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(l.seen, func(_ peer.ID, p *sighting) bool { return !p.active && now.After(p.expires) && now.After(p.retry) })
	p := l.seen[ai.ID]
	if p == nil {
		if len(l.seen) >= 128 {
			return false
		}
		p = &sighting{}
		l.seen[ai.ID] = p
	}
	p.addrs = ai.Addrs
	p.expires = now.Add(90 * time.Second)
	return true
}

func (n *Host) discover(ai peer.AddrInfo) {
	ai.Addrs = slices.DeleteFunc(slices.Clone(ai.Addrs), func(a ma.Multiaddr) bool { return !IsLANAddr(a) || isRelayed(a) })
	// Only the lower peer ID dials. Both sides remember the advertisement
	// so they can check the authenticated connection against it.
	if len(ai.Addrs) == 0 || len(ai.Addrs) > 32 || !n.lan.remember(ai) || n.ID() >= ai.ID {
		return
	}
	n.startDiscovery(ai.ID, func() network.Stream {
		ctx, cancel := context.WithTimeout(n.ctx, connectTimeout)
		defer cancel()
		// Give the other resolver a chance to receive our announcement.
		for _, delay := range []time.Duration{time.Second, 4 * time.Second} {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
			if n.h.Connect(ctx, ai) == nil {
				s, err := n.h.NewStream(network.WithNoDial(ctx, "LAN discovery"), ai.ID, ProtoDiscovery)
				if err == nil {
					return s
				}
			}
		}
		return nil
	})
}

func (n *Host) receiveDiscovery(s network.Stream) {
	c := s.Conn()
	id := c.RemotePeer()
	if id >= n.ID() || n.paired(id) || !n.lan.matches(id, c.RemoteMultiaddr()) || !n.startDiscovery(id, func() network.Stream { return s }) {
		_ = s.Reset()
	}
}

func (n *Host) startDiscovery(id peer.ID, open func() network.Stream) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.seen[id]
	if n.closed || p == nil || p.active || l.active >= 16 || time.Now().Before(p.retry) {
		return false
	}
	l.active++
	p.active = true
	n.wg.Go(func() {
		defer func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.active--
			p.active = false
		}()
		s := open()
		if s == nil {
			return
		}
		if s.Conn().RemotePeer() != id || !l.matches(id, s.Conn().RemoteMultiaddr()) || n.paired(id) {
			_ = s.Reset()
			return
		}
		ip, _ := AddrIP(s.Conn().RemoteMultiaddr())
		if !n.exchangeDiscovery(s, id, ip.String()) {
			_ = s.Reset()
		} else {
			_ = s.Close()
		}
		if !n.paired(id) {
			_ = n.h.Network().ClosePeer(id)
		}
		l.mu.Lock()
		p.retry = time.Now().Add(2 * time.Minute)
		l.mu.Unlock()
	})
	return true
}

// Both sides commit before revealing their random contribution. Including
// the authenticated sender prevents reflecting a commitment across streams.
func commitment(id peer.ID, nonce [32]byte) [32]byte {
	return sha256.Sum256(append([]byte(string(ProtoDiscovery)+string(id)), nonce[:]...))
}

func (n *Host) exchangeDiscovery(s network.Stream, id peer.ID, source string) bool {
	if s.SetDeadline(time.Now().Add(10*time.Second)) != nil {
		return false
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	// The two fixed-size label fields are sent over the authenticated
	// stream. Never use the unauthenticated TXT name for the device store.
	var hello, other [160]byte
	hash := commitment(n.ID(), nonce)
	copy(hello[:32], hash[:])
	copy(hello[32:96], n.lan.cfg.Name)
	copy(hello[96:], n.lan.cfg.Version)
	if _, err := s.Write(hello[:]); err != nil {
		return false
	}
	if _, err := io.ReadFull(s, other[:]); err != nil {
		return false
	}
	if _, err := s.Write(nonce[:]); err != nil {
		return false
	}
	var remote [32]byte
	if _, err := io.ReadFull(s, remote[:]); err != nil || commitment(id, remote) != [32]byte(other[:32]) {
		return false
	}
	name := lanLabel(string(other[32:96]))
	version := lanLabel(string(other[96:]))
	if name == "" || n.paired(id) || n.ctx.Err() != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(n.ctx, 2*time.Minute)
	defer cancel()
	until, _ := ctx.Deadline()
	if s.SetDeadline(until) != nil {
		return false
	}
	approve, finish, ok := n.lan.cfg.Begin(n.ID(), id, name, version, source, nonce[:], remote[:])
	if !ok || finish == nil {
		return false
	}
	mutual := approve != nil && awaitApprovals(ctx, s, approve)
	finish(mutual)
	return mutual
}

// A vote is valid only on this stream. Read concurrently so a rejection,
// disconnect or timeout clears a pending prompt on the other device.
func awaitApprovals(ctx context.Context, s io.ReadWriter, approve <-chan bool) bool {
	vote := make(chan bool, 1)
	go func() {
		var b [1]byte
		_, err := io.ReadFull(s, b[:])
		vote <- err == nil && b[0] == 1
	}()
	for vote != nil || approve != nil {
		select {
		case <-ctx.Done():
			return false
		case yes := <-approve:
			if !yes {
				return false
			}
			if _, err := s.Write([]byte{1}); err != nil {
				return false
			}
			approve = nil
		case yes := <-vote:
			if !yes {
				return false
			}
			vote = nil
		}
	}
	return ctx.Err() == nil
}
