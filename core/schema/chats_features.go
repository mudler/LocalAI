package schema

import "time"

// ChatsSettings are the model settings of one chat. A missing or zero field
// means the model's own default. They apply from the next turn.
type ChatsSettings struct {
	// SystemPrompt is added to the chat's instructions, before the saved agent's.
	SystemPrompt string `json:"system_prompt,omitempty"`
	// Temperature is between 0 and 2.
	Temperature *float64 `json:"temperature,omitempty"`
	// TopP is above 0 and at most 1.
	TopP *float64 `json:"top_p,omitempty"`
	TopK *int     `json:"top_k,omitempty"`
	// ReasoningEffort is none, minimal, low, medium or high.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// ContextSize is the context window in tokens that the loop plans with
	// (when it compacts the conversation), 0 for the model's own.
	ContextSize int `json:"context_size,omitempty"`
}

// ChatsUpdateRequest changes a chat. A missing field is left alone. A new title
// or model needs a chat with no turn running.
type ChatsUpdateRequest struct {
	Title *string `json:"title,omitempty"`
	// Model moves the chat to another model; the history stays.
	Model *string `json:"model,omitempty"`
	// Settings replaces the chat's settings as a whole.
	Settings *ChatsSettings `json:"settings,omitempty"`
}

// ChatsEditRequest is the new text of a message you sent.
type ChatsEditRequest struct {
	Text string `json:"text"`
}

// ChatsForkRequest copies a chat into a new one.
type ChatsForkRequest struct {
	// FromSeq is the last transcript line to copy; 0 copies everything.
	FromSeq int64 `json:"from_seq,omitempty"`
	// Title names the new chat; it defaults to the old title and "(fork)".
	Title string `json:"title,omitempty"`
}

// ChatsSearchRange marks a part of a snippet. Start and End are offsets in
// UTF-16 code units (the way a JavaScript string counts); End is exclusive.
type ChatsSearchRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// ChatsChatHit is a chat that matches a search.
type ChatsChatHit struct {
	Chat ChatsConversation `json:"chat"`
	// InTitle is true when the title matches.
	InTitle bool `json:"in_title"`
	// Seq is the matching transcript line, or 0 when only the title matches.
	Seq int64 `json:"seq,omitempty"`
	// Snippet is the matching text with a little around it.
	Snippet string `json:"snippet,omitempty"`
	// Role is user or assistant: who wrote the matching line.
	Role string `json:"role,omitempty"`
	// At is when the matching line was written.
	At *time.Time `json:"at,omitempty"`
	// Highlights are the parts of Snippet that match, in order.
	Highlights []ChatsSearchRange `json:"highlights,omitempty"`
	// Matches is how many lines of the chat match, among the newest matches.
	Matches int `json:"matches,omitempty"`
}

// ChatsChatSearchResponse is the response of the chat search.
type ChatsChatSearchResponse struct {
	Hits []ChatsChatHit `json:"hits"`
	// Engine is how the server searched: fts5, pg_trgm or scan.
	Engine string `json:"engine,omitempty"`
	// Indexing is true while the server still adds earlier chats to its
	// search index, so older chats may be missing from the hits.
	Indexing bool `json:"indexing,omitempty"`
	// Partial is true when a server without an index stopped before it had
	// read every chat; SearchedChats of TotalChats were read.
	Partial       bool `json:"partial,omitempty"`
	SearchedChats int  `json:"searched_chats,omitempty"`
	TotalChats    int  `json:"total_chats,omitempty"`
}

// ChatsExport is a chat as a file. Version is 1.
type ChatsExport struct {
	Version    int                  `json:"version"`
	ExportedAt time.Time            `json:"exported_at"`
	Title      string               `json:"title"`
	Model      string               `json:"model"`
	Settings   ChatsSettings        `json:"settings"`
	Created    time.Time            `json:"created"`
	Updated    time.Time            `json:"updated"`
	Messages   []ChatsExportMessage `json:"messages"`
}

