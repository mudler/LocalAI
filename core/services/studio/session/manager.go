package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// DefaultIdleSuspend is how long a sandbox may sit unused before it is
// suspended.
const DefaultIdleSuspend = 10 * time.Minute

// DefaultIdleClose is how long a chat may sit unused before the manager closes
// it. A closed chat holds no event goroutine, channel or harness; Open starts
// it again from the stored transcript.
const DefaultIdleClose = time.Hour

// Options configures a Manager.
type Options struct {
	Workspace workspace.Store
	// Sandbox runs the tools. Nil: chats run without tools that need a sandbox.
	Sandbox sandbox.Backend
	Store   Store // transcripts
	Harness Harness
	// Image is an OCI reference with digest; empty means the backend default.
	Image       string
	IdleSuspend time.Duration // default DefaultIdleSuspend
	// IdleClose closes a chat with no turn and no use for this long. Default
	// DefaultIdleClose; a negative value never closes an idle chat.
	IdleClose  time.Duration
	MaxLiveVMs int // default 0: no cap
	// SystemPrompt is product text. The session appends the workspace layout.
	SystemPrompt string
	// StateDir is a folder for the harness's private files, one sub-folder
	// per chat. It must not be in the workspace.
	StateDir string
	// Shared lists the folders outside the home folder that the actor may
	// use, for example the folders shared with the user. It runs once per
	// Open. Nil: only the home folder.
	Shared func(ctx context.Context, a workspace.Actor) ([]SharedRoot, error)
	// ChatTools supplies host-side tools for one turn, for example the tools
	// of MCP servers that the user connected. It runs at the start of every
	// turn with the chat's access. The tools are added to the six sandbox
	// tools. When the set of tools (names, descriptions, schemas) differs
	// from the one the harness runs with, the harness restarts from its saved
	// state before the turn. A tool whose name is the name of a sandbox tool
	// is dropped. An error from the hook does not fail the turn: it runs with
	// the sandbox tools only. Nil: only the sandbox tools.
	ChatTools func(ctx context.Context, x Access) (TurnTools, error)
	// CheckTools can refuse a turn after filtering the tools. Opening a chat
	// must still work so the user can change switches and retry.
	CheckTools func(model string, contextSize int, tools []Tool) error
	// ProductScope optionally attaches request-local product state before any
	// turn tool construction. Its context is used through the actual turn end;
	// close releases the state after checkpoint and persistence, not when
	// ChatTools returns. Priming gets a separate scope closed before Open returns.
	// The hook must return a non-nil context derived from ctx and a non-nil
	// close function. It must not retain state on the chat or manager. Nil
	// leaves the context unchanged. Consumers must preserve cancellation.
	ProductScope func(ctx context.Context, x Access) (context.Context, func())
	// Resolve gives the access of a chat again, for a chat whose sandbox
	// could not mount its view (a shared folder went away). a is the chat's
	// actor. Nil: the view is built again for the actor, as UserAccess does.
	Resolve func(ctx context.Context, a workspace.Actor) (Access, error)
	// Inputs gives the harness of a chat its source of pending messages (see
	// HarnessEnv.Inputs). It runs once per harness start. Nil: no pending
	// messages.
	Inputs func(a workspace.Actor) func() ([]string, func(error))
	// Trace, when set, keeps what a turn of a chat sent to the model (see
	// HarnessEnv.Trace). Calls can come at once, and after the turn ended.
	Trace func(principal, chatID string, turn int, step TraceStep)
	// Tracing says, as a request of the chat starts, whether Trace gets it.
	// Nil: every request.
	Tracing func(chatID string) bool
	Logger  *slog.Logger
}

