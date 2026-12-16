package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/config"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/p2pnet"
)

// p2pOwnerCacheTTL bounds how long a frontend acts on a read owner record. A
// broadcast of a change and every failed call drop it sooner.
const p2pOwnerCacheTTL = 3 * time.Second

const p2pUnreachableMessage = "P2P runs on another frontend that shares this identity, and it cannot be reached now. Another frontend takes it over within a minute."

var errP2POwnerUnavailable = fmt.Errorf("%w: %s", p2papi.ErrUnavailable, p2pUnreachableMessage)

// p2pOwnerCache keeps what a frontend read about the owner of its identity.
type p2pOwnerCache struct {
	mu  sync.Mutex
	gen uint64

	peer     string
	at       time.Time
	instance string
	found    bool
	live     bool

	// The peer ID of the identity file, read again when the file changes.
	idPath string
	idMod  time.Time
	idSize int64
	id     p2pnet.ID
}

func (c *p2pOwnerCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.at = time.Time{}
}

// identityPeer is the peer ID of the identity file at path; false when there
// is none to read.
func (c *p2pOwnerCache) identityPeer(path string) (p2pnet.ID, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.idPath == path && c.idMod.Equal(fi.ModTime()) && c.idSize == fi.Size() {
		return c.id, true
	}
	id, err := p2pnet.IdentityPeerID(path)
	if err != nil {
		return "", false
	}
	c.idPath, c.idMod, c.idSize, c.id = path, fi.ModTime(), fi.Size(), id
	return id, true
}

