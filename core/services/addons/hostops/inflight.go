// SPDX-License-Identifier: MIT

// Package hostops serves the host operation channel: the calls an add-on
// process makes to ask the host to do what the add-on cannot do itself.
package hostops

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// InFlight holds the envelope of every request the host is serving for an
// add-on right now. A host operation is allowed only while its operation ID
// is in here, so an add-on cannot act when no user asked it to.
type InFlight struct {
	mu      sync.Mutex
	entries map[string]*live
	// reserved counts, per add-on, the places of the leases that starts
	// in flight may make (ReserveLease).
	reserved     map[string]int
	observations map[string]*observation
}

type live struct {
	env contract.Envelope
	// binding is the chat the request was made for; bound is false for a
	// request no chat made.
	incarnation string
	observation *observation
	binding     Binding
	bound       bool
	// mark says who made the request: an add-on page, or the apply of a
	// write tool that declares chatFiles.
	mark callMark
	// mixed is set when two requests share the operation ID with different
	// bindings. Neither chat can be trusted, so the entry is not live.
	mixed bool
	// revoked is set when the actor lost the add-on (EndActor) while the
	// request ran. The entry is then not live, and cannot be leased.
	revoked bool
	n       int
	// lease keeps the entry live after its request ended, for the background
	// job the request started (see Lease). Nil for an ordinary request.
	lease *jobLease
	// chain is where the request stands in a chain of reactions: the events
	// emitted under it carry it. delivery marks the hand-over of an event to
	// a subscriber (BeginDelivery), which allows DeliveryOps only.
	chain    contract.EventChain
	delivery bool
	// level is the privacy level of the call that the request serves. The
	// add-on's callbacks arrive with their own HTTP context, so the host
	// keeps the level here.
	level privacy.Level
}

// DeliveryOps are the host operations an add-on may call while it handles a
// delivered event: it may report what it did, and nothing else, since no
// person asked it to act.
var DeliveryOps = map[string]bool{contract.EventsEmitOp: true}

// jobLease is the job a leased entry stands for and when the lease ends.
type jobLease struct {
	job   string
	until time.Time
}

// MaxLeasesPerAddon bounds the job leases of one add-on: twice the jobs one
// add-on process may run, so a lease that waits for its end report never
// blocks a new job, and a misbehaving add-on cannot grow the table.
const MaxLeasesPerAddon = 64

// LeaseOps are the host operations a job lease allows: the job's final
// checkpoint and its network checks. Anything else needs a request that runs.
var LeaseOps = map[string]bool{"workspace.commit": true, "workspace.changes": true, "egress.check": true, "egress.audit": true}

func NewInFlight() *InFlight {
	return &InFlight{entries: map[string]*live{}, observations: map[string]*observation{}, reserved: map[string]int{}}
}

// callMark is what the host knows of the origin of a request beyond its
// chat. Two requests that share an operation ID with different marks make the
// entry mixed, so neither mark can be borrowed by the other request.
type callMark struct {
	// page is set for a request a person made on an add-on page.
	page bool
	// chatFiles is set for the apply of a write tool that declares chatFiles,
	// made for the chat of binding (see BeginRuntimeChatFiles).
	chatFiles bool
}

func key(addonID, operationID string) string { return addonID + "/" + operationID }

// Begin records the envelope of a request that no chat made. The returned
// function removes it; it is safe to call more than once. Two requests with
// the same operation ID share one entry until both end.
func (f *InFlight) Begin(env contract.Envelope) (end func()) {
	return f.begin(env, Binding{}, false, "", callMark{}, contract.EventChain{}, false, privacy.Normal)
}