// Manager opens chats and owns their sandboxes.
type Manager struct {
	o      Options
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup // turn goroutines
	quit   chan struct{}  // ends the janitor; Close closes it once
	quitMu sync.Once
	jwg    sync.WaitGroup // the janitor

	// beforeTurnEnd runs in a chat's loop before it announces the end of a
	// turn. Only the specs set it.
	beforeTurnEnd func()

	layoutMu sync.Mutex // chat folder names
	// capMu serializes the creates and resumes of sandboxes under the cap.
	// Lock order: a chat's vmMu, then capMu. The evictor takes the vmMu of
	// other chats with TryLock only.
	capMu sync.Mutex

	mu     sync.Mutex
	chats  map[string]*Chat
	live   map[*Chat]struct{} // chats with a running sandbox
	gone   map[string]bool    // chats that Delete is removing
	closed bool
	// locks serializes the open, the delete and the idle close of one chat,
	// so that a slow one does not hold up the other chats. opening counts the
	// calls under way, which Close waits for.
	locks   map[string]*chatLock
	opening sync.WaitGroup
}

// chatLock is the lock of one chat ID. It stays in Manager.locks while a
// caller holds it or waits for it.
type chatLock struct {
	mu    sync.Mutex
	users int
}

// lockChat locks the chat ID and returns the unlock. The caller must not hold
// m.mu.
func (m *Manager) lockChat(chatID string) func() {
	m.mu.Lock()
	l := m.locks[chatID]
	if l == nil {
		l = &chatLock{}
		m.locks[chatID] = l
	}
	l.users++
	m.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		m.mu.Lock()
		if l.users--; l.users == 0 {
			delete(m.locks, chatID)
		}
		m.mu.Unlock()
	}
}

// begin locks the chat ID for a call that may register a chat. It is
// ErrClosed after Close began; Close waits for the calls that began before.
func (m *Manager) begin(chatID string) (func(), error) {
	unlock := m.lockChat(chatID)
	m.mu.Lock()
	closed := m.closed
	if !closed {
		m.opening.Add(1)
	}
	m.mu.Unlock()
	if closed {
		unlock()
		return nil, ErrClosed
	}
	return func() {
		unlock()
		m.opening.Done()
	}, nil
}

// New returns a Manager.
func New(o Options) (*Manager, error) {
	// Workspace may be nil: chats then have no files, only the harness and the
	// host tools.
	switch {
	case o.Store == nil:
		return nil, fmt.Errorf("%w: no store", ErrInvalid)
	case o.Harness == nil:
		return nil, fmt.Errorf("%w: no harness", ErrInvalid)
	case o.StateDir == "":
		return nil, fmt.Errorf("%w: no state folder", ErrInvalid)
	}
	if o.IdleSuspend <= 0 {
		o.IdleSuspend = DefaultIdleSuspend
	}
	if o.IdleClose == 0 {
		o.IdleClose = DefaultIdleClose
	}
	if err := os.MkdirAll(o.StateDir, 0o700); err != nil {
		return nil, err
	}
	log := o.Logger
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{o: o, log: log, ctx: ctx, cancel: cancel, quit: make(chan struct{}), chats: map[string]*Chat{}, locks: map[string]*chatLock{}, live: map[*Chat]struct{}{}, gone: map[string]bool{}}
	if o.IdleClose > 0 {
		m.jwg.Add(1)
		go m.janitor()
	}
	return m, nil
}

// janitor closes the chats that nobody has used for IdleClose. Without it a
// chat that was opened once keeps its event goroutine and its channel for the
// life of the process.
func (m *Manager) janitor() {
	defer m.jwg.Done()
	tick := min(m.o.IdleClose/4, time.Minute)
	t := time.NewTicker(max(tick, time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-m.quit:
			return
		case <-t.C:
			m.closeIdleChats()
		}
	}
}

// closeIdleChats closes each open chat that has no turn and was last used
// more than IdleClose ago. It holds the lock of a chat while it decides and
// closes, so an Open that is about to hand the chat to a caller either
// finishes first, and refreshes the use time, or waits.
func (m *Manager) closeIdleChats() {
	m.mu.Lock()
	var idle []*Chat
	for _, c := range m.chats {
		if c.idleForClose(m.o.IdleClose) {
			idle = append(idle, c)
		}
	}
	m.mu.Unlock()
	for _, c := range idle {
		unlock, err := m.begin(c.id)
		if err != nil {
			return // Close closes the chats
		}
		if c.idleForClose(m.o.IdleClose) {
			ctx, cancel := context.WithTimeout(m.ctx, checkpointLimit+time.Minute)
			if err := c.close(ctx); err != nil {
				m.log.Warn("session: could not close an idle chat", "chat", c.id, "error", err)
			}
			cancel()
		}
		unlock()
	}
}

