+++
url = "/features/chats-agents/"
disableToc = false
title = "Saved agents, triggers and inbox"
weight = 20
devbuild = "feature"
+++

A saved agent is a definition you can start a [chat]({{% relref "/features/chats-and-agents/chats" %}}) with.
It has instructions and four lists: the MCP servers, add-ons, collections and
skills the chat may use. Triggers and the inbox build on agents and are
described on this page too.

## Saved agents

An agent has:

| Field | Meaning |
|---|---|
| `name` | 1 to 80 characters. Unique for you, ignoring case. |
| `description` | A short note for you. |
| `instructions` | Text added to the system prompt of every turn. At most 32 KiB. |
| `model` | Optional. The chat uses this model. Chat-capable model aliases can also be selected; the agent saves the alias name, not its target name. Without it, the chat is created with the model you choose. |
| `mcp_servers` | Names of servers in the model's MCP configuration, and your [MCP connectors]({{% relref "/features/chat-apps/mcp-servers#mcp-servers" %}}) as `connector:<id>`. The form lists both as a picker; it does not take free text. A save that adds a `connector:<id>` you have not defined, or, for an agent with a fixed model, a name that is not one of that model's MCP servers, is a `400` ("... is not one of your MCP connectors"). A name the agent already holds is kept, so an older agent still loads and saves; the form shows it as **Not defined** with a remove button, the Effective view says it is ignored, and the agent's chats skip it. |
| `addons` | IDs of installed add-ons. |
| `collections` | Names of your collections. |
| `skills` | Names of skills. The index of skills and the `load_skill` tool of the chat offer only these. |
| `plugins` | Install IDs of [plugins]({{% relref "/features/plugins" %}}). A chat with the agent gets the skills of these plugins only, and only those you enabled for yourself. The skills of a granted plugin need no entry in `skills`. |
| `builtins_off` | Groups of built-in tools the agent's chats never have: `shell`, `files`, `web`, `media`, `collections`, `subagents`, `triggers`, `changes`, `localai_client` (the inference tools) and `localai_admin` (the server-management tools). It is a ceiling: a chat with the agent shows the group switched off and cannot switch it on. Empty (the default): the chat has every group it has by default. A group this server does not offer is dropped. |
| `builtins_on` | Opt-in groups of built-in tools that chats with the agent start with: `saved_agents` and `localai_admin`. The chat can switch them off. `localai_admin` is for administrators and is never offered in a messaging chat or a run that starts by itself, whatever the agent says. |
| `network` | The network of the [Sandbox]({{% relref "/addons/catalogue/work/sandbox-settings#network-access" %}}) commands of the agent's trigger and connector runs: `off` (the default), `registries` (called Custom in the UI: the package registries and the administrator's custom domains) or `all` (every public host), capped by the administrator's `chats_egress_ceiling`. A run never shows a card: a host outside it is blocked, and the block is in the run's output. A chat you start with the agent starts with this preset too; you change it in the chat's Tools menu. The agent form sets it in the add-ons fold. |
| `folders` | Optional. Up to 8 folders of your files that chats with the agent work in, each with its own mode: `read` or `write`. `folder` is the same with one entry. Without them the agent works on all your files. See [Folders of an agent](#folders-of-an-agent). |

The agent form shows the same Tools list as the Tools menu of a chat, with a
short description under each switch: the built-in tool groups, the add-ons, your
connectors, and the skills. What you switch on is saved in `addons`, `mcp_servers`
and `skills`; what you switch off among the built-in groups is saved in `builtins_off`.

Each list is an exact grant. An empty list grants nothing: a chat with an agent
that names no add-ons has no add-on tools, even when you could use some. A
plain chat, with no agent, is not changed.

Document selections keep the names `docx`, `pptx`, `pdf`, and `xlsx`.
Selecting a skill does not grant its provider or command execution.
Grant Simple Office explicitly for its tool-based procedures; no command runner is required.
For Sandbox procedures, grant Sandbox and allow its selected, usable isolated `bash` tool.
A host command runner alone does not qualify.
Without an eligible provider, the selected skill is unavailable; no built-in document procedure serves instead.
An unavailable provider pin never silently selects another provider.
See [Document skills]({{% relref "/features/chats-and-agents/chats-skills#document-skills" %}}) for provider choices and OFF preferences.

### Add-on changes apply at once

An add-on you turn on for a chat, or name in an agent, is allowed to change
your data in that chat. A tool call that adds rows, changes a schema, creates a
database or starts a job is applied at once, as you, with the same permission
and stale-data checks as the Add-ons page. There is no confirmation card. The
model is told what was applied, and the chat shows it under the turn: one card
for each add-on, such as "Ran 5 commands on Devbox" with "SSH · 3 output files".
Open the card to see one row for each call (the command or the tool, its time,
the exit code of a command that failed) and the files that a call left in the
chat. A file shows its first part in the card, and **Download** gets the whole
file. A file that opens as a web page, such as HTML, XHTML or MHTML, has no
**Download**, because a saved web page opens with network access. The card shows
its first part as text, or says that the file cannot be downloaded or previewed. A change the add-on kept a change set for can be undone from the chat with
an Undo button (Tables rows, schema and databases, and Fine-tuning and
Quantization job starts). When the changes of a card cannot be undone, the card
says so once, with the reason. File changes of the Sandbox and Office add-ons are one change set in the
history of your files and can be undone there. A trigger or a scheduled run behaves the same, with no
proposal waiting for a browser. Other ways to call add-on tools, such as the
OpenAI-compatible API and MCP, still store a proposal that only your own
browser session can confirm.

### An agent never gives more than you have

A chat gets the intersection of the agent's lists and what you may use at that
moment. If an add-on is disabled, a collection is deleted or you lose the MCP
feature, the chat still starts. The thing is absent, and the model gets one
line at the start of the turn, for example `unavailable this turn: add-on
office, collection docs`. A sub-agent of the chat can only get tools the chat
has, and the groups of built-in tools that the chat switched off in its Tools
menu (for example **Your files**) stay off for the sub-agent too.

A chat can also start a saved agent as a sub-agent, when you switch **Saved
agents** on in its Tools menu. See [Saved agents as
sub-agents]({{% relref "/features/chats-and-agents/chats-sub-agents#saved-agents-as-sub-agents" %}}).

If you delete an agent, the chats that ran with it keep their history. For an
agent without a folder, their next turn runs without the agent's tools,
and the model is told that the agent was deleted. For an agent with a folder,
the next turn is refused instead; it never falls back to all your files.

### Pages

The Agents page (**Agents** in the sidebar, `/app/agents`) lists your agents with the chats that ran with
each one, and links to **Automations** and the [**Tasks**]({{% relref "/features/chats-and-agents/agent-jobs" %}}).
A page for one agent (`/app/agents/{id}`) shows its definition, the triggers that
start it and its run history from the server (the chats you had with it and the
ones its triggers and connectors started). Create and edit an agent in a form of
folds with a preview of the definition and of what changed. **Export** and
**Import** use the server's agent file (see below); the import opens the new
agent and says what the server changed. It also reads the JSON export of an
older agent, and names what it could not take over. With no agents yet, the
page offers the server's starter agents. Chat with an agent from its row: the
chat page opens empty with the agent chosen.

### API

```
curl -X POST .../api/chats/agents -H 'Content-Type: application/json' -d '{"name": "Reviewer", "instructions": "Answer in French.", "addons": ["office"], "skills": ["review"]}'
curl .../api/chats/agents
curl -X POST .../api/chats -H 'Content-Type: application/json' -d '{"agent_id": "<id>", "model": "my-model"}'
```


With authentication on, add `-H "Authorization: Bearer $API_KEY"` to each request.

`takes` and `gives` are what the agent takes and gives as a step of a [workflow]({{% relref "/features/chats-and-agents/workflows" %}}): at most 32 fields each, as `{path, type, items, label, description, example, fields}`, with the types `text`, `number`, `yesno`, `time`, `list` and `record`. An agent with no `gives` gives its last answer as the text `answer`. On the agent's edit page, **In automations** edits both lists. The agent page lists the workflows with a step of the agent under **Used by automations**; `GET /api/chats/agents/{id}/automations` lists them, with the one-step automations that ask the agent. While any of them uses the agent, `DELETE /api/chats/agents/{id}` is refused with `409` (`agent_in_use`) unless it has `force=true`: the page shows the list and asks before it deletes.

`GET`, `PUT` and `DELETE /api/chats/agents/{id}` read, replace and delete one.
A `PUT` replaces every field except `folders` (see below), `plugins`, `network`, `sandbox_profile`, the tool switches `builtins_off` and `builtins_on`, the [connections](#connections-of-an-agent), [`send_to`](#can-send-to) and `takes` and `gives`, which it keeps when the body does not name them (an empty list or object clears them; `"network": "off"` turns the network off and `"sandbox_profile": ""` goes back to the default). Chats that already run with the agent use the new
definition from their next turn. Another user's agent is `404`, unless it is
[shared with you](#share-an-agent): then you may read it and chat with it, and
an edit, a delete or an export is `403`.

Agents need the `agents` feature, which is off by default for a user (see
[Chats permissions]({{% relref "/administration/chats-deployment#permissions" %}})). They have no administration
tools, as they are your own settings.

### Pause an agent

Pause an agent to stop it from starting anything, without changing its
definition, triggers or connections. Use **Pause** in the menu of its row on the
agents page or on its own page, and **Resume** to start it again. The agent then
shows **Paused**. Only the owner can pause or resume an agent. An agent that you
share is paused for every person who uses it.

While an agent is paused, no new run of it starts:

| What would start a run | What happens |
|---|---|
| A chat message, regenerate, edit or resume | Refused. The composer of the chat is off and says why |
| A [goal]({{% relref "/features/chats-and-agents/chats-goals" %}}) | It pauses. Resume the agent, then the goal |
| A [trigger]({{% relref "/features/chats-and-agents/chats-automations" %}}) or a [loop]({{% relref "/features/chats-and-agents/chats-loops" %}}) | The run is recorded as skipped, with the reason. The trigger or loop keeps its own on or off state |
| A [sub-agent]({{% relref "/features/chats-and-agents/chats-sub-agents" %}}) or a handover | Refused, or the handover job stops |
| A workflow step or an agent job | Fails with the reason. A trigger that started the workflow records the firing as skipped |
| An add-on (`agent.run`) | Refused with the code `agent_paused` |
| A message from a messaging app | The sender is told that the agent is paused |

A run that is going finishes. The result of a background sub-agent for a chat
of the paused agent waits there as a message. A run that [waits in line](#runs-at-once) does
not start. Nothing is caught up after you resume: a trigger waits for its next
firing.

On the API, `POST /api/chats/agents/{id}/pause` and
`POST /api/chats/agents/{id}/resume` return the agent, whose `paused` field says
the state. A `PUT` of the agent never changes it. A refused request answers
`409` with the error type `agent_paused`; an agent job answers `409` with
`"code": "agent_paused"`.

```
curl -X POST .../api/chats/agents/<id>/pause
curl -X POST .../api/chats/agents/<id>/resume
```

### Runs at once

An agent can limit how many of its runs go at the same time. In the agent
editor, open **Runs** and choose **At most** and a number, or leave **No extra
limit**. The limit counts every run of the agent: chats, trigger runs and runs
that an add-on starts. It is optional, and you may set it from 1 up to the
server limit.

The server has a limit of its own, **Agent runs at once** in Settings (default
32, 1 to 1000), that counts every agent run of every person. A run starts only
when both the agent and the server have a free place; the lower number decides.
**Add-on agent runs at once** is a third, separate cap: it counts the runs of
one add-on for one person, and it stays an immediate refusal.

A run that finds no free place **waits in line**. The chat shows
*Waiting: 2 of 2 runs of this agent are active. Yours starts when one ends.*,
its place and since when, and a **Stop waiting** button. The message is kept and
starts by itself, oldest first. The line has rules:

- At most 10 runs wait for one agent. A new run over that is refused with a
  plain message that names the agent (`429`, `agent_queue_full`).
- A run that waits 30 minutes gives up. Its message is kept. A trigger run ends
  as failed, with the reason.
- A run that waits counts against the hourly limit of an add-on when it starts,
  not when it is asked for.
- Sub-agent chats are never counted or refused, so a parent cannot wait for its
  own child. Goal continuation, commands, edits and resume of a chat that
  already ran are not limited.

An add-on that declares feature level 28 sees a waiting run as `waiting` with a
place (see [host operations]({{% relref "/addons/contract-reference/host-operations" %}})).
An add-on that does not declare it gets the refusal at once, as before, with a
text that names the agent. The add-on setup shows the limit of each agent, read
only, with a link to the agent, where it is changed.

On the API, `runs_at_once` is a field of the agent: `PUT` keeps it when the body
leaves it out, `0` clears it, and a number above the server limit is `400`. A
send that has to wait answers `waiting: true`, `GET /api/chats/{id}` has a
`waiting` object (`place`, `since`, `going`, `limit`, `scope`), and
`POST /api/chats/{id}/stop-waiting` leaves the line.

**With several frontends**, the count and the line are shared. The count is the
set of claimed turns in the database, taken by one atomic claim, so two
frontends cannot both take the last place. The line is two columns on the chat
row, and its timeout is read from the stored time, so no frontend holds line
state. Any frontend starts the oldest waiter when a turn ends or on its next
reaper tick. A waiter promoted this way starts on the frontend that saw the free
place, not on a chat worker. With JSON storage there is one process and the same
rules hold inside it.

### Memory of an agent

The optional field `memory` chooses the notes of an agent: `mine_and_own` (reads your notes
and its own, saves to its own; the interface sets it for a new agent), `own`, `mine` or `none`.
The form shows the level from this field and the grant `memory.write`: `none` is Off, any
other choice without the grant is Reads notes, and any other choice with the grant is Reads
and saves notes. Nothing else is stored.
An agent without it is "as before": it reads notes when its add-ons name `memory`, and the
model chooses where a note goes. The host enforces the choice. A `PUT` without `memory`
keeps the stored one. `DELETE /api/chats/agents/{id}?memory=keep|export|delete` says what
to do with the agent's own notes (default `keep`). The optional field `memory_save` (`always`, `auto` or `never`) is the agent's own rule for saving a note: `always` and `never` can only be stricter than the person's setting, `auto` (Save it and tell me) lets this agent save at once even when the person's level is ask (the person's own always and never still hold), `ask` is refused with a 400, a `PUT` without it keeps the stored rule, and `use_mine` clears it. See [Short memory]({{% relref "/features/chats-and-agents/short-memory" %}}#memory-for-each-agent).

### What it can use

The agent form has one section, **What it can use**, with three sources and the
tool levels on top:

- **Built-in tools**: the groups LocalAI serves itself, with their options.
- **Add-ons**: one row for each add-on, with its switch, the account it uses,
  a **Right now** sentence, the skills that come with it and its tools (the ones
  that change data are marked).
- **MCP servers**: a picker over your defined MCP connectors and the MCP servers
  of the agent's model, one switch each, with a search field when there are
  many. They write the `mcp_servers` list. They aren't under **Advanced**, and there
  is no free text.

A level (Look only, Assistant, Full) sets the built-in tools and permissions only.
It does not touch add-ons, accounts, MCP servers or skills.

**Right now** says what a chat of the agent gets from the add-on, by the same rule
the server uses to pick the account: an add-on that is off offers nothing; one
that needs no account just works; the accounts the agent names are used; with
none named, your only account is used; with two or more and none named, a chat
asks you to pick one before it gets any tool and a run with nobody there (a
trigger, a messaging chat) gets none. That last case, and an add-on with no
account at all, are shown in amber and in the Effective view as blocked.

Ticking an account switches the add-on on, as it does in a chat. Switching the
add-on off keeps the accounts, shown as **Kept for later**. Switching an add-on
on turns on the skills that come with it, with the same **Undo** and **Keep**
notice as a level; switching it off turns off only those skills. Nothing new is
stored for this: the skills that come with an add-on are read from the skill list.
Skills of an add-on show in the **Skills** list as "from" the add-on's title. The
skills that the memory provider ships are granted by the host with the notes;
the **Memory** section shows them once, without switches.

### Connections of an agent

An add-on whose tools run with the token of one of your
[connections]({{% relref "/features/chat-apps/accounts#github" %}}) lets the agent name which
accounts its chats may use. In the agent form, the add-on's row in **What it can
use** has an **Account it uses** list with a checkbox for each connection. A chat
of the agent uses that set, shows it read only, and cannot change it. With two or
more in the set, the model names the connection in each tool call (see [The
connections of an add-on]({{% relref "/features/chats-and-agents/chats-commands#the-connections-of-an-add-on" %}})). With
none ticked each chat chooses its own (with one connection, it is used); until a
person chooses, the add-on's tools are not offered. Many agents can use the same connection; the connection's row on its add-on page says how many do. The messaging connections that
answer with the agent are listed under **Identity**, read only.

Over the API an agent has `connections`, an object from add-on ID to a list of
binding IDs (`{"<add-on id>": ["<binding id>", ...]}`). Every binding must be
yours and belong to that add-on, else `400`. A single binding ID in place of the
list is read as a set of one. A `PUT` that does not name `connections` keeps
them, and `{}` clears them. The export file never carries them: a binding ID
belongs to one server, so the format and its version are unchanged, and an
imported agent has no connections until you choose some.

### Can send to

An agent can list the only destinations it may send messages to. In the agent editor,
open **Where this agent is connected** and use **Can send to**: each entry is one of your
own messaging connections and one channel you approved for it.

- With no entry, nothing changes: `send_message` follows the permissions of your
  connections.
- With entries, the agent sends only there, in its chats, in the trigger runs and the
  workflow agent steps that run as it, and in the reports of its loops. Listing a
  destination is what lets this agent send there, so the agent that answers on that
  connection needs no **Post to other channels** grant for these sends. Everything else
  still applies: the connection is yours, is on and can receive messages, its own
  permissions allow it, the channel is still approved, the add-on is available to you,
  the server has talk-back on, and the rate limits.
- A removed or unapproved channel stays in the list and is shown as such. A list with no
  usable entry sends nowhere; it never falls back to "anywhere".
- A loop report follows the same rule. With a list, a background job and a sub-agent
  send no report, and a run that nobody watches needs `act.send` to send one.
- A chat that a connection started (a bot's own chat) is not affected by the list.
- The delivery target of a trigger, and the **Send message** step of a workflow, are your
  own choices and are not limited by the list.
- A person you share the agent with never gets your connections, so their chats with an
  agent that has a list send nothing.

The switch **May send during automations** is the `act.send` grant of the agent. It is off
by default, and choosing a destination does not turn it on. A trigger also needs
`act.send` in its `acts`; the automation editor has the same switch next to where the
answer goes. A run that reads mail or web pages can be tricked into sending your data, so
turn it on only when the automation has to send.

Over the API the list is `send_to`, a list of `{"connection": <binding id>, "channel":
<channel id>}`. A write refuses a new entry that is not an approved channel of one of your
connections that can receive messages. A `PUT` without `send_to` keeps the list, and `[]`
removes it.

### Resources of an agent

Some add-ons keep their data in resources that you own or were granted, such as the
databases of Tables. An add-on can ask that each saved agent names the resources it
may use. In the agent form, the add-on's row in **What it can use** then lists your
resources under the add-on's own word for them ("Which databases it may use"), each
with a checkbox and a mode: **Read** or **Read and change**. Nothing ticked means the
agent can use none, and the row says so, unless the add-on declares that an agent with
no list uses every resource (`agentDefault: "all"`): then the row says that it can use
all of them, and ticking some limits it. The words come from the add-on's manifest
(`noun`, `noun_plural` and their translation); the form names no add-on.

Over the API an agent has `resources`, an object from add-on ID to a list of
`{"id": "<resource id>", "mode": "read" | "write"}`, at most 100 entries for each add-on. A
longer list is refused with a `400` when you save the agent, and the form stops you at 100.
A list that is too long for any other reason (for example one stored by an older version)
makes the calls of the agent to that add-on fail with a clear error; it never makes the
agent unlimited. A `PUT` that does not name
`resources` keeps the stored list, and `{}` clears it. For an add-on that defaults to
all, an empty list means every resource, and the add-on row in `GET /api/chats/{id}/addons`
carries `agent_default: "all"`. A mode other than `read` or
`write`, a repeated resource or an ID that is not a resource ID is a `400`. The field
has no effect on an add-on that does not opt in. `GET
/api/chats/agents/addons/{addon}/resources` lists what you can give an agent for one
add-on (`items` with `id`, `name` and your own `role`, and the `noun` and `noun_plural`
the add-on uses; `lang` or `Accept-Language` picks a translation the add-on has). The
add-on rows of `GET /api/chats/draft/tools` and `GET /api/chats/{id}/tools` also carry
`tool_list` (the tools of the add-on, each `read` or `write`) and `resources` (the
words, set only for an add-on that opts in).

The host applies the list on every tool call that takes a resource, as one more link
after what you may use yourself (you own it, or it was shared with you):

- a call on a resource that is not on the list is refused, and the add-on is not
  called (code `resource_not_in_agent_list`);
- a call that changes a resource listed as `read` is refused
  (`resource_read_only_for_agent`);
- a tool that names no resource, such as one that creates a new one, is not affected;
- the list tool of the add-on shows the agent only the resources on the list, and a
  `read` resource shows as `viewer`;
- a chat of the agent cannot select a resource outside the list (`403`, type
  `resource_not_in_agent_list`), and a selection made earlier is checked again at each
  call;
- the chats that triggers and jobs of the agent start, and the sub-agents of a chat,
  use the same list. A sub-agent never reaches more than the agents above it;
- the host reads the list from the stored agent at each call, so a change holds at
  once.

In a messaging chat the tools that change things need the `tools.write` permission of
the connection, as for an add-on that holds a credential (see
[Connectors]({{% relref "/features/chat-apps" %}})); paired people have them without the tick
only for an add-on the agent is connected to. Every MCP tool counts as a change there
(see [Who may use a bot]({{% relref "/features/chat-apps/access" %}})), and paired people
have the agent's MCP tools without the tick. The access view and its preview say when
an agent with no MCP tools whose add-ons only change resources has none to change
(`agent_resources_none`) or only read ones (`agent_resources_read_only`), and point at
the agent. The export file never carries `resources`: a resource ID belongs to one
server. An import drops the field and says so under `warnings`.

An add-on opts in with `capabilities.resources.agentScoped` in its manifest (feature
level 2; see [the manifest]({{% relref "/addons/contract-reference/manifest#feature-level" %}})).

### Folders of an agent

`folders` gives the agent up to eight folders of your files, each with a mode, `read` (the
agent's chats can read it) or `write` (they can read and change it). `folder`, one `{path, mode}`, is read as a list with one entry. Responses carry `folders` in the order you gave them, and `folder`, the first of them:

```
curl -X POST .../api/chats/agents -H 'Content-Type: application/json' -d '{"name": "Acme", "folders": [
  {"path": "/Projects/Acme", "mode": "write"}, {"path": "/Reference", "mode": "read"}]}'
# {"id":"...","name":"Acme",...,
#  "folder":{"path":"/Projects/Acme","name":"Acme","mode":"write","effective":"write","state":"ok"},
#  "folders":[{"path":"/Projects/Acme",...},{"path":"/Reference","name":"Reference","mode":"read","effective":"read","state":"ok"}]}
```

- A list has at most 8 folders and each folder once. Nine folders, a repeat, a
  row without a path or a row without a mode is `400`.
- Where one folder is inside another folder of the same agent, the inner
  folder works at the mode of the outer one, and `effective` says so. The file
  store gives a folder the highest mode among the folders above it, so a read
  only folder inside a write folder cannot be kept read only, and a write
  folder inside a read only folder cannot be written. A folder in the shared
  folders is always read only.
- A folder that is `missing` or `unset` stops the agent, and the error names
  the row ("folder 2 was deleted..."). The other folders do not take its place.

- `path` is a folder of your files, as the Files page shows it. `/` is all of
  your files, which with `read` makes an agent that can read everything and
  change nothing. The folder cannot be `LocalAI`, `Chats` or a folder inside
  them, and it cannot be a shared folder. A path that is not a folder of yours
  is `400`.
- The server keeps the folder itself, not its path. When you rename or move
  the folder, the agent follows it while you can read it. `path` shows its
  home-relative path, or `/shared/<name>/...` after a move into a shared folder.
  Other readable locations have no public `path`; the folder remains `ok` and
  the agent still follows it by identity.
- `state` is `ok`, `missing` when the folder was deleted or you can no longer
  read it, or `unset` when no folder is chosen yet (an imported agent whose
  folder was not found here).
- An agent whose folder is `missing` or `unset` does not start, and it never
  falls back to all your files: `POST /api/chats` answers `409` with the type
  `agent_folder_missing`, and so does a message to a chat that is open
  already. A chat whose agent had a folder and was then deleted is refused the
  same way. Choose a folder in the agent's settings, or restore the folder
  from the Trash (it comes back as the same folder, so the agent needs no
  edit), and send the message again.
- A chat with the agent reaches its folders (read only for `read`), its own
  chat folder under `Chats` (attachments and the work folder, read and write),
  the readable shared folders and the skills (read only), and nothing else.
  A folder next to the agent's folders, or above them, is not reachable.
- Scoped access has a limit of **32 folder roots per scope**: the chat folder,
  the agent's folders (at most 8), every skill folder that exists, and the
  shared folders. A chat is never refused for this. The skill folders and the
  agent's folders are always kept. A shared folder that is inside a folder
  already kept is left out, as it is reachable there. Of the others the ones
  with the lowest IDs are kept until the limit is full. The rest are not
  mounted: the model is told how many, and the response of the agent carries
  `folder_notice.not_mounted`, shown in the agent form. Leaving a shared folder
  out only removes access. Each turn checks again, so a change of the shared
  folders applies from the next message. A failure to enumerate shared folders
  refuses access instead of silently omitting them.
- The model sees the agent's first folder at `/workspace/home`, so `/a.txt` and
  `/workspace/home/a.txt` are `a.txt` in that folder. The other folders are at
  `/workspace/folder-<name>`, with " 2", " 3" and so on when two folders have
  the same name. The chat folder is at
  `/workspace/chat`, with the work folder at `/workspace/chat/work/`. The
  shared folders are at `/workspace/shared-<name>`. The file tools, the image
  and document tools, the file search and the system prompt use this layout,
  and a sub-agent of the chat gets the same folders. A file you attach to a
  message is named to the model at `/workspace/chat/<file>`.
- A sub-agent never reaches more than the chat that started it, in folder or
  in mode. A plain sub-agent and a saved agent without a folder work in the
  chat's folder, at the chat's mode. A saved agent with folders can start from
  the chat only when each of its folders is one of the chat's folders or inside
  one; it then works in its own folders at the lower of the two modes. Any other agent is refused
  with "this agent works in another folder than this chat", and `list_agents`
  does not list it.
- Commands of the chat run only in the Sandbox add-on. Its sandbox has the
  agent's folder at `/workspace/home` (read only for `read`), the chat folder
  at `/workspace/chat` (read and write), and nothing else of your files. What
  a command writes anywhere else is not saved, and the command's output says
  so. The built-in `bash` that runs on this machine is never
  offered to such a chat, also when `chats_host_exec` is `on`: a command on
  this machine can read every file LocalAI can read, so nothing can keep it in
  the folder. The Tools menu of the chat says why. On a server without the
  Sandbox, the agent still reads and changes its folder with the file tools.
- Add-ons that a chat with the agent calls work in the same folders. For an
  add-on that works on your files, such as Office or the Sandbox, `/` is the
  agent's folder, and the Sandbox sees the chat folder next to it at
  `/workspace/chat`. This holds for every tool, also one that only reads. See
  [Workspace operations]({{% relref "/addons/contract-reference/first-party-packages#workspace-operations" %}}).
- A `PUT` without `folders` or `folder` keeps the folders the agent has, so a
  client that does not know the fields cannot give the agent more files by
  editing it. `"folders": []` clears them. When both are sent, `folders` wins.
- The folder limits what the chat reaches through your files only. The MCP
  servers, web tools and collections that the agent grants are separate
  grants and are not limited to the folder. The chat is not told to build
  [Pages]({{%relref "/features/pages-and-home/pages" %}}) either: pages live in `pages/` of your home,
  outside the folder.
- The folder limits the agent, not you. The Files page, its History, Undo and
  Trash still show all your files, and a chat's file list and attachments
  keep their paths in your home there.
- Triggers and connectors that use the agent keep to its folder too. See
  [Triggers of an agent with a folder](#triggers-of-an-agent-with-a-folder) and
  the [connectors page]({{% relref "/features/chat-apps/answers#what-a-message-gets" %}}).

In the web interface, the **Files** section of the agent form is one choice in
three words:

- **No files**: the agent cannot list, read, write or search any of your files,
  with any tool. It is the Files tool switch (`builtins_off` holds `files`).
  The server then fences the agent's chats to their own chat folder and the
  read-only skill layers, so the image and audio helpers, a Sandbox command and
  an add-on cannot reach your files either. Files you attach to a chat stay in
  that chat. Any folder stored on the agent is ignored while Files is off, and
  choosing **No files** in the form removes the folders from the agent. The
  Look only and Assistant levels already mean **No files** and now select it.
  Watching a folder needs file access: a trigger that watches a folder still
  starts for such an agent but cannot open the files that arrive, and the
  trigger editor says so.
- **All my files**: the Files tool is on and the agent has no folder. A new
  agent starts here, and an agent saved before this choice with Files on and no
  folder reads the same.
- **Only these folders**: the Files tool is on and the agent has a folder list.

The folder rows, the picker and the access of each row show only for **Only
these folders**. The choice shows in the agent's header and page, in the
Effective view (**Cannot reach any of your files**, **Can reach all your files**
or **Can reach only N folders**) and in the Try it list of what a test chat does
not use. The API has no new field: send `builtins_off` with or without `files`
and `folders`.

For **Only these folders**, one row for each folder, with **Choose folder**, which opens a folder
picker of your files (`LocalAI`, `Chats` and shared folders cannot be chosen),
the access of that row, **Can read** or **Can read and change**, and a remove button. **Add folder** stops at eight. A row inside another row shows the mode it works at. The agents list and the
agent's page show the folder and its access, with a lock for read only, or
**Folder missing** with a link to the form. The Files page marks a folder that
an agent uses. A chat with the agent shows the folder next to the agent in the
message box and in the Tools menu. A chat that cannot start because the folder
is missing says so and offers **Edit agent**.

The folder is read from the stores at every request and at the start of every
turn, and nothing is kept in memory between turns (stateless per request), so
every frontend and chat worker of a cluster answers the same. A change of the
folder or the mode applies from the next message of a chat that is open; a
turn that is running finishes with the access it started with.

**Downgrade.** A server older than this feature does not know the folder of an
agent, and one from before several folders reads only the first. If you go back to such a version, its agents work on all your files
again, without a warning, and an agent file of version 2 cannot be imported
there. Before you downgrade, export and delete the agents that have a folder,
or switch off their triggers and connectors.

### Starter agents

`GET /api/chats/agents/templates` lists ready-made definitions (a research
assistant, a code reviewer, a daily digest, a writing editor). They grant
nothing. `POST /api/chats/agents/templates/{id}/create` saves one as your own
(`{"name": "..."}` is optional); then grant it tools with `PUT`.

### Builtin grants

An agent can be given built-in capabilities in its `builtins` list. The list is
empty by default, no template or import turns a grant on, and a chat of the
agent holds only the grants you may use at that moment.
`GET /api/chats/agents/builtin-grants` returns `{grants: [{name, title,
description, sensitive}]}` for the editor. The names are `memory.write`,
`profile.write`, `skills.write`, `pages.write`, `dashboard.write`, `knowledge.write`,
`triggers.propose`, `triggers.run`, `talkback.channels`, `talkback.new_channel`,
`files.upload`, `act.files`, `act.addons`, `act.send`, `act.spend`,
`project.memory.write` (**Remember things in the project**: an agent that
belongs to a project can propose a note for the memory of that project; you
confirm each note, and it never applies to a sub-agent or an unattended run),
`saved_agents` (the opt-in group of that name; granting it also switches the
group on) and `history.read` (the agent can search and read your earlier chats
with the opt-in group **Past chats**; granting it also switches the group on, an
agent that works in a folder reads only its own chats, and a run that nobody
watches, a messaging chat and a sub-agent never hold it; see
[Past chats]({{% relref "/features/chats-and-agents/chats-sub-agents#past-chats" %}})). A sensitive grant changes what the agent may do or reach later; the
editor marks it. The five `*.write` grants let the agent propose a memory note,
its profile, a skill, a page or a dashboard change with `propose_change`; you
confirm every proposal, and you can undo it. `knowledge.write` (**Add to
knowledge**, sensitive) lets it propose a text for one of its collections; see
[Adding to Knowledge]({{%relref "/features/files-and-documents/collections#let-an-agent-propose-a-text-for-a-collection" %}}). The **Tools** list of the agent form
and of a chat show each grant once, as an option under the switch it refines:
"Create and manage triggers" holds "Also propose from messaging apps" (`triggers.propose`)
and "Let triggers start from messaging apps" (`triggers.run`); "Suggested
changes" holds the five `*.write` grants; "Knowledge" holds `knowledge.write`; "Your files" holds `files.upload` and
`act.files`. An option is greyed, with the reason, while its switch is off, and keeps its
stored value. `talkback.channels` and `talkback.new_channel` are in the section
"Messaging apps", and `act.addons`, `act.send` and `act.spend` in "When nobody is
watching". "Saved agents" is one switch: either the group `saved_agents` in
`builtins_on` or the grant of that name turns it on, switching it off removes both, and
switching it on adds only the group. Each switch and option has one line that says what it
lets the model do, and the form names a messaging connection of the agent that does not
allow an option the agent holds, with a link to the permissions of that connection. A chat
of the agent lists the grants it holds, read only. "Select all" never touches a grant. A write to the agent without the
`builtins` field keeps them, an empty list clears them and an unknown name is
refused (an import drops it).

In a chat that a messaging connection started, the grants also decide which tools
the model gets. A tool exists when the sender holds the capability on the
connection, the agent holds the grant, and the chat did not switch the tool off.
Four grants work this way: `triggers.propose`, `triggers.run`, `talkback.channels`
and `files.upload` (a sender's files going to the agent; it does not let the agent send files out), plus the sensitive
`talkback.new_channel`. An agent that has no `builtins` list at all keeps the
non-sensitive ones. A sensitive grant is never implied: it needs to be
on the list. The moment you grant any built-in, the list is the whole answer, so
add the connector grants you want to keep (granting only `memory.write` to an agent
that proposed triggers from a messaging app turns those off; nothing is deleted
and they work again when you grant `triggers.propose`). The `act.*` grants are
the ceiling of the action policy of unattended runs (see
[Action policy of unattended runs](#action-policy-of-unattended-runs)).

### Export and import

```
curl .../api/chats/agents/<id>/export > reviewer.json
curl -X POST .../api/chats/agents/import -H 'Content-Type: application/json' -d @reviewer.json
curl -X POST .../api/chats/agents/import -F file=@reviewer.json
```

The file holds the definition only (kind `localai-agent`): no ID, owner or
time. The version says what the agent needs, so that an older server refuses
a file it cannot read safely instead of importing an agent with more access:

| Version | The agent |
|---|---|
| 1 | Has no folder and no tool switches. |
| 2 | Has one folder. The file carries `folder` with the folder's path at export time and the mode, for example `{"path": "/Projects/Acme", "mode": "read"}`. The path is empty when the folder is missing, not chosen, or now outside your home. |
| 3 | Has several folders. The file carries `folders`, a list of the same `{path, mode}` entries. |
| 4 | Has tool switches (`builtins_off`, `builtins_on`). A server that does not know them refuses the file instead of giving the agent every tool. |
| 5 | Belongs to a project. The file carries `projectRef` (the project name, as a hint only) and the two project folders as the project-relative paths `files` and `memory`. It carries no folder ID and no path of your files. |
| 6 | Has a list in [Can send to](#can-send-to). The connection IDs are never written: the file says only that there is a list. The imported agent has one destination that is not chosen, so it sends nowhere until you choose destinations or remove the entry. A server that does not know version 6 refuses the file. |

A server that reads only version 1 refuses a version 2 file, and one that
reads only version 2 refuses a version 3 file, so an agent limited to folders
is never imported somewhere as an agent with more files. The same holds for
versions 4 and 5.

The `builtins` list, `memory` and `memory_save` are extra fields of any
version. A server that does not know them ignores them, so the agent arrives
without the grants and without its own save rule (it then follows
the setting of the person). A server that knows `memory_save` but only `always`
and `never` refuses a file with `auto` (400).

An import always makes a new agent. It has the exported `memory` choice and
`memory_save` rule and none of the original's notes. A name you already use
gets " (2)", " (3)" and so on, and a model that this server does not have, or
that you may not use, is dropped. The response lists such changes under
`warnings`. The grants (MCP servers, add-ons, collections, skills) are kept as
names; a grant that names something you do not have gives the chat nothing,
as for any agent. Secrets are never part of an agent, so the file has none.

Folders on import (versions 2 and 3). Each path is looked up in your files. A
folder that is not found stays in the list as a row that is not chosen, with
the mode, and a warning names it. When you have no such folder, the agent is
saved with the mode and no folder (`state: unset`), it does not start until you
choose one, and a warning says so. A followed folder in a shared location
stays usable by the original agent, but its export carries an empty path and
the mode. Import keeps it scoped with state `unset` and warns you to choose a
folder; it never interprets the shared path as a folder in your home.

Version 5 on import. The project is never taken from the file. You choose one
of your own projects with the query parameter `project_id`, or create one with
`create_project=true`; until you do, the answer is `409` with the error type
`project_required` and the project name in `project_name`. The request
parameters are the only mapping: see
[Agents created from a project]({{% relref "/features/chats-and-agents/projects-reference#agents-created-from-a-project" %}}).

### Run history

`GET /api/chats/agents/{id}/runs` lists the chats that ran with the agent,
newest first: the ones you had with it, the ones its triggers started
(`origin: trigger`) and the ones its connectors started (`origin: connector`),
each with `running` and `last_turn`. `total`, `failed` and `running` count every
run among your newest 5,000 chats. Open a run with `GET /api/chats/{chat_id}`.
For an agent shared with you, the runs are your own chats with it.

### Share an agent

You can share a saved agent with other people on the server, or with everyone.
Use **Share** in the row menu of the agent or in the header of its page. The
[Share dialog]({{% relref "/features/sharing" %}}#the-share-dialog) finds people by name and
gives each one a role:

| Role | What the person can do |
|------|------------------------|
| `use` | Chat with the agent in their own chats. They see its name, its description and what it needs. |
| `viewer` | The same, and they read the full definition: instructions, tools and the things it names. |

Only you edit, delete, export or share the agent. The person can not make a
trigger, a task or a connector with it, and your own triggers and connectors
keep running as you.

A person who chats with a shared agent runs it as themselves. The chat, the
memory, the files, the folders, the add-ons, the collections and the connections
are theirs, exactly as for their own agent. Only the definition comes from you.
Your files are never used for them, and no answer to them carries a token, a
secret or the ID of your connection.

The agent never runs with more than the person's own chats start with. With the
role `use` the person does not read your instructions, so what the agent asks for
is narrowed to what their own new chat gets:

- **Network.** Their chat starts with the narrower of the agent's network preset and
  the instance default for a new chat, never with your preset above it. The person
  can widen the network of the chat themselves, up to the instance limit.
- **Opt-in tool groups.** The groups the agent turns on (its saved agents, the
  earlier chats) start off in their chat. The person can turn them on in the chat.
- **Built-in grants.** The agent holds a grant only when the person may use it, as
  for their own agent.

The connections the agent names are yours. A chat of the person uses one of them
only while you share that connection with them (role `use`), and only when it is
not a choice:

- When the person has no connection of their own for the add-on and holds a
  grant on exactly one of the agent's connections for it, the chat uses that one.
- When the person has a connection of their own for the add-on, or holds grants
  on several of the agent's connections for it, the chat uses none of yours by
  itself. The person picks the connection in the chat, from their own and the
  ones shared with them.
- The agent's connections do not lock the person's chat, as they do in your
  own chats: the person may always choose another one.

Sharing the agent does not share what it uses. Before the dialog adds a person,
it lists what the agent names and asks you, for each thing that can be shared,
to choose one of the options the server offers for it, or **Not shared**. The
options come from the roles the kind of the thing grants:

| Thing | Options | Role of the grant |
|-------|---------|-------------------|
| Collection | **View** | `viewer`: search and read. To let the person add entries, give `editor` from the collection's own Share dialog. |
| Connection | **Use** | `use` |
| Add-on resource | **View**, and **Use** when the agent writes it | `viewer`, and `editor` for **Use** |

A folder, a skill, an add-on, an MCP server and a built-in grant can not be
shared this way: the person needs access of their own. The dialog applies each
choice as a grant on that thing, for the same person.

The agent page of a person tells them what they are missing: each thing the agent
names is **ok**, **missing** (not shared with them) or **unavailable** (the server
or their account does not offer it). A connection of yours is **ok** while you
share it with them and **missing** otherwise. The list also shows the network
preset and the opt-in tool groups the agent asks for: **ask** when their chat
starts without it and they can turn it on, **unavailable** when the instance does
not allow it. A chat with the agent shows the same notice before the first message.

When you lower the role or remove the person, a run of the agent in one of their
chats stops, and the chat takes no new message with the agent. Their past chats
stay readable. When you delete the agent, every grant on it is removed.

The API:

| Method and path | What it does |
|-----------------|--------------|
| `GET /api/chats/agents` | Your agents, then the agents shared with you. `access.role` is `owner`, `use` or `viewer`; `access.owner` names the person who shared it; your own agents carry `access.sharedWith` and `access.share_id`. |
| `POST /api/chats/agents/{id}/share` | The ID of your agent in the sharing API, made on the first call. Owner only. |
| `GET /api/chats/agents/{id}/references` | What your agent uses, and how each thing can be shared: `share.kind`, `share.resource_id`, `share.options` and, for each option, the role it grants in `share.roles`. For a collection or a connection that you own, the call makes its record in the sharing API, as `POST /api/collections/{name}/share` and `POST /api/chats/connectors/{id}/share` do; nothing is granted. Owner only. |
| `GET /api/chats/agents/{id}/needs` | What an agent you may use needs, and the state of each thing for you: `ok`, `missing`, `unavailable` or `ask`. Kind `network` is the agent's network preset and kind `tool-group` an opt-in group it turns on. |

Share with the [sharing API]({{% relref "/features/sharing" %}}#api), kind `agent`, the ID from
`POST .../share`, roles `use` and `viewer`:

```bash
curl -X PUT -b session=... \
  -H 'Content-Type: application/json' \
  -H 'X-LocalAI-Confirm: r0123456789abcdef0123456789abcde' \
  -H 'Sec-Fetch-Site: same-origin' -H 'Sec-Fetch-Mode: cors' -H 'Sec-Fetch-Dest: empty' \
  -d '{"role":"use"}' \
  http://localhost:8080/api/shares/agent/r0123456789abcdef0123456789abcde/grants/@everyone
```

Errors: `403` with `authorization_error` for an action that is the owner's
alone; `404` for an agent that does not exist or is not shared with you (the two
are one answer); `409` with `agent_not_shared` for a new message in a chat whose
agent is no longer shared with you; `409` with `sharing_disabled` when the server
does not share agents.

### Act for another user

An administrator can add `?user_id=<user id>` to the saved-agent routes (list,
create, read, update, delete, export, import, create from a template, share,
references, needs, runs and the project move) to act on the agents of that user.
The rules are the same as on the [project routes]({{% relref "/features/chats-and-agents/projects-reference" %}}#act-for-another-user):
`403` for a user who is not an administrator and names someone else, `400` for
a malformed id, `404` for an unknown user, and one `User impersonation` log line
per request. An agent of your own, or of the user you act for, has an `owner`
field with the id of its owner. An agent shared with you never shows the id of
its owner, only the name in `access.owner`.

Sharing needs named accounts. In local-owner mode, with no accounts, the agents
show no sharing. The grants live in the sharing policy of the add-on owner (see
[Share with your team]({{% relref "/features/sharing" %}}#distributed-mode)). The agent keeps only
the ID of its sharing record, in the agents table, so every frontend reads the
same one. A frontend that is not the add-on owner asks the owner for every
sharing decision, so a shared agent works on every frontend, also when the
add-on owner is a separate process (`--addons-role=owner`). When the owner
cannot be reached, no shared agent is listed or run: the agents list shows your
own only, a new message in a chat with a shared agent is refused, and a running
turn of a shared agent stops. With add-ons off, no agent is shared.

## Connectors

A [connector]({{% relref "/features/chat-apps" %}}) binds a Telegram bot or a Slack app to an agent, so a person can talk to it from Telegram or Slack. An [MCP connector]({{% relref "/features/chat-apps/mcp-servers#mcp-servers" %}}) is a tool server that an agent can name in its `mcp_servers` list.

## Triggers

A trigger starts a chat as you, by itself. Each run is an ordinary chat of
yours: it uses your files, your quota and your model allowlist, you can open it
and undo what it changed, and it is marked with its trigger. To repeat a
prompt inside one chat, every few minutes, use a
[loop]({{% relref "/features/chats-and-agents/chats-loops#loops-repeat-a-prompt-in-a-chat" %}}) instead
(see *Loop or trigger?* there). There are two kinds.

| Kind | Runs | Fields |
|---|---|---|
| `schedule` | At a time | `schedule`, `time_zone` (an IANA name; UTC when empty) |
| `file` | When a file arrives in a folder of your files | `folder` (a path inside your files, such as `/Contracts`), `quiet_seconds` (default 30), `min_gap_seconds` (default 60) |

A schedule is one of `daily 08:00`, `weekdays 09:30`, `weekly mon,thu 09:30`,
`monthly 15 08:00`, `once 2026-12-24 18:00` or five cron fields. The cron fields are numbers, lists, ranges and steps (`*/15`, `1-5`, `1,15`); names such as `mon` or `jan` are not read, and `weekly` takes day names. A time that
does not exist in the time zone (a daylight-saving gap) moves to the first valid
minute after it, and a repeated hour runs once. `GET /api/chats/triggers/preview?when=...&tz=...`
shows the next times and says what the text means.

A file trigger waits until the file has not changed for the quiet period, then
starts one run for that version of the file. The first message of the run says
`A new file arrived: /Contracts/a.txt`. A run's own writes never start the same
trigger. A file that changes again after a run of the trigger began waits for
the trigger's minimum gap (`min_gap_seconds`, 60 by default, at most a day)
before it starts another run, and further changes while it waits start nothing
extra. Files that were already waiting when the run began still run. With the
daily limit, this keeps a writer that reacts to the run's output, such as a
page that saves after each change it sees, from starting runs in a loop: at
most one run a minute and 24 a day by default. An `AGENTS.md` file in a folder, or above it, is added to the first
message as rules for the run. Treat it as text from whoever can write there.

### Where a trigger reports

Each trigger selects where its results go. A connection gets the answer of a run only
when the trigger selected it: the notification chat of a connection (**Send my reminders
and notices to**) is not a selection, and gets no run results. One case is different: a
one-off timer that you set from a chat ("remind me in 10 minutes") and gave no other place
reaches the notification chats, with its result or its failure.

The answer of a run goes to the Inbox by default. A trigger that a messaging
app proposed, or that you set to report to a connection, can send the answer to
a chat or a channel of that connection instead. The Automations page and the page
of each trigger say where the runs report, under **Reports to**:

| Shown | Meaning |
|---|---|
| Inbox | The default. The answer goes to your Inbox. |
| Channel *name*, with the connection and its service | The answer is posted at the top of a channel you approved for that connection. |
| Chat *id*, with the connection and its service | The answer goes to the chat (or thread) of the messaging app where the trigger was proposed. The chat is shortened. |

The page also says when a run reports if that is not every run: only when the
answer changes, or only when a run fails. It never shows a token or a whole
chat address.

A warning, with words and not only a colour, appears when the destination
cannot receive a report now: the connection is off, deleted or unavailable (its
add-on does not run), the channel is no longer approved, or the connection may
not write there. Until you fix it, the report goes to the Inbox. The page links
to the connections page. The same fields are in `delivery` of the trigger in
`GET /api/chats/triggers`: `target`, `channel_label`, `channel_ref`,
`chat_ref`, `connection_name`, `connection_kind`, `connection_kind_title`,
`state` (`ok`, `off`, `gone`, `unavailable`, `no_channel`, `blocked`) and
`mode`.

#### Change where a trigger reports

Open the trigger, select **Edit**, and open the **Reports** section. It shows
where the runs report now, and two choices:

- **Where runs report**: the Inbox, a channel that you approved on one of your
  connections, or **Keep** for the channel that the trigger uses now. A trigger
  that a messaging app proposed can also go back to **The chat where it was
  proposed**, and it can only use channels of that same connection.
- **When to report**: every run, only when the answer changes, or only when a
  run fails.

The list holds only the channels that can receive a report now: the connection
is yours and on, its add-on runs and can receive reports, you let it write in
channels, and you approved the channel. Under the list, the form names your
other connections and says why each one has no channel to offer. Any kind of
messaging connection works the same way.

The form saves at once, because you are the person who changes it; a
confirmation card is shown only when the model asks for the change in a chat.

The REST API does the same. `POST` and `PUT /api/chats/triggers` take
`delivery`: `{"target": "channel", "connection": <id>, "channel": <id or
label>, "mode": "always" | "on_change" | "on_problem"}`, `{"target": "inbox"}`
to go back to the Inbox, or `{"target": "origin"}` for a trigger that a
messaging app proposed (leave `connection` out for such a trigger: it keeps its
own). Leave `delivery` out of a `PUT` to keep where the trigger reports. The
server makes the same checks as for `update_trigger` and answers `400` with the
reason when one fails. It checks only a new place: a save that sends back the
same place, or the same place with another mode, works even while the
connection is off. `GET /api/chats/triggers/destinations?agent_id=<id>&trigger=<id>`
lists your connections with the channels you approved, the channel that the
trigger reports to now (`current`), `from_chat` for a trigger that a messaging
app proposed, and a `reason` (`off`, `addon_off`, `tool_only`, `talkback_off`,
`no_channel`) for a connection with no channel to offer. It never returns a
token or a sender. A proposal that waits for an answer keeps the place that was
proposed: confirm it first, then change it.

### What a run gets

- **Its message.** The first message is the prompt of the trigger, the folder
  rules and, for a file trigger, the file. LocalAI adds one closing line to every
  trigger run: "When you are done, answer with one short plain sentence about what
  changed. Do not print JSON or code unless the task asks the user for it." The
  answer is what you read in the chat and the inbox, so write the prompt without
  a request for JSON output. A connector chat is a talk with a person and does not
  get the line.
- **Who it is.** The run is a chat of the trigger's owner, with the owner's
  grants. If the owner is over quota, the run fails with that reason and the
  owner gets a notification.
- **Which tools.** With an agent (`agent_id`), the tools of that agent. Without
  one, the run uses the model and the add-on and skill switches of the chat that
  made the trigger (`source_chat_id`), or the defaults of a new chat. An
  unattended run with no agent gets no add-on tool that acts at once, such as the
  Sandbox: name the add-on in an agent to allow it. A run never gets
  `propose_trigger` and cannot change its own trigger.
- **Network.** The Sandbox commands of a run reach the network of the agent's
  `network` field, under the administrator's ceiling, and nothing without an
  agent. Nobody watches a run, so no card asks: a blocked host stays blocked.
  A sub-agent follows the network of the chat that started it, its rules
  included, and never shows a card either.
- **Limits.** A run has 15 minutes by default (`chats_trigger_run_limit`, 1m to
  24h). A trigger can set a shorter or longer time limit of its own with
  `run_limit`, a duration such as `30m` or `2h` from `1m` to `24h`; empty or `0`
  means the administrator's limit. That setting is the ceiling: a trigger whose
  `run_limit` is longer is saved as written but each run is stopped at the
  ceiling, and a lowered ceiling applies to the next run and to the check of a
  run that is found running after a restart. The API shows `run_limit` and `effective_run_limit`, the one
  that applies now. A proposal from a messaging app is held to the same
  ceiling when the trigger is set up by itself. At most 2 runs go at once, one per trigger, and a trigger has a daily
  limit (`daily_cap`, at most 1000 or `chats_trigger_max_daily_cap` when an
  administrator sets it lower). When you set none, a schedule trigger gets one
  run for each time its schedule fires in a day, and at least 24: a trigger
  every 30 minutes gets 48 and one every 5 minutes gets 288. A limit you set
  is used as written. A schedule trigger is switched off, and you get a
  notification, after 3 failed runs in a row. One that runs more often than
  hourly is also switched off after 3 runs in a row that the daily limit
  skipped. A run that is skipped because the previous run is still going is
  recorded once for a stretch of such skips, not once for each missed time. A run that is skipped or fails shows its
  reason on the trigger. An administrator sets the limits of the triggers in the
  [runtime settings]({{%relref "/administration/runtime-settings" %}}).
- **Cost.** A run is a chat turn on the trigger's model, so it uses tokens. A run
  records the prompt and completion tokens of its model requests (`tokens` on the
  run), and a trigger reports the average of its last runs, the most runs one day
  can have, and whether the model is a remote service (`cost` on the trigger).
  For a schedule, the maximum counts its times on a matching local calendar day,
  up to its daily limit. A daily schedule still counts as one across a clock change.
  LocalAI keeps no price list, so the cost is in tokens only.
- **History.** A trigger keeps its last 200 finished runs, and every run of
  the last two days. A finished run older than 30 days is removed, whatever the
  count. A run that is queued or running is never removed. Set
  `--trigger-run-keep` and `--trigger-run-retention-days` (`-1` keeps all) to
  change this. A file version that ran can run again once its old run
  is removed.
- **When it cannot run.** A deleted agent fails the run with "the agent was
  deleted" and switches the trigger off. A disabled owner skips the run. An owner
  who no longer exists, or a folder that is gone, skips the run and switches the
  trigger off. An agent whose folder is missing or not chosen skips the run with
  "the agent's folder is missing" and switches the trigger off. Each of these
  tells the owner.

### Action policy of unattended runs

A trigger run or an agent job has nobody at the screen to approve a step, so it
starts read only. LocalAI checks every tool call of such a run at the moment of
the call, not in the prompt. A tool that only reads always runs. Any other tool
runs only if the run holds the grant for its class. Add-on tools and MCP tools
always have a class. The other built-in tools either read or need a grant that a
run which started by itself never holds. Nothing is allowed on a doubt: a trigger or a connection
that cannot be read at that moment gives a read only run.

| Class | Grant | Tools |
|---|---|---|
| Read | none | Tools that only read: the add-on tools of kind `read`, the file reading tools, web search and fetch, and the other built-in tools that only read. |
| Files | `act.files` | `write_file`, `edit_file`, `move_file`, `delete_file`, and the built-in `bash` of this machine. |
| Add-on actions | `act.addons`, or `act.addons:<add-on id>` for one add-on | Every add-on tool whose kind is not `read` (`action`, `write`, `schema`, `create`), including an add-on that serves `bash`. |
| Outside | `act.spend` | MCP tools (of a server or a connector), and an add-on action tool that the add-on declares with a permission, which means it acts outside LocalAI with a credential. The last one needs `act.addons` as well. |
| Send | `act.send` | `send_message` in a trigger run: a message to an approved channel of one of the owner's connections, in addition to the delivery target. See [Write to a messaging connection]({{% relref "/features/chats-and-agents/chats-tools#from-a-trigger-run" %}}). |

What a run holds:

- **A trigger run** holds the `acts` of its trigger, limited to the `act.*`
  grants of its agent (`builtins`). A trigger without an agent has no ceiling but
  its own `acts`. Set `acts` in the body of `POST /api/chats/triggers` or
  `PUT /api/chats/triggers/{id}`: leave it out to keep the value, send `[]` to
  clear it. The trigger form (the **Permissions** section on the Automations page)
  edits the same list. A model can ask for `acts` only when it proposes a trigger
  (`propose_trigger` takes an optional `acts` list), and only for what its own
  agent holds. `update_trigger` can change the list later: each act it adds must
  be held by the agent of the trigger (and allowed by the connection, for a
  trigger from a messaging app), while an act that the trigger already lists does
  not block a change. The refusal names that agent, all the acts it lacks and its
  edit page. The change waits for you on its card. The proposal
  card lists them, and confirming it grants exactly those. A proposal from a
  chat of a messaging app carries only the acts that the binding allows
  (`approval.acts`, see [Runs may act]({{% relref "/features/chat-apps/actions#runs-may-act" %}})) and the
  agent holds; the rest is dropped and named in the proposal. A connection starts
  such a trigger without asking only in the `auto` mode, when every act is allowed
  for the binding and the sender is paired; otherwise it is left for a yes. A trigger whose plan names a file it writes (`plan.writes`) also holds
  `act.files`, because you saw that file on the proposal card. Triggers that exist
  before this change keep running, but they now read only unless they set `acts`
  or `plan.writes`.
- **An agent job run** holds the `act.*` grants of its agent, and nothing without
  an agent. A job has no `acts` of its own.
- **Read only runs.** A trigger whose proposal said its runs only read
  (`access: read_only`), or that a connection made without asking while its
  approval mode is `auto_readonly` (see
  [Approval modes]({{% relref "/features/chat-apps/actions#approval-modes" %}})), holds nothing: every
  tool that is not a read is refused, whatever `acts` and the agent say. A
  connection that cannot be read is treated as `auto_readonly`.
- **Sub-agents.** A sub-agent of an unattended run has the same limits as its
  parent. A run that nobody watches cannot start a saved agent as a sub-agent.

The trigger as REST returns it says what applies: `acts` is the list the trigger
holds, `acts_held` the part of it that applies to a run (within the grants of the
agent, plus `act.files` for a plan that writes a file), `read_only` whether a run
can only read and `read_only_why` why: `no_acts` (it holds none), `agent` (its
agent holds none of them), `declared` (the proposal said `read_only`) or `binding`
(a connection in `auto_readonly` mode made it). A trigger that a connection made
without asking also holds only the acts that its binding allows now, and `binding` gives the ID of that connection (it is left out for other triggers). The Automations page shows the same:
a "Read only" mark on each row, and the reason on the trigger.

A refused tool stays in the tool list and answers with one plain sentence instead
of running, for example "I did not run write_file: nobody is here to approve it
and this run has no permission for act.files. Say in your answer what you wanted
to do; the owner can allow act.files for this run." The model then reports it in
its answer. The refusal is a result, not an error, so the model does not retry.
Each call of a tool that is not a read writes one log line, `studio: unattended
action`, with the chat, the trigger or job, the tool, `allowed`, `reason`
(`granted`, `not_granted` or `read_only`) and the missing grant. A trigger run
that was refused a grant ends as blocked, and its reason says when the agent of
the trigger does not hold that grant: then you must add it to the agent, because
adding it to the trigger alone does not help.

### Triggers of an agent with a folder

A trigger whose agent has a [folder](#folders-of-an-agent) keeps to that
folder, like every chat of the agent:

- A file trigger must watch the agent's folder or a folder inside it. Saving
  one that watches another folder (at create, at update, and when you confirm
  a proposal) is refused with `400`: "the trigger's folder must be inside the
  agent's folder". A file outside the folder never starts a run.
- Each run checks again. A trigger made before the agent got its folder, or
  whose agent moved to another folder since, skips the run with "the trigger's
  folder is not inside the agent's folder" and is switched off.
- A run whose agent's folder is deleted, unreadable or not chosen never runs on
  your other files: it is skipped with "the agent's folder is missing", no chat
  is made, the trigger is switched off and you get a notification. Saving a
  trigger for such an agent is refused until you choose a folder. Restore the
  folder (or choose another one) and switch the trigger on again.
- If the complete file access exceeds the 32-root limit, the run fails without
  starting a chat. The trigger stays enabled: reduce the available shared
  folders and retry. This differs from a missing agent folder, which switches
  the trigger off.
- The rules of a run come from `AGENTS.md` files in the agent's folder only:
  for a schedule trigger the agent's folder itself, for a file trigger the
  folders from the agent's folder down to the watched folder. An `AGENTS.md`
  above the agent's folder is not read. The first message names folders and
  the file as the agent's chats see them: `# Folder rules: /workspace/home`
  and `A new file arrived: /workspace/home/In/a.txt`.
- The run's chat reaches what a chat of the agent reaches, nothing more.
- In a chat with the agent, the trigger tools name folders as the chat does
  (`/In` and `/workspace/home/In` are `In` in the agent's folder) and refuse a
  folder outside it. `list_triggers`, `update_trigger` and `delete_trigger`
  see only the triggers of that agent; change the others on the Automations page.

The folder is looked up at every save and every run, so all frontends of a
cluster apply the same rule (stateless per request).

A trigger runs nothing for the time before it was saved or switched on. After
downtime, a missed schedule runs once, not once for each missed time.

### What the model is told, and what is recorded

- **Timers.** In Studio, `when` takes a schedule text, `{"file_arrives_in": folder}` and
  the timers `{"in": "2 hours"}`, `{"at": "18:00"}` and `{"at": "2026-11-15 09:00"}`,
  which set a one-off trigger. A time of day is the next time it is that time; a date
  and a time names the day, and one that is past or less than a minute away is refused.
  The zone is `time_zone` (also read inside `when`, next to `at`), or the `timezone` in
  `user.json`; without either, `at` is an error that says to pass one. The description of
  `propose_trigger` and `update_trigger` gives today's date and your zone, so the model
  does not work out a day, and it changes once a day.
- **Where a run reports.** The answer of a run goes to your Inbox. In Studio, `propose_trigger`
  and `update_trigger` also take `delivery`: `{"target": "channel", "connection": <id>,
  "channel": <name or id>, "mode": "always" | "on_change" | "on_problem"}` to post the answer
  in a channel of a connection you set up (a chat app such as Telegram, Discord or Slack);
  `{"target": "inbox"}` goes back to the Inbox. The model finds the connections with
  `list_connections`, which returns only your own: the id, the kind, the name, a `status`
  sentence, whether it listens for messages (`listening`, and `enabled`, which has the same
  value), whether it has no agent and only holds a login for the tools of an add-on
  (`credentials_only`), whether its kind can receive a report (`can_receive_reports`), whether you
  let it write in channels (`talkback_allowed`), the channels you approved, with their ids and
  labels, and the resources you listed for it (`resources`, such as a repository or a mailbox
  address). A connection with no agent is never `enabled` and is not switched off: read `status`
  and `can_receive_reports`, not `enabled`. It never returns a token, a sender list or pairing
  data. Add-ons that agents only use as a tool (a code
  host, a file store, a remote shell) cannot receive a report; the add-on manifest decides
  (`toolOnly` and `agentOptional` kinds are refused). A destination is accepted only on a connection
  of yours that is on, that you let write in channels (the capability `talkback.channels`), for a
  channel you approved, and never while `LOCALAI_DISABLE_CONNECTOR_TALKBACK` is on. The checks run
  when the model asks, again when you confirm, and at each delivery; a failed delivery goes to the
  Inbox. `origin` stays for a trigger that a chat app proposed. The proposal card shows the
  destination.
- **Proof in the result.** The result of `propose_trigger`, `update_trigger` and
  `delete_trigger` ends with the state that was read back from the store after the write:
  `ref`, `state` (`proposed`, `active`, `paused`, `deleted_pending`, `withdrawn`),
  `active`, `now`, `next_run` (RFC 3339, from the schedule and the zone), when a proposal
  lapses (`expires`) and `change: "pending"` while an update or a delete waits. The same
  proposal made again says that it is the one that already waits.
- **A turn without trigger tools.** When none of the five tools is offered in a turn (the
  server runs no triggers, the chat switched the group off, a run nobody watches, a
  sub-agent, a messaging chat without an agent or without the permission, or an account
  without the feature), the note of the turn starts with one line that names the reason
  and says not to claim a reminder or a schedule was set. A turn that has the tools gets
  no such line.
- **Trace.** Each turn logs one info line, `studio: trigger tools of the turn`, with the
  chat, the origin, the agent, the tools offered, the reason for each one refused, whether
  the sender held `triggers.propose` and `triggers.change`, and the approval mode of a
  connection. Each call of a trigger tool logs `studio: trigger tool call` with the tool,
  `ok`, the error text and the `ref`. A change from a messaging chat also logs
  `studio: trigger change from a messaging chat` with the mode used. No line holds the
  arguments or any message text.

### Proposals

The five trigger tools (`propose_trigger`, `list_triggers`, `update_trigger`,
`delete_trigger` and `list_connections`) form the **Triggers** group in the chat's Tools menu. They
are on in a chat you start, and one switch turns all five off for that chat
(`PUT /api/chats/{id}/builtins {"off": ["triggers"]}`; see
[the Tools menu]({{% relref "/features/chats-and-agents/chats-tools#switch-tools-off-for-one-chat" %}})). Switch it off in the Home
composer before you start the chat to have none from the first message.

In a chat, the model can propose a trigger with `propose_trigger` and list yours
with `list_triggers`. A proposal is not active and runs nothing. It waits for you
in the chat and on the Automations page (`/app/automations`, `GET /api/chats/triggers/proposals`, with
`?chat={id}` for the ones made in one chat). Change it first if you want
(`PUT .../proposals/{id}` with the same body as a trigger; it stays a proposal),
then confirm it (`POST .../proposals/{id}/confirm`, with your `time_zone` when it
names none) or dismiss it (`DELETE .../proposals/{id}`). The chat carries the
proposal: the tool line of `propose_trigger` has a `card` of kind
`trigger_proposal` whose `id` is the proposal's id, in the live `tool_end` event
and in the transcript, so it shows again after a reload, and a
`trigger_proposed` event announces it to a client that is watching. If a proposal was made in a chat that
has an agent, the trigger keeps that agent. At most 10 proposals wait at a time,
and you can have 50 triggers (`chats_trigger_max_per_user`).

The card sits below the text of the message it belongs to. When you answer it,
it does not go away: it turns into a receipt, and the answer is kept on the
server with the proposal (`GET .../proposals/{id}` returns `state`: `pending`,
`accepted`, `declined` or `undone`), so the receipt shows again after a reload,
in another browser and on every frontend of a cluster.

- **Accepted** shows what was scheduled in plain words ("Scheduled: Every Monday
  at 09:00 (Europe/Rome)"), the name of the trigger, its next run, **View
  trigger** (the trigger has the proposal's id) and **Undo**.
- **Undo** (`POST .../proposals/{id}/undo`) switches the trigger off and removes it
  from the Automations page. The proposal stays as an undone record, and **Schedule
  it again** (`POST .../proposals/{id}/reopen`) makes it wait for your answer
  again. Undo is refused with `409` once the trigger ran (a run started by hand
  counts) or you edited or switched it on the Automations page; the receipt then
  tells you to remove it there. The response carries `can_undo` and `undo_blocked`
  (`ran` or `edited`).
- **Declined** leaves a quiet one-line receipt with **Restore**.
- A trigger you delete on the Automations page ends the receipt: the card says the
  trigger was removed (`404`).

At the start of its next turn the model is told what became of the triggers it
proposed in the chat (accepted, declined or undone), so it does not say a
trigger runs when it was undone, and does not propose a declined one again
unless you ask. A declined or undone proposal does not count towards the limit
of 10 waiting proposals or 50 triggers.

A schedule trigger runs at most once every 5 minutes, however it is made. A
shorter one (for example `* * * * *`, every minute) is refused with the reason,
and the model is told to propose a slower one. An edit of the proposal keeps the
same floor, and so do the Automations page and the REST API when you create a
trigger or change its schedule. A trigger that was saved with a shorter schedule
before this floor keeps running; you can rename it or edit its prompt, and only
a change of its schedule is checked.

A proposal also carries a plan, so you see what it does before you create it:
what a run reads (`reads`), the file in your home it rewrites (`writes`), the
Home widget that shows that file (`widget`, the widget's `id` in `LocalAI/home.json`)
and about how many tokens one run uses (`estimated_tokens`). A proposal can
also ask for a time limit for each run (`run_limit`, for example `30m`). The
card lists them with when it runs and its first run, that it runs as you with
the chat's model, the cost (and whether the tokens leave the server), the time
limit when there is one (and the lower limit that applies if the administrator
set one) and how to stop it.
When you create a trigger whose plan names a widget, LocalAI writes the
trigger's id into that widget as `trigger`, so the widget can show when it runs.
A form that edits a trigger and does not send the plan keeps it. An empty field
of the plan, or an empty `min_gap_seconds`, also keeps the saved value; to empty
one, name it in `clear`, such as `"clear": ["reads", "min_gap_seconds"]`
(`reads`, `writes`, `widget` or `min_gap_seconds`). The automation editor does
this for the fields you clear under **Advanced settings**.

### Changes from a chat

The model can also change the triggers you already have. `list_triggers` gives
each trigger a short `ref` (for example `t1a2b3c4d`): it stays the same for the
trigger and it is not the trigger's id. The list shows no prompts. To read the
prompt and the other settings of one trigger, the model passes its `ref` with
`include_prompt: true`. Each row names the agent that runs the trigger, and with
`include_prompt` it also gives `acts` (what the trigger lists), `acts_held` (what
applies to a run) and `acts_agent_lacks` (what its agent does not hold). A `ref` of another user's trigger, or one that does not
exist, is an error for the model. The model can also name a trigger by its
exact name when only one trigger has that name.

- `update_trigger {ref, name, prompt, when, time_zone, daily_cap, run_limit, enabled, reads, writes, widget, estimated_tokens, acts, delivery}`
  changes the fields it names and keeps the others. The same rules as for a
  proposal apply: a schedule that changes runs at most once every 5 minutes, the
  folder and the `writes` file must be in your files. A change of anything
  other than `enabled` does nothing by itself: a card shows each changed field
  before and after, with **Apply** and **Dismiss**. A change that only pauses
  (`enabled: false`) or resumes (`enabled: true`) the trigger applies at once,
  because you can undo it, and its card is a receipt with **Undo**.
- `delete_trigger {ref}` deletes nothing by itself: a card shows the trigger's
  name, when it runs, whether it is on and its last run, with **Delete** and
  **Keep**.

`list_triggers` also lists the proposals that still wait, with `state: "proposed"`
(the other states are `active` and `paused`), and `include_prompt` works on one. A
`delete_trigger` with the `ref` of a proposal that waits withdraws it at once;
`update_trigger` on such a `ref` is an error that says to withdraw it and propose it
again.

The tool descriptions tell the model which change waits and which applies at
once, so it does not say a change is made before you apply it. At the start of
its next turn the model is told what you did with the changes it asked for in
the chat.

After you apply a change the card is a receipt with **Undo** for one day.
**Undo** puts the trigger back as it was before the change. For a delete it
restores the trigger with the same id and settings; its run history is not
restored, and the chats of its runs were never removed. **Undo** is refused
(`409`, with the reason) after the day, when the trigger was changed on the
Automations page since, or, for a delete, when you already have 50 triggers. A
change that waits cannot apply once the trigger was changed or removed after
the model asked for it: the card says so and keeps only **Dismiss**.

The card's change is kept on the server, so the card shows the same state
after a reload, in another browser and on every frontend of a cluster. The
tool line has a `card` of kind `trigger_change` whose `id` is the change's id,
and a `trigger_proposed` event announces it to a client that is watching.

| Route | What it does |
|---|---|
| `GET /api/chats/triggers/changes/{id}` | The change: `op` (`update`, `delete`, `pause` or `resume`), `state` (`pending`, `applied`, `dismissed` or `undone`), `trigger_id`, `before`, `after` (absent for a delete), `fields`, `stale`, `can_undo`, `undo_blocked` (`expired`, `edited`, `removed` or `full`) and `last_run`. `404` a week after it was answered, when it is no longer kept. |
| `POST .../changes/{id}/apply` | Makes the edit or deletes the trigger. `409` when the trigger changed since or the change was answered. |
| `DELETE .../changes/{id}` | Dismisses the change (**Keep** for a delete). The trigger stays as it is. |
| `POST .../changes/{id}/undo` | Takes an applied change back, for one day. |

A change does not count towards the 50 triggers or the 10 waiting proposals. At
most 10 changes wait at a time. Like the other trigger tools, these tools are
offered only in a chat a person started: a trigger run, a connector run and a
sub-agent never get them. A chat that a messaging app started gets `propose_trigger`
and `list_triggers` when the connection holds `triggers.propose` and the agent holds
the grant "Also propose from messaging apps". It gets `update_trigger` and
`delete_trigger` only when the connection holds `triggers.change` (off by default,
sensitive: only a paired sender can use it) and the sender of the message holds it;
the approval mode of the connection then decides whether the owner confirms each
change in the chat or it applies at once (see
[Triggers from a connector chat]({{% relref "/features/chat-apps/actions#triggers-from-a-connector-chat" %}})).

### Clusters

In a cluster, one frontend runs the triggers at a time: the one that holds an
advisory lock in the database. A due time or a file version is one unique row,
so it runs once even when two frontends try. If that frontend stops, another
takes over, ends the runs whose chat is over as failed ("interrupted by a
restart") and tells the owner, and goes on. Triggers need the database; the
JSON store is for a single process.

With [chat workers]({{% relref "/administration/distributed-mode" %}}#chat-workers), the frontend that
leads still starts and watches each run, and a chat worker runs its turns.

The same holds for one server. A run that a stop or a restart cuts short is
recorded as interrupted, its chat shows the turn as interrupted (not done, even
if some text was written), and its owner gets a "failed" notification. The
triggers are checked every 5 seconds, so a schedule starts within 5 seconds of
its time and a file trigger within 5 seconds of the end of its quiet time.

### API

```
curl -X POST .../api/chats/triggers -H 'Content-Type: application/json' -d '{"name": "Morning digest", "prompt": "Summarise yesterday.", "kind": "schedule", "schedule": "weekdays 09:00", "time_zone": "Europe/Rome", "enabled": true, "model": "my-model"}'
curl .../api/chats/triggers
curl -X POST .../api/chats/triggers/<id>/run      # start a run now
curl .../api/chats/triggers/<id>/runs
```

A trigger in a response also has `plan` (`reads`, `writes`, `widget`), `cost`
(`estimated_tokens`, `average_tokens` and `runs`, `max_runs_per_day`, `remote`),
`last_done` (the end of the newest run that ended well), `min_gap_seconds` for a
file trigger, and each run its `tokens`. A create or replace takes `plan`,
`estimated_tokens` and `min_gap_seconds`; an empty one keeps the stored value.

An event trigger (`"kind": "event"`) starts a run when a service or a device
client posts an event to its hook. Create it with `source` (the sender name,
required), `event_type` (empty takes any type) and `matches` (up to 8
`field=value` checks on the JSON body, where `field` is a dot path such as
`pull_request.base.ref`). It has no schedule or folder. A trigger of this kind
in a response has the same three fields and `hook_path`, the path of its hook
(`/api/chats/triggers/{id}/hook`); add the address of your server.

The response to the create has `secret`, the key that signs the events (32
random bytes, base64url). It is shown there and in the response of
`POST /api/chats/triggers/{id}/secret`, which makes a new one, and never again:
get, list, update and the administrator views leave it out, and a `secret` in the
body of a create or replace is ignored. The old secret stops working at once. A
replace keeps the stored secret. A replace that makes a trigger an event trigger
gives it a secret; rotate it to read it. Only the owner can rotate; for a trigger
that is not an event trigger the call is a `400`.

A model in a Studio chat can propose an event trigger with `propose_trigger` and
`kind` `event`: it gives `source`, `event_type`, `matches` and an optional
one-line `condition` (at most 300 characters), which is added to the prompt as
`Act only if: ...`. It names in `acts` what the run needs, within what its agent
holds; without acts the run only reads. The proposal is off and has no secret.
When you confirm it, the response (`POST /api/chats/triggers/proposals/{id}/confirm`)
has `secret` and `hook_path` once, as the create does; paste them into the
sender. Reloading the proposal or the chat never shows the secret again. A
messaging-app chat cannot propose an event trigger: create it in Studio. How a
sender signs a call, the GitHub setup and the limits are on
[Event triggers]({{% relref "/features/chats-and-agents/chats-event-triggers" %}}).

`GET`, `PUT` and `DELETE /api/chats/triggers/{id}` read, replace and delete one,
and `POST .../enable` and `.../disable` switch it. Deleting a trigger stops its
running run and drops its queued runs; the chats it made stay. Another user's
trigger is always `404`. Triggers are your own settings, so they have no
administration tools.

## Inbox

The inbox is the notification center. It lists what ended while you were
elsewhere: backend updates, a finished install or removal, a trigger run that
finished or failed, or something that needs you. It does not need the chats:
with the chats off (`LOCALAI_DISABLE_CHATS`) the bell, the update notices and
browser push still work, and an item that points into a chat stays in the list,
says **Chats are off** and opens nothing. Each item has a kind
(`run_ended`, `run_failed` or `needs_attention`), a status (`ok` or `failed`),
a source (`trigger`, `connector`, `system` or `addon`; empty on items stored before
sources existed), a short title and text, and a link to what it is about (a chat, the Changes page or the Models page).
A chat that a run started is unread until you open it: opening the chat marks
its notifications read.

The **Notifications** entry is in the app on every page, not only in the chat
page. On a wide screen it sits in the sidebar, above **Administration**; on a
narrow screen it is an icon of the rail; on a phone it is a bell in the header
(and an entry in the menu). It shows the unread count (99+ above 99), in red
when an unread item is a failure, and opens one panel (a sheet over the bottom
of the screen on a phone). An administrator always sees the entry. Anyone else
sees it once they have items. Nobody sees it when the server has no notification
center (its store could not start). The `chats` feature does not matter: a
person whose `chats` feature is off keeps their inbox. A change that waits for you is listed in the
panel but is not in the count. An administrator also sees an **Activity** tab in the panel, with installs, updates and removals (see [Changes]({{% relref "/administration/activity" %}})); operations are never in the count. In the panel:

- **All**, **Unread** and **Failed** filter the list. **Failed** shows every
  failed run and every trigger or connector that was switched off.
- Items are grouped under **Today**, **Yesterday** and **Earlier**. Each one
  shows what sent it, when (the exact time on hover) and, for a failure, the
  reason.
- A click on an item marks it read and opens what it is about. A connector that was
  switched off opens the connectors page.
- Hover an item (or focus it) to mark it read or delete it. With the keyboard,
  the arrow keys, Home and End move between items, Enter opens one, Delete
  removes it and Esc closes the panel.
- **Mark all read** is in the panel header; **Clear read** and **Clear all**
  are in its menu.
- A notification that arrives while the panel is open slides in at the top
  and is highlighted for a few seconds.

You keep at most 500 notifications, none older than 90 days. The age limit applies when you read: an older notification is not listed or counted, and it is deleted the next time one is added. The exception is a set item (see below), which no trim removes. An add-on that you let [notify you]({{% relref "/addons/contract-reference/host-operations#notify-the-person-feature-level-26" %}}) keeps at most 20 of its own on top of the 500, so it never removes one of LocalAI.

### Items that LocalAI keeps up to date

Most items are written once. LocalAI itself writes a few kinds that it keeps up to date, such as the list of updates that are available. An item like that has a key, and you have at most one for each key.

- A **set item** shows a set of things, each with an id. When the set gets an id it did not show before, the item comes back as a new, unread item at the top. It reaches the browser push and the Telegram chat once, like any new item. When the set only gets smaller, or its text changes, the item is edited in place: it keeps its place, its read state and its hidden state, and nothing is pushed. An empty set removes the item.
- Delete, **Clear read** and **Clear all** do not forget a keyed item: they hide it. It stays hidden while the set is the same or smaller, and it comes back, unread, only for a new id. Marking it read keeps it in the list, and later edits do not make it unread again.
- A **once item** is posted when its key is new and never again, also after you deleted it. LocalAI uses one for each result of an automatic update, so a failure that repeats at the next pass does not fill the inbox, and one for the end of each install, removal or upgrade, keyed by the operation.

Some items have a `code` and `params` in the API (`updates.digest`, `updates.result`, `updates.checkFailed`, `updates.opDone`, `updates.opFailed`, and for gallery models `models.updateAvailable`, `models.upgradeDone`, `models.upgradeFailed`, `models.removedOld`). The app words them in your language from the params. `title` and `body` stay in English: they are the fallback for a client that does not know the code, and the text of browser push and Telegram. The update items are described in [Updates in the inbox]({{% relref "/models/backends#updates-in-the-inbox" %}}), and the model items in [Model updates]({{% relref "/models/model-updates#where-you-see-it" %}}).

```
curl ".../api/notifications?unread=1"          # the unread ones, and the unread count
curl .../api/notifications/count
curl -X POST .../api/notifications/read -H 'Content-Type: application/json' -d '{"all": true}'
curl -X DELETE .../api/notifications -H 'Content-Type: application/json' -d '{"ids": [12, 13]}'
curl -X DELETE .../api/notifications -H 'Content-Type: application/json' -d '{"all": true}'                    # empty the inbox
curl -X DELETE .../api/notifications -H 'Content-Type: application/json' -d '{"all": true, "read_only": true}' # remove only the read ones
curl -N .../api/notifications/events            # new ones as server-sent events
```

These routes carry no feature gate and work with the chats on or off. The older
paths `/api/chats/notifications...` and `/api/chats/push/...` answer the same
handlers while the chats are on (they stay behind the `chats` feature), so a
client written for them keeps working; with the chats off they answer `404`.
`GET /api/features` has `notifications: true` when the notification center runs.

**Clear all** asks first, in the
panel, and says how many notifications it removes. **Clear read** keeps the
unread ones. A removed notification cannot be restored. The list answers with
`total`, everything you keep, because it returns at most `limit` items (50 by
default, 1500 at most, so the notifications of add-ons do not hide yours); the panel loads more on request. A delete answers with
the number removed in `deleted` and the unread count left. You can only ever
remove your own notifications.

Events are live only. A client that was away lists the inbox. In a cluster, a
notification added on one frontend reaches the clients connected to any other.
When notifications are read or deleted, the stream sends a
`notifications_changed` event, so your other open tabs read the list again and
their unread badge follows. The notifications are rows in the shared database,
so clearing the inbox on one frontend clears it for all of them. The frontend
that stores a new or revived item runs the push and the Telegram forward, so
each happens once in a cluster. Besides what a trigger delivers to the place it
selected, only these items are forwarded to the notification chat of a connection: the
notice that a connector was switched off, a reminder, a one-off timer set from a chat with no other place (its result
or its failure), the line of a watch that reports to
the Inbox and an approval that waits for you. The result of any other run, the notice that such a run
failed or that a trigger was switched off, and the notes of **Send to Inbox** are not
forwarded; the news of the system (updates,
finished operations, the conversion of old data) stays in the inbox and in
browser push. An item that LocalAI writes on its own (see
above) is written by one frontend only: the one that holds the lock of the
work that produces it.

### Browser notifications

The inbox page can ask the browser for permission and subscribe it to push. A
notification is then pushed to that browser, with its title and link and nothing
else, also when no LocalAI tab is open. Clicking it opens what it is about.

```
curl .../api/notifications/push/key                       # the server's VAPID public key
curl -X POST .../api/notifications/push/subscribe -H 'Content-Type: application/json' -d '{"endpoint": "https://...", "keys": {"p256dh": "...", "auth": "..."}}'
curl -X DELETE .../api/notifications/push/subscribe -H 'Content-Type: application/json' -d '{"endpoint": "https://..."}'
```

- The server makes its VAPID key pair the first time it is needed and keeps it
  with the subscriptions: in the database, or in `push.json` (mode `0600`) under
  the data path. With neither, push is off and these routes answer `409`.
- The endpoint must be an `https` address on the public internet. The server
  refuses private, loopback and link-local addresses, both when a browser
  subscribes and when it sends, and it does not follow redirects.
- You can have 10 subscribed browsers; the oldest go first. A subscription that
  the push service reports gone is removed.
- In a cluster, the frontend that stores a notification sends the push, so it is
  sent once.

## Storage and clusters

Saved agents, triggers and runs are stored beside your chats: in the database
when there is one, in JSON files under the data path otherwise, and in memory
when there is no data path (the page then says persistent features are off). The
notifications and the push subscriptions are kept by the notification center,
which the server starts by itself, also with the chats off. It picks the same
kind of store (the database table `studio_notifications`, JSON files under
`<data path>/chats/notifications` and `<data path>/chats/push`, or memory with
push off), so an upgrade moves no data, and a failing chats store no longer takes
the notifications with it. The JSON stores are for a single process.

A cluster needs PostgreSQL, as the chats do. This is how each part of the state
behaves with several frontends:

| State | Mode | How |
|---|---|---|
| Agents, triggers, runs, notifications, push subscriptions | Shared | Rows in the database. Any frontend reads and writes them. |
| Runs at once of an agent, the server limit and the line of waiting runs | Shared | Claimed turns and two columns of the chat row, counted and claimed in one transaction (an advisory lock on PostgreSQL). No frontend keeps a count. |
| What a chat of an agent with a folder may reach | Stateless | The folder and its mode are columns of the agent's row. The frontend or chat worker that runs a turn, a trigger run, a connector reply or an add-on call reads them, and the folder, from the stores each time. Nothing is cached, so an edit applies on every frontend from the next turn. |
| Which frontend runs the triggers | Single runner | The frontend that holds the advisory lock (`KeyChatsTriggers`) runs the Runner. When it stops, another takes the lock. |
| A due time or a file version | Shared | One unique row for each trigger and due key. Two frontends cannot start the same run. |
| Trigger proposals and changes asked for in a chat | Stateless | Rows in the trigger table. Each request reads and writes them in the database, so any frontend can show, apply or undo them. The answer to a change (apply, dismiss, undo) is a conditional update of its row: when two frontends answer the same change at once, one wins and the other answers `409`, so a change is applied or undone once. |
| Quiet periods of waiting files, the memory of a run's own writes | Per leader | Kept by the Runner of the current leader. A new leader reads the change feed again from its saved position, which stays below the oldest waiting file, so a file that was waiting is found again. |
| Live notifications | Shared, live only | Sent over the message bus (subject `chats.notify.<hash>`, unchanged) to every frontend, with the "read or deleted" signal. A client that missed one lists the inbox, which is the record. |
| The supervisor of a running run | Per instance | The frontend that started the run watches it. The leader also ends any run that nobody watches whose chat is over, so a run is not lost when its frontend dies. |
| Where the turn of a run runs | Stateless | On the frontend that started it, or on a chat worker when the frontends send unattended turns there. The turn claim, its heartbeat and the waiting messages are in the database, so either one can run it and only one does. |

### JSON storage

Without an auth database, persistent chats and agent definitions use per-instance
JSON storage. These stores use in-process mutexes and atomic writes. Run one
process per JSON directory on a local filesystem; clusters use the SQL stores.
There is no cross-process directory lock or historical selection ledger.
Status observations use current principal-scoped reads in either backend.
