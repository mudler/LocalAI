package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/bgjob"
	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// The defaults of the limits.
const (
	DefaultPerUser   = 4
	DefaultTotal     = 16
	DefaultIdleAfter = 10 * time.Minute
	DefaultMaxAge    = 24 * time.Hour
)

// ErrBusy says the runner holds as many sandboxes as it may.
var ErrBusy = errors.New("as many sandboxes run as may; try again later")

// ErrBusyTotal says the server as a whole holds as many sandboxes as it may,
// all of them in use. It is an ErrBusy, so a caller that does not tell the
// two apart still handles it; the text differs because the user's own
// sandboxes are not the cause.
var ErrBusyTotal error = busyTotal{}

type busyTotal struct{}

func (busyTotal) Error() string {
	return "this server runs as many sandboxes as it may; try again later"
}
func (busyTotal) Is(target error) bool { return target == ErrBusy }

// Store is the workspace of the sandboxes: the store itself in the server,
// or the host operations in the add-on (workspace.materialize,
// workspace.commit, workspace.changes). A sandbox reads the files with
// Materialize, commits with CommitUpper and asks ChangesSince whether somebody
// else changed them.
type Store = workspace.Store

// HomeMounts are the mounts the add-on asks for: the user's files, writable,
// under home. The host decides what they reach for the call's chat.
func HomeMounts(context.Context, workspace.Actor) ([]workspace.MountRequest, error) {
	return []workspace.MountRequest{{Path: "/", At: "home", Mode: workspace.ModeWrite}}, nil
}

// Options configures a Manager.
type Options struct {
	// Backend returns the backend to use now. It may change between calls (the
	// administrator can switch it). ErrNoSandbox means there is none.
	Backend func() (sandbox.Backend, error)
	Store   Store
	// Actor returns the actor a sandbox of a user and a conversation reads and
	// commits as: in the server, the actor of the chat's resolved access
	// (fenced for a chat whose agent has a folder). It is asked at every call,
	// so a changed access applies from the next call. Required.
	Actor func(ctx context.Context, user, conversation string) (workspace.Actor, error)
	// View returns the view a sandbox of a is made with: in the server, the
	// view of the chat's resolved access. Its actor must be a. It is asked at
	// every call too: a sandbox whose actor or mounts changed is made again.
	// Required.
	View func(ctx context.Context, a workspace.Actor) (workspace.View, error)
	// Tools returns the tools a sandbox runs. Nil: bash with its defaults.
	Tools func(acquire Acquire) []Tool
	// Prepare, when set, gives a call the context its store needs (the add-on
	// names the host operation of the call).
	Prepare func(ctx context.Context, r Request) context.Context
	// Title starts the title of the change set of a call, before the tool
	// name. Empty: "Sandbox: ".
	Title string
	// StateDir is the folder the backend keeps its sandboxes in. Whatever an
	// earlier run left in it is removed at start.
	StateDir string
	// KeepStateDir leaves StateDir as it is at start. Set it when the backends
	// keep their own folders in it: they stop the sandboxes an earlier process
	// left before they remove the folders, and emptying the folder first
	// would drop what they need to find those sandboxes.
	KeepStateDir bool
	// Ports returns the port handlers of the sandbox of a user and a
	// conversation, given at Create and again at Resume (which needs a
	// handler for every port the sandbox was made with, so the set must not
	// change). Nil: no network.
	Ports func(user, conv string) map[int]sandbox.PortHandler
	// Begin marks the call in progress of a sandbox, for the port handlers:
	// a connection the guest opens while no call runs belongs to nobody. It
	// is called with the entry locked, before the tool runs, and end after
	// the checkpoint; end may be called more than once. Nil: nothing is
	// marked.
	Begin func(ctx context.Context, user, conv, operation string) (end func())
	// Profile, when set, chooses the environment of a call: the image and the
	// limits of its sandbox. It is asked at every call, and may wait while an
	// image is prepared. A sandbox whose profile differs from the answer is
	// made again, so a switch restarts the guest (the files stay, processes
	// and packages are lost). It must fall back by itself when a profile
	// cannot be had; an error fails the call.
	Profile func(ctx context.Context, r Request) (Choice, error)
	// MissingTool, when set, returns a line that goes after the output of a
	// call whose command was not found (exit code 127), given the profile the
	// sandbox runs.
	MissingTool       func(profile string) string
	PerUser, Total    int
	IdleAfter, MaxAge time.Duration
	Now               func() time.Time
	// PrepareBudget bounds the wait before a command starts, once the lock
	// of the sandbox is held: the check for changed files, and making, waking
	// or refreshing the sandbox. The wait for the lock (LockBudget) comes
	// before it and is not part of it, so the whole wait is at most the two
	// together. Past it the call fails with a PrepareError instead of waiting
	// on. Zero: DefaultPrepareBudget.
	PrepareBudget time.Duration
	// PrepareLimit, when set, is asked at every call for the budget in effect,
	// so that a changed setting applies without a restart. Zero or less:
	// PrepareBudget.
	PrepareLimit func() time.Duration
	// LockBudget bounds the wait for the previous call of the same chat to
	// end. Zero: DefaultLockBudget.
	LockBudget time.Duration
	// CheckBudget bounds the check for files changed elsewhere; a check that
	// takes longer counts as "nothing changed". Zero: DefaultCheckBudget.
	CheckBudget time.Duration
	// RefreshBudget bounds the sync of the changed paths in a refresh of a
	// sandbox that runs. When it is spent the command runs on the files the
	// sandbox has, with OutOfDateNote after its output, and RefreshBackoff
	// passes before the next try. Zero: DefaultRefreshBudget.
	RefreshBudget time.Duration
	// CheckBackoff is the time after a check that failed or ran out of time
	// during which the next calls do not check, and say so. Zero:
	// DefaultCheckWait.
	CheckBackoff time.Duration
	// FullRefreshBudget bounds a refresh that has to read the whole view, as
	// when the host cannot list what changed or too much changed. Zero:
	// DefaultFullRefreshBudget.
	FullRefreshBudget time.Duration
	// RefreshBackoff is the time between a refresh that ran out of budget and the
	// next one. Zero: DefaultRefreshWait.
	RefreshBackoff time.Duration
	// CreateBudget bounds the making of a sandbox. The call that starts one
	// waits for it within PrepareBudget; the creation goes on without it.
	// Zero: DefaultCreateBudget.
	CreateBudget time.Duration
}

