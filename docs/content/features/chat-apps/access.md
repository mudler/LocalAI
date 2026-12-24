+++
url = "/features/chats-connectors/access/"
disableToc = false
title = "Who may use a bot"
description = "Choose who may talk to a messaging bot and what it may do for each person."
weight = 40
devbuild = "addon"
+++

Choose who may talk to a messaging bot and what it may do for each person. A new bot answers nobody until you add people. This page covers capabilities, roles and pairing, and the connection page that edits them.

## Who may use the bot

The allowlist decides. It is empty when you make a binding, so the bot accepts
nobody. List chat IDs, user IDs or `@usernames`: numbers for Telegram, IDs such as
`U012AB3CD` and `C0123456` for Slack. A listed group or channel accepts everyone who
addresses the bot in it.

A message from anyone else is ignored: it is not answered, and the sender goes
in the sender log with a count. Open the binding in the list: its pane shows **Senders**, who tried,
and **Allow** adds a person to the allowlist.

"Anyone who can message the bot" (`accept_any`) lets everyone use the agent. The
server asks you to confirm it, because anyone who can find the bot can then use
the agent's tools as you: the request that turns it on, a create with
`accept_any` or an update that changes it from off to on, must also carry
`"confirm_accept_any": "accept any message"`, or it is a `400`. The page does
this with a confirmation. A binding that already has it keeps it on later edits,
and turning it off needs no confirmation. Use it for a public bot whose agent
grants nothing you would mind sharing.

### Capabilities, roles and pairing

Four things sit on top of the allowlist. They work the same for every connector
add-on.

- **A listed sender.** A person who is on the allowlist themselves, by their ID or
  their `@name`, is trusted with every capability that is not sensitive, as far as
  `caps` and the switches of the agent and the server allow it. Nobody needs a
  pairing or a role for that. Someone who is let in only because their channel or group
  is listed, or because the binding accepts anyone, is not a listed sender and gets no
  capability this way.

- **Capabilities** (`caps`). The ceiling you enable for a binding, from a closed list
  (`proposals.confirm`, `memory.write`, `files.upload`, `triggers.propose`,
  `triggers.run`, `talkback.channels`, `tools.write`, `loops.wait`, and the sensitive `triggers.change`, `talkback.new_channel`,
  `profile.write`, `skills.write`, `pages.write`, `dashboard.write`, `knowledge.write`, `loops.start`). The default is
  no: a binding with none enabled lets a sender talk to the agent, but the agent can
  not use any of these on the sender's behalf. A binding saved before permissions
  were enforced has none, so the first start after the upgrade gives it the usual set
  once, the same seven that **Allow the usual** turns on (`proposals.confirm`,
  `memory.write`, `files.upload`, `triggers.propose`, `triggers.run`,
  `talkback.channels`, `loops.wait`; never a sensitive one). It only touches a binding with no
  capability whose kind lists permissions, and it logs one line for each binding it
  changes. It runs once for the whole store, also with several frontends, and never
  again, so a binding you clear later stays cleared. A binding you cleared before that
  start cannot be told from one never set and gets the set too. To keep the strict
  state, set `LOCALAI_SKIP_BINDING_CAPS_MIGRATION=true` before the first start.
  A second one-time migration adds `loops.wait` to each binding that already has some
  capability and lacks it, so a bot that existed before `loops.wait` can use waits
  without a change by you. A binding with no capability stays with none. You can switch
  `loops.wait` off afterwards and it stays off. The same variable skips it.
- **Loops and waits.** `loops.wait` lets the model wait for a change (`wait_for`,
  `wait_agents`). A wait is checked by code and costs no model call until it ends, so
  the capability is not sensitive: a listed or paired sender holds it, and it is on by
  default (in the usual set, and added to existing bindings once). A wait can also
  run a shell command for each check (`script`); it needs a chat that can run
  commands, so a connector chat needs an agent, and it needs a paired sender even
  though a listed sender holds `loops.wait`. The model shows the sender the
  command it armed (see [Chats]({{% relref "/features/chats-and-agents/chats" %}})). `loops.start`
  lets the model start a loop (`start_loop`, then `schedule_next` and `loop_done`).
  Each run of a loop is a model call that nobody asked for at that moment, so the
  capability is sensitive: only a paired sender holds it, and a bot that accepts
  anyone never gives it to an unpaired sender. `loops.start` is off by default and never part of a
  preset: the owner turns it on. A loop that a connector chat started ends after a fifth of
  the run limit, as a loop of a trigger does. The connection page shows the two
  as switches of their own, **Let the agent wait for a change** and **Let the agent
  run on a timer**, apart from the table of who can do what. Both belong to the
  bot alone: a role never holds them, even when the kind lists them (the kind
  list marks them `binding_only`). Waits count against the loops and waits a chat
  and a user may have. See [Loops]({{% relref "/features/chats-and-agents/chats-loops#loops-repeat-a-prompt-in-a-chat" %}}).
