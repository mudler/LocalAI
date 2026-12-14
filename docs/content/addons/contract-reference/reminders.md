+++
title = "Reminders"
description = "Reminders that LocalAI sends for the timed things an add-on reports, with no model."
weight = 65
+++

An add-on can name the people to remind of the time of a thing, such as the due
date of a note. LocalAI then words and sends the reminders itself. No agent and
no model take part, and the add-on gets no way to write a message. This needs
`featureLevel: 30`. This page is part of the
[Add-on contract reference]({{% relref "/addons/contract-reference" %}}).

## Manifest fields

An entry of `capabilities.events` with `recipients` is a **reminder source**:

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

| Field | Rules |
|---|---|
| `recipients` | A dot path to a list of user IDs in the payload. The host reminds at most 16 people of one thing. Only on a `created` or `updated` event that has an `anchor`, and only for an add-on that declares `capabilities.resources`, because the host checks access to a resource. |
| `detail` | Optional. A dot path to a second line of the reminder, at most 140 characters. Needs `recipients`. |
| `overdue` | Optional. `true` says that the thing stays due after its time has passed. Needs `recipients`. |

The other fields are those of [every event]({{% relref "/addons/contract-reference/host-operations#events" %}}).
A `{a.dot.path}` placeholder in `link` also needs `featureLevel: 30`.

## Report a thing

Report each change with `events.emit` from a tool call on the resource that
holds the thing. For a reminder source the request and the answer have one more
field each:

| Field | Meaning |
|---|---|
| `state` (request) | `true` says that the payload is the current state of the thing, not a change: it updates the reminder records and starts no automation, watch or delivery. Use it to report again what exists, for example after the add-on starts to support reminders. It is refused with `bad_request` for an add-on with no reminder source. |
| `reminders` (answer) | Absent when there is nothing to report. `skipped`: the reminder was not stored now, report the thing again later. `full`: the limit of stored things is reached, do not retry. |

In Go, `Emitter.Report` of `pkg/addons/sdk/events` sends `state` and returns the
answer.

## What the host keeps

One record for each thing, under the add-on, the
resource and the ID of the thing. The resource is the one of the live call that
made the report. An argument cannot name it, so report a thing from a call on
its own resource. The answer is `skipped` for a call with no resource, which
includes an action tool, and for an incognito call with zero retention.

- A report of a reminder source adds or replaces the record. The host keeps at
  most 16 recipients, and 140 characters each of the title and the detail.
- A report with no time at `anchor.time` removes the record.
- Every `deleted` event of an add-on that has a reminder source removes the
  record of that ID in the resource of the call, in an incognito call too.
- The add-on ID, a colon and the ID of the thing take at most 255 bytes. The ID
  has no control characters. Otherwise the call is refused with `bad_request`.
- The limits are 5000 things for each resource and 20000 for each add-on. Past
  them a new thing gets `full`; changes of known things are still taken.

A new time of a thing makes its reminders wrong, so the host takes back their
notices. A thing that repeats is different: when its time has passed and the
report gives a later one, the notice stays in the inbox. The buttons of the
reminder for the earlier time then answer that it is no longer there.

A thing is removed 48 hours after its last occurrence ends, or 400 days after
for a thing with `overdue`. The host does this every 10 minutes.

## Who gets a reminder

`recipients` is only a request. A person gets a reminder of a thing only when
all of these are true at the time of the send:

- the person saved reminders for the resource,
- the person allowed notifications for this add-on: the inbox, or a connection
  of theirs,
- the person may use the add-on (the account is active and keeps the add-on),
- the person can read the resource,
- the thing names the person in `recipients`.

A connection also needs the connectors feature of the account, must be on and
must have a chat for notifications. For an add-on that declares
`delegation.notifyPurposes`, a connection gets reminders only when it carries
the purpose `reminders`, and the daily list only with the purpose `summaries`.
A connection with no purpose carries both.

