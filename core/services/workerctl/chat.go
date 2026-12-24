package workerctl

// ChatStartRequest is the payload of a chat start: a frontend asks a chat
// worker to run the next turn of an unattended chat (a trigger run, a job or a
// connector message). The worker reads the chat, its owner and its model from
// the shared database, so the request names only the chat and the message.
type ChatStartRequest struct {
	// Principal is the owner of the chat as the chats service names it.
	Principal string `json:"principal"`
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	// Resume asks the worker to go on with the interrupted turn of the chat
	// whose resume is due, instead of starting a turn from Text. The worker
	// takes the claim in the store, so a repeated request starts nothing.
	Resume bool `json:"resume,omitempty"`
	// Handover asks the worker to give a handover job the turn it is owed. The
	// chat is the job's sub-agent chat, which takes no other start, and the
	// worker starts nothing when the job already has that turn.
	Handover bool `json:"handover,omitempty"`
	// NoWait asks that a start for which the chat's agent has no free place
	// (runs at once) is refused with Busy, not kept to wait in line.
	NoWait bool `json:"no_wait,omitempty"`
	// Grant is set for a connector message: what the sender of the turn may
	// do. The worker keeps it for the turn, so a tool it builds is offered
	// only for the capabilities in it. A start without a grant for a connector
	// chat gets none of the gated tools.
	Grant *ChatGrant `json:"grant,omitempty"`
	// Sender and the Thread fields are display data of a connector message:
	// the transcript names the sender, and the first turn of a thread chat
	// keeps the block of earlier messages the model read. They never change
	// what the model gets.
	Sender      *ChatSender `json:"sender,omitempty"`
	Thread      string      `json:"thread,omitempty"`
	ThreadLines int         `json:"thread_lines,omitempty"`
	ThreadCut   bool        `json:"thread_cut,omitempty"`
}

// ChatSender is who wrote a connector message, as the transcript shows it.
type ChatSender struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
	Standing string `json:"standing,omitempty"`
	// ToChat, ToThread and ToDirect are where the answer goes.
	ToChat   string `json:"to_chat,omitempty"`
	ToThread string `json:"to_thread,omitempty"`
	ToDirect bool   `json:"to_direct,omitempty"`
}

// ChatGrant is the outcome of the permission check for the senders of one
// connector turn (see studio.Authorize). It holds IDs, never message text.
type ChatGrant struct {
	Binding string   `json:"binding"`
	Kind    string   `json:"kind,omitempty"`
	Senders []string `json:"senders,omitempty"`
	Roles   []string `json:"roles,omitempty"`
	// Caps are the capabilities every sender of the turn holds.
	Caps []string `json:"caps,omitempty"`
	// Owner says every sender of the turn is the owner of the connection and
	// Other names the first who is not. A grant from an older frontend has
	// neither, which reads as somebody else.
	Owner bool   `json:"owner,omitempty"`
	Other string `json:"other,omitempty"`
	// Denied says why a capability in the ceiling is not held, by name.
	Denied map[string]string `json:"denied,omitempty"`
	// Direct says the chat is one-to-one and Paired that the sender is paired
	// with the bot. A grant from an older frontend has neither, which reads as
	// a group chat and an unpaired sender.
	Direct bool `json:"direct,omitempty"`
	Paired bool `json:"paired,omitempty"`
	// ImpliedWrite says the sender holds tools.write for the write tools of
	// an add-on the agent is connected to without the ceiling listing it.
	ImpliedWrite bool `json:"implied_write,omitempty"`
	// EveryoneWrite says the ceiling holds tools.write and the sender was let
	// in, so the write tools of an add-on that keeps the owner's own data are
	// open to this sender, however they were let in.
	EveryoneWrite bool `json:"everyone_write,omitempty"`
	// Sender says how the sender was let in (paired, listed, role, channel,
	// anyone, or mixed for several senders) and DeniedCodes the refusal code
	// of each capability in Denied. Both are only for the host log and the
	// latest decisions; an older frontend sends neither.
	Sender      string            `json:"sender,omitempty"`
	DeniedCodes map[string]string `json:"denied_codes,omitempty"`
	// Who holds what is needed to ask the connection again what the senders
	// may do, for work that the turn sets up and that runs later. A grant from
	// an older frontend has none, and such a turn sets up nothing with rights.
	Who []GrantSender `json:"who,omitempty"`
}

// GrantSender is one sender of a ChatGrant: the facts of their message that
// the permission rules read.
type GrantSender struct {
	ID       string   `json:"id"`
	Username string   `json:"username,omitempty"`
	Chat     string   `json:"chat,omitempty"`
	Thread   string   `json:"thread,omitempty"`
	Direct   bool     `json:"direct,omitempty"`
	Roles    []string `json:"roles,omitempty"`
}

// ChatStartReply is the worker's answer to a ChatStartRequest. With Error
// empty, Started says whether the message began a turn on the worker;
// otherwise a turn was running, and the message waits under PendingID. A
// non-empty Error is the worker's refusal: the worker is present, and nothing
// started.
type ChatStartReply struct {
	Started   bool   `json:"started,omitempty"`
	PendingID string `json:"pending_id,omitempty"`
	// Waiting is set when the message was kept to wait for a free place of the
	// chat's agent (runs at once): nothing started yet and the run starts by
	// itself when a place frees.
	Waiting bool `json:"waiting,omitempty"`
	// Busy is set with Error when the start asked not to wait (NoWait) and no
	// place of the agent was free: the error is the plain sentence for the
	// person.
	Busy  bool   `json:"busy,omitempty"`
	Error string `json:"error,omitempty"`
	// Full is set with Error when the worker refused because it runs as many
	// turns as it may. A frontend that picks the worker sends the start to
	// another one.
	Full bool `json:"full,omitempty"`
	// Paused is set with Error when the chat's agent is paused.
	Paused bool `json:"paused,omitempty"`
}
