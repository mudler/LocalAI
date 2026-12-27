package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/buildtrace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
)

// TurnTools are the host-side tools a product adds to a chat for one turn.
type TurnTools struct {
	// Tools run on the host, not in the sandbox. They are added to the six
	// sandbox tools.
	Tools []Tool
	// Note is one line for the model at the start of the turn, for example
	// "unavailable this turn: github (cannot connect)". It is not stored as a
	// user message.
	Note string
	// Prompt is a block added to the system prompt for this turn, for example
	// an index of skills. It goes after the product's SystemPrompt. A changed
	// Prompt restarts the harness from its saved state, as a changed set of
	// tools does; an unchanged one does not. It is cut at 48 KiB on a line
	// boundary. When ChatTools fails, the turn has no Prompt.
	Prompt string
	// RefreshKey is opaque. The sandbox of a chat is refreshed before a turn
	// when the key differs from the key of the turn before and both are not
	// empty: the guest then sees the files that changed in the workspace, and
	// its processes end. Set it to a value that changes only when the files
	// that Prompt names changed. A turn whose hook failed, was stopped, or
	// returned an empty key keeps the previous key. The first turn of a chat
	// that was opened again never refreshes.
	RefreshKey string
	// WorkFolder asks the chat to steer the model to its work folder: the
	// prompt gets workfiles.Prompt, the same for every chat, and the note of
	// each turn names the folder (workfiles.Note); a scoped chat's prompt gets
	// workfiles.ScopedPrompt. The chat takes the name of its chat folder for
	// it when it has none yet. The folders are made when something is saved
	// there, so a chat that saves nothing leaves no folder behind.
	WorkFolder bool
	// Context is text for this turn only. The model reads it in front of the
	// user's message; it is not stored as a user message and it is not part of
	// Prompt, so a text that changes with each message does not restart the
	// harness. The product wraps it as data it does not trust. It is cut at
	// MaxTurnContext bytes on a line boundary.
	Context string
	// Files lists the files of the conversation. The model reads it in front
	// of the user's message of a turn when it differs from the list it read
	// last, and not in the prompt: the list changes at most turns that write a
	// file, and a changed prompt would make a backend with a prompt cache read
	// the whole conversation again.
	Files string
}

// noFilesNow tells the model that the files it read about are gone.
const noFilesNow = "There are no files in this conversation now."

// FilesOpen and FilesClose bound the list of files in front of a message.
const (
	FilesOpen  = "<conversation-files>\n"
	FilesClose = "\n</conversation-files>"
)

// forgetFiles makes the next turn give the list of files again: the model's
// context no longer holds the one it read.
func (c *Chat) forgetFiles() {
	c.hostMu.Lock()
	c.filesSeen = ""
	c.hostMu.Unlock()
}

// MaxTurnContext is how much of TurnTools.Context the model gets.
const MaxTurnContext = 8 << 10

type turnMessageKey struct{}

// TurnMessage is the message the turn answers, for the ChatTools hook of that
// turn. It is empty outside a turn. A hook that fetches text for the turn
// (TurnTools.Context) reads it here.
func TurnMessage(ctx context.Context) string {
	s, _ := ctx.Value(turnMessageKey{}).(string)
	return s
}

// WithTurnMessage returns a context that carries the message of a turn, as the
// session gives it to the ChatTools hook. The session sets it itself; a spec
// of a hook sets it to call the hook as a turn would.
func WithTurnMessage(ctx context.Context, message string) context.Context {
	return context.WithValue(ctx, turnMessageKey{}, message)
}

// capContext cuts a turn context at MaxTurnContext on a line boundary.
func capContext(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= MaxTurnContext {
		return s
	}
	cut := s[:MaxTurnContext]
	if i := strings.LastIndexByte(cut, '\n'); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimSpace(strings.ToValidUTF8(cut, ""))
}

const (
	// maxNoteLen is how much of a Note the model gets.
	maxNoteLen = 400
	// maxPromptLen is how much of a Prompt the model gets. The full admin
	// prompt of an assistant that has no compact one carries every recipe
	// inline and is over 32 KiB, so the limit leaves room above it. It was
	// 48 KiB until the recipe install_image_lora took the inline prompt to
	// about 50 KiB with the lines every chat adds.
	maxPromptLen = 56 << 10
	// noteChatToolsFailed is the note when the product's hook failed.
	noteChatToolsFailed = "connector tools are unavailable this turn."
)

var hostToolNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// sandboxToolNames are the names the six sandbox tools use.
var sandboxToolNames = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range NewTools(nil) {
		m[t.Name] = true
	}
	return m
}()

// hostTools is the set of host-side tools of a chat. The harness is started
// with stable wrappers that look the current closure up by name, so that a
// new closure for an unchanged tool needs no harness restart.
type hostTools struct {
	defs   []Tool          // what the running harness was started with (Run is a wrapper)
	cur    map[string]Tool // the closures of the current turn
	prompt string          // the TurnTools.Prompt that the running harness was started with
	fp     string          // fingerprint of defs and prompt
	key    string          // the last non-empty TurnTools.RefreshKey
}

// capPrompt cuts a prompt block to maxPromptLen bytes on a line boundary. A
// block whose first line is longer than the limit is cut on a rune boundary.
func capPrompt(s string, log *slog.Logger, chat string) string {
	return capPromptAt(s, maxPromptLen, log, chat)
}

// turnPrompt is the prompt block of tt, capped, with the block that names the
// work folder last when tt asks for it, and the line of the note that names
// the folder. reserve takes a folder name for a chat that has none; without
// it such a chat gets no block (opening a chat must not name its folder: only
// a turn does).
func (c *Chat) turnPrompt(ctx context.Context, tt TurnTools, reserve bool) (prompt, workNote string) {
	if !tt.WorkFolder {
		return capPrompt(tt.Prompt, c.m.log, c.id), ""
	}
	block, workNote := c.workFolderBlock(ctx, reserve)
	if block == "" {
		return capPrompt(tt.Prompt, c.m.log, c.id), ""
	}
	// The block goes last and is never the part that is cut.
	return strings.TrimSpace(capPromptAt(tt.Prompt, maxPromptLen-len(block)-2, c.m.log, c.id) + "\n\n" + block), workNote
}

// capPromptAt is capPrompt with a limit of n bytes.
func capPromptAt(s string, n int, log *slog.Logger, chat string) string {
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	if i := strings.LastIndexByte(cut, '\n'); i > 0 {
		cut = cut[:i]
	}
	cut = strings.ToValidUTF8(cut, "")
	log.Warn("session: the turn prompt is over the limit and was cut", "chat", chat, "bytes", len(s), "kept", len(cut))
	return cut
}

// fingerprint hashes the sorted names, descriptions and schemas of the tools
// and the prompt block.
func fingerprint(tools []Tool, prompt string) string {
	sorted := append([]Tool(nil), tools...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	h := sha256.New()
	for _, t := range sorted {
		_, _ = fmt.Fprintf(h, "%d:%s\n%d:%s\n%d:%s\n", len(t.Name), t.Name, len(t.Description), t.Description, len(t.Schema), t.Schema)
	}
	_, _ = fmt.Fprintf(h, "prompt\n%d:%s\n", len(prompt), prompt)
	return hex.EncodeToString(h.Sum(nil))
}

// acceptHostTools drops what the harness could not take: a name that collides
// with a tool of the session's own sandbox (only when the session has one) or
// with another host tool, a name the tool server refuses, a missing Run, a
// schema that is not a JSON object. Without a session sandbox the names are
// free: the product's own bash takes "bash".
func acceptHostTools(tools []Tool, log *slog.Logger, chat string, sandboxed bool) []Tool {
	var out []Tool
	seen := map[string]bool{}
	for _, tool := range tools {
		var schema map[string]any
		switch {
		case sandboxed && sandboxToolNames[tool.Name]:
			log.Warn("session: a host tool has the name of a sandbox tool and was dropped", "chat", chat, "tool", tool.Name)
		case !hostToolNameRE.MatchString(tool.Name) || tool.Run == nil:
			log.Warn("session: a host tool has no usable name or no Run and was dropped", "chat", chat)
		case seen[tool.Name]:
			log.Warn("session: two host tools have one name; the second was dropped", "chat", chat, "tool", tool.Name)
		case json.Unmarshal(tool.Schema, &schema) != nil || schema == nil:
			log.Warn("session: a host tool has a schema that is not an object and was dropped", "chat", chat, "tool", tool.Name)
		default:
			seen[tool.Name] = true
			out = append(out, tool)
		}
	}
	return out
}

// oneLine makes a note a single line of bounded length.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxNoteLen {
		s = strings.ToValidUTF8(s[:maxNoteLen], "")
	}
	return s
}

// callChatTools runs the product's hook. A panic is an error.
func callChatTools(ctx context.Context, f func(context.Context, Access) (TurnTools, error), x Access, log *slog.Logger) (tt TurnTools, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("session: ChatTools panicked", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			tt, err = TurnTools{}, errors.New("ChatTools panicked")
		}
	}()
	return f(ctx, x)
}

