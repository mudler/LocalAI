+++
title = "Host operations, settings and providers"
description = "Action tools, host operations, user settings, provider slots and model search sources."
weight = 60
+++

Look up the action tools, the host operations an add-on can call, the user settings, the provider slots and the model search sources. This page is part of the [Add-on contract reference]({{% relref "/addons/contract-reference" %}}).

## Action tools

A tool of kind `action` does what a person asked a chat to do, at once, as that
person, and in that person's own space. It is not confirmed in the browser and
it is not a proposal. The sandbox add-on, which runs a command, and the office
add-on, which edits a file the user owns, use it. An `action` tool is not for
data of a shared resource: a change that others see is a `write`, `schema` or
`create` tool, which the OpenAI-compatible route leaves as a proposal for a
person to confirm.

- **Declaration.** The tool is in `capabilities.tools` with a definition of kind
  `action`, and the manifest sets `capabilities.actions` to `true`. The host
  refuses a manifest that declares an action tool without it. An action tool
  names no resource: if its schema has a `resourceId`, the host ignores the
  value the model gives and sets it to the ID of the conversation.
- **Who may call it.** Only the chats consumer (`studio-chats-addons` in the
  consumer table of [Tables]({{% relref "/addons/catalogue/work/tables" %}})). Every other consumer neither lists the
  tool nor runs it: the old chat route, the direct API, agents and scripts.
- **The call.** `POST /act` with an envelope whose action and scope are `act`.
  The actor is the user of the chat. The answer is a `Result`. The call may run
  up to `ActTimeout` (30 minutes), is never retried by the host, and an add-on
  that dies during it gives the caller `outcome_unknown`. The request carries the
  chat's conversation ID in `resourceId`. The host sets it from the chat, the
  model cannot name it, and an add-on uses it only to keep state for that chat,
  never as authority.
- **Undo.** What a tool does to the user's files is a change in the history of
  their workspace, and it can be undone there.