// Request is one tool call of one user in one conversation.
type Request struct {
	User, Conversation, Operation, Tool string
	Args                                json.RawMessage
	// Call is what the host asked for this call (sandbox.CallOptions).
	Call sandbox.CallOptions
}

// Choice is the environment a call runs in (see Options.Profile). Notice is a
// line put before the output of the call, for example that another profile
// ran in place of the one asked for.
type Choice struct {
	ID, Image    string
	CPUs         int
	Memory, Disk int64
	Notice       string
	// Release, when set, is called when the manager is done making the call's
	// sandbox: by then ImagesInUse counts the image, or nothing runs it.
	Release func()
	// FailText, when set, is all the caller reads when the sandbox cannot be
	// made: the real error is only logged. Set it when that error can name
	// something that a model or a person must not read, such as an image.
	FailText string
}

// Manager runs the tool calls in their sandboxes.
type Manager struct {
	o Options

	mu      sync.Mutex
	entries map[string]*entry
	// creating are the creations that run, or whose sandbox no call has
	// taken yet. It holds those of entries that are gone, too.
	creating map[*creation]struct{}
}

type entry struct {
	mu   sync.Mutex // one call at a time; guards sb, snap, gone
	user string
	conv string
	// ro marks the sandbox of read-only calls: its view has every folder
	// read-only, so what a call writes is refused at the checkpoint.
	ro       bool
	created  time.Time
	lastUse  time.Time // guarded by Manager.mu
	sb       sandbox.Sandbox
	snap     *sandbox.SnapshotRef
	trk      *tracker
	gone     bool
	hasBuilt bool
	// pending is the sandbox that is being made. While it is set, sb and snap
	// are nil. Guarded by the entry lock.
	pending *creation
	// suspendFails counts the failed suspends since the last call, and
	// suspendAfter is the earliest time the sweep tries again. Both are
	// guarded by mu.
	suspendFails int
	suspendAfter time.Time
	// mounts are the folders of the sandbox's view, to name a path of a
	// commit as the guest sees it. A resumed sandbox has the view it was
	// made with.
	mounts []workspace.Mount
	// actor is the actor the sandbox was made with. A call whose resolved
	// actor or view differs makes the sandbox again.
	actor workspace.Actor
	// profile and image are what the sandbox was made with. notice is the
	// line of the current call (guarded by the entry lock).
	profile, image, notice string
	// jobs are the background jobs that run in the sandbox (see StartJob),
	// guarded by Manager.mu. An entry with a job is not evicted, suspended,
	// refreshed or expired.
	jobs map[*liveJob]struct{}
	// noRefreshUntil is the time before which a stale sandbox is not
	// refreshed again, after a refresh ran out of budget. Guarded by the lock.
	noRefreshUntil time.Time
	// noCheckUntil is the time before which the check for changed files is
	// not made, after one that failed or ran out of time.
	noCheckUntil time.Time
	// top and tail are notes of the current call that jobs caused: the
	// sandbox was made again, or it is not up to date. Guarded by the entry
	// lock.
	top, tail string
	// late tells of paths that a suspend or a refresh could not save as
	// written. No call reads their result, so the next one that returns output
	// says it. Guarded by the entry lock.
	late string
}