- **Roles and grants** (`grants`). An add-on can declare roles, such as the admins of
  a workspace, and report the roles of each sender. You map a role to capabilities
  with `grants: [{"role", "caps"}]`. A grant is within `caps`, within what the kind
  lists as `permissions`, and never a sensitive or a binding-only capability
  (`loops.wait`, `loops.start`). The kind list
  (`GET /api/chats/connectors/kinds`) shows each kind's `roles` and `permissions`.
- **Pairing.** Only a sender you pair may use the sensitive capabilities. Ask for a code
  with `POST /api/chats/connectors/<id>/pairing`; send it as a direct message to the
  bot from an account on the allowlist. The code looks like `LA-` and eight characters,
  works once and lasts ten minutes. The host checks it before any model turn, so
  the code never reaches the agent or the sender log. A binding holds at most three
  paired senders, and a pairing ends after 90 days. End one earlier with
  `DELETE /api/chats/connectors/<id>/paired/<sender>`. A sender who sends five wrong
  codes in an hour is ignored for an hour, and every attempt is logged without the
  code.

Pairing needs only a stable sender ID, so an add-on without roles supports it too.

**This is me.** A verified account can belong to somebody else, such as a colleague.
Mark the accounts that are your own with the switch **This is me** on a verified
person, or with `PUT /api/chats/connectors/<id>/paired/<sender>` and `{"me": true}`.
A marked account can hand work to your other agents from a direct chat. Add-ons also
use the mark to know that a message is yours: mark your own account, or what you say in a
chat can be recorded as said by somebody else. The mark is off by default. Only the owner of the connection can set it,
signed in to the settings page or the API: a chat message and an agent cannot. It
ends with the pairing, stays when you verify the same account again to renew the
pairing, and is gone when you remove the pairing. The API shows it as `paired[].me`.

The host checks these values for every message. A sender may use a capability when
the capability is in `caps`, no switch is off, and:

- for a capability that is not sensitive: the sender is on the allowlist by ID or
  `@name`, or is paired, or has a role that you granted it;
- for a sensitive capability: the sender is paired. The allowlist and a role never
  count.

The allowlist can hold people and channels together. The host matches the sender of
the message against the people entries (ID, and `@name` without regard to case). It
matches the chat to decide whether the bot answers, and to find the trust level of
that channel (below). So a listed channel always lets its members talk to the bot, but
each of them gets capabilities only through a role, a pairing, an entry of their own,
or a channel that is set to let everyone act. A binding with `accept_any` lists
nobody. A sender who is let in but is not trusted still gets a role or a pairing as
before.

#### Channels where the bot listens

Every channel or group on the allowlist (a Slack `C...` or `G...`, a Telegram group, a
Discord channel) has a trust level, `allow_trust` in the API, a map from the entry to
`answer` or `act`:

- `act` (the page says **Let everyone here ask for actions**): everyone who writes in
  the channel, in a thread of it too, is treated like a listed person for the
  capabilities that are not sensitive: sending files, proposing triggers, talk-back and
  the like. The ticked permissions of the connection and the grants of the agent still
  apply, so with an empty ceiling nothing is allowed. The add-on write tools, the MCP
  tools and the LocalAI client tools still need `tools.write` ticked on the connection
  (the paired rule is unchanged). Sensitive
  capabilities, such as saving to the owner's notes or knowledge, still need a
  pairing, and the personal notes are still read for paired senders only.
- `answer` (**Answer only**): the bot answers there, but members who are not listed get
  no capability, so they have no MCP tool and no LocalAI client tool. This is the level
  of an entry stored before the setting existed, so an upgrade never widens trust. It
  is also the level of an entry that an API client adds without `allow_trust`.

On the settings page, **Who can talk to the bot** is one choice, **Only people I choose**
(the default) or **Anyone who can message it** (`accept_any`, with its warning and
confirmation). With the first choice the page shows a table of people and a table of
channels, and one box that adds a name, an `@name` or an ID. Each kind of add-on says what
an ID is: in Slack, an ID that starts with `C` or `G` is a channel and one that starts with
`U` or `W` is a person; in Telegram, a negative ID is a group; Discord cannot tell a person
from a channel by the ID, so it keeps one list, **People and channels**, with the level on
every entry. A person shows as **Verified** or **Listed**, with **Verify** (which makes the
pairing code) and **Remove**. A channel has a level, **Answer only** or **Let everyone here ask for
actions**, and **Remove**. Under the box, the people who wrote to the bot recently and are not
listed show as buttons that add them. None of this adds a field: the page saves `accept_any`,
`allow`, `allow_trust` and the pairings.