// BeginCall records the envelope of a call the host sends to an incarnation,
// with what ctx says of it: the chat (WithBinding), the add-on page
// (WithPageCall), the apply of a chat's write tool (WithChatFiles), the chain
// of reactions the call stands at (contract.WithEventChain) and its privacy
// level. The chat-files mark is kept only for an apply request made for a
// valid chat, as BeginRuntimeChatFiles keeps it. The chain and the level stay
// in the host's record because the add-on's callbacks have a context of their
// own: the events the add-on emits under the call carry the chain, so a loop
// of automations and add-ons ends at its cap.
func (f *InFlight) BeginCall(ctx context.Context, env contract.Envelope, incarnation string) (end func()) {
	b, bound := BindingOf(ctx)
	m := callMark{page: PageCallOf(ctx), chatFiles: bound && ChatFilesOf(ctx) && chatFilesApply(env, b)}
	return f.begin(env, b, bound, incarnation, m, contract.EventChainFrom(ctx), false, privacy.FromContext(ctx))
}

func chatFilesApply(env contract.Envelope, b Binding) bool {
	return env.Authority.Scope == "apply" && b.Valid()
}

// BeginBound records the envelope of a request made for the chat b. The
// binding stays on the host: the envelope the add-on receives is unchanged.
func (f *InFlight) BeginBound(env contract.Envelope, b Binding) (end func()) {
	return f.begin(env, b, true, "", callMark{}, contract.EventChain{}, false, privacy.Normal)
}

func (f *InFlight) begin(env contract.Envelope, b Binding, bound bool, incarnation string, m callMark, chain contract.EventChain, delivery bool, level privacy.Level) (end func()) {
	k := key(env.Request.AddonID, env.Request.OperationID)
	f.mu.Lock()
	if e := f.entries[k]; e != nil {
		e.n++
		// The stricter level of the two holds for both.
		e.level = max(e.level, level)
		// Two requests that share an operation ID but not the chain would
		// let the add-on pick the shorter one, so neither is live.
		if e.observation != nil || e.mark != m || e.bound != bound || e.binding != b || e.incarnation != incarnation || e.env.Request.Generation != env.Request.Generation || e.env.Authority.Actor != env.Authority.Actor || e.env.Authority.Scope != env.Authority.Scope || e.env.Request.ResourceID != env.Request.ResourceID || e.chain != chain || e.delivery != delivery {
			e.mixed = true
		}
	} else {
		f.entries[k] = &live{env: env, binding: b, bound: bound, incarnation: incarnation, mark: m, n: 1, chain: chain, delivery: delivery, level: level}
	}
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if e := f.entries[k]; e != nil {
				if e.n--; e.n <= 0 && e.lease == nil {
					delete(f.entries, k)
				}
			}
		})
	}
}

// Lookup returns the envelope of a live request. An envelope whose authority
// has expired is not live.
func (f *InFlight) Lookup(addonID, operationID string) (contract.Envelope, bool) {
	env, _, ok := f.LookupBound(addonID, operationID)
	return env, ok
}

// LookupBound returns the envelope of a live request and the chat it was made
// for (the zero Binding for a request no chat made). An expired authority, or
// an operation ID that requests of different chats share, is not live.
func (f *InFlight) LookupBound(addonID, operationID string) (contract.Envelope, Binding, bool) {
	env, b, _, ok := f.LookupLive(addonID, operationID)
	return env, b, ok
}

// LookupLive is LookupBound that also says whether only a job lease keeps the
// entry live: the request that started the job has ended, so nobody waits on
// a turn of the chat. A lease past its end is not live.
func (f *InFlight) LookupLive(addonID, operationID string) (env contract.Envelope, b Binding, leased, ok bool) {
	got := f.find(addonID, operationID)
	return got.env, got.binding, got.leased, got.ok
}

// Live is what the host knows of a live request (LookupChain).
type Live struct {
	Env     contract.Envelope
	Binding Binding
	// Leased: only a job lease keeps the request live (LookupLive).
	Leased bool
	// ChatFiles: the request is the apply of a write tool that declares
	// chatFiles, for the chat of Binding. A leased entry never is: its
	// request has ended.
	ChatFiles bool
	// Chain is where the request stands in a chain of reactions, and
	// Delivery whether it hands an event to a subscriber.
	Chain    contract.EventChain
	Delivery bool
	// Privacy is the privacy level of the call.
	Privacy privacy.Level
}

