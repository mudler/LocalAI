package p2psharing

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Resources are the compute of a machine, as a lender offers it and a
// borrower is granted it.
type Resources struct {
	GPU      bool   `json:"gpu,omitempty"`
	CPUCores int    `json:"cpu_cores,omitempty"`
	VRAMGB   int    `json:"vram_gb,omitempty"`
	MemoryGB int    `json:"memory_gb,omitempty"`
	Label    string `json:"label,omitempty"`
}

// Caps are the limits the lender puts on what a borrower may use.
type Caps struct {
	// MaxVRAMGB and MaxParallel bound the borrower's use; 0 is the offer.
	MaxVRAMGB   int `json:"max_vram_gb,omitempty"`
	MaxParallel int `json:"max_parallel,omitempty"`
}

// WorkerParams are the settings of a worker share (Share.Params): the offer.
type WorkerParams struct {
	Resources Resources `json:"resources"`
	Caps      Caps      `json:"caps"`
	// AutoApprove accepts a borrower of the audience without asking. Off by
	// default: the lender approves each borrower.
	AutoApprove bool `json:"auto_approve,omitempty"`
}

// ParseWorkerParams reads Share.Params of a worker share.
func ParseWorkerParams(raw json.RawMessage) (WorkerParams, error) {
	var p WorkerParams
	if len(raw) == 0 {
		return p, nil
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, invalid("the worker settings are not valid JSON")
	}
	return p, nil
}

// LeaseState is the state of a lease.
type LeaseState string

// The lease states.
const (
	LeasePending  LeaseState = "pending"
	LeaseActive   LeaseState = "active"
	LeaseDenied   LeaseState = "denied"
	LeaseDraining LeaseState = "draining"
	LeaseEnded    LeaseState = "ended"
)

// Lease is one borrower's use of a worker share: the lender's side of a
// lend. The lender approves it, with the caps it chooses, and revokes it.
type Lease struct {
	ID        string     `json:"id"`
	Share     string     `json:"share"`
	Borrower  string     `json:"borrower"`
	Resources Resources  `json:"resources"`
	Caps      Caps       `json:"caps"`
	State     LeaseState `json:"state"`
	Since     time.Time  `json:"since"`

	changed chan struct{}
}

// LeaseBook keeps the leases of this instance, as a lender.
type LeaseBook struct {
	mu     sync.Mutex
	leases map[string]*Lease
}

// NewLeaseBook returns an empty book.
func NewLeaseBook() *LeaseBook { return &LeaseBook{leases: map[string]*Lease{}} }

// List returns the leases that are not over.
func (b *LeaseBook) List() []Lease {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []Lease{}
	for _, l := range b.leases {
		if l.State != LeaseEnded {
			out = append(out, *l)
		}
	}
	return out
}

func (b *LeaseBook) get(id string) (*Lease, bool) {
	l, ok := b.leases[id]
	return l, ok
}

// Approve activates a pending lease with the caps the lender chose.
func (b *LeaseBook) Approve(id string, caps *Caps) (Lease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l, ok := b.get(id)
	if !ok || l.State != LeasePending {
		return Lease{}, ErrNotFound
	}
	if caps != nil {
		l.Caps = *caps
	}
	l.State = LeaseActive
	close(l.changed)
	l.changed = make(chan struct{})
	return *l, nil
}

// Deny refuses a pending lease.
func (b *LeaseBook) Deny(id string) error { return b.end(id, LeaseDenied, LeasePending) }

// Revoke ends a lease: the borrower is told to drain and deregister.
func (b *LeaseBook) Revoke(id string) error {
	return b.end(id, LeaseDraining, LeasePending, LeaseActive)
}

func (b *LeaseBook) end(id string, to LeaseState, from ...LeaseState) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	l, ok := b.get(id)
	if !ok {
		return ErrNotFound
	}
	for _, f := range from {
		if l.State == f {
			l.State = to
			close(l.changed)
			l.changed = make(chan struct{})
			return nil
		}
	}
	return ErrNotFound
}

// revokeShare drains every lease of a share that ended.
func (b *LeaseBook) revokeShare(share string) {
	b.mu.Lock()
	var ids []string
	for id, l := range b.leases {
		if l.Share == share && (l.State == LeasePending || l.State == LeaseActive) {
			ids = append(ids, id)
		}
	}
	b.mu.Unlock()
	for _, id := range ids {
		_ = b.Revoke(id)
	}
}

func (b *LeaseBook) open(share, borrower string, r Resources, c Caps, state LeaseState) *Lease {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := &Lease{ID: uuid.NewString(), Share: share, Borrower: borrower, Resources: r, Caps: c, State: state, Since: time.Now().UTC(), changed: make(chan struct{})}
	b.leases[l.ID] = l
	return l
}

// snapshot returns the lease and the channel that closes when it changes.
func (b *LeaseBook) snapshot(id string) (Lease, <-chan struct{}, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l, ok := b.get(id)
	if !ok {
		return Lease{}, nil, false
	}
	return *l, l.changed, true
}

func (b *LeaseBook) finish(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if l, ok := b.get(id); ok {
		l.State = LeaseEnded
	}
}

// LeaseEvent is one line the lender sends on the control stream of a lease.
type LeaseEvent struct {
	State LeaseState `json:"state"`
	Lease *Lease     `json:"lease,omitempty"`
	// Beat is set on the periodic line that keeps the lease alive.
	Beat time.Time `json:"beat,omitempty"`
}

// WorkerHost is what the worker kind needs of the machine.
type WorkerHost interface {
	// Capacity reports the compute of this machine, to check an offer
	// against and to default it.
	Capacity(ctx context.Context) Resources
}

