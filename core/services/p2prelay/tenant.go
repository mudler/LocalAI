package p2prelay

import (
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/p2prelay/relaytoken"
)

// tenantInfo is what the gate knows about an enrolled admin in memory.
type tenantInfo struct {
	Tenant  string
	Expires time.Time
}

// enrol makes p an admin until c.Expires, in the tenant c.Tenant, with the
// quotas of c. Each enrolled peer is its own admin with its own set, exactly
// like a claimed admin: the tenant only groups admins for quotas and the deny
// list, and a circuit still needs one admin that vouches for both ends. A
// second enrolment replaces the expiry and the quotas and keeps the members
// and the passes.
func (g *gate) enrol(p peer.ID, c relaytoken.Claims, now time.Time) error {
	_, err := g.enrolAndDrop(p, c, now)
	return err
}

// enrolAndDrop is enrol that also returns the peers that lost their last
// admission and must be disconnected: the members of p when its token moves
// it to another tenant, as its old set starts empty.
//
// Enrolment also takes p out of the sets of every other tenant. A token is
// proof that p belongs to c.Tenant, while anybody who knows its peer ID can
// add it to a set; without this, a tenant that added the ID of another
// tenant's instance first would keep a path to it.
func (g *gate) enrolAndDrop(p peer.ID, c relaytoken.Claims, now time.Time) ([]peer.ID, error) {
	if !g.token {
		return nil, errNotTokenMode
	}
	if c.Tenant == "" {
		return nil, errors.New("p2prelay: enrolment without a tenant")
	}
	if g.denied(c.Tenant) {
		return nil, errors.New("p2prelay: tenant is denied")
	}
	if c.MaxMembers < 0 || c.MaxPasses < 0 || c.MaxCircuits < 0 || c.RateBPS < 0 {
		return nil, errors.New("p2prelay: enrolment with a negative quota")
	}
	if !now.Before(c.Expires) {
		return nil, errors.New("p2prelay: enrolment already expired")
	}
	if c.Expires.Sub(now) > g.maxTokenLife {
		return nil, errors.New("p2prelay: token lifetime over the maximum")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.operators[p] {
		return nil, errors.New("p2prelay: an operator needs no enrolment")
	}
	if _, enrolled := g.tenants[p]; g.admins[p] && !enrolled {
		return nil, errors.New("p2prelay: peer is an admin already")
	}
	key := p.String()
	// As in apply, the changes go to copies that replace the sets only after
	// the state is saved.
	orig := g.st.Admins[key]
	set := orig.clone()
	var removed []peer.ID
	if orig != nil && orig.Tenant != "" && orig.Tenant != c.Tenant {
		// The members of the old tenant must not move with p into the new one.
		for k := range set.Peers {
			if id, err := peer.Decode(k); err == nil {
				removed = append(removed, id)
			}
		}
		set.Peers, set.Passes = map[string]member{}, map[string]pass{}
	}
	exp := c.Expires
	set.Tenant, set.Expires = c.Tenant, &exp
	set.MaxMembers, set.MaxPasses, set.MaxCircuits, set.RateBPS = c.MaxMembers, c.MaxPasses, c.MaxCircuits, c.RateBPS
	set.KeyID = c.KeyID
	set.Updated = now
	evicted := g.evictLocked(p, c.Tenant, now)
	g.st.Admins[key] = set
	if err := g.save(); err != nil {
		if orig == nil {
			delete(g.st.Admins, key)
		} else {
			g.st.Admins[key] = orig
		}
		maps.Copy(g.st.Admins, evicted)
		return nil, err
	}
	g.admins[p] = true
	g.tenants[p] = tenantInfo{Tenant: c.Tenant, Expires: c.Expires}
	g.reindex()
	xlog.Info("relay: enrolled", "admin", p, "tenant", c.Tenant, "expires", c.Expires, "left_sets", len(evicted))
	return g.unvouchedLocked(removed, now), nil
}

// groupLocked returns the tenant of admin a: the tenant of its token, or ""
// for an admin of the configuration or a claimed one. Callers hold mu.
func (g *gate) groupLocked(a peer.ID) string { return g.tenants[a].Tenant }

// foreignLocked reports whether p belongs to a tenant other than tenant: it is
// an admin of another tenant or in a set of another tenant. The sets of an
// expired admin and pending members still count until the sweep removes them,
// so a peer is never in two tenants, not even for a moment. Callers hold mu.
//
// Tenants are exclusive: every admin that vouches for a peer is of the one
// tenant of that peer. That is what keeps tenants apart. A circuit needs one
// admin that vouches for both ends, the rate of a leg comes from the admins
// of the peer, and a removal drops a peer only when no admin is left, so a
// tenant that could add another tenant's peer could reach it, slow it down
// and cut it off.
func (g *gate) foreignLocked(p peer.ID, tenant string) bool {
	if g.admins[p] && g.groupLocked(p) != tenant {
		return true
	}
	for a := range g.members[p] {
		if s := g.st.Admins[a.String()]; s != nil && s.Tenant != tenant {
			return true
		}
	}
	return false
}

// evictLocked takes p out of the sets of every tenant other than tenant and
// returns the sets it changed as they were, for a rollback. The caller
// reindexes. Callers hold mu for writing.
func (g *gate) evictLocked(p peer.ID, tenant string, now time.Time) map[string]*adminSet {
	orig := map[string]*adminSet{}
	for a := range g.members[p] {
		k := a.String()
		s := g.st.Admins[k]
		if s == nil || s.Tenant == tenant {
			continue
		}
		c := s.clone()
		delete(c.Peers, p.String())
		c.Updated = now
		orig[k] = s
		g.st.Admins[k] = c
	}
	return orig
}

// unvouchedLocked returns the peers of ids that no admin vouches for at now.
// Callers hold mu.
func (g *gate) unvouchedLocked(ids []peer.ID, now time.Time) []peer.ID {
	if g.open {
		return nil
	}
	var out []peer.ID
	for _, id := range ids {
		if len(g.vouchers(id, now)) == 0 {
			out = append(out, id)
		}
	}
	return out
}

// exclusiveLocked repairs a state that puts one peer in two tenants, which
// only a state file edited by hand or written before tenants were exclusive
// can hold. An admin stays in its own tenant; any other peer stays in the
// tenant that added it first. It reports whether it changed the state. The
// caller reindexes. Callers hold mu for writing.
func (g *gate) exclusiveLocked() bool {
	changed := false
	for p, vs := range g.members {
		keep, first := "", time.Time{}
		if g.admins[p] {
			keep = g.groupLocked(p)
		} else {
			for a := range vs {
				s := g.st.Admins[a.String()]
				if s == nil {
					continue
				}
				added := s.Peers[p.String()].Added
				if first.IsZero() || added.Before(first) || (added.Equal(first) && s.Tenant < keep) {
					keep, first = s.Tenant, added
				}
			}
		}
		for a := range vs {
			s := g.st.Admins[a.String()]
			if s == nil || s.Tenant == keep {
				continue
			}
			xlog.Warn("relay: a peer was in two tenants; keeping it in one", "peer", p, "dropped_from", a)
			delete(s.Peers, p.String())
			changed = true
		}
	}
	return changed
}

// tenantOf returns the tenant and the expiry of an enrolled admin.
func (g *gate) tenantOf(admin peer.ID) (string, time.Time, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	t, ok := g.tenants[admin]
	if !ok || !g.admins[admin] {
		return "", time.Time{}, false
	}
	return t.Tenant, t.Expires, true
}

// denied reports whether the tenant is on the deny list.
func (g *gate) denied(tenant string) bool {
	return g.deniedSet()[tenant]
}

func (g *gate) deniedSet() map[string]bool {
	if g.deny == nil {
		return nil
	}
	return g.deny()
}

// pendingCircuitTTL is how long AllowConnect holds the slot of a circuit while
// the relay opens the destination leg. That takes well under a second; the
// slot is short-lived because go-libp2p asks the ACL before its own checks, so
// a connect it refuses afterwards never reaches the destination leg and never
// frees the slot.
const pendingCircuitTTL = 10 * time.Second

// maxPendingPerSource is how many booked and not yet opened circuits one
// source peer may hold, so that one member cannot fill the quota of a tenant
// with connects that go nowhere. A tenant with a small circuit cap gets a
// lower bound; see pendingCapFor.
const maxPendingPerSource = 4

// pendingCapFor is the bound on the bookings of one source for a tenant cap
// of limit (0: no cap). Half of a small cap, and at least one, so that one
// member alone cannot hold every slot of the tenant.
func pendingCapFor(limit int) int {
	if limit <= 0 {
		return maxPendingPerSource
	}
	return min(maxPendingPerSource, max(1, limit/2))
}

// circuitBook counts the open circuits of each tenant. AllowConnect cannot see
// when a circuit ends, so it books a slot and the relay claims it when it
// opens the destination leg (see rateLimitedHost); closing that leg frees it.
type circuitBook struct {
	mu      sync.Mutex
	open    map[string]int
	pending []pendingCircuit
}

type pendingCircuit struct {
	tenant   string
	src, dst peer.ID
	at       time.Time
}

func newCircuitBook() *circuitBook { return &circuitBook{open: map[string]int{}} }

// pruneLocked drops the bookings that nobody claimed in time.
func (b *circuitBook) pruneLocked(now time.Time) {
	live := b.pending[:0]
	for _, p := range b.pending {
		if now.Sub(p.at) < pendingCircuitTTL {
			live = append(live, p)
		}
	}
	clear(b.pending[len(live):])
	b.pending = live
}

func (b *circuitBook) usedLocked(tenant string) int {
	n := b.open[tenant]
	for _, p := range b.pending {
		if p.tenant == tenant {
			n++
		}
	}
	return n
}

// book takes a slot for a circuit from src to dst if tenant has fewer than
// limit circuits and src holds fewer than pendingCapFor(limit) bookings; a
// limit of 0 sets no cap on the tenant.
func (b *circuitBook) book(tenant string, src, dst peer.ID, limit int, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	if limit > 0 && b.usedLocked(tenant) >= limit {
		return false
	}
	mine := 0
	for _, p := range b.pending {
		if p.src == src && p.tenant == tenant {
			mine++
		}
	}
	if mine >= pendingCapFor(limit) {
		return false
	}
	b.pending = append(b.pending, pendingCircuit{tenant: tenant, src: src, dst: dst, at: now})
	return true
}

// claim turns the oldest booked slot for dst into an open circuit. It returns
// the tenant, or "" when no slot was booked (the circuit is not a tenant's).
// The destination leg does not tell the source, so the slot is found by the
// destination; the slots of one tenant are alike, so a mix-up between two
// sources of a tenant changes no total. Every booking for dst is in the
// tenant of dst, as only an admin that vouches for dst books it and tenants
// are exclusive, so a claim never takes the slot of another tenant.
func (b *circuitBook) claim(dst peer.ID, now time.Time) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	for i, p := range b.pending {
		if p.dst != dst {
			continue
		}
		b.pending = append(b.pending[:i], b.pending[i+1:]...)
		b.open[p.tenant]++
		return p.tenant
	}
	return ""
}

