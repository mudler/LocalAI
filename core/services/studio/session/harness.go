package session

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Harness starts agent sessions.
type Harness interface {
	Start(ctx context.Context, env HarnessEnv) (HarnessSession, error)
}

// HarnessEnv is what a harness gets when a chat opens.
type HarnessEnv struct {
	SystemPrompt string
	// TurnPrompt is a block that the product adds to the system prompt for
	// the turns that follow (see TurnTools.Prompt). The harness puts it after
	// SystemPrompt. It is empty when the product adds none. A change restarts
	// the harness, so it is fixed for the life of one HarnessSession.
	TurnPrompt string
	Tools      []Tool // the harness must not add its own shell or file tools
	Dir        string // a private state folder for this chat
	Resume     []byte // the harness's own state from the last turn; nil for a new chat
	Emit       func(Event)
	// Actor is whose chat this is, so the harness can pick the model client and
	// the user for it.
	Actor workspace.Actor
	// Inputs, when set, is asked before every model request for texts the host
	// wants the model to see (messages the user sent while the turn ran). The
	// texts reach the model as one user message, in order. settle is called
	// with nil once the request succeeded or with its error, so the host can
	// put the texts back. settle may be nil. Nil Inputs: nothing to add.
	Inputs func() (texts []string, settle func(error))
	// Trace, when set, is asked as each chat completion request starts for
	// the sink of that request; a nil sink means it is not recorded. The sink
	// is told what the request sent and got back. It can be called from any
	// goroutine, also after Send returned, and runs on the path of the model
	// call, so it must not block for long. It must not change the step. Nil:
	// off.
	Trace func() func(TraceStep)
}

// HarnessSession is one running agent conversation.
type HarnessSession interface {
	// Send runs one turn and returns at the end of the turn.
	Send(ctx context.Context, text string) error
	// Inject adds a message to the running turn.
	Inject(text string) error
	Interrupt() error
	// Export returns the resume state, saved after each turn.
	Export() ([]byte, error)
	Close() error
}

// Media is an image or a video that goes to the model as part of the user's
// message, next to the text. DataURI is a base64 data: URI.
type Media struct {
	Kind    MediaKind
	DataURI string
}

// MediaKind tells what a Media holds.
type MediaKind string

// Media kinds.
const (
	MediaImage MediaKind = "image"
	MediaVideo MediaKind = "video"
)

// MediaSession is implemented by a HarnessSession that can send media parts
// with a message. A harness without it gets the text only.
type MediaSession interface {
	SendMedia(ctx context.Context, text string, parts []Media) error
}

// Tool is one tool that the session runs in the chat's sandbox.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // a JSON Schema of type object
	Run         func(ctx context.Context, args json.RawMessage) (string, error)
	// Provider says who serves a tool whose name an add-on may shadow (bash,
	// say): "builtin" or the add-on's ID. It is empty for every other tool.
	// The harness does not read it.
	Provider string
	// ReadOnly says that the tool only reads, so a call that a restart cuts
	// short can be made again without a check. The chat records every other call
	// before it runs (RoleToolIntent). False, the default, is the safe side:
	// a tool nobody classified is treated as one that may change something. The
	// harness uses it to tell whether the results of earlier calls may be stale.
	ReadOnly bool
	// Private says that the tool reads the person's own data (their files,
	// documents or collections). Such a tool may only read, yet tool.call
	// never runs it for an add-on and a delegation does not tick it by
	// default. The harness does not read it.
	Private bool
	// Personal says that the tool reads other data of the person's own (their
	// saved agents, or the skills they wrote). A delegation to an
	// add-on does not tick it by default; once ticked it is as any other.
	// The harness does not read it.
	Personal bool
	// Execution is what the add-on that serves a command tool declares about
	// itself, or nil. The harness does not read it.
	Execution *contract.ExecutionDescriptor
	// Identity is the name of a tool that an add-on serves under another
	// one (the built-in name it replaces), so a choice about the tool holds
	// when the name changes. The harness does not read it.
	Identity string
	// StandInFor is set on the stand-in tool of an add-on that cannot work
	// now: the built-in tools that add-on replaces (bash, say), so the chat
	// can tell that the built-in serves in its place. The harness does not
	// read it.
	StandInFor []string
	// StandIn is set on the stand-in tool of an add-on that cannot work now.
	// It is not a tool of the agent: the harness does not read it.
	StandIn bool
	// Deferrable is set on a tool of an add-on that the add-on marked deferred:
	// the chat may serve it through the tool search (see
	// studio.deferrableAddonTools). The harness does not read it.
	Deferrable bool
	// Source names who serves the tool when a name alone does not say it:
	// "mcp:<model>:<servers>:<config digest>" for the MCP servers of a model,
	// "connector:<id>/<tool>" for a connector. Empty for the tools of the host
	// and of add-ons, whose name or Provider says it. A run of an add-on
	// keeps a tool only while its source is the one the person allowed. The
	// harness does not read it.
	Source string
	// Server is the configured name of the MCP server of a model that serves
	// the tool, or empty. The harness does not read it.
	Server string
	// SourceTitle is the name a person gave the connector that serves the
	// tool, or empty. The harness does not read it.
	SourceTitle string
	// ActRefused says that the act policy of an unattended run refuses every
	// call of the tool as it was built. The harness does not read it: the
	// tool itself refuses.
	ActRefused bool
}