A person who loses access gets no more titles or details, and the host takes
back the notices where the access to the add-on or the resource is gone. While
the add-on is disabled the host sends nothing and keeps the records. The host
removes the records of a deleted resource, of an add-on that no longer declares
a reminder source, of an uninstalled add-on, and a person's choices with their
account. A deleted resource or a dropped reminder source is seen within 30
seconds where a person has a setting or got a reminder, and within 10 minutes
where there are only things.

### Accounts with local-owner ownership

With sign-in on and local-owner ownership, every call of an add-on carries the
one local owner, so an add-on can name no account in `recipients`. The host
ignores `recipients` there: every account that saved reminders for a resource
gets every thing of it, when the account may use the add-on and allows
notifications. All these accounts are owners of every resource.

## When a reminder is sent

The person chooses what to get for each resource. The host looks for due
reminders every 30 seconds.

| Reminder | When | Where |
|---|---|---|
| At the time (`atTime`) | At the time of the thing. For an all-day thing, at 08:00 of its day. | Inbox and connections |
| Ahead (`leadMinutes`) | That many minutes before. For an all-day thing, at 08:00 of the day before, whatever the number. | Inbox and connections |
| Daily list (`summary`) | At `summaryAt`, when the day has things or open overdue ones. A single reminder due at that same minute for a listed thing is not repeated on a connection that gets the list. | Inbox and connections |
| Overdue | At 08:00 of the next day, for a thing with `overdue` and no `following` that the person was reminded of. The notice in the inbox changes. | Inbox only |
| In 1 hour | One hour after the person asks for it. | Inbox and connections |
| Late | After the host was down, when the thing has not begun. The reminder says that it is late. | Inbox and connections |
| Missed | After the host was down, when the thing has begun. A missed reminder ahead is dropped when `atTime` is also on. | Inbox only |

- For Late and Missed, a timed thing has begun at its time. An all-day thing
  counts as begun only when its day has ended, so a reminder sent late during
  that day is Late and also goes to connections.
- Clock times are in the zone of the thing. Without one, the host takes the zone
  of the most recently changed thing of the resource, then the zone the person
  saved; an all-day thing takes the saved zone.
- A time that had passed when the thing was reported, or when the person saved,
  is not sent.
- A thing with `anchor.following` is reminded at each occurrence.
- More than 5 reminders of one person and resource at once become one notice and
  one message, with no buttons.
- The host marks a reminder before it sends it. A message that then fails is not
  sent again.
- A send to a connection has 15 seconds. After that it counts as failed, and the
  host goes on. While a connection still has not returned from such a send, the
  host sends it nothing else.
- When the host cannot read what a person allowed, it sends nothing and tries
  again at the next look.
- A reminder uses the current name of the resource. A later change of the daily
  list in the inbox reads the name again; a new name alone does not rewrite it.

Reminders use the language the person saved.

## Answers in a chat

A message about one thing has two buttons, **In 1 hour**
and **Got it**. On a connection with no buttons, the reply `1h` in the same chat
within 2 hours of that message does what the first one does. A reminder that the
chat did not get as such a message takes no reply. The host answers
with no model, in the language the person saved, and repeats no title. **In 1
hour** answers that the reminder is no longer there when the thing is gone, the
person lost the add-on, or this chat no longer gets its reminders. A message
that lists several things has no buttons.

## Limits

- 16 recipients, and 140 characters each of the title and the detail, for one
  thing.
- 5000 things for each resource and 20000 for each add-on.
- An add-on keeps at most 20 notifications in the inbox of one person, and the
  older ones go first. Reminders of all its resources share these 20 with
  [`inbox.post`]({{% relref "/addons/contract-reference/host-operations#notify-the-person-feature-level-26" %}}).
- A list in a notice or message has at most 20 lines.
- 5 test messages an hour for each person.

## Consent

An add-on with a reminder source gets the inbox,
connection and purpose choices of the delegation routes
(`PUT /api/addons/{id}/delegation`) with no delegated operation: `asks` is then
empty, and `model`, agents, `toolCalls` and `conversations` are refused. The
choice gives the add-on no way to write a message itself, so `connector.notify`
stays refused. The apps list marks such an add-on with `reminders: true`.