// LookupChain is LookupLive with the chain of the request, read under one
// lock so that the chain is the one of the live entry.
func (f *InFlight) LookupChain(addonID, operationID string) (Live, bool) {
	got := f.find(addonID, operationID)
	if !got.ok {
		return Live{}, false
	}
	return Live{Env: got.env, Binding: got.binding, Leased: got.leased, ChatFiles: got.chatFiles, Chain: got.chain, Delivery: got.delivery, Privacy: got.privacy}, true
}

// found is what find returns.
type found struct {
	env     contract.Envelope
	binding Binding
	// leased, ok: as LookupLive.
	leased, ok bool
	// known is set when the host holds anything under the ID, live or not.
	known bool
	// page is set when an add-on page made the request.
	page bool
	// chatFiles is set when the live request is the apply of a write tool
	// that declares chatFiles, for a chat. A leased entry never is: its
	// request has ended.
	chatFiles bool
	// chain, delivery and privacy: as Live, for a live request.
	chain    contract.EventChain
	delivery bool
	privacy  privacy.Level
}

// find is LookupLive that also says whether the host holds anything under the
// ID and what marked the request, in one step.
func (f *InFlight) find(addonID, operationID string) found {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[key(addonID, operationID)]
	if e == nil {
		return found{}
	}
	r := found{known: true, page: e.mark.page}
	if e.mixed || e.revoked {
		return r
	}
	now := time.Now()
	if e.n > 0 {
		if !e.env.Authority.ExpiresAt.After(now) {
			return r
		}
		r.env, r.binding, r.ok = e.env, e.binding, true
		r.chain, r.delivery, r.privacy = e.chain, e.delivery, e.level
		r.chatFiles = e.mark.chatFiles && e.bound && e.binding.Valid()
		return r
	}
	if e.lease == nil || !e.lease.until.After(now) {
		return r
	}
	r.env, r.binding, r.leased, r.ok = e.env, e.binding, true, true
	r.chain, r.delivery, r.privacy = e.chain, e.delivery, e.level
	return r
}

// Lease keeps the entry of a request that runs now live after the request
// ends, until the job it started is reported ended (EndLease), until until,
// or until the runtime incarnation goes away (ForgetRuntime). Only a request
// that runs can be leased, by its own incarnation, once: an add-on cannot
// make a lease for a request the host did not send. A lease holds the same
// actor, scope, resource and chat as the request, and allows only LeaseOps.
func (f *InFlight) Lease(addonID, operationID, incarnation, job string, until time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.leaseLocked(addonID, operationID, incarnation, job, until, false)
}

// ErrLeasesFull says the add-on holds as many job leases as it may.
var ErrLeasesFull = errors.New("too many job leases")

// liveLeasesLocked drops the expired leases nobody ended and counts the live
// ones of the add-on.
func (f *InFlight) liveLeasesLocked(addonID string, now time.Time) int {
	n := 0
	for k, e := range f.entries {
		if e.lease == nil {
			continue
		}
		if e.n <= 0 && !e.lease.until.After(now) {
			delete(f.entries, k) // an expired lease nobody ended
			continue
		}
		if e.env.Request.AddonID == addonID {
			n++
		}
	}
	return n
}

func (f *InFlight) leaseLocked(addonID, operationID, incarnation, job string, until time.Time, slot bool) error {
	now := time.Now()
	n := f.liveLeasesLocked(addonID, now) + f.reserved[addonID]
	e := f.entries[key(addonID, operationID)]
	switch {
	case e == nil || e.n <= 0 || e.mixed || e.revoked || e.observation != nil || e.delivery:
		return errors.New("no request runs under this operation")
	case e.incarnation != incarnation:
		return errors.New("another incarnation")
	case e.lease != nil:
		return errors.New("the request already holds a lease")
	case job == "" || !until.After(now):
		return errors.New("a lease needs a job and an end")
	case !slot && n >= MaxLeasesPerAddon:
		return ErrLeasesFull
	}
	e.lease = &jobLease{job: job, until: until}
	return nil
}

