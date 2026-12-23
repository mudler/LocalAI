package studiotest

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
	"github.com/sashabaranov/go-openai"
)

// ToolStep is one action of a scripted turn. Set one field.
type ToolStep struct {
	Say   string          // emit a text event
	Think string          // emit a reasoning event
	Tool  string          // call the host tool with this name ...
	Args  string          // ... with these JSON arguments
	Block <-chan struct{} // wait until the channel closes or the turn ends
	Err   error           // end the turn with this error
}

// ToolResult is what one scripted tool call returned.
type ToolResult struct {
	Chat string
	Tool string
	Out  string
	Err  error
}

// ToolHarness is a session.Harness whose turns are decided by Script, per chat
// and per message. It calls the host tools the chat was started with, so a test
// can drive tools such as spawn_agent and see what they returned.
type ToolHarness struct {
	// Polls makes a turn ask for pending input before each tool call, as nib
	// does before each model request. Set it before the first turn.
	Polls bool
	// Script returns the steps of the turn for this chat and message.
	Script func(a workspace.Actor, text string) []ToolStep
	// Compact, when set, makes the sessions compact on request
	// (session.Compactor): it returns the sizes, and the session then exports
	// the state {"compacted":true}. Nil: the sessions cannot compact.
	Compact func(chat string) (before, after int, err error)

	mu        sync.Mutex
	results   []ToolResult
	sent      map[string][]string
	raw       map[string][]string
	tools     map[string][]string
	schemas   map[string]map[string]string
	descs     map[string]string
	chatDescs map[string]map[string]string
	prompts   map[string]string
	systems   map[string]string
	resumes   map[string][]byte
	tracers   map[string]func() func(session.TraceStep)
	sinks     map[string][]func(session.TraceStep)
}

// Tracer returns the HarnessEnv.Trace the chat's session was last started
// with, or nil.
func (h *ToolHarness) Tracer(chat string) func() func(session.TraceStep) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tracers[chat]
}

// TraceSinks returns the sinks the chat's turns were given, one per turn that
// was traced. A spec calls one to report late.
func (h *ToolHarness) TraceSinks(chat string) []func(session.TraceStep) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.sinks[chat])
}

// SystemPrompt returns the system prompt the chat's session was last started
// with. A chat started without a saved state carries the end of its
// transcript there.
func (h *ToolHarness) SystemPrompt(chat string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.systems[chat]
}

// Resume returns the saved state the chat's session was last started from.
func (h *ToolHarness) Resume(chat string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]byte(nil), h.resumes[chat]...)
}

// Results returns every tool call so far.
func (h *ToolHarness) Results() []ToolResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]ToolResult(nil), h.results...)
}

// ResultsFor returns the tool calls of one tool, in order.
func (h *ToolHarness) ResultsFor(tool string) []ToolResult {
	var out []ToolResult
	for _, r := range h.Results() {
		if r.Tool == tool {
			out = append(out, r)
		}
	}
	return out
}

// Sent returns the messages a chat's turns were given, without the sentence
// about the tools held back from the sender and the one that names the chat's
// work folder (see SentRaw).
func (h *ToolHarness) Sent(chat string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.sent[chat]...)
}

// SentRaw is Sent with the sentences about the tools held back from the
// sender and about the work folder.
func (h *ToolHarness) SentRaw(chat string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.raw[chat]...)
}

// ToolNames returns the names of the tools the chat's session was last started with.
func (h *ToolHarness) ToolNames(chat string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.tools[chat]...)
}

// TurnPrompt returns the block the chat's session was last started with, after
// the system prompt: what the product adds for a turn, such as the skill index.
func (h *ToolHarness) TurnPrompt(chat string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.prompts[chat]
}

// ToolSchema returns the JSON schema of a tool the chat's session was last
// started with, or "".
func (h *ToolHarness) ToolSchema(chat, tool string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.schemas[chat][tool]
}

// ToolDescription returns the description a tool had when the chat's session
// last started, or "".
func (h *ToolHarness) ToolDescription(chat, tool string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.chatDescs[chat][tool]
}

// LastToolDescription returns the description a tool had when a session last
// started with it, in any chat, or "".
func (h *ToolHarness) LastToolDescription(tool string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.descs[tool]
}

