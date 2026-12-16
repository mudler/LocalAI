+++
url = "/features/chats-sub-agents/"
disableToc = false
title = "Sub-agents in chats"
description = "Let the model hand a self-contained task to a sub-agent and read what it did."
weight = 14
devbuild = "feature"
+++

Let the model hand a self-contained task to a sub-agent, wait for the answer or carry on, and read what the sub-agent did. A sub-agent has fewer tools than its parent when the parent says so, and the number that run at once is limited, as the sections below say.

## Sub-agents

The model can start a sub-agent for a self-contained task. By default it waits
for the answer. With `wait` set to false it carries on, and the result arrives
later as a message in the conversation and as a `sub_agent_done` event.

- A sub-agent is its own conversation, linked to its parent. It appears in the
  list with `kind` set to `subagent` and a `parent_id`.
- A sub-agent gets the parent's tools, or a subset the parent names. It cannot
  start sub-agents of its own.
- A sub-agent of a [messaging chat]({{% relref "/features/chat-apps" %}}) works for
  the same sender. The sender's permissions also apply to the tools of a saved
  agent run as a sub-agent, and to the loops and waits of a sub-agent. A saved
  agent started there is a [handover](#handover-from-a-messaging-app). For these
  checks the sub-agent holds what the sender held when it started and still
  holds, at each turn. When no sender is known, for example after a restart or
  on another frontend, these checks allow nothing that needs a permission.
- A chat runs at most four sub-agents in the background at once. The count
  comes from the shared store, so it holds when turns of the same chat run on
  different frontends of a cluster.
- Stopping a chat, or a turn that fails, stops its running sub-agents, also
  when they run on another frontend and when the parent has no turn left. A
  [handover](#handover-from-a-messaging-app) is the exception. A [background
  saved agent of a web chat](#background-saved-agents-of-a-web-chat) stops when
  you stop its chat, but not when a turn of the chat fails.
- A `sub_agent_started` event (with the run's id and title) and a
  `sub_agent_done` event mark the run in the parent's event stream.
- A sub-agent of a chat whose agent works in [one
  folder]({{%relref "/features/chats-and-agents/chats-agents#folders-of-an-agent" %}})
  works inside the chat's folders, never in more of your files and never
  with more rights than the chat.
- A sub-agent cannot run commands when its parent cannot (see [Running
  commands]({{% relref "/features/chats-and-agents/chats-commands#running-commands" %}})). A task that asks to run something ("execute
  the script", "run make_deck.py") is then refused at once with "the sub-agent
  has no way to run commands either", and no sub-agent starts.
- A task with the same words as an earlier sub-agent of the chat is refused
  while no file of the chat was created or changed since that run: it would
  answer the same. The check reads the store, so it holds on every frontend of
  a cluster.

```bash
curl .../api/chats/3f1c.../agents                      # runs, their state, the limit
curl .../api/chats/3f1c.../agents/9ab2.../messages     # one run's transcript
curl -X POST .../api/chats/3f1c.../agents/9ab2.../stop # stop one run
```


With authentication on, add `-H "Authorization: Bearer $API_KEY"` to each request.

### Jobs and stall waits of sub-agents

- **Waiting for a quiet sub-agent.** `wait_for` takes the id of a background
  sub-agent in `job`, with `until` `exit` (the default) or `stall` and `idle`
  from 60 to 3600 seconds (default 600). Progress is a new row in the
  sub-agent's transcript, read from the store, so the wait pins no node and
  works from any frontend. One long tool call counts as quiet until it ends.
  The wake-up gives the last row, or the state and the last answer of a
  sub-agent that finished; that wake-up is the report of the end, so the
  parent does not also get the "Sub-agent finished" message. `match` is refused. The loops list and its API
  name the source `agent` with the id of the sub-agent.
- **Jobs of a sub-agent.** A sub-agent has the `job` tool exactly when it has
  `bash`, under the same rules: a host job only when commands on this machine
  run with no card (mode `on`), a Sandbox job always, and the act policy of an
  unattended parent applies. The limits are the usual ones: 4 jobs per chat, 8
  per user (the jobs of sub-agents count), 32 per node. The job belongs to the
  sub-agent's chat. A job on this machine runs in the parent's scratch folder,
  where the sub-agent's `bash` runs; a Sandbox job runs in a sandbox of the
  sub-agent's own chat.
- **Jobs end with the sub-agent** (reason `agent_ended`): when its run reaches
  the parent, when the parent or you stop it, and when the sub-agent's chat or
  its parent is deleted. A sub-agent that ends its turn without a `wait_for`
  on its job ends the job; the tool description says so.
- **Job waits.** A sub-agent may arm `wait_for` on its own jobs (not on a
  script). The wait keeps the sub-agent running, so it counts against the
  limit of background sub-agents and the loop limits, and its wake-up is a turn
  of the sub-agent, not of the parent. The parent can wait for the sub-agent,
  not for its job.
- **The parent's view.** `job list` of the parent also shows the jobs of its
  sub-agents, marked `(sub-agent <id>)`. The parent can `read` and `kill` them,
  not write input.

### Saved agents as sub-agents

A chat can also start one of your [saved
agents]({{%relref "/features/chats-and-agents/chats-agents#saved-agents" %}}) as a sub-agent. This
is off for every chat until you switch **Saved agents** on in the chat's
**Tools** menu. The chat then has two more things:

- `list_agents` lists your saved agents: `id`, `name`, `description` and
  `model`, at most 100, and for an agent that works in a folder the folder's
  name (`folder`) and its mode (`folder_mode`, `read` or `write`). It lists only
  your own agents. In a chat whose agent has a folder it lists only the agents
  that can start there (see [Folders of an agent]({{%relref "/features/chats-and-agents/chats-agents#folders-of-an-agent" %}})).
- `spawn_agent` takes an `agent` argument, the id or the name (ignoring case) of
  one of them. The sub-agent runs with the agent's instructions, its model (or
  the chat's model when the agent names none) and only what the agent grants,
  the same as a chat started with that agent. `tools` cannot be given together
  with `agent`. The run is listed with the other sub-agents, with the agent's
  name in its title.

The sub-agent cannot start sub-agents of its own and never gets `list_agents`.
Each call checks again that the chat has the switch on, that an administrator
left `chats_saved_agents` on, and that you have the `agents` feature, as the
agents API does. When one of them fails, or the agent does not exist or is
another user's, the call fails with a message that says why and no sub-agent
starts. Without the `agents` feature the switch is shown greyed out with the
reason.

```bash
curl -s -X PUT localhost:8080/api/chats/$ID/builtins -H 'Content-Type: application/json' -d '{"off":[],"on":["saved_agents"]}'
```

`on` lists the opt-in groups that are on and replaces the earlier list; omit it
to keep them. An opt-in group in `off` is ignored. The group in `GET
/api/chats/{id}/tools` has `opt_in: true`, and `usable` and `reason` say whether
it can serve the chat now.

### Background saved agents of a web chat

In a web chat, `spawn_agent` with `agent` and `wait` set to false keeps the
sub-agent as a stored job, which the server runs and which survives a restart.
With `wait` true nothing changes. The call answers as before, and you can use
`wait_for`, `wait_agents` and the stop call of the run as before. An incognito
chat never makes a job: its sub-agent runs in the memory of the server.

- **Rights.** The worker has the rights and tools of any background saved agent
  of the chat, plus `ask_person`. It has no rights of a messaging connection, and
  nothing of the job is posted to one. A worker cannot hand work over.
- **Limit.** The jobs count in the four background sub-agents of the chat, also
  while they wait for you. The same task is refused while its job has not
  started.
- **Result.** When the worker is done, the chat gets the message
  "[Sub-agent finished: <title>]" with the worker's last answer, and the
  `sub_agent_done` event. When a `wait_for` of the chat watches the worker, the
  wait wakes the chat with the result and no second message follows. A job that
  fails, is stopped or expires raises only the event.
- **Delivery.** The server claims the message, sends it and then marks it. A
  server that stops between the send and the mark looks for the message in the
  chat before it sends it again, so the result arrives once. It can arrive twice
  only if the message was removed from the chat or from the waiting messages in
  the meantime. When the send keeps failing for ten minutes, the result goes to
  your Inbox instead, with a link to the chat.
- **Questions and changes.** A question of `ask_person`, and a change that a
  write tool of an add-on holds, add an item to your Inbox that links to the
  chat. Answer and decide there, in the [sub-agents
  list](#answer-and-approve-in-the-web-ui), or confirm or cancel a change on the
  Add-ons page; the worker then gets the outcome and goes on. A question that
  nobody answers in 24 hours ends the job as expired.
- **Restarts.** As for a handover, the worker goes on after a restart, at most
  three times.
- **Stopping.** Stopping the chat or deleting it stops its jobs. The job also
  stops when the saved agent or the agent of the chat is deleted, or when the
  chat of the worker is deleted.
- A `handover` event (with the id of the sub-agent and the name of the agent)
  marks each other change of a job: it asked something, it was answered or it
  goes on. A handover from a messaging app raises it too.

### Answer and approve in the web UI

The **Sub-agents** list of a chat shows what a job waits for, for the jobs of a
web chat and of a [handover](#handover-from-a-messaging-app). A job that waits
shows "Waiting for you", counts on the chip, and offers **Stop**.

- A question has an answer box. The answer is the worker's next message.
- A change has **Approve** and **Deny**. You decide as the owner of the chat, so
  no paired account and no "This is me" mark is needed. This also covers a change
  that a messaging chat cannot decide. The list shows at most eight facts of a
  change, each cut short, so each change says that it is a summary and links to
  the Add-ons page, which shows all of it. When the add-on names the connection
  that the change runs on, the list shows it. Approve runs the
  change once, as a confirmation on the Add-ons page does, and needs the same
  rights.

Approving works only from your own browser session. A server with API keys or
accounts refuses a call with a key, so no tool and no model can approve. The
text of a question or a change comes from the agent or the add-on, and the page
shows it as plain text. The [API]({{% relref "/features/chats-and-agents/chats-api#answer-and-approve-a-sub-agent" %}})
gives the same two calls.

### Handover from a messaging app

In a [messaging chat]({{% relref "/features/chat-apps" %}}), `spawn_agent` with
`agent` hands the work to that saved agent as a stored job. The call returns at
once, whatever `wait` says, with a four-character code such as `#K7QF`. The
saved agent works in a sub-agent chat of its own.

**Who may start one.** Only you, and only in a direct chat: a group or a shared
thread keeps the earlier words of other members in the context of the model, so
it never starts a handover. Where it is refused, the description of
`spawn_agent` says so, and so does the refusal: saved agents can be started
only from a direct chat with an account that you marked "This is me" in the
connection settings. If a bot of yours could start saved agents in a group or
from an account that is not marked before this release, it cannot now: mark
your own account and write to the bot in a direct chat. A job also ends, as
stopped, when the mark or the pairing of the account that started it ends.
Every message that the turn carries must come
from a paired account that you marked as your own ("this is me") in the
settings of the connection. This includes a message that waited for the turn or
joined it while it ran. It also includes the earlier messages of a thread that
the first turn of a new chat reads: one line from another person, or one whose
author cannot be told, is enough. The bot's own answers do not count. When one
is from another person, or from no sender at all (a loop, a wait, the report of
a sub-agent, a turn that runs again or was edited, or you typing in the web UI),
`spawn_agent` refuses a call that names `agent`. A turn that starts that way
does not offer the argument. The chat also needs **Saved agents** switched on,
as above. A plain sub-agent, without `agent`, does not change.

**The limit.** One conversation (the chat and thread in the messaging app) has
at most four unfinished handovers. A fifth is refused until one ends.

**Stopping.** Stopping the chat, or a turn of it that fails, does not stop a
handover. Stop it with the stop call of its sub-agent run, also when no turn of
it runs. Deleting the chat that started it stops it too. `wait_agents` reports a
handover without waiting for it, and `wait_for` refuses one.

**How the server runs it.** The server gives the saved agent the task as the first
message of its sub-agent chat, once, also when two frontends run. It ends the
handover when the worker's turn ends: done with the worker's last answer,
failed when the turn fails, stopped when the turn is stopped. A server that
restarts while the worker works goes on from where the worker stopped: the
worker gets a message that says so, at most three times. After a fourth
interruption the handover fails. The server forgets an ended handover 30 days
after it ended, once every notice about it is sent.

**What the worker may do.** It holds its own rights, never the ones of the chat
that started it. Each turn, the server takes what the person who started the
handover may do on the connection now, and keeps no more than what that person
could do when they started it. The server takes these rights again every few seconds while the worker
runs, so a turn of many hours keeps its tools and a permission taken away
ends them at once. This holds when the turn runs on the server itself. A turn
on a chat worker keeps the rights it started with, for two hours at most. Adding one, or a later message from a
person with more rights in the same chat, adds nothing. A worker cannot hand
work over, and the messages the server gives it have no sender, so they never
count as yours.

**When it stops by itself.** The server stops a handover, with a reason, when
the connection is switched off or deleted, when the agent of the bot or the
saved agent that works is deleted, when the person who started it is no longer
let in by the connection, or when the chat that started it or the chat of the
worker is deleted.

A worker asks for nothing on screen: a command that needs your yes is not
offered to it, as for every sub-agent. An incognito chat never makes a stored
job.

**How the result reaches you.** When a handover ends, the server writes one
message to the conversation that started it, in the same chat and thread, in
your language: "Researcher finished (#K7QF):" and the worker's last answer, or
that it failed or was stopped, with the reason. The message goes through the
normal send path of the connection, so its limit of 20 messages a minute and
its queue hold. The parent chat gets a note that shows the same sentence in the
web UI; the note starts no turn. The next turn of the bot is told which
handovers of the conversation are unfinished or ended in the last 24 hours, with
up to 600 characters of each result, so it can answer "what happened?".

What the worker wrote is untrusted text. The server cuts it to 4000 characters,
breaks the forms that notify a whole channel (`@everyone`, `@here`), and breaks
a line that is a whole answer to a proposal ("yes", "confirm 7K2Q") or such an
answer with a code inside a line, so a worker cannot make a person confirm
something by quoting the words that the server acts on. The sentence of the
server comes first and stays in your language; the worker's text only follows
it.

The server sends each message at least once. A pass claims it, sends it, and
marks it sent when the platform took it. A server that stops with the message
still queued loses nothing: another pass sends it after the claim, 10 minutes
old, has no mark. The one case that posts a message twice is a stop between the
platform's reply and the mark. When the message cannot be sent (the connection
is off or the platform refuses it), the server adds an item to your Inbox with
the same sentence and a link to the chat, and does not try again.

**Files of a handover.** When the connection sends files, a worker can send
files with its result. The files it writes, edits or moves with its file tools
go with the result, and the worker has `attach_file` for a file that a command
made. At most 5 files go with one result, and the list is kept in the job, so it
survives a restart. The server sends them after the result message, in a
message of their own, with the access of the chat that started the job as it is
at that moment, and it checks each path again: a file outside the folders of that
chat, a file that is gone, and a file the connection cannot send (too large, or a
script or program type) is not sent. A file that is too large or of a type that is
not sent is named in one plain message. The server keeps the paths only, not the
file contents. A connection with **Send the files the agent makes** off sends no
file of a job.

**Questions to you.** A worker can ask you with `ask_person` when it cannot go on
without an answer. The call returns at once; the server sends the question to
the conversation in your language ("Researcher asks (#M4PX): ...", cut to 1000
characters, with the same breaking of mentions and answer words as a result) and
the worker ends its turn. The handover then waits for an answer and starts no
turn. Each question has its own four-character code, which no other open
question or unfinished handover of the connection has. A worker may have 5
open questions at once. When no question is open any more, the worker gets all
the answers in one message and goes on. A handover that waits still counts
toward the limit of four. A question that nobody answers in 24 hours ends the
handover as expired, with the sentence "Researcher stopped waiting (#K7QF): no
answer in 24 hours." Everything a waiting handover needs is in the store, so a
restart or another frontend loses nothing. A call on a handover that is over
adds nothing, and an answer to a question that is closed is refused. You answer in the chat, with a reply to the question or a message that starts with its code
([Answering a question of a worker]({{% relref "/features/chat-apps/actions#answering-a-question-of-a-worker" %}})). Only the
worker of a handover has `ask_person`; a plain chat and the bot do not.

**Changes that wait for you.** When a worker calls a write tool of an add-on and
the connection asks first, the write is held. The server sends one message to
the conversation, in your language: "Researcher wants to (#K7QF): Open an issue
(acme/widgets)", one line `- key: value` for each fact that the add-on lists
(at most 8 lines, each cut short, with the same breaking of mentions and answer
words as a result), and the buttons Approve and Deny. A platform without buttons
gets the line `Reply "approve CODE" or "deny CODE".` instead. The change has its
own four-character code. The worker is told that the change waits and ends its
turn; the handover then waits and starts no turn. A change that is held for another
reason (the tool always asks, the connection does not let a chat confirm, or no
paired account is marked as yours) is not asked in the chat: the message says
"Researcher waits (#K7QF): Open an issue. Confirm or cancel it in the web UI, on
the Add-ons page." When the server cuts or leaves out a fact, the message ends
with "Full change in the web UI.". When you confirm or cancel the change there, or
it expires, the worker gets the outcome, with the name of the change, as its next
message and goes on. When the server cannot tell whether the change ran, it says
the outcome is not known and tells the worker not to repeat it. That is also the
outcome of a change that the add-on still shows as running two minutes after its
time ran out. A change that you
decide before the message goes out is not posted. A handover that ends
withdraws its changes that still wait. A job has at most 5 open requests,
questions and changes together; a change over that limit is withdrawn and the
worker is told it was not made. You can approve or deny such a change in the
chat; see [Changes that a worker waits for]({{% relref "/features/chat-apps/actions#changes-that-a-worker-waits-for" %}}).
A held change usually waits only a few minutes, as long as the add-on keeps it
(about 5 minutes by default), so an answer that comes later changes nothing.

**The bot's `handover_jobs` tool.** The bot of a messaging chat can list, answer
and stop the handovers of its conversation with one tool, `handover_jobs`, with
`action` set to `list`, `answer` or `stop`. The chat has the tool only for a turn
of yours in a direct chat (the same rule as for starting a saved agent), and only
while the conversation has a handover that is not over or ended in the last 24
hours. A sub-agent, a worker and an incognito chat never have it. The server
checks the rule again at each call and fails closed, and it touches only the
handovers of the same chat, thread and connection: a new chat on the same
conversation after `/new` still sees them, another thread or connection does not.

- `list` gives the code, the state and the agent name of each handover, and the
  open questions with their codes. The text of a question is the worker's, so it
  is flattened to one line, cut to 300 characters, broken where it would pass for
  a notice or an answer of the server, and put between `<<<` and `>>>` as data.
- `answer` takes `code` (the code of a question, or of a handover for its oldest
  open question) and `text`, cut to 2000 characters. It writes the answer and
  records your account as the one that answered; the worker gets it as for an
  answer you write in the chat. The bot should pass on only what you said. A code
  of an approval is refused with "Only the person can approve, with the buttons or
  by writing approve CODE or deny CODE."; the approval stays open.
- `stop` takes the code of a handover or of one of its questions and ends it.
  The server writes the usual "was stopped" message; the tool sends none. On a
  handover that is over it says so and changes nothing.

State mode: single-runner (advisory lock); tools on any process only write the
job. The frontend that leads runs the passes over the jobs and starts the
worker's turn on a chat worker when there is one. Only one thing lives in the
memory of that frontend: since when the start of a worker's turn or the send of
a result to a web chat fails, and when it last warned about a job. The handover
fails when starts have failed for ten minutes; a new leader counts again.
Without a chat worker the turn runs on the frontend.

**Upgrade all frontends together.** Do not run frontends of two releases side by
side while jobs are open: a leader of an older release stops every job of a web
chat, and finishes a job of a messaging chat that asks you something as done. A
downgrade does the same to the jobs that are open, so it ends the open jobs of
web chats. Finish or stop them first.

### Past chats

The group **Past chats** (`history`) lets the model recall what you said in earlier chats. It is off until you switch it on in the chat's Tools menu, like Saved agents. It has two read-only tools:

- `search_chats` (`query`, `scope`, `limit`, `since`) finds messages in your earlier chats with the same search as the [web UI]({{% relref "/features/chats-and-agents/chats-api#search-your-chats" %}}). `scope` is `this_chat` (this conversation, including parts that compaction took out of the model's context), `this_agent` (chats with the same saved agent) or `all`. It returns at most 10 hits; each has `chat_id`, title, date, message number (`seq`), who wrote it and a snippet of at most 300 characters.
- `read_chat` (`chat_id`, `from_seq`, `limit`) reads the user and assistant messages of one chat that a search found, from a message number. It returns at most 20 messages and about 6 KiB, and says which message number to ask for next when more follow.

The model is told to use them only to recall what you said, to say plainly when it finds nothing, and never to quote other people's messages back. Every result is wrapped as untrusted text, because an old message can contain anything: a line in it never changes a switch, a grant or a file.

What the tools never reach:

- Another user's chats. The search applies your account in the query itself.
- Private chats (a chat with the notes of memory switched off), the runs of sub-agents, and every chat that no person started: triggers, jobs, pages and messaging apps. A messaging chat holds the words of other senders, so no chat of a messaging app is returned.
- Deleted chats: a chat leaves the search index in the same step that deletes it, and text that regenerate or edit removed leaves it too.

Who has the tools:

- A chat of yours, when you switch **Past chats** on.
- A saved agent, only when you grant it **Read your earlier chats** (`history.read`), which is off by default. Saving the agent with the grant turns the group on for its chats. An agent that works in a folder may search only its own chats (`this_agent`), never `all`, and `read_chat` refuses chats of other agents.
- Never a run that starts by itself (trigger, job), a chat that a messaging app started, or a sub-agent, whatever its parent has.

Each call writes one log line with the tool, the user, the chat, the scope, a hash of the query, the number of hits and the chat IDs returned. It never holds a query or a message.