// hostWrappers returns the tools the harness is started with for the current
// host tool set. Each looks the closure of the current turn up by name.
func (c *Chat) hostWrappers() []Tool {
	c.hostMu.Lock()
	defs := append([]Tool(nil), c.host.defs...)
	c.hostMu.Unlock()
	out := make([]Tool, len(defs))
	for i, d := range defs {
		name := d.Name
		d.Run = func(ctx context.Context, args json.RawMessage) (string, error) {
			c.hostMu.Lock()
			cur, ok := c.host.cur[name]
			c.hostMu.Unlock()
			if !ok {
				return "", errors.New("not granted")
			}
			slot := &cardSlot{}
			res, err := cur.Run(context.WithValue(ctx, cardSlotKey{}, slot), args)
			if err == nil {
				c.addPendingCard(name, res, slot.get(), slot.name())
			}
			return res, err
		}
		out[i] = d
	}
	return out
}

// mandatoryChatToolsError recognizes policy failures without coupling the session
// to the product that owns the policy. Wrapping must not make a failure optional.
func mandatoryChatToolsError(err error) bool {
	var mandatory interface{ Mandatory() bool }
	return errors.As(err, &mandatory) && mandatory.Mandatory()
}

// applyChatTools runs at the start of a turn. It asks the product for the host
// tools and the prompt block, remembers the closures for this turn, and
// restarts the harness from its saved state when the set of tools (names,
// descriptions, schemas) or the prompt block differs from the one the harness
// runs with. It returns the note for the model, and whether the turn must
// refresh the sandbox: the RefreshKey changed from a non-empty earlier key.
// A mandatory failure aborts the turn; optional failures retain the sandbox
// fallback. A stopped hook changes nothing and never asks for a refresh.
//
// The turn is already reserved (the chat is running), so nothing else changes
// the harness. A change that arrives while a turn runs is seen at the next turn.
func (c *Chat) applyChatTools(ctx context.Context, message string) (note string, refresh bool, policyErr error) {
	c.hostMu.Lock()
	c.turnBlock = ""
	c.hostMu.Unlock()
	f := c.m.o.ChatTools
	if f == nil {
		return "", false, nil
	}
	c.accMu.RLock()
	x := c.acc
	c.accMu.RUnlock()
	began := time.Now()
	traced, trace := buildtrace.With(context.WithValue(ctx, turnMessageKey{}, message))
	tt, err := callChatTools(traced, f, x, c.m.log)
	c.logSlow("session: built the tools of a turn", began, trace)
	if ctx.Err() != nil {
		// The turn was stopped while the hook ran. Its result is partial: keep
		// the state of the last turn, so that the next turn does not see a change.
		return "", false, nil
	}
	note = oneLine(tt.Note)
	var tools []Tool
	if err == nil {
		tools = acceptHostTools(tt.Tools, c.m.log, c.id, c.m.o.Sandbox != nil)
		if check := c.m.o.CheckTools; check != nil {
			c.mu.Lock()
			model, size := c.rec.Model, c.rec.Settings.ContextSize
			c.mu.Unlock()
			if err := check(model, size, tools); err != nil {
				return "", false, err
			}
		}
		c.hostMu.Lock()
		c.turnBlock = capContext(tt.Context)
		if tt.Files != c.filesSeen {
			files := tt.Files
			if files == "" {
				files = noFilesNow
			}
			c.turnBlock = strings.TrimSpace(FilesOpen + files + FilesClose + "\n\n" + c.turnBlock)
			c.filesSeen = tt.Files
		}
		c.hostMu.Unlock()
	}
	prompt := ""
	if err != nil {
		if mandatoryChatToolsError(err) {
			return "", false, err
		}
		c.m.log.Warn("session: ChatTools failed; the turn runs with the sandbox tools", "chat", c.id, "error", err)
		note = noteChatToolsFailed
	} else {
		var workNote string
		prompt, workNote = c.turnPrompt(ctx, tt, true)
		if workNote != "" {
			// The work folder is named here, not in the prompt, so that the
			// prompt of every chat is the same. It goes first and is not
			// counted against the product's note, so no cut loses it.
			note = strings.TrimSpace(workNote + " " + note)
		}
	}
	fp := fingerprint(tools, prompt)
	cur := make(map[string]Tool, len(tools))
	defs := make([]Tool, len(tools))
	for i, t := range tools {
		cur[t.Name] = t
		defs[i] = Tool{Name: t.Name, Description: t.Description, Schema: t.Schema, ReadOnly: t.ReadOnly}
	}
	c.hostMu.Lock()
	prev := c.host.fp
	if prev == "" { // no host tool has been set yet
		prev = fingerprint(nil, "")
	}
	changed := fp != prev
	if err == nil && tt.RefreshKey != "" {
		refresh = c.host.key != "" && tt.RefreshKey != c.host.key
		c.host.key = tt.RefreshKey
	}
	c.host.cur = cur
	if changed {
		c.host.defs, c.host.prompt, c.host.fp = defs, prompt, fp
	}
	c.hostMu.Unlock()
	if !changed {
		return note, refresh, nil
	}
	// Run the swap and the fallback to the end even when the turn is stopped:
	// stopping must not leave the chat without a harness.
	ctx = context.WithoutCancel(ctx)
	// A message that arrives during the swap is queued, not injected.
	c.mu.Lock()
	c.swapping = true
	c.mu.Unlock()
	c.injectMu.Lock()
	c.injectMu.Unlock() //nolint:staticcheck // barrier: waits for the injects in flight
	defer func() {
		c.mu.Lock()
		c.swapping = false
		c.mu.Unlock()
	}()
	if err := c.swapHarness(ctx); err != nil {
		c.m.log.Error("session: the harness did not restart with the new host tools", "chat", c.id, "error", err)
		// Go on without them; this ends the chat only if the plain restart fails too.
		c.hostMu.Lock()
		c.host.defs, c.host.cur, c.host.prompt, c.host.fp = nil, nil, "", fingerprint(nil, "")
		c.hostMu.Unlock()
		if err := c.restartHarness(ctx); err != nil {
			return note, false, nil
		}
		return noteChatToolsFailed, false, nil
	}
	return note, refresh, nil
}