// unbook drops the oldest booked slot for dst, for a destination leg that
// failed to open.
func (b *circuitBook) unbook(dst peer.ID, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	for i, p := range b.pending {
		if p.dst == dst {
			b.pending = append(b.pending[:i], b.pending[i+1:]...)
			return
		}
	}
}

func (b *circuitBook) release(tenant string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open[tenant] > 0 {
		b.open[tenant]--
	}
	if b.open[tenant] == 0 {
		delete(b.open, tenant)
	}
}

// circuitOpened is called when the relay has opened the destination leg of a
// circuit that AllowConnect allowed. The returned function frees the slot of
// the tenant, once, when the leg ends.
func (g *gate) circuitOpened(dest peer.ID) func() {
	tenant := g.book.claim(dest, g.now())
	if tenant == "" {
		return func() {}
	}
	var once sync.Once
	return func() { once.Do(func() { g.book.release(tenant) }) }
}

// circuitFailed is called when the destination leg of an allowed circuit
// could not be opened.
func (g *gate) circuitFailed(dest peer.ID) { g.book.unbook(dest, g.now()) }

// memberCapLocked is the number of members, pending ones included, that the
// tenant of set may hold in all its sets. A token can lower the relay default
// and never raise it; 0 means the default. Callers hold mu.
func (g *gate) memberCapLocked(set *adminSet) int {
	if set.Tenant != "" && set.MaxMembers > 0 && set.MaxMembers < g.maxPerSet {
		return set.MaxMembers
	}
	return g.maxPerSet
}