// Start implements session.Harness.
func (h *ToolHarness) Start(_ context.Context, env session.HarnessEnv) (session.HarnessSession, error) {
	h.mu.Lock()
	if h.tools == nil {
		h.tools, h.sent = map[string][]string{}, map[string][]string{}
	}
	names := make([]string, len(env.Tools))
	for i, t := range env.Tools {
		names[i] = t.Name
	}
	h.tools[env.Actor.ChatID] = names
	if h.schemas == nil {
		h.schemas = map[string]map[string]string{}
	}
	h.schemas[env.Actor.ChatID] = map[string]string{}
	if h.descs == nil {
		h.descs = map[string]string{}
	}
	if h.chatDescs == nil {
		h.chatDescs = map[string]map[string]string{}
	}
	h.chatDescs[env.Actor.ChatID] = map[string]string{}
	for _, t := range env.Tools {
		h.schemas[env.Actor.ChatID][t.Name] = string(t.Schema)
		h.descs[t.Name] = t.Description
		h.chatDescs[env.Actor.ChatID][t.Name] = t.Description
	}
	if h.prompts == nil {
		h.prompts = map[string]string{}
	}
	h.prompts[env.Actor.ChatID] = env.TurnPrompt
	if h.systems == nil {
		h.systems, h.resumes = map[string]string{}, map[string][]byte{}
	}
	h.systems[env.Actor.ChatID] = env.SystemPrompt
	h.resumes[env.Actor.ChatID] = append([]byte(nil), env.Resume...)
	if h.tracers == nil {
		h.tracers, h.sinks = map[string]func() func(session.TraceStep){}, map[string][]func(session.TraceStep){}
	}
	h.tracers[env.Actor.ChatID] = env.Trace
	h.mu.Unlock()
	if h.Compact != nil {
		// A session started from a compacted state is compacted too.
		return &compactingToolSession{toolSession: &toolSession{h: h, env: env}, compacted: strings.Contains(string(env.Resume), `"compacted":true`)}, nil
	}
	return &toolSession{h: h, env: env}, nil
}

// compactingToolSession is a toolSession that implements session.Compactor.
type compactingToolSession struct {
	*toolSession
	compacted bool
}

func (s *compactingToolSession) Compact(context.Context) (int, int, error) {
	before, after, err := s.h.Compact(s.env.Actor.ChatID)
	if err == nil && after < before {
		s.compacted = true
	}
	return before, after, err
}

func (s *compactingToolSession) Export() ([]byte, error) {
	if s.compacted {
		return []byte(`{"compacted":true}`), nil
	}
	return s.toolSession.Export()
}

type toolSession struct {
	h   *ToolHarness
	env session.HarnessEnv

	mu     sync.Mutex
	cancel context.CancelFunc
}

