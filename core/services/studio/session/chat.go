package session

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/buildtrace"
	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
)

// Message is what the user sends.
type Message struct {
	// To is where the answer goes, for a message with no Sender that a turn of
	// a messaging chat caused.
	To   *Destination
	Text string
	// Note is the text read from the files, which only the model gets, such
	// as a voice note's transcript or a document's text.
	Note string
	// Attachments are files saved already, such as those of a message that
	// waited for a turn.
	Attachments []Attachment
	Files       []Upload // stored in the chat folder before the turn starts
	// Media goes to the model as parts of this message when the harness can
	// take them. It is not stored: the files in Files are.
	Media []Media
	// Loop is set when a loop of the chat sends the message by itself.
	Loop *LoopMark
	// Directive is an instruction for the model that comes with this message
	// only, such as the text of a skill the person invoked. The model gets it
	// before the message; the transcript does not keep it.
	Directive string
	// Invoked is the command the person used, kept with the message in the
	// transcript (Entry.Invoked).
	Invoked *Invocation
	// Sender is who wrote the message, for a message a messaging connection
	// delivered. The transcript keeps it with the line (Entry.Sender).
	Sender *Sender
	// Thread is the block of earlier thread messages that Directive carries,
	// for display. A turn that starts with it stores it as a RoleThread line
	// before the message; ThreadLines is how many lines it holds and ThreadCut
	// whether older ones were left out. The model gets Directive and nothing
	// else of it.
	Thread      string
	ThreadLines int
	ThreadCut   bool
	// Typed says the owner of a messaging chat typed the message at the web UI.
	// A message the server sends by itself never has it.
	Typed bool
	// Report marks the result of a sub-agent that the server brings to its
	// parent chat.
	Report bool
	// SetBy is set on a message that a loop, a wait or a sub-agent of a
	// messaging chat sends by itself (see SetBy). Only the server sets it.
	SetBy *SetBy
	// WebOnly marks the lines of a turn that answers on the web page alone
	// (see Entry.WebOnly). The service sets it from where the turn answers.
	WebOnly bool
	// Goal marks a message the server sends by itself to go on with the
	// chat's goal. The transcript keeps it as a RoleGoal line of kind
	// GoalLineContinue whose Rev is GoalTurn, so it never reads as typed by
	// the person; the model gets Text as a user message.
	Goal     bool
	GoalTurn int
	// Resume makes the turn go on from where the last one failed. The
	// transcript and the model's own state are not touched: the model gets
	// ResumePrompt as a message of the host, which the transcript does not
	// keep. Any waiting text of Text goes first, as a message of the person.
	Resume bool
	// HostNote is a note of the host that only the model gets, after any
	// words of Text. The transcript does not keep it. A message with only a
	// HostNote starts a turn that answers the note, as Resume does.
	HostNote string
}

// ResumePrompt is what the model gets when a failed turn goes on. The model
// has the transcript of the failed turn, with the failure noted at its end.
const ResumePrompt = resumeHead +
	"If the last step did not finish, do that step again, then finish the request.)"

// resumeHead starts every note that makes a failed or interrupted turn go on.
const resumeHead = "(System note: your last request stopped on an error before it finished. " +
	"Go on from where you stopped. Keep what you already did and do not repeat a tool call that has a result. "

// withDirective puts the directive of a message before the text the model gets.
func withDirective(directive, text string) string {
	if directive == "" {
		return text
	}
	if text == "" {
		return directive
	}
	return directive + "\n\n" + text
}

// Upload is one file that came with a message.
type Upload struct {
	Name string
	Body io.Reader
}

// Fixed texts of error events and of the checkpoint. They never carry the
// text of an internal error.
const (
	reasonAgent = "The agent stopped because of an error."
	reasonPanic = "The agent stopped because of an internal error."
	// ReasonNotAllowed and ReasonQuota tell the user why the model refused.
	ReasonNotAllowed = "The model refused the request: you are not allowed to use it."
	ReasonQuota      = "The model refused the request: your quota is used up or the server is busy."
	reasonTranscript = "The transcript could not be saved."
	reasonSave       = "The chat could not be saved."
	reasonRefresh    = "The files you attached are not in the sandbox yet."
	reasonCheckpoint = "The changes of this turn could not be saved."
	maxPaths         = 200
	checkpointLimit  = 5 * time.Minute
)

// Chat is one conversation. A chat is in one of four states:
//
//	idle      no turn; Send starts one
//	running   a turn runs; Send injects, Stop interrupts
//	renaming  SetTitle moves the chat folder; Send waits
//	closed    Close was called; Open on the same ID reopens it
type Chat struct {
	m  *Manager
	id string
	// accMu guards the access of the chat: the actor (with ChatID, fenced
	// for an agent with a folder) and the view of the sandbox. Open replaces
	// it when the access resolved for the turn differs (see syncAccess).
	accMu       sync.RWMutex
	acc         Access
	harnessView workspace.View // the view that the harness prompt names
	dir         string
	turnCtx     context.Context // the context of the running turn; under mu

	mu       sync.Mutex
	rec      ChatRecord
	hs       HarnessSession
	closed   bool
	running  bool
	renaming chan struct{} // non-nil while SetTitle runs; closed at its end
	done     chan struct{} // closed when the running turn loop ends
	stopped  bool          // Stop was called in the running turn
	// webOnly marks the lines of the running turn (see Entry.WebOnly). It
	// keeps the value of the last turn until the next one starts.
	webOnly  atomic.Bool
	cancel   context.CancelFunc
	pending  []string // messages that arrived when the turn was ending
	swapping bool     // the harness is being swapped inside the turn; under mu
	// injectMu keeps a swap from closing a harness while send injects into it.
	injectMu sync.RWMutex
	turn     int
	text     strings.Builder // assistant text of the turn, not yet stored
	// The text is saved while it streams (see partial.go): when it was last
	// saved, how long it was then, and whether the store holds a copy now.
	partialAt    time.Time
	partialLen   int
	partialSaved bool
	// The reasoning of the current step, not yet stored. It stops growing at
	// MaxReasoningBytes (reasonCut). reasonFirst is the time of its first
	// delta.
	reason      strings.Builder
	reasonCut   bool
	reasonFirst time.Time

	evMu sync.RWMutex // emit and Events read; reopen replaces the bus
	bus  *eventBus
	// endMu orders the end of a turn: turn_end is emitted before the next
	// turn can emit turn_start.
	endMu sync.Mutex

	// turnBlock is the TurnTools.Context of the turn that runs. hostMu guards it.
	turnBlock string
	// startMu makes one caller start the harness of a chat that has none.
	startMu sync.Mutex
	// summarized says that the harness started with the end of the transcript
	// in its system prompt instead of a saved state; turnSeq is the sequence
	// number of the first transcript line of the message that starts the
	// running turn, or 0. mu guards both.
	summarized bool
	turnSeq    int64
	// carried are the messages of the running turn that the transcript holds
	// apart from the one that started it: those that waited for the chat. mu
	// guards it.
	carried []string
	// releasedState is the hash of the harness state the chat held when it
	// released it. mu guards it.
	releasedState [sha256.Size]byte
	// filesSeen is the TurnTools.Files the model read last, in front of a
	// message. It is empty when the model's context holds no list: a new
	// harness that started without its saved history, a compaction or a
	// clear. hostMu guards it.
	filesSeen string
	// hostMu guards host, the host-side tools of the chat (see applyChatTools).
	hostMu sync.Mutex
	host   hostTools

	// cardMu guards cards, the tool cards that wait for their tool_end event.
	cardMu sync.Mutex
	cards  []pendingCard

	vmMu    sync.Mutex // the sandbox: create, resume, suspend, destroy
	vm      vmState
	lastUse atomic.Int64
	tmu     sync.Mutex
	timer   *time.Timer

	persistMu sync.Mutex // one record write at a time, so an old copy never wins
	// released is true while rec.HarnessState is dropped from memory (a
	// closed chat). The state is in the store; persist keeps it there.
	released bool
	// stateSeq counts the changes of rec.HarnessState; savedSeq is the count
	// that the store has.
	stateSeq, savedSeq int
}

type vmState struct {
	sb          sandbox.Sandbox
	busy        int // tool calls in flight
	unsupported bool
}

