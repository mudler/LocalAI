package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/xlog"

	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// A frontend that does not run a shared P2P identity sends each P2P operation
// to the one that does, over the peer link. Only another replica can open that
// link. The frontend that took the request authenticated and authorized it;
// the call carries the identity arguments the handler computed and never a
// cookie, a key or a header.

type p2pOwnerCall struct {
	Op string `json:"op"`
	// PeerID is the identity the caller targets.
	PeerID string `json:"peer_id"`
	// BudgetMS is the time the caller waits.
	BudgetMS int64           `json:"budget_ms"`
	Args     json.RawMessage `json:"args"`
}

type p2pOwnerReply struct {
	// NotOwner says that this replica does not run the identity: nothing ran.
	NotOwner bool            `json:"not_owner,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Err      *p2pWireError   `json:"error,omitempty"`
}

type p2pWireError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Mode    string `json:"mode,omitempty"`
	Need    string `json:"need,omitempty"`
}

const (
	p2pKindMode     = "mode"
	p2pKindInternal = "internal"
	p2pKindInvalid  = "invalid"
)

// p2pErrorKinds are the errors that keep their identity on the wire, in the
// order in which the handlers match them.
var p2pErrorKinds = []struct {
	kind string
	err  error
}{
	{"invite_invalid", p2papi.ErrInviteInvalid},
	{"rate_limited", p2papi.ErrRateLimited},
	{"sign_in_refused", p2papi.ErrSignInRefused},
	{"not_found", p2papi.ErrNotFound},
	{"forbidden", p2papi.ErrForbidden},
	{p2pKindInvalid, p2papi.ErrInvalid},
	{"conflict", p2papi.ErrConflict},
	{"limit_reached", p2papi.ErrLimitReached},
	{"pair_needs_account", p2papi.ErrPairNeedsAccount},
	{"needs_account", p2papi.ErrNeedsAccount},
	{"unavailable", p2papi.ErrUnavailable},
	{"split_unavailable", nodes.ErrSplitUnavailable},
}

func encodeP2PError(err error) *p2pWireError {
	out := &p2pWireError{Kind: p2pKindInternal, Message: err.Error()}
	var me *p2papi.ModeError
	if errors.As(err, &me) {
		out.Kind, out.Mode, out.Need = p2pKindMode, me.Mode, me.Need
		return out
	}
	for _, k := range p2pErrorKinds {
		if errors.Is(err, k.err) {
			out.Kind = k.kind
			break
		}
	}
	return out
}

// p2pRemoteError is an error of the owner: its message, and the sentinel the
// handlers match.
type p2pRemoteError struct {
	msg      string
	sentinel error
}

func (e *p2pRemoteError) Error() string { return e.msg }
func (e *p2pRemoteError) Unwrap() error { return e.sentinel }

func decodeP2PError(w *p2pWireError) error {
	if w.Kind == p2pKindMode {
		return &p2papi.ModeError{Mode: w.Mode, Need: w.Need}
	}
	out := &p2pRemoteError{msg: w.Message}
	for _, k := range p2pErrorKinds {
		if k.kind == w.Kind {
			out.sentinel = k.err
		}
	}
	return out
}

// p2pNone is the argument or result of an operation that has none.
type p2pNone struct{}

// p2pOp is one operation that can go to the owner.
type p2pOp[A, R any] struct {
	name    string
	timeout time.Duration
	// run does it on the P2P layer of this process.
	run func(context.Context, p2pService, A) (R, error)
}

// p2pServedOp is what the owner needs of an operation.
type p2pServedOp struct {
	// method is the method the operation serves.
	method  string
	timeout time.Duration
	serve   func(context.Context, p2pService, json.RawMessage) (any, error)
}

// p2pOps is the closed set of operations a replica accepts. What exists only
// on the P2P listener (redeem, routes, device sign-in) is not in it.
var p2pOps = map[string]p2pServedOp{}

func defineP2POp[A, R any](name, method string, timeout time.Duration, run func(context.Context, p2pService, A) (R, error)) p2pOp[A, R] {
	p2pOps[name] = p2pServedOp{method: method, timeout: timeout, serve: func(ctx context.Context, s p2pService, raw json.RawMessage) (any, error) {
		var args A
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, fmt.Errorf("%w: arguments of %s", p2papi.ErrInvalid, name)
		}
		return run(ctx, s, args)
	}}
	return p2pOp[A, R]{name: name, timeout: timeout, run: run}
}

type (
	p2pByArgs struct {
		By  string             `json:"by"`
		Req p2papi.MintRequest `json:"req"`
	}
	p2pIDArgs struct {
		ID    string `json:"id,omitempty"`
		User  string `json:"user,omitempty"`
		Owner string `json:"owner,omitempty"`
		Label string `json:"label,omitempty"`
		By    string `json:"by,omitempty"`
		Code  string `json:"code,omitempty"`
		Addr  string `json:"addr,omitempty"`
		Node  string `json:"node_id,omitempty"`
	}
	p2pLimitArgs struct {
		ID  string                       `json:"id"`
		Req p2papi.SetRelayLimitsRequest `json:"req"`
	}
	p2pMyMintArgs struct {
		User string               `json:"user"`
		Req  p2papi.MyMintRequest `json:"req"`
	}
	p2pSplitArgs struct {
		ID  string                   `json:"id"`
		Req p2papi.SplitWorkerUpdate `json:"req"`
	}
)

func p2pDone(err error) (p2pNone, error) { return p2pNone{}, err }

var (
	opLAN = defineP2POp("lan", "LAN", 10*time.Second, func(ctx context.Context, s p2pService, _ p2pNone) (p2papi.LANState, error) {
		return s.LAN(ctx)
	})
	opDecideLAN = defineP2POp("decide_lan", "DecideLAN", 10*time.Second, func(ctx context.Context, s p2pService, req p2papi.LANDecision) (p2pNone, error) {
		return p2pDone(s.DecideLAN(ctx, req))
	})
	opStatus = defineP2POp("status", "Status", 10*time.Second, func(ctx context.Context, s p2pService, _ p2pNone) (p2papi.Status, error) {
		return s.Status(ctx)
	})
	opMintInvite = defineP2POp("mint_invite", "MintInvite", 30*time.Second, func(ctx context.Context, s p2pService, a p2pByArgs) (p2papi.MintResult, error) {
		return s.MintInvite(ctx, a.By, a.Req)
	})
	opListInvites = defineP2POp("list_invites", "ListInvites", 15*time.Second, func(ctx context.Context, s p2pService, _ p2pNone) ([]p2papi.InviteView, error) {
		return s.ListInvites(ctx)
	})
	opCancelInvite = defineP2POp("cancel_invite", "CancelInvite", 30*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.CancelInvite(ctx, a.ID))
	})
	opListDevices = defineP2POp("list_devices", "ListDevices", 15*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) ([]p2papi.DeviceView, error) {
		return s.ListDevices(ctx, a.Owner)
	})
	opRenameDevice = defineP2POp("rename_device", "RenameDevice", 15*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.RenameDevice(ctx, a.ID, a.Label))
	})
	opRevokeDevice = defineP2POp("revoke_device", "RevokeDevice", 30*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.RevokeDevice(ctx, a.ID, a.By))
	})
	opListRelays = defineP2POp("list_relays", "ListRelays", 15*time.Second, func(ctx context.Context, s p2pService, _ p2pNone) ([]p2papi.Relay, error) {
		return s.ListRelays(ctx)
	})
	opAddRelay = defineP2POp("add_relay", "AddRelay", 60*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2papi.Relay, error) {
		return s.AddRelay(ctx, a.Addr, a.Label, a.Code)
	})
	opRemoveRelay = defineP2POp("remove_relay", "RemoveRelay", 30*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.RemoveRelay(ctx, a.ID))
	})
	opCheckRelay = defineP2POp("check_relay", "CheckRelay", 60*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2papi.RelayCheck, error) {
		return s.CheckRelay(ctx, a.ID)
	})
	opSyncRelay = defineP2POp("sync_relay", "SyncRelay", 60*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2papi.Relay, error) {
		return s.SyncRelay(ctx, a.ID)
	})
	opClaimRelay = defineP2POp("claim_relay", "ClaimRelay", 60*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2papi.Relay, error) {
		return s.ClaimRelay(ctx, a.ID, a.Code)
	})
	opRelayLimits = defineP2POp("relay_limits", "RelayLimits", 30*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2papi.RelayLimitsInfo, error) {
		return s.RelayLimits(ctx, a.ID)
	})
	opSetRelayLimits = defineP2POp("set_relay_limits", "SetRelayLimits", 60*time.Second, func(ctx context.Context, s p2pService, a p2pLimitArgs) (p2papi.RelayLimitsInfo, error) {
		return s.SetRelayLimits(ctx, a.ID, a.Req)
	})
	opRegenerateIdentity = defineP2POp("regenerate_identity", "RegenerateIdentity", 60*time.Second, func(ctx context.Context, s p2pService, _ p2pNone) (p2papi.Status, error) {
		return s.RegenerateIdentity(ctx)
	})
	opMyPairing = defineP2POp("my_pairing", "MyPairing", 15*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2papi.MyPairing, error) {
		return s.MyPairing(ctx, a.User)
	})
	opMintMyInvite = defineP2POp("mint_my_invite", "MintMyInvite", 30*time.Second, func(ctx context.Context, s p2pService, a p2pMyMintArgs) (p2papi.MintResult, error) {
		return s.MintMyInvite(ctx, a.User, a.Req)
	})
	opListMyInvites = defineP2POp("list_my_invites", "ListMyInvites", 15*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) ([]p2papi.InviteView, error) {
		return s.ListMyInvites(ctx, a.User)
	})
	opCancelMyInvite = defineP2POp("cancel_my_invite", "CancelMyInvite", 30*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.CancelMyInvite(ctx, a.User, a.ID))
	})
	opListMyDevices = defineP2POp("list_my_devices", "ListMyDevices", 15*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) ([]p2papi.DeviceView, error) {
		return s.ListMyDevices(ctx, a.User)
	})
	opRenameMyDevice = defineP2POp("rename_my_device", "RenameMyDevice", 15*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.RenameMyDevice(ctx, a.User, a.ID, a.Label))
	})
	opRevokeMyDevice = defineP2POp("revoke_my_device", "RevokeMyDevice", 30*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.RevokeMyDevice(ctx, a.User, a.ID))
	})
	opListSplitWorkers = defineP2POp("list_split_workers", "ListSplitWorkers", 15*time.Second, func(ctx context.Context, s p2pService, _ p2pNone) (p2papi.SplitWorkerList, error) {
		return s.ListSplitWorkers(ctx)
	})
	opSetSplitWorker = defineP2POp("set_split_worker", "SetSplitWorker", 30*time.Second, func(ctx context.Context, s p2pService, a p2pSplitArgs) (p2papi.SplitWorkerView, error) {
		return s.SetSplitWorker(ctx, a.ID, a.Req)
	})
	opSplitAssignment = defineP2POp("split_assignment", "SplitAssignment", 15*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (workerctl.SplitAssignment, error) {
		return s.splitAssignment(ctx, a.Node)
	})
	opDetachSplitWorkers = defineP2POp("detach_split_workers", "DetachSplitWorkers", 30*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (int, error) {
		return s.detachSplitWorkers(ctx, a.Node)
	})
	// Short: a disabled user's devices must not wait for a slow owner, and
	// the store path runs when this fails.
	opRevokeUserDevices = defineP2POp("revoke_user_devices", "RevokeUserDevices", 10*time.Second, func(ctx context.Context, s p2pService, a p2pIDArgs) (p2pNone, error) {
		return p2pDone(s.revokeUserDevices(ctx, a.User, a.By))
	})
)

// serveOwnerCall runs a call of another frontend on the P2P layer of this one,
// never on the routed one, so a call cannot go on or loop.
func (n *p2pNet) serveOwnerCall(data []byte) []byte {
	answer := func(r p2pOwnerReply) []byte {
		raw, err := json.Marshal(r)
		if err != nil {
			xlog.Error("P2P: could not encode the answer to another frontend", "error", err)
			raw, _ = json.Marshal(p2pOwnerReply{Err: &p2pWireError{Kind: p2pKindInternal, Message: "could not encode the answer"}})
		}
		return raw
	}
	var call p2pOwnerCall
	if err := json.Unmarshal(data, &call); err != nil {
		return answer(p2pOwnerReply{Err: &p2pWireError{Kind: p2pKindInvalid, Message: "invalid request"}})
	}
	op, ok := p2pOps[call.Op]
	if !ok {
		return answer(p2pOwnerReply{Err: &p2pWireError{Kind: p2pKindInvalid, Message: "invalid request: unknown operation"}})
	}
	if rt, _ := n.runtime(); rt == nil || rt.host.ID().String() != call.PeerID {
		return answer(p2pOwnerReply{NotOwner: true})
	}
	budget := op.timeout
	if b := time.Duration(call.BudgetMS) * time.Millisecond; b > 0 && b < budget {
		budget = b
	}
	ctx, cancel := context.WithTimeout(appContext(n.app.ApplicationConfig()), budget)
	defer cancel()
	res, err := op.serve(ctx, p2pService{n: n}, call.Args)
	if err != nil {
		xlog.Debug("P2P: a call of another frontend failed", "op", call.Op, "error", err)
		return answer(p2pOwnerReply{Err: encodeP2PError(err)})
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return answer(p2pOwnerReply{Err: encodeP2PError(err)})
	}
	return answer(p2pOwnerReply{Result: raw})
}

// serveOwnerCalls serves the calls sent to this replica, whether or not it
// runs an identity now.
func (n *p2pNet) serveOwnerCalls() error {
	c := n.cluster.Load()
	if c == nil || c.replies == nil {
		return nil
	}
	sub, err := c.replies.SubscribeReply(messaging.P2POwnerCallSubject(c.self), func(data []byte, reply func([]byte)) {
		reply(n.serveOwnerCall(data))
	})
	if err != nil {
		return fmt.Errorf("p2p: serving the calls of other frontends: %w", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.clusterSubs = append(n.clusterSubs, sub)
	return nil
}