func (m *Manager) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

func (m *Manager) chatDir(chatID string) string {
	sum := sha256.Sum256([]byte(chatID))
	return filepath.Join(m.o.StateDir, "chats", hex.EncodeToString(sum[:8]))
}

// Open returns the chat, creating it on first use. It loads the transcript.
// x is the access of the chat for this turn (see UserAccess). A chat that is
// open already takes x when it differs from the access it has (syncAccess).
// A chat of another principal is ErrNotFound. The first tool call creates or
// resumes the sandbox.
func (m *Manager) Open(ctx context.Context, x Access, chatID string) (*Chat, error) {
	return m.open(ctx, x, chatID, true)
}

// OpenDeferred is Open for a caller that goes on with a turn, or only stores
// files: it does not start the harness of a chat that has none, and so does
// not wait for the build of its tools. The next turn starts it (see
// Chat.Send), and a failure to start fails that turn. A later Open of the
// idle chat starts it at once.
func (m *Manager) OpenDeferred(ctx context.Context, x Access, chatID string) (*Chat, error) {
	return m.open(ctx, x, chatID, false)
}

func (m *Manager) open(ctx context.Context, x Access, chatID string, start bool) (*Chat, error) {
	a := x.Actor()
	if chatID == "" || a.Principal == "" || a.ChatID != chatID {
		return nil, fmt.Errorf("%w: the actor's ChatID must be the chat ID", ErrInvalid)
	}
	if !validPrincipal(a.Principal) {
		return nil, fmt.Errorf("%w: the principal must be one path segment", ErrInvalid)
	}
	unlock, err := m.begin(chatID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	m.mu.Lock()
	c := m.chats[chatID]
	deleting := m.gone[chatID]
	m.mu.Unlock()
	if deleting {
		return nil, ErrNotFound
	}
	if c != nil {
		if c.principal() != a.Principal {
			return nil, ErrNotFound
		}
		if err := c.syncAccess(ctx, x); err != nil {
			return nil, err
		}
		if err := c.reopen(ctx, start); err != nil {
			return nil, err
		}
		// A chat that runs a turn starts its harness itself.
		if start && !c.isRunning() {
			if err := c.ensureHarness(ctx); err != nil {
				return nil, err
			}
		}
		c.lastUse.Store(time.Now().UnixNano()) // not idle: a caller has the chat now
		return c, nil
	}

	rec, err := m.o.Store.GetChat(ctx, a.Principal, chatID)
	if errors.Is(err, ErrNotFound) {
		now := time.Now().UTC()
		rec = ChatRecord{ID: chatID, Principal: a.Principal, Title: DefaultTitle, Created: now, Updated: now}
		if m.o.Workspace != nil {
			if _, serr := m.o.Workspace.Stat(ctx, x.Owner(), HomePath(a.Principal)); serr != nil {
				if errors.Is(serr, workspace.ErrNotFound) {
					return nil, fmt.Errorf("%w: %s", ErrNoHome, HomePath(a.Principal))
				}
				return nil, serr
			}
		}
		if err = m.o.Store.CreateChat(ctx, rec); errors.Is(err, ErrExists) {
			err = ErrNotFound // the ID belongs to another principal; do not say so
		}
	}
	if err != nil {
		return nil, err
	}
	c = newChat(m, x, rec)
	if start {
		if err := c.ensureHarness(ctx); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	m.chats[chatID] = c
	m.mu.Unlock()
	return c, nil
}

// Delete destroys the chat's sandbox and its transcript. Files stay in the
// workspace. A chat that does not exist, or belongs to another principal, is
// ErrNotFound.
func (m *Manager) Delete(ctx context.Context, a workspace.Actor, chatID string) error {
	if chatID == "" || a.Principal == "" || a.ChatID != chatID {
		return fmt.Errorf("%w: the actor's ChatID must be the chat ID", ErrInvalid)
	}
	if !validPrincipal(a.Principal) {
		return fmt.Errorf("%w: the principal must be one path segment", ErrInvalid)
	}
	unlock, err := m.begin(chatID)
	if err != nil {
		return err
	}
	rec, err := m.o.Store.GetChat(ctx, a.Principal, chatID)
	if err != nil {
		unlock()
		return err
	}
	m.mu.Lock()
	c := m.chats[chatID]
	m.gone[chatID] = true // Open refuses the ID until the delete is over
	m.mu.Unlock()
	unlock() // the close below is slow, and Open refuses the ID by now

	defer func() {
		m.mu.Lock()
		delete(m.gone, chatID)
		m.mu.Unlock()
	}()
	var errs []error
	if c != nil {
		// Go on after an error: the chat is being deleted, so a sandbox that
		// stays behind is worse than a failed close.
		if err := c.close(ctx); err != nil {
			errs = append(errs, err)
		}
		if err := c.destroySandbox(ctx); err != nil {
			errs = append(errs, err)
		}
	} else if rec.Snapshot != nil && m.o.Sandbox != nil {
		// The chat was never opened since the restart, but it has a
		// suspended sandbox.
		if err := m.destroySnapshot(ctx, a, *rec.Snapshot); err != nil {
			errs = append(errs, err)
		}
	}
	if errors.Is(errors.Join(errs...), errSnapshotLeft) {
		// Keep the record with its reference, so that a second Delete can
		// try again.
		return errors.Join(errs...)
	}
	if err := m.o.Store.DeleteChat(ctx, a.Principal, chatID); err != nil {
		return errors.Join(append(errs, err)...)
	}
	m.mu.Lock()
	delete(m.chats, chatID)
	m.mu.Unlock()
	if err := os.RemoveAll(m.chatDir(chatID)); err != nil {
		errs = append(errs, fmt.Errorf("session: remove the state folder: %w", err))
	}
	return errors.Join(errs...)
}

// Close stops every turn, suspends every live sandbox and stops background
// work. The chats stay stored.
func (m *Manager) Close(ctx context.Context) error {
	// Later Opens see the closed flag, and an Open in progress finishes and
	// registers its chat before we list the chats.
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.opening.Wait()
	m.mu.Lock()
	chats := make([]*Chat, 0, len(m.chats))
	for _, c := range m.chats {
		chats = append(chats, c)
	}
	m.mu.Unlock()
	m.quitMu.Do(func() { close(m.quit) })
	m.jwg.Wait()
	var errs []error
	for _, c := range chats {
		if err := c.close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	m.wg.Wait()
	// No idle timer may suspend a sandbox from now on: Close does it.
	for _, c := range chats {
		c.stopTimer()
	}
	for _, c := range chats {
		if err := m.suspendForClose(ctx, c); err != nil {
			errs = append(errs, err)
		}
	}
	m.cancel()
	return errors.Join(errs...)
}

// Close retries a failed save this often, waiting a little longer each time.
const (
	closeAttempts = 3
	closeBackoff  = 100 * time.Millisecond
)

// suspendForClose suspends the sandbox of c, retrying a failed suspend. If it
// still fails, it destroys a live sandbox, so that no VM leaks, and returns
// the error.
func (m *Manager) suspendForClose(ctx context.Context, c *Chat) error {
	var err error
	for i := 0; i < closeAttempts; i++ {
		if i > 0 {
			select {
			case <-time.After(time.Duration(i) * closeBackoff):
			case <-ctx.Done():
				i = closeAttempts // no more attempts
			}
		}
		if err = c.suspendNow(ctx); err == nil {
			return nil
		}
	}
	m.log.Error("session: could not suspend a sandbox at close", "chat", c.id, "error", err)
	c.abandonLive(context.WithoutCancel(ctx))
	return err
}

// errSnapshotLeft marks an error after which a snapshot still exists.
var errSnapshotLeft = errors.New("session: the snapshot is still there")

// Waiting for a busy candidate at the cap.
const (
	evictPoll = 50 * time.Millisecond
	evictWait = 10 * time.Second
)

// makeRoom suspends idle chats until a sandbox may start under the cap. The
// caller holds capMu. When a candidate is busy (its lock is taken, for
// example because it is suspending itself), makeRoom polls for up to
// evictWait, and releases capMu while it waits so that a candidate that waits
// for capMu can go on. It never blocks on the lock of another chat.
func (m *Manager) makeRoom(ctx context.Context, self *Chat) error {
	deadline := time.Now().Add(evictWait)
	for m.liveCount() >= m.o.MaxLiveVMs {
		freed, busy := m.evictOne(ctx, self)
		if freed {
			continue
		}
		if busy == 0 || !time.Now().Before(deadline) {
			return ErrTooManyVMs
		}
		m.capMu.Unlock()
		select {
		case <-time.After(evictPoll):
			m.capMu.Lock()
		case <-ctx.Done():
			m.capMu.Lock()
			return ctx.Err()
		}
	}
	return nil
}

func (m *Manager) liveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.live)
}

// evictOne suspends the live chat that has been idle the longest, except
// self. It reports whether it freed a sandbox, and how many candidates it
// skipped because their lock was taken. A chat that runs a tool or a turn is
// not idle and is skipped without counting.
func (m *Manager) evictOne(ctx context.Context, self *Chat) (freed bool, busy int) {
	m.mu.Lock()
	cands := make([]*Chat, 0, len(m.live))
	for c := range m.live {
		if c != self {
			cands = append(cands, c)
		}
	}
	m.mu.Unlock()
	sort.Slice(cands, func(i, j int) bool { return cands[i].lastUse.Load() < cands[j].lastUse.Load() })
	for _, c := range cands {
		if !c.vmMu.TryLock() {
			busy++ // a tool is starting, resuming or suspending it
			continue
		}
		if !c.idleLocked() {
			c.vmMu.Unlock()
			continue
		}
		err := c.suspendIdleLocked(ctx)
		c.vmMu.Unlock()
		if err == nil {
			return true, busy
		}
		if errors.Is(err, errNotIdle) {
			continue
		}
		m.log.Warn("session: could not suspend an idle sandbox", "chat", c.id, "error", err)
	}
	return false, busy
}

// destroySnapshot resumes a suspended sandbox and destroys it: a backend can
// destroy only a sandbox it runs. When the resume fails, the log names the
// snapshot so that an operator can remove it.
//
// A backend that refuses the reference with workspace.ErrInvalid does not
// know it: the product changed backends since the snapshot was taken, or the
// reference is damaged. No retry can change that, so the reference is
// dropped, with its path in the log, and the delete goes on. The folder that
// the path names stays on disk.
func (m *Manager) destroySnapshot(ctx context.Context, a workspace.Actor, snap sandbox.SnapshotRef) error {
	sb, err := m.o.Sandbox.Resume(ctx, snap, sandbox.Env{Store: m.o.Workspace, Actor: a})
	if errors.Is(err, workspace.ErrInvalid) {
		m.log.Warn("session: the backend does not know this snapshot (another backend made it, or it is damaged); dropping the reference and leaving the snapshot on disk",
			"chat", a.ChatID, "backend", snap.Backend, "snapshot", snap.Path, "error", err)
		return nil
	}
	if err != nil {
		m.log.Error("session: could not resume a sandbox to destroy it", "chat", a.ChatID, "backend", snap.Backend, "snapshot", snap.Path, "error", err)
		return fmt.Errorf("session: resume the sandbox to destroy it: %w", errors.Join(err, errSnapshotLeft))
	}
	if err := sb.Destroy(ctx); err != nil {
		m.log.Warn("session: destroy the sandbox", "chat", a.ChatID, "error", err)
		return fmt.Errorf("session: destroy the sandbox: %w", err)
	}
	return nil
}
