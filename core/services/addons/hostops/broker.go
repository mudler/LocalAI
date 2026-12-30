// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/modelsprobe"
	"github.com/mudler/xlog"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Errors a Handler returns to say what went wrong. Any other error is an
// outage (503), never a refusal.
var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrBadRequest = errors.New("invalid request")
	// ErrForbidden is the refusal of an inbound operation: the add-on has no
	// right to what it named.
	ErrForbidden = errors.New("forbidden")
)

// errNotAllowed is a refusal that is answered as such. A bare ErrForbidden
// keeps the answer "runtime endpoint closed", on which the callers of the older
// operations stop; only newer operations use this one.
var errNotAllowed = fmt.Errorf("%w: not allowed", ErrForbidden)

// errNotCommitted asks the caller to try again after the upgrade committed.
var errNotCommitted = errors.New("not committed yet")

// Call is what a handler receives. The actor is the one of the live request,
// never a value from the arguments.
type Call struct {
	AddonID, OperationID string
	// ResourceID is the resource of the live request, as the host put it in
	// the envelope (for an action tool, the key of the chat). It is never a
	// value from the arguments.
	ResourceID string
	// Scope is the scope of the live request's authority.
	Scope string
	// ChatID and ChatPrincipal name the chat the live request was made for,
	// from the host's own record of it (InFlight), never from the envelope
	// or the arguments. Both are empty for a request no chat made.
	ChatID, ChatPrincipal string
	// Actor is zero for an inbound operation and for a System operation that
	// runs in the background. A handler must then touch nothing of a user.
	Actor     contract.Actor
	Arguments json.RawMessage
	// Lease is set when only a job lease keeps the request live: the call
	// comes from a background job after the turn that started it ended, so
	// no person can be asked anything (see InFlight.Lease).
	Lease bool
	// Credential is set for the credentials., branding., setup. and users.limit. operations alone:
	// the grant key of the package that calls and, for credentials., what it
	// may write.
	Credential CredentialScope
	// Uncommitted is set for the credentials., branding., setup., users.limit. and instance operations
	// (answersCandidate), when the caller is the process of an upgrade that
	// has not committed. Nothing may then be changed. For credentials.,
	// Credential holds what it will be allowed.
	Uncommitted bool
	// Chain is where the live request stands in a chain of reactions, from
	// the host's record of it; the zero chain for a request no event caused.
	Chain contract.EventChain
	// Privacy is the privacy level of the call that the live request serves,
	// from the same record. The HTTP context of a callback carries none.
	Privacy privacy.Level
	// ChatFiles is set when the call runs under the apply of a write tool
	// that declares chatFiles, below the scope of the operation (see
	// Spec.ChatFiles). ChatID then names the chat of that apply.
	ChatFiles bool
	// Holds reports whether this runtime may call another operation. Nil
	// holds nothing: read it through holdsOp.
	Holds func(op string) bool
}

// holdsOp is Holds, false when there is none.
func (c Call) holdsOp(op string) bool { return c.Holds != nil && c.Holds(op) }

type Handler func(ctx context.Context, call Call) (json.RawMessage, error)

// ScopeInbound is the authorization class of an operation that an add-on starts
// on its own, with no user behind it: a message that arrives from outside. It
// is authorized by the credential of the live incarnation alone, so the call has
// no actor and no feature check, and the handler must find its authority in the
// host's own records (for a connector, the stored binding), never in the
// arguments.
const ScopeInbound = "inbound"

// ScopeDelegated is the authorization class of an operation that an add-on
// makes for one person who delegated it something: a binding to write to or
// a model to run. Like an inbound operation it needs no live request and the
// broker checks no feature, because a background call has no actor. The
// handler finds its authority in the person's delegation (see
// DelegatedHost), never in the arguments. When the operation ID names a live
// request of a person, Call.Actor is that person, so the handler can find
// their delegation and refuse one of somebody else.
const ScopeDelegated = "delegated"

const (
	// backgroundPerAddon bounds the results of background calls the host
	// remembers for one add-on.
	backgroundPerAddon = 32
	// backgroundRunning bounds the non-idempotent System calls one add-on
	// runs at once with nobody asking. Idempotent ones have their own bound.
	backgroundRunning = 4
	// backgroundIDBytes bounds an operation ID that the add-on chose itself.
	backgroundIDBytes = 256
)

