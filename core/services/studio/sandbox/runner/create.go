package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Making a sandbox copies the user's files, which can take longer than a call
// may wait. So a creation is not part of the call that starts it: it runs on
// its own, under CreateBudget, and the calls of the chat wait for it. A call
// that runs out of time leaves it running, and a later call takes the result.
// An entry has at most one creation, so a chat never makes two sandboxes at a
// time. Only a creation that succeeded is ever used: a backend removes the
// folder of one that failed, and at start it removes what an earlier process
// left.

var (
	errCreateBudget = errors.New("runner: the making of the sandbox ran out of time")
	errDropped      = errors.New("runner: the sandbox is not wanted any more")
)

// creation is one sandbox that is being made.
type creation struct {
	start  time.Time
	actor  workspace.Actor
	mounts []workspace.Mount
	// choice is the profile it is made with, zero without profiles.
	choice Choice
	trk    *tracker
	cancel context.CancelCauseFunc
	// done is closed when the backend has returned, dropped when nobody wants
	// the result.
	done, dropped chan struct{}

	mu        sync.Mutex // guards the fields below
	isDropped bool
	sb        sandbox.Sandbox // made and not taken yet
	err       error
	took      time.Duration
}

func (p *creation) finished() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *creation) failed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.finished() && p.err != nil
}

// preparing says whether a sandbox is being made for the entry, or was made
// and not taken yet. The entry's lock is held.
func (e *entry) preparing() bool { return e.pending != nil && !e.pending.failed() }

// startCreation starts to make the sandbox of spec. It keeps the values of
// ctx, such as the operation the store calls are made for, but not its end.
// The entry's lock is held.
func (m *Manager) startCreation(ctx context.Context, e *entry, b sandbox.Backend, spec sandbox.Spec, ch *Choice) (*creation, error) {
	p := &creation{
		start: time.Now(), actor: spec.Actor, mounts: spec.View.Mounts,
		trk:  &tracker{Store: m.o.Store},
		done: make(chan struct{}), dropped: make(chan struct{}),
	}
	if ch != nil {
		p.choice = *ch
		p.choice.Release = nil
	}
	spec.Store = p.trk
	// The progress function belongs to the call, which may return first.
	base, cancel := context.WithCancelCause(WithProgress(context.WithoutCancel(ctx), nil))
	p.cancel = cancel
	m.mu.Lock()
	if m.entries[ekey(e.user, e.conv, e.ro)] != e {
		// The manager closed, or the entry was given up, while the call got
		// here: nothing would ever stop this creation.
		m.mu.Unlock()
		cancel(errDropped)
		return nil, ErrBusy
	}
	m.creating[p] = struct{}{}
	m.mu.Unlock()
	go m.runCreation(base, e, p, b, spec)
	return p, nil
}

func (m *Manager) runCreation(base context.Context, e *entry, p *creation, b sandbox.Backend, spec sandbox.Spec) {
	ctx, cancel := context.WithTimeoutCause(base, m.o.CreateBudget, errCreateBudget)
	defer cancel()
	defer p.cancel(context.Canceled)
	var sb sandbox.Sandbox
	var err error
	func() {
		// No request handler is below this goroutine to recover a panic.
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("the sandbox backend panicked: %v", r)
			}
		}()
		sb, err = b.Create(ctx, spec)
	}()
	if err != nil && errors.Is(context.Cause(ctx), errCreateBudget) {
		err = fmt.Errorf("it did not finish within %s: %w", roundFor(m.o.CreateBudget), err)
	}
	took := time.Since(p.start)
	p.mu.Lock()
	dropped := p.isDropped
	if !dropped {
		p.sb, p.err, p.took = sb, err, took
	}
	p.mu.Unlock()
	switch {
	case dropped && err == nil:
		destroySandbox(context.Background(), sb)
	case dropped:
	case err != nil:
		xlog.Warn("sandbox: could not make a sandbox", "user", e.user, "conversation", e.conv, "duration", took.Round(time.Millisecond), "error", err)
	default:
		xlog.Debug("sandbox: a sandbox is ready", "user", e.user, "conversation", e.conv, "duration", took.Round(time.Millisecond))
	}
	m.mu.Lock()
	if dropped || err != nil {
		delete(m.creating, p) // nothing is left to stop
	}
	if !dropped {
		e.lastUse = m.o.Now() // the idle time starts when there is something to idle
	}
	m.mu.Unlock()
	close(p.done)
}

