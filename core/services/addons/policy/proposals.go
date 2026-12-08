// SPDX-License-Identifier: MIT
package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// Proposal is the public view of a stored proposal.
type Proposal = gateway.Proposal

// ProposalState is the lifecycle state of a stored proposal.
type ProposalState = gateway.ProposalState

const (
	proposalFileName = "proposals.json"
	// createAction is the action of a proposal that creates a resource. The
	// resource does not exist yet: its ID names a reservation the host made
	// for the proposer, and the actor needs creation authority, not a role.
	createAction = "create"
	// maxCreateName bounds the name a create proposal shows to the human.
	maxCreateName = 256
	// MaxProposalsPerUser bounds the live proposals one user holds: pending
	// ones that have not expired and unresolved ones.
	MaxProposalsPerUser = 32
	// MaxProposals bounds all stored proposals. Settled ones are dropped
	// oldest first, the inserting user's own first. A live proposal of
	// another user is never dropped to make room.
	MaxProposals = 1024
	// MaxProposalArgumentBytes bounds the canonical arguments of all stored
	// proposals together, and MaxProposalArgumentBytesPerUser those of the
	// live proposals of one user.
	MaxProposalArgumentBytes        = 64 << 20
	MaxProposalArgumentBytesPerUser = 16 << 20
	// DefaultProposalRetention is how long a settled proposal is kept, so a
	// repeated request or confirmation still gets its stored answer.
	DefaultProposalRetention = 24 * time.Hour
	// AbandonedRetention is how long an abandoned outcome is kept, so a late
	// receipt can still be recorded. It is never dropped to make room.
	AbandonedRetention = 30 * 24 * time.Hour
	// maxEffectSample bounds the sample shown to the confirming human.
	maxEffectSample = 16 << 10
)

var (
	// ErrProposalClosed means the proposal is no longer pending. It is the
	// single-use guard: a settled, cancelled or expired proposal never runs.
	ErrProposalClosed = fmt.Errorf("addon proposal is not pending: %w", gateway.ErrForbidden)
	// ErrProposalExpired means the proposal reached its expiry unconfirmed.
	ErrProposalExpired = fmt.Errorf("addon proposal expired: %w", gateway.ErrForbidden)
	// ErrProposalStale means the addon generation or revisions moved since the
	// preview, so what the human saw is no longer what would run.
	ErrProposalStale = fmt.Errorf("addon proposal is stale: %w", gateway.ErrForbidden)
	// ErrProposalConflict means the add-on refused the apply as a conflict with
	// a record it holds. It is a definite answer: nothing was applied.
	ErrProposalConflict = fmt.Errorf("addon proposal conflicts with the add-on state: %w", gateway.ErrForbidden)
	// ErrProposalChanged means the confirmation does not name the stored
	// operation exactly.
	ErrProposalChanged = fmt.Errorf("addon proposal digest does not match: %w", gateway.ErrForbidden)
	// ErrProposalUserQuota means the user already holds the most live
	// proposals allowed. It is checked before any store-wide limit, so one
	// user can only exhaust their own share.
	ErrProposalUserQuota = fmt.Errorf("addon proposal limit of the user reached: %w", ErrQuota)
	// ErrProposalStoreFull means the store holds as many live proposals of
	// other users as it may. Nothing live is dropped to make room.
	ErrProposalStoreFull = fmt.Errorf("addon proposal store is full of live proposals: %w", ErrQuota)
	// ErrProposalBytesQuota means the stored canonical arguments would exceed
	// the byte bound of the user or of the store.
	ErrProposalBytesQuota = fmt.Errorf("addon proposal storage bound reached: %w", ErrQuota)
	// ErrOutcomeBlocked means another operation on the resource has an
	// unresolved outcome. Resolve it by receipt lookup first.
	ErrOutcomeBlocked = fmt.Errorf("addon operation outcome unresolved: %w", gateway.ErrForbidden)
)

// proposalRecord is the durable form. The proposer's credential stays here and
// never reaches the public view.
type proposalRecord struct {
	ChatOutputs bool `json:"chatOutputs,omitempty"`
	// ChatFiles is set for a write tool that declares chatFiles, from the
	// manifest of the proposal's generation. Its apply may save files into
	// the folder of Chat, and only when Chat is set.
	ChatFiles bool `json:"chatFiles,omitempty"`
	// BrowserDelivery is pending until the originating chat acknowledges its entry.
	BrowserDelivery bool                    `json:"browserDelivery,omitempty"`
	Chat            hostops.Binding         `json:"chat,omitzero"`
	ID              string                  `json:"id"`
	Actor           contract.Actor          `json:"actor"`
	AddonID         string                  `json:"addonId"`
	ResourceID      string                  `json:"resourceId"`
	Generation      uint64                  `json:"generation"`
	Action          string                  `json:"action"`
	Arguments       json.RawMessage         `json:"arguments"`
	Revision        contract.Revision       `json:"revision"`
	Digest          string                  `json:"digest"`
	Effects         gateway.ProposalEffects `json:"effects"`
	State           ProposalState           `json:"state"`
	Reason          string                  `json:"reason,omitempty"`
	CreatedAt       time.Time               `json:"createdAt"`
	// UpdatedAt is when the state last changed. Retention counts from it.
	UpdatedAt time.Time         `json:"updatedAt,omitempty"`
	ExpiresAt time.Time         `json:"expiresAt"`
	Receipt   *contract.Receipt `json:"receipt,omitempty"`
	// UnknownSince is when the apply was handed to the addon. The automatic
	// receipt lookups run for a finite window counted from it.
	UnknownSince time.Time `json:"unknownSince,omitempty"`
	// Lookups and NextLookup drive the backoff of the automatic lookups.
	Lookups    int       `json:"lookups,omitempty"`
	NextLookup time.Time `json:"nextLookup,omitempty"`
	// Resolution is set once the resource owner stopped waiting.
	Resolution  *gateway.ProposalResolution `json:"resolution,omitempty"`
	Reconciling bool                        `json:"-"`
	// Credentialed marks a write of an add-on that declares a credential: the
	// resource is an entry of the person's binding, not a host resource, and
	// the host adds the credential to the preview and the apply. It is never
	// stored. Await marks a proposal that only a person at a host surface may
	// confirm.
	Credentialed bool `json:"credentialed,omitempty"`
	Await        bool `json:"await,omitempty"`
	// Hold says why Await is set: write_mode_propose or approval_always.
	Hold string `json:"hold,omitempty"`
	// Relaxed marks a proposal whose tool declares approval "always" but that
	// the person's own setting let run without a confirmation (see
	// BrokerOptions.RelaxApproval). The apply asks the setting again, and
	// every such run leaves an audit line.
	Relaxed bool `json:"relaxed,omitempty"`
	// ConnectionID and ConnectionName are the connection the preview used. The
	// apply uses the same one and is refused when it is gone.
	ConnectionID   string `json:"connectionId,omitempty"`
	ConnectionName string `json:"connectionName,omitempty"`
}

func (r *proposalRecord) copy() *proposalRecord {
	n := *r
	n.Arguments = append(json.RawMessage(nil), r.Arguments...)
	n.Effects.Sample = append(json.RawMessage(nil), r.Effects.Sample...)
	if r.Receipt != nil {
		c := *r.Receipt
		c.Result.Payload = append(json.RawMessage(nil), r.Receipt.Result.Payload...)
		n.Receipt = &c
	}
	if r.Resolution != nil {
		c := *r.Resolution
		n.Resolution = &c
	}
	return &n
}

// unresolved reports a state that blocks conflicting writes on the resource.
func (r *proposalRecord) unresolved() bool {
	return r.State == gateway.ProposalExecuting || r.State == gateway.ProposalOutcomeUnknown
}

type proposalDocument struct {
	Version   int                        `json:"version"`
	Proposals map[string]*proposalRecord `json:"proposals"`
}

func (d *proposalDocument) clone() *proposalDocument {
	c := &proposalDocument{Version: d.Version, Proposals: make(map[string]*proposalRecord, len(d.Proposals))}
	for id, r := range d.Proposals {
		c.Proposals[id] = r.copy()
	}
	return c
}

func validState(s ProposalState) bool {
	switch s {
	case gateway.ProposalPending, gateway.ProposalCancelled, gateway.ProposalExpired, gateway.ProposalExecuting,
		gateway.ProposalApplied, gateway.ProposalRejected, gateway.ProposalOutcomeUnknown, gateway.ProposalAbandoned:
		return true
	}
	return false
}