// LeaseBeat is how often the lender sends a line on a quiet lease.
var LeaseBeat = 15 * time.Second

// WorkerKind lends the compute of this machine to a paired peer: access lend.
// The control stream of a lease carries the approval, a heartbeat, and the
// order to drain; the data path (tunnel lanes) is the one of a worker that
// joined, which the borrower attaches once the lease is active.
type WorkerKind struct {
	Host WorkerHost
	Book *LeaseBook
}

// Kind implements ShareKind.
func (WorkerKind) Kind() Kind { return KindWorker }

// Validate implements ShareKind.
func (k WorkerKind) Validate(ctx context.Context, s *Share) error {
	if s.Access == "" {
		s.Access = AccessLend
	}
	if s.Access != AccessLend {
		return invalid("a worker is shared with access lend")
	}
	if s.Ref == "" {
		s.Ref = "this-machine"
	}
	p, err := ParseWorkerParams(s.Params)
	if err != nil {
		return err
	}
	if k.Host != nil {
		have := k.Host.Capacity(ctx)
		if p.Resources == (Resources{}) {
			p.Resources = have
		}
		if p.Resources.VRAMGB > have.VRAMGB && have.VRAMGB > 0 {
			return invalid("this machine has %d GB of GPU memory, not %d", have.VRAMGB, p.Resources.VRAMGB)
		}
		if p.Resources.CPUCores > have.CPUCores && have.CPUCores > 0 {
			return invalid("this machine has %d CPU cores, not %d", have.CPUCores, p.Resources.CPUCores)
		}
	}
	if p.Caps.MaxVRAMGB < 0 || p.Caps.MaxParallel < 0 {
		return invalid("caps cannot be negative")
	}
	s.Params, _ = json.Marshal(p)
	return nil
}

// Visible implements ShareKind.
func (k WorkerKind) Visible(context.Context, Share) bool { return k.Book != nil }

// Describe implements ShareKind.
func (k WorkerKind) Describe(_ context.Context, s Share) Description {
	p, _ := ParseWorkerParams(s.Params)
	return Description{
		Title:   s.Name,
		Summary: "Lends compute to a paired instance",
		Ops:     []OpSpec{{Name: "lend", Access: AccessLend}},
		Meta:    map[string]any{"resources": p.Resources, "caps": p.Caps},
	}
}

// Serve implements ShareKind: the control stream of one lease.
func (k WorkerKind) Serve(ctx context.Context, c *Call) error {
	p, _ := ParseWorkerParams(c.Share.Params)
	state := LeasePending
	if p.AutoApprove {
		state = LeaseActive
	}
	l := k.Book.open(c.Share.ID, c.Peer, p.Resources, p.Caps, state)
	defer k.Book.finish(l.ID)
	enc := json.NewEncoder(c.Conn)
	send := func(ev LeaseEvent) error { return enc.Encode(ev) }
	beat := time.NewTicker(LeaseBeat)
	defer beat.Stop()
	last := LeaseState("")
	for {
		cur, changed, ok := k.Book.snapshot(l.ID)
		if !ok {
			return ErrNotFound
		}
		if cur.State != last {
			last = cur.State
			if err := send(LeaseEvent{State: cur.State, Lease: &cur}); err != nil {
				return err
			}
			if cur.State == LeaseDenied || cur.State == LeaseDraining {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			// The share, the peer or the audience lost its right: tell the
			// borrower to drain, if the stream still takes it.
			_ = send(LeaseEvent{State: LeaseDraining})
			return ctx.Err()
		case <-changed:
		case now := <-beat.C:
			if err := send(LeaseEvent{State: cur.State, Beat: now.UTC()}); err != nil {
				return err
			}
		}
	}
}

// Revoke implements ShareKind: every lease of the share drains.
func (k WorkerKind) Revoke(_ context.Context, s Share) {
	if k.Book != nil {
		k.Book.revokeShare(s.ID)
	}
}

// LeaseSink is the borrower's side: what happens to the node of a lent
// worker. Register is called when the lender approves; Beat on each line of
// the lender; Drain when the lease ends, however it ends.
type LeaseSink interface {
	Register(ctx context.Context, peer, share string, l Lease) error
	Beat(ctx context.Context, peer, share string)
	Drain(ctx context.Context, peer, share, reason string)
}

// Borrow opens a lease on a worker share of a peer and follows its control
// stream until it ends. It returns when the stream ends or ctx is done; the
// sink has been told to drain by then.
func (c *Client) Borrow(ctx context.Context, peer, share string, sink LeaseSink, onState func(LeaseState)) error {
	conn, _, err := c.Open(ctx, peer, KindWorker, share, "lend", nil, false)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	r := bufio.NewReader(conn)
	registered := false
	reason := "the stream ended"
	defer func() {
		if registered {
			sink.Drain(context.WithoutCancel(ctx), peer, share, reason)
		}
	}()
	for {
		line, err := readLine(r, maxRequest)
		if err != nil {
			if ctx.Err() != nil {
				reason = "stopped here"
				return ctx.Err()
			}
			return err
		}
		var ev LeaseEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return fmt.Errorf("p2psharing: bad lease line: %w", err)
		}
		if onState != nil {
			onState(ev.State)
		}
		switch ev.State {
		case LeaseActive:
			if !registered && ev.Lease != nil {
				if err := sink.Register(ctx, peer, share, *ev.Lease); err != nil {
					reason = "could not register the node"
					return err
				}
				registered = true
			} else if registered {
				sink.Beat(ctx, peer, share)
			}
		case LeaseDenied:
			reason = "the lender refused"
			return errors.New("p2psharing: the lender refused the lease")
		case LeaseDraining:
			reason = "the lender ended the lease"
			return nil
		}
	}
}