// Spec declares one host operation. Scope is "read", "apply", "act" or
// ScopeInbound. Feature is the permission the actor must hold; it is required
// except for ScopeInbound, which has no actor. Admin marks an operation only an
// administrator may run, on top of the feature.
type Spec struct {
	Op, Scope, Feature string
	// Idempotent runs the operation once for one operation ID: a repeat gets
	// the first result. PerArguments counts calls with other arguments as
	// other calls, for an operation that one request makes more than once.
	Idempotent   bool
	PerArguments bool
	Admin        bool
	// System marks an operation of the instance itself, under a privileged
	// name. It also runs in the background: with no live request, with no
	// actor, on the grant of the add-on alone. With a live request it needs
	// an administrator (see SetSystemAdminCheck) on an add-on page (see
	// WithPageCall) and Feature is not asked. A chat, a paired client and a
	// job lease never reach it.
	//
	// The add-on chooses the operation ID it sends, so it can always make the
	// background call. The checks of a live call limit what an add-on does
	// for a person it names truthfully; they do not confine the add-on. The
	// grant does. An add-on must therefore not make a System call from inside
	// an action a model started.
	//
	// The handler of a System operation must not return a secret or the data
	// of a person, since the background call reaches it with nobody asking,
	// and it must write its audit entry with a zero actor too.
	System bool
	// NodeBound marks a System operation that reads or changes the one node
	// it runs on, such as the models and backends installed there. Where the
	// host has no single node (see DisableSystem), only these are refused.
	// Every System operation must decide this explicitly.
	NodeBound bool
	// Timeout replaces the default for the scope when it is set.
	Timeout time.Duration
	// ChatFiles lets an act operation run under one more request: the apply
	// of a write tool that declares chatFiles, made for a chat (see
	// contract.ToolDefinition.ChatFiles). The handler gets Call.ChatFiles and
	// must keep such a call to that chat's own folder. Every other apply,
	// and every request that no chat made, still needs an act request.
	ChatFiles bool
	Handler   Handler
}

const (
	idempotentEntries = 256
	idempotentTTL     = time.Hour
)

// Broker holds the registered operations. It serves none until one is
// registered, and an add-on gets only the operations its prefix list allows.
type Broker struct {
	inflight *InFlight
	has      func(userID, feature string) bool
	admin    func(actor contract.Actor) bool
	// systemAdmin and systemOff govern the System operations.
	systemAdmin func(actor contract.Actor) bool
	systemOff   string
	// candidate names the operation that has yet to commit a generation.
	candidate func(addonID string, generation uint64) (operationID, identity string, ok bool)
	limits    contract.Limits
	now       func() time.Time

	mu    sync.Mutex
	specs map[string]Spec
	done  map[string]*cached
	// background holds the results of background calls apart from done: a
	// person's result never answers one, nor the reverse, and IDs the add-on
	// invents cannot fill the places of the other calls.
	background map[string]*cached
	// running counts the non-idempotent background System calls per add-on.
	running map[string]int
	// large is held by the one request over the payload limit in progress.
	large chan struct{}
	// datasets is set by RegisterEngineDatasets and read by finetune.start.
	datasets *datasetIndex
}

type cached struct {
	ready  chan struct{}
	result json.RawMessage
	err    error
	at     time.Time
}

// New builds a broker. has answers whether a user holds a feature; a nil has
// refuses every operation.
func New(inflight *InFlight, has func(userID, feature string) bool, limits contract.Limits) *Broker {
	return &Broker{inflight: inflight, has: has, limits: limits, now: time.Now, specs: map[string]Spec{}, done: map[string]*cached{}, background: map[string]*cached{}, running: map[string]int{}, large: make(chan struct{}, 1)}
}

// SetAdminCheck sets the answer to whether an actor is an administrator. It is
// the check of the operations marked Admin, and it decides in every mode: the
// broker does not shortcut the local owner. Without it every such operation is
// refused. It is set once, before the broker serves.
func (b *Broker) SetAdminCheck(admin func(actor contract.Actor) bool) { b.admin = admin }

// SetSystemAdminCheck sets the answer to whether the person and the
// credential of a live call may run a System operation. It is apart from the
// check of SetAdminCheck, which asks the account only: here a limited API key
// of an administrator must be refused. Without it every live System call is
// refused. It is set once, before the broker serves.
func (b *Broker) SetSystemAdminCheck(admin func(actor contract.Actor) bool) { b.systemAdmin = admin }