The person makes this choice in **Your setup** of the add-on.

### Consent for reminders only

A choice saved while the add-on asks for no
operation that uses it is consent to reminders, which the host words itself. For
connections these operations are `connector.notify` and `connector.actions`; for
the inbox, `inbox.post` and `connector.notify`. A later version of the add-on
that asks for one of them does not get the earlier choice: the operations ignore
it, and `delegation.get` does not show it. Reminders still use it, and the
person's own `GET` of the delegation still lists it. It becomes consent for the
operations only when the person saves the choice again while the add-on asks for
them.

The read of the delegation then has `inboxRemindersOnly: true`,
`connectionsRemindersOnly: true` or both, and **Your setup** says that a save
allows more than reminders. Until then, the summary of what the
add-on can do and **What it may do** show the choice as one for reminders, not as
allowed to the add-on. No Undo restores a choice for reminders only.

## Routes for each person

They act on the caller's own setting for one
resource. No field names a person. The caller must see the resource (any role),
and the add-on must have a reminder source: anything else is `404`. A person can
always turn off a setting they already have (`{"dismissed": true}`, or a save
with `atTime` and `summary` off and no lead), also when the add-on is stopped or
the resource list does not hold the resource. All of them
need the `addons` feature. A change and a test also need the person's own
browser session (`X-LocalAI-Confirm` set to the add-on ID); otherwise the answer
is `403` with the type `not_human_surface`.

| Route | Does |
|---|---|
| `GET /api/addons/{id}/reminders/{resource}` | `{saved, dismissed, atTime, leadMinutes, summary, summaryAt, inbox, connections: [{kind, name}]}`. With no saved setting: at the time on, no lead, summary off at `08:00`. `inbox` and `connections` say where a reminder arrives now. |
| `PUT /api/addons/{id}/reminders/{resource}` | Saves `{atTime, leadMinutes, summary, summaryAt, zone, language}`: `leadMinutes` 0 to 10080, `summaryAt` as `HH:MM` (`08:00` when empty), `zone` an IANA time zone (required). Or `{"dismissed": true}` alone: reminders off, and the notices about the resource leave the inbox. |
| `POST /api/addons/{id}/reminders/{resource}/test` | Sends a message with no title or detail of a thing and answers `{inbox, connections}`, where `connections` is a count. `409` with no saved setting, `429` with `Retry-After` after 5 tests in an hour. |

The add-on owner sends the test message and keeps the count, so a restart of the
owner starts the hour again. A frontend forwards the request. It answers `503`
when no process can send. With sign-in on and local-owner mode, the test goes to
the signed-in account: a request with no account of its own (the server API key)
gets `503`.

## From the add-on page

An add-on page uses these routes through the SDK. Each method is bound to the
add-on that calls it, and the host adds the language of the web app and the
confirmation header. The add-on gives no path and no header.

| Method | Does |
|---|---|
| `sdk.reminders.settings(resourceId)` | Reads the setting (the `GET` answer). |
| `sdk.reminders.saveSettings(resourceId, {atTime, leadMinutes, summary, summaryAt, zone})` | Saves it. |
| `sdk.reminders.dismiss(resourceId)` | Turns reminders off and records that the person does not want to be asked again. |
| `sdk.reminders.test(resourceId)` | Sends a test message and resolves to `{inbox, connections}`. |

Call the three that change something only when the person uses a control of the
page. Where reminders arrive is not set here: open **Your setup** with
`sdk.delegation.openSetup()`. `sdk.reminders.list()` and `skip()` are about
[the reminders of watches]({{% relref "/features/chats-and-agents/chats-watches" %}}),
not these.

## Several frontends

A single runner on the add-on owner sends the reminders, and the records are
shared in the account database. Any frontend takes a report or a change of a
setting. Without accounts the records are in `addon-reminders.json` in the data
folder. A deployment has one add-on owner; several `combined` processes on one
account database are not supported.