// passCapLocked is memberCapLocked for the open passes.
func (g *gate) passCapLocked(set *adminSet) int {
	if set.Tenant != "" && set.MaxPasses > 0 && set.MaxPasses < g.maxPasses {
		return set.MaxPasses
	}
	return g.maxPasses
}

// othersLocked sums f over the sets of the tenant of set, apart from the set
// stored under skip. It is 0 for a set that is not a tenant's. Callers hold mu.
func (g *gate) othersLocked(set *adminSet, skip string, f func(*adminSet) int) int {
	if set.Tenant == "" {
		return 0
	}
	n := 0
	for k, o := range g.st.Admins {
		if k != skip && o.Tenant == set.Tenant {
			n += f(o)
		}
	}
	return n
}

func memberCount(s *adminSet) int { return len(s.Peers) }

func (g *gate) openPassesLocked(s *adminSet, now time.Time) int {
	n := 0
	for _, ps := range s.Passes {
		if ps.UsedBy == "" && now.Before(ps.Expires) {
			n++
		}
	}
	return n
}

// tenantRate returns the rate limit in bytes per second that the tokens of
// the admins vouching for p set, or 0 for none. It is 0 when some admin of p
// sets no rate, as that admin may carry p's circuits without a limit. As
// tenants are exclusive (see foreignLocked), every admin of p is of p's own
// tenant: another tenant can neither lower nor lift the rate of p.
func (g *gate) tenantRate(p peer.ID) int64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	now := g.now()
	var rate int64
	for _, a := range g.vouchers(p, now) {
		set := g.st.Admins[a.String()]
		if _, ok := g.tenants[a]; !ok || set == nil || set.RateBPS <= 0 {
			return 0
		}
		if rate == 0 || set.RateBPS < rate {
			rate = set.RateBPS
		}
	}
	return rate
}

// effectiveRate combines the relay-wide rate of one circuit with the rate of a
// token: the token can lower the relay rate, never raise it.
func effectiveRate(relay, token int64) int64 {
	if token <= 0 || (relay > 0 && relay <= token) {
		return relay
	}
	return token
}
