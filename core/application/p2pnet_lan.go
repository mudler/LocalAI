package application

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/mudler/xlog"

	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2ppair"
)

// Only the host that owns the identity holds comparisons. Each one lives
// exactly as long as its authenticated stream, including during shutdown.
type lanSessions struct {
	name    string
	runtime atomic.Pointer[p2pRuntime]
	limit   p2ppair.Limiter
	mu      sync.Mutex
	pending map[string]*lanSession
}

// A rate limit alone lets one LAN host that makes up peer IDs queue prompts
// on every administrator screen for as long as it keeps connecting. Cap the
// comparisons that wait for a decision, per source address and in total.
const (
	maxLANPendingPerSource = 2
	maxLANPending          = 8
)

type lanSession struct {
	source   string
	view     p2papi.LANPeer
	decision chan bool
	decided  bool
}

func newLANSessions(name string) *lanSessions {
	// Keep unsolicited LAN attempts out of the invite redemption budget.
	return &lanSessions{name: name, limit: newGlobalLimiter(p2ppair.NewLimiter(nil), redeemGlobalMax, redeemGlobalWindow), pending: make(map[string]*lanSession)}
}

// Both screens order the authenticated identities and their committed
// 32-byte nonces together. Display names never enter the comparison.
func lanWords(a, b p2pnet.ID, na, nb []byte) []string {
	if a > b {
		a, b = b, a
		na, nb = nb, na
	}
	return strings.Fields(p2ppair.Phrase(a, b, "localai/lan/1\x00"+string(na)+string(nb)))
}

func (l *lanSessions) begin(local, remote p2pnet.ID, name, version, source string, localNonce, remoteNonce []byte) (<-chan bool, func(bool), bool) {
	rt := l.runtime.Load()
	if rt == nil || rt.ctx.Err() != nil || local == remote || remote == "" || len(localNonce) != 32 || len(remoteNonce) != 32 || rt.paired(remote) {
		return nil, nil, false
	}
	id := remote.String()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending[id] != nil {
		return nil, nil, false
	}
	perSource := 0
	for _, other := range l.pending {
		if other.source == source {
			perSource++
		}
	}
	if perSource >= maxLANPendingPerSource || len(l.pending) >= maxLANPending {
		return nil, nil, false
	}
	ok, refund := l.limit.Attempt(remote, source)
	if !ok {
		return nil, nil, false
	}
	session := &lanSession{source: source, decision: make(chan bool, 1), view: p2papi.LANPeer{
		PeerID: id, Name: name, Version: version, SessionID: uuid.NewString(), Words: lanWords(local, remote, localNonce, remoteNonce),
	}}
	l.pending[id] = session
	finish := func(mutual bool) {
		l.mu.Lock()
		if l.pending[id] != session {
			l.mu.Unlock()
			return
		}
		delete(l.pending, id)
		approved := session.view.Approved
		l.mu.Unlock()
		if !mutual || !approved || rt.ctx.Err() != nil {
			return
		}
		refund()
		if err := rt.pair.PairLAN(rt.ctx, remote, name); err != nil {
			xlog.Warn("P2P: could not save a LAN pair", "error", err)
			return
		}
		rt.changed("pair")
		if rt.relays != nil {
			rt.relays.PeerAdded(id)
		}
	}
	return session.decision, finish, true
}

func (s p2pService) LAN(context.Context) (p2papi.LANState, error) {
	rt, _ := s.n.runtime()
	state := p2papi.LANState{Peers: []p2papi.LANPeer{}}
	if rt == nil || rt.lan == nil || rt.ctx.Err() != nil {
		return state, nil
	}
	l := rt.lan
	state.Enabled, state.Name = true, l.name
	l.mu.Lock()
	for _, session := range l.pending {
		if !session.decided || session.view.Approved {
			state.Peers = append(state.Peers, session.view)
		}
	}
	l.mu.Unlock()
	slices.SortFunc(state.Peers, func(a, b p2papi.LANPeer) int { return strings.Compare(a.PeerID, b.PeerID) })
	return state, nil
}

func (s p2pService) DecideLAN(_ context.Context, req p2papi.LANDecision) error {
	rt, _ := s.n.runtime()
	if rt == nil || rt.lan == nil || rt.ctx.Err() != nil {
		return p2papi.ErrConflict
	}
	l := rt.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	session := l.pending[req.PeerID]
	if session == nil || session.view.SessionID != req.SessionID || session.decided || req.Approve == nil {
		return p2papi.ErrConflict
	}
	session.decided = true
	session.view.Approved = *req.Approve
	session.decision <- *req.Approve
	return nil
}