func newChat(m *Manager, x Access, rec ChatRecord) *Chat {
	c := &Chat{
		m: m, id: rec.ID, acc: x, rec: rec,
		dir: m.chatDir(rec.ID), turn: rec.Turns, bus: newEventBus(),
	}
	c.lastUse.Store(time.Now().UnixNano())
	return c
}

// idleForClose reports whether the chat is open, has no turn and was last used
// more than d ago.
func (c *Chat) idleForClose(d time.Duration) bool {
	c.mu.Lock()
	busy := c.closed || c.running || c.swapping || len(c.pending) > 0
	c.mu.Unlock()
	return !busy && time.Since(time.Unix(0, c.lastUse.Load())) > d
}

// access returns the actor of the chat, the owner's actor (no chat ID and no
// fence: the person's uploads and renames, in the chat folder only) and the
// view of the chat.
func (c *Chat) access() (actor, user workspace.Actor, view workspace.View) {
	c.accMu.RLock()
	defer c.accMu.RUnlock()
	return c.acc.Actor(), c.acc.Owner(), c.acc.View()
}

// TurnView is the view the chat holds now: the folders its turn and its
// tools were given. The host compares it with the grants after an owner took
// access away, to stop a turn that still holds a folder it lost.
func (c *Chat) TurnView() workspace.View {
	_, _, v := c.access()
	return v
}

// place is the place of the chat's access: how its tools name its files.
func (c *Chat) place() Place {
	c.accMu.RLock()
	defer c.accMu.RUnlock()
	return c.acc.Place()
}

// modelText is the text the model of this chat gets for an entry.
func (c *Chat) modelText(e Entry) string { return ModelTextIn(e, c.place()) }

func (c *Chat) principal() string {
	c.accMu.RLock()
	defer c.accMu.RUnlock()
	return c.acc.actor.Principal
}

// Events returns the channel of live events. A consumer that falls behind
// loses text events: the oldest go first, past a ring of 512. It loses
// reasoning events the same way, past a ring of 2048 of their own. Under a backlog
// of more than 10,000 events it loses tool_start and tool_end events too.
// turn_start, checkpoint, turn_end and error are never dropped. Close closes
// the channel. The transcript is the durable record: see History.
func (c *Chat) Events() <-chan Event {
	c.evMu.RLock()
	defer c.evMu.RUnlock()
	return c.bus.ch
}

// ModelEvents returns a sink for this call's events. Capture the current
// queue: a chat reopens with a new one, which must not receive late events.
func (c *Chat) ModelEvents() func(Event) {
	c.evMu.RLock()
	b := c.bus
	c.evMu.RUnlock()
	return b.push
}

// emit queues an event. It never blocks. The caller must not hold c.mu.
func (c *Chat) emit(e Event) {
	if e.Turn == 0 {
		c.mu.Lock()
		e.Turn = c.turn
		c.mu.Unlock()
	}
	c.evMu.RLock()
	b := c.bus
	c.evMu.RUnlock()
	b.push(e)
}

func (c *Chat) appendEntry(ctx context.Context, e Entry) int64 {
	e.WebOnly = e.WebOnly || c.webOnly.Load()
	seq, err := c.m.o.Store.AppendEntry(ctx, c.id, e)
	if err != nil {
		c.m.log.Error("session: append entry", "chat", c.id, "error", err)
		c.emit(Event{Kind: KindError, Text: reasonTranscript})
		return 0
	}
	return seq
}

// persist stores the chat record. It returns the store's error: the caller
// decides what a failed save means. The in-memory record stays the newest, so
// a later persist retries the same data.
func (c *Chat) persist(ctx context.Context) error {
	c.persistMu.Lock()
	defer c.persistMu.Unlock()
	c.mu.Lock()
	rec := c.rec
	rec.Updated = time.Now().UTC()
	released := c.released
	seq := c.stateSeq
	c.mu.Unlock()
	if released {
		// A closed chat holds no harness state; do not overwrite the stored one.
		cur, err := c.m.o.Store.GetChat(ctx, c.principal(), c.id)
		if err != nil {
			return fmt.Errorf("session: save the chat: %w", err)
		}
		// Only the time is ours: another frontend may have changed the rest.
		cur.Updated = rec.Updated
		rec = cur
	}
	if err := c.m.o.Store.UpdateChat(ctx, rec); err != nil {
		c.m.log.Error("session: update chat", "chat", c.id, "error", err)
		return fmt.Errorf("session: save the chat: %w", err)
	}
	c.mu.Lock()
	c.rec.Updated = rec.Updated
	if !released {
		c.savedSeq = seq
	}
	c.mu.Unlock()
	return nil
}

func (c *Chat) snapshot() *sandbox.SnapshotRef {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec.Snapshot == nil {
		return nil
	}
	s := *c.rec.Snapshot
	return &s
}

// setSnapshot stores the reference of a suspended sandbox. When it returns an
// error the reference is not saved: the caller must keep the sandbox live and
// try again, or the snapshot would be lost on a restart.
func (c *Chat) setSnapshot(s *sandbox.SnapshotRef) error {
	c.mu.Lock()
	old := c.rec.Snapshot
	c.rec.Snapshot = s
	c.mu.Unlock()
	if err := c.persist(context.Background()); err != nil {
		c.mu.Lock()
		c.rec.Snapshot = old
		c.mu.Unlock()
		return err
	}
	return nil
}

func (c *Chat) isRunning() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running || c.renaming != nil
}

// startHarness starts the harness from the saved state. A state that the
// harness cannot read, or a missing state in a chat that has a transcript,
// starts a fresh session with the transcript in the system prompt.
func (c *Chat) startHarness(ctx context.Context) error {
	return c.startHarnessWith(ctx, true)
}

func (c *Chat) harness() HarnessSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hs
}

// primed says whether the chat holds the host tools of an earlier build.
func (c *Chat) primed() bool {
	c.hostMu.Lock()
	defer c.hostMu.Unlock()
	return c.host.fp != ""
}

// ensureHarness starts the harness of a chat that has none. When ctx ends
// while the tools are built, nothing starts and it returns the error of ctx.
//
// A chat that ran a turn holds the host tools of that turn, and its next turn
// asks the hook again before the model runs, so a start does not wait on the
// hook a second time: the hook lists the tools of every MCP server and add-on.
func (c *Chat) ensureHarness(ctx context.Context) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if c.harness() != nil {
		return nil
	}
	began := time.Now()
	traced, trace := buildtrace.With(ctx)
	if !c.primed() {
		if err := c.primeChatTools(traced); err != nil {
			return err
		}
	}
	built := time.Now()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.startHarnessWith(ctx, false); err != nil {
		return err
	}
	c.logSlow("session: started the harness of a chat", began, trace,
		"tools_ms", built.Sub(began).Milliseconds(), "harness_ms", time.Since(built).Milliseconds())
	return nil
}

// slowStart is the time over which a build of the tools or a start of the
// harness is worth an info line.
const slowStart = time.Second

// logSlow logs how long a step that began at began took, with the sources
// that the build of the tools asked.
func (c *Chat) logSlow(msg string, began time.Time, trace *buildtrace.Trace, args ...any) {
	total := time.Since(began)
	args = append([]any{"chat", c.id, "total_ms", total.Milliseconds()}, args...)
	if sources := trace.String(); sources != "" {
		args = append(args, "sources", sources)
	}
	if total >= slowStart {
		c.m.log.Info(msg, args...)
		return
	}
	c.m.log.Debug(msg, args...)
}