// DisableSystem refuses every node-bound System operation with this message,
// for a deployment that cannot run them. An empty message leaves them on. It
// is set once, before the broker serves.
func (b *Broker) DisableSystem(message string) { b.systemOff = message }

// OperationRefusal is why the host refuses the operation, or "" when it can
// run. It answers with the same message as the call itself.
func (b *Broker) OperationRefusal(op string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if spec, ok := b.specs[op]; ok && spec.System && spec.NodeBound {
		return b.systemOff
	}
	return ""
}

// SetCandidate tells the broker which generations are not committed yet. It
// is set once, before the broker serves.
func (b *Broker) SetCandidate(candidate func(addonID string, generation uint64) (operationID, identity string, ok bool)) {
	b.candidate = candidate
}

// Register adds an operation. It refuses a duplicate, a malformed name, an
// unknown scope, a missing feature and a missing handler.
func (b *Broker) Register(s Spec) error {
	if !contract.ValidHostOp(s.Op) {
		return fmt.Errorf("host operation %q: malformed name", s.Op)
	}
	if s.Scope != "read" && s.Scope != "apply" && s.Scope != "act" && s.Scope != ScopeInbound && s.Scope != ScopeDelegated {
		return fmt.Errorf("host operation %q: scope must be read, apply, act, %s or %s", s.Op, ScopeInbound, ScopeDelegated)
	}
	if s.Scope == ScopeDelegated && (s.Feature != "" || s.Admin || s.System || s.ChatFiles || s.Idempotent) {
		return fmt.Errorf("host operation %q: a delegated operation finds its authority in the delegation alone", s.Op)
	}
	if s.Handler == nil || (s.Feature == "" && s.Scope != ScopeInbound && s.Scope != ScopeDelegated && !s.System) {
		return fmt.Errorf("host operation %q: feature and handler are required", s.Op)
	}
	if s.ChatFiles && s.Scope != "act" {
		return fmt.Errorf("host operation %q: only an act operation may run under the apply of a chat's write tool", s.Op)
	}
	if s.Scope == ScopeInbound && (s.Feature != "" || s.Admin) {
		return fmt.Errorf("host operation %q: an inbound operation has no actor, so no feature or admin check", s.Op)
	}
	if s.System && s.ChatFiles {
		// A System operation needs a person on an add-on page; the apply of a
		// chat's write tool is driven by a model and is never one.
		return fmt.Errorf("host operation %q: a System operation cannot run under the apply of a chat's write tool", s.Op)
	}
	if s.System && (!Privileged(s.Op) || s.Scope == ScopeInbound) {
		return fmt.Errorf("host operation %q: a System operation needs a privileged name and cannot be inbound", s.Op)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, dup := b.specs[s.Op]; dup {
		return fmt.Errorf("host operation %q: already registered", s.Op)
	}
	b.specs[s.Op] = s
	return nil
}

// Ops lists the registered operation names.
func (b *Broker) Ops() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.specs))
	for op := range b.specs {
		out = append(out, op)
	}
	return out
}

func reply(w http.ResponseWriter, status int, r contract.HostResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(r)
}

func refuse(w http.ResponseWriter, status int, code, msg string) {
	reply(w, status, contract.HostResponse{Error: &contract.HostError{Code: code, Message: msg}})
}

// Handler serves the channel of one add-on incarnation. credential is the
// secret that incarnation holds; allowed lists the operation prefixes the
// host setting gives the add-on. Whatever the check, the default is refuse.
// It is a fixed list: use HandlerForRuntime with an Authority for grants that
// change while the add-on runs.
func (b *Broker) Handler(addonID, credential string, allowed []string) http.Handler {
	return b.HandlerForRuntime(addonID, credential, NewStaticAuthority(map[string][]string{addonID: allowed}), 0, "")
}

// RuntimeEndpoint owns callback admission and draining for one runtime. Stop
// prevents new HTTP requests and handler admissions. Drain waits for admitted
// requests, including those still decoding, without holding a lock across them.
// Retired observation correlations must not be forgotten until Drain returns.
type RuntimeEndpoint struct {
	handler http.Handler
	mu      sync.Mutex
	closed  bool
	active  sync.WaitGroup
}

type endpointKey struct{}

// EndpointForRuntime serves one runtime. auth is asked on every call, so a
// revoke or a deny applies to the next call; a nil auth refuses every call.
func (b *Broker) EndpointForRuntime(addonID, credential string, auth Authority, generation uint64, incarnation string) *RuntimeEndpoint {
	return &RuntimeEndpoint{handler: b.HandlerForRuntime(addonID, credential, auth, generation, incarnation)}
}