// cardSlotKey is the context key of the slot that SetToolCard fills.
type cardSlotKey struct{}

// cardSlot holds the card that one host tool call set.
type cardSlot struct {
	mu    sync.Mutex
	card  *ToolCard
	files []ToolFile
	more  int
	as    string
}

func (s *cardSlot) set(c ToolCard) { s.mu.Lock(); s.card = &c; s.mu.Unlock() }

func (s *cardSlot) setAs(name string) { s.mu.Lock(); s.as = name; s.mu.Unlock() }

func (s *cardSlot) name() string { s.mu.Lock(); defer s.mu.Unlock(); return s.as }

func (s *cardSlot) setFiles(f []ToolFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files, s.more = append([]ToolFile(nil), f...), 0
	if len(s.files) > MaxToolFiles {
		s.files, s.more = s.files[:MaxToolFiles], len(s.files)-MaxToolFiles
	}
}

// get returns the card of the call: the one the tool set, with the files on
// it. Files and no card make a FilesCardKind card.
func (s *cardSlot) get() *ToolCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.files) == 0 {
		return s.card
	}
	var c ToolCard
	if s.card != nil {
		c = *s.card
	} else {
		var newest int64
		for _, f := range s.files {
			newest = max(newest, f.Rev)
		}
		c = ToolCard{Kind: FilesCardKind, ID: strconv.FormatInt(newest, 10)}
	}
	c.Files, c.FilesMore = s.files, s.more
	return &c
}

// SetToolAs is called by a host tool inside Run that runs another tool on its
// behalf, such as a tool search bridge. The tool entry of the call, and its
// tool_end event, then carry the name of the tool that ran instead of the name
// of the bridge, so the interface shows the call as the typed call it stands
// for. The name is 1 to 128 characters of [A-Za-z0-9_-]; any other is ignored.
// It is used only when Run returns no error.
func SetToolAs(ctx context.Context, name string) {
	if s, ok := ctx.Value(cardSlotKey{}).(*cardSlot); ok && validToolAs(name) {
		s.setAs(name)
	}
}