// startHarnessWith is startHarness. With prime false the harness starts with
// the host tools the chat already holds, and the ChatTools hook is not asked:
// the turn asks it anyway (applyChatTools) and restarts the harness only when
// the tools changed.
func (c *Chat) startHarnessWith(ctx context.Context, prime bool) error {
	if prime {
		if err := c.primeChatTools(ctx); err != nil {
			return err
		}
	}
	c.mu.Lock()
	rec := c.rec
	c.mu.Unlock()
	prompt := c.m.o.SystemPrompt
	if prompt != "" {
		prompt += "\n\n"
	}
	c.accMu.Lock()
	view := c.acc.View()
	c.harnessView = view
	c.accMu.Unlock()
	prompt += LayoutPrompt(view, PromptScope(view))
	c.hostMu.Lock()
	turnPrompt := c.host.prompt
	c.hostMu.Unlock()
	// The six sandbox tools exist only when there is a sandbox to run them in;
	// without one they could only answer "cannot run commands".
	tools := c.hostWrappers()
	if c.m.o.Sandbox != nil {
		tools = append(NewTools(c.acquireCreate), tools...)
	}
	actor, _, _ := c.access()
	env := HarnessEnv{
		SystemPrompt: prompt,
		TurnPrompt:   turnPrompt,
		Tools:        c.guardTools(tools),
		Resume:       rec.HarnessState,
		Dir:          c.dir,
		Emit:         c.onHarnessEvent,
		Actor:        actor,
	}
	if c.m.o.Trace != nil {
		env.Trace = c.traceSink
	}
	if c.m.o.Inputs != nil {
		env.Inputs = c.m.o.Inputs(actor)
	}
	var hs HarnessSession
	var err error
	if len(env.Resume) > 0 {
		if hs, err = c.m.o.Harness.Start(ctx, env); err != nil {
			c.m.log.Warn("session: the harness cannot read its saved state", "chat", c.id, "error", err)
			env.Resume = nil
		}
	}
	summarized := hs == nil
	if hs == nil {
		// The new session has no history that names the files.
		c.forgetFiles()
		if sum := c.summary(ctx); sum != "" {
			env.SystemPrompt += "\n\nThe conversation so far, from the transcript:\n" + sum
		}
		if hs, err = c.m.o.Harness.Start(ctx, env); err != nil {
			return fmt.Errorf("session: start the harness: %w", err)
		}
	}
	c.mu.Lock()
	c.hs, c.summarized = hs, summarized
	c.mu.Unlock()
	return nil
}

// traceSink is HarnessEnv.Trace. The sink holds the turn that runs now: its
// report can arrive when a later turn runs. A request that no turn makes,
// such as a compaction between turns, is not recorded.
func (c *Chat) traceSink() func(TraceStep) {
	c.mu.Lock()
	turn, running := c.turn, c.turnCtx != nil
	c.mu.Unlock()
	if !running || c.m.o.Tracing != nil && !c.m.o.Tracing(c.id) {
		return nil
	}
	principal := c.principal()
	return func(step TraceStep) { c.m.o.Trace(principal, c.id, turn, step) }
}

// summary renders the end of the transcript as plain text, at most 8 KiB.
// Checkpoints and reasoning are left out: the model never sees reasoning. The
// part before the last "context cleared" entry is left out too.
func (c *Chat) summary(ctx context.Context) string {
	es, err := c.History(ctx)
	if err != nil || len(es) == 0 {
		return ""
	}
	// The message of the running turn goes to the model by itself.
	es = c.dropCarried(c.beforeTurnMessage(SinceCleared(es)))
	// The messages of add-ons that no turn has read go with the next one.
	unread := map[int64]bool{}
	for _, e := range UnreadAddonMessages(es) {
		unread[e.Seq] = true
	}
	var lines []string
	size := 0
	for _, e := range slices.Backward(es) {
		if unread[e.Seq] || (!ModelRole(e.Role) && (e.Role != RoleGoal || e.Note != GoalLineContinue)) {
			continue
		}
		l := e.Role + ": " + CapText(c.modelText(e), 1000)
		if size += len(l) + 1; size > 8<<10 {
			break
		}
		lines = append(lines, l)
	}
	slices.Reverse(lines) // collected newest first
	return strings.Join(lines, "\n")
}

// unsentNote marks the checkpoint of a turn whose message never reached the
// harness: it was stopped, or failed, before that.
const unsentNote = "unsent"

// beforeTurnMessage cuts es before the message that starts the running turn.
func (c *Chat) beforeTurnMessage(es []Entry) []Entry {
	c.mu.Lock()
	seq := c.turnSeq
	c.mu.Unlock()
	if seq == 0 {
		return es
	}
	if i := slices.IndexFunc(es, func(e Entry) bool { return e.Seq >= seq }); i >= 0 {
		return es[:i]
	}
	return es
}

// unsentTexts are the messages of the last turns that the model never got
// (see Unsent). A harness that resumes from its saved state does not hold
// them, so they go with the next message.
func (c *Chat) unsentTexts(ctx context.Context) []string {
	var (
		es  []Entry
		err error
	)
	if t, ok := c.m.o.Store.(TailStore); ok {
		es, err = t.LastEntries(ctx, c.id, unreadScan)
	} else {
		es, err = c.History(ctx)
	}
	if err != nil {
		c.m.log.Warn("session: could not read the messages that the model has not got", "chat", c.id, "error", err)
		return nil
	}
	var out []string
	for _, e := range c.dropCarried(Unsent(c.beforeTurnMessage(es))) {
		out = append(out, c.entryText(e))
	}
	return out
}

// entryText is the text the model gets for a message of the transcript.
func (c *Chat) entryText(e Entry) string {
	switch e.Role {
	case RoleUser:
		return c.modelText(e)
	case RoleAddon:
		return AddonText(e)
	}
	return e.Text
}

// dropCarried returns es without the messages that the running turn carries,
// so that the model does not get them twice.
func (c *Chat) dropCarried(es []Entry) []Entry {
	c.mu.Lock()
	carried := slices.Clone(c.carried)
	c.mu.Unlock()
	if len(carried) == 0 {
		return es
	}
	out := slices.Clone(es)
	// Newest first: an older message with the same words stays.
	for i := len(out) - 1; i >= 0 && len(carried) > 0; i-- {
		if r := out[i].Role; r != RoleUser && r != RoleThread && r != RoleAddon {
			continue
		}
		text := c.entryText(out[i])
		// A message with a command carries its instructions first.
		j := slices.IndexFunc(carried, func(s string) bool { return s == text || strings.HasSuffix(s, "\n\n"+text) })
		if j >= 0 {
			carried = slices.Delete(carried, j, j+1)
			out = slices.Delete(out, i, i+1)
		}
	}
	return out
}

// Unsent returns the messages at the end of the transcript es that the model
// never got, oldest first: the checkpoint of their turn says so, or the turn
// has none because its process died before the model answered. A model state
// that is rebuilt from a transcript must leave them out, because the next
// turn sends them.
func Unsent(es []Entry) []Entry {
	// Newest first. lines are those of the turn being read: a turn's
	// checkpoint follows them, so it is read first and says what they are.
	var (
		out   []Entry
		lines []Entry
		ended bool // a checkpoint was read
	)
	take := func(after int) {
		for _, e := range lines {
			if e.Turn > after {
				out = append(out, e)
			}
		}
		lines = nil
	}
scan:
	for _, e := range slices.Backward(es) {
		switch e.Role {
		case RoleCheckpoint:
			// Lines after the last checkpoint are of a turn that died only
			// when they name a later turn: a message queued at the end of
			// that turn can land after its checkpoint.
			after := -1
			if !ended {
				after = e.Turn
			}
			take(after)
			ended = true
			if e.Note != unsentNote {
				break scan
			}
		case RoleUser, RoleThread, RoleAddon:
			lines = append(lines, e)
		case RoleAssistant, RoleTool, RoleReasoning, RoleToolIntent:
			if !ended {
				return nil // the turn that died had got somewhere
			}
			// The answer of an earlier turn, which has no checkpoint: a
			// copy of a chat drops them.
			take(e.Turn)
			break scan
		case RoleCleared, RoleCompacted:
			break scan
		}
	}
	take(-1)
	slices.Reverse(out)
	return out
}

// reopen revives a closed chat. With start false the harness is left to the
// next turn.
func (c *Chat) reopen(ctx context.Context, start bool) error {
	c.mu.Lock()
	if !c.closed {
		c.mu.Unlock()
		return nil
	}
	released := c.released
	c.mu.Unlock()
	if released {
		// Close dropped the harness state from memory: load it again.
		rec, err := c.m.o.Store.GetChat(ctx, c.principal(), c.id)
		if err != nil {
			return err
		}
		// The whole record: another frontend may have run turns since.
		c.mu.Lock()
		// Another writer replaced the history (an edit, a clear, a turn on
		// another frontend): it may not hold the list of files the model read.
		replaced := sha256.Sum256(rec.HarnessState) != c.releasedState
		c.rec, c.released, c.turn = rec, false, rec.Turns
		c.mu.Unlock()
		if replaced {
			c.forgetFiles()
		}
	}
	if start {
		if err := c.ensureHarness(ctx); err != nil {
			return err
		}
	}
	c.evMu.Lock()
	c.bus = newEventBus()
	c.evMu.Unlock()
	c.mu.Lock()
	c.closed = false
	c.mu.Unlock()
	return nil
}