func (e *RuntimeEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		refuse(w, http.StatusForbidden, contract.HostNoLiveOperation, "runtime endpoint closed")
		return
	}
	e.active.Add(1)
	e.mu.Unlock()
	defer e.active.Done()
	e.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), endpointKey{}, e)))
}

func (e *RuntimeEndpoint) Stop() { e.mu.Lock(); e.closed = true; e.mu.Unlock() }

// Drain must be called after Stop, which serializes admission with Wait.
func (e *RuntimeEndpoint) Drain() { e.active.Wait() }

// admit linearizes handler admission against Stop. No mutex is held while
// running a handler: cancellation and teardown may themselves need the broker.
func (e *RuntimeEndpoint) admit() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.closed
}

// HandlerForRuntime authenticates callbacks for exactly one runtime. The
// authority is asked for every call, after the credential check and before
// anything else of the operation runs. A call that already runs is not
// interrupted by a later revoke.
func (b *Broker) HandlerForRuntime(addonID, credential string, auth Authority, generation uint64, incarnation string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			refuse(w, http.StatusMethodNotAllowed, contract.HostBadRequest, "POST only")
			return
		}
		if credential == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(contract.HostCredentialHeader)), []byte(credential)) != 1 {
			refuse(w, http.StatusUnauthorized, contract.HostNoLiveOperation, "credential refused")
			return
		}
		body, release, err := b.readRequest(w, r, auth, addonID, generation)
		defer release()
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) || errors.Is(err, errRequestTooLarge) {
				refuse(w, http.StatusRequestEntityTooLarge, contract.HostTooLarge, "request too large")
				return
			}
			refuse(w, http.StatusBadRequest, contract.HostBadRequest, "unreadable request")
			return
		}
		req, err := contract.DecodeHostRequest(body, contract.HostRequestLimit(contract.OpBrandingSet, b.limits.PayloadBytes))
		if int64(len(body)) > b.limits.PayloadBytes && (err != nil || int64(len(body)) > contract.HostRequestLimit(req.Op, b.limits.PayloadBytes)) {
			refuse(w, http.StatusRequestEntityTooLarge, contract.HostTooLarge, "request too large")
			return
		}
		if err != nil || req.OperationID == "" || !contract.ValidHostOp(req.Op) {
			refuse(w, http.StatusBadRequest, contract.HostBadRequest, "malformed request")
			return
		}
		if b.inflight.callbackDenied(addonID, req.OperationID, generation, incarnation) {
			refuse(w, http.StatusForbidden, contract.HostScope, "observation callbacks denied")
			return
		}
		// The add-on must not learn whether an operation is denied or only not
		// granted, so the body is the same. The reason stays on the host.
		if auth == nil {
			refuse(w, http.StatusForbidden, contract.HostUnknownOp, "operation not allowed")
			return
		}
		// What a handler may be asked about: an operation the host has and
		// this runtime may call. It reads auth before the change below.
		granted := auth
		holds := func(op string) bool {
			b.mu.Lock()
			_, ok := b.specs[op]
			b.mu.Unlock()
			return ok && b.holds(granted, addonID, generation, op)
		}
		// The grants of an upgrade count once it commits, yet its process
		// already runs. Refusing a credential as the old state says would
		// tell it "never" where the truth is "not yet". The handlers change
		// nothing for such a caller.
		auth, uncommitted := auth, false
		if answersCandidate(req.Op) && b.candidate != nil {
			if operationID, identity, ok := b.candidate(addonID, generation); ok {
				auth, uncommitted = ForPending(auth, operationID, identity), true
			}
		}
		if ok, why := auth.Allows(addonID, req.Op); !ok {
			if why.Denied() || why == ReasonIdentityMismatch {
				xlog.Info("add-on host operation refused", "addon", addonID, "op", req.Op, "reason", string(why))
			}
			refuse(w, http.StatusForbidden, contract.HostUnknownOp, "operation not allowed")
			return
		}
		b.mu.Lock()
		spec, ok := b.specs[req.Op]
		b.mu.Unlock()
		if !ok {
			refuse(w, http.StatusForbidden, contract.HostUnknownOp, "operation not allowed")
			return
		}
		if spec.Scope == ScopeInbound {
			b.serveInbound(w, r, spec, addonID, req)
			return
		}
		if spec.Scope == ScopeDelegated {
			b.serveDelegated(w, r, spec, addonID, req, holds)
			return
		}
		if spec.System && spec.NodeBound && b.systemOff != "" {
			refuse(w, http.StatusConflict, contract.HostConflict, b.systemOff)
			return
		}
		got := b.inflight.find(addonID, req.OperationID)
		env, binding, leased, live := got.env, got.binding, got.leased, got.ok
		// Only an ID the host holds nothing under is a background call. A
		// request that expired, or that two actors share, is still a request.
		var credential CredentialScope
		// Both families bind what they store to the package that calls.
		if strings.HasPrefix(req.Op, "credentials.") || strings.HasPrefix(req.Op, "branding.") || strings.HasPrefix(req.Op, "setup.") || strings.HasPrefix(req.Op, "users.limit.") || strings.HasPrefix(req.Op, "p2p.") {
			credential = CredentialScopeOf(auth, addonID)
		}
		if !live && spec.System && !got.known {
			b.serveBackground(w, r, spec, addonID, req, credential, uncommitted)
			return
		}
		if !live {
			refuse(w, http.StatusForbidden, contract.HostNoLiveOperation, "no live request")
			return
		}
		if leased && (spec.System || !LeaseOps[req.Op]) {
			refuse(w, http.StatusForbidden, contract.HostScope, "not allowed for a background job")
			return
		}
		if got.delivery && !DeliveryOps[req.Op] {
			refuse(w, http.StatusForbidden, contract.HostScope, "not allowed while handling a delivered event")
			return
		}
		// The apply of a write tool that declares chatFiles reaches the
		// operations registered for it, and only for the chat it was made
		// for. Every other request keeps the plain scope rule.
		chatFiles := got.chatFiles && spec.ChatFiles && spec.Scope == "act" && env.Authority.Scope == "apply" && binding.Valid()
		if !scopeAllows(env.Authority.Scope, spec.Scope) && !chatFiles {
			refuse(w, http.StatusForbidden, contract.HostScope, "scope too low")
			return
		}
		args, err := checkArguments(req.Arguments)
		if err != nil {
			refuse(w, http.StatusBadRequest, contract.HostBadRequest, err.Error())
			return
		}
		actor := env.Authority.Actor
		// A call that a paired client made reaches the operations of
		// ClientCallOps and nothing else, whatever the add-on holds: the client
		// is not the owner. The list is of exact names, not a prefix, so an
		// operation that is added under client. later is closed to a client
		// call until it is named there.
		if strings.HasPrefix(actor.CredentialID, contract.ClientCredentialPrefix) && (spec.System || !ClientCallOps[req.Op]) {
			xlog.Info("add-on host operation refused", "addon", addonID, "op", req.Op, "reason", "not an operation of a client call")
			refuse(w, http.StatusForbidden, contract.HostUnknownOp, "operation not allowed")
			return
		}
		if spec.System {
			// A chat or any other path a model drives could be talked into the
			// call, so only a person on an add-on page may make it.
			if !got.page || binding != (Binding{}) {
				refuse(w, http.StatusForbidden, contract.HostFeature, "administrator on an add-on page required")
				return
			}
			if b.systemAdmin == nil || !b.systemAdmin(actor) {
				refuse(w, http.StatusForbidden, contract.HostFeature, "administrator required")
				return
			}
		} else if b.has == nil || (actor.Mode != "local-owner" && !b.has(actor.UserID, spec.Feature)) {
			refuse(w, http.StatusForbidden, contract.HostFeature, "feature not granted")
			return
		}
		if spec.Admin && !spec.System && (b.admin == nil || !b.admin(actor)) {
			refuse(w, http.StatusForbidden, contract.HostFeature, "administrator required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), b.timeout(spec))
		defer cancel()
		call := Call{AddonID: addonID, OperationID: req.OperationID, ResourceID: env.Request.ResourceID, Scope: env.Authority.Scope,
			ChatID: binding.ChatID, ChatPrincipal: binding.Principal, Actor: actor, Arguments: args, Lease: leased, Credential: credential, Uncommitted: uncommitted, Chain: got.chain, Privacy: got.privacy, ChatFiles: chatFiles, Holds: holds}
		started := time.Now()
		result, err := b.run(ctx, spec, call)
		b.answer(ctx, w, spec, addonID, started, result, err)
	})
}