// LeaseSlot is the place of a job lease, taken before the start of a job is
// sent: the add-on starts no job whose lease the host would refuse. Exactly
// one of Lease and Release frees the place; later calls do nothing.
type LeaseSlot struct {
	f     *InFlight
	addon string
	used  bool
}

// ReserveLease takes the place of the lease of a job that a start call may
// make. With every place of the add-on taken or reserved it is ErrLeasesFull,
// and the start must not be sent.
func (f *InFlight) ReserveLease(addonID string) (*LeaseSlot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.liveLeasesLocked(addonID, time.Now())+f.reserved[addonID] >= MaxLeasesPerAddon {
		return nil, ErrLeasesFull
	}
	f.reserved[addonID]++
	return &LeaseSlot{f: f, addon: addonID}, nil
}

// Lease is InFlight.Lease within the reserved place.
func (s *LeaseSlot) Lease(operationID, incarnation, job string, until time.Time) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.used {
		return errors.New("the place of the lease was given back")
	}
	s.used = true
	s.f.reserved[s.addon]--
	return s.f.leaseLocked(s.addon, operationID, incarnation, job, until, true)
}

// Release gives the place back: the start was refused or made no job.
func (s *LeaseSlot) Release() {
	if s == nil {
		return
	}
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if !s.used {
		s.used = true
		s.f.reserved[s.addon]--
	}
}

// EndLease ends the lease of a job of an add-on incarnation. It is safe to
// call for a job without a lease.
func (f *InFlight) EndLease(addonID, incarnation, job string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, e := range f.entries {
		if e.lease != nil && e.lease.job == job && e.env.Request.AddonID == addonID && e.incarnation == incarnation {
			e.lease = nil
			if e.n <= 0 {
				delete(f.entries, k)
			}
		}
	}
}

// EndActor ends the job leases of the user for the add-on, and takes the
// authority of the user's requests of the add-on that still run away: the
// user may no longer use the add-on. The leases and requests of other users,
// and of other add-ons, stay.
func (f *InFlight) EndActor(addonID, userID string) {
	if addonID == "" || userID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, e := range f.entries {
		if e.env.Request.AddonID != addonID || e.env.Authority.Actor.UserID != userID {
			continue
		}
		e.lease = nil
		if e.n <= 0 {
			delete(f.entries, k)
			continue
		}
		e.revoked = true
	}
}

// Leases is the number of live job leases of an add-on.
func (f *InFlight) Leases(addonID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, now := 0, time.Now()
	for _, e := range f.entries {
		if e.lease != nil && e.env.Request.AddonID == addonID && (e.n > 0 || e.lease.until.After(now)) {
			n++
		}
	}
	return n
}

// observation is host-private, never decoded from an addon message.
type observation struct {
	env                  contract.Envelope
	incarnation, request string
	denied               bool
}

// BeginRuntime binds a live envelope to the authenticated runtime incarnation.
func (f *InFlight) BeginRuntime(env contract.Envelope, b Binding, bound bool, incarnation string) func() {
	return f.begin(env, b, bound, incarnation, callMark{}, contract.EventChain{}, false, privacy.Normal)
}

// BeginRuntimeChain is BeginRuntime for a request that stands at chain c of
// reactions and at privacy level: the events the add-on emits under it carry
// c and are handled at level.
func (f *InFlight) BeginRuntimeChain(env contract.Envelope, b Binding, bound bool, incarnation string, c contract.EventChain, level privacy.Level) func() {
	return f.begin(env, b, bound, incarnation, callMark{}, c, false, level)
}