// onHarnessEvent receives the events of the harness: text, tool calls and
// errors. The chat stores the transcript from them and adds the events of the
// turn itself.
func (c *Chat) onHarnessEvent(e Event) {
	ctx := context.Background()
	c.mu.Lock()
	turn := c.turn
	c.mu.Unlock()
	e.Turn = turn
	e.Change = nil // the chat alone emits checkpoints
	switch e.Kind {
	case KindReasoning:
		if e.Text == "" {
			return
		}
		e.Tool = nil
		c.addReasoning(ctx, turn, e.Text)
	case KindText:
		c.flushReasoning(ctx, turn)
		c.mu.Lock()
		c.text.WriteString(e.Text)
		save, partial := c.partialDueLocked(time.Now())
		c.mu.Unlock()
		if save {
			c.savePartial(ctx, turn, partial)
		}
	case KindToolStart:
		e.Tool = capTool(e.Tool)
		c.flushReasoning(ctx, turn)
		c.flushText(ctx, turn)
	case KindToolProgress:
		if len(e.IDs) != 1 || e.IDs[0] == "" || e.Tool == nil {
			return
		}
		// Ephemeral: do not flush text, attach a card or append a transcript line.
		e = NewToolProgress(e.IDs[0], e.Tool.Progress)
		e.Turn = turn
	case KindToolEnd:
		e.Tool = capTool(e.Tool)
		if e.Tool != nil {
			if e.Tool.OK {
				var as string
				e.Tool.Card, as = c.takeCard(e.Tool.Name, e.Tool.Output)
				if as != "" {
					e.Tool.Name = as
				}
			}
			e.Tool.Seq = c.appendEntry(ctx, Entry{Turn: turn, Role: RoleTool, Card: e.Tool.Card, Text: e.Tool.Name + ": " + e.Tool.Summary + "\n" + e.Tool.Output})
		}
	case KindError:
		// An error event carries one of the fixed reasons, never the text
		// of an internal error.
		e.Text = fixedReason(e.Text)
		// The structured cause is the chat's to set: a harness cannot.
		e.Code, e.Model, e.Retry, e.Detail, e.Backend = "", "", 0, "", ""
		e.Tool = nil
		// Only the chat knows whether an error ended the turn; a harness
		// cannot claim it.
		e.Fatal = false
		c.flushReasoning(ctx, turn)
	case KindCompacted:
		// Only the token counts travel; the transcript keeps every message.
		e.Text, e.Tool = "", nil
		// The summary may have dropped the list of files.
		c.forgetFiles()
	case KindPaused:
		// Only the step limit travels.
		e.Text, e.Tool, e.Before, e.After = "", nil, 0, 0
		c.flushReasoning(ctx, turn)
	default:
		return // turn_start, checkpoint and turn_end belong to the chat
	}
	c.emit(e)
}

// Limits of a tool event, as documented on ToolEvent.
const (
	maxSummary = 200
	maxOutput  = 2048
)

// capTool returns a copy of t with the documented limits applied, so that no
// harness can put long text in an event.
func capTool(t *ToolEvent) *ToolEvent {
	if t == nil {
		return nil
	}
	cp := *t
	cp.Card = nil // only a host tool sets a card, through the chat
	cp.Seq = 0    // only the chat knows the entry of a call
	cp.Name = CapText(cp.Name, maxSummary)
	cp.Summary = CapText(cp.Summary, maxSummary)
	cp.Output = CapText(cp.Output, maxOutput)
	return &cp
}

// fixedReason returns text when it is one of the fixed reasons, or one of the
// reasons that reasonFor builds from an error without quoting it, and the
// generic reason otherwise.
func fixedReason(text string) string {
	switch text {
	case reasonAgent, reasonPanic, reasonTranscript, reasonSave, reasonRefresh, reasonCheckpoint, ReasonNotAllowed, ReasonQuota:
		return text
	}
	if strings.HasPrefix(text, reasonContextPrefix) || strings.HasPrefix(text, reasonModelFailedPrefix) || strings.HasPrefix(text, reasonUnknownToolPrefix) || strings.HasPrefix(text, reasonToolSchemaPrefix) {
		return text
	}
	return reasonAgent
}

// Marks the model client puts in the error of a refused request, so that the
// loop can tell the user why without showing the text of an internal error.
const (
	MarkNotAllowed = "[studio:not-allowed]"
	MarkQuota      = "[studio:quota]"
)

const (
	reasonContextPrefix     = "The model's context window is too small"
	reasonModelFailedPrefix = "The model failed"
	reasonUnknownToolPrefix = "The model called a tool that is not available"
	reasonToolSchemaPrefix  = "The model refused a tool"
)

var (
	numberRe     = regexp.MustCompile(`\d{3,}`)
	httpStatusRe = regexp.MustCompile(`HTTP (\d{3})`)
)

var toolNameRe = regexp.MustCompile(`selected tool ([A-Za-z0-9_.:-]{1,64}) not found`)

// unknownToolReason says that the model called a tool the chat does not offer.
// When two connectors offer one tool name, the second is offered under the
// connector's name, so the hint names that rule.
func unknownToolReason(msg string) string {
	reason := reasonUnknownToolPrefix
	if m := toolNameRe.FindStringSubmatch(msg); m != nil {
		reason += " (" + m[1] + ")"
	}
	return reason + ". A tool that two connectors both offer is offered as <connector>__<tool>. Try again, or switch the extra connectors off."
}

// contextReason explains that the built-in tools and the conversation do not
// fit the model's context window, and by how much when the error says.
func contextReason(msg string) string {
	reason := reasonContextPrefix + " for the built-in tools and this conversation."
	nums := numberRe.FindAllString(msg, -1)
	if len(nums) >= 2 {
		hi, lo := 0, 0
		for i, n := range nums {
			v, err := strconv.Atoi(n)
			if err != nil {
				continue
			}
			if i == 0 || v > hi {
				hi = v
			}
			if i == 0 || v < lo {
				lo = v
			}
		}
		if hi > lo {
			reason = reasonContextPrefix + " for the built-in tools and this conversation: it is about " + strconv.Itoa(hi-lo) + " tokens short."
		}
	}
	return reason + " Use a model with a larger context window, or switch some tools off."
}