func (b *Broker) timeout(spec Spec) time.Duration {
	switch {
	case spec.Timeout > 0:
		return spec.Timeout
	case spec.Scope == "apply":
		return b.limits.ApplyTimeout
	}
	return b.limits.ReadTimeout
}

var errRequestTooLarge = errors.New("request too large")

// readRequest reads the body of a call. Only a runtime that holds
// branding.set now may send more than the payload limit, and one such request
// at a time is read and handled: each holds tens of megabytes, and the
// operation is not known before it is read. release is never nil.
func (b *Broker) readRequest(w http.ResponseWriter, r *http.Request, auth Authority, addonID string, generation uint64) (body []byte, release func(), err error) {
	release = func() {}
	limit := b.limits.PayloadBytes
	body, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(body)) <= limit {
		return body, release, err
	}
	large := contract.HostRequestLimit(contract.OpBrandingSet, limit)
	if !b.holds(auth, addonID, generation, contract.OpBrandingSet) {
		return nil, release, errRequestTooLarge
	}
	select {
	case b.large <- struct{}{}:
		release = func() { <-b.large }
	case <-r.Context().Done():
		return nil, release, r.Context().Err()
	}
	// A sender that stalls must not keep the place. Not every writer has
	// deadlines; the server's own then apply.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(b.limits.ApplyTimeout))
	rest, err := io.ReadAll(http.MaxBytesReader(w, r.Body, large-int64(len(body))))
	return append(body, rest...), release, err
}