- **Runs with nobody present.** A trigger or an agent job calls the tools of an
  add-on under the action policy of unattended runs. The `kind` of the tool
  decides the class: `read` always runs, and every other kind is refused unless
  the run holds `act.addons` (or `act.addons:<add-on id>`). A tool that the host
  gates with a permission, because the add-on holds a credential, also needs
  `act.spend`. Declare `read` only for a tool that changes nothing. See
  [Action policy of unattended runs]({{% relref "/features/chats-and-agents/chats-agents" %}}#action-policy-of-unattended-runs).

## Host operations

### Required and optional operation admission

A verified manifest can request exact operation names with
`capabilities.hostOperations.required` and `.optional`. These are requests,
**not grants**. The owner compares them with the host operation vocabulary
and the immutable host policy selected at startup. A manifest without
requests keeps its configured behavior.

Coverage uses the broker's literal, nonempty prefix rule. For example,
`workspace.` covers the requested name `workspace.materialize`;
`workspace.materialize.narrow.` does not. Registry membership is an exact-name
check: a grant cannot make `workspace.future` a supported operation. Requests
are exact names, not prefixes, patterns, or authority for selecting providers.

The owner verifies and stages a new install or upgrade before admission.
Missing required requests refuse publication, before installed records,
migrations, runtime withdrawal, or process creation. A refused upgrade retains
the old receipt, digest, generation, and running incarnation; it needs no
rollback. Automatic upgrades suppress further attempts for the same failed
candidate until a different candidate appears or the owner restarts. They never
acquire grants or prompt for approval.

After an operator removes required grants and restarts, the package remains
installed with its enabled intent. Its effective runtime is unavailable
(`failed` in Apps), and the owner admits no launch, tool, resource, connector,
or page access. It does not offer installation as a repair. Restore the host
policy to make it available again. The policy file and flags are read at startup,
and a change of them needs a restart. Grants and deny rules that an administrator
sets in the UI apply live: a revoke or a deny stops an add-on that loses a
required operation, and a grant or a lifted deny starts one that was refused,
without a restart. Subsequent manager `SetHostOps` calls do not replace the
startup decision.

Missing optional requests permit a degraded start. Existing admin Apps details
and lifecycle operation results include bounded required, optional, granted,
and missing name lists with counts. Here “granted” counts only supported
**requested** names covered by host policy, not every grant the addon holds.
Ordinary Apps readers receive the generic failed observation without policy
paths, grant details, or missing operation names. Split deployments carry the
owner's decision; a frontend cannot supply grants.

Admission does not authorize an individual call. The broker still requires a
registered handler and rechecks the live incarnation, operation scope, actor
features/admin status, workspace/chat access, and connector binding. Handlers
are wired as host services start; admission uses the host's startup operation
vocabulary rather than treating not-yet-wired handlers as unknown operations.


A host operation is how an add-on process asks the host to do something the
add-on cannot do itself, such as starting a job of the engine. It is contract
surface that third-party add-ons cannot use unless the host setting names them.
An add-on that serves paired clients can also ask `client.list` for the clients
that may reach it (see [Paired clients]({{% relref "/addons/addon-clients" %}})). When a client call serves a client with a folder grant, `client.workspace.list`, `.read` and `.write` give it text files of the owner (same page).

The rules:

- The host lists every operation in its code. No add-on gets an operation that
  is not listed, and an operation that is not registered is refused. The
  default is refuse.
- The host setting `--addon-host-ops` (`LOCALAI_ADDON_HOST_OPS`) names the
  add-ons that get the channel and the operation prefixes each may call, as a
  comma list of `addon-id=op-prefix`. The generic binary grants nothing when
  unconfigured. An explicitly empty value names nobody, including in Docker.
  An administrator can instead select a file with `--addon-host-policy`; see
  [Administrator host operation policy]({{% relref "/addons/contract-reference/host-policy#administrator-host-operation-policy" %}})
  for precedence and explicit-empty behavior.
  This is a host setting, not a manifest field and not a model argument.
- An add-on that the setting names finds two optional fields in its startup
  object: `hostEndpoint`, a loopback address of the form
  `http://127.0.0.1:<port>`, and `hostCredential`, a secret of its own that is
  never the credential of the host-to-add-on channel. Both belong to one
  incarnation and end with it. An add-on that is not named gets neither field.
  The protocol version stays 1, and an add-on that ignores the fields works as
  before.
- A call is `POST` with the header `X-Addon-Host-Credential` and a JSON object
  `{"operationId", "op", "arguments"}`. `operationId` is the ID of a request
  the host is serving for that add-on at that moment. The host looks up the
  envelope it issued for that request. A call with no live request, with an
  expired authority or with a scope below the scope of the operation is
  refused, except as [System operations](#system-operations) and
  [inbound operations](#inbound-operations) say. An `apply` operation needs an `apply` request; a `read` operation
  runs under a `read`, `preview` or `apply` request. One `act` operation,
  `workspace.import`, also runs under the apply of a write tool that declares
  `chatFiles`, when a chat proposed the change, and only into that chat's
  folder (see [Workspace operations]({{% relref "/addons/contract-reference/first-party-packages#workspace-operations" %}})).
  A System operation never runs under such an apply: it needs a person on an
  add-on page, and LocalAI refuses to register an operation that is both.
- The check is made when the call arrives. An operation that the host accepted
  runs to its end, within its own time limit, even when the request returns
  before it does, as long as the add-on keeps the connection of the operation
  open. A new call for that request is refused.
- The operation runs as the actor of that envelope, never as a user named in
  the arguments. The host refuses an argument with a name of identity or
  authority (for example `userId`, `scope` or `approved`).
- The host checks the feature of the operation for that actor, as the route
  middleware does for the same request. In local-owner mode the actor is the
  local owner and holds every feature.
- A body larger than the payload limit is refused. An operation that is marked
  idempotent runs once for one operation ID; a repeat gets the first result. For
  `workspace.commit`, a call with other arguments is not a repeat.
- A process that does not run the add-on manager offers no endpoint, so the
  operation fails closed.

The answer is `{"result": ...}` or `{"error": {"code", "message"}}`. The error
codes are `no_live_operation`, `scope`, `feature`, `unknown_op`, `bad_request`,
`too_large`, `not_found`, `conflict`, `agent_paused` (only `agent.run`: see
[a paused agent](#a-paused-agent)), `timeout` (the operation ran into the limit
of the host), `unavailable` (the LocalAI log has the cause) and `not_committed` (only
for [registry credentials](#registry-credentials) and the
[instance operations](#instance-operations)).

The channel itself ships with no operation. Each operation is added by its own
change and documented with it.

### Export a file of the calling chat (feature level 29)

`workspace.export.chat` copies one file into the data directory of the add-on:
a file in the folder of the chat that called the add-on, or a file that a tool
published to that chat. It reads no other file. Use it instead of
`workspace.export` when the add-on needs only what the chat hands to it.

- **Manifest:** add `workspace.export.chat` to
  `capabilities.hostOperations`. Grants match by prefix, so a grant of
  `workspace.export` also covers it. A grant of `workspace.export.chat` does not
  cover `workspace.export`.
- **When:** while the add-on serves a call that a chat made, with the operation
  ID of that call: a `read` or `action` tool call, or the preview or apply of a
  write that the chat proposed, also when a person confirms that write on a
  page. A delegated agent run is such a chat. A request that no chat made (such
  as one from an add-on page itself), a background call, a job lease, a paired
  client and the handling of a delivered event cannot use it.
- **Request:** `{"path", "to"}`. `to` is a relative file path in the data
  directory of the add-on.
- **Result:** `{"name", "size", "version"}`: the base name of the source, its
  size in bytes and its version. `version` is 0 for a published file. A file
  can be at most 256 MiB.

`path` has one of these forms:

| Form | Works in |
|---|---|
| `/workspace/home/Chats/<folder>/<file>` and `/Chats/<folder>/<file>` | every chat |
| `/workspace/chat/<file>` | only a chat whose agent has a folder |
| `/workspace/output/<id>/<name>` | a file that a tool published to this chat |

A bare name means a file of the home or of the agent's folder, so it is refused.
The folder of a sub-agent is the folder of its parent chat.

| Error code | Cause |
|---|---|
| `bad_request` | `path is outside the folder of this chat; copy the file there first`: any other place, or a published file that this chat does not have |
| `bad_request` | a folder, a file over the limit, a `to` that is not a file in the data directory, no chat, or a chat or call that keeps no content (incognito) |
| `not_found` | the folder of the chat holds no such file |
| `unknown_op` | the host is older, or the add-on is not granted the operation |

A failed copy leaves no file at `to`. A call that is refused before the copy
starts does not touch a file that is already at `to`.

To learn whether the host has the operation without a call, read `chatExport`
in the answer of `delegation.get`. A host of level 29 always sends it, also when
the person delegated nothing: `true` means that the add-on may call the
operation. An older host does not send it. In Go, use
`DelegationView.SupportsChatExport` and `hostclient.ExportChatFile`.

**What the limit does not do.** It limits what this operation reads. It does not
limit what the agent can copy with its own file tools: an agent with file tools
and no agent folder can copy another file of the person into the chat folder,
and the add-on can then export it. Where that matters, give the agent a folder.
Its chats then reach only that folder and the chat folder.

### Inbound operations

One class of operation has no user behind it: a message that comes from outside,
such as a Telegram message pushed by an add-on. Its scope is `inbound`. The rules
above change in these ways, and only for operations the host registers with that
scope (today `connector.inbound`):

- No live request is needed. The authority is the credential of the add-on's live
  incarnation, which only that process holds and which ends with it. A missing,
  wrong or old credential is refused with `no_live_operation` (401), and so is the
  credential of another add-on, because each add-on has its own listener.
- The call has no actor and no feature check. The operation must find its
  authority in the host's own records. For `connector.inbound` that is the stored
  binding: it must name the calling add-on and be switched on, or the call is
  refused with `scope` (403), also when the binding does not exist. The owner and
  the agent come from the binding. An argument that names a user, an actor or an
  owner is refused with `bad_request` before the operation runs.
- The add-on ID is the one the host built the listener for, never a value of the
  call. The host setting must still name the operation prefix for the add-on
  (`telegram=connector.` in the stock Docker policy).

Every other operation keeps all its checks. An operation cannot become inbound by
a field of the request: the scope is part of its registration.

### Delegated operations

Some add-ons act for a person when nobody uses them: a nightly report that
asks for approval, a watcher that summarizes what it found. Ten operations
let them do that for the person who chose to allow it. Their scope is
`delegated`.

| Operation | Risk word | Does |
|---|---|---|
| `delegation.get` | read | returns the ID of the caller's delegation for this add-on (empty when there is none), the connection by kind and name, the model, the delegated agents (`agents`: `{id, name, tools}` of each, see [below](#delegated-agent-tools); at feature level 33 each also has `limit`, the resources of this add-on that the agent may use, in the shape of `agentLimit`, and no `limit` when the agent has none) and, as before, `agent`: the first one by name with the number of tools allowed. Needs a live request. |
| `connector.notify` | network | sends a message, with up to four actions, to the notification chat of the delegated connection, or with a `purpose` to each default connection for it ([below](#agent-setup-roles-and-purposes-feature-level-27)) |
| `connector.actions` | read | returns the answers to the actions of the add-on's messages until the add-on acknowledges them |
| `model.chat` | runs jobs | runs one chat completion with the delegated model, as the person, with tools and structured output |
| `agent.run` | runs jobs | starts a run of a delegated saved agent, as the person, with the tools the person allowed for it. `agentRole` in place of `agentId` runs the agent the person gave that role ([below](#agent-setup-roles-and-purposes-feature-level-27)) |
| `agent.result` | read | reads the state and the final reply of a run that the delegation started |
| `tool.call` | read | runs one tool the person ticked that only reads, with no model ([below](#toolcall-feature-level-25)) |
| `conversation.get` | read | returns an opaque handle of the conversation of the tool call in progress ([below](#post-into-a-conversation-feature-level-25)) |
| `conversation.post` | network | posts a message, with up to four actions, into a conversation of such a handle |
| `resources.register` | read | makes the host know a resource the add-on keeps itself, for the person of the live request ([below](#register-a-resource-feature-level-33)) |
| `resources.release` | read | removes the record of a resource the person registered ([below](#register-a-resource-feature-level-33)) |
| `inbox.post` | changes data | adds, updates or withdraws a notification in the person's LocalAI inbox ([below](#notify-the-person-feature-level-26)) |

**The delegation.** The authority of a call is a record that the person makes
in their own browser session: on the **Your setup** tab of the add-on's page, or with the routes below. It names one of
the person's connections, one model, up to 16 of the person's saved agents,
each with the tools its runs may call, or any of them. The add-on never names the
person, the connection or the owner. `delegation.get` also returns `runsPerHour` and `runsAtOnce`, the limits on agent runs that apply now, so an add-on can show them without waiting for a refusal. It names the delegation by an opaque ID
(`dlg_` and 20 characters), which it learns with `delegation.get` while the
person uses it, and stores for later.

- **With a live request** of a person (a page or a tool call), the add-on may
  leave out `delegation`: the host uses the caller's. An ID that is not the
  caller's is refused.
- **With no live request** the add-on must give the ID. The `operationId` is
  any ID under which the host holds no request; a call of a paired client or
  of a leased job counts as a background call too. At most 4 background calls
  of one add-on run at once; a further one is refused with `conflict`.
- **Each call checks again**: the grant of the operation, that the delegation
  exists and was made for this add-on, and for `connector.notify` that its
  owner is an active account that still holds the `connectors` feature and
  that the delegated connection still belongs to that owner. `model.chat`
  leaves the account checks to the chat route (below). `connector.actions`
  names no delegation: it returns only the answers to this add-on's own
  messages. An unknown
  ID, the ID of another add-on or of another person, and a connection that
  changed hands are all refused with `scope` (403) and the same words, so an
  add-on cannot probe what exists.
- **Revoke.** The person clears the choice (**Stop**, or
  `DELETE /api/addons/{id}/delegation`): the ID stops working at the next
  call, and a new choice gets a new ID. The administrator revokes the
  operation on the Host access page, as for every operation.
- **Uninstall and deleted accounts.** An uninstall deletes the delegations of
  the add-on and the answers it did not acknowledge, with its grants. Runs
  that are going end as usual and stay in the agent's run history. If they
  cannot be deleted, the uninstall fails and the add-on stays installed. A
  package installed later under the same ID starts with none. Deleting an
  account deletes its delegations and the actions of the messages sent to it.
- An argument that names an owner, a user or an add-on is refused with
  `bad_request` before the operation runs. Only the person can choose which connections
  to delegate. If supplied, `model` must equal the delegated model.

**`connector.notify`** takes `text` (1 to 4000 characters, line breaks and
tabs allowed, no other control character), `actions` (at most 4, each
`{id, label}`: `id` of 1 to 32 letters, digits, `.`, `_` or `-`, labels that
differ as reply words), `expiresInSeconds` (60 to 604800, default 86400) and,
at feature level 33, `resourceId`. Level 36 also accepts `connectionId` to select
one connection. Without `connectionId`, the host prefers ready default connections
whose agent lists the requested resource. If no agent lists it, the host
uses the same rules as a request without `resourceId`. An agent with no
limit does not count as listing a resource. The operation answers `{delegation, notification, queued, buttons}`. It also takes
[`files`](#send-files-with-a-message-feature-level-29). `queued` is true when the
connection was at its limit and the message waits. `buttons` says whether the
platform shows the actions as buttons; otherwise the host adds one line with
what to reply: each label followed by a code of four characters that the host
makes for this message, such as `Publish K7Q2`. When the message cannot be
sent, also later from the queue, the host deletes its actions, so nothing can
answer them. One delegation sends at most 30 messages an hour; the
outbox limit of the connection applies on top. A connection that is off, has
no notification chat, or was never chosen is refused with `conflict` and a
message that says so. A connection whose person set no notification chat uses one
only when the host can take it without a doubt: the only paired private chat, or,
when no sender is paired, the person of an allowlist that has exactly one entry and
who wrote to the bot directly
(never a group, a channel or an `@username`; see
[Where reminders and add-on messages go]({{% relref "/features/chat-apps/access#where-reminders-and-add-on-messages-go" %}})).
The host does not store that chat, and the person's page shows it. The same rule
applies to the reply of `agent.run`. An add-on cannot set the chat: only the
person can, with their own session.

**One connection (feature level 36).** To send one copy, pass the
`connectionId` from `delegation.get` in `connector.notify`.
This opaque ID belongs to one delegation. It stays the
same when the person renames or reorders connections. The host checks the
current choices each time. If the connection has assigned purposes, include
one of them in `purpose`. If you include `resourceId`, the connection's agent
must have access to that resource.

If the connection cannot take the message, the call fails. The host sends
nothing to other connections or the inbox. The host checks access and the
original destination again before sending queued text and each attached file.
This also applies to queued replies from `conversation.post`.
An empty or null ID is invalid.
Omit the field for automatic routing. Older hosts omit the ID from the list.
In Go, check that `DelegationConnection.ConnectionID` is nonempty before
copying it to `NotifyRequest.ConnectionID`.

**`connector.actions`** takes `waitSeconds` (0 to 20, the call waits that long
for a first answer), `limit` (1 to 50, default 20) and `ack` (at most 50
notification IDs). Each answer is
`{notification, action, delegation, binding: {id, kind, name},
sender: {id, name, username, owner}, via, at}`, where `action` is the add-on's own ID
of the action and `via` is `button`, `reply` or `ui` (a click in a chat of
the web interface). `sender.owner` says whether the answer is from the person
the delegation belongs to: an account marked **This is me** on the connection,
the person in the web interface, or the private chat that the connection names
for its notices, when no account of the connection ever got the mark (an
expired pairing counts), no other paired account writes from that chat, and the
message was not posted into a conversation or a granted place. When
it is `false`, the add-on must not record the answer as the person's own words
or preference. An older host leaves the field out. A read changes nothing: every
call returns the answers that the add-on has not acknowledged, oldest first.
When the add-on has done the work for an answer, it gives the notification ID
in `ack` on its next call. The host marks those answers read before it looks
for answers, so they are not returned again. An ID of another add-on, or of a
message with no answer, is skipped. Because a crash between the work and the
acknowledgement returns the answer again, the work must be safe to repeat. An
answer that is never acknowledged is deleted a week after it was given.

How an answer gets there: the host gives each action a button ID of its own,
never the add-on's ID. On a platform with buttons only a tap counts, and any
text is a message to the agent. On a platform without buttons the answer is a
label with the code of its message (`publish k7q2` also works); a label alone
is a message to the agent. A tap or a reply is taken only from a sender that
the connection already accepts, only in the chat that got the message, and
only before it expires. The first answer consumes the message, also when two
frontends receive it. The host tells the sender "Got it: <label>"; a late or
second answer hears that the action is no longer available. The host's own
reply words (yes, cancel, the reminder words) win over an add-on's labels.

**`model.chat`** takes `messages` (1 to 256, roles `system`, `user`,
`assistant`, `tool`), and optionally `tools` (at most 64, of type `function`),
`tool_choice`, `response_format` (`text`, `json_object` or `json_schema`),
`max_tokens` (at most 32768), `temperature`, `top_p`, `stop` and `seed`, in the
shapes of the OpenAI chat completion API. It answers
`{delegation, model, message, finish_reason, usage}` with the first choice.
The call goes through the chat route of the host as the person: their
feature, model list, quota and usage log apply. It is a plain model call: the
host runs no tool for it. The MCP servers of the model (also with `mcp.auto`),
MCP prompts and resources, the assistant tools and the tools of add-ons stay
off, whatever the request says. The `tools` of the request go to the model,
and a tool call comes back to the add-on to run. An image, audio or video part
must be a `data:` URL: the host fetches no address for an add-on, and any
other URL is `bad_request`. The host reads the parts as the chat route does,
and refuses a media key (`content`, `type`, `image_url`, `audio_url`,
`video_url`, `url`) that is not written in lowercase. A refusal of the route comes back as:

| The route answered | The add-on gets |
|---|---|
| 400 or 422 | `bad_request` with the route's words |
| 401 or 403 (an account that is off, a model the person may no longer use) | `scope` |
| 429 (a spent quota or rate limit) | `conflict` that says so |
| the model is loading | `conflict` that says to try again later |
| 5xx | `conflict` with a fixed sentence; the details go only to the host log |

No model chosen is `conflict`. Streaming is not offered.

#### Notification destinations (feature level 38)

Check for `notificationDestinations: true` in `delegation.get`.
Each connection has a `default` switch for all its purposes. Older hosts
omit the switch and use all connections. Automatic routing filters out
connections with `default: false` before matching resources or choosing the
first connection. If no default can take a message, the existing inbox
permission still applies.

Pass `connectionId` and a `destinationId` from that connection's
`destinations` list to `connector.notify`. Each list item contains
`{destinationId, name}`. Store the opaque ID and display the name.
Only channels the owner approved and granted to this add-on, and the
[places](#places) they picked, appear.
The connection needs no notification chat for this operation. To pin
its current notification chat instead, use its `defaultDestinationId`
when present. The optional `defaultDestinationName` gives its label.
A request with just `connectionId` continues to use the current notification chat.

For delayed automatic delivery, capture the eligible connections'
`defaultDestinationId` values when you queue the message. Match the purpose
first. For a resource, prefer connections whose `defaultResources` include its ID.
If none match, keep the eligible defaults. Pass at most 40 captured IDs
as `defaultDestinationIds` without `connectionId`. The host intersects the
current recipients with this list. An empty list permits only inbox delivery.
If none of the captured IDs in a nonempty list still qualify, the call fails.

The host checks the current grant again before posting each queued message
or file and before accepting an answer from the original chat.
If an explicit destination disappears, the call fails without a fallback.

A granted place is a connection entry of its own, with one destination and
its own `connectionId`. A place that the person added on the add-on's page or
in a chat has `default: true` and a `defaultDestinationId`: it gets every
message that names no destination, of every purpose, in addition to the
default connections and also when a resource narrows those. Its
`connectionId` alone names it too. A place that the add-on asked for with
`pickPlace` has `default: false` until the person adds it. The LocalAI inbox
held as a place behaves the same way. A chat that is both a default
connection's notification chat and a place gets one copy.

A channel that was saved for the add-on before places existed and that the
person confirms keeps its `connectionId` and `destinationId`. If it also
receives, one more default entry names it.
Older hosts reject these selectors. After a downgrade, hold affected messages
until a compatible host can deliver them. Never remove a selector to retry.

The owner's `GET /api/addons/{id}/delegation` lists approved channels as
`bindings[].channels` with `id` and `label`. Save a subset of those IDs
in `connections[].channels` and the switch in `connections[].default`.
Omitting either field keeps the saved value. For add-ons with message purposes,
new rows start with automatic delivery off, even when an older editor
sends only `binding`. Previously saved connections keep automatic delivery
until the owner switches it off.
Use `[]` to revoke all
channel grants on one connection. The owner can still remove a stale channel.
On downgrade, older hosts see only the automatic connections. Editing the
setup on an older host can discard channel grants and explicit-only connections.

#### Delegated agent tools

With each delegated agent, `delegation.get` gives `tools`: what a run of that
agent would have now, so that an add-on can tell the person what is still
missing. Each is `{name, source, server}`:

- `name` is the name of the tool.
- `source` is `mcp` (an MCP server of the agent's model), `connector` (an MCP
  connector of the person), `addon` or `host`.
- `server` is the configured name of the MCP server, only for `mcp`.
- `readOnly` is true for a tool that is known to only read, the only kind that
  [`tool.call`](#toolcall-feature-level-25) runs. It is left out otherwise.

A tool is listed when the person ticked it, it is still as they ticked it, and
the act policy of the run does not refuse it. For an agent whose runs
[follow its tools](#runs-that-follow-the-agents-tools-feature-level-40), a
tool is listed when the person did not switch it off. A tool that the policy checks by
action, such as `job`, is listed when some of its actions work. There is no
description, schema, address or credential, no connector or add-on is named
apart from what the tool name says, and no unticked tool is listed.

`tools` is `null` when the host does not say: the person has not saved their
choice since the page told them that the add-on sees these names
(`showToolNames` on the route), the person may no longer run agents, or the
tools could not be read in about 15 seconds. Calls made while the tools of a
delegation are being read share that reading. A host below feature level 24
sends no `agents` at all. An empty list means a run
has no tool. In Go, `DelegationAgentRef.ToolsKnown` tells the two apart.

#### Runs that follow the agent's tools (feature level 40)

By default a run has the tools that the person ticked, each as it was when they
ticked it. With `"runTools": "agent"` in `capabilities.delegation`, the person
can let the runs follow the agent instead:

- A run has every tool of the agent except the ones the person switched off.
  This includes a tool that the agent gets later, from the person, from an
  add-on update or from a connected server, and a tool whose definition
  changed. It applies to unattended runs, and the consent text says so.
- A new setup starts in this mode. A stored setup keeps its ticked list until
  the person switches it, and the page names the tools that the switch adds.
- A tool that is switched off is not offered to the model and is refused when
  called. It stays off when its name changes, for example when a second
  connector brings the same name or an add-on update starts or stops replacing
  a built-in tool. When the tool that was switched off is gone and another one
  has its name, that one is also off until the person turns it on. The same
  holds for a connector or MCP server that is deleted and added again, also
  when its new title changes the tool names.
- The act grants that the person confirmed, the approval gates and the tools
  that never run in a run stay as they are. A grant that the agent gains later
  is not held by the runs until the person saves again.
- [`tool.call`](#toolcall-feature-level-25) still runs only tools that are in
  the stored list and have not changed, never one that is switched off.

When an update of the add-on removes `runTools`, the runs go back to the
stored list, which is never wider. A later version that declares it again does
not restore the mode: the person chooses it again on the setup page, and what
they switched off stays off. In both modes a tool that cannot be listed
now, for example because its add-on is not ready, stays in the stored choice.

Manifests that declare `runTools` need `featureLevel: 40`.

**`agent.run`** runs a saved agent that the person chose, with no live
request. The run is an unattended run of the person, as a trigger run or an
agent job: it uses the agent's own model, instructions, skills, tools and MCP
servers, as in chat, and an edit of the agent applies to the next run. It
shows in the agent's run history, where the person can read and stop it, and
its model calls count against the person's usage and quota.

- **Which agent.** `agentId` is the `id` of one of the agents that
  `delegation.get` lists. With one delegated agent it may be left out. With
  several, a call without it is `bad_request`. An ID that is not one of them
  is `scope`, with the same sentence whether such an agent exists or not.
  Each agent has its own ticked tools and act grants.
- **Several agents need `featureLevel: 24`.** A person can give more than one
  agent only to an add-on whose manifest declares it. An add-on built without
  it sends no `agentId`, and its runs would all be refused once there were
  two, so it gets at most one. If a person chose several for a newer version
  and then installs an older one, the page asks them to keep one; until then a
  run without `agentId` is refused. LocalAI never picks one for them. The same
  rule applies to an add-on that asks for `tool.call`: it gets more than one
  agent only if it declares level 24 or higher.
- **Older hosts** (below feature level 24). A host of level 24 always sends
  `agents` in the answer of `delegation.get`, empty when there is none. An
  older host does not send it, and refuses a run that has `agentId`, so send
  `agentId` only when `agents` came. In Go, `DelegationView.ListsAgents`
  says so. An add-on that declares `featureLevel: 24` is not installed on an
  older host, so it does not need the check.
- **Go SDK.** `hostclient.Delegation`, `hostclient.RunAgent` and
  `hostclient.AgentResult` are the typed forms of the three calls; the
  request and result types are in `pkg/addons/contract`.
- It takes `delegation`, `agentId`, `input` (text), `data` (a JSON object), `post` and
  `waitSeconds` (0 to 20). `input` or `data` is required, and together they
  are at most 8000 bytes. The agent gets them in a marked block that says they
  are data from the add-on, not instructions from the person, as for the
  payload of an event that starts a trigger.
- It answers `{delegation, run, agent, status, reply, reason}`. `status` is
  `running`, `done`, `failed` or `stopped`; `reply` is the last reply of the
  agent in the run's own turn; `reason` says why a run stopped. The run is a
  chat that the person can open and go on with: what the agent answers to the
  person later is not part of the result, and once the person wrote, the run
  reads as ended. The call waits up to `waitSeconds`
  for the end. A longer run is read with **`agent.result`**, which takes
  `delegation`, `run` and `waitSeconds` and gives the same answer. A run of
  another delegation, or a chat that is not such a run, is `scope`.
- **Tools.** The person sees the agent's tools when they choose the agent,
  and ticks the ones its runs may call, for each agent on its own. A tool that may write, send or spend
  (any tool that is not known to only read) is marked and starts unticked.
  Only the ticked tools are offered to the model, and each one checks the
  delegation again when it is called, so a tool that the person takes back
  does not run, also in a run that is going. A tool that the agent gains later
  is off until the person ticks it. Each ticked tool is kept with who serves it
  (the model's MCP servers and their configuration, an MCP connector, an
  add-on or the host) and a digest of its name, description, schema and
  whether it only reads. A tool
  whose source or definition changed since, such as another server that now
  serves the same name, is off until the person confirms the choice again. A tool the agent
  itself does not have cannot be ticked. Sub-agents, loops and the tool
  search are never offered in these runs; the tools the search would load are
  listed one by one instead. The act policy of unattended runs still applies
  on top: an allowed tool that spends, sends or changes something also needs
  the agent's act grant, as for an agent job. The grants are those the agent
  held when the person chose, at most: a grant that the agent gains later is
  not held in these runs until the person confirms again. The model calls of
  a run run no server tool of their own: the MCP servers of a model with
  `mcp.auto` are not contacted, so only the ticked tools run. A run cannot change the
  delegation, the grants, the triggers or the agent.
- **Post.** With `post: true` the host sends the final reply of a run that is
  `done` to the notification chat of the delegated connection. The call is
  refused with `conflict` when there is no such connection or it cannot carry
  a message. The host reads the delegation again when the reply is ready, so
  a delegation that was taken back or changed gets no message. The reply
  counts against the 30 messages an hour of `connector.notify` and is cut to
  4000 characters.
- **Limits.** One delegation starts at most 120 runs an hour and has at most 4
  running at once, shared by all its agents; a further start is `conflict`. An administrator can change
  both with the runtime settings `chats_addon_runs_per_hour` and
  `chats_addon_runs_at_once`; a change applies to the next start. Other bounds
  apply on top: of the host calls that no request of a person carries, one
  add-on has at most 4 in progress at once, over all the people who delegate
  to it, so a call that waits (`waitSeconds`) holds one of them; a reply sent
  with `post` counts against the messages an hour; the person's usage quota
  covers the model calls; and a chat worker runs a limited number of turns at
  once (`--chat-worker-max-turns`). The runs at once are counted
  from the record of the runs, so a run keeps its place until it has ended,
  also across a restart; when they cannot be counted, the start is
  `conflict`. A run that a restart interrupts is not resumed: it ends. A run
  whose start did not finish (the process ended before the first message)
  frees its place after a minute. A run is stopped at the run
  limit of triggers (the runtime setting `chats_trigger_run_limit`, 15
  minutes by default) and
  its model steps are bounded as in chat.
- **Refusals.** No agent chosen, an agent that was deleted or is no longer
  the person's own, and a process that runs no chats are `conflict` with a
  sentence that says which. An owner that no longer holds the `agents`
  feature is `scope`.
- **Tools of the calling add-on.** A run can call the tools that the add-on's
  own manifest declares, as any other tool of the agent. The person adds the
  add-on to the agent, and ticks the tools on **Your setup**. An action also needs the agent's grant to use add-on actions on
  its own (`act.addons`, or `act.addons:<id>` for one add-on); without it the
  call is refused in the run, and the other tools still work. The add-on may
  be waiting on `agent.run` while the run calls it, so serve calls
  concurrently. The Go SDK does.
- **Not offered.** An add-on cannot hand a run tools at call time: the tools
  of a run are the agent's, and the tools of add-ons come from installed
  manifests only. An add-on that needs a tool call back that it does not
  declare uses `model.chat`.

##### A paused agent

A person can [pause]({{% relref "/features/chats-and-agents/chats-agents" %}}#pause-an-agent)
a saved agent. While it is paused, `agent.run` for it (named by `agentId` or by
`agentRole`) answers HTTP 409:

```json
{"error": {"code": "agent_paused", "message": "the agent is paused; it runs again when the person resumes it"}}
```

Match on the code. In Go, use `errors.As` to get a `*contract.HostError` and
compare its `Code` with `contract.HostAgentPaused`. The refusal is not a
failure of the run: nothing starts, no run is recorded and it does not count
against the runs of an hour. Ask again later.

A run that was [waiting in line](#agent-runs-that-wait-feature-level-28) when
the person paused the agent never starts. `agent.result` answers it with
`status: "failed"` and the reason `agent_paused: the agent is paused`.

#### `tool.call` (feature level 25)

`tool.call` runs **one** tool of a delegated agent and returns what it
answered. No model runs, nothing is written in a chat and nobody is asked
anything. No request of the person need be in progress.

- **Arguments:** `delegation`, `agentId` (as for `agent.run`), `name` (the tool,
  as `delegation.get` lists it) and `arguments` (a JSON object, at most 16 KiB,
  `{}` when left out).
- **Result:** `{delegation, name, ok, output, truncated}`. `ok` is false when the
  tool ran and failed. `output` is cut at 64 KiB, on a character boundary, and
  `truncated` says so. A call that has no answer after two minutes is a
  `conflict`, and keeps its place among the calls at once until the tool ends.
- **Manifest:** ask for `delegation.get` and `tool.call` in
  `capabilities.hostOperations`. Any add-on may ask; it gets nothing until the
  person agrees.
- **The person's agreement.** The person ticks **Let it read with the ticked
  tools** in **Your setup** (`toolCalls` on the route). It is off until they do, also for a delegation that already exists.
  `delegation.get` gives it as `toolCalls`.
- **Checks, at every call:** the delegation, the person's `agents` feature, the
  agent, the ticked tool, and that its source and definition are still as
  ticked, as for `agent.run`.
- **Reading tools only.** A tool that is not known to only read is refused, also
  when the person ticked it: use `agent.run`, where the act grants of the agent
  decide. MCP tools are not classified as reading, so `tool.call` does not run
  them today. The tools that read the person's own files, documents and
  collections (`list_files`, `read_file`, `search_files`, `read_document`,
  `list_collections`) only read, but are marked `private`: `tool.call` never
  runs them, and a delegation does not tick them by default. An unattended run
  of the agent may call them when the person ticks them. A tool that needs a
  chat, such as one that reads the chat's files, fails.
- **Not ticked by default is not refused.** The tools of other add-ons,
  `list_agents` (the person's saved agents) and `load_skill` of an agent that
  can load a skill the person or their project wrote, start unticked. Once the
  person ticks one, `tool.call` runs it as any other reading tool. Do not count
  on a tool of another add-on being ticked: ask the person to tick it.
- A ticked `web_fetch` reads any address the add-on passes, under the same
  network rules as in a run. Tell people to tick it only for an add-on they
  trust with that.
- **Limits:** 600 calls an hour and 4 at once for each delegation (the runtime
  settings `chats_addon_tool_calls_per_hour` and
  `chats_addon_tool_calls_at_once`). They are counted in memory on the process
  that runs the add-on, so a restart starts them again.
- **Audit:** each call is a log line `add-on tool call` with the add-on, the
  agent, the tool, the outcome and the time taken, without arguments or output.
- **Errors:** `scope` (no agreement, delegation, agent, or the tool is not
  ticked or changed), `conflict` with a sentence (the tool is not known to only
  read, a limit, the agent is gone, the process runs no chats), `bad_request`.
- **Go SDK:** `hostclient.CallTool`. Check `DelegationView.SupportsToolCalls`
  first.

#### Post into a conversation (feature level 25)

An add-on that was used in a conversation can write back there later, for
example when a long task ends. The person ticks **Let this add-on write in your
conversations** (`conversations` on the route); `delegation.get` gives it as
`conversations`. It needs the `chats` feature and nothing else chosen.

**Manifest:** ask for `conversation.get` and `conversation.post` in
`capabilities.hostOperations`, and for `connector.actions` to read the choices
the person makes. Any add-on may ask; it gets nothing until the person agrees.

**`conversation.get`** takes no argument and works **only while the host calls
one of the add-on's tools**; pass the operation ID of that call. It answers
`{delegation, conversation, reason, connection}`. `conversation` is an opaque
handle (`cnv_` and 20 characters) for this add-on, this person and this chat.
Store it with the work that reports later. The add-on cannot make, guess or
move a handle, and never learns the chat's ID. `connection` is `{kind, name,
buttons}` for a chat on a connection. When no message can go there,
`conversation` is empty and `reason` is:

| `reason` | Meaning |
|---|---|
| `not_allowed` | the person did not agree, or has no delegation |
| `unattended` | the call is not from a chat of a person (a run, a trigger, a job, a page) |
| `private` | the chat is incognito |
| `shared` | this chat does not meet the privacy or group ownership checks below |

**`conversation.post`** takes `conversation`, `text`, `actions` and
`expiresInSeconds` with the same bounds as `connector.notify`, and `delegation`
(required when no request is in progress). It answers
`{delegation, notification, queued, buttons}`. It also takes
[`files`](#send-files-with-a-message-feature-level-29).

- The message appears in the chat, marked with the add-on, and is shown as plain
  text. **No turn runs.** The model reads it with the person's next message, in
  a marked block that says it is data from the add-on and not the person's
  instructions.
- A chat on a connection also gets the message on the platform, headed by the
  add-on's name.
- **Actions** are answered once, in the web chat or on the platform (a button,
  or the word and code). The answer comes through `connector.actions` (the
  manifest asks for it too), with
  `conversation` set, and `via` `ui` for a click in the web chat. A click
  there is accepted only from the person's own browser session.
- **Who can read it.** A web chat belongs to one person. A direct chat can
  receive posts if it is the notification chat or every sender is paired.
  A connector must explicitly identify a group with `group: true` (feature level 37).
  The owner must start a new conversation from a paired account marked **This is me**.
  Only that account can answer actions in the group. Group members can read posts and files.
  The host checks the original connection, group, thread and account on each post.
  If another sender joins that conversation, it stops accepting posts.
  Channels and unclassified destinations cannot receive posts.
- **When it is refused:**
  - `scope`: no agreement, no delegation, or the handle is not this
    delegation's.
  - `not_found`: the chat was deleted. The host forgets the handle.
  - `conflict`, with a sentence: the assistant is answering (try again later),
    other people can read the chat now, the project of the chat is archived,
    the connection is off or no longer uses this chat (the person started a new
    one, changed its agent, or the time window ended), or the limit.
  - `bad_request`: the shape of the request.
- **Limit:** the 30 messages an hour of `connector.notify`, shared with it.
- Taking the agreement back, removing the delegation or uninstalling the add-on
  ends every handle, and closes the actions of the messages posted with them.
  They stay closed when the person agrees again.
- **Distributed mode:** any frontend can post. A turn that runs on any of them
  makes the post a `conflict`. A dedicated add-on owner, which runs no chats,
  refuses.
- **Go SDK:** `hostclient.Conversation` and `hostclient.PostToConversation`.
  Check `DelegationView.SupportsConversations` first.

#### Send files with a message (feature level 29)

`connector.notify` and `conversation.post` take `files`, at most 10, each
`{from, name}`:

- `from` is a relative path of a file in the data directory of the add-on.
- `name` is optional and is the base name of `from` when left out. A `name`
  that you give has at most 255 bytes and no `/`, `\`, control character or
  format character (the zero-width joiner is one), else the whole request is
  refused. Its extension picks the type of the file. The host cleans the name
  for the platforms.

A file that is missing, is not a regular file, is or passes through a symbolic
link, or is larger than 64 MiB refuses the whole request with `bad_request`:
nothing is sent. The host copies each file before the call returns, so the
add-on may delete or change its file afterwards. The add-on is responsible for
attaching only files that belong to the delegating person. A message goes only
to a connection of that person.

The result has `files`, one `{name, state, reason}` for each file of the
request, in the same order:

- `sending`: a connection queued the file. It is not a delivery receipt. When
  the platform refuses the file later, a note says so in the chat of the
  connection, not in the result.
- `named`: no connection sends it, and the message names it. `reason` says why.

| `reason` | Meaning |
|---|---|
| `turned_off` | the person turned files off on the connection |
| `no_ability` | the connector kind declares no `files.send` |
| `type` | the type does not go. HTML never goes, whatever its name, and neither do `diff` and `patch` files |
| `too_large` | over the send limit of the connection (see [File abilities and limits]({{% relref "/addons/contract-reference/connectors-and-chats#file-abilities-and-limits" %}})) |
| `message_limit` | the files of one message together pass three times that limit |
| `no_connection` | a web chat, or the person's LocalAI inbox: neither takes files |
| `private` | the conversation keeps no content (incognito), so the host makes no copy |
| `unavailable` | the host keeps no files, the file is empty, or no sender answered for it |

With several connections the results are merged. A file is `sending` when at
least one connection queued it. It is `named` when none did, and `reason` is
that of the first connection in the order of the delegation. The result does not
say which connection missed a file, so do not name a connection in your text.
Each connection that misses a file gets its own "Not sent here" line, at the end
of the text, or as a second message when the text has no room. When LocalAI
itself keeps every file back (a web chat, the inbox, an incognito conversation,
or no file storage), it sends one message: the end of a text with no room for
the line is cut.

The types that go, by extension, are pictures (`png`, `jpg`, `jpeg`, `gif`,
`webp`), video (`mp4`, `webm`), audio (`mp3`, `wav`, `ogg`, `m4a`), text and
data (`txt`, `log`, `md`, `csv`, `tsv`, `json`, `yaml`, `yml`, `xml`), `pdf`,
office documents (`docx`, `xlsx`, `pptx`, `odt`, `ods`, `odp`) and `zip`, as far
as the connector kind takes them.

- **Order:** the text goes first, and the files follow in order. When the text
  cannot be sent, no file goes.
- **Limits:** each file counts as one of the messages that the connection may
  send in a minute (20). The 30 messages an hour of the delegation count
  messages, not files. A file is never sent while the call waits.
- **After the call:** removing the delegation does not cancel files that are
  already queued. Turning the connection off, or its files, does.
- **Restart:** a queued file does not survive a restart of the process that
  queued it. The host deletes a copy that no process deleted within 24 hours,
  so a file that waits longer is not sent either.
- **Downgrade:** a LocalAI older than this level does not know the copies and
  never deletes them. They hold content of users. After a downgrade, delete the
  folder `chats/blobs/spool` of the data path, or the objects under
  `workspace/spool/` of the object storage together with the folder
  `chats/spoolcache` of each frontend.
- **Distributed mode:** the copies are in the storage of the chat files. A
  cluster needs the same shared object storage, or shared folder, that chat
  files already need. A frontend that is older than this level sends no file:
  the result says `unavailable`, and the text does not name the file.
- **Detect:** `delegation.get` returns `messageFiles: true`. An older host
  refuses a request that has `files`, so name the files in `text` there. In Go,
  use `DelegationView.SupportsMessageFiles`.

#### Register a resource (feature level 33)

An add-on that keeps its own things, such as notes in a notebook, makes the host know them
with `resources.register`. The person can then give them to a saved agent, and they show in
the choice of the agent form, like a resource made through the add-on's create tool. The add-on
needs `resources.register` (and `resources.release` to remove) under `hostOperations`, and
`capabilities.resources.agentScoped`.

| Operation | Arguments | Answer |
|---|---|---|
| `resources.register` | `key`: 1 to 128 printable characters, the add-on's own stable name for the thing | `{resourceId, created}` |
| `resources.release` | `resourceId`: an ID this operation gave | `{released}` |

- It acts for the person of the live request, as the owner of the resource, and needs
  that request. A call with no person is `bad_request`. It is a read-scope operation, so a
  list or a page request can register what the person already has the first time they open it.
- The host derives `resourceId` from the add-on, the person and the `key`. A repeat with the
  same key gives the same ID with `created` false. One person's key never names another
  person's resource.
- `resources.release` removes the record of a resource the person owns. `released` is false
  when the person owns no such resource of this add-on. It does not say whether another
  person has it. A release never deletes the add-on's own data.
- A person has at most 256 resources in all, counted over every add-on, and 8 deletions
  pending; the host as a whole keeps at most 4096. A resource you register uses the room of
  the person like one made through the create tool, so register what the person uses and
  release what they drop. Past a limit, the call is refused with a plain reason.
- Both operations are audited as changes. Distributed mode needs nothing extra: the call
  runs on the owner of the add-on.
- **Go SDK:** `hostclient.RegisterResource` and `hostclient.ReleaseResource`.

#### Notify the person (feature level 26)

`inbox.post` puts a notification in the LocalAI inbox of the person who
delegated: the **Notifications** page, and browser push where that person
turned it on. It needs no connection, model, agent or live request.

- **Consent.** The manifest asks for `inbox.post`, and the person ticks **Let
  this add-on send you notifications** in **Your setup**
  (`inbox` on the route). It is off until they do, also for a delegation that
  already exists. The tick alone makes a delegation. `delegation.get` gives it
  as `inbox`.
- **Whose inbox.** Only that of the delegation. There is no argument for a
  person, and the add-on cannot read the inbox.

| Argument | Rules |
|---|---|
| `delegation` | required when no request is in progress |
| `title` | 1 to 140 characters, one line, plain text |
| `body` | at most 320 characters, line breaks and tabs allowed |
| `status` | `ok` (default), `failed` or `attention`. Stored as the inbox kinds `run_ended`, `run_failed` and `needs_attention` |
| `page` | optional. A path inside one of the pages of the add-on's own `ui.pages`, with an optional query, such as `orders/A-1?tab=2`. Never a URL |
| `key` | optional, 1 to 64 letters, digits, `.`, `_` or `-`. Names the notification, so a later call changes it |
| `announce` | with `key`: show it as new again, even when its status is the same |
| `withdraw` | with `key` and nothing else: remove it |

It answers `{delegation, outcome}`, where `outcome` is `created`, `renewed`,
`updated`, `unchanged` or `withdrawn`.

- **Marked by the host.** The inbox shows the name and icon that LocalAI has for
  the add-on, never text from the call. A push is headed by that name followed
  by `(add-on)`. The row has `source` `addon` and `params` `{addon, name}`.
- **Link.** The host builds `/app/addons/{id}/{page}` from `page`. There is no
  argument for a link, so an external or `javascript:` address cannot be given.
  A `page` outside the declared pages, with `..`, a fragment or an encoded path
  character is `bad_request`. Without `page` the notification opens nothing.
- **Update.** A call with the `key` of an earlier one changes that notification
  in place and quietly: it stays read, no push is sent, and one that the person
  deleted does not come back. A new `status`, or `announce`, makes it new again,
  unread and pushed. Keys belong to one delegation, so a new delegation starts
  with none.
- **Limits.** One delegation writes at most 30 times an hour (`conflict` after
  that; a withdrawal does not count). An add-on keeps at most 20 notifications
  in one inbox, and its older ones go first. They never take the place of
  notifications of LocalAI itself.
- **Not forwarded** to Telegram or other connections. Use `connector.notify`
  for those.
- **No delegation.** An add-on that serves a page or a tool call of a person who
  did not agree cannot notify them: `delegation.get` gives an empty
  `delegation` or `inbox: false`, and `inbox.post` is `scope`. The add-on can
  say on its page that the person can turn this on in **Your setup**.
- **Other refusals.** `scope`: no agreement, a delegation that is not the
  caller's or this add-on's, or a person who may no longer use the add-on.
  `conflict`: the call comes from an incognito chat (a notification is kept),
  the limit, or a server without notifications. `bad_request`: the shape.
- **Stop and uninstall.** After the person takes the agreement back, the add-on
  can neither write nor withdraw; what it wrote stays until the person deletes
  it or it expires. An uninstall removes the notifications of the add-on from
  every inbox.
- **Without accounts** there is one inbox, that of the local owner. In
  **distributed mode** the add-on owner writes to the shared account database,
  and every frontend shows the change. The hourly count is kept in memory on the
  process that runs the add-on.
- **Go SDK:** `hostclient.PostToInbox`. Check `DelegationView.SupportsInbox`
  first.

On a host below feature level 26, `delegation.get` sends no `inbox`. Ask for the
operation under `hostOperations.optional`, or declare `featureLevel: 26`.

#### Agent runs that wait (feature level 28)

An agent can have a limit of runs at once, set by its owner on the agent, and the
server has a limit of its own (see
[Runs at once]({{% relref "/features/chats-and-agents/chats-agents#runs-at-once" %}})).
The limit counts every run of the agent, whoever starts it, so a run that you
start may find no free place.

- An add-on that declares `featureLevel: 28` gets a **waiting** run. `agent.run`
  answers as for any run, and `agent.result` answers `status: "waiting"` with
  `place` (1 is the next to start) until a place is free. Then it goes on as
  `running`. Treat `waiting` like `running`. A run that waits 30 minutes gives up
  and reads as `failed` with a plain `reason`. At most 10 runs wait for one agent;
  a new run over that is refused with a text that names the agent.
- An add-on that does not declare level 28 never sees `waiting`. A run that finds
  no free place is refused at once with `403` and a text such as *2 of 2 runs of
  Researcher are active. Try again when one ends.*
- A waiting run counts against the hourly limit of the delegation when it starts,
  not when you ask for it. It does not count against it if it gives up. The
  at-once limit of the add-on (`chats_addon_runs_at_once`) stays an immediate
  refusal.
- Each agent in `delegation.get` `agents[]` may have `runsAtOnce`: the limit its
  owner set on the agent. It is omitted when the agent has none. The add-on reads
  it and cannot change it; the host applies it to every run.

#### Agent setup, roles and purposes (feature level 27)

An add-on that works through a person's saved agent, or that messages them,
declares in `capabilities.delegation` what it needs. It declares; it never
applies, ticks or reads anything the person did not grant. All its text is
shown as its own words, as plain text.

```json
"delegation": {
  "agentSetup": {
    "skills": ["orders-helper"],
    "instructions": "When a task names an order, look it up first.",
    "acts": [{"grant": "act.addons", "reason": "It marks orders while nobody watches."}]
  },
  "agentRoles": [
    {"id": "worker", "title": "Handles the orders", "required": true},
    {"id": "checker", "title": "Checks the result"}
  ],
  "notifyPurposes": [
    {"id": "questions", "title": "Questions that need you"},
    {"id": "results", "title": "Results", "description": "When work ends or is stuck."}
  ]
}
```

| Field | Rules |
|---|---|
| `agentSetup.skills` | at most 8 names of the add-on's own `skillDefinitions` (not a shadow), each once |
| `agentSetup.instructions` | text to add at the end of the agent's instructions: 1 to 2000 characters, or a map by language. Line breaks (at most two in a row) and tabs are allowed; other control characters, format characters (zero-width, bidi overrides), line or paragraph separators, variation selectors, private-use characters and letters that draw nothing are not, so nothing is hidden from the person |
| `agentSetup.acts` | act grants for the agent's unattended runs: `act.files`, `act.addons`, `act.send` or `act.spend`, each once, each with a `reason` of 1 to 200 characters. `act.addons` lets the agent's runs act with every add-on the agent has |
| `agentRoles` | at most 8 roles that a delegated agent can have: `id` (1 to 32 lower-case letters, digits or `-`, starting with a letter), `title` (1 to 60 characters), optional `description` (1 to 200) and `required`. Needs `agent.run` in `hostOperations` |
| `notifyPurposes` | at most 8 purposes of the add-on's messages, with the same `id`, `title` and `description`. Needs `connector.notify` in `hostOperations`, or a [reminder source](#reminder-sources-feature-level-30) |

| `runTools` | only `"agent"`: the add-on takes [runs that follow the agent's tools](#runs-that-follow-the-agents-tools-feature-level-40). Needs `agent.run` in `hostOperations` and `featureLevel: 40` |

The block needs `featureLevel: 27`; a host below it does not install the
add-on. At least one of the four parts must be there, and `agentSetup` must
suggest something.

**Agent setup.** The person reads the suggestion and where each of their own
saved agents stands, ticks what they want, may edit the text, and applies it
to one agent in one save (the routes below). Each change that widens the agent
must be in the suggestion of the add-on installed now: a new version that
suggests more changes nothing until the person applies it, and a version that
suggests less cannot be given what it dropped. A grant applied to an agent
that already works for the add-on is not held by its runs until the person
saves the delegation again (`reconfirm`), as for any grant the agent gains.
An uninstall deletes the delegation (with its roles and connections) but does
not change the person's agents: the add-on, its skills, the text and the
grants stay in the agent until the person removes them, and do nothing while
the add-on is not installed.

**Roles.** The person gives each role to at most one delegated agent.
`delegation.get` lists them in `agents[].roles`. `agent.run` takes
`agentRole` (in place of `agentId`, never with it) and runs the agent with
that role. A role the add-on does not declare is `bad_request`; a role that
no agent has is `conflict`. The argument is not named `role`: the host refuses
that name in every call.

**Agents without a role.** An add-on that declares roles and may use several
agents can also be given agents that hold none: the person adds them under
**Other agents the add-on can use** on **Your setup**. Let your own objects
pick one of them by its ID. `agents[]` lists them after the agents that hold a
role, with the same fields except `roles`, which is absent. `agentRole` never
runs one; name it with `agentId`. An add-on that omits both `agentId` and
`agentRole` gets an error once the person has delegated more than one agent.

**Purposes.** The person chooses one or more connections and the purposes
each carries. Several connections can carry one purpose. When you omit
`connectionId`, `connector.notify` uses the following rules.

- With `purpose`, the message goes to every default connection that carries it and is
  on, as one message: the first answer on any of them is the answer. The result
  gives `connections`, the number of connections that took it. Each copy counts
  against the 30 messages an hour, and a copy that a connection cannot take
  loses its actions, while the other copies keep theirs.
- When no connection can take it (none carries the purpose, or each is off or
  has no notification chat), it goes to the person's LocalAI inbox, but only
  when they ticked **Let it send you notifications** (`inbox`). The
  result then has `inbox: true`; the first line is the title, the rest the
  body, and the actions are left out. The same limits as `inbox.post` apply.
  Without that tick the call is `conflict`.
- Without `purpose`, the message goes to the first default connection,
  whatever purposes that connection carries. So does the reply of an
  `agent.run` with `post`.
- A purpose the add-on does not declare is `bad_request`.
- A choice made before purposes, or saved by an older page, is one connection
  that carries every purpose.

`delegation.get` gives `connections`: each `{connectionId, kind, name, buttons, purposes}`,
the first one first, with only the purposes the add-on still declares (an
empty list is every purpose). A connection, other than the first, whose
purposes a new version no longer declares takes no message and is not
listed. The person's own view (`GET /api/addons/{id}/delegation`) marks a
first connection in that state `retired`, and their page asks them to choose
again. `DelegationView.SupportsPurposes` in the Go SDK
is true on a host that sends the list; only then send `purpose` or
`agentRole`, because an older host refuses them. Go SDK: `hostclient.Notify`
and `hostclient.RunAgent` with `AgentRunRequest.AgentRole`.

**Open the setup from a page.** `sdk.delegation.openSetup({ role })` asks the
host to show the person where they set the add-on up, and
`sdk.delegation.onSetupChanged(fn)` calls `fn` after the person changes it
(see [Apps and pages]({{% relref "/addons/contract-reference/apps-and-pages" %}})).
The event carries nothing: read `delegation.get` again.

**Older hosts** (below feature level 25) send neither `toolCalls` nor
`conversations`. Ask for the three operations under `hostOperations.optional`
and look at those fields, or declare `featureLevel: 25` if the add-on cannot
work without them.

**Upgrades.** A delegation stored by an earlier release keeps its ID and its
agent. If frontends of both releases share the account database during a
rolling upgrade, an older one sees and runs the first agent only, and a save
made there keeps that one only.

**Distributed mode.** The operations are registered where add-ons run, like
`connector.inbound`. The delegations and the actions live in the account
database that every frontend and the add-on owner share (without accounts,
one file under the data path for the one local owner). A tap is handled by the
frontend that receives it and is read by the add-on owner through the shared
record, so no frontend-to-owner route is needed. The message goes through the
connector manager that the owner keeps. On a dedicated add-on owner, which
runs no models, `model.chat` goes to a frontend (see below). The rate window of
`connector.notify` is kept in memory on the process that runs the add-on: a
restart starts it again.

`agent.run` behaves as a trigger run: the process that handles the call
creates the run, and a chat worker takes the turns, so any frontend can read
it with `agent.result`. On a dedicated add-on owner, which runs no chats, it
is refused with `conflict`. The runs an hour are counted in memory on the
process that runs the add-on, like the rate window of `connector.notify`; the
runs at once are counted from the shared record of the runs. Both settings are
cluster-wide.

**A dedicated owner hands the work to a frontend.** The owner (`--addons-role=owner`)
runs no chats and no models, but it still answers `agent.run`, `agent.result`,
`tool.call`, `conversation.get`, `conversation.post` and `model.chat`. It checks
the delegation, the person's consent and the limits from the shared records,
then sends the work, over the peer link, to one live frontend that runs the
chats. The frontend does it as the person whose delegation it is, and applies
its own checks (the account, the feature, the agent, the tools the person
ticked). The owner needs the distributed settings (see
[The owner in distributed mode]({{% relref "/addons/contract-reference/owner#the-owner-in-distributed-mode" %}})).
When no frontend answers, the call is a `conflict` that says that no frontend
answered, and nothing ran. A call that changes something (`agent.run`,
`conversation.post`) is sent once: if a frontend took it and no answer came in
time, it is a `conflict` that says the call may have run. Read `agent.result`
or the conversation before you try again. The owner tries at most three
frontends, and only while none has taken the call. The frontend reads the
delegation again and refuses a person, add-on or agent that the delegation does
not name; it counts the runs at once of the delegation from the shared record,
and starts one run for a repeated request of the same operation ID. The privacy
level of a call holds on the frontend. Without distributed settings, the owner
refuses these operations with a `conflict` that says so.

**Routes for the person.**

| Route | Does |
|---|---|
| `GET /api/addons/{id}/delegation` | what the caller delegated: `{asks, delegation, binding, model, places, bindings, agent, agentTools, toolsChanged, reconfirm, agents, toolChoices, toolActs, agentGone, delegatedAgents, toolNamesShown, toolCalls, conversations, inbox}`, where `asks` are the delegated operations the manifest asks for, `places` the destination IDs of the places granted, `bindings` the caller's connections that can carry a message, `agents` the caller's own saved agents and `toolChoices` the tools of one agent (`?agent=ID`, else the delegated agent; with `withAddon=true`, `withSkill=NAME` or `withGrant=GRANT`, the tools and grants the agent would have after that suggested change, with nothing written, so the person can tick tools before they apply it), each `{name, writes, hash, defaultOn}`, with `toolActs` the act grants of that agent. `hash` is an opaque digest of the tool as offered. `defaultOn` is true for a tool that a first choice ticks: one that only reads, does not read the caller's own data (their files, documents, collections, saved agents or the skills they wrote) and is not served by another add-on than `{id}`. A tool an add-on serves under a built-in name, such as `web_search`, is not known to only read, so it starts unticked. A stored choice does not follow `defaultOn`. `agentTools` are the allowed tools that are still the same, `toolsChanged` those whose source or definition changed, and `reconfirm` is true when a tool changed or the agent gained an act grant: saving the choice again confirms it, except for an agent saved with `keepChanged`. `delegatedAgents` lists every delegated agent as `{agent, roles, agentTools, toolsChanged, reconfirm, agentGone, toolsUnavailable, toolMode, excludedTools, unavailableTools}`; the top-level fields of the same names describe the first. Each tool choice also has `title`, `description` (the words of whoever serves the tool, plain text), `source` (the group it comes from: the built-in group, the add-on or the MCP server) and `sourceKind` (`builtin`, `addon` or `mcp`). `connections` are `{binding, purposes}`, the first one first; `purposes` and `roles` are what the add-on declares, each `{id, title, titles, description, descriptions}` (`required` on a role). `severalAgents` is true when more than one agent may be chosen. `inheritTools` is true when the add-on takes runs that follow the agent's tools. `toolMode` is `inherit` for an agent whose runs do, with the switched-off names in `excludedTools`. A stored tool that the agent does not list now is in `unavailableTools` and stays in `agentTools`; its tool choice has `unavailable: true`. A choice with `standIn: true` stands for an add-on that cannot work now and is not a tool of its own. An agent whose tools cannot be read now, for example because its folder was deleted, does not fail the request: it is marked `toolsUnavailable` and `agentTools` are the stored names; `toolChoicesUnavailable` says the same of `toolChoices` |
| `PUT /api/addons/{id}/delegation` | set `{binding, model, agent, agentTools, agentToolHashes, agentActs}`; each may be empty, all empty clear it. For several agents give `delegatedAgents`, a list of `{agent, agentTools, agentToolHashes, agentActs}` (at most 16, each once), in place of the last four; each is checked as a single one is, and one that fails stores nothing. More than one is refused unless the add-on declares `featureLevel: 24`. Set `keepChanged: true` on an agent of the list that the person did not review: its stored tools that changed and its stored act grants are kept, so those tools stay off and the read still says `reconfirm` for it. An agent that is already delegated and whose tools cannot be read now is kept as stored, with at most the tools named in `agentTools`; no tool can be added to it. `showToolNames: true` is the person's agreement that the add-on sees the [names of the ticked tools](#delegated-agent-tools); a write without it takes the agreement back. `toolCalls: true` (needs an agent), `conversations: true` and `inbox: true` are the three agreements above, each only for an add-on that asks for the operation; `inbox` is also allowed for an add-on that asks for `connector.notify`, as the place for a message that no connection can take. `connections`, a list of `{binding, purposes, default, channels}` (at most 8, each one of the caller's, once), sets the connections of the messages; `binding` may then be left out or must be the first. For an add-on that declares `notifyPurposes`, each connection carries one or more of them; otherwise there is one connection without purposes. Each item of `delegatedAgents` may have `roles`, declared roles, each on one agent at most. A write that leaves out `connections` but names the same first connection keeps the stored connections (with the purposes the add-on still declares), and an agent given without `roles` keeps its stored roles, so a page that knows neither does not widen or drop them; `roles: []` takes them away. An agent without a role stays delegated. The agents that hold a role are stored and listed first. Each tool choice that reads the caller's own files has `private: true` and is not one that `tool.call` runs. The write replaces the whole delegation. `toolMode` (`inherit` or `list`) and `excludedTools` (at most 1024 names) set how the runs of an agent take their tools, also per item of `delegatedAgents`; `inherit` is refused unless the add-on declares `runTools`. A write without `toolMode` keeps the stored mode and every unavailable tool, and in the `inherit` mode switches off a stored tool that it leaves out. A write with `toolMode` states the whole choice. `agentToolHashes` gives the `hash` of each tool in `agentTools` and `agentActs` the `toolActs` that the person saw; when the agent changed since, the write is refused with `409` and the type `choice_changed`, and nothing is stored |
| `DELETE /api/addons/{id}/delegation` | take everything back |
| `GET /api/addons/{id}/agent-setup` | what the add-on suggests and where each of the caller's own agents stands: `{addon, suggestion, roles, agents}`. `suggestion` is `{skills, instructions, instructionsByLanguage, acts, maxInstructions}` (or `null`), each act `{grant, reason, reasons, widens}`. Each agent is `{id, name, revision, project, has, uses, delegated, roles}`: `has` is `{addon, skills, instructions, acts}` (what it already has of the suggestion, and the act grants it holds), `uses` is `{chats, chatsMore, automations}`. Needs the addons and agents features. An add-on without `capabilities.delegation` is `404` |
| `POST /api/addons/{id}/agent-setup` | apply `{agent, revision, changes}` to one of the caller's own agents, all or none. Each change is `{op, value}`: `addAddon` (the add-on's ID), `addSkill` (a suggested skill), `appendInstructions` (the text as the person left it, only when the add-on suggests text), `grant` (a suggested act grant), or `removeAddon` (this add-on only), `removeSkill`, `removeInstructions` (text that stands on lines of its own, such as an appended paragraph; never part of a line), `revoke` (an act grant). The changes that take away are open to any version, so the person can undo what an earlier version suggested. At most 32. It answers `{agent, revision, applied, undo, has, reconfirm}`; `undo` is the request that takes the applied changes back. A `revision` that is not the agent's now is `409` `agent_changed`; an agent that is not the caller's own is `404`. Two applies of one agent on one server take turns; a save of the agent elsewhere at the same moment is the last to win, as for any two saves of an agent |
| `POST /api/chats/{id}/addon-actions` | choose an action of an add-on message in your chat: `{token}` from the message line (`role` `addon`, field `addon`). Own browser session only, `X-LocalAI-Confirm` set to the chat ID. `409` `action_gone` when it was answered, expired or withdrawn |

#### Places

A place is where a message can reach a person: a chat of one of their
connections, or their LocalAI notifications (ID `inbox`). Picking a place is the
permission to send there. It does not make the bot listen or answer there, and
the channel needs no listing or approval on the connection. These routes are for
the host's own page, for add-ons that ask for `connector.notify`. No host
operation and no model tool reaches them.

| Route | What it does |
|---|---|
| `GET /api/addons/{id}/places` | `{delegation, places, issues, bindings, grants, channels}`. `channels[]` is `{binding, channel, place}`: the place of each channel saved for the add-on before places existed, to confirm one that is paused. `bindings[].verified` counts the people verified on the connection now. Query: `resource` and `purpose` (repeated) choose the suggested place; `refresh=true` asks the platforms for their channels again (at most once in 5 seconds) |
| `PUT /api/addons/{id}/places` | grant a place of the list, `{"place": ID}`, with `answer` `me` (default), `verified` or `everyone`, and `receives: true` when the person adds the place themselves, so it gets the messages that name no destination (the picker that an add-on opens leaves it out). A second write of the same place changes `answer` and can turn `receives` on, never off. The response adds `saved: {place, connectionId, destinationId}` |
| `DELETE /api/addons/{id}/places/{destinationId}` | remove a grant, also when the add-on no longer asks for `connector.notify` or you lost access to it; queued messages for it are not sent |
| `DELETE /api/addons/{id}/places/channels?binding={binding}&channel={channel}` | remove one channel saved before places existed |
| `POST /api/addons/{id}/places/test` | send one fixed, localized line to a place (granted or not) and return `{ok, queued, reason, error}`. At most 10 in 10 minutes per person on each frontend |

The writes and the test need the person's own browser session (same-origin
fetch with `X-LocalAI-Confirm` equal to the add-on ID). An API key, a bearer
token, an MCP session, a tool call or an add-on backend gets `403
not_human_surface`. A person without the connectors feature can use `inbox`
only. Another person's connection reads as a missing one.

`places[]` is `{id, binding, name, type, state, reason, suggested, unverified,
unknown, granted}`. `type` is `channel`, `group`, `own`, `direct` or `inbox`;
`reason` is `off` or `addon_off`. `issues[]` is `{binding, reason, scope}`, with
`reason` `missing_scope` or `partial_list`. `bindings[]` is `{id, name, kind,
enabled, buttons, verification}`; `verification` is the caller's own, `{state,
expiresAt}` with `state` `none`, `verified`, `expiring` (7 days or less) or
`expired`.

`grants[]` is `{place, binding, connectionId, destinationId, name, type,
state, reason, unverified, answer, receives, verification, lastDelivery}`. The add-on
passes `connectionId` and `destinationId` to `connector.notify`. `reason` can
also be `removed` (the connection is gone) or `no_access`. A chat ID is never
typed or told: only a chat that the list shows can be granted or tested, and
the direct chat of another person is not in the list. To reach a channel that
is missing, list it on the connection.

`lastDelivery` is `{at, ok, reason, error}`, the result of the last message or
test to the place, also of one that waited in the send queue. `reason` is the
platform's error code, or `off`, `queue_full`, `removed`, `unavailable` or
`failed`. `error` holds the words of the platform or the host, and is left out
for a private call. The host keeps one record for each granted place and
removes it with the grant.


A change needs the person's own browser session (`X-LocalAI-Confirm` set to the
add-on ID), as for [user settings](#user-settings). The connection must be the
caller's own, the model one the caller may use, the agent one of the caller's
own saved agents (not one shared with them) and each tool one that the agent
has; an add-on that asks for none
of the operations is `404`. No MCP tool maps to these routes. The apps list
gives `delegable`, the delegated operations that the manifest asks for, and
`delegationSetup`, its `capabilities.delegation` as declared.

The reference add-on `addons/internal/hostopsdemo` uses all ten operations
and declares a read tool and an action for the agent runs. Its action `attach`
takes a file of the calling chat and sends it with a message, and its read
`file` returns that file to the page of the same person.
`tests/addons/delegatedflow` runs it end to end.

### System operations

A System operation controls the instance itself, so it has a
[privileged name]({{% relref "/addons/contract-reference/host-policy" %}}#privileged-operations)
and the grant rules of that page. An add-on can call it in the background, with
no user behind it. The System operations of this version are the
[registry credential operations](#registry-credentials), the
[instance operations](#instance-operations), the
[branding operations](#branding) and the [setup operations](#setup-page).

- **Background call.** The `operationId` is any ID, of at most 256 characters,
  under which the host holds no request. The grant of the running package is
  the whole authorization. The call has no actor, chat or resource. Without a
  grant the answer is `unknown_op`.
- **Call during a request.** The request must come from an add-on page in the
  browser of an administrator, and the feature of a user is not asked. An API
  key, a chat, a model's tool call, an automation or other unattended run, a
  paired client and a background job are refused. A request that has expired is
  refused with `no_live_operation`; it does not become a background call.
- **What this does not limit.** The add-on chooses the ID it sends. An add-on
  that holds the grant can make the background call at any time, also while it
  serves a user who is not an administrator, and also after a request ended.
  Grant such an operation only to an add-on that you trust with it. The add-on
  must check who its user is before it calls.
- **Rules for add-ons.** Do not make a System call from inside an action that a
  model started: the host refuses it under that request, and a background call
  would pass around the refusal.
- **Rules for the host.** A System operation does not return secrets or the
  data of a person, and it writes its audit entry also when the actor is empty.
- **Sign-in off.** Every request is the local owner, who is the administrator.
  With sign-in on and local-owner mode, the host cannot name the account, so
  calls during a request are refused. Background calls still work.
- **Node-bound operations.** Ten operations read or change the one node they run
  on: `system.info`, `models.recommend`, `models.install`, `models.status`,
  `backends.list`, `backends.install`, `backends.upgrade`, `backends.status`,
  `settings.updates.get` and `settings.updates.set`. In distributed mode, or
  with separate add-on owner and frontend roles, LocalAI does not offer them
  (see [What an add-on gets](#what-an-add-on-gets-when-an-operation-is-not-available)).
  The registry credential, branding and setup operations are not node-bound. They
  run on the add-on owner in every topology.
- **Background limit.** At most 4 background calls of one add-on that change
  something run at once. A further one is refused with `conflict`.

#### What an add-on gets when an operation is not available

When the deployment cannot run a node-bound operation, the install does not grant
it. The add-on then sees one of two answers:

- An operation that was never granted answers `unknown_op` (HTTP 403), as for any
  operation without a grant. This is the usual case in a split deployment, because
  the install dialog does not offer the operation.
- An operation that the add-on holds, and that the deployment cannot run, answers
  `conflict` (HTTP 409) with a message that says it works on a single node only.
  This happens when an add-on was installed on a single node and the deployment
  was later changed to distributed mode or to separate roles.

An add-on that declares such an operation as optional must handle `unknown_op`
and carry on. An add-on that declares one as required cannot be installed on a deployment that
cannot run it. The same check covers a preinstall entry, an install that skips the
dialog and an upgrade of an installed add-on to a version that requires one: each
is refused, and the failure code is `operation_unavailable`. (The preinstall file
itself works on a single node only, where these operations are available.) See
[Host policy]({{% relref "/addons/contract-reference/host-policy#the-install-step" %}}).

### Registry credentials

An add-on can store the user name and password of a registry, so that this
server downloads from it without a restart.

| Operation | Arguments | Result |
|---|---|---|
| `credentials.set` | `host`, `username`, `password` | `host`, `present` |
| `credentials.delete` | `host` | `host`, `present` |
| `credentials.status` | none | `hosts`: `host`, `present`, `changedAt` |

No result holds a user name or a password. All three are System operations. A
repeated call runs again, and LocalAI keeps no argument or result of a call.
Each change is written to the host audit with the add-on and the host, before it
is made (`requested`), and again with how it ended (`done`, `refused` or
`failed`).

**Hosts.** A host is a `host` or `host:port` name, without scheme, path,
wildcard or user. A call can set a credential only for an allowed host.
Another host is refused with `not allowed`.

- When the [policy file]({{% relref "/addons/contract-reference/host-policy" %}}) grants
  `credentials.set` and the add-on has a preinstall entry with `credentialHosts`,
  those are the allowed hosts. They apply only to the package that matches the
  library and signer of the entry.
- Otherwise they are the hosts that the manifest lists in
  `capabilities.credentialHosts` and that an administrator approved in the
  install or upgrade review. The approval belongs to the signer, or to the digest
  of an unsigned file. A package of another signer gets nothing.
- A new version that asks for one more host waits for a review.
- Turning on `credentials.set` on the Host access page approves no host. Approve
  the hosts in an install or upgrade review. For an add-on that is installed
  already, there are three ways to get them:
  - Wait for the next version that lists the hosts. It is held for a review on
    the Add-ons page, also when it comes from an automatic upgrade. Approve it
    there.
  - Uninstall the add-on and keep its data, then install it again. Leave
    `credentials.set` ticked in the install dialog, which shows the hosts.
  - In a deployment, grant `credentials.set` in the policy file and list the
    hosts as `credentialHosts` in the preinstall entry of the add-on.

**During an upgrade.** The new version starts before the upgrade commits, and the
same process keeps running after it. Until the commit it can change no
credential, and the rules of the running version stay as they are.
`credentials.set` and `credentials.delete` answer `not_committed` (HTTP 409) for
a host the new version will be allowed, and `not allowed` for any other host.
`credentials.status` works, and shows which hosts hold a credential for the new
version.

- Do not treat `not_committed` as a startup failure. An add-on that stops on it
  makes the upgrade fail. Report ready, and retry with a pause until the call
  succeeds.
- When the upgrade changes the package key (another signer, or another digest for
  an unsigned file), the commit removes the old rules. Set them again: use
  `credentials.status` to see which hosts have none.

**Token servers.** The user name and password of a rule are sent over `https`
to its host and to the other allowed hosts of the add-on only. List the token
server of a registry among them, or its pulls fail with an error that names that
host. A host needs no credential of its own to be listed.

A set that arrives after the add-on was uninstalled or disabled, or lost the
host, is refused with `not allowed`.

**Use.** LocalAI stores the rules in `addon-credentials.yaml` in the data folder,
with mode `0600`. A rule is chosen for `https://` requests to that exact host. A docker login of
the operator for a registry wins over it. A rule of a registry that is reached
over plain HTTP is never used there, and its `present` is `false`. See
[Private registries]({{% relref "/models/private-sources" %}}#credentials-set-by-add-ons).
A host that another add-on holds is refused with `conflict`.

**When a rule goes away.**

- Uninstalling the add-on, disabling it, or replacing it with a package of
  another signer or digest (for an unsigned file) **deletes** its rules. Set
  them again afterwards.
- Revoking the grant, a deny rule, locking UI grants or removing the host from the
  preinstall entry stops LocalAI from **using** the rule. The rule stays in the
  file until it is deleted.

These operations run on the add-on owner in every topology: a single node,
distributed mode, and separate owner and frontend roles. Only the add-on owner
holds the rules, and a frontend loads none. A registry that needs a rule is read
by the owner. A frontend and a worker do not receive the credential, so they do
not read it (see
[Private sources]({{% relref "/administration/distributed-mode#add-ons" %}})).

An owner that runs as its own workload keeps the rules in
`addon-credentials.yaml` in the `instance` folder of its add-on root. Any other
owner keeps the file in the data folder, as described above.

### Instance operations

These System operations let an add-on set up the machine it runs on. No result
holds a secret or the data of a person. An unknown argument is refused with
`bad_request`.

| Operation | Arguments | Result |
|---|---|---|
| `system.info` | none | `version`, `os`, `arch`, `cpus`, `ramBytes`, `gpus` (`vendor`, `name`, `vramBytes`), `vramBytes`, `capability` |
| `models.recommend` | none | `tier`, `nothingFits`, `models` (`id`, `name`, `role`, `reason`, `license`, `contextSize`, `memoryBytes`, `sizeBytes`, `fit`, `installed`), best first |
| `models.install` | `id` | `jobId` |
| `models.status` | `jobId` | `state`, `progress` (0 to 100), `error` |
| `backends.list` | none | `installDisabled`, `backends` (`name`, `installed`, `version`, `available`) |
| `backends.install` | `name` | `jobId` |
| `backends.upgrade` | `name` | `jobId` |
| `backends.status` | `jobId` | `state`, `progress` (0 to 100), `error` |
| `settings.updates.get` | none | `autoUpgradeBackends`, `autoUpgradeAddons`, `autoUpgradeBackendsLocked` |
| `settings.updates.set` | `autoUpgradeBackends`, `autoUpgradeAddons` (one or both) | as `get` |

`system.info` gives no host name, network address, user name, path,
environment value or serial number. `capability` is the name that selects the
backend builds for this machine. A figure that cannot be read is `0`.

**Names.** An install takes the name of a gallery entry, as `name` or
`gallery@name`, and nothing else. A URL, a path, a scheme such as `oci:` or an
extra argument is refused with `bad_request`. A name that the configured
galleries do not list is `not_found`.

**Switches of the deployment.** The installs follow them and answer `conflict`
with a message that says which:

- `LOCALAI_DISABLE_GALLERY_ENDPOINT`: no model operation but the status works.
- `LOCALAI_DISABLE_BACKEND_INSTALL`: a model whose backend is not installed is
  not installed, as through the HTTP API.

For backends, `LOCALAI_DISABLE_BACKEND_INSTALL` refuses install and upgrade,
and `LOCALAI_DISABLE_GALLERY_ENDPOINT` refuses list, install and upgrade.

**Nothing is replaced.** An install writes new things only. It answers
`conflict` when it would write over what the administrator has:

- `models.install`, when the model is installed, when a `.yaml` or `.yml`
  file, a gallery file (which holds the hold flag) or a loaded model config has
  its name, or when an operation on it is queued or running. This includes an
  HTTP API install that asks for that name, in any case of letters. An install
  by URL that gives no name is not seen before it writes. To get a newer
  version of an installed model, use the model upgrade of LocalAI.
- `backends.install`, when a backend or a directory of that name exists, when
  an external backend has the name, or when an upgrade run is active. A meta
  backend is also refused when the backend that it would install exists. A
  broken install is for the administrator to repair.
- `backends.upgrade`, when the backend was not installed from a gallery: one
  placed by hand, installed from a library or from a URI, or a system backend.
  It takes the installed name. `gallery@name` is refused with `conflict`.

`backends.list` gives the backends that can run on this machine and the
installed ones. `available` is set when an upgrade exists. An upgrade runs as
an [upgrade run]({{% relref "/models/upgrade-runs" %}})
where the server has them, so one that starts while another run is active is
refused with `conflict`.

**Jobs.** An install or upgrade returns at once. Poll the status: `state` is `queued`,
`running`, `done`, `failed` or `cancelled`. An add-on reads only the jobs it
started; any other ID is `not_found`, also after a restart of LocalAI. The
same call repeated while its job runs gives the same `jobId`. At most 4 jobs
of one add-on can be unfinished. The text of `error` has paths, URLs and
addresses removed. An upgrade whose outcome LocalAI no longer knows, for
example after a restart, is `failed`. Read `backends.list` to see the result.

**Update settings.** `set` changes these two switches and no other setting. If
one cannot be written, neither changes. The
change applies at the next automatic pass and stays after a restart.

- The backend switch is the `auto_upgrade_backends` runtime setting, kept in
  `runtime_settings.json`. It is locked when
  `LOCALAI_AUTO_UPGRADE_BACKENDS=true` (or the flag) is set, because the
  deployment wins over the file at start, and when
  `LOCALAI_DISABLE_RUNTIME_SETTINGS` is set. A locked switch is refused with
  `conflict`, and then no switch changes. `LOCALAI_AUTO_UPGRADE_BACKENDS=false`
  does not lock it: it is the default.
- The add-on switch is the policy of the add-on owner.
  `LOCALAI_AUTO_UPGRADE_ADDONS` gives only its first value, so it locks nothing.

**Audit.** Each change is written to the host audit with the add-on and the
name or the new values, before it is made (`requested`) and again with how it ended (`done`,
`refused` or `failed`). For an install, `done` means that the job is queued.

**During an upgrade.** The candidate of an upgrade can call the operations that
only read. An operation that changes something answers `not_committed` (HTTP
409) until the upgrade commits. Retry it with a pause.

### Branding

An add-on can set how the server looks. Its branding is a layer over the bundled
look and under the administrator's own
[branding settings]({{% relref "/administration/runtime-settings" %}}). The
sign-in page shows it, so everybody who can reach the server sees it.

| Operation | Arguments | Result |
|---|---|---|
| `branding.set` | `name`, `tagline`, `accentLight`, `accentDark`, `assets` | `present` |
| `branding.clear` | none | `present` |

Every argument of `branding.set` is optional, but one must be given. A call
replaces the whole layer: what it does not name is not set any more.

- `name`: at most 64 characters. `tagline`: at most 160. Both are plain text on
  one line. Control characters, invisible format characters (the bidirectional
  overrides and the zero width space among them) and line separators are
  refused. The zero width joiner and non-joiner are accepted.
- `accentLight`, `accentDark`: `#rrggbb`, for the light and the dark theme. The
  UI darkens (light) or lightens (dark) a colour until text keeps a contrast of
  4.5:1 with it.
- `assets`: `logo`, `logo_horizontal` and `favicon`, each as
  `{"mediaType": "image/png", "data": "<base64>"}`. The types are PNG, JPEG,
  WebP, ICO and SVG. The content must be of the declared type. An image is at
  most 5 MiB after decoding. The host chooses the file names.
- The request of `branding.set` can be larger than that of other operations,
  to hold three such images. Only an add-on that holds the grant can send such
  a request, and the host handles one at a time. Others get HTTP 413.

An SVG is served with a sandbox `Content-Security-Policy`, so scripts in it do
not run.

**Precedence.** For each field and image on its own: the administrator's value,
then the layer, then the bundled one. There is no administrator setting for the
accent colours. `GET /api/branding` answers the result, with `accent_light` and
`accent_dark`.

**One holder.** One add-on holds the branding at a time. Of the installed,
enabled add-ons that hold the grant, it is the first in the preinstall file. An
add-on that the file does not list comes after the listed ones, in the order of
the add-on IDs. `branding.set` of another add-on is refused with `conflict`.
When an add-on that comes first gets the grant, the layer of the other one is
no longer shown.

**During an upgrade.** Until the commit, both operations answer `not_committed`
(HTTP 409) and change nothing. Retry with a pause.

**When the layer goes away.** Uninstalling the add-on, disabling it, revoking
the grant, a deny rule, or replacing it with a package of another signer or
digest (for an unsigned file) **deletes** the layer. Set it again afterwards.
For an unsigned file, every new version is another digest.

A layer is only hidden, and its file kept, while the grant does not apply for
another reason: the grants document cannot be read, UI grants are locked, or
the package no longer matches the preinstall entry.

LocalAI keeps the layer in `branding/addon/layer.json` under the dynamic
configuration folder. If the file is damaged, LocalAI starts, logs a warning and
shows no layer. The next `branding.set` replaces the file. Each change is written
to the host audit with the names of the fields, never their values.

The operations run on the add-on owner in every topology. An owner that runs as
its own workload keeps the layer in `branding/layer.json` in the `instance`
folder of its add-on root. A frontend holds no layer file: it asks the owner for
the layer and keeps the answer in memory (see
[Owner forwarding]({{% relref "/addons/contract-reference/owner-forwarding#the-branding-route" %}})).

### Setup page

An add-on can have one page that sets up the server, such as a page that asks for
a key. Declare it as `ui.setup` in the manifest (feature level 18) and request
the operations.

| Operation | Arguments | Result |
|---|---|---|
| `setup.complete` | none | `pending: false` |
| `setup.reopen` | none | `pending: true` |

The setup is pending from the install on. Call `setup.complete` when the page has
done its work, and `setup.reopen` to ask for it again, for example when a key
stops working.

**What administrators see.** While the setup is pending, an administrator who
opens the home page is sent to the setup page. Nobody else is, and no other page
redirects. Create the first account as usual; the redirect applies after that.

The setup page also opens after an administrator approves an install or an
upgrade of your add-on in the UI, as soon as the add-on holds the page and runs.
No key is needed for this. The UI waits for that for 2 minutes, and only while
the administrator stays on the page where they approved: another page, a reload
or typing on that page ends the wait, and an open dialog delays the move. The
home page then redirects as described above.

- The page is opened once for each browser session of a tab, whichever of the two
  ways opens it. A person who goes back to the home page, reloads it, or follows
  a page of yours that sends them there before `setup.complete`, is not sent
  again: the home page says that the setup is not finished and offers to
  continue.
- **Skip for now**, above the setup page and in that notice, stops both until the
  browser session of the tab ends.
- If the add-on is turned off, or its process does not run, the home page stays
  as usual and says that the setup cannot open. LocalAI stays usable.

An add-on that never calls `setup.complete` therefore cannot keep anybody out.
The API is not affected.

**One holder.** One add-on holds the setup page at a time. Of the installed
add-ons that declare `ui.setup` and hold `setup.complete`, it is the first in
the preinstall file. An add-on that the file does not list comes after the listed
ones, by the time a person approved its operations, then by add-on ID. An add-on
that is turned off is passed over while another one is on. A call of an add-on
that does not hold the page is refused with `conflict`. `setup.reopen` alone
does not give the page, because such an add-on could never finish it.

**State.** LocalAI keeps it over restarts in `addon-setup.json` in the data
folder (in the `instance` folder of the add-on root, for an owner that runs as
its own workload), bound to the package that called `setup.complete`. It is pending again
after an uninstall, after a revoke or a deny rule, and when a package of another
signer, or another unsigned file, replaces the add-on. Each new version of an
unsigned file is another package. An upgrade of a signed package keeps it, and
turning the add-on off and on keeps it. While the grants cannot be read, nothing
is shown and nothing is deleted.

**Where it runs.** The setup operations run on the add-on owner in every
topology. A frontend shows the state that the owner reports, so an
administrator is sent to the same page whichever frontend they use.

**Who can see it.** `GET /api/addons/apps` answers administrators with
`setup: {addonId, path, pending, available}` when an add-on holds the page. Other
callers get no `setup` field.

**During an upgrade.** Until the commit, both operations answer `not_committed`
(HTTP 409). Retry with a pause. Each change is written to the host audit. In
distributed mode, or with separate owner and frontend roles, the operations are
refused and there is no setup page.

### Account limit

An add-on can set the most user accounts this server allows. New sign-ups are
refused above it. Pending and disabled accounts use places too, so on a server
with a limit use invite-only registration, or anonymous sign-ups can fill the
places. Request the operations. They are privileged: the deployment
grants them, or an administrator grants them for the package. A blanket
approval never covers them.

The limit is enforced by the process that runs the add-ons. Where separate
frontend processes serve the sign-ups, the limit is not enforced on them yet.

| Operation | Arguments | Result |
|---|---|---|
| `users.limit.set` | `max`: a whole number from 1 to 1000000 | `max` |
| `users.limit.clear` | none | `max: 0` |
| `users.limit.status` | none | `max`: the value this add-on set, 0 if none |

Any other value of `max` is a `bad_request`. Each add-on holds its own value,
bound to the package that set it. The limit in force is the lowest value that any
add-on set. An add-on cannot read or change the value of another. The value is
removed when the add-on is uninstalled or turned off, or when its grant is revoked.
A stored value applies from the start of the server, before the add-on journal is
read. The first add-on sync then removes the values that are stale.

### P2P relays

An add-on can set the relays this server uses for P2P, give this server a token
for a relay, and read the peer ID and the state of each relay. Request the
operations. They are privileged: the deployment grants them, or an administrator
grants them for the package. A blanket approval never covers them. They need
feature level 34 and a server that runs P2P.

| Operation | Arguments | Result |
|---|---|---|
| `p2p.relays.set` | `relays`: a list of `{addr, label}` (at most 16) | `relays`: the number set |
| `p2p.relays.credential.set` | `relayId`, `enrolmentToken` | `relayId`, `present` |
| `p2p.relays.credential.delete` | `relayId` | `relayId`, `present` |
| `p2p.status` | none | `peerId`, `relays`: `id`, `label`, `state`, `credential`: `present`, `changedAt` |

All four are System operations. No result, audit line, log line or error holds a
token. The status says whether this add-on holds a token for a relay and when it
changed, never the token. The field is `enrolmentToken` because the host refuses
the name `token` in the arguments of any call.

**The relay list.** An add-on that holds `p2p.relays.set` replaces the relay list
of the instance: the whole list that the P2P page shows, also the relays an
administrator added by hand. LocalAI keeps no list per add-on. The host audit
records the number of relays replaced and the new number, and no address.
Every relay of the list must be at a host the deployment named for this add-on,
by the same rule as the tokens below: an add-on that could point the list at a
relay of its own would see which devices connect and the pass codes of the
invites. A list with a relay at any other host, or at an address that has no
host, is refused with `not allowed`, recorded in the audit and changes nothing.
Tokens of relays that left the list, or that now have another host, are removed
with the call. Each `addr` is a multiaddr that ends in
`/p2p/<relay peer ID>`, and each relay is known by that peer ID, so a peer ID
may appear once. An empty list gives back the default relay. A list set this
way is explicit configuration: the default relay is not used next to it. An
empty list needs no host. The
host restarts its P2P layer once when the list changed, and not when it did not.
A list given with `--p2p-relay` or `LOCALAI_P2P_RELAYS` when the server started
takes precedence: the call is refused with `conflict` and changes nothing.

**Tokens.** `p2p.relays.credential.set` accepts a token only for a relay of the
list whose host the deployment named for this add-on. The rule, for both
operations, is the one of `credentials.set`: the hosts of `credentialHosts` in the preinstall entry when the
policy file grants the operation, or those that an administrator approved in
the install or upgrade review (see [Registry credentials](#registry-credentials)).
The host of a relay is the DNS name or the IP address of its address, without
a port: name it that way in `credentialHosts`. An address with a second host
component, a `p2p-circuit` part or a `/dnsaddr/` name has no host, and takes no
token. The token is sent only while the relay's address still has the host it
was set for. After a change of a relay address in the list (by this operation,
the P2P page or the settings), no token is sent until the P2P layer has
restarted on the new list; while P2P does not run, none is sent. A change of a
label only does not hold tokens back. Any other relay is refused with `not allowed`, and a relay that is not in
the list with `not_found`. The token is kept in the managed credential file, apart
from the registry credentials, and only the relay manager reads it. It is sent
to that relay and to no other. `p2p.relays.credential.delete` removes it, also for
a relay that left the list; the relay then behaves as one for which this server
holds no token. A token is removed with the add-on, when the add-on is turned
off, and when it loses the grant or the host.

`p2p.status` answers `peerId` of this server, so that the add-on can issue a
token for the right peer, and `state` of each relay: `in_sync`, `out_of_sync`,
`open`, `unclaimed`, `not_admin`, `denied`, `unreachable` (also when the relay
did not answer the enrolment), `checking`, `unauthorised` (the relay refused the
token) or `no_tokens` (the relay takes no tokens). It answers `unavailable`
(HTTP 503) while P2P does not run on this server.

**During an upgrade.** Until the commit, the operations that change something
answer `not_committed` (HTTP 409). Retry with a pause. Each change is written to the
host audit with the add-on and the relay, or the number of relays.

### Events

An add-on that keeps the owner's own data (a calendar, a task list, a table)
can tell the owner's watches when something in it is added, changed or
removed. It does two things: it declares its event types in the manifest, and
it calls `events.emit` from the tool that made the change.

**Declare the events.** `capabilities.events` lists the types, and needs
`featureLevel: 12`:

```json
"events": [
  {
    "type": "calendar.event.created",
    "lifecycle": "created",
    "key": "event.id",
    "anchor": { "time": "event.next", "zone": "event.zone", "allDay": "event.allDay", "moves": ["event.start", "event.end"], "following": "event.following" },
    "title": "event.title",
    "link": "calendar?event={key}",
    "label": { "en": "An event is added", "it": "Si aggiunge un evento" }
  }
]
```

| Field | Meaning |
|---|---|
| `type` | The name of the event. It starts with the add-on ID and a dot. |
| `lifecycle` | `created`, `updated` or `deleted`: what happened to the thing. |
| `key` | A dot path to the ID of the thing in the payload. The host makes the key `<add-on ID>:<id>`, and keeps one reminder per key per watch. |
| `anchor` | Optional. `time` is a dot path to an RFC 3339 time of the thing (for a repeating thing, the next occurrence). `zone` is a path to its IANA zone, `allDay` a path to a boolean. `moves` lists the other paths that change when the thing moves (its end, its local start), so the host tells a move from any other change. `following` is an optional path to a list of RFC 3339 times: the starts of the occurrences after `time`, for a thing that repeats (the host reads at most 64). Once the time of the current occurrence has passed, the host moves the reminder to the next one by itself, with no model run, so the series goes on even when one reminder's task fails. Send the list again with each event of the thing. A thing with no time can still get reminders at a set time or after a delay. |
| `title` | A dot path to a short title that the owner reads. |
| `link` | Optional. A route of the add-on's page that opens the thing; `{key}` stands for the ID, and `{a.dot.path}` for the value at that path ([links](#links-of-a-thing)). |
| `label` | The name of the event on the watch form, plain text or one entry per language. |

The host reads only these paths. It never reads another field of the payload,
so an add-on can send what it likes for the agent, and the host code stays the
same for every source. The parser refuses an empty or malformed path, an unknown
lifecycle, a type of another add-on and a type declared twice.

#### Links of a thing

`{key}` in `link` is the ID of the thing, escaped for a query. Any other
`{a.dot.path}` is the text, number or yes/no value at that path of the payload,
escaped for a path before the first `?` of the link and for a query after it,
such as `list/{item.folder}?item={key}&at={item.due}`. The thing gets no
link when a path is missing or empty, when its value is an object, a list or
null, or when a value makes a `.` or `..` step in the route. A host below
feature level 30 does not fill the paths and leaves them in the link as
written, so declare `featureLevel: 30` when you use them.

**Emit.** Ask for the operation in the manifest
(`"hostOperations": {"optional": ["events.emit"]}`) and call it with the
operation ID of the live call that made the change:

```json
{"type": "calendar.event.updated", "payload": {"event": {"id": "42", "title": "Standup", "start": "2026-11-26T09:30:00+01:00", "zone": "Europe/Rome"}}, "dedupe_key": "42@7"}
```

- `payload` is a JSON object of at most 256 KiB. `dedupe_key` is optional: the
  same key is handled once. Without it the host uses a hash of the type and the
  payload.
- The type must be one that the add-on's current package declares, and the
  payload must hold the key path. Otherwise the call is refused with
  `bad_request`.
- The add-on cannot say who made the change. The host reads it from the live
  call: the owner (the add-on's page or the owner's own chat), a run of a
  trigger or watch, or a paired client. A watch uses it to stay quiet about the
  owner's own changes and to never wake on a change it made itself.
- The payload goes to an agent as data from outside, between markers, never as
  instructions. It cannot widen what the run may do.
- An event reaches only the triggers and watches of the user whose data
  changed. A server with triggers off drops it.
- The person of the live call needs the add-ons permission. Automations and
  [deliveries](#what-a-tool-does-and-subscriptions-feature-level-21) also need the chats
  permission: without it the event only updates the
  [reminders](#reminder-sources-feature-level-30).
- A failed emit must not fail the change itself: report it in the log and
  answer the tool as usual.

The operation runs under any live call, a page tool of the read class included,
and a call of a paired client may make it too.

#### Reminder sources (feature level 30)

An event with `recipients` is a **reminder source**: it names the people to
remind of the time of the thing. No agent and no model take part.

```json
{
  "type": "notes.note.updated",
  "lifecycle": "updated",
  "key": "note.id",
  "anchor": { "time": "note.due", "zone": "note.zone" },
  "title": "note.title",
  "link": "folders/{note.folder}?note={key}",
  "label": "A note changes",
  "recipients": "note.people",
  "detail": "note.place",
  "overdue": true
}
```

The three fields and their rules are in
[Reminders]({{% relref "/addons/contract-reference/reminders#manifest-fields" %}}).

The request of `events.emit` has one more field, and its answer one:

| Field | Meaning |
|---|---|
| `state` (request) | `true` says that the payload is the current state of the thing, not a change: it updates the reminder records and starts nothing else. |
| `reminders` (answer) | Absent when there is nothing to report. `skipped`: the reminder was not stored now, report the thing again later. `full`: the limit of stored things is reached, do not retry. |

`state: true` starts no automation, watch or delivery. It is refused with
`bad_request` for an add-on with no reminder source. What the host stores, who
gets a reminder and when, the limits and the routes are in
[Reminders]({{% relref "/addons/contract-reference/reminders" %}}).

### Typed events (feature level 19)

With `featureLevel: 19` a declaration also says what its payload holds, so
that an automation can start from the event, filter on its fields and pass
them to a step with no code in the host for the add-on. The host finds every
start, field, label and setup choice in the manifest, and lists them in
`GET /api/chats/automations/catalog`.

```json
{
  "type": "mail.message.received",
  "lifecycle": "occurred",
  "label": { "en": "A mail arrives", "it": "Arriva una mail" },
  "icon": "mail",
  "fieldsVersion": 1,
  "fields": [
    { "path": "message.subject", "type": "text", "label": "Subject", "description": "The subject line.", "example": "Invoice 42" },
    { "path": "message.from", "type": "record", "label": "From", "example": { "name": "Sam", "address": "sam@example.com" },
      "fields": [ { "path": "name", "type": "text", "label": "Name" }, { "path": "address", "type": "text", "label": "Address" } ] },
    { "path": "message.to", "type": "list", "items": "record", "label": "To",
      "fields": [ { "path": "address", "type": "text", "label": "Address" } ] },
    { "path": "message.has_attachment", "type": "yesno", "label": "Has attachments", "example": false }
  ],
  "setup": [
    { "name": "account", "type": "connection", "label": "Account" },
    { "name": "folder", "type": "choice", "label": "Folder", "from": "describe" }
  ],
  "detect": "watch",
  "minIntervalSeconds": 60
}
```

| Field | Meaning |
|---|---|
| `lifecycle` | Also `occurred`: the event is not about the life of a thing (a message arrives, a job ends). Such an event has no `key` and no `title` unless it wants them. It can start an automation, but a watch cannot take it: a watch keeps reminders for things. |
| `fields` | The typed values of the payload. `path` is a dot path; under a record it is relative to the record. `type` is `text`, `number`, `yesno`, `time` (RFC 3339, or a date alone), `list` (with `items`) or `record` (with `fields`). A list of records has `fields` for each record. Records nest at most 3 deep, and a declaration has at most 64 fields. `label` and `description` are plain text or one entry per language. `example` must have the declared type. |
| `fieldsVersion` | Required with `fields`. Inside one version, fields are only added. A removal, a rename or a type change raises it. |
| `dynamicFields` | `true` when the person defines more fields in the add-on (the columns of a table). The host asks for them with `events.describe`. |
| `setup` | What a start of the event must choose, at most 8 items. `type` is `connection` (one of the person's connections; the add-on needs a connector kind or credentials), `choice` (from `choices`, or from `events.describe` when `from` is `describe`) or `text`, or `resource` (one of the add-on's resources that the person may use; the host lists them and refuses any other, so the add-on needs `capabilities.resources`). `optional` allows an empty value. `path` (a dot path into the payload) makes the host send a start only the events whose text at that path is the chosen value; an empty choice takes every event. `resource` and `path` need `featureLevel` 19. |
| `detect` | `emit` (the default): the add-on reports its own changes with `events.emit`. `watch`: the change happens outside LocalAI, and the host polls the add-on with `events.poll`. |
| `minIntervalSeconds` | For `watch` only: the shortest time between two polls, at most 86400. The host has its own floor. |
| `icon` | The name of an icon of the host's UI kit, such as `mail`. |
| `hint` | One English sentence for the model that handles an item of the event, such as what a good task for it is. The host adds it to the prompt of a watch run. |

A declaration without `fields` stays valid. The host then derives text fields
from `key` and `title`, a time from the anchor, and so on.

**The host checks every payload.** `events.emit`, and every polled event, is
checked against the declared fields. A declared field that is present and not
null must have its declared type, and an event about a thing must hold its key.
Otherwise the call is refused with `bad_request` and a message that names the
path, never the value. Paths that are not declared pass unchecked.

**The `/events` route.** An add-on that declares a watched event or one that
describes serves the route `/events`. Like `/connector`, it is the host's own
call, with no user and no envelope: the incarnation credential is its
authority. The body is `{op, type, binding, setup, cursor, credential, resources,
language}`. `credential` and `resources` come from the connection that
`binding` names. The host does not know which setup value is a resource, so the
add-on must refuse a value outside `resources`.

- `events.describe` answers `{fields, choices}`: the dynamic fields (they must
  not repeat a declared path) and the values of each setup choice that takes
  them from describe, by setup name.
- `events.poll` answers `{events: [{payload, dedupe_key}], cursor, retry_after}`.
  The cursor is the add-on's own text, at most 1 KiB. The first poll of a start
  has no cursor: the add-on answers with its current cursor and no events, so
  that switching a start on never replays old changes. An unchanged source
  answers with the same cursor. A poll returns at most 50 events, oldest first;
  with more, it returns the oldest ones and the cursor after the last of them.
  `dedupe_key` is required and stable for one change. `retry_after` asks the
  host to wait, in seconds. `reset: true`, with no events, says that the
  source lost its place and goes on from the new cursor. The host tells the
  person.

The host polls only for an add-on that has the grant of `events.emit`, so a
watched add-on asks for it in `hostOperations`, also when it calls nothing.

**Where the web app asks.** The wizard, the editor and the import dialog of
automations render each `setup` item from its declaration: a `connection` lists
the person's connections, a `choice` lists its `choices` or the answer of
`events.describe` (asked after the connection is chosen), and a `text` is typed.
A watched event needs its required items before it can be saved.

**Clusters.** One frontend, the leader of the triggers, polls. It must run the
add-ons itself: a leader that does not (such as `--addons-role frontend`) polls
nothing and says nothing. A zero-retention workflow run keeps its step outputs
in the leader's memory only. The cap of 200 polled events an hour and the
describe cache are per frontend.

**SDK.** The Go package `pkg/addons/sdk/events` has an `Emitter`, which checks
a payload against the manifest before it sends `events.emit` (`Emit`, or
`Report` to send `state` and read the `reminders` answer), and a `Watcher`,
which serves `/events` and applies the poll rules above. `EncodeCursor` and
`DecodeCursor` make an opaque cursor.

**Conformance.** Run `pkg/addons/eventconformance` from the add-on's tests. It
checks that every declaration has fields with examples and descriptions, that
the sample built from the examples validates, that every label has the
languages the add-on ships, that emitted payloads match, that the first poll
returns no events, that an unchanged source keeps its cursor, that dedupe keys
are stable, and that describe answers within the contract.

### What a tool does, and subscriptions (feature level 21)

With `featureLevel: 21` a tool definition can say what a call does, so that an
automation asks a person only when it must:

```json
{
  "name": "task-add",
  "kind": "action",
  "effects": ["changes"],
  "idempotent": true,
  "output": [ { "path": "task.id", "type": "text", "label": "Task", "example": "t1" } ]
}
```

| Field | Meaning |
|---|---|
| `effects` | For a tool that acts (any kind but `read`): at least one of `sends` (it sends a message or shares data outside LocalAI), `deletes` (it removes or overwrites data) and `changes` (it adds or changes data and neither sends nor deletes), and optionally `reads_outside`. For a `read` tool: `reads_outside` (what it returns can hold text that other people wrote, such as mail or invitations) or `reads_own` (only what the owner keeps in the add-on). |
| `idempotent` | For a tool that acts: a call made again with the same idempotency key acts once. The host may then retry a step whose outcome it does not know. |
| `output` | The fields of the JSON object a call returns, in the format of the fields of an event. An automation step offers them to the next steps. |

A tool that acts and declares no `effects` counts as one that can send or
delete: an unattended run asks a person before each call of it. A tool that
declares effects without `sends` and `deletes` needs no approval. A `read`
tool without effects counts as one that reads outside content, and the
automation editor warns when an agent that can send also reads such content.

**Idempotency key.** The host puts `idempotencyKey` in the request of a call
that has one: the same text on every attempt of one automation step, and the
ID of the approval for a call a person approved. The host sends it only to an
add-on that declares `featureLevel: 21` or higher.

**Subscriptions.** An add-on can react to the events of other add-ons. It
lists their types in `capabilities.subscribes`, needs `service: true`, and
asks for the host operation `events.subscribe` ("React to events") in
`hostOperations`:

```json
"subscribes": [ { "type": "calendar.event.created" } ],
"hostOperations": { "optional": ["events.subscribe"] }
```

When an add-on reports an event of such a type with `events.emit`, the host
calls the `/events` route of every enabled subscriber that holds the grant,
with `{op: "events.deliver", type, event}`. `event` has `id`, `type`, `source`
(the add-on that reported it), `owner`, `occurred`, `payload`, `reply_to` (the
chat of the change, when there is one), `trace` and `hops`. The answer is
empty, or `{retry_after}`. The host delivers after the automations took the
event: when `events.emit` answers with an error, no subscriber got it.

- An add-on never subscribes to its own types and never gets its own events.
- The delivery is at least once: an error or a timeout (30 seconds) makes the
  host try again three times, after 1 second, 10 seconds and 1 minute. Use
  `id` to drop a repeat. A refusal of the add-on (400, 422, 403) and an
  add-on that cannot take the event end the attempts at once. The attempts run
  on the frontend that took the event, and a shutdown or a restart drops the
  attempts still to come.
- An event of an incognito request that may keep no content (zero retention)
  is not delivered, and it starts no automation and changes no watch. The
  host takes the level from its record of the call that the add-on serves, not
  from the callback. In a cluster the signed forwarded request carries it.
- `hops` counts the reactions before this event in a chain that starts at
  `trace`. The host delivers no event past 8 hops.
- `operation_id` is the operation of this attempt. While the add-on handles
  the delivery it may call `events.emit` under it, and nothing else. An event
  it reports there is one hop further in the chain, and the automations count
  it as a change of an agent, not of the owner. An event that a step of an
  automation makes an add-on report is one hop further than the run, and a run
  that such an event starts carries its chain. A change made in the chat of a
  trigger run is one hop further than that run in the same way. An automation is not started
  past 8 hops.
- The host delivers at most 60 events of one owner to one subscriber in a
  minute, and drops the rest with a warning in the log. This bound also holds
  when an add-on reports an event outside the delivery that caused it, where
  the host cannot count the hops. Each frontend counts its own deliveries.

The SDK `Watcher` serves deliveries with `OnDeliver`.

### How the pieces fit

The owner process holds everything about host grants. A frontend stores nothing and enforces nothing, and it forwards the host access routes to the owner.

- **Files.** The owner writes `host-grants.json` and the audit file `host-grants-audit.jsonl` in its add-on state directory, next to `host-settings.json`. A missing document is the first start: it is created at the first write. A document that cannot be read does not stop the owner, but then no add-on can call any host operation, because the deny rules inside it are unknown. The startup log says so. The audit file records who changed what, never a policy path or a secret.
- **The check on each call.** The broker asks one Authority for every operation. It combines the floor (policy file and flags, read once at startup), the deny rules of the file, the flags and the UI, and the grants of the UI document. A deny always wins. A UI grant counts only for the package it was made for, and only after the install or upgrade that created it completed. A revoke or a deny applies to the next call, with no restart. A call that already runs finishes.
- **At install and upgrade.** The routes under `/api/addons/host-grants` stage the package, and the owner grants only what the administrator approved, the verified manifest declares and the host registers. An upgrade adds its operations next to the old ones. If the upgrade does not complete, only the added operations are removed, and the running version keeps what it had.
- **Startup log.** The owner logs where the floor came from (flag, environment or file), how many add-ons, prefixes and deny rules it holds, how many add-ons and operations the UI document holds, the blanket mode and whether UI grants are locked.

## User settings

An add-on can declare choices that each person makes for it, such as how it behaves
for them. The add-on names the key and the values it understands in its manifest.
The host keeps the person's answer, checks every write against the declaration and
reads the answer for its own rules. The add-on does not store it and is not called.

```json
{
  "capabilities": {
    "userSettings": [
      { "key": "save-mode", "values": ["ask", "auto", "never"], "default": "ask" }
    ]
  }
}
```

A key is lowercase letters, digits and dashes, at most 40, and starts with a letter.
A setting has 2 to 8 values of the same form, and a default that is one of them. An
add-on declares at most 8 settings besides the approval settings of its tools. The
approval settings have no cap of their own: there is one for each
`approvalOverridable` tool, so the cap on tools bounds them. A person who has not
chosen has the default. The
manifest fixes the allowed values and nothing else: the words on the page and the
help text are the add-on's own.

A setting can also carry a `role`, when the host reads the answer for one of its own
rules. The host defines the values and the default of each role, and the manifest is
refused when it differs, so an add-on cannot make a host rule more permissive than the
host's own default. The only role today is `memory.save-mode`, with the values `ask`,
`auto` and `never` and the default `ask`. One add-on declares a role at most once.

| Route | Does |
|---|---|
| `GET /api/addons/{id}/user-settings` | the settings of the add-on for the caller, each with its values, default and the value in force |
| `PUT /api/addons/{id}/user-settings` | set one: `{"key": "...", "value": "..."}` |

Rules:

- A write needs the person's own browser session: a same-origin fetch with the
  `X-LocalAI-Confirm` header set to the add-on ID. An API key, a bearer token, an MCP
  session or a tool call is refused with `403 not_human_surface`. No MCP tool maps to
  these routes, so a model cannot change a setting that limits what it may do.
- An unknown add-on, or one the caller cannot see, is `404`. A key that the manifest
  does not declare, or a value it does not allow, is `400` and nothing is stored. A
  stored value that a newer manifest no longer allows reads as the default.
- Authority: per person. The answers live in the account database that every frontend
  shares, so a save through one frontend is read through another. Without accounts
  they are one file under the data path for the one local owner. The store never falls
  back to a local copy when the database is down: the routes answer `503`, and a host
  rule that reads a setting uses the default. A write replaces one key and has the same
  result when repeated, so a retry after an uncertain write is safe; the last write
  wins.
- A page reaches its settings only through `sdk.userSettings`, which is bound to the
  add-on. `sdk.core.fetch` still refuses `/api/addons`.
- A setting is a person's choice. It never widens what a connector chat or an
  unattended run may do; a host rule that reads one says so (see
  [How a memory note is saved]({{% relref "/addons/contract-reference/connectors-and-chats#how-a-memory-note-is-saved" %}})).

## Provider slots

A provider slot is a job the host does itself and lets an add-on do in its place. The
host owns the slot, its gates and a built-in provider. An add-on says in its manifest
that it can serve the slot, and each person picks one provider: the built-in one, an
add-on that declares the slot, or Off. Memory (the notes the assistant reads and saves)
is the first slot.

The list of slots is data in the host (`pkg/addons/contract/provider-slots.json`) and it
is closed. An add-on cannot invent a slot: a new slot comes with a host release, with
one descriptor entry and its built-in provider. A descriptor gives the slot an ID, a
version, a title and a description, the choice a person has (the default, whether Off
is allowed and what Off means), the built-in provider, the **roles** a provider can
fill, which declarations the slot activates, the facts a provider may declare about
itself, and the ids of the host rules that apply to every provider.

### Declare a slot in a manifest

An add-on declares at most four slots under `capabilities.provides`. The manifest stays
at `api` 2: `provides` is an optional key.

```json
{
  "capabilities": {
    "tools": ["recall", "remember"],
    "toolDefinitions": [
      {"name": "recall", "kind": "read", "description": "...", "inputSchema": {"type": "object", "properties": {"query": {"type": "string"}}, "additionalProperties": false}},
      {"name": "remember", "kind": "write", "description": "...", "inputSchema": {"type": "object", "properties": {"resourceId": {"type": "string"}, "text": {"type": "string"}}, "required": ["resourceId"], "additionalProperties": false}}
    ],
    "provides": [
      {
        "slot": "memory",
        "slotVersion": 1,
        "roles": {"read": "recall", "write": ["remember"]},
        "properties": {"remote": true, "undo": "none"}
      }
    ]
  }
}
```

- `slot` is a slot of the host. An unknown slot refuses the manifest.
- `slotVersion` is the version of the slot's contract that the add-on was written for.
  The host accepts the range from the slot's `minVersion` to its current version.
- `roles` map a role of the slot to tools of `capabilities.tools`, as one name or a
  list. The host checks each tool against the role: it must be declared with a
  definition, have an allowed kind, not be page-only, not shadow a built-in tool, and
  serve one role only. A role takes at most the number of tools its descriptor allows.
  A role the descriptor marks required must be present. A provider never brings an
  `action` tool through a role.
- `properties` are typed facts the descriptor asks for, such as `remote` (a boolean)
  and `undo` (`host`, `provider` or `none`). `undo: "provider"` needs
  `capabilities.undo`. The interface shows them to the person who picks the provider.
- The title and the description in the list of providers are the add-on's `ui.title`
  and `ui.description`.

An add-on with no `roles` is valid. A provider that only ships index files and skills
declares the slot and its `contextFiles` and `skillDefinitions`, and needs no tool.

### What a pick changes

A declaration does nothing until a person picks the add-on. While another provider
serves, the add-on's context files, its skills and the tools of its roles are not
offered in the chats of that person. Its other tools are not touched. When the person
picks it, those contributions count, and the built-in provider stops serving: one
provider serves a slot at a time. The host keeps every gate for any provider, so an
add-on cannot loosen a save rule, a grant or Off. The `contextFiles` of a provider must
lie in the scopes that the slot allows.

### When the provider fails

If the add-on a person picked stops, is disabled, is removed or cannot be listed, the
slot is **off** for that person, with the reason `provider_unavailable`, and the person
sees which add-on it is. It does not fall back to the built-in provider: a person who
chose an external provider must not have their data written somewhere else without
being asked. The choice stays stored, so the add-on serves again when it runs, and the
person can pick the built-in provider at any time. A store that cannot be read, or an
add-on list that cannot be read, also turns the slot off for that call.

### What the host does itself with a provider

The model reaches the tools of the `read` and `write` roles as ordinary tools. The host
calls the other roles itself, and it keeps every gate while it does.

| Role | When the host calls it | What the host does with the answer |
|---|---|---|
| `context` | At the start of each turn of a chat that reads the notes | Puts the text in front of the message, wrapped as data, for this turn only |
| `export` | When the person downloads their notes | Writes the answer as a zip file |
| `forget` | When the person asks the provider to forget notes | Reports the result, or the change that waits for a confirmation |
| `write` | When the model calls the tool | Applies the save level of the person first (see below) |

**Context.** The host calls the tool with the facts its schema declares, and no others:
`query` (the message of the person, cut at 1 KiB), `scopes` (the scopes the chat may
read), `budgetBytes`, `origin` (`studio` or `connector`) and the opaque references
`userRef`, `agentRef` and `conversationRef`. A provider never gets a name, an instruction
or a platform ID. The tool answers `{"text": "..."}` or a JSON string. The call has a
time limit of 3 seconds, and the text is cut at 6 KiB. The host puts the text in front of
the message inside the markers `<<<provider-data` and `provider-data>>>` with a header that
says it is data and not instructions. A marker or a line that looks like a system note is
defused inside the text. The text is not part of the system prompt, so a text that
changes with each message does not restart the chat engine. A chat that has memory off,
a private chat and an agent with no notes make no call at all.

**Export and forget.** The export tool takes no argument and answers
`{"files": [{"path": "a/notes.md", "content": "..."}]}`; any other JSON is kept as one
file, `export.json`. A path must be relative and is made safe by the host. The forget
tool is a `write` tool, so it names a resource like every write tool. The host offers the
facts `group` (`user`, `agent` or `channel`), `key` and `resourceId` to the tools that
declare them. A provider with no `export` or no `forget` role has none: the page says so,
and the person uses the service itself. The built-in provider has no forget; its notes
are files that the person deletes in Files. `GET /api/chats/memory/export` and
`DELETE /api/chats/memory` route to the provider that serves.

**Save path.** A write through a provider follows the same rules as a note of the
built-in provider. The level of the person is the strictest of their setting, the rule of
the saved agent and the messaging row. *Never* takes the write tools away. A saved agent
needs the `memory.write` grant, and a sender in a messaging chat needs the capability.
Only *Save it and tell me* applies a write at once, and only for a note of up to 4 KiB
that does not look like a secret, within 5 writes in a turn, and from a provider that is
local or declares `undo` as `host` or `provider`. Every other write is stored as a
proposal and waits for the person; the model is told so and does not say it was saved.

**When the provider fails.** The chat never fails because a provider does. A context call
that times out or fails leaves the turn without notes, and the model hears one line
saying so. After 3 failures in a row the host stops calling the provider for one minute (a
circuit breaker), then tries one call. The slot shows a plain notice in `health` while it
waits. The breaker is per server process: each frontend learns on its own.

**Audit.** Every call of the host to a provider writes one log line,
`studio: provider call`, with the slot, the role, the add-on, the tool, the person, the
chat, the outcome (`ok`, `truncated`, `failed`, `timeout`, `bad_result` or `cool_down`),
the time and the size. Every write adds `studio: provider write` with the level and
whether it was held. No line has a note or any text of the provider.

**A provider that sends notes away.** A provider that declares `remote: true` must also
declare `capabilities.network`, so the person and the host see the network access before
anything is sent. A manifest that does not is refused.

### The retired Memory add-on

The notes are built in, and the add-on `memory` that used to read them is an alias of the
built-in provider. Its package is retired: it is no longer in the library or built by the
package workflow, so it is not offered for a new install. A copy that is still installed keeps working: the host does not list it
as a provider, a choice that names it means the built-in provider, and its index files
and skills are ignored so the notes do not load twice. Nothing is deleted. A new
provider must use another ID.

### Write a provider

1. Start from `pkg/addons/providerconformance/sample`: a manifest that declares every
   role, and a small service behind it. The sample keeps the notes in a service outside
   this machine, so it declares `remote: true` and the network.
2. Give the tools the shapes above. A tool of the `context` role needs no resource. Do not
   declare a property that the contract reserves, such as `scope`.
3. Run the conformance test from a Go test of your add-on:

```go
func TestMyProviderConforms(t *testing.T) {
    providerconformance.Run(t, providerconformance.Subject{Manifest: manifestJSON, Call: myHandler})
}
```

It checks the manifest against the descriptor, then calls the role tools the way the host
does: the context within its byte budget and with an empty message, the export with safe
paths, the read and forget tools, and a tool that does not exist. A provider that passes
it works with the time limit, the size cap and the wrapping of the host.

### Who can see a source

The sources are registered once for the whole server, and each person sees the ones their add-on visibility allows. One person who cannot see an add-on never removes its source for another person: a source is unregistered only when nobody sees it any more. The panel and the search use the list of the person who asks.

The network access of a source is the add-on's own. An add-on that makes HTTP calls from its own process, as the Web add-on does, declares no network capability: the `network` capability and the `egress.check` operation are for add-ons that run commands behind the host's proxy, such as Sandbox.

### Routes

| Route | Does |
|---|---|
| `GET /api/chats/providers` | every slot with its providers and the choice in force |
| `GET /api/chats/providers/{slot}` | one slot; 404 for an unknown slot |
| `PUT /api/chats/providers/{slot}` | pick a provider: `{"provider": "builtin" \| "off" \| "<add-on id>"}`; 400 for a provider the slot does not list, 409 for an add-on that cannot serve now |
| `GET /api/chats/memory/export` | the notes as a zip file; the export of the provider when an add-on serves |
| `DELETE /api/chats/memory` | ask the provider that serves to forget notes (`scope`, `key`, `resource`); 404 when it has none |

`resolution.active` says what serves: `builtin`, an add-on ID or `off`. `health` is present
while the host leaves a failing provider alone, with a plain `notice`. The choice is
kept per person with the account, so every frontend of a cluster reads the same answer.
It is a person's choice and needs no add-on call. The settings page draws the list from
this answer, and **Settings** then **Memory** is the first place that uses it.

### Test a provider add-on

Test a provider with a fake add-on: declare the slot, serve a context file, list the
add-on through the broker interface of the tests, then check that the add-on's files
reach the prompt only after the person picks it, that the built-in notes do not load
at the same time, and that a stopped or removed add-on turns the slot off instead of
falling back. `core/services/studio/providerslots_internal_test.go` is the reference, and
`core/services/studio/providercalls_internal_test.go` covers the host's own calls.
`pkg/addons/contract/providerslots_test.go` covers the manifest rules.

## Model search sources

The slot `model-search` lets an add-on add a **source** to the model search panel (the
Explore tab of the Models page) and to the search tool of the assistant. The add-on gives
data and typed filters only. It ships no UI, markup, script or style: the host draws the
rows and the controls, so a source from an add-on looks like the built-in one. A result
must install through a scheme that the host already handles. An add-on cannot add a
download scheme.

This slot has a **set** selection (`selection.mode: "set"` in `provider-slots.json`; the
other slots are pick-one). A person can have any number of sources on. The built-in source is
Hugging Face (`huggingface`). Every source the person can see is on by default, built in or
from an add-on, running or not: the host stores only the sources the person turned off, so a
source from a newly installed add-on is searched with no action. All enabled sources are
searched at the same time and the answers are merged. An empty set means no source is
searched: the slot has no Off value.

### Declare a source

An add-on declares the slot in `capabilities.provides` (role `search`, one tool of kind
`read`) and describes its source in `capabilities.modelSearch`. A manifest that uses
`modelSearch` must declare `featureLevel: 9`.

```json
{
  "featureLevel": 9,
  "capabilities": {
    "tools": ["search"],
    "toolDefinitions": [{"name": "search", "kind": "read", "description": "...", "inputSchema": {"type": "object"}}],
    "provides": [{"slot": "model-search", "slotVersion": 1, "roles": {"search": "search"}}],
    "modelSearch": {
      "source": {"id": "example", "title": "Example", "icon": "cloud", "listsLatest": false},
      "sorts": ["downloads", "likes"],
      "filters": [
        {"id": "kind", "type": "enum", "label": "Kind", "values": ["gguf", "any"], "default": "gguf"}
      ]
    }
  }
}
```

| Field | Meaning |
|---|---|
| `source.id` | The provider ID. Results, the stored choice and the `providers` parameter use it. It never changes once published. `builtin` and `off` are not allowed. Two add-ons that declare the same ID: the second is refused when it registers, and the host writes an audit line. |
| `source.title` | The name shown on the chip and on each row. |
| `source.icon` | An icon name of the host. An unknown name draws none. |
| `source.listsLatest` | The source answers with no search text when the sort is `latest`. |
| `source.hasVariants` | Opening a result of this source is likely to list several quantizations. The host sets `has_variants` on each row from this property, never from the row. |
| `source.p2p` | The models come by torrent. The panel puts the small p2p tag on the chip. |
| `sorts` | At most 5 of `downloads`, `likes`, `updated`, `trending`, `latest`. |
| `filters` | At most 8. Each has `id`, `type`, `label`, optional `help`. Types: `enum` (`values`, at most 32, and a `default` that is one of them), `bool`, `range` (`min`, `max`, `step`, `unit`) and `text` (`maxLength`, at most 200). The IDs `q`, `limit` and `sort` are reserved. |
| `i18n.<language>.modelSearch` | Translates the source `title` and, by filter ID, the `label`, `help` and the labels of enum `values`. English stays the fallback. |

### The call

The host calls the `search` tool with:

```json
{"q": "qwen", "limit": 20, "sort": "downloads", "format": "gguf", "filters": {"kind": "gguf"}}
```

`filters` holds only the filters of this source, typed. A filter that declares a `default` and that the request leaves out is sent with that default, so the value the panel shows and the value the add-on gets are the same. The values are: a string for an enum or a text,
a boolean, a number for a range. The tool answers with `{"results": [...]}`. A row has the
fields `id`, `title`, `uri`, `magnet`, `url`, `upstream`, `revision`, `size_bytes`, `downloads`, `likes`,
`seeders`, `tags`, `pipeline_tag`, `license`, `gated` and `last_modified`. The host checks
every row (`search-result-validation`):

- `uri` must start with a scheme that the importer accepts: `huggingface://`,
  `pirateface://`, `magnet:` or `https://`. A row that fails is dropped.
- Optional `upstream` is the HTTPS URL of the original repository. The host limits `revision` to 200 bytes.
- `id` is at most 200 bytes, `title` 300, `url`, `upstream` and `magnet` 2048, and a row has at most
  32 tags of at most 64 bytes. A row over a cap is dropped.
- At most `MaxLimit` (50) rows are read.
- The host sets `provider` to the source ID, whatever the row says. It computes
  `installed`, `installed_name`, `backend` and `has_variants` itself and discards the
  values of the add-on.

Dropped rows are counted in the `dropped` field of the status of the source. An error, a
timeout (15 seconds) or an answer that is not valid JSON gives a failed status for that
source only. Text from a source is untrusted when it reaches the assistant: the `search_models` tool puts the rows and the failure texts of add-on sources in one field, `untrusted_sources`, fenced as untrusted text, and keeps them out of the plain fields.

### Routes

| Route | Does |
|---|---|
| `GET /api/models/search` | Searches the enabled set of the caller. `providers=a,b` limits the sources. `filters.<source>.<id>=value` sets a filter of one source; an unknown filter or a value that does not fit its type gives a 400 that names the filter. The answer has `results`, `providers` (each with `title`, `ok`, `count`, `dropped`) and `sources` (title, icon, sorts and the filter schema of each source). |
| `GET /api/models/search/sources` | The sources that are installed, and the enabled set of the caller: every visible source minus the ones the caller turned off. `missing` is always empty and stays for older clients. |
| `PUT /api/models/search/sources` | `{"enabled": ["huggingface", "<source id>"]}`. The host stores the visible sources that are not in the list as the ones turned off. An ID that is off and has no installed add-on stays off, so installing the add-on again keeps the choice. |

The `enabled` list has at most as many IDs as the visible sources plus the stored off IDs plus the built-in source, and never more than 64; a longer list gives a 400. The list of sources turned off is kept per person with the other per-person add-on choices (key `provider-model-search-off`), so every
frontend of a cluster reads the same answer. Changing it needs no restart. The first version of the feature stored the enabled set under `provider-model-search`; that key is no longer read.

### Test a source

`pkg/modelsearch` has a fake broker that stands in for the add-ons. Use it to test the
fan-out, the row checks and the filter checks. `pkg/addons/contract/modelsearch_test.go`
covers the manifest rules.