// addReasoning buffers a reasoning delta. Answer text that is still buffered
// is stored first, so the entries keep the order of the events.
func (c *Chat) addReasoning(ctx context.Context, turn int, delta string) {
	c.mu.Lock()
	pending := c.text.Len() > 0
	c.mu.Unlock()
	if pending {
		c.flushText(ctx, turn)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reason.Len() == 0 && !c.reasonCut {
		c.reasonFirst = time.Now()
	}
	if c.reasonCut {
		return
	}
	if room := MaxReasoningBytes - len(reasoningCut); c.reason.Len()+len(delta) > room {
		c.reason.WriteString(CapText(delta, room-c.reason.Len()))
		c.reasonCut = true
		return
	}
	c.reason.WriteString(delta)
}

const reasoningCut = "…"

// flushReasoning stores the reasoning of the step, when there is any. A store
// error is logged and dropped: reasoning never fails a turn.
func (c *Chat) flushReasoning(ctx context.Context, turn int) {
	c.mu.Lock()
	t, cut, first := c.reason.String(), c.reasonCut, c.reasonFirst
	c.reason.Reset()
	c.reasonCut = false
	c.mu.Unlock()
	if strings.TrimSpace(t) == "" {
		return
	}
	if cut {
		t += reasoningCut
	}
	dur := max(time.Since(first), time.Millisecond)
	e := Entry{Turn: turn, Role: RoleReasoning, Text: t, Dur: dur, WebOnly: c.webOnly.Load()}
	if _, err := c.m.o.Store.AppendEntry(ctx, c.id, e); err != nil {
		c.m.log.Error("session: append reasoning entry", "chat", c.id, "error", err)
	}
}

func (c *Chat) flushText(ctx context.Context, turn int) {
	c.mu.Lock()
	t := c.text.String()
	c.text.Reset()
	c.mu.Unlock()
	if strings.TrimSpace(t) != "" {
		c.appendEntry(ctx, Entry{Turn: turn, Role: RoleAssistant, Text: t})
	}
	c.clearPartial(ctx)
}

// History returns the whole transcript.
func (c *Chat) History(ctx context.Context) ([]Entry, error) {
	var all []Entry
	var after int64
	for {
		page, err := c.m.o.Store.Entries(ctx, c.id, after, 500)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 500 {
			return all, nil
		}
		after = page[len(page)-1].Seq
	}
}

// Send starts a turn, or injects the message into the running one. Uploads
// are stored in the chat folder before the turn starts; a message with files
// is refused with ErrTurnRunning while a turn runs.
func (c *Chat) Send(ctx context.Context, msg Message) error { return c.send(ctx, msg, false) }

// send is Send. logged is true when the message is in the transcript already.
func (c *Chat) send(ctx context.Context, msg Message, logged bool) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" && msg.Note == "" && len(msg.Files) == 0 && len(msg.Attachments) == 0 && msg.Directive == "" && !msg.Resume && msg.HostNote == "" {
		return fmt.Errorf("%w: empty message", ErrInvalid)
	}
	if (msg.Resume || msg.HostNote != "") && !logged && text == "" && msg.Note == "" && len(msg.Files) == 0 && len(msg.Attachments) == 0 {
		// Nothing of the person's goes in the transcript: the turn goes on
		// from it as it is.
		logged = true
	}
	entry := Entry{Role: RoleUser, Text: text, Note: msg.Note, Attachments: msg.Attachments, Loop: msg.Loop, Invoked: msg.Invoked, Sender: msg.Sender.Shown()}
	if msg.Goal {
		entry = Entry{Role: RoleGoal, Text: text, Note: GoalLineContinue, Rev: int64(msg.GoalTurn)}
	}
	entry.WebOnly = msg.WebOnly
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return ErrClosed
		}
		ch := c.renaming
		if ch == nil {
			break
		}
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if c.running {
		if msg.Resume || msg.HostNote != "" {
			c.mu.Unlock()
			return fmt.Errorf("%w: a turn is running", ErrTurnRunning)
		}
		if c.stopped {
			// Stop was called and the turn has not ended: a message would be
			// queued and then dropped.
			c.mu.Unlock()
			return fmt.Errorf("%w: the turn is stopping", ErrTurnRunning)
		}
		if c.pendingFullLocked(len(msg.Text) + len(msg.Note)) {
			// Refused before the message reaches the transcript, so a retry
			// does not log it twice.
			c.mu.Unlock()
			return fmt.Errorf("%w: too many messages are waiting for the turn", ErrTurnRunning)
		}
		hs, turn, swapping := c.hs, c.turn, c.swapping
		if hs == nil || swapping {
			// The harness is being swapped: queue the message for the next
			// turn, which runs on the new harness.
			c.mu.Unlock()
			if len(msg.Files) > 0 {
				return fmt.Errorf("%w: files can be sent when the turn has ended", ErrTurnRunning)
			}
			if !logged {
				entry.Turn = turn
				c.appendEntry(ctx, entry)
			}
			return c.queueLogged(ctx, msg, withDirective(msg.Directive, c.modelText(entry)))
		}
		// Taken under mu, so a swap that starts later waits for this inject.
		c.injectMu.RLock()
		c.mu.Unlock()
		if len(msg.Files) > 0 {
			c.injectMu.RUnlock()
			return fmt.Errorf("%w: files can be sent when the turn has ended", ErrTurnRunning)
		}
		if !logged {
			entry.Turn = turn
			c.appendEntry(ctx, entry)
		}
		err := hs.Inject(withDirective(msg.Directive, c.modelText(entry)))
		c.injectMu.RUnlock()
		if !errors.Is(err, ErrNoTurn) {
			return err
		}
		// The turn is ending. Queue the message for the next one, or start
		// it here when the turn has ended meanwhile.
		return c.queueLogged(ctx, msg, withDirective(msg.Directive, c.modelText(entry)))
	}
	// Reserve the turn, then store the files without the lock. Messages that a
	// stopped turn left queued go first.
	carried := c.pending
	c.pending = nil
	c.running, c.stopped = true, false
	c.done = make(chan struct{})
	done := c.done
	c.mu.Unlock()

	saved, err := c.saveUploads(ctx, msg.Files)
	if err != nil {
		c.mu.Lock()
		c.endLoopLocked(done)
		c.pending = append(carried, c.pending...)
		c.mu.Unlock()
		return err
	}
	if len(saved) > 0 {
		c.emit(Event{Kind: KindFiles})
	}
	// The transcript keeps the words and the files apart; the model gets
	// them together, as it always has.
	entry.Attachments = append(slices.Clip(entry.Attachments), saved...)
	// The text that a death cut off goes into the transcript first, before the
	// message of this turn (or, for a resume, before the model goes on).
	cut, history := c.settleCut(ctx, msg.Resume)
	// After the cut text, which belongs to the turn before this one.
	c.webOnly.Store(msg.WebOnly)
	// Read before this turn's message is stored, which ends the unread ones.
	posted := c.unreadAddonTexts(ctx)
	parts := append(carried, withDirective(msg.Directive, c.modelText(entry)))
	if msg.Resume {
		if text == "" && msg.Note == "" && len(msg.Attachments) == 0 && len(saved) == 0 {
			parts = carried // no words of the person; only the note below
		}
		parts = append(parts, resumeText(UnresolvedIntents(history), cut))
	}
	if msg.HostNote != "" {
		if text == "" && msg.Note == "" && len(msg.Attachments) == 0 && len(saved) == 0 {
			parts = carried
		}
		parts = append(parts, msg.HostNote)
	}
	full := strings.Join(append(posted, parts...), "\n\n")
	// What the transcript holds already and this turn sends.
	inTranscript := append(slices.Clone(posted), carried...)
	if logged {
		inTranscript = append(inTranscript, withDirective(msg.Directive, c.modelText(entry)))
	}
	c.mu.Lock()
	c.carried = inTranscript
	c.mu.Unlock()
	if !logged {
		entry.Turn = c.turnNow() + 1
		if msg.Thread != "" {
			// Before the message, so the transcript reads in the order the
			// model did: the thread, then the words that addressed the bot.
			th := Entry{Turn: entry.Turn, Role: RoleThread, Text: msg.Thread, Rev: int64(msg.ThreadLines)}
			if msg.ThreadCut {
				th.Note = ThreadCut
			}
			c.startsTurn(c.appendEntry(ctx, th))
		}
		c.startsTurn(c.appendEntry(ctx, entry))
	}
	c.m.wg.Add(1)
	go c.loop(full, len(saved) > 0, msg.Media, done)
	return nil
}

// startsTurn records the first transcript line of the message that starts
// the running turn.
func (c *Chat) startsTurn(seq int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turnSeq == 0 {
		c.turnSeq = seq
	}
}

// Limits of the queue of messages that wait for the next turn. The queue only
// fills while a turn ends or the harness swaps, so a full one means a client
// that sends faster than the chat can take.
const (
	maxPendingMessages = 32
	maxPendingBytes    = 256 << 10
)

// pendingFullLocked says whether a message of n more bytes does not fit in the
// queue. The caller holds c.mu.
func (c *Chat) pendingFullLocked(n int) bool {
	if len(c.pending) >= maxPendingMessages {
		return true
	}
	total := n
	for _, p := range c.pending {
		total += len(p)
	}
	return total > maxPendingBytes
}

// queueLogged queues text, which is in the transcript already, for the next
// turn of the running loop, or starts it when the turn has ended meanwhile.
// When the turn was stopped, or the queue filled up since Send checked it, the
// message waits for the turn to end and starts the next one: it was accepted
// into the transcript, so it must not be refused any more.
func (c *Chat) queueLogged(ctx context.Context, msg Message, text string) error {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return c.send(ctx, msg, true)
	}
	if c.stopped || c.pendingFullLocked(len(text)) {
		done := c.done
		c.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		return c.send(ctx, msg, true)
	}
	c.pending = append(c.pending, text)
	c.mu.Unlock()
	return nil
}