// holds reports whether the runtime may call op now, or will once the upgrade
// it is the candidate of commits.
func (b *Broker) holds(auth Authority, addonID string, generation uint64, op string) bool {
	if auth == nil {
		return false
	}
	if b.candidate != nil {
		if operationID, identity, ok := b.candidate(addonID, generation); ok {
			auth = ForPending(auth, operationID, identity)
		}
	}
	ok, _ := auth.Allows(addonID, op)
	return ok
}

// outage is the answer for an error that no handler names. The add-on reads
// only that the time ran out, or nothing: the error can hold a server path.
// The log has the cause, which nobody could find otherwise.
func (b *Broker) outage(ctx context.Context, spec Spec, addonID string, started time.Time, limit time.Duration, err error) (status int, code, msg string) {
	xlog.Warn("add-on host operation failed", "addon", addonID, "op", spec.Op, "duration", time.Since(started).Round(time.Millisecond), "limit", limit, "error", err)
	// The context is asked, not the error: a database driver returns an error
	// of its own for a query that the deadline interrupts.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, contract.HostTimeout, fmt.Sprintf("the operation took longer than its limit of %s", limit)
	}
	return http.StatusServiceUnavailable, contract.HostUnavailable, "operation unavailable"
}

// answer writes what a handler returned.
func (b *Broker) answer(ctx context.Context, w http.ResponseWriter, spec Spec, addonID string, started time.Time, result json.RawMessage, err error) {
	if err != nil {
		var status int
		var code, msg string
		switch {
		case errors.Is(err, ErrAgentPaused):
			status, code, msg = http.StatusConflict, contract.HostAgentPaused, ErrAgentPaused.Error()
		case errors.Is(err, errNotCommitted):
			status, code, msg = http.StatusConflict, contract.HostNotCommitted, "the upgrade is not committed yet; retry"
		case errors.Is(err, errNotAllowed):
			status, code, msg = http.StatusForbidden, contract.HostScope, "not allowed"
		case errors.Is(err, ErrForbidden):
			status, code, msg = http.StatusForbidden, contract.HostNoLiveOperation, "runtime endpoint closed"
		case errors.Is(err, ErrNotFound):
			status, code, msg = http.StatusNotFound, contract.HostNotFound, "not found"
		case errors.Is(err, ErrConflict):
			status, code, msg = http.StatusConflict, contract.HostConflict, "conflict"
			if r := (*refusal)(nil); errors.As(err, &r) {
				msg = r.message
			}
		case errors.Is(err, modelsprobe.ErrNotShared):
			status, code, msg = http.StatusConflict, contract.HostConflict, modelsprobe.ErrNotShared.Error()
		case errors.Is(err, ErrBadRequest):
			// The message names the refused field. Handlers build it from
			// fixed text and field names, never from a server path.
			status, code, msg = http.StatusBadRequest, contract.HostBadRequest, err.Error()
		default:
			status, code, msg = b.outage(ctx, spec, addonID, started, b.timeout(spec), err)
		}
		refuse(w, status, code, msg)
		return
	}
	reply(w, http.StatusOK, contract.HostResponse{Result: result})
}