// New returns a manager. It removes what an earlier run left in StateDir.
func New(o Options) (*Manager, error) {
	if o.Backend == nil || o.Store == nil {
		return nil, errors.New("runner: a backend and a store are required")
	}
	// There is no default actor or view: a sandbox made with an actor that
	// is not the chat's would reach more than the chat may.
	if o.Actor == nil || o.View == nil {
		return nil, errors.New("runner: the actor and the view of a chat are required")
	}
	if o.PerUser <= 0 {
		o.PerUser = DefaultPerUser
	}
	if o.Total <= 0 {
		o.Total = DefaultTotal
	}
	if o.IdleAfter <= 0 {
		o.IdleAfter = DefaultIdleAfter
	}
	if o.MaxAge <= 0 {
		o.MaxAge = DefaultMaxAge
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	for _, d := range []struct {
		v *time.Duration
		d time.Duration
	}{{&o.PrepareBudget, DefaultPrepareBudget}, {&o.LockBudget, DefaultLockBudget}, {&o.CheckBudget, DefaultCheckBudget}, {&o.RefreshBudget, DefaultRefreshBudget}, {&o.FullRefreshBudget, DefaultFullRefreshBudget}, {&o.RefreshBackoff, DefaultRefreshWait}, {&o.CheckBackoff, DefaultCheckWait}, {&o.CreateBudget, DefaultCreateBudget}} {
		if *d.v <= 0 {
			*d.v = d.d
		}
	}
	if o.Title == "" {
		o.Title = "Sandbox: "
	}
	if o.Tools == nil {
		o.Tools = func(acquire Acquire) []Tool { return []Tool{Bash(acquire, BashOptions{})} }
	}
	if o.StateDir != "" && !o.KeepStateDir {
		if err := clearDir(o.StateDir); err != nil {
			return nil, err
		}
	}
	return &Manager{o: o, entries: map[string]*entry{}, creating: map[*creation]struct{}{}}, nil
}

// clearDir removes the content of dir and keeps dir. It refuses a path that is
// not absolute or is the root.
func clearDir(dir string) error {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || dir == string(filepath.Separator) || dir == filepath.Dir(dir) {
		return fmt.Errorf("runner: %q is not a folder the runner may empty", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range list {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func key(user, conv string) string { return ekey(user, conv, false) }

// ekey is the key of an entry. A read-only call runs in a sandbox of its own,
// so that nothing a check writes reaches the sandbox that commits.
func ekey(user, conv string, ro bool) string {
	if ro {
		return user + "\x00" + conv + "\x00ro"
	}
	return user + "\x00" + conv
}

// Count is the number of sandboxes of a user, or of everybody when user is "".
func (m *Manager) Count(user string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.entries {
		if user == "" || e.user == user {
			n++
		}
	}
	return n
}

// Running is the number of sandboxes that are awake.
func (m *Manager) Running() int {
	m.mu.Lock()
	list := make([]*entry, 0, len(m.entries))
	for _, e := range m.entries {
		list = append(list, e)
	}
	m.mu.Unlock()
	n := 0
	for _, e := range list {
		if e.mu.TryLock() {
			if e.sb != nil || e.preparing() {
				n++
			}
			e.mu.Unlock()
		} else {
			n++ // busy means running
		}
	}
	return n
}

// find returns the entry of a pair, making it when it is new. A new entry past
// the limits asks the oldest sandbox of the user to give way; past the total
// limit it is refused.
func (m *Manager) find(user, conv string, ro bool) (*entry, error) {
	var victims []*entry
	m.mu.Lock()
	if e, ok := m.entries[ekey(user, conv, ro)]; ok {
		e.lastUse = m.o.Now()
		m.mu.Unlock()
		return e, nil
	}
	if len(m.entries) >= m.o.Total {
		// Sandboxes that sleep for up to a day must not shut out a user who has
		// none: the oldest sleeper of anybody gives way. A running or busy one
		// is never touched.
		all := make([]*entry, 0, len(m.entries))
		for _, c := range m.entries {
			all = append(all, c)
		}
		sort.Slice(all, func(i, j int) bool { return all[i].lastUse.Before(all[j].lastUse) })
		for _, c := range all {
			if !c.mu.TryLock() {
				continue
			}
			if c.sb != nil || c.preparing() || len(c.jobs) > 0 {
				c.mu.Unlock()
				continue
			}
			victims = append(victims, c)
			delete(m.entries, ekey(c.user, c.conv, c.ro))
			break
		}
		if len(victims) == 0 {
			m.mu.Unlock()
			return nil, ErrBusyTotal
		}
	}
	own := make([]*entry, 0, m.o.PerUser)
	for _, e := range m.entries {
		if e.user == user {
			own = append(own, e)
		}
	}
	if len(own) >= m.o.PerUser {
		sort.Slice(own, func(i, j int) bool { return own[i].lastUse.Before(own[j].lastUse) })
		evicted := false
		// A sandbox that is being made goes last: its work would be lost.
		for _, preparingToo := range []bool{false, true} {
			for _, c := range own {
				if len(c.jobs) > 0 {
					continue // a job runs in it: the sandbox is not ours to take
				}
				if !c.mu.TryLock() { // a busy one is not touched
					continue
				}
				if !preparingToo && c.preparing() {
					c.mu.Unlock()
					continue
				}
				victims = append(victims, c)
				delete(m.entries, ekey(c.user, c.conv, c.ro))
				evicted = true
				break
			}
			if evicted {
				break
			}
		}
		if !evicted {
			m.mu.Unlock()
			for _, v := range victims { // the total's victim is gone already
				v.gone = true
				m.destroy(context.Background(), v)
				v.mu.Unlock()
			}
			return nil, ErrBusy
		}
	}
	now := m.o.Now()
	e := &entry{user: user, conv: conv, ro: ro, created: now, lastUse: now}
	m.entries[ekey(user, conv, ro)] = e
	m.mu.Unlock()
	for _, v := range victims {
		v.gone = true
		m.destroy(context.Background(), v)
		v.mu.Unlock()
	}
	return e, nil
}

// forget drops an entry that never got a sandbox.
func (m *Manager) forget(e *entry) {
	m.mu.Lock()
	if m.entries[ekey(e.user, e.conv, e.ro)] == e {
		delete(m.entries, ekey(e.user, e.conv, e.ro))
	}
	m.mu.Unlock()
}

// destroy stops a sandbox or removes its snapshot. The entry's lock is held.
func (m *Manager) destroy(ctx context.Context, e *entry) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if e.pending != nil {
		m.dropCreation(dctx, e.pending)
		e.pending = nil
	}
	if e.sb != nil {
		if err := e.sb.Destroy(dctx); err != nil {
			xlog.Warn("sandbox: destroy failed", "error", err)
		}
		e.sb = nil
	}
	if e.snap != nil {
		// Some backends keep more than a folder for a snapshot, so they are
		// asked first; the folder is removed after, if it is ours.
		if b, err := m.o.Backend(); err == nil {
			if d, ok := b.(sandbox.Discarder); ok {
				if err := d.Discard(dctx, *e.snap); err != nil {
					xlog.Warn("sandbox: discarding a snapshot failed", "error", err)
				}
			}
		}
		if p := e.snap.Path; p != "" && m.o.StateDir != "" && strings.HasPrefix(filepath.Clean(p), filepath.Clean(m.o.StateDir)+string(filepath.Separator)) {
			_ = os.RemoveAll(p)
		}
		e.snap = nil
	}
}

// access resolves the actor and the view of the entry's chat for this call.
// A view of another actor than the chat's is refused: a sandbox is never made
// with a view wider than the actor it commits as.
func (m *Manager) access(ctx context.Context, e *entry) (workspace.Actor, workspace.View, error) {
	a, err := m.o.Actor(ctx, e.user, e.conv)
	if err != nil {
		return workspace.Actor{}, workspace.View{}, err
	}
	if a.Principal != e.user || a.ChatID != e.conv {
		return workspace.Actor{}, workspace.View{}, fmt.Errorf("%w: the actor is not the one of this chat", ErrInvalid)
	}
	v, err := m.o.View(ctx, a)
	if err != nil {
		return workspace.Actor{}, workspace.View{}, err
	}
	if !sameActor(v.Actor, a) {
		return workspace.Actor{}, workspace.View{}, fmt.Errorf("%w: the view is not the one of this chat's actor", ErrInvalid)
	}
	if len(v.Mounts) == 0 {
		return workspace.Actor{}, workspace.View{}, fmt.Errorf("%w: the view of this chat has no folder", ErrInvalid)
	}
	if e.ro {
		v.Mounts = slices.Clone(v.Mounts)
		for i := range v.Mounts {
			v.Mounts[i].Mode = workspace.ModeRead
		}
	}
	return a, v, nil
}

// sameActor reports whether a and b are the same principal, chat, groups and
// fence.
func sameActor(a, b workspace.Actor) bool {
	if a.Principal != b.Principal || a.ChatID != b.ChatID || !a.SameFence(b) || len(a.Groups) != len(b.Groups) {
		return false
	}
	ga, gb := slices.Clone(a.Groups), slices.Clone(b.Groups)
	slices.Sort(ga)
	slices.Sort(gb)
	return slices.Equal(ga, gb)
}

// ready makes sure the entry has a running sandbox that matches the chat's
// access and the user's files. The entry's lock is held.
func (m *Manager) ready(ctx context.Context, e *entry, pp *prep) error {
	b, err := m.o.Backend()
	if err != nil {
		return err
	}
	a, v, err := m.access(ctx, e)
	if err != nil {
		return err
	}
	e.top, e.tail = "", ""
	if (e.sb != nil || e.snap != nil) && (!sameActor(e.actor, a) || !slices.Equal(e.mounts, v.Mounts)) {
		// The chat's agent changed its folder or mode, or the chat's folders
		// changed: the sandbox must not keep the old ones. What the earlier
		// calls did is committed already.
		m.remade(ctx, e)
		e.trk = nil
	}
	var ch *Choice
	if m.o.Profile != nil {
		r, _ := RequestFrom(ctx)
		c, err := m.o.Profile(ctx, r)
		if err != nil {
			return err
		}
		// Deferred to the end of ready, when e.image is set.
		if c.Release != nil {
			defer c.Release()
		}
		ch = &c
		e.notice = c.Notice
		if (e.sb != nil || e.snap != nil) && e.profile != c.ID {
			// The chat switched profile, or the one it had fell back. The
			// files are committed already; processes and packages are lost.
			m.remade(ctx, e)
			e.trk = nil
		}
	}
	if p := e.pending; p != nil && (!sameActor(p.actor, a) || !slices.Equal(p.mounts, v.Mounts) || (ch != nil && p.choice.ID != ch.ID)) {
		// What is being made is for another access or profile.
		m.destroy(ctx, e)
	}
	if e.trk == nil {
		e.trk = &tracker{Store: m.o.Store}
	}
	env := sandbox.Env{Store: e.trk, Actor: a}
	if m.o.Ports != nil {
		env.Ports = m.o.Ports(e.user, e.conv)
	}
	switch {
	case e.sb != nil:
		return m.freshen(ctx, e, pp, a, v)
	case e.snap != nil:
		var sb sandbox.Sandbox
		pp.enter(stageWaking)
		err := m.stage(ctx, "resume", stageWaking, []any{"user", e.user, "conversation", e.conv}, func() (err error) {
			sb, err = b.Resume(ctx, *e.snap, env)
			return err
		})
		if err == nil {
			e.sb, e.snap = sb, nil
			// The user's files may have changed while it slept.
			return m.freshen(ctx, e, pp, a, v)
		}
		if ctx.Err() != nil {
			return pp.fail(ctx, err)
		}
		// A snapshot that cannot wake is dropped. What the code did is in the
		// user's files, so a fresh sandbox loses nothing.
		xlog.Warn("sandbox: resume failed, starting a fresh one", "error", err)
		m.destroy(ctx, e)
	}
	spec := sandbox.Spec{Env: env, View: v}
	if ch != nil {
		spec.Image, spec.CPUs, spec.Memory, spec.Disk = ch.Image, ch.CPUs, ch.Memory, ch.Disk
	}
	return m.create(ctx, e, pp, b, spec, ch)
}

// keepConflicts runs fn, a suspend or a refresh of the entry's sandbox, and
// keeps in e.late what the commit inside it could not save as written. Those
// methods do not return it, so it is read where the commit reaches the store.
// The entry's lock is held, so no checkpoint of a call or a job runs meanwhile.
func (m *Manager) keepConflicts(e *entry, fn func()) {
	e.trk.takeConflicts() // drop those a call has reported already
	fn()
	if c := e.trk.takeConflicts(); len(c) > 0 {
		e.late += lateConflictNote(c, e.mounts)
	}
}

// freshen brings the running sandbox of the entry up to date with the user's
// files when somebody else changed them. When it cannot tell, or cannot do it
// in time, the command runs on the files the sandbox has and e.tail says so.
// The entry's lock is held.
func (m *Manager) freshen(ctx context.Context, e *entry, pp *prep, a workspace.Actor, v workspace.View) error {
	var stale bool
	var checkErr error
	if m.o.Now().Before(e.noCheckUntil) {
		// The check failed not long ago: do not make every call wait for it.
		e.tail = UncheckedNote
		return nil
	}
	pp.enter(stageChecking)
	_ = m.stage(ctx, "check for changed files", stageChecking, nil, func() error {
		cctx, cancel := context.WithTimeout(ctx, m.o.CheckBudget)
		defer cancel()
		stale, checkErr = e.trk.stale(cctx, a, v)
		return nil
	})
	if checkErr != nil && ctx.Err() == nil {
		// The check took too long or failed. What the command saves is
		// safe (the commit-back reports a conflict), but it runs on files
		// that may be older, and the model is told.
		xlog.Warn("sandbox: could not check whether the files changed, running the call without knowing", "user", e.user, "conversation", e.conv, "error", checkErr)
		e.tail = UncheckedNote
		e.noCheckUntil = m.o.Now().Add(m.o.CheckBackoff)
		return nil
	}
	if !stale {
		return nil
	}
	switch {
	case m.hasJobs(e):
		// A refresh removes the work folder under the jobs.
		e.tail = StaleNote
	case m.o.Now().Before(e.noRefreshUntil):
		// A refresh ran out of time not long ago: do not make every call
		// wait for the same budget again.
		e.tail = OutOfDateNote
	default:
		// The refresh ends before the whole wait does, so that the command
		// still runs on the old files. A wake, or the wait for a sandbox that
		// an earlier call started, may have spent that time already.
		left := time.Until(pp.start.Add(pp.budget - pp.budget/8))
		if left <= 0 {
			e.tail = OutOfDateNote
			return nil
		}
		pp.enter(stageSyncing)
		var rerr error
		var spent bool // the refresh ran into the end of its own budget
		rerr = m.stage(ctx, "refresh", stageSyncing, []any{"user", e.user, "conversation", e.conv}, func() error {
			// The refresh may read the whole view, which takes longer than
			// a sync of the changed paths: the backend bounds the sync by
			// RefreshBudget, and the whole refresh ends at FullRefreshBudget.
			rctx, cancel := context.WithTimeout(ctx, min(m.o.FullRefreshBudget, left))
			defer cancel()
			var err error
			m.keepConflicts(e, func() {
				err = e.sb.Refresh(sandbox.WithSyncBudget(rctx, m.o.RefreshBudget))
			})
			spent = rctx.Err() != nil // read before cancel runs
			return err
		})
		switch {
		case rerr == nil:
		case ctx.Err() == nil && (spent || errors.Is(rerr, sandbox.ErrSyncBudget)) && !errors.Is(rerr, sandbox.ErrGone):
			// The refresh ran out of a budget of its own (its whole budget,
			// or the one of the sync of the changed paths), while the call is
			// still alive. A deadline error that a host call returned for
			// itself is not this: it is a failure, with its cause. A refresh that ends early leaves the sandbox as
			// it was (a sync that was past its read has finished by itself),
			// so the command runs on what it has, and the user is told.
			// A refresh that had little time says nothing about the next one,
			// which may have its whole budget, so it sets no backoff.
			if left >= min(m.o.RefreshBudget, pp.budget/8) {
				e.noRefreshUntil = m.o.Now().Add(m.o.RefreshBackoff)
			}
			e.tail = OutOfDateNote
			xlog.Warn("sandbox: a refresh ran out of time, running the call on the older files", "user", e.user, "conversation", e.conv,
				"sync_budget", m.o.RefreshBudget, "full_budget", m.o.FullRefreshBudget, "retry_after", e.noRefreshUntil, "error", rerr)
		default:
			return pp.fail(ctx, fmt.Errorf("could not bring the sandbox up to date with your files: %w", rerr))
		}
	}
	return nil
}

// lock takes the lock of the entry. Another call of the same chat may hold it
// for long, so the wait shows as a stage and ends after LockBudget.
func (m *Manager) lock(ctx context.Context, e *entry, r Request) error {
	if e.mu.TryLock() {
		return nil
	}
	waited := time.Now()
	err := m.stage(ctx, "wait for the sandbox lock", stageWaiting, []any{"user", r.User, "conversation", r.Conversation}, func() error {
		lctx, cancel := context.WithTimeout(ctx, m.o.LockBudget)
		defer cancel()
		return lockCtx(lctx, &e.mu)
	})
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return &PrepareError{Stage: stageWaiting, Elapsed: time.Since(waited), Limit: m.o.LockBudget}
}

// prepareBudget is the budget of the wait of the call that starts now.
func (m *Manager) prepareBudget() time.Duration {
	if m.o.PrepareLimit != nil {
		if d := m.o.PrepareLimit(); d > 0 {
			return d
		}
	}
	return m.o.PrepareBudget
}

// prepared makes the entry ready for the command of r, within the prepare budget.
// It returns the context the command and its checkpoint run in, which the
// caller must cancel (cancel is nil only when the context was not made). The
// entry's lock is held.
func (m *Manager) prepared(ctx context.Context, e *entry, r Request) (context.Context, context.CancelFunc, error) {
	ctx, pp, stopBudget, cancel := startPrep(ctx, m.prepareBudget())
	ctx = context.WithValue(ctx, requestKey{}, r)
	if m.o.Prepare != nil {
		ctx = m.o.Prepare(ctx, r)
	}
	err := m.ready(ctx, e, pp)
	if !stopBudget() && err == nil {
		// The budget ran out as the sandbox became ready: the context is
		// cancelled, and the command could not run.
		err = context.Canceled
	}
	if err != nil {
		if errors.Is(context.Cause(ctx), errPrepareBudget) {
			err = pp.fail(ctx, err)
		}
		if e.sb == nil && e.snap == nil && e.pending == nil {
			m.forget(e)
		}
		return ctx, cancel, err
	}
	return ctx, cancel, nil
}

// hidden logs why the sandbox of ch could not be made and returns an error
// that says only ch.FailText. It does not wrap err, so no caller can print it.
// The errors that callers act on keep their identity.
func hidden(ctx context.Context, ch *Choice, err error) error {
	xlog.Warn("sandbox: cannot make a sandbox", "profile", ch.ID, "error", err)
	switch {
	case errors.Is(err, ErrNoSandbox):
		return ErrNoSandbox
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return errors.New(ch.FailText)
}

// Run runs one tool call and returns its output. What the code changed in the
// user's files is committed before it returns.
func (m *Manager) Run(ctx context.Context, r Request) (string, error) {
	if r.User == "" || r.Conversation == "" || r.Operation == "" {
		return "", fmt.Errorf("%w: a call needs a user, a conversation and an operation", ErrInvalid)
	}
	var tool *Tool
	var runWith *sandbox.Sandbox
	var current sandbox.Sandbox
	runWith = &current
	for _, t := range m.o.Tools(func(context.Context) (sandbox.Sandbox, func(), error) {
		return *runWith, func() {}, nil
	}) {
		if t.Name == r.Tool {
			t := t
			tool = &t
		}
	}
	if tool == nil {
		return "", fmt.Errorf("%w: %q is not a sandbox tool", ErrInvalid, r.Tool)
	}
	// Refuse early when the host cannot run sandboxes: nothing is made.
	if _, err := m.o.Backend(); err != nil {
		if errors.Is(err, ErrNoSandbox) {
			return NoSandboxText, nil
		}
		return "", err
	}
	e, err := m.find(r.User, r.Conversation, r.Call.ReadOnly)
	if err != nil {
		return "", err
	}
	if err := m.lock(ctx, e, r); err != nil {
		return "", err
	}
	defer e.mu.Unlock()
	if e.gone {
		return "", ErrBusy
	}
	ctx, cancelCall, err := m.prepared(ctx, e, r)
	if cancelCall != nil {
		defer cancelCall()
	}
	if err != nil {
		if errors.Is(err, ErrNoSandbox) {
			return NoSandboxText, nil
		}
		return "", err
	}
	current = e.sb
	end := func() {}
	if m.o.Begin != nil {
		end = m.o.Begin(ctx, r.User, r.Conversation, r.Operation)
		defer end() // a panic of the tool still ends the call
	}
	e.suspendFails, e.suspendAfter = 0, time.Time{}
	reportProgress(ctx, runningText)
	run := sandbox.StartStage("run command", nil, "user", r.User, "conversation", r.Conversation, "tool", r.Tool)
	out, runErr := tool.Run(ctx, r.Args)
	run.End(runErr)
	if e.top != "" {
		out = e.top + "\n" + out
	}
	if e.late != "" {
		// It happened before this command, so it goes first.
		out, e.late = e.late+"\n"+out, ""
	}
	if e.notice != "" {
		out = e.notice + "\n" + out
	}
	if m.o.MissingTool != nil && e.profile != "" && strings.Contains(out, "[exit code 127]") {
		out += "\n" + m.o.MissingTool(e.profile)
	}
	// The call's changes become one change set, whether or not the command
	// succeeded: a failing script may still have written files.
	ck := sandbox.StartStage("checkpoint", nil, "user", r.User, "conversation", r.Conversation)
	_, conflicts, cerr := e.sb.Checkpoint(ctx, m.o.Title+r.Tool)
	ck.End(cerr)
	switch {
	case cerr != nil && !errors.Is(cerr, workspace.ErrCommitted):
		out += "\n[the changes could not be saved to the user's files: " + cerr.Error() + "]"
	case len(conflicts) > 0:
		out += ConflictNote(conflicts, e.mounts)
	}
	if e.tail != "" {
		out += "\n" + e.tail
	}
	end()
	m.mu.Lock()
	e.lastUse = m.o.Now()
	m.mu.Unlock()
	return out, runErr
}

// remade destroys the sandbox of an entry that must be made again. Its jobs
// end first, so none of them runs against a sandbox that is going away. The
// entry's lock is held.
func (m *Manager) remade(ctx context.Context, e *entry) {
	if m.hasJobs(e) {
		m.endJobs(e, bgjob.EndSandboxRemade)
		e.top = RemadeNote
	}
	m.destroy(ctx, e)
}

// suspendBackoff is the wait after n failed suspends of one sandbox: the
// sweep runs every minute, and a suspend that fails holds the entry for up to
// a minute, so it doubles from two minutes to half an hour.
func suspendBackoff(n int) time.Duration {
	d := time.Minute << min(n, 5)
	return min(d, 30*time.Minute)
}

// Sweep puts idle sandboxes to sleep and removes the old ones. It is called
// once a minute; tests call it by hand.
func (m *Manager) Sweep(ctx context.Context) {
	now := m.o.Now()
	m.mu.Lock()
	list := make([]*entry, 0, len(m.entries))
	for _, e := range m.entries {
		list = append(list, e)
	}
	m.mu.Unlock()
	for _, e := range list {
		if !e.mu.TryLock() {
			continue // in use
		}
		if m.hasJobs(e) {
			// A job needs the guest awake, and the guest's exit status is
			// lost to a suspend. The job's lifetime bounds this delay.
			e.mu.Unlock()
			continue
		}
		m.mu.Lock()
		idle := now.Sub(e.lastUse)
		m.mu.Unlock()
		if p := e.pending; p != nil && now.Sub(e.created) < m.o.MaxAge {
			switch {
			case !p.finished():
				e.mu.Unlock()
				continue
			case !p.failed():
				// No call came back for it: it is a sandbox like any other.
				m.adopt(e, p)
			case idle >= m.o.IdleAfter:
				e.gone = true
				m.destroy(ctx, e)
				m.forget(e)
			}
		}
		switch {
		case now.Sub(e.created) >= m.o.MaxAge:
			e.gone = true
			m.destroy(ctx, e)
			m.forget(e)
		case e.sb != nil && idle >= m.o.IdleAfter && !now.Before(e.suspendAfter):
			sctx, cancel := context.WithTimeout(ctx, time.Minute)
			var ref sandbox.SnapshotRef
			var err error
			m.keepConflicts(e, func() { ref, err = e.sb.Suspend(sctx) })
			cancel()
			switch {
			case err == nil:
				e.sb, e.snap = nil, &ref
				e.suspendFails = 0
			case errors.Is(err, sandbox.ErrGone):
				// The guest stopped by itself: keeping it would send every
				// next call of the chat to a dead sandbox.
				xlog.Warn("sandbox: an idle sandbox is gone, dropping it", "user", e.user, "conversation", e.conv, "error", err)
				m.destroy(ctx, e)
				e.suspendFails = 0
			default:
				e.suspendFails++
				e.suspendAfter = now.Add(suspendBackoff(e.suspendFails))
				xlog.Warn("sandbox: could not suspend an idle sandbox, trying again later", "user", e.user, "conversation", e.conv,
					"failures", e.suspendFails, "retry_after", e.suspendAfter, "error", err)
			}
		}
		e.mu.Unlock()
	}
}

// Start runs Sweep every minute until ctx ends.
func (m *Manager) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.Sweep(ctx)
			}
		}
	}()
}

// Reset destroys every sandbox, as Close does, and keeps the manager usable.
// The administrator changed the backend, so the old sandboxes are of no use.
func (m *Manager) Reset(ctx context.Context) { _ = m.Close(ctx) }

// Close destroys every sandbox, all at once, and returns when they are gone
// or ctx ends, whichever is first. What the code did is already in the files.
// On the deadline it returns the context error: the stops go on in the
// background, and a sandbox that a busy call still holds is left to the sweep
// the backend makes at the next start.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	list := make([]*entry, 0, len(m.entries))
	for _, e := range m.entries {
		list = append(list, e)
	}
	m.entries = map[string]*entry{}
	creating := make([]*creation, 0, len(m.creating))
	for p := range m.creating {
		creating = append(creating, p)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	// The creations end first, without the entry locks: a call that holds one
	// may be waiting for its creation. The wait for them has no deadline here,
	// as the select below has it.
	for _, p := range creating {
		wg.Go(func() { m.dropCreation(context.WithoutCancel(ctx), p) })
	}
	for _, e := range list {
		wg.Go(func() {
			// The jobs end before the entry lock is taken: a call that holds
			// it may be waiting for one of them.
			m.endJobs(e, bgjob.EndShutdown)
			e.mu.Lock()
			defer e.mu.Unlock()
			m.endJobs(e, bgjob.EndShutdown) // one that started while we waited
			e.gone = true
			m.destroy(ctx, e)
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// tracker is the store of one sandbox. It remembers the revision the files
// were read at and the revisions the sandbox committed itself, so that only
// changes made by somebody else make the sandbox stale.
type tracker struct {
	Store
	mu   sync.Mutex
	base int64
	own  map[int64]bool
	// conflicts are those of the commits since the last takeConflicts.
	conflicts []workspace.Conflict
}

// takeConflicts returns the conflicts of the commits since it was last called.
func (t *tracker) takeConflicts() []workspace.Conflict {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.conflicts
	t.conflicts = nil
	return c
}

func (t *tracker) Materialize(ctx context.Context, v workspace.View, dir string) (int64, error) {
	rev, err := t.Store.Materialize(ctx, v, dir)
	if err == nil {
		t.mu.Lock()
		t.base, t.own = rev, map[int64]bool{}
		t.mu.Unlock()
	}
	return rev, err
}

func (t *tracker) CommitUpper(ctx context.Context, v workspace.View, a workspace.Actor, base int64, up workspace.UpperSource, o workspace.UpperOptions) (workspace.ChangeSet, []workspace.Conflict, error) {
	cs, conflicts, err := t.Store.CommitUpper(ctx, v, a, base, up, o)
	if err == nil || errors.Is(err, workspace.ErrCommitted) {
		t.mu.Lock()
		t.conflicts = append(t.conflicts, conflicts...)
		t.mu.Unlock()
	}
	if err == nil && cs.Rev != 0 {
		t.mu.Lock()
		if t.own == nil {
			t.own = map[int64]bool{}
		}
		t.own[cs.Rev] = true
		t.mu.Unlock()
	}
	return cs, conflicts, err
}

// ViewDelta lists the change sets after since that touch v, when the store
// can say; it is what makes the tracker a workspace.DeltaStore, so a backend
// that syncs a tree by path goes through it. A store that cannot answers with
// sandbox.ErrFullSync, and the backend reads the whole view.
func (t *tracker) ViewDelta(ctx context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	ds, ok := t.Store.(workspace.DeltaStore)
	if !ok {
		return workspace.Delta{}, sandbox.ErrFullSync
	}
	return ds.ViewDelta(ctx, v, since, limit)
}

// MaterializePaths builds only the given paths of v in dir.
func (t *tracker) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	ds, ok := t.Store.(workspace.DeltaStore)
	if !ok {
		return 0, sandbox.ErrFullSync
	}
	return ds.MaterializePaths(ctx, v, dir, paths)
}

// Synced records that the sandbox's files are current to rev: SyncLower says
// so after it read the changed paths. The revisions the sandbox committed
// itself before are in those files.
func (t *tracker) Synced(rev int64) {
	t.mu.Lock()
	t.base, t.own = rev, map[int64]bool{}
	t.mu.Unlock()
}

// stale reports whether somebody else changed the files the sandbox's view
// reaches after the sandbox read them. A change outside every folder of the
// view does not count. A host that cannot answer returns an error: the sandbox
// keeps working with what it has, and the caller says it could not check.
func (t *tracker) stale(ctx context.Context, a workspace.Actor, v workspace.View) (bool, error) {
	t.mu.Lock()
	base := t.base
	t.mu.Unlock()
	if ds, ok := t.Store.(workspace.DeltaStore); ok {
		if stale, done := t.staleByDelta(ctx, ds, v, base); done {
			return stale, nil
		}
		// A store or a host that cannot scope the answer to the view: ask
		// for every change, as before.
	}
	changes, err := t.Store.ChangesSince(ctx, a, base, 200)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range changes {
		if !t.own[c.Rev] {
			return true, nil
		}
	}
	return false, nil
}

// maxStalePages bounds how many windows of the journal the check reads when
// they hold only the sandbox's own change sets.
const maxStalePages = 50

// staleByDelta is stale for a store that lists the changes of a view. done is
// false when the store cannot answer, and the caller asks another way. A window
// of change sets that are all the sandbox's own says nothing is stale; the
// check moves past it (and the tracker's base with it), so that the sandbox's
// own writes, however many, never fill the window and look like a change by
// somebody else.
func (t *tracker) staleByDelta(ctx context.Context, ds workspace.DeltaStore, v workspace.View, since int64) (stale, done bool) {
	for range maxStalePages {
		d, err := ds.ViewDelta(ctx, v, since, sandbox.SyncMaxChangeSets)
		if err != nil {
			return false, false
		}
		t.mu.Lock()
		for _, s := range d.Sets {
			if !t.own[s.Rev] {
				t.mu.Unlock()
				return true, true
			}
		}
		// Only the sandbox's own sets: move past them, to the end of the
		// window, so the next check starts there.
		next := max(d.Scanned, d.Rev())
		if next > since {
			since = next
			if since > t.base {
				t.base = since
				for r := range t.own {
					if r <= since {
						delete(t.own, r)
					}
				}
			}
		} else if d.Truncated {
			t.mu.Unlock()
			return true, true // no way forward: do not guess
		}
		if !d.Truncated {
			t.mu.Unlock()
			return false, true
		}
		t.mu.Unlock()
	}
	return true, true
}

type requestKey struct{}

// WithRequest returns ctx with r as the request of the call, as the manager
// does for a tool it runs. A caller that runs a tool without a manager (a
// test) uses it to give the tool what the host decided for the call.
func WithRequest(ctx context.Context, r Request) context.Context {
	return context.WithValue(ctx, requestKey{}, r)
}

// RequestFrom returns the request of the call that ctx belongs to.
func RequestFrom(ctx context.Context) (Request, bool) {
	r, ok := ctx.Value(requestKey{}).(Request)
	return r, ok
}

// Info says which profile and image the sandbox of a chat was made with, and
// whether it exists. The image is what a page compares with the current one to
// offer a restart onto a newer image.
func (m *Manager) Info(user, conv string) (profile, image string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, found := m.entries[key(user, conv)]
	if !found || e.image == "" {
		return "", "", false
	}
	return e.profile, e.image, true
}

// ImagesInUse returns the images that the sandboxes use: running, asleep or
// being made.
func (m *Manager) ImagesInUse() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	for _, e := range m.entries {
		if e.image != "" {
			out[e.image] = true
		}
	}
	for p := range m.creating {
		if p.choice.Image != "" {
			out[p.choice.Image] = true
		}
	}
	return out
}