func (s *toolSession) Send(ctx context.Context, text string) error {
	ctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	defer cancel()
	chat := s.env.Actor.ChatID
	s.h.mu.Lock()
	s.h.sent[chat] = append(s.h.sent[chat], withoutHostNotes(text))
	if s.h.raw == nil {
		s.h.raw = map[string][]string{}
	}
	s.h.raw[chat] = append(s.h.raw[chat], text)
	s.h.mu.Unlock()
	// As a harness that traces: one request per turn, with the message.
	if s.env.Trace != nil {
		if sink := s.env.Trace(); sink != nil {
			s.h.mu.Lock()
			s.h.sinks[chat] = append(s.h.sinks[chat], sink)
			s.h.mu.Unlock()
			sink(session.TraceStep{Messages: []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: withoutHostNotes(text)}}})
		}
	}
	for _, step := range s.h.Script(s.env.Actor, withoutHostNotes(text)) {
		switch {
		case step.Say != "":
			s.env.Emit(session.Event{Kind: session.KindText, Text: step.Say})
		case step.Think != "":
			s.env.Emit(session.Event{Kind: session.KindReasoning, Text: step.Think})
		case step.Tool != "":
			if s.h.Polls && s.env.Inputs != nil {
				if _, settle := s.env.Inputs(); settle != nil {
					settle(nil)
				}
			}
			s.env.Emit(session.Event{Kind: session.KindToolStart, Tool: &session.ToolEvent{Name: step.Tool, Summary: session.Summarize(json.RawMessage(step.Args))}})
			out, err := s.call(ctx, step.Tool, step.Args)
			text := out
			if err != nil {
				text = err.Error()
			}
			s.env.Emit(session.Event{Kind: session.KindToolEnd, Tool: &session.ToolEvent{Name: step.Tool,
				Summary: session.Summarize(json.RawMessage(step.Args)), OK: err == nil, Output: session.CapText(text, 2048)}})
			s.h.mu.Lock()
			s.h.results = append(s.h.results, ToolResult{Chat: chat, Tool: step.Tool, Out: out, Err: err})
			s.h.mu.Unlock()
		case step.Block != nil:
			select {
			case <-step.Block:
			case <-ctx.Done():
				return ctx.Err()
			}
		case step.Err != nil:
			return step.Err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func (s *toolSession) call(ctx context.Context, name, args string) (string, error) {
	for _, tool := range s.env.Tools {
		if tool.Name == name {
			return tool.Run(ctx, json.RawMessage(args))
		}
	}
	return "", fmt.Errorf("no tool named %q", name)
}

func (s *toolSession) Inject(string) error { return session.ErrNoTurn }

func (s *toolSession) Interrupt() error {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (s *toolSession) Export() ([]byte, error) { return []byte(`{}`), nil }
func (s *toolSession) Close() error            { return s.Interrupt() }

// DeniedNoteStart and DeniedNoteEnd bound the sentence that tells the model
// which tools the sender of a connector message may not use. Sent leaves it
// out, so a spec keys on the words of the person; SentRaw keeps it.
const (
	DeniedNoteStart = "Held back from this sender: "
	DeniedNoteEnd   = "never say it does not exist."
)

// workFolderNote matches the sentence of a turn's note that names the chat's
// work folder (workfiles.Note). Sent and the script leave it out, so a spec
// keys on the words of the person whether the chat can save files or not.
// The folder of a chat made before the slug names comes from its title and may
// hold a quote, so the match ends at the work folder's own name. The rest of
// the sentence is workfiles.ShellHint.
var workFolderNote = regexp.MustCompile(`This chat's work folder is ".*?/work/"; file tools take that path\.(?: ` + regexp.QuoteMeta(workfiles.ShellHint) + `)? ?`)

// withoutHostNotes removes the sentences of the note that the host adds on
// its own (withoutDeniedNote, withoutWorkFolderNote).
func withoutHostNotes(text string) string {
	return withoutWorkFolderNote(withoutDeniedNote(withoutAbsentNote(withoutFilesBlock(text))))
}

// withoutFilesBlock removes the list of the chat's files that a message
// carries when the list changed (session.FilesOpen).
func withoutFilesBlock(text string) string {
	a := strings.Index(text, session.FilesOpen)
	if a < 0 {
		return text
	}
	b := strings.Index(text[a:], session.FilesClose)
	if b < 0 {
		return text
	}
	return text[:a] + strings.TrimPrefix(text[a+b+len(session.FilesClose):], "\n\n")
}

// AbsentNoteStart and AbsentNoteEnd bound the sentence that tells the model a
// turn has no reminder tool. Sent leaves it out, as it does the denied note.
const (
	AbsentNoteStart = "No reminder or schedule tool this turn: "
	AbsentNoteEnd   = "cannot be done here."
)

// withoutAbsentNote removes that sentence, and the empty note around it.
func withoutAbsentNote(text string) string {
	a := strings.Index(text, AbsentNoteStart)
	if a < 0 {
		return text
	}
	b := strings.Index(text[a:], AbsentNoteEnd)
	if b < 0 {
		return text
	}
	text = text[:a] + text[a+b+len(AbsentNoteEnd):]
	text = strings.Replace(text, "(System note: )\n\n", "", 1)
	text = strings.Replace(text, "(System note:  )\n\n", "", 1)
	return strings.Replace(text, " )\n\n", ")\n\n", 1)
}

// withoutWorkFolderNote removes the sentence that names the work folder, and
// the empty note around it.
func withoutWorkFolderNote(text string) string {
	if !workFolderNote.MatchString(text) {
		return text
	}
	text = workFolderNote.ReplaceAllString(text, "")
	text = strings.Replace(text, "(System note: )\n\n", "", 1)
	return strings.Replace(text, " )\n\n", ")\n\n", 1)
}

// withoutDeniedNote removes that sentence, and the empty note around it.
func withoutDeniedNote(text string) string {
	a := strings.Index(text, DeniedNoteStart)
	if a < 0 {
		return text
	}
	b := strings.Index(text[a:], DeniedNoteEnd)
	if b < 0 {
		return text
	}
	text = text[:a] + text[a+b+len(DeniedNoteEnd):]
	text = strings.Replace(text, "(System note: )\n\n", "", 1)
	text = strings.Replace(text, "(System note:  )\n\n", "", 1)
	return strings.Replace(text, " )\n\n", ")\n\n", 1)
}