// ChatsExportMessage is one line of an exported chat. Role is user, assistant,
// tool or reasoning.
type ChatsExportMessage struct {
	Role string    `json:"role"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// ChatsImportRequest imports an exported chat as a new chat.
type ChatsImportRequest struct {
	Chat ChatsExport `json:"chat"`
	// Model replaces the model of the file. It is needed when the file names none.
	Model string `json:"model,omitempty"`
}

// ChatsSubAgent is a sub-agent run of a chat. Its transcript is read with
// GET /api/chats/{id}/agents/{agent_id}/messages.
type ChatsSubAgent struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	// Running is true while the run's turn is going. LastTurn is how its last
	// turn ended: done, stopped, failed, interrupted or paused.
	Running  bool   `json:"running"`
	LastTurn string `json:"last_turn,omitempty"`
	// Loop is the loop or wait that keeps the run going, when it has one. The
	// run shows as running while it is set.
	Loop *ChatsLoop `json:"loop,omitempty"`
	// Handover is the job of a saved agent that the server runs in this run,
	// when it is one.
	Handover *ChatsHandover `json:"handover,omitempty"`
}

// ChatsHandover is a job of a saved agent and what it asks the person.
type ChatsHandover struct {
	Code string `json:"code"`
	// State is running, waiting_answer, waiting_approval, done, failed,
	// stopped or expired.
	State string `json:"state"`
	// Requests are what waits for the person now.
	Requests []ChatsHandoverRequest `json:"requests"`
}

// ChatsHandoverRequest is one question of a job, or one change it asks to
// make. Text comes from an agent or an add-on: show it as text only.
type ChatsHandoverRequest struct {
	Code string `json:"code"`
	// Kind is question, approval or web. web is a change that no messaging
	// chat can decide; this API can.
	Kind string `json:"kind"`
	Text string `json:"text"`
	// Connection is the name of the connection a change runs on, if known.
	Connection string `json:"connection,omitempty"`
	// Status is open, or answering while a decision runs.
	Status  string    `json:"status"`
	Expires time.Time `json:"expires"`
}

// ChatsSubAgentAnswer answers a question of a job.
type ChatsSubAgentAnswer struct {
	Request string `json:"request"`
	Text    string `json:"text"`
}

// ChatsSubAgentApproval approves or denies a change that a job asks to make.
type ChatsSubAgentApproval struct {
	Request string `json:"request"`
	Approve *bool  `json:"approve"`
}

// ChatsSubAgentList lists the sub-agent runs of a chat.
type ChatsSubAgentList struct {
	SubAgents []ChatsSubAgent `json:"sub_agents"`
	// Running is how many of them run now, on any frontend of the server.
	Running int `json:"running"`
	// BackgroundLimit is how many a chat may run in the background at once.
	BackgroundLimit int `json:"background_limit"`
}

// ChatsMCPPromptArg is an argument of an MCP prompt.
type ChatsMCPPromptArg struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// ChatsMCPPrompt is a prompt of an MCP server the chat can use. Server is the
// name of a server of the model, or connector:<id>.
type ChatsMCPPrompt struct {
	Server      string              `json:"server"`
	Name        string              `json:"name"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	Arguments   []ChatsMCPPromptArg `json:"arguments,omitempty"`
}

// ChatsMCPPromptList lists the prompts a chat can use.
type ChatsMCPPromptList struct {
	Prompts []ChatsMCPPrompt `json:"prompts"`
}

// ChatsMCPResource is a resource of an MCP server the chat can use.
type ChatsMCPResource struct {
	Server      string `json:"server"`
	URI         string `json:"uri"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mime_type,omitempty"`
}

// ChatsMCPResourceList lists the resources a chat can use.
type ChatsMCPResourceList struct {
	Resources []ChatsMCPResource `json:"resources"`
}

// ChatsMCPPromptRequest expands a prompt.
type ChatsMCPPromptRequest struct {
	Server    string            `json:"server"`
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments,omitempty"`
}

// ChatsMCPReadRequest reads a resource.
type ChatsMCPReadRequest struct {
	Server string `json:"server"`
	URI    string `json:"uri"`
}

// ChatsMCPContent is the text of an expanded prompt or a read resource.
type ChatsMCPContent struct {
	Text string `json:"text"`
}

// ChatsMCPRef names a prompt (name and arguments) or a resource (uri) of an MCP
// server to add to a message as context for that turn.
type ChatsMCPRef struct {
	Server    string            `json:"server"`
	Name      string            `json:"name,omitempty"`
	Arguments map[string]string `json:"arguments,omitempty"`
	URI       string            `json:"uri,omitempty"`
}

// ChatsAgentExport is a saved agent as a file. Kind is localai-agent. Version
// is 1, 2 for an agent with one folder (folder), or 3 for an agent with
// several (folders): an older server refuses the file instead of importing the agent without its folder. The
// file holds the definition only: no ID, owner or time, and the folder as a
// path, never as the server's own reference to it. Version 5 is a project
// agent: it carries projectRef and the folders as the project-relative paths
// files and memory.
type ChatsAgentExport struct {
	Version    int             `json:"version"`
	Kind       string          `json:"kind"`
	ExportedAt time.Time       `json:"exported_at"`
	Agent      ChatsAgentWrite `json:"agent"`
}