A channel that you add on the settings page starts as `act`: allowing a channel is
what you expect to let its people use the bot, and the page shows one sentence under the table: people in a channel act only inside that channel, never in a direct message. The level counts only for messages
written in that channel. A person who is not listed and writes to the bot in a direct
message is not trusted by the channel entry. `accept_any` is unchanged: it accepts
everyone and trusts nobody. The level applies to a group entry only; an `@name` or user
entry has none.

This list is not the list of channels the bot may post to. That list is **Where it may
post** (`channels`, capability `talkback.channels`) and says nothing about whose
messages the bot trusts.

When something is still refused in a channel, the bot says why in one plain sentence:
the channel is set to answer only, the person is not on the list, the action needs a
pairing, or the owner has not turned it on. The access log line carries the sender ID,
the code and the reason, for example that a sender was let in only through a channel set
to Answer only, and the settings page lists the refusal under **Recent refusals** with
**Allow <name>** (it lists the person) and **Let <channel> members act** (it sets the level of the
channel to `act`, in the form, until you save).

The access view and the log name the way a sender got a capability: `allowlist`,
`paired`, `channel` (a member of a channel set to `act`), `agent-connection` (the write
tools of an add-on the agent is connected to, and the agent's MCP and LocalAI client tools)
or `role:<id>`. If several people share one turn, the turn gets only what
all of them may do. A message that waits narrows a turn from the moment
the turn takes it, not before, and the grant of a waiting message counts for 2 hours:
a message taken later gets a turn with no capabilities. A message whose sender the
server cannot name gets a turn with no capabilities too. The grants of waiting messages
live in the memory of one server process. With several servers, a message queued on one
and taken by a turn on another gives that turn no rights (it fails closed). A turn
that carries one sender's messages only gets that sender's rights, as before.

A tool of an add-on that holds your credential and changes something outside
LocalAI (a comment on an issue, for example) needs `tools.write`. So does a tool
that changes a resource of an add-on whose manifest scopes its resources per agent
(see [Resources of an agent]({{% relref "/features/chats-and-agents/chats-agents" %}}#resources-of-an-agent)). The
host reads this from the add-on's manifest, so it applies to every add-on of that
shape. The
sender needs the capability as above; the write mode of the connection and the
confirmation of the change still apply on top of it.

Every MCP tool needs `tools.write` too: the tools of your connectors (those of a
plugin and those behind the tool search included) and of the model's MCP servers.
A tool that only reads counts as well, because the server does not trust what an
MCP server says about its own tools. A sender who may not use them gets none, and
a call checks again, so a sender who joins a running turn narrows it.

The [LocalAI client tools]({{% relref "/features/chats-and-agents/localai-client-tools#tool-groups" %}})
(images, speech, sound and video, saved voices and so on) follow the same
rule: they run your models on a sender's word. A turn without the permission has none
of them, directly or behind the tool search, and does not list the `localai` skill that
teaches them. So a sender who is only answered has none, and neither has a turn that no
sender started, except a message that you type yourself (see
[When you write into a bot's chat](#when-you-write-into-a-bots-chat)). `describe_image`
and `transcribe_audio` are not part of this group and need no permission: they read what
the sender sends.

What a sender may do belongs to the turn of their message, on a chat worker too,
and ends with it. Only a turn that goes on by itself, such as the next turn of a
goal, keeps it. A turn that no sender started has none of it: a loop or a wait
that wakes the chat, the report of a background sub-agent, or a message of yours
from the web page, apart from the MCP tools and the LocalAI client tools (see the
two sections below). A loop or a wait also keeps the permissions to wait and to
run on a timer that the sender held when it was set (see
[Loops]({{% relref "/features/chats-and-agents/chats-loops" %}})). Only what
senders write joins the turn of a sender: the report of a sub-agent, and what an
API client, a page or an add-on posts into the chat meanwhile, waits for a turn of
its own, which has none of the sender's rights. A message of a sender never joins
a turn that no sender started either: it waits for a turn of its own.

#### Loops, waits and background sub-agents

A loop, a wait (`wait_for`) and a background sub-agent go on after the turn that
set them up. They keep the right of that turn to the MCP tools and the LocalAI
client tools, and no other permission. This covers the turn that a loop or a wait
starts, each check of a wait on an MCP tool, a sub-agent after the turn that
started it ended, and the turn that receives its report.

- The server stores with the work who asked: the senders of the turn, or your
  typed message. A turn that may not use these tools stores nothing, and then
  nothing that comes from it has them.
- Each run and each check asks the connection again, as it is set up at that
  moment: the bot is on, every stored sender is still let in, the level of the
  channel, the `tools.write` permission, and the pairing where the pairing is
  what gives the right. If one of these fails for one of the senders, the work
  goes on without the tools.
- Work that several senders asked for holds what each of them holds. A wait on a
  sub-agent holds no more than what started the sub-agent.
- When a turn of a person changes a loop (`schedule_next`), the loop keeps only
  what both hold, so nobody gets the right of the person who set it up by
  changing it. A pause or a resume on the web page keeps the record, and the
  next run is checked as any other.
- A turn that runs on this record takes no other message. What arrives meanwhile
  waits for a turn of its own. A report that waits is a turn of its own too, and
  an edit of it removes its right.
- The answer goes where it went before: work that you typed answers on the web
  page only.
- A loop or a wait that was set up before this version has no record, so it has
  none of these tools. A turn that is resumed after a failure has none either.
- The platform roles and the channel membership are those of the message that
  set the work up. The server cannot ask the platform for them again.

Such a turn reads what other people wrote in the chat since the work was set up,
**including people whom the bot only answers**. Their words can steer what the
model does with these tools. If that is not acceptable for a bot:

- Delete the loops and waits that are armed: **Stop** or **Stop wait** above the
  message box, or `/loop stop`. Stopping a sub-agent ends its loop or wait.
  **Let the agent wait for a change** and **Let the agent run on a timer** only
  decide whether the model may arm new ones. An armed loop or wait still runs
  after you turn them off.
- Untick `tools.write` for the bot. Armed loops and waits then run without the
  MCP tools and the LocalAI client tools from their next run, those of verified
  people too. A bot that never had the tick gives a verified person these tools
  through the pairing alone: remove the pairing there.
- Switch off the **Sub-agents** tools of the bot's agent, so that no new
  background sub-agent starts.

#### When you write into a bot's chat

A message that you type on the web page into the chat of a bot gets the MCP tools
and the LocalAI client tools. It gets no other permission: the write tools of
add-ons, sending files, proposing triggers and the rest still need what a sender
may do.

Only words that you type in the message box count: a new message, or an edit of a
message that still waits. These do not: a suggestion, the **Continue** button, a
message that a page or an app writes for you, the voice mode, an edit or a rerun of
an earlier message, and a request with an API key. A resume and the next turn of a
goal do not count either.

A message that you type cannot set up a loop or a wait in a bot's chat, because
the two loop permissions belong to senders. A background sub-agent that your
message starts keeps the two tool families, and so does the turn that receives its
report.

The message of a sender that waits keeps that sender's rights, so only the web
page can edit it. The API refuses such an edit.

- Your message and a message of a sender never share a turn. Each waits for a
  turn of its own and gets only its own rights.
- The right ends with the turn. A message that waits keeps it for 2 hours.
- The server accepts it only from the signed-in web page. Code that runs in that
  page, such as the page of an add-on you installed, can send the same request.
  On a server without authentication, any program that reaches the server can.

The bot answers a typed message on the web page only. The messaging app gets no
answer, live preview or file of that work, also when your message waited behind the
turn of a sender or a sender wrote while it ran. That sender is answered in a turn
of their own. The same applies to what goes on with your work: the report of a
sub-agent that it started, the next turn after the bot said it would check again,
and a resume, a new answer or an edit of it. The `attach_file` tool is refused in
these turns.

The chat and its folder are still the ones the senders use. They keep your message,
what the tools returned and the files, and the bot can use them when it answers a
later sender. Do not ask for anything there that those people must not see.

The tick of `tools.write` is named "Let people who are not verified change things, use
MCP tools and make images, video or speech", because that is who it is for and what it
covers: the add-on tools that change something, every MCP tool, and the LocalAI tools
that run your models, saved voices included. Connecting the agent to a connection
of an add-on already says that the agent may use it, so the write tools of that
add-on need no tick for you and for the people you paired with the bot. All of
these must hold:

- the sender is paired with the bot, and the bot lets that sender in today;
- the agent lists the add-on and has a connection of that add-on selected in the
  agent (a connection chosen in the chat, or the only one you have, does not
  count);
- that connection is not in write mode `off`;
- you did not take the tick away after setting it (see below).

The MCP tools that the agent names and the LocalAI client tools follow the same rule.
They have no connection selection and no write mode, so only the first and the last line
apply to them.

The write mode (`propose` or `auto`) and the approval setting keep deciding whether
a call runs at once or waits for a confirmation: this changes only whether the tool
is offered. For every other sender the tick is still needed: a person on the
allowlist who is not paired, a person let in through a channel entry, anyone when the
bot accepts anyone, a role, a trigger, a job and a sub-agent. Write tools of an add-on
without a connection, such as a table of the agent, need the tick for paired people too.

An add-on that keeps your own data, such as Calendar or Contacts, is different on both
counts: you and paired people change that data without the tick, and with the tick
everyone the bot lets in can change it, a channel set to **Answer only** and a bot that
accepts anyone included. See
[Add-ons that keep the owner's own data]({{% relref "/addons/contract-reference/owner-forwarding#add-ons-that-keep-the-owners-own-data" %}}).

If you tick the permission and later take the tick away, that is your choice and it
holds: paired people then have no write tools either. Ticking it again undoes this.
A save that never had the tick changes nothing.

The access view says it for each kind of sender, with the rule that a turn uses. For
`tools.write`, each entry of `addon_tools` carries `decisions`: for each kind of sender,
whether the write tools of that add-on run, with the way (`own-data` when only the rule
for your own data opens them, `agent-connection` when the connection of the agent does).
This can differ from the decision of the permission itself, which holds for the MCP and
LocalAI client tools. When the agent has neither and every add-on tool runs for a sender,
the permission reads as allowed for that sender too.
`addon_tools_unknown` says that the tools of an add-on of the agent cannot be read now, so
the list is not complete. The paired sender shows the
permission as allowed "because this person is verified and the agent is connected to
the add-on or has MCP or LocalAI tools" (the `agent-connection` way), and the other senders show the reason
`connection_permission_off`. The table of the connection page has one sub-row for each
add-on tool. It says that paired people can use the tools because the agent is
connected to the named connection (with its write mode) and that the others need the
tick. When the tools are held back, the model hears which tools and why, so the bot
says "the owner has not allowed this bot to change things or make images or video or
speech" and not "I have no such tool", and the row says whether the cause is your removed tick, a
connection in write mode `off`, or a missing connection. The same note appears when
the agent names a connection of an add-on that no longer exists.

The agent's grants narrow the result: see Builtin grants in
[Agents]({{% relref "/features/chats-and-agents/chats-agents" %}}). For `triggers.propose`, `triggers.run`,
`talkback.channels`, `talkback.new_channel` and `files.upload` the sender must hold
the capability and the agent must hold the grant.

The check decides which tools the model gets. A tool that the sender may not use is
not offered, so the model cannot be talked into it. If the model calls one anyway, the
call is refused with the reason, and the model tells the person. When a tool is held
back for a missing right, the turn also carries one short note for the model with the
reason in plain words (for example "the owner has not enabled reminders and scheduled
tasks for this bot", or "starting conversations in new channels needs a sender that the
owner paired with this bot"). The model is told to relay it and not to say that it has
no such tool. Today this gates the
agent's change proposals (`memory.write` for a memory note, `profile.write` for a
profile), files sent to the bot (`files.upload`), the trigger tools
(`triggers.propose`), the loop tools (`loops.start` for `start_loop`, `schedule_next` and `loop_done`; `loops.wait` for `wait_for` and `wait_agents`), and the confirm phrase (`proposals.confirm`), which answers trigger proposals and change proposals alike. Messages from a
sender who may not send files get a short refusal and no turn.

A binding that was stored before this check has no capabilities. Enable what you want
with `caps`, and pair the accounts that need the sensitive ones.

The settings page has one table, **Who can do what**, where you set what the bot may do. Its rows are the
permissions and its columns are **On for this bot**, **Verified person**, **Listed person**,
**Channel: everyone acts**, **Channel: answer only**, when the bot accepts anyone,
**Anyone**, and one column for each role the kind declares. The switch of a row in **On for this bot**
is the `caps` ceiling. In a role column, a box is a grant (`grants`): it shows only for a
permission that the kind can give to a role, that is not sensitive, and a box is off until the
switch of its row is on. Each other cell is an icon and a word: Yes, Asks first, No, Waiting for a person, Off,
**Some** (the permission opens some of its add-on tools for this sender and not others) or
**Not known**. A cell reads Not known when the answer is not certain: LocalAI could not read all
that the agent uses (the decision has `unknown` and the code `not_read`), or the answer differs
between verified people (`own_accounts_only`): your own accounts can hand work to a saved agent
that has MCP or LocalAI tools, and other verified people cannot. The
page decides nothing for those cells: each one comes from the answer of
`POST /api/chats/connectors/{id}/access/preview`, which the page calls with the form as it is,
including `allow_trust`, `channels` (the places the bot may post) and `approval_mode`. The answer
carries `proposal_mode` (what the connection does with a proposed trigger). A cell that says
No or Off, and in fact any cell, opens the message, the fix and the checks that were not made. The
tools of the add-ons are sub-rows of the permission to change things in connected services. A row has a
**Details** disclosure with the description of the permission and, for **Propose triggers**, the
choices for how a proposal is approved. **Reset to the usual set** puts the switches back to what a new
connection starts with, for the agent of the connection. On a phone the table shows one kind of sender
at a time, chosen with a select.

The settings page uses one set of words. In this document and in the API, a *paired*
sender is shown on the page as a **Verified person**; the saved fields and keys (`paired`,
`allow`, `channels`) do not change. A person on the allowlist is a **Listed person**. A
chat that the bot listens in is a **Channel**. The `channels` list is the **Place the bot
may post**. For triggers and add-on writes, **Asks first** means a person confirms each
change, and **Runs at once** means it runs without asking. The switches of the
capabilities are shown under **On for this bot**.

The settings page of every connector add-on edits all of this: the table above (the switch of
each permission, the role boxes and the cells); the paired senders, with a button that shows a new
code once; the places it may post to (talk-back, **Place the bot may post**); and the section **Check it**,
with **Try it**, **Recent refusals**, the add-on writes that wait for a person and the latest calls of
add-on tools. A permission the agent does not hold cannot be switched on. A link with
`?binding=<id>` opens that binding at its table. The table states the rule: people on the allowlist
can use the ticked capabilities, and a sensitive one also needs the person to be paired; it says
when nobody is paired. A new binding starts with the usual set. The
kind list also returns `capabilities`, the closed list with a title, a description
and the `sensitive` and `usual` flags of each, so a page needs no list of its own.

To see the result, call `GET /api/chats/connectors/<id>/access`. It runs the same check
for a sender on the allowlist by ID or name (`listed`), a sender let in through a
listed channel (`anyone`), a paired sender and a sender of each role the kind
declares, and lists the latest decisions this server made (sender IDs, roles,
capability and result, never message text). An add-on settings page can show
it.

### Why a capability is blocked

Every capability in the access view says `allowed`. A refused one also says why, as data
a page can turn into a sentence and a link, in the first place the check failed:

```json
{
  "capability": "triggers.propose",
  "allowed": false,
  "reason": "the owner has not enabled triggers.propose for this bot",
  "code": "connection_permission_off",
  "blocked_by": "connection",
  "message": "This connection does not allow the bot to set reminders and scheduled tasks. Tick the matching permission on the connection.",
  "fix": {"kind": "open_connection", "target": "caps", "field": "triggers.propose"},
  "then_check": ["sender", "approval"]
}
```

Each kind of sender has one more entry, `notes.read`. It is not a permission that you can tick:
the owner's personal notes (the user and agent notes) are read into a
turn only for a paired sender, so a listed sender who is not paired, an `anyone` sender and a
role sender get `sender_needs_pairing`. The notes of the conversation itself and the agent profile are read for all.

An allowed capability has `allowed: true` and `via` (`paired`, `allowlist` or
`role:<id>`) and none of the other fields. `reason` stays the English line for logs.

The check goes through these links in order and reports the first that fails:

1. `server`: an administrator turned the feature off for the whole server.
2. `tools`: the Tools switch of the agent has the tool group off.
3. `agent`: the agent has not been given the permission.
4. `connection`: the permission is not ticked on this connection (or it has no agent).
5. `sender`: the person is not trusted for it (not on the list, needs a pairing, got in
   through a channel, or has a role without the grant).

`then_check` lists the links after the failed one that were not looked at, so more
problems may follow. For `triggers.propose` it ends with `approval`: the approval mode
shapes the result and never blocks.

| `code` | `blocked_by` | Meaning | `fix.kind` |
|---|---|---|---|
| `server_setting_off` | `server` | The feature is off for the server. `fix.target` is the setting key, `disable_triggers` or `disable_connector_talkback`. | `open_server_setting` |
| `tools_switch_off` | `tools` | The Tools switch of the agent is off. `fix.field` is `tools:<group>`. | `open_agent` |
| `agent_permission_off` | `agent` | The agent lacks the permission. `fix.field` is the permission. | `open_agent` |
| `agent_unavailable` | `agent` | The agent cannot be read. | `open_agent` |
| `no_agent` | `connection` | The connection has no agent. `fix.target` is `agent_id`. | `open_connection` |
| `connection_permission_off` | `connection` | The permission is not ticked. `fix.target` is `caps`. | `open_connection` |
| `sender_not_listed` | `sender` | The sender is not let in. | `add_person` |
| `sender_needs_pairing` | `sender` | A sensitive permission needs a pairing. | `pair_sender` |
| `channel_not_trusted` | `sender` | The sender got in through a channel set to answer only, or because the bot accepts anyone. Add the person, or set the channel to `act`. | `add_person` |
| `role_not_granted` | `sender` | The role of the sender has no grant. `fix.target` is `grants`. | `open_connection` |
| `kind_not_running` | `sender` | The app of the connection is not running, so roles are unknown. | none |
| `context_rule` | `connection` | Held, but not in this place or thread. | none |
| `knowledge_none` | `agent` | `knowledge.write` only: no collection is on the list of the agent. `fix.field` is `collections`. | `open_agent` |
| `knowledge_no_embedding` | `server` | `knowledge.write` only: the embedding model for Knowledge is not installed. | none |
| `unknown_capability` | `server` | Not a capability. | none |

The server sends no URL. A page maps `fix.kind` and `fix.target` to its own links. The
set of codes is closed, and the recent decisions carry `code` too.

The same codes feed the words a sender and the model get when a tool is held back. The
note for the model and the tool error use one whole sentence per code ("The owner has
not allowed this bot to set reminders and scheduled tasks."), with no setting names, host
names or error codes. The note tells the model to relay the reason plainly. The host
never posts it to a channel on its own.

Each capability has a verb phrase ("set reminders and scheduled tasks") that fills the
sentence of every code, so `message` always reads as a whole sentence, for example
"People in a channel are not trusted one by one, so the bot cannot save notes to memory
for them. Add the person to the allowed people."

### Text in the language of the page

The access view, the preview and the kinds call (which lists the capabilities) return
English text and, beside it, the same text in the language of the request. The language
is the `lang` query parameter (for example `it` or `pt-BR`), else the first language of
`Accept-Language` that the host translates, else English. The host translates Italian,
German, Spanish, French, Indonesian, Korean, Brazilian Portuguese and Simplified
Chinese.

- Each decision keeps `code` and `message` and gains `localized_message`, found by
  `code`. The view gains `language`.
- Each capability keeps `title` and `description` and gains `language`,
  `localized_title` and `localized_description`.

The `localized_*` fields are absent for English, for a language the host does not
translate, and for a refusal that a rule of the feature wrote itself (it has no code).
A page shows the localized field when it is there and the English one otherwise. The
note for the model and the words a sender reads in the chat do not use these fields:
the model reads English, and the sender reads the reply language of the connection.

### Where it posts

The `channels` list (capability `talkback.channels`) is a table of **Place the bot may post**: a
name, an ID and one choice that maps to `approved`. **When any allowed person asks** is
`approved: true`, and **Only when a verified person asks** is `approved: false`. The table
shows only while the permission **Post to other channels** is on; otherwise the page says so and
links to the switch. At most 10 places are kept. Listening and posting stay two settings,
but the page shows them together. **Add a place** offers the channels of the listening list that
are not a place yet, and **Other: type an ID**. Each channel of the listening list says whether the
bot may post there, with **Let the bot post here too** to make it a place set to **Only when a
verified person asks**. Under each place a line says whether scheduled runs can post there: they
can only when the place is set to **When any allowed person asks**, because nobody is there to
verify at run time. A place the bot does not listen in is allowed, and the page says the bot will
only post there. **Send my reminders and notices to**
(`notify_chat`) is a choice among the people and channels the page already knows (the allowed
people, the people and chats of the sender log, the places above), with a saved ID that the page
does not know shown as it is and **Another ID...** for a new one. It saves the ID unchanged.

### Where reminders and add-on messages go

The result of an automation does **not** go to this chat (a one-off timer is the exception below). It goes where the automation says:
to the Inbox, or to the chat or channel that you chose for it (see
[Where a trigger reports]({{% relref "/features/chats-and-agents/chats-agents#where-a-trigger-reports" %}})).
This chat gets your reminders, the one-off timers that you set from a chat ("remind me in 10
minutes") and gave no other place, the messages of add-ons, the notice that a connection was
switched off and the approvals that wait for you.

**Send my reminders and notices to** (`notify_chat`) has its own **Notifications**
section on the connection page, always in view. The page of an add-on that writes to you
links to it (`?binding=<id>&notify=1` on the page of the connection's add-on) and puts the
focus on the setting.

When you set no chat, the host does not guess in the dark. It takes a chat for a message
to you only when there is exactly one, and never stores it:

- If any sender is paired, only paired chats count. A pairing is the one proof that a sender
  is you, and a code is only accepted in a private chat. One pairing with a known private
  chat gives that chat. Several pairings, or a pairing whose chat the host does not know yet
  (it learns it from the next direct message), give nothing, and the allowlist is not used.
- With no pairing, a chat is taken only when the allowlist has exactly one entry and that
  person wrote to the bot directly. With two or more entries nothing says which one is you
  (a colleague may be the only one who wrote), so nothing is sent and the page asks you to
  choose. A group, a channel, an `@username` and a person who never wrote directly are never
  taken. Nothing proves that the one allowed person is you, so pair your chat or choose it to
  be sure. When a pairing ends, the same rule applies: a one-entry allowlist still resolves,
  a longer one does not.

Reminders and approvals that wait for you (which can hold private text) use only a chat you set or a paired
chat, never a chat that was only allowed. With none or several, messages are refused and the refusal says to open the connection and
set the chat, or to pair. The add-on page says which chat is in use ("Using your chat X;
change it in the connection"). `GET /api/chats/connectors/<id>/notify` returns `notify_chat`,
`using_chat` with `using_source` (`set`, `paired` or `allowed`) and `choices`, the chats the
host knows (paired, allowed, places the bot may post). A person who wrote to the bot but is
not allowed is never offered, and the page preselects only a paired chat, or an allowed one
when it is the only choice. `PUT` on
the same route with `{"chat": "<one of the choices>"}` sets `notify_chat`. It is a route of
your own session, like the rest of the connector routes; an add-on has no route to it, and
any other ID is set by updating the connection.

### Preview before saving

`POST /api/chats/connectors/<id>/access/preview` answers like the access view for a form
that is not saved. The body has the fields that the check reads, with the names of the
update call: `agent_id`, `accept_any`, `allow`, `caps` and `grants`. A field that is
absent keeps the saved value; an empty list clears it. `sender` limits the answer to one
kind of sender: `listed`, `paired`, `channel_member` (or `anyone`), `channel_acts`, or `role:<id>`;
an unknown value is a 400. Use the id `new` with a `kind` for a connection that is not
saved yet. The reply has the shape of the access view, with `preview: true` and no recent
decisions.

```json
{"caps": ["memory.write", "triggers.propose"], "sender": "listed"}
```

The preview writes nothing and records no decision. It does not take a token and the
reply never has one. It uses the same sign-in, Connectors feature and routing as the
other connector routes, and the connection of another user is a 404.

### On the connection page

The page of a messaging connection (the Telegram and Slack add-ons) uses these calls in two places.

- **Status** sits at the top of the form: Token, Agent and Who may use it, with a state (OK, needs attention, off, after you save, not working), one sentence and at most one button, and a count of the things to fix. Only the rows that need attention show at first; "Show all" opens the rest. A row that works only once the form is saved says so and offers "Keep these changes", which is the Save button. What each kind of sender may do is in the table, not here.
- **Check it** closes the page. **Try it** has three choices: who (a person, someone in a channel, anyone, or a
  role), where (a direct message or a channel) and what they ask for (a permission of the table). It does not
  call the host again: it reads the answer of the preview for the form as it is, picks the kind of sender
  (`paired`, `listed`, `channel_acts`, `anyone` or `role:<id>`) and writes one sentence from the `message`, `fix`
  and `then_check` of the decision, for example "Refused. Ada Example is a listed person, writing in a direct
  message." followed by the sentence of the host and its button. When the tools of an add-on differ from the
  permission, the answer is **Only some** and names the tools that run and those that do not. Nothing is sent to the platform and nothing
  is saved. **Recent refusals** lists what was refused since the server started, from the sender log (a
  sender who is not listed, or a message that did not name the bot) and the access log (a permission that was
  refused), one line each with the person, the chat, the action and the reason. Both logs are kept in memory,
  so they are empty after a restart, and the page says so. The rows of add-on writes that wait for a person
  (waiting, confirmed, cancelled, expired, with who asked and who answered) and the latest tool calls stay in
  the same section.
- **Who can do what** is the table described above. The page calls the preview with the values of the form as they are now, 400 ms after the last change, so it shows what a save will do, and it says so while the form has unsaved changes. A new connection is previewed under the id `new` with its kind. A blocked cell shows the sentence of the host for the first blocker and one button.

The button follows `fix.kind`: `open_connection` jumps to that setting on the page, `open_agent` opens the agent in a new tab (so the form stays as it is), `open_server_setting` opens Settings for an administrator and says "Ask an administrator" for anyone else, `pair_sender` jumps to the pairing button, and `add_person` jumps to the allowed people. Check it stays below the table.