func loadProposals(dir string) (*proposalDocument, error) {
	corrupt := errors.New("addon proposal store is corrupt")
	b, err := os.ReadFile(filepath.Join(dir, proposalFileName)) // #nosec G304 -- path is under the add-on state root and is built from validated identifiers, never from a request
	if errors.Is(err, os.ErrNotExist) {
		return &proposalDocument{Version: 1, Proposals: map[string]*proposalRecord{}}, nil
	}
	if err != nil {
		return nil, err
	}
	d := &proposalDocument{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(d); err != nil || d.Version != 1 {
		return nil, corrupt
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, corrupt
	}
	if d.Proposals == nil {
		d.Proposals = map[string]*proposalRecord{}
	}
	for id, r := range d.Proposals {
		var args map[string]json.RawMessage
		if r == nil || r.ID != id || id == "" || r.Actor.UserID == "" || r.Actor.CredentialID == "" || r.AddonID == "" || r.ResourceID == "" ||
			r.Generation == 0 || !validState(r.State) || r.Digest == "" || json.Unmarshal(r.Arguments, &args) != nil || args == nil ||
			(ParseAction(r.Action) == ActionUnknown && r.Action != createAction) || (r.State == gateway.ProposalApplied && (r.Receipt == nil || r.Receipt.State != contract.ReceiptCommitted)) ||
			(r.State == gateway.ProposalAbandoned && (r.Resolution == nil || r.Resolution.ActorID == "" || r.Resolution.Reason == "")) {
			return nil, corrupt
		}
		r.Reconciling = false
	}
	return d, nil
}

// proposalStore is the durable proposal state, one process at a time. It uses
// the policy store's patterns: copy, atomic rename, fsync, validation on load,
// and no reset of a corrupt file.
type proposalStore struct {
	dir  string
	lock *os.File
	mu   sync.Mutex
	doc  *proposalDocument
	// failed is set when a change was renamed into place but could not be made
	// durable. Memory then holds it and no further write is accepted.
	failed bool
	// closed is set when the store is released. No change is written after
	// that, so a late caller cannot touch a file that another process may own.
	closed bool
	// invalidations counts revocation sweeps per resource and user. A proposal
	// made under admission that was invalidated meanwhile is not stored.
	invalidations map[string]uint64
	now           func() time.Time
}

func openProposalStore(dir string) (*proposalStore, error) {
	if dir == "" {
		return nil, ErrMigrationRequired
	}
	lock, err := lockDir(dir)
	if err != nil {
		return nil, err
	}
	cleanTemps(dir)
	d, err := loadProposals(dir)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	s := &proposalStore{dir: dir, lock: lock, doc: d, invalidations: map[string]uint64{}, now: time.Now}
	// Drop transient fields from opted-in receipts
	// under the store lock, using the same atomic replacement as settlement.
	changed := false
	for _, r := range d.Proposals {
		if r.ChatOutputs && r.Receipt != nil {
			facts := outputReceiptFacts(*r.Receipt, true)
			if !bytes.Equal(facts.Result.Payload, r.Receipt.Result.Payload) || len(r.Receipt.Result.Outputs) > 0 {
				r.Receipt = &facts
				changed = true
			}
		}
	}
	if changed {
		if err := s.mutate(func(*proposalDocument) error { return nil }); err != nil {
			_ = lock.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *proposalStore) get(id string) (proposalRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.doc.Proposals[id]
	if !ok {
		return proposalRecord{}, false
	}
	return *r.copy(), true
}

func (s *proposalStore) all() []proposalRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]proposalRecord, 0, len(s.doc.Proposals))
	for _, r := range s.doc.Proposals {
		out = append(out, *r.copy())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// mutate applies fn to a copy and publishes it only when durable.
func (s *proposalStore) mutate(fn func(*proposalDocument) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(fn)
}

func (s *proposalStore) mutateLocked(fn func(*proposalDocument) error) error {
	if s.failed || s.closed {
		return ErrUnavailable
	}
	next := s.doc.clone()
	if err := fn(next); err != nil {
		return err
	}
	b, err := json.Marshal(next)
	if err != nil {
		return ErrUnavailable
	}
	renamed, err := durableWrite(filepath.Join(s.dir, proposalFileName), b)
	if err != nil {
		if renamed {
			s.doc = next
			s.failed = true
		}
		return ErrUnavailable
	}
	s.doc = next
	return nil
}

func invalidationKey(resource, user string) string { return resource + "\x00" + user }

func (s *proposalStore) invalidationCount(resource, user string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invalidations[invalidationKey(resource, user)] + s.invalidations[invalidationKey(resource, allUsers)]
}

// allUsers is the user part of the invalidation key of a whole resource.
const allUsers = "*"

// transition moves a proposal from one of the allowed states, atomically with
// the durable write. It reports the stored record after the change.
func (s *proposalStore) transition(id string, from []ProposalState, fn func(*proposalRecord)) (proposalRecord, error) {
	var out proposalRecord
	err := s.mutate(func(d *proposalDocument) error {
		r := d.Proposals[id]
		if r == nil {
			return ErrForbidden
		}
		ok := false
		for _, f := range from {
			ok = ok || r.State == f
		}
		if !ok {
			return ErrProposalClosed
		}
		fn(r)
		r.UpdatedAt = s.now()
		out = *r.copy()
		return nil
	})
	return out, err
}

// Close releases the store. Nothing is written after it returns.
func (s *proposalStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.lock.Close()
}

// BrokerOptions are the host-supplied dependencies of a Broker.
type BrokerOptions struct {
	// DeliverOutput appends one browser-approved result to the original chat, keyed by operation.
	DeliverOutput func(context.Context, contract.Actor, hostops.Binding, string, string, string, string, json.RawMessage) error
	// NoteApplied tells the chat that made a held plain write that the person
	// confirmed it in the browser, keyed by operation. Best effort: its error
	// never changes the receipt.
	NoteApplied func(context.Context, contract.Actor, hostops.Binding, string, string, string, string, json.RawMessage) error
	// SaveOutput publishes a verified stream into the originally bound chat.
	SaveOutput func(context.Context, contract.Actor, hostops.Binding, contract.OutputDescription, io.Reader) (string, error)

	// Runtime resolves the current ready runtime of an addon. Without it the
	// broker is unavailable.
	Runtime gateway.CurrentRuntime
	// Tools reports the tools each installed add-on declares. When nil the
	// Runtime is used if it implements gateway.ToolSource; with neither, a
	// proposal that names a tool is denied.
	Tools gateway.ToolSource
	// Limits bound sizes and timeouts. The zero value selects the defaults.
	Limits contract.Limits
	// Now is the clock. The zero value is time.Now.
	Now func() time.Time
	// ConfirmCredential says which credentials stand for a human at a
	// host-owned confirmation surface. The default accepts a browser session
	// in named-user mode and the local owner in local-owner mode, never an API
	// key.
	ConfirmCredential func(contract.Actor) bool
	// Retention is how long a settled proposal is kept. The zero value
	// selects DefaultProposalRetention; retention can never be disabled.
	Retention time.Duration
	// MaxProposals, MaxProposalsPerUser, MaxArgumentBytes and
	// MaxArgumentBytesPerUser lower the store bounds. Zero or a value above
	// the package default selects the default; a bound is never disabled.
	MaxProposals            int
	MaxProposalsPerUser     int
	MaxArgumentBytes        int64
	MaxArgumentBytesPerUser int64
	// LookupInterval is how often Run asks for the receipts of unresolved
	// proposals that are due. The zero value is five seconds.
	LookupInterval time.Duration
	// BackingExists asks the addon whether the backing of a reserved resource
	// exists. Resolving an unknown create uses it: the reservation is dropped
	// only when it answers "does not exist". Without it a reservation is
	// never dropped by resolution.
	BackingExists func(context.Context, ResourceKey) (bool, error)
	// Credentials gives the preview and the apply of a write tool of an add-on
	// that declares a credential the secret and the resource of the actor's
	// binding, with its write mode. Without it such a write is unavailable.
	Credentials gateway.CredentialSource
	// ConfirmPerson says which credentials stand for a person at a host
	// surface, as opposed to a chat turn. A proposal that awaits a person is
	// confirmed only by such a credential. The default is ConfirmCredential.
	ConfirmPerson func(contract.Actor) bool
	// RelaxApproval says whether the person's own setting lets the call run
	// without a confirmation, for a tool that declares approval "always" and
	// approvalOverridable. The context belongs to the call: the host decides
	// from the chat it binds (who owns it, who sent the message) and never
	// from an argument. It is asked at the preview and again at the apply.
	// Without it, or on any doubt, the answer is no and the proposal waits
	// for a person.
	RelaxApproval func(ctx context.Context, actor contract.Actor, addonID, tool string) bool
	// OnRelaxedRun is called after a proposal that ran without a confirmation
	// ended, with the outcome. It carries the names of the tool and of the
	// connection and never the arguments, so a typed text or a key sequence is
	// not in it. The broker writes its own audit line before it.
	OnRelaxedRun func(ctx context.Context, run RelaxedRun)
}

// RelaxedRun describes one run of a tool without a confirmation.
type RelaxedRun struct {
	AddonID, Tool string
	UserID        string
	// ConnectionID and ConnectionName say which connection acted.
	ConnectionID, ConnectionName string
	// Outcome is "applied", "rejected", "unknown" (the add-on did not report)
	// or "not_run" (the host stopped the call before the add-on saw it).
	Outcome string
}

// Broker is the owner-held proposal state machine. A data or schema mutation
// is stored first, shown to a human with its exact effects, and executed only
// by an explicit confirmation of that stored operation.
type Broker struct {
	createProgress sync.Map // createProgressKey -> provider operation, only during preview/apply
	store          *proposalStore
	opts           BrokerOptions
	mu             sync.Mutex
	policy         *Policy
	// live holds proposals whose Apply this process is running. A receipt
	// lookup must not call such a proposal unknown.
	live map[string]struct{}
	// hooks let tests stop the broker at a named point, as a crash would.
	hooks brokerHooks
	// done ends Run when the broker is closed.
	done chan struct{}
	// ctx is cancelled when the broker closes. It cuts every lookup short, and
	// work waits on running before the store is released.
	ctx     context.Context
	closeFn context.CancelFunc
	running sync.WaitGroup
	closed  bool
	// tickC replaces the ticker of Run. Tests inject it.
	tickC <-chan time.Time
}

type brokerHooks struct {
	// afterExecuting runs once the executing state is durable, before dispatch.
	afterExecuting func(id string)
	// afterApply runs once the runtime answered, before the answer is stored.
	afterApply func(id string)
	// afterSettle runs once the outcome of a create is stored, before its
	// reservation is committed or abandoned.
	afterSettle func(id string)
}

var _ ProposalInvalidator = (*Broker)(nil)

// OpenBroker opens the durable proposal state in dir. Attach it to the policy
// before serving; it is unavailable until then.
func OpenBroker(dir string, opts BrokerOptions) (*Broker, error) {
	if opts.Limits == (contract.Limits{}) {
		opts.Limits = contract.DefaultLimits()
	}
	if err := opts.Limits.Validate(); err != nil {
		return nil, ErrMigrationRequired
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Retention <= 0 {
		opts.Retention = DefaultProposalRetention
	}
	if opts.LookupInterval <= 0 {
		opts.LookupInterval = 5 * time.Second
	}
	if opts.MaxProposals <= 0 || opts.MaxProposals > MaxProposals {
		opts.MaxProposals = MaxProposals
	}
	if opts.MaxProposalsPerUser <= 0 || opts.MaxProposalsPerUser > MaxProposalsPerUser {
		opts.MaxProposalsPerUser = MaxProposalsPerUser
	}
	if opts.MaxArgumentBytes <= 0 || opts.MaxArgumentBytes > MaxProposalArgumentBytes {
		opts.MaxArgumentBytes = MaxProposalArgumentBytes
	}
	if opts.MaxArgumentBytesPerUser <= 0 || opts.MaxArgumentBytesPerUser > MaxProposalArgumentBytesPerUser {
		opts.MaxArgumentBytesPerUser = MaxProposalArgumentBytesPerUser
	}
	s, err := openProposalStore(dir)
	if err != nil {
		return nil, err
	}
	s.now = opts.Now
	b := &Broker{store: s, opts: opts, live: map[string]struct{}{}, done: make(chan struct{})}
	b.ctx, b.closeFn = context.WithCancel(context.Background())
	// Expiry is recorded when the owner starts, not only when a proposal is
	// read. A failed write is not fatal: expiry also holds by the clock.
	_ = b.Sweep()
	return b, nil
}

// Attach binds the policy the broker admits through. It must be called once,
// before the policy serves requests.
func (b *Broker) Attach(p *Policy) {
	b.mu.Lock()
	b.policy = p
	b.mu.Unlock()
	// A pending create proposal holds its reservation: a reconciliation must
	// not drop the resource a human can still confirm.
	p.mu.Lock()
	p.holds = b.holdsReservation
	p.mu.Unlock()
}

// holdsReservation reports a reservation that a pending, unexpired create
// proposal will use.
func (b *Broker) holdsReservation(resourceID string) bool {
	s := b.store
	s.mu.Lock()
	defer s.mu.Unlock()
	now := b.opts.Now()
	for _, r := range s.doc.Proposals {
		if r.Action == createAction && r.ResourceID == resourceID && r.State == gateway.ProposalPending && now.Before(r.ExpiresAt) {
			return true
		}
	}
	return false
}

// wireOperation is the operation identifier the addon sees. A create is named
// by its reservation, so repeating it for one reservation is one operation
// whoever asks, and a receipt lookup needs no proposal.
func (r *proposalRecord) wireOperation() string {
	if r.Action == createAction {
		return "create-" + r.ResourceID
	}
	return r.ID
}

// wireAction is the typed action the addon sees. Creating a database is a
// schema operation for the addon.
func (r *proposalRecord) wireAction() string {
	if r.Action == createAction {
		return string(ActionSchema)
	}
	return r.Action
}

// Close stops the background run, cancels the lookups in flight and waits for
// them, then releases the durable state. Nothing is written after it returns.
func (b *Broker) Close() error {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		close(b.done)
	}
	b.mu.Unlock()
	b.closeFn()
	b.running.Wait()
	return b.store.Close()
}

// enter registers a lookup or the background run with the broker. The context
// it returns ends when the caller's does or when the broker closes. It fails
// once the broker is closed, so Close never waits for work that starts later.
func (b *Broker) enter(ctx context.Context) (context.Context, func(), error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, nil, ErrUnavailable
	}
	b.running.Add(1)
	b.mu.Unlock()
	inner, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(b.ctx, cancel)
	return inner, func() { stop(); cancel(); b.running.Done() }, nil
}

// Gateway adapts the broker to the gateway's ProposalBroker.
func (b *Broker) Gateway() gateway.ProposalBroker { return gatewayBroker{b} }

func (b *Broker) attached() (*Policy, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.policy == nil || b.opts.Runtime == nil {
		return nil, ErrUnavailable
	}
	return b.policy, nil
}

func (b *Broker) confirmCredential(p *Policy, a contract.Actor) bool {
	if b.opts.ConfirmCredential != nil {
		return b.opts.ConfirmCredential(a)
	}
	if p.store.Mode() == ModeLocalOwner {
		return a.CredentialID == LocalOwnerID
	}
	return strings.HasPrefix(a.CredentialID, "session:") && len(a.CredentialID) > len("session:")
}

// InvalidateProposals cancels the pending proposals a user made on a resource.
// It returns only once that is durable; a failure leaves the revocation
// unacknowledged. A proposal that is already executing is drained by policy.
func (b *Broker) InvalidateProposals(_ context.Context, resource ResourceKey, userID string) error {
	s := b.store
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidations[invalidationKey(resource.ResourceID, userID)]++
	return s.mutateLocked(func(d *proposalDocument) error {
		for _, r := range d.Proposals {
			if r.State == gateway.ProposalPending && r.ResourceID == resource.ResourceID && r.AddonID == resource.AddonID && r.Actor.UserID == userID {
				r.State = gateway.ProposalCancelled
				r.Reason = "authority lowered"
				r.UpdatedAt = s.now()
			}
		}
		return nil
	})
}

// canonicalArguments compacts the arguments so the stored and the previewed
// bytes are one value, and requires an object within the payload bound.
func (b *Broker) canonicalArguments(raw json.RawMessage) (json.RawMessage, error) {
	var args map[string]json.RawMessage
	var out bytes.Buffer
	if json.Unmarshal(raw, &args) != nil || args == nil || json.Compact(&out, raw) != nil || int64(out.Len()) > b.opts.Limits.PayloadBytes {
		return nil, ErrForbidden
	}
	return out.Bytes(), nil
}

// digestOf binds a confirmation to everything the human saw and to the
// operation that would run: its identifier, the proposing user, the resource,
// the addon generation, the action, the canonical arguments and the revision.
// The proposer's credential is not part of it, since it is not displayed.
func digestOf(r *proposalRecord) string {
	b, _ := json.Marshal(struct {
		Operation  string            `json:"operation"`
		UserID     string            `json:"user"`
		Mode       string            `json:"mode"`
		AddonID    string            `json:"addon"`
		ResourceID string            `json:"resource"`
		Generation uint64            `json:"generation"`
		Action     string            `json:"action"`
		Arguments  json.RawMessage   `json:"arguments"`
		Revision   contract.Revision `json:"revision"`
		Connection string            `json:"connection,omitempty"`
	}{r.ID, r.Actor.UserID, r.Actor.Mode, r.AddonID, r.ResourceID, r.Generation, r.Action, r.Arguments, r.Revision, r.ConnectionID})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// effects extracts the exact count and a bounded sample from the preview
// summary. An addon that has no separate sample gets the whole summary.
func effects(summary json.RawMessage) (gateway.ProposalEffects, error) {
	var shape struct {
		Count  *uint64         `json:"count"`
		Sample json.RawMessage `json:"sample"`
	}
	out := gateway.ProposalEffects{Sample: summary}
	if json.Unmarshal(summary, &shape) == nil {
		if shape.Count != nil {
			out.Count = *shape.Count
		}
		if len(shape.Sample) > 0 {
			out.Sample = shape.Sample
		}
	}
	if len(out.Sample) > maxEffectSample {
		return out, ErrUnavailable
	}
	return out, nil
}

func (b *Broker) view(r proposalRecord) Proposal {
	p := Proposal{ChatOutputs: r.ChatOutputs, ID: r.ID, OperationID: r.ID, AddonID: r.AddonID, ResourceID: r.ResourceID, Generation: r.Generation, Action: r.Action,
		Arguments: r.Arguments, Revision: r.Revision, Digest: r.Digest, Effects: r.Effects, State: r.State, ExpiresAt: r.ExpiresAt,
		CreatedAt: r.CreatedAt, Receipt: r.Receipt, Reason: r.Reason, Resolution: r.Resolution, AwaitsPerson: r.Await, Hold: r.Hold,
		ConnectionID: r.ConnectionID, ConnectionName: r.ConnectionName}
	if r.ChatOutputs && p.Receipt != nil {
		rc := outputReceiptFacts(*p.Receipt, false)
		p.Receipt = &rc
	}
	if r.State == gateway.ProposalPending {
		p.Blocked = b.blockedBy(r.ResourceID, r.ID) != ""
	}
	return p
}

// blockedBy names an operation on the resource whose outcome is unresolved.
func (b *Broker) blockedBy(resourceID, except string) string {
	for _, r := range b.store.all() {
		if r.ResourceID == resourceID && r.ID != except && r.unresolved() {
			return r.ID
		}
	}
	return ""
}

// blocked is the denial of a write on a resource with an unresolved outcome.
// Only the resource's owner role is told which operation blocks it: another
// user's operation identifier is not for an editor to read.
func (b *Broker) blocked(p *Policy, actor contract.Actor, key ResourceKey, blocker string) error {
	if rec, ok := p.store.get(key.ResourceID); ok && p.role(actor, rec) == RoleOwner {
		return &gateway.OutcomeBlocked{BlockedBy: blocker, Cause: ErrOutcomeBlocked}
	}
	return ErrOutcomeBlocked
}

// authorizeTool denies arguments that name a tool the installed add-on did
// not declare. The source is the configured one, else the runtime when it
// can report declarations; with neither, a named tool is denied.
func (b *Broker) authorizeTool(ctx context.Context, addonID string, generation uint64, args json.RawMessage) error {
	src := b.opts.Tools
	if src == nil {
		src, _ = b.opts.Runtime.(gateway.ToolSource)
	}
	if err := gateway.AuthorizeTool(ctx, src, addonID, generation, args); err != nil {
		if errors.Is(err, gateway.ErrUnavailable) {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return ErrForbidden
	}
	return nil
}

// toolKind returns the kind of the tool the arguments name, from the
// definitions in the manifest of the installed generation. named is false when
// the arguments name no tool. A tool the source cannot give a kind to is
// denied, so a missing definition never grants anything.
func (b *Broker) toolKind(ctx context.Context, addonID string, generation uint64, args json.RawMessage) (kind string, named bool, err error) {
	tool, named := gateway.NamedTool(args)
	if !named {
		return "", false, nil
	}
	var src gateway.CapabilitySource
	if s, ok := b.opts.Tools.(gateway.CapabilitySource); ok {
		src = s
	} else if s, ok := b.opts.Runtime.(gateway.CapabilitySource); ok && b.opts.Tools == nil {
		src = s
	}
	if src == nil {
		return "", true, ErrForbidden
	}
	caps, err := src.DeclaredCapabilities(ctx, addonID, generation)
	if err != nil {
		if errors.Is(err, gateway.ErrUnavailable) || gateway.StatusFor(err) != 403 {
			return "", true, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return "", true, ErrForbidden
	}
	for _, d := range caps.ToolDefinitions {
		if d.Name == tool {
			return d.Kind, true, nil
		}
	}
	return "", true, ErrForbidden
}

// proposalAction is the action a proposal runs under. It comes from the kind of
// the tool the arguments name, never from the caller (model rules R3, R4): a
// write tool is a data write, a schema tool a schema change, and a read or
// create tool is no proposal of this kind. A claim that disagrees with the
// derived action is refused. Arguments that name no tool keep the claim, which
// the role check of Admit still holds to the schema rule.
func (b *Broker) proposalAction(ctx context.Context, addonID string, generation uint64, args json.RawMessage, claimed Action) (Action, error) {
	kind, named, err := b.toolKind(ctx, addonID, generation, args)
	if err != nil || !named {
		return claimed, err
	}
	var derived Action
	switch kind {
	case contract.ToolKindWrite:
		derived = ActionWrite
	case contract.ToolKindSchema:
		derived = ActionSchema
	default:
		return "", ErrForbidden
	}
	if claimed != derived {
		return "", ErrForbidden
	}
	return derived, nil
}

// credentialTool describes the credential a write tool needs.
type credentialTool struct {
	slot contract.CredentialSlot
	def  contract.ToolDefinition
}

// credentialOf returns the credential slot and the tool definition when the
// add-on declares credentials and the arguments name one of its tools.
func (b *Broker) credentialOf(ctx context.Context, addonID string, generation uint64, args json.RawMessage) (credentialTool, bool, error) {
	tool, named := gateway.NamedTool(args)
	if !named {
		return credentialTool{}, false, nil
	}
	var src gateway.CapabilitySource
	if s, ok := b.opts.Tools.(gateway.CapabilitySource); ok {
		src = s
	} else if s, ok := b.opts.Runtime.(gateway.CapabilitySource); ok && b.opts.Tools == nil {
		src = s
	}
	if src == nil {
		return credentialTool{}, false, ErrForbidden
	}
	caps, err := src.DeclaredCapabilities(ctx, addonID, generation)
	if err != nil {
		if errors.Is(err, gateway.ErrUnavailable) || gateway.StatusFor(err) != 403 {
			return credentialTool{}, false, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return credentialTool{}, false, ErrForbidden
	}
	if len(caps.Credentials) == 0 {
		// No credential: the definition still comes back, so the caller can
		// read the approval of the tool. The answer stays "not credentialed".
		for _, d := range caps.ToolDefinitions {
			if d.Name == tool {
				return credentialTool{def: d}, false, nil
			}
		}
		return credentialTool{}, false, nil
	}
	for _, d := range caps.ToolDefinitions {
		if d.Name == tool {
			return credentialTool{slot: caps.Credentials[0], def: d}, true, nil
		}
	}
	return credentialTool{}, false, ErrForbidden
}

// credentialFor asks the owner of the credential for the secret, the resource
// and the write mode of the actor's binding. The resource named by the tool
// must be on that binding's list; the refusal says so before the add-on runs.
// A write mode of off is a refusal as well.
func (b *Broker) credentialFor(ctx context.Context, actor contract.Actor, addonID string, ct credentialTool, args json.RawMessage) (gateway.CredentialGrant, error) {
	if b.opts.Credentials == nil {
		return gateway.CredentialGrant{}, ErrUnavailable
	}
	key, _, err := ct.slot.CredentialResource(ct.def, args)
	omitted := errors.Is(err, contract.ErrResourceOmitted)
	if err != nil && !omitted {
		return gateway.CredentialGrant{}, fmt.Errorf("%w: %w", gateway.ErrInvalidRequest, contract.ErrRefused)
	}
	grant, err := gateway.CredentialFor(ctx, b.opts.Credentials, actor, addonID, key, omitted)
	if err != nil {
		var refusal *gateway.CredentialRefusal
		if errors.As(err, &refusal) {
			return gateway.CredentialGrant{}, refusal
		}
		return gateway.CredentialGrant{}, gateway.ClassifyCheck(err)
	}
	if grant.ResourceID == "" || grant.ResourceKey == "" || grant.Credential == "" {
		return gateway.CredentialGrant{}, ErrForbidden
	}
	if grant.WriteMode != gateway.WritePropose && grant.WriteMode != gateway.WriteAuto {
		return gateway.CredentialGrant{}, &gateway.CredentialRefusal{Code: gateway.CodeWriteNotAllowed}
	}
	return grant, nil
}

// HoldWriteModePropose is the Hold of a proposal that waits only because the
// write mode of its connection is the one that asks first.
const HoldWriteModePropose = "write_mode_propose"

// chatMayConfirm says whether the host took the confirmation of r from a
// paired sender in a messaging chat, and the proposal is of a kind that such a
// sender may confirm: one that waits because the connection asks first. A tool
// that always asks (approval_always) waits for a person at a host surface
// whatever a chat says.
func chatMayConfirm(ctx context.Context, r proposalRecord) bool {
	return gateway.ChatConfirmed(ctx) && r.Credentialed && r.Hold == HoldWriteModePropose
}

// confirmPerson says whether the credential stands for a person at a host
// surface and not for a chat turn.
func (b *Broker) confirmPerson(p *Policy, a contract.Actor) bool {
	if b.opts.ConfirmPerson != nil {
		return b.opts.ConfirmPerson(a)
	}
	return b.confirmCredential(p, a)
}

// runtime resolves the addon's current instance, which must have a client.
func (b *Broker) runtime(ctx context.Context, addonID string) (addonruntime.Instance, error) {
	instance, err := b.opts.Runtime.Runtime(ctx, addonID)
	if err != nil {
		if ctx.Err() != nil {
			return instance, ctx.Err()
		}
		return instance, ErrUnavailable
	}
	if instance.Client == nil {
		return instance, ErrUnavailable
	}
	return instance, nil
}

// Propose stores a data or schema mutation as a pending proposal after a
// preview. It never executes. The request's operation ID becomes the proposal
// ID: it is unique, and repeating the same request returns the same proposal.
// Sharing and deletion are never proposals.
func (b *Broker) Propose(ctx context.Context, actor contract.Actor, request contract.Request) (Proposal, error) {
	p, err := b.attached()
	if err != nil {
		return Proposal{}, err
	}
	// The add-on is checked before its tools, credentials or resources are
	// looked up, so a refused add-on answers as an unknown one.
	if err = p.currentAddon(ctx, actor, request.AddonID); err != nil {
		return Proposal{}, err
	}
	if request.Action == createAction {
		return b.proposeCreate(ctx, p, actor, request)
	}
	claimed := ParseAction(request.Action)
	if claimed != ActionWrite && claimed != ActionSchema {
		return Proposal{}, ErrForbidden
	}
	args, err := b.canonicalArguments(request.Arguments)
	if err != nil {
		return Proposal{}, err
	}
	request.Arguments = args
	// A tool the add-on did not declare is denied before anything is previewed
	// or stored.
	if err = b.authorizeTool(ctx, request.AddonID, request.Generation, args); err != nil {
		return Proposal{}, err
	}
	// The action comes from the tool kind, and Admit holds the role to it.
	action, err := b.proposalAction(ctx, request.AddonID, request.Generation, args, claimed)
	if err != nil {
		return Proposal{}, err
	}
	// A write tool of an add-on with a credential works on an entry of the
	// person's own binding. The host picks the entry from the tool's argument,
	// holds it to the list and to the write mode, and adds the secret to the
	// preview and the apply. It is never stored.
	ct, credentialed, err := b.credentialOf(ctx, request.AddonID, request.Generation, args)
	if err != nil {
		return Proposal{}, err
	}
	var grant gateway.CredentialGrant
	if credentialed {
		if request.ResourceID != "" || ct.def.Kind != contract.ToolKindWrite {
			return Proposal{}, ErrForbidden
		}
		if grant, err = b.credentialFor(ctx, actor, request.AddonID, ct, args); err != nil {
			return Proposal{}, err
		}
		request.ResourceID = grant.ResourceID
	}
	now := b.opts.Now()
	probe := contract.Envelope{Request: request, Authority: contract.Authority{Actor: actor, Scope: "preview", ExpiresAt: now.Add(b.opts.Limits.PreviewTimeout)}}
	if probe.Validate(now, b.opts.Limits) != nil || request.ResourceID == "" {
		return Proposal{}, ErrForbidden
	}
	key := ResourceKey{AddonID: request.AddonID, ResourceID: request.ResourceID}
	admit := func(run func(context.Context) error) error { return p.Admit(ctx, actor, key, action, run) }
	if credentialed {
		// A binding shared with the actor holds the preview as admitted work
		// of its share (grant.Use), so a revocation cancels it.
		admit = func(run func(context.Context) error) error {
			return grant.Use(ctx, func(ctx context.Context) error { return p.AdmitAddon(ctx, actor, request.AddonID, run) })
		}
	} else {
		if key, err = p.Resolve(ctx, actor, request); err != nil {
			return Proposal{}, err
		}
		request.ResourceID = key.ResourceID
	}
	var out Proposal
	err = admit(func(rctx context.Context) error {
		inv := b.store.invalidationCount(key.ResourceID, actor.UserID)
		if existing, ok := b.store.get(request.OperationID); ok {
			// The same operation again returns the stored proposal, so a lost
			// reply is recoverable. Anything else under that ID is a denial.
			if sameRequest(existing, actor, key, request, action) {
				out = b.view(existing)
				return nil
			}
			return ErrForbidden
		}
		if blocker := b.blockedBy(key.ResourceID, ""); blocker != "" {
			return b.blocked(p, actor, key, blocker)
		}
		instance, e := b.runtime(rctx, key.AddonID)
		if e != nil {
			return e
		}
		if instance.Generation != request.Generation {
			return ErrProposalStale
		}
		var preview contract.Preview
		run := func(cg gateway.CredentialGrant) error {
			wire := request
			if credentialed {
				cg.SetOn(&wire)
			}
			env := contract.Envelope{Request: wire, Authority: contract.Authority{Actor: actor, Scope: "preview", ExpiresAt: b.opts.Now().Add(b.opts.Limits.PreviewTimeout)}}
			var err error
			preview, err = instance.Client.Preview(rctx, env)
			return err
		}
		// A preview changes nothing, so a rejected OAuth token is renewed and
		// the preview tried once more. Without a credential the grant is the
		// zero value, whose version zero WithRenewal never renews.
		e = gateway.WithRenewal(rctx, b.opts.Credentials, actor, request.AddonID, grant, run)
		if e != nil {
			if rctx.Err() != nil {
				return rctx.Err()
			}
			if refusal := credentialRefusal(e); refusal != nil {
				return refusal
			}
			if refusal := previewRefusal(e); refusal != nil {
				// The add-on judged the request invalid. A preview changes
				// nothing, so nothing is stored and the ID stays free.
				return refusal
			}
			return ErrUnavailable
		}
		eff, e := effects(preview.Summary)
		if e != nil {
			return e
		}
		created := b.opts.Now()
		expires := created.Add(b.opts.Limits.ProposalExpiry)
		if preview.ExpiresAt.Before(expires) {
			expires = preview.ExpiresAt
		}
		if !expires.After(created) {
			return ErrUnavailable
		}
		rec := &proposalRecord{ID: request.OperationID, Actor: actor, AddonID: key.AddonID, ResourceID: key.ResourceID, Generation: request.Generation,
			Action: string(action), Arguments: args, Revision: preview.Revision, Effects: eff, State: gateway.ProposalPending, CreatedAt: created, ExpiresAt: expires}
		rec.ChatOutputs = ct.def.ChatOutputs
		rec.ChatFiles = ct.def.ChatFiles && ct.def.Kind == contract.ToolKindWrite
		// The chat of the preview is kept for every proposal, not only for
		// chat outputs: the apply runs later, often from a browser confirm
		// that carries no chat, and must keep the workspace access of the
		// chat that proposed it.
		rec.Chat, _ = hostops.BindingOf(ctx)
		if credentialed {
			rec.Credentialed = true
			rec.ConnectionID, rec.ConnectionName = grant.BindingID, grant.BindingName
			rec.Relaxed = b.relaxed(ctx, actor, request.AddonID, ct.def)
			rec.Await = !rec.Relaxed && (grant.WriteMode != gateway.WriteAuto || ct.def.HardApproval())
			if rec.Await && grant.WriteMode != gateway.WriteAuto {
				rec.Hold = "write_mode_propose"
			} else if rec.Await {
				rec.Hold = "approval_always"
			}
		} else if ct.def.Approval == contract.ApprovalAlways {
			// A tool that always asks waits for a person with or without a
			// credential. Only a credential can relax it.
			rec.Await = true
			rec.Hold = "approval_always"
		}
		rec.Digest = digestOf(rec)
		if rctx.Err() != nil {
			return ErrForbidden
		}
		e = b.insert(rec, inv, actor.UserID, created)
		if e == nil {
			out = b.view(*rec)
		}
		return e
	})
	return out, err
}

// withProposalChat binds the apply to the chat that proposed the change. The
// host operations of the add-on then act with that chat's access, as the
// preview did, whoever confirms and from where. The stored chat wins over one
// the confirming caller carries. A proposal that no chat made runs unbound.
func withProposalChat(ctx context.Context, chat hostops.Binding) context.Context {
	if !chat.Valid() {
		return ctx
	}
	return hostops.WithBinding(ctx, chat)
}

// withApplyChat is withProposalChat for the apply of r. The apply of a write
// tool that declares chatFiles is also marked, so it may save files into the
// folder of the chat that proposed it (hostops.WithChatFiles). Without a
// stored chat it gets no mark: a change that no chat made saves no file.
func withApplyChat(ctx context.Context, r proposalRecord) context.Context {
	ctx = withProposalChat(ctx, r.Chat)
	if r.ChatFiles && r.Chat.Valid() {
		ctx = hostops.WithChatFiles(ctx)
	}
	return ctx
}

// credentialRefusal is the credential source's refusal after a rejected
// token, such as reconnect_needed, or nil for any other error.
func credentialRefusal(err error) error {
	var refusal *gateway.CredentialRefusal
	if errors.As(err, &refusal) {
		return refusal
	}
	return nil
}

// relaxed says whether the person's setting lets this call run without a
// confirmation. Only a tool that the manifest marks approvalOverridable can
// be relaxed, and only down from "always"; the answer is no without the
// option.
func (b *Broker) relaxed(ctx context.Context, actor contract.Actor, addonID string, def contract.ToolDefinition) bool {
	if b.opts.RelaxApproval == nil || !def.ApprovalOverridable || def.Approval != contract.ApprovalAlways {
		return false
	}
	return b.opts.RelaxApproval(ctx, actor, addonID, def.Name)
}

// auditRelaxed writes the audit line of a run without a confirmation: which
// tool, which connection and how it ended. The arguments are never in it.
func (b *Broker) auditRelaxed(ctx context.Context, actor contract.Actor, r proposalRecord, receipt contract.Receipt, err error) {
	tool, _ := gateway.NamedTool(r.Arguments)
	var unknown *gateway.OutcomeUnknown
	outcome := "not_run"
	switch {
	case err == nil && receipt.State == contract.ReceiptCommitted:
		outcome = "applied"
	case err == nil, errors.Is(err, ErrProposalConflict):
		outcome = "rejected"
	case errors.As(err, &unknown):
		outcome = "unknown"
	}
	xlog.Info("addons: tool call without a confirmation", "addon", r.AddonID, "tool", tool, "connection", r.ConnectionName,
		"connectionId", r.ConnectionID, "user", actor.UserID, "outcome", outcome)
	if b.opts.OnRelaxedRun != nil {
		b.opts.OnRelaxedRun(ctx, RelaxedRun{AddonID: r.AddonID, Tool: tool, UserID: actor.UserID, ConnectionID: r.ConnectionID, ConnectionName: r.ConnectionName, Outcome: outcome})
	}
}

// previewRefusal types a failed preview that is the add-on's definite answer
// as a refusal: an invalid request, or a conflict with what it holds (a table
// that exists), or as a denial of the person. A preview changes nothing, so neither is an outage and a
// repeat of the same call is refused again. Any other failure returns nil.
func previewRefusal(err error) error {
	switch {
	case errors.Is(err, contract.ErrRefused), errors.Is(err, contract.ErrDenied):
		return gateway.Refused(err)
	case errors.Is(err, addonruntime.ErrConflict):
		// The conflict error itself stays out of the chain: it is an ErrRuntime
		// for callers that do not tell it apart, and the gateway would then
		// read the refusal as an outage again.
		return gateway.Refused(fmt.Errorf("%w: the add-on found a conflict with what it holds", contract.ErrRefused))
	}
	return nil
}

// proposeCreate stores a request to create a resource. The resource does not
// exist, so the host reserves a pending one for the proposer first: it is
// invisible to everyone, counts against the pending quota and is bound to the
// proposer. The proposal records that reservation as its resource. What the
// human is shown is built here from the requested name; the addon only
// validates the request, by a preview that creates nothing. A proposal that
// cannot be stored drops its reservation again.
func (b *Broker) proposeCreate(ctx context.Context, p *Policy, actor contract.Actor, request contract.Request) (Proposal, error) {
	if request.ResourceID != "" {
		return Proposal{}, ErrForbidden
	}
	args, err := b.canonicalArguments(request.Arguments)
	if err != nil {
		return Proposal{}, err
	}
	request.Arguments = args
	if err = b.authorizeTool(ctx, request.AddonID, request.Generation, args); err != nil {
		return Proposal{}, err
	}
	// A creation runs a create tool. A data or schema tool named here would
	// run under the creator's authority on a resource nobody owns yet.
	if kind, named, e := b.toolKind(ctx, request.AddonID, request.Generation, args); e != nil {
		return Proposal{}, e
	} else if named && kind != contract.ToolKindCreate {
		return Proposal{}, ErrForbidden
	}
	now := b.opts.Now()
	probe := contract.Envelope{Request: request, Authority: contract.Authority{Actor: actor, Scope: "preview", ExpiresAt: now.Add(b.opts.Limits.PreviewTimeout)}}
	if probe.Validate(now, b.opts.Limits) != nil {
		return Proposal{}, ErrForbidden
	}
	var asked struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(args, &asked) != nil || asked.Name == "" || len(asked.Name) > maxCreateName {
		return Proposal{}, ErrForbidden
	}
	if err = p.current(ctx, actor); err != nil {
		return Proposal{}, err
	}
	// Expired and cancelled proposals give their reservations back first, so
	// they do not hold the user's pending quota.
	b.settleCreates()
	if existing, ok := b.store.get(request.OperationID); ok {
		// Repeating the request returns the stored proposal.
		if existing.Action == createAction && existing.Actor.UserID == actor.UserID && existing.Actor.Mode == actor.Mode &&
			existing.AddonID == request.AddonID && existing.Generation == request.Generation && bytes.Equal(existing.Arguments, args) {
			return b.view(existing), nil
		}
		return Proposal{}, ErrForbidden
	}
	instance, err := b.runtime(ctx, request.AddonID)
	if err != nil {
		return Proposal{}, err
	}
	if instance.Generation != request.Generation {
		return Proposal{}, ErrProposalStale
	}
	key, release, err := p.reserve(ctx, actor, request.AddonID)
	if err != nil {
		return Proposal{}, err
	}
	// The reservation is in flight until a stored proposal holds it.
	defer release()
	rec := &proposalRecord{ID: request.OperationID, Actor: actor, AddonID: key.AddonID, ResourceID: key.ResourceID, Generation: request.Generation,
		Action: createAction, Arguments: args, State: gateway.ProposalPending}
	env := contract.Envelope{
		Request:   contract.Request{AddonID: key.AddonID, ResourceID: key.ResourceID, OperationID: rec.wireOperation(), Generation: request.Generation, Action: rec.wireAction(), Arguments: args},
		Authority: contract.Authority{Actor: actor, Scope: "preview", ExpiresAt: b.opts.Now().Add(b.opts.Limits.PreviewTimeout)},
	}
	preview, err := func() (contract.Preview, error) {
		defer b.trackCreateProgress(actor, rec)()
		return instance.Client.Preview(ctx, env)
	}()
	if err != nil {
		// A preview creates nothing, so the reservation is dropped.
		_ = p.dropReservation(key)
		if ctx.Err() != nil {
			return Proposal{}, ctx.Err()
		}
		if refusal := previewRefusal(err); refusal != nil {
			return Proposal{}, refusal
		}
		return Proposal{}, ErrUnavailable
	}
	sample, _ := json.Marshal(map[string]string{"action": "create", "addon": key.AddonID, "name": asked.Name})
	created := b.opts.Now()
	expires := created.Add(b.opts.Limits.ProposalExpiry)
	if preview.ExpiresAt.Before(expires) {
		expires = preview.ExpiresAt
	}
	if !expires.After(created) {
		_ = p.dropReservation(key)
		return Proposal{}, ErrUnavailable
	}
	rec.Revision = preview.Revision
	rec.Effects = gateway.ProposalEffects{Count: 1, Sample: sample}
	rec.CreatedAt, rec.ExpiresAt = created, expires
	rec.Digest = digestOf(rec)
	if err = b.insert(rec, b.store.invalidationCount(key.ResourceID, actor.UserID), actor.UserID, created); err != nil {
		_ = p.dropReservation(key)
		return Proposal{}, err
	}
	return b.view(*rec), nil
}

func sameRequest(r proposalRecord, actor contract.Actor, key ResourceKey, request contract.Request, action Action) bool {
	return r.Actor.UserID == actor.UserID && r.Actor.Mode == actor.Mode && r.AddonID == key.AddonID && r.ResourceID == key.ResourceID &&
		r.Generation == request.Generation && r.Action == string(action) && bytes.Equal(r.Arguments, request.Arguments)
}

// live reports a proposal that holds a share of its user's quota: a pending
// one that has not expired, and any unresolved one.
func (r *proposalRecord) live(now time.Time) bool {
	return (r.State == gateway.ProposalPending && now.Before(r.ExpiresAt)) || r.unresolved()
}

// settledState reports a state that ends the proposal's life.
func settledState(s ProposalState) bool {
	switch s {
	case gateway.ProposalCancelled, gateway.ProposalExpired, gateway.ProposalApplied, gateway.ProposalRejected:
		return true
	}
	return false
}

// sweep records expiry and drops what is past retention. It reports whether
// the document changed. A pending proposal is expired by the clock whether or
// not anyone read it, so an unread proposal cannot hold quota or space.
func (b *Broker) sweep(d *proposalDocument, now time.Time) bool {
	changed := false
	for id, r := range d.Proposals {
		if r.State == gateway.ProposalPending && !now.Before(r.ExpiresAt) {
			r.State = gateway.ProposalExpired
			r.Reason = "expired"
			r.UpdatedAt = now
			changed = true
		}
		if r.State == gateway.ProposalAbandoned && r.Resolution != nil && now.Sub(r.Resolution.At) >= AbandonedRetention {
			delete(d.Proposals, id)
			changed = true
		}
		if settledState(r.State) {
			since := r.UpdatedAt
			if since.IsZero() {
				since = r.CreatedAt
			}
			if now.Sub(since) >= b.opts.Retention {
				delete(d.Proposals, id)
				changed = true
			}
		}
	}
	return changed
}

var errNothingToSweep = errors.New("nothing to sweep")

// Sweep makes expiry and retention durable now. The owner calls it on start;
// every insertion does the same, so quota never depends on reads.
func (b *Broker) Sweep() error {
	s := b.store
	s.mu.Lock()
	err := s.mutateLocked(func(d *proposalDocument) error {
		if !b.sweep(d, b.opts.Now()) {
			return errNothingToSweep
		}
		return nil
	})
	s.mu.Unlock()
	// Expired creations give their reservations back.
	b.settleCreates()
	if errors.Is(err, errNothingToSweep) {
		return nil
	}
	return err
}

// settleCreates moves the reservation of every create proposal to what its
// stored state says. It asks nothing of the addon: an applied creation is
// committed, a cancelled, expired or rejected one never created anything and
// is dropped. An unresolved one stays pending until a receipt, the owner's
// resolution or the startup reconciliation settles it. It is idempotent, so
// every path that stores a state calls it and a crash between the two writes
// is repaired by the next call.
func (b *Broker) settleCreates() {
	p, err := b.attached()
	if err != nil {
		return
	}
	for _, r := range b.store.all() {
		if r.Action != createAction {
			continue
		}
		key := ResourceKey{AddonID: r.AddonID, ResourceID: r.ResourceID}
		if !p.reservationPending(key) {
			continue
		}
		switch r.State {
		case gateway.ProposalApplied:
			_ = p.activateReservation(key, r.Actor.UserID)
		case gateway.ProposalCancelled, gateway.ProposalExpired, gateway.ProposalRejected:
			_ = p.dropReservation(key)
		}
	}
}

// insert stores a new pending proposal unless a revocation of the proposer's
// authority ran meanwhile or a quota is reached. The user's own share is
// checked first; the store-wide bounds then make room only by dropping
// settled proposals, the inserting user's own first, never a live one.
func (b *Broker) insert(rec *proposalRecord, inv uint64, user string, now time.Time) error {
	s := b.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.invalidations[invalidationKey(rec.ResourceID, user)]+s.invalidations[invalidationKey(rec.ResourceID, allUsers)] != inv {
		return ErrForbidden
	}
	// Record expiry and retention first so they hold even when the insertion
	// is refused below.
	_ = s.mutateLocked(func(d *proposalDocument) error {
		if !b.sweep(d, now) {
			return errNothingToSweep
		}
		return nil
	})
	return s.mutateLocked(func(d *proposalDocument) error {
		b.sweep(d, now)
		if _, dup := d.Proposals[rec.ID]; dup {
			return ErrForbidden
		}
		size := int64(len(rec.Arguments))
		liveCount, liveBytes := 0, int64(0)
		for _, r := range d.Proposals {
			if r.Actor.UserID == user && r.live(now) {
				liveCount++
				liveBytes += int64(len(r.Arguments))
			}
		}
		if liveCount >= b.opts.MaxProposalsPerUser {
			return ErrProposalUserQuota
		}
		if liveBytes+size > b.opts.MaxArgumentBytesPerUser {
			return ErrProposalBytesQuota
		}
		if err := b.makeRoom(d, user, size); err != nil {
			return err
		}
		d.Proposals[rec.ID] = rec.copy()
		return nil
	})
}

// makeRoom drops settled proposals until one more record of size bytes fits.
// It fails with a typed quota error when only live proposals remain.
func (b *Broker) makeRoom(d *proposalDocument, user string, size int64) error {
	total := int64(0)
	for _, r := range d.Proposals {
		total += int64(len(r.Arguments))
	}
	var settled []*proposalRecord
	for _, r := range d.Proposals {
		if settledState(r.State) {
			settled = append(settled, r)
		}
	}
	// The inserting user's own records go first, then the oldest.
	sort.Slice(settled, func(i, j int) bool {
		a, c := settled[i], settled[j]
		if (a.Actor.UserID == user) != (c.Actor.UserID == user) {
			return a.Actor.UserID == user
		}
		return a.CreatedAt.Before(c.CreatedAt)
	})
	for len(d.Proposals) >= b.opts.MaxProposals || total+size > b.opts.MaxArgumentBytes {
		if len(settled) == 0 {
			if total+size > b.opts.MaxArgumentBytes {
				return ErrProposalBytesQuota
			}
			return ErrProposalStoreFull
		}
		total -= int64(len(settled[0].Arguments))
		delete(d.Proposals, settled[0].ID)
		settled = settled[1:]
	}
	return nil
}

// own returns the actor's stored proposal. A missing proposal and another
// user's proposal are the same denial.
func (b *Broker) own(actor contract.Actor, id string) (proposalRecord, error) {
	r, ok := b.store.get(id)
	if !ok || r.Actor.UserID != actor.UserID || r.Actor.Mode != actor.Mode || id == "" {
		return proposalRecord{}, ErrForbidden
	}
	return r, nil
}

// expire records the expiry of a pending proposal that ran out of time.
func (b *Broker) expire(r proposalRecord) (proposalRecord, bool) {
	if r.State != gateway.ProposalPending || b.opts.Now().Before(r.ExpiresAt) {
		return r, false
	}
	n, err := b.store.transition(r.ID, []ProposalState{gateway.ProposalPending}, func(x *proposalRecord) {
		x.State = gateway.ProposalExpired
		x.Reason = "expired"
	})
	if err != nil {
		// The expiry still holds even if it could not be written down.
		r.State = gateway.ProposalExpired
		return r, true
	}
	b.settleCreates()
	return n, true
}

// Get returns the actor's proposal. One of an add-on the actor may not use is
// refused like an unknown one.
func (b *Broker) Get(ctx context.Context, actor contract.Actor, id string) (Proposal, error) {
	p, err := b.attached()
	if err != nil {
		return Proposal{}, err
	}
	if err = p.current(ctx, actor); err != nil {
		return Proposal{}, err
	}
	r, err := b.own(actor, id)
	if err != nil {
		return Proposal{}, err
	}
	if err = p.allowed(ctx, actor, r.AddonID); err != nil {
		return Proposal{}, err
	}
	r, _ = b.expire(r)
	return b.view(r), nil
}

// Pending lists the actor's own proposals that still wait for a decision,
// newest first and bounded by gateway.MaxPendingListed. A proposal that ran
// out of time is recorded as expired and left out, and so is one of an add-on
// the actor may not use (it stays stored). It reads only: it needs a current
// identity and applies nothing.
func (b *Broker) Pending(ctx context.Context, actor contract.Actor) ([]Proposal, error) {
	p, err := b.attached()
	if err != nil {
		return nil, err
	}
	if err = p.current(ctx, actor); err != nil {
		return nil, err
	}
	var mine []proposalRecord
	for _, r := range b.store.all() {
		if r.Actor.UserID != actor.UserID || r.Actor.Mode != actor.Mode || r.State != gateway.ProposalPending {
			continue
		}
		cur, expired := b.expire(r)
		if expired {
			continue
		}
		mine = append(mine, cur)
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].CreatedAt.After(mine[j].CreatedAt) })
	// Asked once per add-on of this call, after the store was read, and before
	// the bound so that left-out proposals take no room.
	answers := map[string]error{}
	var shown []proposalRecord
	for _, r := range mine {
		answer, asked := answers[r.AddonID]
		if !asked {
			answer = p.allowed(ctx, actor, r.AddonID)
			answers[r.AddonID] = answer
		}
		switch {
		case answer == nil:
			shown = append(shown, r)
		case !errors.Is(answer, ErrForbidden):
			return nil, answer
		}
	}
	mine = shown
	if len(mine) > gateway.MaxPendingListed {
		mine = mine[:gateway.MaxPendingListed]
	}
	out := make([]Proposal, 0, len(mine))
	for _, r := range mine {
		out = append(out, b.view(r))
	}
	return out, nil
}

// Cancel withdraws a pending proposal. It needs a current identity and access
// to the add-on, no resource role: a user whose write authority was lowered
// can still withdraw.
func (b *Broker) Cancel(ctx context.Context, actor contract.Actor, id string) error {
	_, err := b.cancel(ctx, actor, id, true)
	return err
}

// cancel withdraws the actor's own pending proposal. checkAccess is false only
// for Withdraw, which gives nothing of the proposal back.
func (b *Broker) cancel(ctx context.Context, actor contract.Actor, id string, checkAccess bool) (proposalRecord, error) {
	p, err := b.attached()
	if err != nil {
		return proposalRecord{}, err
	}
	if err = p.current(ctx, actor); err != nil {
		return proposalRecord{}, err
	}
	r, err := b.own(actor, id)
	if err != nil {
		return proposalRecord{}, err
	}
	// The answer carries the whole proposal, so a refused user gets none. It
	// expires by itself.
	if checkAccess {
		if err = p.allowed(ctx, actor, r.AddonID); err != nil {
			return proposalRecord{}, err
		}
	}
	if r.State == gateway.ProposalCancelled {
		return r, nil
	}
	out, err := b.store.transition(id, []ProposalState{gateway.ProposalPending}, func(x *proposalRecord) {
		x.State = gateway.ProposalCancelled
		x.Reason = "cancelled"
	})
	if err == nil {
		b.settleCreates()
	}
	return out, err
}

// Confirm applies the stored proposal once. It is the only way a stored
// mutation reaches the addon, and it uses exactly the stored parameters.
func (b *Broker) Confirm(ctx context.Context, actor contract.Actor, proposalID string) (contract.Receipt, error) {
	return b.ConfirmBound(ctx, actor, proposalID, "")
}

// ConfirmBound is Confirm for a confirmation that names the digest the human
// saw. An empty digest skips the comparison and is for internal callers.
func (b *Broker) ConfirmBound(ctx context.Context, actor contract.Actor, proposalID, digest string) (contract.Receipt, error) {
	p, err := b.attached()
	if err != nil {
		return contract.Receipt{}, err
	}
	if err = p.current(ctx, actor); err != nil {
		return contract.Receipt{}, err
	}
	// A tool, an agent or an API key is a valid account but not a human at a
	// confirmation surface: it can propose and never approve.
	if !b.confirmCredential(p, actor) {
		return contract.Receipt{}, ErrForbidden
	}
	r, err := b.own(actor, proposalID)
	if err != nil {
		return contract.Receipt{}, err
	}
	// Before the state: a settled or unknown proposal answers with its receipt,
	// redelivers output or asks the add-on, all without an admission.
	if err = p.allowed(ctx, actor, r.AddonID); err != nil {
		return contract.Receipt{}, err
	}
	// What is stored must still be what was shown: a record changed at rest
	// never runs, whatever digest the caller names.
	if digestOf(&r) != r.Digest || (digest != "" && digest != r.Digest) {
		return contract.Receipt{}, ErrProposalChanged
	}
	switch r.State {
	case gateway.ProposalApplied, gateway.ProposalRejected:
		// Single use: a repeat gets the stored answer and executes nothing.
		// A creation whose reservation was not settled yet is settled now.
		b.settleCreates()
		if r.Receipt != nil {
			if r.BrowserDelivery {
				if err := b.deliverBrowserOutput(ctx, r, *r.Receipt); err != nil {
					return contract.Receipt{}, err
				}
				if _, err = b.store.transition(r.ID, []ProposalState{gateway.ProposalApplied}, func(x *proposalRecord) { x.BrowserDelivery = false }); err != nil {
					return contract.Receipt{}, err
				}
			}
			return outputDelivery(ctx, r, *r.Receipt, false), nil
		}
		return contract.Receipt{}, ErrProposalClosed
	case gateway.ProposalExecuting, gateway.ProposalOutcomeUnknown, gateway.ProposalAbandoned:
		return b.resolveForConfirm(ctx, r)
	case gateway.ProposalExpired:
		return contract.Receipt{}, ErrProposalExpired
	case gateway.ProposalPending:
	default:
		// Cancelled, and any state added later, never runs.
		return contract.Receipt{}, ErrProposalClosed
	}
	if _, expired := b.expire(r); expired {
		return contract.Receipt{}, ErrProposalExpired
	}
	// The stored tool must still be one the installed add-on declares.
	if err = b.authorizeTool(ctx, r.AddonID, r.Generation, r.Arguments); err != nil {
		return contract.Receipt{}, err
	}
	if r.Await && !b.confirmPerson(p, actor) && !chatMayConfirm(ctx, r) {
		// Only a person at a host surface applies it: a chat turn or an agent
		// that proposed it cannot.
		return contract.Receipt{}, ErrForbidden
	}
	if r.Await && !r.Credentialed && (gateway.IsChatTurn(ctx) || gateway.ChatConfirmed(ctx)) {
		// Without a credential the marks of the call are the only sign that a
		// chat, not the browser, asks for the apply. A paired messaging sender
		// may confirm only a credentialed proposal that waits for the write
		// mode, so no mark lifts this hold.
		return contract.Receipt{}, ErrForbidden
	}
	key := ResourceKey{AddonID: r.AddonID, ResourceID: r.ResourceID}
	var receipt contract.Receipt
	var outcome error
	run := func(rctx context.Context) error {
		receipt, outcome = b.execute(rctx, actor, r.ID)
		if r.Relaxed {
			b.auditRelaxed(rctx, actor, r, receipt, outcome)
		}
		return outcome
	}
	if r.Credentialed {
		err = p.AdmitAddon(ctx, actor, r.AddonID, run)
	} else if r.Action == createAction {
		// No resource exists to hold a role on: the actor needs creation
		// authority now and must own the pending reservation.
		err = p.admitCreate(ctx, actor, key, run)
	} else {
		err = p.Admit(ctx, actor, key, ParseAction(r.Action), run)
	}
	if err != nil {
		return contract.Receipt{}, err
	}
	return outputDelivery(ctx, r, receipt, true), nil
}

// resolveForConfirm answers a repeated confirmation of an unresolved proposal
// by receipt lookup. It never applies again.
func (b *Broker) resolveForConfirm(ctx context.Context, r proposalRecord) (contract.Receipt, error) {
	receipt, err := b.Reconcile(ctx, r.ID)
	if err == nil && (receipt.State == contract.ReceiptCommitted || receipt.State == contract.ReceiptRejected) {
		return outputDelivery(ctx, r, receipt, false), nil
	}
	return contract.Receipt{}, &gateway.OutcomeUnknown{OperationID: r.ID}
}

// execute runs under admission. The executing state is durable before the
// runtime sees the operation, so a crash always leaves a proposal that
// reconciliation can find.
func (b *Broker) execute(ctx context.Context, actor contract.Actor, id string) (contract.Receipt, error) {
	r, ok := b.store.get(id)
	if !ok || r.State != gateway.ProposalPending {
		return contract.Receipt{}, ErrProposalClosed
	}
	if digestOf(&r) != r.Digest {
		return contract.Receipt{}, ErrProposalChanged
	}
	if r.Action == createAction {
		// The reservation stays in flight until the outcome is stored, so a
		// reconciliation cannot drop it while the addon is creating.
		defer b.policy.track(r.ResourceID)()
	}
	if _, expired := b.expire(r); expired {
		return contract.Receipt{}, ErrProposalExpired
	}
	if blocker := b.blockedBy(r.ResourceID, r.ID); blocker != "" {
		return contract.Receipt{}, b.blocked(b.policy, actor, ResourceKey{AddonID: r.AddonID, ResourceID: r.ResourceID}, blocker)
	}
	instance, err := b.runtime(ctx, r.AddonID)
	if err != nil {
		return contract.Receipt{}, err
	}
	if instance.Generation != r.Generation {
		_, _ = b.store.transition(id, []ProposalState{gateway.ProposalPending}, func(x *proposalRecord) {
			x.State = gateway.ProposalRejected
			x.Reason = "addon generation changed"
		})
		return contract.Receipt{}, ErrProposalStale
	}
	if ctx.Err() != nil {
		return contract.Receipt{}, ErrForbidden
	}
	// The credential is fetched again for the apply: the person may have
	// lowered the write mode, removed the repository from the list or replaced
	// the token since the proposal. A refusal leaves the proposal pending.
	var grant gateway.CredentialGrant
	if r.Credentialed {
		ct, credentialed, cerr := b.credentialOf(ctx, r.AddonID, r.Generation, r.Arguments)
		if cerr != nil {
			return contract.Receipt{}, cerr
		}
		if !credentialed || r.Actor.UserID != actor.UserID {
			return contract.Receipt{}, ErrForbidden
		}
		// The apply uses the connection the person saw at the preview, not
		// the one the chat would pick now.
		if r.ConnectionID != "" {
			ctx = gateway.WithConnection(ctx, r.ConnectionID)
		}
		if grant, err = b.credentialFor(ctx, actor, r.AddonID, ct, r.Arguments); err != nil {
			return contract.Receipt{}, err
		}
		if grant.ResourceID != r.ResourceID || (r.ConnectionID != "" && grant.BindingID != r.ConnectionID) {
			return contract.Receipt{}, ErrForbidden
		}
		// A proposal that waits for a person is confirmed at a host surface,
		// never from a chat turn: in local-owner mode the credential of a
		// chat turn is the browser's, so the mark of the call decides.
		// A run without a confirmation is asked again: the person may have
		// switched the setting back, or the chat may no longer qualify.
		stillRelaxed := r.Relaxed && b.relaxed(ctx, actor, r.AddonID, ct.def)
		if r.Relaxed && !stillRelaxed && (gateway.IsChatTurn(ctx) || !b.confirmPerson(b.policy, actor)) {
			return contract.Receipt{}, ErrForbidden
		}
		if (r.Await || (grant.WriteMode != gateway.WriteAuto && !stillRelaxed)) && (gateway.IsChatTurn(ctx) || !b.confirmPerson(b.policy, actor)) && !chatMayConfirm(ctx, r) {
			return contract.Receipt{}, ErrForbidden
		}
	}
	_, bound := hostops.BindingOf(ctx)
	r.BrowserDelivery = r.ChatOutputs && r.Chat.Valid() && !bound && !gateway.ChatConfirmed(ctx) && !gateway.IsChatTurn(ctx)
	// Claim this ID before making Executing observable. Only the owner of the
	// claim releases it, including when the durable transition itself fails.
	b.mu.Lock()
	if _, claimed := b.live[id]; claimed {
		b.mu.Unlock()
		return contract.Receipt{}, ErrProposalClosed
	}
	b.live[id] = struct{}{}
	b.mu.Unlock()
	defer func() { b.mu.Lock(); delete(b.live, id); b.mu.Unlock() }()
	if _, err = b.store.transition(id, []ProposalState{gateway.ProposalPending}, func(x *proposalRecord) {
		x.BrowserDelivery = r.BrowserDelivery
		x.State = gateway.ProposalExecuting
		x.Reason = ""
		x.UnknownSince = b.opts.Now()
	}); err != nil {
		return contract.Receipt{}, err
	}
	if b.hooks.afterExecuting != nil {
		b.hooks.afterExecuting(id)
	}
	if ctx.Err() != nil {
		// Nothing was sent, so this is a definite cancellation.
		_, _ = b.store.transition(id, []ProposalState{gateway.ProposalExecuting}, func(x *proposalRecord) {
			x.State = gateway.ProposalCancelled
			x.Reason = "authority lowered before dispatch"
		})
		return contract.Receipt{}, ErrForbidden
	}
	wire := contract.Request{AddonID: r.AddonID, ResourceID: r.ResourceID, OperationID: r.wireOperation(), Generation: r.Generation, Action: r.wireAction(), Arguments: r.Arguments}
	var receipt contract.Receipt
	// applyCtx is the context of the hold of the grant while the apply runs.
	applyCtx := ctx
	apply := func(cg gateway.CredentialGrant) error {
		w := wire
		if r.Credentialed {
			cg.SetOn(&w)
		}
		env := contract.Envelope{
			Request:   w,
			Authority: contract.Authority{Actor: actor, Scope: "apply", ExpiresAt: b.opts.Now().Add(b.opts.Limits.ApplyTimeout)},
		}
		var err error
		if r.Action == createAction {
			defer b.trackCreateProgress(actor, &r)()
		}
		receipt, err = instance.Client.Apply(withApplyChat(applyCtx, r), env, r.Revision)
		if err == nil && r.ChatOutputs && receipt.State == contract.ReceiptCommitted {
			env.Request = wire
			env.Authority.Scope = "output"
			b.publishOutputs(applyCtx, instance.Client, r.Chat, env, &receipt.Result)
		}
		return err
	}
	// The apply of a binding shared with the actor runs inside the hold of
	// its share. A hold that refuses never called the add-on. The add-on
	// answers credential_rejected only when the service refused the token and
	// nothing changed, so the apply may run again with a renewed one. Without
	// a credential the grant is the zero value, which WithRenewal never
	// renews.
	sent, lowered := false, false
	held := grant.Use(ctx, func(hctx context.Context) error {
		sent = true
		applyCtx = hctx
		err = gateway.WithRenewal(hctx, b.opts.Credentials, actor, r.AddonID, grant, apply)
		lowered = hctx.Err() != nil && ctx.Err() == nil
		return nil
	})
	if !sent {
		_, _ = b.store.transition(id, []ProposalState{gateway.ProposalExecuting}, func(x *proposalRecord) {
			x.State = gateway.ProposalPending
			x.Reason = ""
			x.UnknownSince = time.Time{}
		})
		if held == nil || errors.Is(held, ErrUnavailable) {
			return contract.Receipt{}, ErrUnavailable
		}
		return contract.Receipt{}, ErrForbidden
	}
	if b.hooks.afterApply != nil {
		b.hooks.afterApply(id)
	}
	unknown := &gateway.OutcomeUnknown{OperationID: id}
	if errors.Is(err, contract.ErrRefused) || errors.Is(err, contract.ErrDenied) {
		// The add-on refused or denied the apply before it began: it is deterministic
		// and nothing was applied, so the proposal ends as rejected and the
		// resource is not blocked by an unresolved outcome.
		b.settle(id, gateway.ProposalRejected, nil, "refused by the addon as invalid")
		return contract.Receipt{}, gateway.Refused(err)
	}
	if errors.Is(err, addonruntime.ErrConflict) {
		// R38: a conflict is the add-on's definite answer. Nothing was applied.
		b.settle(id, gateway.ProposalRejected, nil, "refused by the addon as a conflict")
		return contract.Receipt{}, ErrProposalConflict
	}
	if typed := credentialRefusal(err); r.Credentialed && (typed != nil || errors.Is(err, contract.ErrCredentialRejected)) {
		// The service refused the token and nothing was applied: the proposal
		// waits again, for the person to reconnect or to retry later.
		if typed == nil {
			typed = ErrUnavailable
		}
		_, _ = b.store.transition(id, []ProposalState{gateway.ProposalExecuting}, func(x *proposalRecord) {
			x.State = gateway.ProposalPending
			x.Reason = ""
			x.UnknownSince = time.Time{}
		})
		return contract.Receipt{}, typed
	}
	if errors.Is(err, addonruntime.ErrNotSent) {
		// The request never reached the wire, so the add-on cannot have seen it
		// and no outcome is unknown. A hold or lowered authority that cancelled
		// the dispatch ends the proposal (R35); any other cause (no slot, a
		// withdrawn client, an envelope that failed validation) returns it to
		// pending so the same confirmation can run again (R34, R29).
		state, reason, answer := gateway.ProposalPending, "", err
		if ctx.Err() != nil || lowered {
			state, reason, answer = gateway.ProposalCancelled, "authority lowered before dispatch", ErrForbidden
		}
		_, _ = b.store.transition(id, []ProposalState{gateway.ProposalExecuting}, func(x *proposalRecord) {
			x.State = state
			x.Reason = reason
			x.UnknownSince = time.Time{}
		})
		return contract.Receipt{}, answer
	}
	if err != nil {
		// R39: the request may have reached the add-on and nothing answers for it.
		b.settle(id, gateway.ProposalOutcomeUnknown, nil, "apply did not report")
		return contract.Receipt{}, unknown
	}
	switch receipt.State {
	case contract.ReceiptCommitted:
		// Deliver before settlement: if the response is lost, the operation ID
		// suppresses duplicate chat entries. Never repeat the remote command.
		deliveryErr := b.deliverBrowserOutput(ctx, r, receipt)
		b.settleReceipt(id, gateway.ProposalApplied, &receipt, "", deliveryErr == nil)
		b.noteAppliedInChat(ctx, r, receipt)
		return receipt, deliveryErr
	case contract.ReceiptRejected:
		if r.ChatOutputs {
			receipt.Result = contract.Result{}
		}
		b.settle(id, gateway.ProposalRejected, &receipt, "rejected by the addon")
		return receipt, nil
	}
	b.settle(id, gateway.ProposalOutcomeUnknown, nil, "apply is not settled")
	return contract.Receipt{}, unknown
}

// settle records the end state of an executed proposal. A failed write leaves
// the durable executing state, which reconciliation resolves later.
func (b *Broker) settle(id string, state ProposalState, receipt *contract.Receipt, reason string) {
	b.settleReceipt(id, state, receipt, reason, false)
}
func (b *Broker) settleReceipt(id string, state ProposalState, receipt *contract.Receipt, reason string, delivered bool) {
	_, _ = b.store.transition(id, []ProposalState{gateway.ProposalExecuting, gateway.ProposalOutcomeUnknown, gateway.ProposalAbandoned}, func(x *proposalRecord) {
		if delivered {
			x.BrowserDelivery = false
		}
		x.State = state
		x.Reason = reason
		if receipt != nil {
			c := *receipt
			if x.ChatOutputs {
				c = outputReceiptFacts(c, true)
			}
			x.Receipt = &c
		}
	})
	if b.hooks.afterSettle != nil {
		b.hooks.afterSettle(id)
	}
	b.settleCreates()
}

// gatewayBroker adapts Broker to gateway.ProposalBroker.
type gatewayBroker struct{ b *Broker }

// byState decides what an outage of a state-changing call means by the
// owner's own record of the proposal: one that reached the addon (executing
// or outcome-unknown) is an unknown outcome with the original operation ID,
// whatever error the call ended with. Anything else is left to the caller as
// a plain outage. Only the proposer's own record is consulted.
func (g gatewayBroker) byState(actor contract.Actor, id string, err error) error {
	var unknown *gateway.OutcomeUnknown
	if err == nil || errors.As(err, &unknown) || gateway.StatusFor(err) != 503 {
		return err
	}
	if r, ok := g.b.store.get(id); ok && r.Actor.UserID == actor.UserID && r.Actor.Mode == actor.Mode && r.unresolved() {
		return &gateway.OutcomeUnknown{OperationID: id}
	}
	return err
}

func (g gatewayBroker) Propose(ctx context.Context, a contract.Actor, r contract.Request) (Proposal, error) {
	return g.b.Propose(ctx, a, r)
}

func (g gatewayBroker) Confirm(ctx context.Context, a contract.Actor, id, digest string) (Proposal, error) {
	if digest == "" {
		// A confirmation names what the human saw; an unbound one is refused.
		return Proposal{}, ErrProposalChanged
	}
	receipt, err := g.b.ConfirmBound(ctx, a, id, digest)
	if err != nil {
		return Proposal{}, g.byState(a, id, err)
	}
	// The confirmation already proved the caller's identity and ownership of
	// the proposal. Reading the record back needs no second check: one that
	// failed here would report an outage for an operation that was applied.
	r, ok := g.b.store.get(id)
	if !ok {
		return Proposal{}, ErrUnavailable
	}
	p := g.b.view(r)
	if r.ChatOutputs {
		p.Receipt = &receipt
	}
	return p, nil
}

func (g gatewayBroker) Cancel(ctx context.Context, a contract.Actor, id string) (Proposal, error) {
	r, err := g.b.cancel(ctx, a, id, true)
	if err != nil {
		return Proposal{}, g.byState(a, id, err)
	}
	return g.b.view(r), nil
}

// Withdraw is the host's cancel of a proposal it has just stored (see
// gateway.WithdrawProposal).
func (g gatewayBroker) Withdraw(ctx context.Context, a contract.Actor, id string) error {
	if _, err := g.b.cancel(ctx, a, id, false); err != nil {
		return g.byState(a, id, err)
	}
	return nil
}

func (g gatewayBroker) Get(ctx context.Context, a contract.Actor, id string) (Proposal, error) {
	return g.b.Get(ctx, a, id)
}

// Resolve is never classified by the state of the proposal: the resolver is
// the resource owner, who is not always the proposer, and the answer must not
// depend on who proposed. An outage of the resolution is a
// proposal_unavailable from every frontend; the proposal itself stays in the
// state the owner recorded, and reading it tells the client which.
func (g gatewayBroker) Resolve(ctx context.Context, a contract.Actor, id, digest, reason string) (Proposal, error) {
	return g.b.Resolve(ctx, a, id, digest, reason)
}

func (g gatewayBroker) Reconcile(ctx context.Context, a contract.Actor, id string) (Proposal, error) {
	return g.b.reconcileFor(ctx, a, id)
}

func (g gatewayBroker) Pending(ctx context.Context, a contract.Actor) ([]Proposal, error) {
	return g.b.Pending(ctx, a)
}

func (g gatewayBroker) Unresolved(ctx context.Context, a contract.Actor, resourceID string) ([]gateway.BlockingProposal, error) {
	return g.b.Unresolved(ctx, a, resourceID)
}