func (c *p2pOwnerCache) lookup(ctx context.Context, cl *p2pCluster, peer string) (instance string, found, live bool, err error) {
	c.mu.Lock()
	if c.peer == peer && time.Since(c.at) < p2pOwnerCacheTTL {
		defer c.mu.Unlock()
		return c.instance, c.found, c.live, nil
	}
	gen := c.gen
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, p2pOwnerTimeout)
	defer cancel()
	rec, found, err := cl.store.Lookup(ctx, peer)
	if err != nil {
		return "", false, false, err
	}
	if found && rec.Instance != "" && rec.Instance != cl.self {
		if live, err = cl.live(ctx, rec.Instance); err != nil {
			return "", false, false, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A change that arrived during the read makes it stale.
	if c.gen == gen {
		c.peer, c.at, c.instance, c.found, c.live = peer, time.Now(), rec.Instance, found, live
	}
	return rec.Instance, found, live, nil
}

// p2pMode is the mode the settings of this frontend ask for, or off.
func (n *p2pNet) p2pMode() config.P2PMode {
	mode, _, err := config.ResolveP2PMode(n.app.ApplicationConfig().P2P.Mode, n.app.AuthDB() != nil)
	if err != nil {
		return config.P2PModeOff
	}
	return mode
}

// route says which replica serves the P2P operations of this frontend: an
// empty instance means this one. errP2POwnerUnavailable means that another
// one runs the identity and cannot serve now.
func (n *p2pNet) route(ctx context.Context) (instance, peer string, err error) {
	c := n.cluster.Load()
	if c == nil || c.replies == nil {
		return "", "", nil
	}
	// A request that arrived over P2P is on the process that runs the host.
	if _, ok := p2papi.PeerFrom(ctx); ok {
		return "", "", nil
	}
	n.mu.Lock()
	running, waiting := n.rt != nil, n.waitingForIdentity
	n.mu.Unlock()
	if running || n.p2pMode() == config.P2PModeOff {
		return "", "", nil
	}
	cfg := n.app.ApplicationConfig()
	path, err := config.ResolveP2PIdentityPath(cfg.P2P.IdentityPath, cfg.DataPath)
	if err != nil {
		return "", "", nil
	}
	id, ok := n.owner.identityPeer(path)
	if !ok {
		return "", "", nil
	}
	instance, found, live, err := n.owner.lookup(ctx, c, id.String())
	if err != nil {
		xlog.Warn("P2P: could not find the frontend that runs the identity", "error", err)
		return "", "", errP2POwnerUnavailable
	}
	switch {
	case !found || instance == c.self:
		return "", "", nil
	case instance == "" && !waiting:
		return "", "", nil
	case instance == "" || !live:
		// Released and not taken over yet, or its holder is gone: answering
		// for itself, this frontend would say something else than the next
		// owner does.
		return "", "", errP2POwnerUnavailable
	}
	return instance, id.String(), nil
}

// ask sends one call to the owner. nothingRan reports a failure that proves
// that the operation did not run.
func (n *p2pNet) ask(ctx context.Context, instance, peer, op string, timeout time.Duration, args any, out any) (nothingRan bool, err error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return false, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	if timeout <= 0 {
		return false, context.DeadlineExceeded
	}
	req, err := json.Marshal(p2pOwnerCall{Op: op, PeerID: peer, BudgetMS: timeout.Milliseconds(), Args: raw})
	if err != nil {
		return false, err
	}
	data, err := n.cluster.Load().replies.RequestInstance(instance, messaging.P2POwnerCallSubject(instance), req, timeout)
	switch {
	case errors.Is(err, messaging.ErrNotDelivered):
		return true, err
	case errors.Is(err, messaging.ErrPayloadTooLarge):
		return false, fmt.Errorf("%w: the request is too large to send to the frontend that runs P2P", p2papi.ErrUnavailable)
	case err != nil:
		xlog.Warn("P2P: the frontend that runs P2P did not answer", "op", op, "instance", instance, "error", err)
		return false, fmt.Errorf("%w: the frontend that runs P2P did not answer; the outcome is not known", p2papi.ErrUnavailable)
	}
	var rep p2pOwnerReply
	if err := json.Unmarshal(data, &rep); err != nil {
		return false, fmt.Errorf("%w: the frontend that runs P2P gave an answer that cannot be read; the outcome is not known", p2papi.ErrUnavailable)
	}
	switch {
	case rep.NotOwner:
		return true, errors.New("the frontend does not run the identity")
	case rep.Err != nil:
		return false, decodeP2PError(rep.Err)
	}
	if err := json.Unmarshal(rep.Result, out); err != nil {
		return false, fmt.Errorf("%w: the frontend that runs P2P gave an answer that cannot be read", p2papi.ErrUnavailable)
	}
	return false, nil
}

// call runs the operation here, or on the frontend that runs the identity.
func (o p2pOp[A, R]) call(ctx context.Context, n *p2pNet, args A) (R, error) {
	var zero R
	for attempt := 0; ; attempt++ {
		instance, peer, err := n.route(ctx)
		if err != nil {
			return zero, err
		}
		if instance == "" {
			return o.run(ctx, p2pService{n: n}, args)
		}
		var out R
		nothingRan, err := n.ask(ctx, instance, peer, o.name, o.timeout, args, &out)
		if err != nil {
			n.owner.invalidate()
		}
		switch {
		case err == nil:
			return out, nil
		case !nothingRan:
			// Never again: a mint or a revoke must not run twice.
			return zero, err
		case attempt > 0:
			xlog.Warn("P2P: the frontend that runs P2P cannot be reached", "op", o.name, "instance", instance, "error", err)
			return zero, errP2POwnerUnavailable
		}
	}
}

// p2pRouted is the P2P layer as the handlers and the assistant see it: the
// local one on the frontend that runs the identity, and a forwarder on the
// others. What exists only on the P2P listener, and the pairing policy (a
// row of the shared database), is never forwarded.
type p2pRouted struct{ p2pService }

var (
	_ p2papi.Service      = p2pRouted{}
	_ p2papi.UserService  = p2pRouted{}
	_ p2papi.SplitService = p2pRouted{}
)

func (a *Application) routedP2P() p2pRouted { return p2pRouted{p2pService{n: a.p2p()}} }

func (r p2pRouted) LAN(ctx context.Context) (p2papi.LANState, error) {
	return opLAN.call(ctx, r.n, p2pNone{})
}

func (r p2pRouted) DecideLAN(ctx context.Context, req p2papi.LANDecision) error {
	_, err := opDecideLAN.call(ctx, r.n, req)
	return err
}

// Status answers also when the owner cannot, and says why.
func (r p2pRouted) Status(ctx context.Context) (p2papi.Status, error) {
	st, err := opStatus.call(ctx, r.n, p2pNone{})
	if errors.Is(err, p2papi.ErrUnavailable) {
		return p2papi.Status{
			Mode: string(r.n.p2pMode()), Enabled: true, Error: p2pUnreachableMessage,
			Addrs: []string{}, Reservations: []string{}, HintRelays: []string{}, Reachability: "unknown",
		}, nil
	}
	return st, err
}

func (r p2pRouted) MintInvite(ctx context.Context, by string, req p2papi.MintRequest) (p2papi.MintResult, error) {
	return opMintInvite.call(ctx, r.n, p2pByArgs{By: by, Req: req})
}

func (r p2pRouted) ListInvites(ctx context.Context) ([]p2papi.InviteView, error) {
	return opListInvites.call(ctx, r.n, p2pNone{})
}

func (r p2pRouted) CancelInvite(ctx context.Context, id string) error {
	_, err := opCancelInvite.call(ctx, r.n, p2pIDArgs{ID: id})
	return err
}

func (r p2pRouted) ListDevices(ctx context.Context, owner string) ([]p2papi.DeviceView, error) {
	return opListDevices.call(ctx, r.n, p2pIDArgs{Owner: owner})
}

func (r p2pRouted) RenameDevice(ctx context.Context, id, label string) error {
	_, err := opRenameDevice.call(ctx, r.n, p2pIDArgs{ID: id, Label: label})
	return err
}

func (r p2pRouted) RevokeDevice(ctx context.Context, id, by string) error {
	_, err := opRevokeDevice.call(ctx, r.n, p2pIDArgs{ID: id, By: by})
	return err
}

func (r p2pRouted) ListRelays(ctx context.Context) ([]p2papi.Relay, error) {
	return opListRelays.call(ctx, r.n, p2pNone{})
}

func (r p2pRouted) AddRelay(ctx context.Context, addr, label, claimCode string) (p2papi.Relay, error) {
	return opAddRelay.call(ctx, r.n, p2pIDArgs{Addr: addr, Label: label, Code: claimCode})
}

func (r p2pRouted) RemoveRelay(ctx context.Context, id string) error {
	_, err := opRemoveRelay.call(ctx, r.n, p2pIDArgs{ID: id})
	return err
}

func (r p2pRouted) CheckRelay(ctx context.Context, id string) (p2papi.RelayCheck, error) {
	return opCheckRelay.call(ctx, r.n, p2pIDArgs{ID: id})
}

func (r p2pRouted) SyncRelay(ctx context.Context, id string) (p2papi.Relay, error) {
	return opSyncRelay.call(ctx, r.n, p2pIDArgs{ID: id})
}

func (r p2pRouted) ClaimRelay(ctx context.Context, id, code string) (p2papi.Relay, error) {
	return opClaimRelay.call(ctx, r.n, p2pIDArgs{ID: id, Code: code})
}

func (r p2pRouted) RelayLimits(ctx context.Context, id string) (p2papi.RelayLimitsInfo, error) {
	return opRelayLimits.call(ctx, r.n, p2pIDArgs{ID: id})
}

func (r p2pRouted) SetRelayLimits(ctx context.Context, id string, req p2papi.SetRelayLimitsRequest) (p2papi.RelayLimitsInfo, error) {
	return opSetRelayLimits.call(ctx, r.n, p2pLimitArgs{ID: id, Req: req})
}

func (r p2pRouted) RegenerateIdentity(ctx context.Context) (p2papi.Status, error) {
	return opRegenerateIdentity.call(ctx, r.n, p2pNone{})
}

func (r p2pRouted) MyPairing(ctx context.Context, user string) (p2papi.MyPairing, error) {
	return opMyPairing.call(ctx, r.n, p2pIDArgs{User: user})
}

func (r p2pRouted) MintMyInvite(ctx context.Context, user string, req p2papi.MyMintRequest) (p2papi.MintResult, error) {
	return opMintMyInvite.call(ctx, r.n, p2pMyMintArgs{User: user, Req: req})
}

func (r p2pRouted) ListMyInvites(ctx context.Context, user string) ([]p2papi.InviteView, error) {
	return opListMyInvites.call(ctx, r.n, p2pIDArgs{User: user})
}

func (r p2pRouted) CancelMyInvite(ctx context.Context, user, id string) error {
	_, err := opCancelMyInvite.call(ctx, r.n, p2pIDArgs{User: user, ID: id})
	return err
}

func (r p2pRouted) ListMyDevices(ctx context.Context, user string) ([]p2papi.DeviceView, error) {
	return opListMyDevices.call(ctx, r.n, p2pIDArgs{User: user})
}

func (r p2pRouted) RenameMyDevice(ctx context.Context, user, id, label string) error {
	_, err := opRenameMyDevice.call(ctx, r.n, p2pIDArgs{User: user, ID: id, Label: label})
	return err
}

func (r p2pRouted) RevokeMyDevice(ctx context.Context, user, id string) error {
	_, err := opRevokeMyDevice.call(ctx, r.n, p2pIDArgs{User: user, ID: id})
	return err
}

func (r p2pRouted) ListSplitWorkers(ctx context.Context) (p2papi.SplitWorkerList, error) {
	return opListSplitWorkers.call(ctx, r.n, p2pNone{})
}

func (r p2pRouted) SetSplitWorker(ctx context.Context, id string, req p2papi.SplitWorkerUpdate) (p2papi.SplitWorkerView, error) {
	return opSetSplitWorker.call(ctx, r.n, p2pSplitArgs{ID: id, Req: req})
}