// serveBackground runs a System operation with no user behind it. The caller
// checked the credential of the incarnation and the grant. Nothing of a
// request reaches the handler.
func (b *Broker) serveBackground(w http.ResponseWriter, r *http.Request, spec Spec, addonID string, req contract.HostRequest, credential CredentialScope, uncommitted bool) {
	if len(req.OperationID) > backgroundIDBytes {
		refuse(w, http.StatusBadRequest, contract.HostBadRequest, "operation ID too long")
		return
	}
	args, err := checkArguments(req.Arguments)
	if err != nil {
		refuse(w, http.StatusBadRequest, contract.HostBadRequest, err.Error())
		return
	}
	if !spec.Idempotent {
		b.mu.Lock()
		full := b.running[addonID] >= backgroundRunning
		if !full {
			b.running[addonID]++
		}
		b.mu.Unlock()
		if full {
			refuse(w, http.StatusConflict, contract.HostConflict, "too many background calls run")
			return
		}
		defer func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.running[addonID]--
		}()
	}
	ctx, cancel := context.WithTimeout(r.Context(), b.timeout(spec))
	defer cancel()
	started := time.Now()
	result, err := b.run(ctx, spec, Call{AddonID: addonID, OperationID: req.OperationID, Arguments: args, Credential: credential, Uncommitted: uncommitted})
	b.answer(ctx, w, spec, addonID, started, result, err)
}

// serveDelegated runs a delegated operation. The caller checked the
// credential of the incarnation and the grant. A live request of a person
// lends its actor; a job lease, a paired client and an ID the host holds
// nothing under make a background call with no actor, which counts against
// the background bound of the add-on.
func (b *Broker) serveDelegated(w http.ResponseWriter, r *http.Request, spec Spec, addonID string, req contract.HostRequest, holds func(string) bool) {
	if len(req.OperationID) > backgroundIDBytes {
		refuse(w, http.StatusBadRequest, contract.HostBadRequest, "operation ID too long")
		return
	}
	args, err := checkArguments(req.Arguments)
	if err != nil {
		refuse(w, http.StatusBadRequest, contract.HostBadRequest, err.Error())
		return
	}
	got := b.inflight.find(addonID, req.OperationID)
	// The privacy level also holds for a job lease and a paired client: what
	// they write comes from the same call.
	call := Call{AddonID: addonID, OperationID: req.OperationID, Arguments: args, Lease: got.leased, Privacy: got.privacy, Holds: holds}
	if got.ok && !got.leased && !strings.HasPrefix(got.env.Authority.Actor.CredentialID, contract.ClientCredentialPrefix) {
		call.Actor = got.env.Authority.Actor
		if got.binding.Valid() {
			call.ChatID, call.ChatPrincipal = got.binding.ChatID, got.binding.Principal
		}
	} else {
		b.mu.Lock()
		full := b.running[addonID] >= backgroundRunning
		if !full {
			b.running[addonID]++
		}
		b.mu.Unlock()
		if full {
			refuse(w, http.StatusConflict, contract.HostConflict, "too many background calls run")
			return
		}
		defer func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.running[addonID]--
		}()
	}
	ctx, cancel := context.WithTimeout(r.Context(), b.timeout(spec))
	defer cancel()
	started := time.Now()
	result, err := b.run(ctx, spec, call)
	b.answer(ctx, w, spec, addonID, started, result, err)
}