func destroySandbox(ctx context.Context, sb sandbox.Sandbox) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := sb.Destroy(dctx); err != nil {
		xlog.Warn("sandbox: destroy failed", "error", err)
	}
}

// dropCreation stops a creation and removes what it made. It waits until the
// backend has returned or ctx ends; a backend that returns later has its
// sandbox destroyed then.
func (m *Manager) dropCreation(ctx context.Context, p *creation) {
	p.mu.Lock()
	if !p.isDropped {
		p.isDropped = true
		close(p.dropped)
	}
	sb := p.sb
	p.sb = nil
	p.mu.Unlock()
	p.cancel(errDropped)
	if sb != nil {
		destroySandbox(ctx, sb)
	}
	select {
	case <-p.done:
		m.mu.Lock()
		delete(m.creating, p)
		m.mu.Unlock()
	case <-ctx.Done():
	}
}

// adopt makes the sandbox of a finished creation the one of the entry. It is
// false when there is none to take. The entry's lock is held.
func (m *Manager) adopt(e *entry, p *creation) bool {
	p.mu.Lock()
	sb := p.sb
	p.sb = nil
	p.mu.Unlock()
	if sb == nil {
		return false
	}
	e.pending = nil
	e.sb, e.trk, e.hasBuilt, e.mounts, e.actor = sb, p.trk, true, slices.Clone(p.mounts), p.actor
	m.mu.Lock() // the pages read these while a call holds the entry
	e.profile, e.image = p.choice.ID, p.choice.Image
	delete(m.creating, p)
	m.mu.Unlock()
	return true
}

// create waits, within the budget of the call, for the sandbox of the entry,
// and starts to make it when nothing does yet. The entry's lock is held.
func (m *Manager) create(ctx context.Context, e *entry, pp *prep, b sandbox.Backend, spec sandbox.Spec, ch *Choice) error {
	for {
		p := e.pending
		joined := p != nil // an earlier call started it
		name := stagePreparing
		if !joined {
			var err error
			if p, err = m.startCreation(ctx, e, b, spec, ch); err != nil {
				return err
			}
			e.pending, name = p, stageStarting
		}
		pp.enter(stageStarting)
		err := m.stage(ctx, "create", name, []any{"user", e.user, "conversation", e.conv}, func() error {
			select {
			case <-p.done:
			case <-p.dropped:
				return ErrBusy
			case <-ctx.Done():
				return ctx.Err()
			}
			return ctx.Err()
		})
		switch {
		case errors.Is(context.Cause(ctx), errPrepareBudget):
			return &PrepareError{Stage: stageStarting, Elapsed: time.Since(p.start), Limit: pp.budget, Preparing: true}
		case ctx.Err() != nil:
			return ctx.Err() // the user stopped the call; the creation goes on
		case err != nil:
			e.pending = nil
			return err
		}
		p.mu.Lock()
		err, took := p.err, p.took
		p.mu.Unlock()
		if err == nil {
			if !m.adopt(e, p) {
				e.pending = nil
				return ErrBusy
			}
			if !joined {
				return nil
			}
			// The files may have changed since it read them.
			return m.freshen(ctx, e, pp, spec.Actor, spec.View)
		}
		m.destroy(ctx, e)
		if joined && errors.Is(err, sandbox.ErrCallEnded) {
			// The call that started it ended before the files were asked
			// for. This call can ask for them.
			continue
		}
		switch {
		case p.choice.FailText != "":
			return hidden(ctx, &p.choice, err)
		case errors.Is(err, ErrNoSandbox):
			return err
		case joined:
			return &PrepareError{Stage: stageStarting, Elapsed: took, Cause: err}
		}
		return pp.fail(ctx, err)
	}
}