// BeginRuntimeChatFiles is BeginRuntimeChain for the apply of a write tool
// that declares chatFiles, made for the chat b. Only an apply request made for
// a chat is marked; any other request is recorded as BeginRuntimeChain records
// it.
func (f *InFlight) BeginRuntimeChatFiles(env contract.Envelope, b Binding, incarnation string, c contract.EventChain, level privacy.Level) func() {
	return f.begin(env, b, true, incarnation, callMark{chatFiles: chatFilesApply(env, b)}, c, false, level)
}

// BeginDelivery records the hand-over of an event to a subscriber, under an
// operation ID that the host made for it. While it runs the add-on may call
// DeliveryOps under that ID, and the events it emits carry chain c (one hop
// further than the delivered event) and privacy level. It cannot be leased.
func (f *InFlight) BeginDelivery(env contract.Envelope, incarnation string, c contract.EventChain, level privacy.Level) (func(), error) {
	if !c.Caused() || !c.Valid() || incarnation == "" || env.Request.OperationID == "" {
		return nil, errors.New("a delivery needs a chain, an incarnation and an operation")
	}
	k := key(env.Request.AddonID, env.Request.OperationID)
	f.mu.Lock()
	if f.entries[k] != nil || f.observations[k] != nil {
		f.mu.Unlock()
		return nil, errors.New("operation already used")
	}
	e := &live{env: env, incarnation: incarnation, n: 1, chain: c, delivery: true, level: level}
	f.entries[k] = e
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.entries[k] == e {
				delete(f.entries, k)
			}
		})
	}, nil
}

// BeginObservation reserves a unique operation for a host-owned observation.
// End removes the live authority idempotently. A bounded retired correlation is
// kept until the runtime endpoint closes, so late inbound-class callbacks cannot
// regain ordinary authority. At capacity admission fails closed (no eviction).
func (f *InFlight) BeginObservation(env contract.Envelope, b Binding, incarnation, request string) (func(), func() bool, error) {
	if incarnation == "" || request == "" || len(request) > 256 || env.Request.OperationID == "" {
		return nil, nil, errors.New("missing observation identity")
	}
	f.mu.Lock()
	k := key(env.Request.AddonID, env.Request.OperationID)
	if len(f.observations) >= 4096 || f.entries[k] != nil || f.observations[k] != nil {
		f.mu.Unlock()
		return nil, nil, errors.New("operation already used")
	}
	o := &observation{env: env, incarnation: incarnation, request: request}
	f.observations[k] = o
	f.entries[k] = &live{env: env, binding: b, bound: b.Valid(), incarnation: incarnation, observation: o, n: 1}
	f.mu.Unlock()
	var once sync.Once
	end := func() { once.Do(func() { f.mu.Lock(); delete(f.entries, k); f.mu.Unlock() }) }
	return end, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return o.denied }, nil
}

func (f *InFlight) callbackDenied(addon, op string, generation uint64, incarnation string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o := f.observations[key(addon, op)]; o != nil {
		o.denied = true
		return true
	}
	if e := f.entries[key(addon, op)]; e != nil && incarnation != "" && (e.incarnation != incarnation || e.env.Request.Generation != generation) {
		return true
	}
	return false
}

// ForgetRuntime releases retired observation correlations only after the callback
// endpoint has stopped admission and all admitted HTTP handlers have drained.
// Server.Close alone is insufficient: it does not wait for active handlers.
// Live entries are removed too; the stopped endpoint refuses subsequent calls.
func (f *InFlight) ForgetRuntime(addon, incarnation string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, o := range f.observations {
		if o.env.Request.AddonID == addon && o.incarnation == incarnation {
			delete(f.observations, k)
		}
	}
	for k, e := range f.entries {
		if e.env.Request.AddonID == addon && e.incarnation == incarnation {
			delete(f.entries, k)
		}
	}
}
