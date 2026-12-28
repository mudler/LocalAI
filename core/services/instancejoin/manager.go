package instancejoin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/cli/workerregistry"
	"github.com/mudler/LocalAI/core/services/worker"
	"github.com/mudler/xlog"
)

// State is the state of the join of this instance.
type State string

const (
	// StateNone: this instance joined no other instance.
	StateNone State = "none"
	// StateConnecting: the worker registers with the other instance.
	StateConnecting State = "connecting"
	// StateWaitingApproval: the other instance holds this node until one of
	// its admins approves it.
	StateWaitingApproval State = "waiting_approval"
	// StateConnected: the tunnel to the other instance is up.
	StateConnected State = "connected"
	// StateReconnecting: the tunnel is down and the worker tries again.
	StateReconnecting State = "reconnecting"
	// StatePaused: the admin paused the offer; the join is kept.
	StatePaused State = "paused"
	// StateStopping: the worker drains and stops.
	StateStopping State = "stopping"
	// StateEnded: the other instance refused this node or asked it to stop.
	// The join is kept so that the admin sees why; Leave clears it.
	StateEnded State = "ended"
	// StateLeft: the admin left the other instance.
	StateLeft State = "left"
)

// Status is the join as the UI shows it. It never holds the token.
type Status struct {
	State     State      `json:"state"`
	URL       string     `json:"url,omitempty"`
	Instance  string     `json:"instance,omitempty"`
	Name      string     `json:"name,omitempty"`
	NodeName  string     `json:"node_name,omitempty"`
	Offer     *Offer     `json:"offer,omitempty"`
	JoinedAt  *time.Time `json:"joined_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	Since     time.Time  `json:"since"`
}

// Errors of the checks of a link. The HTTP layer maps them to statuses.
var (
	// ErrExpired: the link is past its expiry.
	ErrExpired = errors.New("the share link has expired: make a new one on the other instance")
	// ErrLoop: the link leads to this instance, or to an instance that is a
	// worker of this one.
	ErrLoop = errors.New("loop")
	// ErrAlreadyJoined: this instance joined another one already.
	ErrAlreadyJoined = errors.New("this instance already joined another instance: leave it first")
	// ErrNotJoined: there is no join to change or leave.
	ErrNotJoined = errors.New("this instance joined no other instance")
)

// ServeFunc runs a worker until ctx ends. worker.Serve is the one in use.
type ServeFunc func(ctx context.Context, cfg *worker.Config, opts worker.ServeOptions) error

// Options of a Manager.
type Options struct {
	// DataPath is the data path of this instance. The join lives under it.
	DataPath string
	// Self is the ID of this instance (Identity).
	Self string
	// Base is what the worker takes from this instance: the backends
	// directory, the galleries and the backend flags. The manager sets the
	// rest.
	Base worker.EmbeddedSettings
	// IsWorker reports whether the instance with that ID is a worker of this
	// instance. Nil when this instance takes no workers.
	IsWorker func(ctx context.Context, instance string) bool
	// Serve runs the worker. Nil is worker.Serve.
	Serve ServeFunc
	// RetryMin and RetryMax bound the wait between two runs of a worker that
	// stopped on an error. Zero is 5 s and 1 min.
	RetryMin, RetryMax time.Duration
}

// Manager holds the join of this instance to another one: at most one at a
// time, run by a goroutine group of the process.
type Manager struct {
	opts  Options
	store store

	mu      sync.Mutex
	rec     *record
	status  Status
	root    context.Context
	run     *run
	runSeq  int
	closing bool
}

// run is one goroutine that holds the worker for a join, with its retries.
type run struct {
	id     int
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns a manager. Start loads the join that was kept.
func New(opts Options) *Manager {
	if opts.Serve == nil {
		opts.Serve = worker.Serve
	}
	if opts.RetryMin <= 0 {
		opts.RetryMin = 5 * time.Second
	}
	if opts.RetryMax <= 0 {
		opts.RetryMax = time.Minute
	}
	return &Manager{
		opts:   opts,
		store:  store{dir: filepath.Join(opts.DataPath, joinDir)},
		status: Status{State: StateNone, Since: time.Now()},
	}
}

// Start loads the join that was kept and connects again, unless the admin
// paused it or it ended. The worker runs until ctx ends or Close.
func (m *Manager) Start(ctx context.Context) error {
	rec, err := m.store.load()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.root = ctx
	if err != nil {
		m.setStatusLocked(StateNone, err.Error())
		return err
	}
	if rec == nil {
		return nil
	}
	m.rec = rec
	switch {
	case rec.Ended != "":
		m.setStatusLocked(StateEnded, rec.Ended)
	case !rec.Offer.Enabled:
		m.setStatusLocked(StatePaused, "")
	default:
		xlog.Info("Joining again the instance that this instance joined before", "instance", rec.Instance, "url", rec.URL)
		m.startLocked()
	}
	return nil
}

// Close stops the worker, which drains this node on the other instance, and
// keeps the join for the next start.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true
	r := m.run
	m.mu.Unlock()
	stopRun(r)
}

// Status returns the state of the join.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.status
	if s.Offer != nil {
		o := *s.Offer
		s.Offer = &o
	}
	return s
}

// HostInstance returns the ID of the instance that this one joined, or empty.
// A join that ended still counts: the other instance holds the node.
func (m *Manager) HostInstance() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rec == nil {
		return ""
	}
	return m.rec.Instance
}

// RefuseWorker is the check of an instance that takes workers: it refuses a
// worker that is this instance, or the instance that this one joined. The
// two would serve each other's models in a loop.
func (m *Manager) RefuseWorker(instance string) error {
	if m == nil || instance == "" {
		return nil
	}
	if instance == m.opts.Self {
		return fmt.Errorf("%w: the worker is this instance itself", ErrLoop)
	}
	if instance == m.HostInstance() {
		return fmt.Errorf("%w: this instance is a worker of the instance that asks to join it", ErrLoop)
	}
	return nil
}

// Check parses a link and runs the checks of a join: the expiry and the loop.
func (m *Manager) Check(ctx context.Context, raw string) (Link, error) {
	l, err := ParseLink(raw)
	if err != nil {
		return Link{}, err
	}
	if l.Expired(time.Now()) {
		return l, ErrExpired
	}
	if l.Instance == m.opts.Self {
		return l, fmt.Errorf("%w: the link leads to this instance itself", ErrLoop)
	}
	if m.opts.IsWorker != nil && m.opts.IsWorker(ctx, l.Instance) {
		return l, fmt.Errorf("%w: the instance of the link is a worker of this instance", ErrLoop)
	}
	return l, nil
}

// Join redeems a link: it keeps the join and starts the worker. The offer is
// the one the admin chose; with Enabled off the join is kept paused, and the
// token is spent at the first start.
func (m *Manager) Join(ctx context.Context, raw, nodeName string, offer Offer) (Status, error) {
	if err := offer.Validate(); err != nil {
		return Status{}, err
	}
	l, err := m.Check(ctx, raw)
	if err != nil {
		return Status{}, err
	}
	if nodeName == "" {
		nodeName = defaultNodeName()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rec != nil {
		return Status{}, ErrAlreadyJoined
	}
	if m.root == nil {
		return Status{}, errors.New("the join service is not started")
	}
	// A former join can leave the files of its worker: a new join starts
	// clean, so the worker does not present the credential of another node.
	if err := m.store.clear(); err != nil {
		return Status{}, fmt.Errorf("clearing the former join: %w", err)
	}
	rec := &record{
		URL: l.URL, Instance: l.Instance, Name: l.Name, NodeName: nodeName,
		Offer: offer, JoinedAt: time.Now().UTC(), Token: l.Token,
	}
	if err := m.store.save(rec); err != nil {
		return Status{}, err
	}
	m.rec = rec
	xlog.Info("Joining another instance as a worker", "instance", l.Instance, "url", l.URL, "node", nodeName)
	if offer.Enabled {
		m.startLocked()
	} else {
		m.setStatusLocked(StatePaused, "")
	}
	return m.statusCopyLocked(), nil
}

// SetOffer changes the offer. A worker that runs starts again with the new
// limits; a pause stops it, and the other instance drains the node.
func (m *Manager) SetOffer(offer Offer) (Status, error) {
	if err := offer.Validate(); err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	if m.rec == nil {
		m.mu.Unlock()
		return Status{}, ErrNotJoined
	}
	rec := *m.rec
	rec.Offer = offer
	if err := m.store.save(&rec); err != nil {
		m.mu.Unlock()
		return Status{}, err
	}
	m.rec = &rec
	r := m.run
	m.run = nil
	ended := rec.Ended != ""
	m.mu.Unlock()

	stopRun(r)

	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case ended:
		m.setStatusLocked(StateEnded, rec.Ended)
	case offer.Enabled && !m.closing:
		m.startLocked()
	default:
		m.setStatusLocked(StatePaused, "")
	}
	return m.statusCopyLocked(), nil
}

// Leave stops the worker, which drains this node and deregisters it on the
// other instance, then removes the join and the files of the worker.
func (m *Manager) Leave() (Status, error) {
	m.mu.Lock()
	if m.rec == nil {
		m.mu.Unlock()
		return Status{}, ErrNotJoined
	}
	r := m.run
	m.run = nil
	m.setStatusLocked(StateStopping, "")
	m.mu.Unlock()

	stopRun(r)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.store.clear(); err != nil {
		m.setStatusLocked(StateEnded, err.Error())
		return m.statusCopyLocked(), err
	}
	xlog.Info("Left the instance that this instance joined", "instance", m.rec.Instance)
	m.rec = nil
	m.status = Status{State: StateLeft, Since: time.Now()}
	return m.statusCopyLocked(), nil
}

func stopRun(r *run) {
	if r == nil {
		return
	}
	r.cancel()
	<-r.done
}

// startLocked starts the goroutine of the worker. The caller holds mu, and no
// run is active.
func (m *Manager) startLocked() {
	if m.closing || m.root == nil {
		return
	}
	ctx, cancel := context.WithCancel(m.root)
	m.runSeq++
	r := &run{id: m.runSeq, cancel: cancel, done: make(chan struct{})}
	m.run = r
	m.setStatusLocked(StateConnecting, "")
	go func() {
		defer close(r.done)
		m.loop(ctx, r.id)
	}()
}

// loop runs the worker until ctx ends, and runs it again after an error that
// may go away. It ends the join on a final answer of the other instance.
func (m *Manager) loop(ctx context.Context, id int) {
	wait := m.opts.RetryMin
	for {
		cfg, err := m.workerConfig()
		if err == nil {
			// The status callback can run on a goroutine of the worker that
			// outlives Serve for a moment.
			var connected atomic.Bool
			err = m.opts.Serve(ctx, cfg, worker.ServeOptions{Status: func(p worker.Phase, perr error) {
				if p == worker.PhaseConnected {
					connected.Store(true)
				}
				m.onPhase(id, p, perr)
			}})
			if connected.Load() {
				wait = m.opts.RetryMin
			}
		}
		if ctx.Err() != nil {
			return
		}
		var refused *workerregistry.RegistrationRefused
		switch {
		case errors.As(err, &refused) && refused.Permanent():
			m.end(id, "the other instance refused this machine: "+refusalText(refused))
			return
		case errors.Is(err, worker.ErrStoppedByFrontend):
			m.end(id, err.Error())
			return
		}
		msg := "the worker stopped"
		if err != nil {
			msg = err.Error()
		}
		xlog.Warn("The worker of the join stopped; it starts again", "error", msg, "retry_in", wait)
		m.mu.Lock()
		if m.run != nil && m.run.id == id {
			m.setStatusLocked(StateReconnecting, msg)
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, m.opts.RetryMax)
	}
}

func refusalText(r *workerregistry.RegistrationRefused) string {
	if r.Message != "" {
		return r.Message
	}
	return "status " + strconv.Itoa(r.Status)
}

// workerConfig builds the configuration of the worker from the join.
func (m *Manager) workerConfig() (*worker.Config, error) {
	m.mu.Lock()
	if m.rec == nil {
		m.mu.Unlock()
		return nil, ErrNotJoined
	}
	rec := *m.rec
	m.mu.Unlock()
	s := m.opts.Base
	s.FrontendURL = rec.URL
	s.JoinToken = rec.Token
	s.NodeName = rec.NodeName
	s.Root = m.store.dir
	s.Labels = LabelInstance + "=" + m.opts.Self
	s.MaxActiveBackends = rec.Offer.MaxLoads
	if rec.Offer.MemoryPercent > 0 {
		s.VRAMBudget = strconv.Itoa(rec.Offer.MemoryPercent) + "%"
	}
	return worker.NewEmbeddedConfig(s)
}

// onPhase records a phase of the worker of run id.
func (m *Manager) onPhase(id int, p worker.Phase, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run == nil || m.run.id != id {
		return
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	switch p {
	case worker.PhaseRegistering:
		m.setStatusLocked(StateConnecting, msg)
		return
	case worker.PhaseWaitingApproval:
		m.setStatusLocked(StateWaitingApproval, msg)
	case worker.PhaseConnected:
		m.setStatusLocked(StateConnected, "")
	case worker.PhaseReconnecting:
		m.setStatusLocked(StateReconnecting, msg)
	case worker.PhaseStopping:
		m.setStatusLocked(StateStopping, msg)
	}
	// Past the registration the token is spent: the worker holds its own
	// credential now, and the token is not kept.
	if m.rec != nil && m.rec.Token != "" {
		rec := *m.rec
		rec.Token = ""
		if err := m.store.save(&rec); err != nil {
			xlog.Warn("Could not drop the spent join token from the join", "error", err)
			return
		}
		m.rec = &rec
	}
}

// end records that the other instance ended the join of run id.
func (m *Manager) end(id int, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run == nil || m.run.id != id || m.rec == nil {
		return
	}
	xlog.Warn("The join of this instance ended", "instance", m.rec.Instance, "reason", reason)
	rec := *m.rec
	rec.Ended, rec.Token = reason, ""
	if err := m.store.save(&rec); err != nil {
		xlog.Warn("Could not record the end of the join", "error", err)
	}
	m.rec = &rec
	m.run = nil
	m.setStatusLocked(StateEnded, reason)
}

func (m *Manager) setStatusLocked(state State, lastError string) {
	s := Status{State: state, LastError: lastError, Since: m.status.Since}
	if state != m.status.State {
		s.Since = time.Now()
	}
	if lastError == "" && state != StateConnected && state == m.status.State {
		s.LastError = m.status.LastError
	}
	if m.rec != nil {
		o := m.rec.Offer
		joined := m.rec.JoinedAt
		s.URL, s.Instance, s.Name, s.NodeName = m.rec.URL, m.rec.Instance, m.rec.Name, m.rec.NodeName
		s.Offer, s.JoinedAt = &o, &joined
	}
	m.status = s
}

func (m *Manager) statusCopyLocked() Status {
	s := m.status
	if s.Offer != nil {
		o := *s.Offer
		s.Offer = &o
	}
	return s
}

func defaultNodeName() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "localai"
}