// serveInbound runs an inbound operation. The credential of the incarnation was
// checked by the caller, and that credential is the whole authorization: the
// call has no actor. The add-on ID is the one the broker was built for, never a
// value of the request.
func (b *Broker) serveInbound(w http.ResponseWriter, r *http.Request, spec Spec, addonID string, req contract.HostRequest) {
	args, err := checkArguments(req.Arguments)
	if err != nil {
		refuse(w, http.StatusBadRequest, contract.HostBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), b.limits.ApplyTimeout)
	defer cancel()
	started := time.Now()
	result, err := b.run(ctx, spec, Call{AddonID: addonID, OperationID: req.OperationID, Arguments: args})
	if err != nil {
		var status int
		var code, msg string
		switch {
		case errors.Is(err, ErrForbidden):
			status, code, msg = http.StatusForbidden, contract.HostScope, "not allowed"
		case errors.Is(err, ErrNotFound):
			status, code, msg = http.StatusNotFound, contract.HostNotFound, "not found"
		case errors.Is(err, ErrTransferTooLarge):
			status, code, msg = http.StatusRequestEntityTooLarge, contract.HostTooLarge, "the file is larger than the limit"
		case errors.Is(err, ErrConflict):
			status, code, msg = http.StatusConflict, contract.HostConflict, "conflict"
		case errors.Is(err, ErrBadRequest):
			status, code, msg = http.StatusBadRequest, contract.HostBadRequest, err.Error()
		default:
			status, code, msg = b.outage(ctx, spec, addonID, started, b.limits.ApplyTimeout, err)
		}
		refuse(w, status, code, msg)
		return
	}
	reply(w, http.StatusOK, contract.HostResponse{Result: result})
}

func hasPrefix(allowed []string, op string) bool {
	for _, p := range allowed {
		if p == "*" || (p != "" && strings.HasPrefix(op, p)) {
			return true
		}
	}
	return false
}

// scopeAllows: an apply operation needs an apply envelope and an act
// operation needs an act envelope; a read operation runs under a read,
// preview, apply or act envelope.
func scopeAllows(have, need string) bool {
	switch need {
	case "apply":
		return have == "apply"
	case "act":
		return have == "act"
	}
	return have == "read" || have == "preview" || have == "apply" || have == "act"
}

// checkArguments returns the argument object, `{}` when absent. A name of
// identity or authority is refused whatever a schema says.
func checkArguments(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`), nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, errors.New("arguments must be an object")
	}
	for name := range obj {
		if contract.ForbiddenToolProperty(name) {
			return nil, errors.New("argument names an identity or authority")
		}
	}
	return raw, nil
}

// run executes the handler. An idempotent operation runs once per add-on,
// operation ID and name; a repeat gets the first result, and a call that
// arrives while the first still runs waits for it. A failure is not kept.
func (b *Broker) run(ctx context.Context, spec Spec, call Call) (json.RawMessage, error) {
	if endpoint, ok := ctx.Value(endpointKey{}).(*RuntimeEndpoint); ok && !endpoint.admit() {
		return nil, ErrForbidden
	}
	if !spec.Idempotent {
		return spec.Handler(ctx, call)
	}
	k := call.AddonID + "/" + call.OperationID + "/" + spec.Op
	if spec.PerArguments {
		k += fmt.Sprintf("/%x", sha256.Sum256(call.Arguments))
	}
	// Only an inbound or a background call has no actor.
	entries := b.done
	if spec.System && call.Actor == (contract.Actor{}) {
		entries = b.background
	}
	b.mu.Lock()
	b.sweepLocked()
	if c := entries[k]; c != nil {
		b.mu.Unlock()
		select {
		case <-c.ready:
			return c.result, c.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if spec.System && call.Actor == (contract.Actor{}) {
		if !b.roomLocked(call.AddonID + "/") {
			b.mu.Unlock()
			return nil, errors.New("too many background calls run")
		}
	} else if len(b.done) >= idempotentEntries {
		b.mu.Unlock()
		return nil, errors.New("idempotent cache full")
	}
	c := &cached{ready: make(chan struct{}), at: b.now()}
	entries[k] = c
	b.mu.Unlock()
	c.result, c.err = spec.Handler(ctx, call)
	if c.err != nil {
		b.mu.Lock()
		delete(entries, k)
		b.mu.Unlock()
	}
	close(c.ready)
	return c.result, c.err
}

// roomLocked makes room for one more background result of the add-on by
// forgetting its oldest finished one. It is false while all of them run.
func (b *Broker) roomLocked(prefix string) bool {
	var oldest string
	n := 0
	for k, c := range b.background {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		n++
		select {
		case <-c.ready:
			if oldest == "" || c.at.Before(b.background[oldest].at) {
				oldest = k
			}
		default:
		}
	}
	if n < backgroundPerAddon {
		return true
	}
	delete(b.background, oldest)
	return oldest != ""
}

func (b *Broker) sweepLocked() {
	cut := b.now().Add(-idempotentTTL)
	for _, entries := range []map[string]*cached{b.done, b.background} {
		for k, c := range entries {
			select {
			case <-c.ready:
				if c.at.Before(cut) {
					delete(entries, k)
				}
			default:
			}
		}
	}
}