// ChatsAgentProjectRequired is the 409 answer of an import of a project agent
// when no project was chosen. Error.type is project_required and
// Error.project_name is the name of the project in the file (empty when the
// file has none): send the query parameter project_id (one of your own
// projects) or create_project=true, and import again.
type ChatsAgentProjectRequired struct {
	Error ChatsAgentProjectRequiredError `json:"error"`
}

// ChatsAgentProjectRequiredError is the error of ChatsAgentProjectRequired.
type ChatsAgentProjectRequiredError struct {
	Message     string `json:"message"`
	Code        int    `json:"code"`
	Type        string `json:"type" example:"project_required"`
	ProjectName string `json:"project_name"`
}

// ChatsAgentImportResult is the response of an agent import.
type ChatsAgentImportResult struct {
	Agent ChatsAgent `json:"agent"`
	// Warnings say what the import changed: a model this server does not have
	// or you may not use is dropped, a name you already use gets a number, and
	// a folder that is not in your files leaves the agent without a folder
	// chosen (state unset) until you choose one.
	Warnings []string `json:"warnings,omitempty"`
}

// ChatsAgentTemplate is a starter agent. It grants nothing.
type ChatsAgentTemplate struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
}

// ChatsAgentTemplateList lists the starter agents.
type ChatsAgentTemplateList struct {
	Templates []ChatsAgentTemplate `json:"templates"`
}

// ChatsAgentTemplateUse saves a starter agent.
type ChatsAgentTemplateUse struct {
	// Name replaces the template's name.
	Name string `json:"name,omitempty"`
}

// ChatsAgentRun is a chat that ran with a saved agent.
type ChatsAgentRun struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title"`
	Model  string `json:"model"`
	// Origin is empty for a chat you had with the agent, trigger or connector
	// for one that started by itself; OriginID names the trigger or binding.
	Origin   string    `json:"origin,omitempty"`
	OriginID string    `json:"origin_id,omitempty"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	Running  bool      `json:"running"`
	// LastTurn is how its last turn ended: done, stopped, failed, interrupted or paused.
	LastTurn string `json:"last_turn,omitempty"`
}

// ChatsAgentHistory is the run history of a saved agent, newest first.
type ChatsAgentHistory struct {
	Runs []ChatsAgentRun `json:"runs"`
	// Total, Failed and Running count every run of the agent among your newest
	// 5,000 chats, not only the ones listed.
	Total   int `json:"total"`
	Failed  int `json:"failed"`
	Running int `json:"running"`
}

// ChatsChatFile is one file of a chat.
type ChatsChatFile struct {
	Name string `json:"name"`
	// Path is the current path in the user's files ("/" is the home folder),
	// for the files API. GuestPath is the path the model's tools use.
	Path      string `json:"path"`
	GuestPath string `json:"guest_path"`
	Size      int64  `json:"size"`
	Mime      string `json:"mime"`
	// Origin is "user" (attached by the user or put in the chat folder),
	// "model" (written by the model in the sandbox) or "tool" (written by a
	// host tool of the chat, such as write_file).
	Origin string `json:"origin"`
	// Changed is true when the chat changed a file it did not create.
	Changed bool `json:"changed,omitempty"`
	// Turn is the turn that brought the file in; 0 when not known.
	Turn int        `json:"turn,omitempty"`
	At   *time.Time `json:"at,omitempty"`
	// Media is true for an attachment that the model received as an image
	// or a video inside its message.
	Media bool `json:"media,omitempty"`
	// Kind is "deliverable" or "working". A working file is one the chat
	// made on the way: anything in a chat's work folder (Chats/<chat>/work),
	// or a script, a log or a temporary file elsewhere (by extension, or in
	// a folder named scripts, tmp or scratch). Pages, the LocalAI folder,
	// the shared folders and the files you attached are deliverables.
	Kind string `json:"kind"`
}

// ChatsChatFileList is the file index of a chat.
type ChatsChatFileList struct {
	Files []ChatsChatFile `json:"files"`
	// Folder is the guest path of the chat folder; empty until a file is
	// attached. FolderPath is the same folder in the user's files.
	Folder     string `json:"folder,omitempty"`
	FolderPath string `json:"folder_path,omitempty"`
	// Stale are old chat folder paths that earlier messages name, such as
	// the folder's name before a rename. The model is told the new one.
	Stale []string `json:"stale,omitempty"`
}