func validToolAs(name string) bool {
	if n := len(name); n < 1 || n > 128 {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

// SetToolCard is called by a host tool inside Run. It records the card for the
// call in progress: the chat puts it on the tool_end event and on the tool
// entry of that call. It does nothing outside a host tool's Run, and the card
// is used only when Run returns no error. A card whose Kind is not 1 to 32
// characters of [a-z0-9_], or whose ID is not 1 to 128 printable ASCII
// characters, is dropped and logged. A files_change card is the exception: its
// ID ends in a file path, so it may hold any UTF-8 text without control
// characters, up to 1048 bytes. The card is for the product's interface:
// the model never sees it and the tool text does not change.
func SetToolCard(ctx context.Context, c ToolCard) {
	if s, ok := ctx.Value(cardSlotKey{}).(*cardSlot); ok {
		s.set(c)
	}
}

// SetToolFiles is called by a host tool inside Run, like SetToolCard, to put
// the user's files that the call changed on its card. It keeps the card the
// tool sets with SetToolCard (before or after), so a call can say both who
// served it and what it changed. A later call replaces the files; the first
// MaxToolFiles are kept and the rest counted. Files with a bad path or op are
// dropped when the card is checked.
func SetToolFiles(ctx context.Context, files []ToolFile) {
	if s, ok := ctx.Value(cardSlotKey{}).(*cardSlot); ok {
		s.setFiles(files)
	}
}

// maxPendingCards bounds the cards that wait for their tool_end event.
const maxPendingCards = 64

// pendingCard is a successful host call whose tool_end event has not arrived
// yet. card is nil when the call set none (or a bad one): the slot still
// exists, so that the end of such a call cannot take the card of another call.
type pendingCard struct {
	name, output string
	card         *ToolCard
	as           string
}

// validCard tells whether c is within the documented limits.
func validCard(c ToolCard) bool {
	if n := len(c.Kind); n < 1 || n > 32 {
		return false
	}
	for i := 0; i < len(c.Kind); i++ {
		if b := c.Kind[i]; !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_') {
			return false
		}
	}
	if c.Kind == ChangeCardKind {
		return validChangeID(c.ID)
	}
	if n := len(c.ID); n < 1 || n > 128 {
		return false
	}
	for i := 0; i < len(c.ID); i++ {
		if b := c.ID[i]; b < 0x20 || b > 0x7e {
			return false
		}
	}
	return true
}

// maxChangeID bounds the ID of a files_change card: a revision, a colon and a
// path of at most maxToolFilePath bytes.
const maxChangeID = 24 + maxToolFilePath

// validChangeID checks the ID of a files_change card, "<rev>:<path>". It ends
// in the path of a file, which may hold any letter (an accent, a Chinese
// character) and be longer than the 128 ASCII characters other cards allow;
// with that limit such a change lost its Undo note. The ID stays valid UTF-8
// with no control character.
func validChangeID(id string) bool {
	if len(id) < 1 || len(id) > maxChangeID || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Limits of the app of a card.
const (
	maxAppServer = 200
	maxAppURI    = 2048
	maxAppInput  = 16 << 10
	maxAppResult = 256 << 10
)

// cleanCard returns a copy of c that is within the documented limits, and
// whether the card is valid at all. A card with an app whose reference is bad is
// invalid. An input or a result that is too long, or not JSON, is dropped and
// the app is marked cut: the reference is still of use.
func cleanCard(c ToolCard) (ToolCard, bool) {
	if !validCard(c) {
		return ToolCard{}, false
	}
	c.Files, c.FilesMore = cleanFiles(c.Files, c.FilesMore)
	classifyCard(&c)
	if c.App == nil {
		return c, true
	}
	a := *c.App
	if a.Server == "" || len(a.Server) > maxAppServer || len(a.Tool) > maxAppServer ||
		!strings.HasPrefix(a.ResourceURI, "ui://") || len(a.ResourceURI) > maxAppURI {
		return ToolCard{}, false
	}
	for _, r := range a.Server + a.Tool + a.ResourceURI {
		if r < 0x21 && r != ' ' || r == 0x7f {
			return ToolCard{}, false
		}
	}
	a.Visibility = append([]string(nil), a.Visibility...)
	if a.Input = bounded(a.Input, maxAppInput); a.Input == nil && c.App.Input != nil {
		a.Cut = true
	}
	if a.Result = bounded(a.Result, maxAppResult); a.Result == nil && c.App.Result != nil {
		a.Cut = true
	}
	c.App = &a
	return c, true
}

// classifyCard puts the kind of each file on a card: the interface shows a
// working file apart from what the user asked for, and reads the kind from
// the card instead of guessing it from the path.
func classifyCard(c *ToolCard) {
	for i := range c.Files {
		c.Files[i].Kind = workfiles.Kind(c.Files[i].Path)
	}
	c.FileKind = ""
	if c.Kind == ChangeCardKind {
		if _, p, ok := strings.Cut(c.ID, ":"); ok && p != "" {
			c.FileKind = workfiles.Kind(p)
		}
	}
}

// cleanFiles keeps the files of a card that have a usable path and op, at most
// MaxToolFiles. A dropped file is counted in more: the card still says that
// the call changed it.
func cleanFiles(in []ToolFile, more int) ([]ToolFile, int) {
	if len(in) == 0 {
		return nil, max(more, 0)
	}
	out := make([]ToolFile, 0, min(len(in), MaxToolFiles))
	for _, f := range in {
		ok := len(out) < MaxToolFiles && f.Path != "" && f.Path[0] == '/' && len(f.Path) <= maxToolFilePath &&
			utf8.ValidString(f.Path) && f.Rev > 0 &&
			(f.Op == ToolFileCreated || f.Op == ToolFileChanged || f.Op == ToolFileDeleted)
		for _, r := range f.Path {
			if r < 0x20 || r == 0x7f {
				ok = false
				break
			}
		}
		if !ok {
			more++
			continue
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		out = nil
	}
	return out, max(more, 0)
}

// bounded returns raw when it is valid JSON of at most max bytes, else nil.
func bounded(raw json.RawMessage, max int) json.RawMessage {
	if len(raw) == 0 || len(raw) > max || !json.Valid(raw) {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

// addPendingCard records a successful host tool call until the harness reports
// its end, with the card it set (nil when none). It logs a bad card without its
// contents and keeps the call with no card.
func (c *Chat) addPendingCard(name, output string, card *ToolCard, as string) {
	var keep *ToolCard
	if card != nil {
		if cp, ok := cleanCard(*card); ok {
			keep = &cp
		} else {
			c.m.log.Warn("session: a host tool set an invalid card and it was dropped", "chat", c.id, "tool", name)
		}
	}
	c.cardMu.Lock()
	defer c.cardMu.Unlock()
	if len(c.cards) >= maxPendingCards {
		c.cards = append(c.cards[:0], c.cards[1:]...)
	}
	c.cards = append(c.cards, pendingCard{name: name, output: CapText(output, maxOutput), card: keep, as: as})
}

// takeCard removes the pending call of a tool_end and returns its card (nil
// when the call set none): the first call whose name and capped output match,
// else the oldest call of that name.
func (c *Chat) takeCard(name, output string) (*ToolCard, string) {
	c.cardMu.Lock()
	defer c.cardMu.Unlock()
	pick := -1
	for i, p := range c.cards {
		if p.name != name {
			continue
		}
		if p.output == output {
			pick = i
			break
		}
		if pick < 0 {
			pick = i
		}
	}
	if pick < 0 {
		return nil, ""
	}
	card, as := c.cards[pick].card, c.cards[pick].as
	c.cards = append(c.cards[:pick], c.cards[pick+1:]...)
	return card, as
}

// clearCards forgets the pending cards, at the start and the end of a turn.
func (c *Chat) clearCards() {
	c.cardMu.Lock()
	c.cards = nil
	c.cardMu.Unlock()
}

// primeChatTools asks the ChatTools hook once before the harness starts, so a
// chat opens with its host tools and its first turn needs no restart. Mandatory
// failures prevent harness startup; optional failures are retried by the turn hook.
func (c *Chat) primeChatTools(ctx context.Context) error {
	f := c.m.o.ChatTools
	if f == nil {
		return nil
	}
	c.accMu.RLock()
	x := c.acc
	c.accMu.RUnlock()
	if scope := c.m.o.ProductScope; scope != nil {
		var closeScope func()
		ctx, closeScope = scope(ctx, x)
		defer closeScope()
	}
	tt, err := callChatTools(ctx, f, x, c.m.log)
	if mandatoryChatToolsError(err) {
		return err
	}
	if err != nil || ctx.Err() != nil {
		return nil
	}
	tools := acceptHostTools(tt.Tools, c.m.log, c.id, c.m.o.Sandbox != nil)
	prompt, _ := c.turnPrompt(ctx, tt, false)
	cur := make(map[string]Tool, len(tools))
	defs := make([]Tool, len(tools))
	for i, t := range tools {
		cur[t.Name] = t
		defs[i] = Tool{Name: t.Name, Description: t.Description, Schema: t.Schema, ReadOnly: t.ReadOnly}
	}
	c.hostMu.Lock()
	c.host.cur, c.host.defs, c.host.prompt, c.host.fp = cur, defs, prompt, fingerprint(tools, prompt)
	if tt.RefreshKey != "" {
		c.host.key = tt.RefreshKey
	}
	c.hostMu.Unlock()
	return nil
}