// Attach stores files in the chat folder and returns them as attachments of
// a message that the caller sends. It works while a turn runs: the files are
// in the workspace at once, and the model reads them by path when the message
// reaches it.
func (c *Chat) Attach(ctx context.Context, files []Upload) ([]Attachment, error) {
	saved, err := c.saveUploads(ctx, files)
	if err != nil {
		return nil, err
	}
	if len(saved) > 0 {
		c.emit(Event{Kind: KindFiles})
	}
	return saved, nil
}

// TurnNumber is the number of the turn that runs, or of the last one.
func (c *Chat) TurnNumber() int { return c.turnNow() }

func (c *Chat) turnNow() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turn
}

// endLoopLocked ends the running state. The caller holds c.mu.
func (c *Chat) endLoopLocked(done chan struct{}) {
	c.running, c.cancel = false, nil
	close(done)
}

// loop runs the turn, then the messages that arrived while it was ending.
// The chat leaves the running state before turn_end is emitted, so a consumer
// that sees turn_end can call SetTitle or Send at once. endMu keeps the next
// turn_start behind that turn_end.
func (c *Chat) loop(text string, refresh bool, media []Media, done chan struct{}) {
	defer c.m.wg.Done()
	for {
		n := c.guardedTurn(text, refresh, media)
		media = nil
		c.mu.Lock()
		more := len(c.pending) > 0 && !c.closed && !c.stopped
		if more {
			c.carried = c.pending
			text, c.pending, refresh = strings.Join(c.pending, "\n\n"), nil, false
		} else {
			c.endLoopLocked(done)
		}
		c.endMu.Lock()
		c.mu.Unlock()
		if f := c.m.beforeTurnEnd; f != nil {
			f()
		}
		c.emit(Event{Kind: KindTurnEnd, Turn: n})
		c.endMu.Unlock()
		c.touch()
		if !more {
			return
		}
	}
}

// guardedTurn is runTurn with a guard around it. A panic outside the harness
// and the tools (those have guards of their own) would end the process, since
// the loop runs in its own goroutine. Here it ends one turn: the stack goes to
// the log only, the turn is recorded as failed with a plain reason, and the
// other chats go on.
func (c *Chat) guardedTurn(text string, refresh bool, media []Media) (n int) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		c.mu.Lock()
		n = c.turn
		c.mu.Unlock()
		c.m.log.Error("session: a turn panicked", "chat", c.id, "turn", n, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
		f := Failure{Code: CodeAgent, Reason: reasonPanic}
		c.emit(Event{Kind: KindError, Turn: n, Text: f.Reason, Code: f.Code, Fatal: true})
		c.appendEntry(context.Background(), FailureEntry(n, f))
	}()
	return c.runTurn(text, refresh, media)
}

// runTurn runs one turn up to and including its checkpoint event, and returns
// the turn number. The loop emits turn_end.
func (c *Chat) runTurn(text string, refresh bool, media []Media) int {
	c.mu.Lock()
	c.turn++
	n := c.turn
	ctx, cancel := context.WithCancel(c.m.ctx)
	c.cancel, c.turnCtx = cancel, ctx
	hs := c.hs
	skip := c.stopped
	c.mu.Unlock()
	c.clearCards()
	defer func() {
		cancel()
		c.clearCards()
		c.mu.Lock()
		c.turnCtx = nil
		c.mu.Unlock()
	}()

	// The start of the harness runs before ProductScope: it has a scope of
	// its own while it builds the tools.
	base := ctx
	if f := c.m.o.ProductScope; f != nil {
		c.accMu.RLock()
		x := c.acc
		c.accMu.RUnlock()
		var closeScope func()
		ctx, closeScope = f(ctx, x)
		defer closeScope()
		c.mu.Lock()
		c.turnCtx = ctx
		c.mu.Unlock()
	}

	c.endMu.Lock()
	c.emit(Event{Kind: KindTurnStart, Turn: n})
	c.endMu.Unlock()
	note := ""
	var turnErr error
	// failure is why the turn ended, when an error ended it.
	var failure *Failure
	// A chat opened with OpenDeferred has no harness yet. Stop ends the
	// context, so it also ends the wait here.
	if !skip {
		turnErr = c.ensureHarness(base)
		hs = c.harness()
	}
	if !skip && turnErr == nil {
		var hookRefresh bool
		note, hookRefresh, turnErr = c.applyChatTools(ctx, text)
		c.mu.Lock()
		hs = c.hs // a changed set of tools restarted the harness
		c.mu.Unlock()
		// The files that the prompt block names changed. Make the sandbox see
		// them, as it sees an upload.
		refresh = refresh || hookRefresh
	}
	if refresh && !skip && turnErr == nil && ctx.Err() == nil {
		if err := c.refresh(ctx); err != nil {
			c.m.log.Warn("session: refresh before the turn", "chat", c.id, "error", err)
			c.emit(Event{Kind: KindError, Turn: n, Text: reasonRefresh})
		}
	}
	// sent says that the harness got the message, so its state holds it.
	sent := false
	if !skip && (hs != nil || turnErr != nil) {
		toModel := text
		c.mu.Lock()
		resumed := hs != nil && !c.summarized
		c.mu.Unlock()
		if resumed && turnErr == nil {
			toModel = strings.Join(append(c.unsentTexts(ctx), toModel), "\n\n")
		}
		if note != "" {
			// The note is for the model only: the transcript keeps the user's words.
			toModel = "(System note: " + note + ")\n\n" + toModel
		}
		c.hostMu.Lock()
		block := c.turnBlock
		c.hostMu.Unlock()
		if block != "" {
			// Text the product fetched for this turn only. The user's words
			// stay in the transcript; the block is not stored.
			toModel = block + "\n\n" + toModel
		}
		err := turnErr
		if err == nil {
			sent = ctx.Err() == nil
			err = safeSend(ctx, hs, toModel, media, c.m.log)
		}
		c.mu.Lock()
		stopped := c.stopped
		c.mu.Unlock()
		if err != nil && !(stopped && (errors.Is(err, context.Canceled) || ctx.Err() != nil)) {
			c.m.log.Error("session: the harness failed", "chat", c.id, "turn", n, "error", err)
			f := Classify(err)
			failure = &f
			c.emit(Event{Kind: KindError, Turn: n, Text: f.Reason, Code: f.Code, Model: f.Model, Retry: f.RetryAfter, Detail: f.Detail, Backend: f.Backend, Fatal: true})
		}
	}
	c.flushReasoning(context.Background(), n)
	c.flushText(context.Background(), n)
	if failure != nil {
		// After the words and the steps of the turn: a reload reads the same
		// transcript, with the reason at its end.
		c.appendEntry(context.Background(), FailureEntry(n, *failure))
	}

	ch := c.checkpoint(n, text)
	end := Entry{Turn: n, Role: RoleCheckpoint, Rev: ch.Rev, Text: strings.Join(ch.Paths, "\n")}
	// A budget refusal is final. Do not prepend that request to a new
	// message after the user changes tools or the administrator raises the limit.
	if !sent && (failure == nil || failure.Code != CodeToolBudget) {
		end.Note = unsentNote
	}
	c.appendEntry(context.Background(), end)
	// The turn count advances with every turn, so that a restart never
	// numbers a turn twice. The state stays the old one when Export fails.
	c.mu.Lock()
	c.rec.Turns, c.turnSeq, c.carried = n, 0, nil
	c.mu.Unlock()
	if hs != nil {
		if state, err := hs.Export(); err != nil {
			c.m.log.Error("session: export the harness state", "chat", c.id, "error", err)
		} else {
			c.mu.Lock()
			c.rec.HarnessState = state
			c.stateSeq++
			c.mu.Unlock()
		}
	}
	if err := c.persist(context.Background()); err != nil {
		c.emit(Event{Kind: KindError, Turn: n, Text: reasonSave})
	}
	c.emit(Event{Kind: KindCheckpoint, Turn: n, Change: &ch})
	if ch.Rev != 0 {
		c.emit(Event{Kind: KindFiles, Turn: n})
	}
	return n
}

// checkpoint commits the turn's changes, when the chat has a live sandbox.
func (c *Chat) checkpoint(n int, text string) ChangeEvent {
	c.vmMu.Lock()
	defer c.vmMu.Unlock()
	if c.vm.sb == nil {
		return ChangeEvent{}
	}
	first := strings.SplitN(text, "\n", 2)[0]
	if strings.HasPrefix(text, resumeHead) {
		first = "go on after an error"
	}
	title := fmt.Sprintf("Turn %d: %s", n, CapText(first, 60))
	ctx, cancel := context.WithTimeout(context.Background(), checkpointLimit)
	defer cancel()
	sweepTemp(ctx, c.vm.sb)
	cs, conflicts, err := c.vm.sb.Checkpoint(ctx, title)
	if err != nil {
		c.m.log.Error("session: checkpoint", "chat", c.id, "turn", n, "error", err)
		return ChangeEvent{Err: reasonCheckpoint}
	}
	seen := map[string]bool{}
	var paths []string
	for _, op := range cs.Ops {
		for _, p := range []string{op.NewPath, op.OldPath} {
			if p != "" && !seen[p] && len(paths) < maxPaths {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	return ChangeEvent{Rev: cs.Rev, Paths: paths, Conflicts: conflicts}
}

// Stop interrupts the running turn and waits until it has ended. The turn
// still checkpoints, so partial work is kept and can be undone. Messages that
// are queued for the next turn are in the transcript, so they stay queued and
// go to the model with the next message.
func (c *Chat) Stop(ctx context.Context) error {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return nil
	}
	c.stopped = true
	cancel, done, hs := c.cancel, c.done, c.hs
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if hs != nil {
		_ = hs.Interrupt()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops the turn, closes the harness and the event channel. The chat
// stays stored; its sandbox follows the idle rule. Open with the same ID
// opens it again.
func (c *Chat) Close() error { return c.close(context.Background()) }

// close is Close. ctx bounds the wait for the running turn.
func (c *Chat) close(ctx context.Context) error {
	// Mark the chat closed first, so that no Send starts a turn while Close
	// waits for the running one.
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	sctx, cancel := context.WithTimeout(ctx, checkpointLimit+time.Minute)
	defer cancel()
	stopErr := c.Stop(sctx)
	c.mu.Lock()
	hs := c.hs
	c.hs = nil
	c.mu.Unlock()
	var err error
	if hs != nil {
		err = hs.Close()
	}
	// A turn leaves the running state, which ends the wait in Stop, before it
	// announces its end. Wait for the announcement: the bus drops what is
	// pushed after it is closed, and a consumer that never sees the end of
	// the turn leaves it claimed.
	c.endMu.Lock()
	c.endMu.Unlock() //nolint:staticcheck // an empty critical section is the wait
	c.evMu.RLock()
	b := c.bus
	c.evMu.RUnlock()
	b.close()
	c.releaseMemory(ctx)
	return errors.Join(stopErr, err)
}

// saveUploads stores the files in the chat folder and returns them as
// attachments.
func (c *Chat) saveUploads(ctx context.Context, files []Upload) ([]Attachment, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if c.m.o.Workspace == nil {
		return nil, ErrNoWorkspace
	}
	folder, err := c.ensureFolder(ctx)
	if err != nil {
		return nil, err
	}
	actor, user, _ := c.access()
	home := HomePath(actor.Principal)
	var out []Attachment
	for _, f := range files {
		if f.Body == nil {
			return nil, fmt.Errorf("%w: file %q has no body", ErrInvalid, f.Name)
		}
		name := path.Base(strings.ReplaceAll(f.Name, "\\", "/"))
		if name == "." || name == "/" || name == ".." {
			name = "file"
		}
		n, err := c.m.o.Workspace.Put(ctx, user, ChatsPath(actor.Principal)+"/"+folder+"/"+name, f.Body, workspace.PutOptions{})
		if err != nil {
			return nil, fmt.Errorf("session: store %q: %w", name, err)
		}
		out = append(out, Attachment{
			Path: strings.TrimPrefix(n.Path, home), Name: n.Name, Size: n.Size, Mime: MimeOf(n.Name), Version: n.Version,
		})
	}
	return out, nil
}

// ensureFolder creates the chat folder on first use and returns its name. A
// chat whose folder name was taken for its work folder (reserveFolder) gets
// the folder under that name.
func (c *Chat) ensureFolder(ctx context.Context) (string, error) {
	name, err := c.reserveFolder(ctx)
	if err != nil {
		return "", err
	}
	actor, user, _ := c.access()
	dir := ChatsPath(actor.Principal) + "/" + name
	c.m.layoutMu.Lock()
	defer c.m.layoutMu.Unlock()
	if err := mkdirOnce(ctx, c.m.o.Workspace, user, dir); err != nil {
		return "", err
	}
	return name, nil
}

// reserveFolder gives the chat the name of its folder, without making the
// folder, and returns it: the work folder that the note of a turn names lives in it,
// and is made when something is saved there. A name that a folder or another
// recent chat of the user has is taken.
func (c *Chat) reserveFolder(ctx context.Context) (string, error) {
	c.m.layoutMu.Lock()
	defer c.m.layoutMu.Unlock()
	c.mu.Lock()
	rec := c.rec
	c.mu.Unlock()
	if rec.Folder != "" {
		return rec.Folder, nil
	}
	taken, err := c.folderTaken(ctx, "")
	if err != nil {
		return "", err
	}
	name, err := uniqueName(FolderName(rec.Created, rec.Title), "-", taken)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.rec.Folder = name
	c.mu.Unlock()
	// The folder name stays in memory when the save fails; the save at the end
	// of the turn stores it.
	_ = c.persist(ctx)
	return name, nil
}

// maxFolderPeers is how many recent chats of the user a new folder name is
// checked against. A chat takes its name at its first turn, so a chat that
// could have the same name (same day, same title) is a recent one.
const maxFolderPeers = 200

// folderTaken returns the check of uniqueName for a chat folder name: a
// folder of that name exists, or another recent chat of the user holds the
// name for a folder it has not made yet. keep is a name that is free anyway
// (the chat's own name, on a rename).
func (c *Chat) folderTaken(ctx context.Context, keep string) (func(string) (bool, error), error) {
	actor, user, _ := c.access()
	chats := ChatsPath(actor.Principal)
	peers, err := c.m.o.Store.ListChats(ctx, actor.Principal, ChatCursor{}, maxFolderPeers)
	if err != nil {
		return nil, err
	}
	held := map[string]bool{}
	for _, p := range peers {
		if p.ID != c.id && p.Folder != "" {
			held[workspace.FoldName(p.Folder)] = true
		}
	}
	return func(n string) (bool, error) {
		if n == keep {
			return false, nil
		}
		if held[workspace.FoldName(n)] {
			return true, nil
		}
		_, err := c.m.o.Workspace.Stat(ctx, user, chats+"/"+n)
		if errors.Is(err, workspace.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}, nil
}

// mkdirOnce makes the folder dir and its parents when dir is missing. A
// folder that is there is left as it is, so a second call changes nothing.
func mkdirOnce(ctx context.Context, ws workspace.Store, a workspace.Actor, dir string) error {
	n, err := ws.Stat(ctx, a, dir)
	switch {
	case err == nil && n.Kind == workspace.KindDir:
		return nil
	case err == nil:
		return fmt.Errorf("%w: %s is not a folder", workspace.ErrExists, dir)
	case !errors.Is(err, workspace.ErrNotFound):
		return err
	}
	if _, err := ws.Mkdir(ctx, a, dir); err != nil && !errors.Is(err, workspace.ErrExists) {
		return err
	}
	return nil
}

// EnsureWorkFolder makes the work folder of a chat (workfiles.Folder) of
// principal when it is missing, as the user a: a tool calls it before the
// chat saves its first working file. It does nothing for a chat with no
// folder name, and nothing the second time.
func EnsureWorkFolder(ctx context.Context, ws workspace.Store, a workspace.Actor, principal, chatFolder string) error {
	if ws == nil || chatFolder == "" || !validPrincipal(principal) {
		return nil
	}
	return mkdirOnce(ctx, ws, a, HomePath(principal)+workfiles.Folder(chatFolder))
}

// workFolderBlock is the prompt block about the work folder of the chat, and
// the line of the turn's note that names the folder. Both are "" when the chat
// has no files, or its folder cannot be named this turn, or it has no folder
// name and reserve is false.
func (c *Chat) workFolderBlock(ctx context.Context, reserve bool) (block, note string) {
	if c.m.o.Workspace == nil {
		return "", ""
	}
	if !reserve {
		c.mu.Lock()
		name := c.rec.Folder
		c.mu.Unlock()
		if name == "" {
			return "", ""
		}
		return c.workPrompt(name)
	}
	name, err := c.reserveFolder(ctx)
	if err != nil {
		c.m.log.Warn("session: no work folder this turn", "chat", c.id, "error", err)
		return "", ""
	}
	return c.workPrompt(name)
}

// workPrompt names the work folder by the chat's view: in a scoped chat the
// chat folder is its own mount, at /workspace/chat, and the block names it.
// Otherwise the folder carries the chat's title, so the note names it and the
// block stays the same for every chat.
func (c *Chat) workPrompt(name string) (block, note string) {
	_, _, view := c.access()
	if p := NewPlace(view); p.Scoped() {
		return workfiles.ScopedPrompt(p.PrimaryWritable()), ""
	}
	return workfiles.Prompt, workfiles.Note(workfiles.GuestFolder(name))
}

// SetTitle renames the chat and, when the chat folder exists, the folder. It
// returns ErrTurnRunning while a turn runs. When the chat has a sandbox, the
// sandbox is refreshed so that it sees the new folder name: its processes end.
func (c *Chat) SetTitle(ctx context.Context, title string) error {
	title = CleanTitle(title)
	if title == "" {
		return fmt.Errorf("%w: empty title", ErrInvalid)
	}
	c.mu.Lock()
	switch {
	case c.closed:
		c.mu.Unlock()
		return ErrClosed
	case c.running || c.renaming != nil:
		c.mu.Unlock()
		return ErrTurnRunning
	}
	c.renaming = make(chan struct{})
	ch := c.renaming
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.renaming = nil
		c.mu.Unlock()
		close(ch)
	}()

	c.mu.Lock()
	old, created := c.rec.Folder, c.rec.Created
	c.mu.Unlock()
	// A folder made before the ASCII form keeps its name: renaming it would
	// move files that a chat, a trigger or the user may name by path. Only a
	// folder in the new form follows the title.
	if base := FolderName(created, title); old != "" && isSlugFolder(old) && !strings.EqualFold(base, old) {
		if err := c.renameFolder(ctx, old, base); err != nil {
			return err
		}
		c.emit(Event{Kind: KindFiles})
	}
	c.mu.Lock()
	c.rec.Title = title
	c.mu.Unlock()
	return c.persist(ctx)
}

// renameFolder moves the chat folder old to a free name that starts with
// base. It commits what the sandbox wrote under the old name first, and
// refreshes the sandbox afterwards so that it sees the new name.
func (c *Chat) renameFolder(ctx context.Context, old, base string) error {
	if c.m.o.Workspace == nil {
		return nil
	}
	sb, release, err := c.acquire(ctx, false)
	if err != nil {
		return err
	}
	if sb != nil {
		defer release()
		sweepTemp(ctx, sb)
		if _, _, err := sb.Checkpoint(ctx, "Rename chat folder"); err != nil {
			return fmt.Errorf("session: save the sandbox before the rename: %w", err)
		}
	}
	actor, user, _ := c.access()
	chats := ChatsPath(actor.Principal)
	c.m.layoutMu.Lock()
	taken, err := c.folderTaken(ctx, old)
	var name string
	if err == nil {
		name, err = uniqueName(base, "-", taken)
	}
	if err == nil && name != old {
		_, err = c.m.o.Workspace.Move(ctx, user, chats+"/"+old, chats+"/"+name)
		// A name kept for a work folder that was never made moves by itself.
		if errors.Is(err, workspace.ErrNotFound) {
			err = nil
		}
	}
	c.m.layoutMu.Unlock()
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.rec.Folder = name
	c.mu.Unlock()
	if sb != nil {
		if err := sb.Refresh(ctx); err != nil {
			c.m.log.Warn("session: refresh after the rename", "chat", c.id, "error", err)
		}
	}
	return nil
}

// sweepTemp removes the temporary files that an interrupted write left in the
// guest, so that no checkpoint commits one. Its errors are ignored: the
// checkpoint still runs.
func sweepTemp(ctx context.Context, sb sandbox.Sandbox) {
	sctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	p, err := sb.Exec(sctx, sandbox.Cmd{Args: []string{"find", ".", "-name", tempPrefix + "*", "-type", "f", "-delete"}, Dir: GuestRoot})
	if err == nil {
		_, _ = p.Wait()
	}
}

// stopTimer stops the idle timer, if one is armed.
func (c *Chat) stopTimer() {
	c.tmu.Lock()
	defer c.tmu.Unlock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

// safeSend runs hs.Send and turns a panic into an error, so that a bug in a
// harness ends one turn and not the process.
func safeSend(ctx context.Context, hs HarnessSession, text string, media []Media, log *slog.Logger) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("session: the harness panicked", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			err = errors.New("the harness panicked")
		}
	}()
	if ms, ok := hs.(MediaSession); ok && len(media) > 0 {
		return ms.SendMedia(ctx, text, media)
	}
	return hs.Send(ctx, text)
}

// guardTools makes a panic in a tool an error result, so that the harness
// goes on and the process lives.
func (c *Chat) guardTools(tools []Tool) []Tool {
	log := c.m.log
	out := make([]Tool, len(tools))
	for i, tool := range tools {
		run := tool.Run
		name, readOnly := tool.Name, tool.ReadOnly || ReadOnlyTool(tool.Name)
		tool.Run = func(ctx context.Context, args json.RawMessage) (res string, err error) {
			defer func() {
				if r := recover(); r != nil {
					log.Error("session: a tool panicked", "tool", name, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
					c.emit(Event{Kind: KindError, Text: reasonAgent})
					res, err = "", errors.New("the tool failed")
				}
			}()
			// Whatever context the harness passes, Stop must end the tool:
			// bind it to the context of the turn.
			c.mu.Lock()
			tctx := c.turnCtx
			c.mu.Unlock()
			if tctx == nil {
				tctx = c.m.ctx
			}
			// The harness context carries none of the product state of the turn
			// (see Options.ProductScope), so a tool would not see it. Lend the
			// values of the turn to the tool.
			rctx, cancel := context.WithCancel(turnValues{Context: ctx, turn: tctx})
			defer cancel()
			defer context.AfterFunc(tctx, cancel)()
			if !readOnly {
				// Before the call: a restart that cuts it leaves this line without a
				// result, and the resume says the outcome is not known.
				c.noteIntent(rctx, name, args)
			}
			return run(rctx, args)
		}
		out[i] = tool
	}
	return out
}

// releaseMemory drops what a closed chat does not need: the harness state (it is in
// the store) and the event bus. A stuck bus would otherwise keep its 512-slot
// channel for as long as the manager lives. The state stays in memory when it
// cannot be saved.
func (c *Chat) releaseMemory(ctx context.Context) {
	c.mu.Lock()
	dirty := c.stateSeq != c.savedSeq
	c.mu.Unlock()
	if dirty && c.persist(ctx) != nil {
		return
	}
	c.mu.Lock()
	c.releasedState = sha256.Sum256(c.rec.HarnessState)
	c.rec.HarnessState, c.released = nil, true
	c.mu.Unlock()
	c.evMu.Lock()
	c.bus = closedBus()
	c.evMu.Unlock()
}

// turnValues is a context whose values fall back to those of the turn: the
// product state ProductScope attached, which the harness does not pass on.
// Deadline and cancellation stay those of the embedded context.
type turnValues struct {
	context.Context
	turn context.Context
}

func (t turnValues) Value(key any) any {
	if v := t.Context.Value(key); v != nil {
		return v
	}
	return t.turn.Value(key)
}
