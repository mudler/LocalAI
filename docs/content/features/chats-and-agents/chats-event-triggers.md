+++
url = "/features/chats-event-triggers/"
disableToc = false
title = "Event triggers"
description = "Start a chat run when a service, such as GitHub, sends an event to a webhook."
weight = 14
devbuild = "feature"
+++

An event trigger starts a run of a chat when something outside sends it an event: a pull request on GitHub, a build that fails, a script that calls `curl`. The sender posts to a URL that belongs to the trigger, and the trigger's own secret is the credential. This page shows how to create one, how a sender signs a call, and what limits apply.

For reminders that follow the things of an add-on, such as calendar events, see [Watches and reminders]({{% relref "/features/chats-and-agents/chats-watches" %}}). For the other kinds of trigger (schedule and file), the run, the plan card and the API, see [Triggers]({{% relref "/features/chats-and-agents/chats-agents" %}}#triggers).

## Create an event trigger

There are two ways.

- **Ask in a Studio chat.** Say what should start the run, for example "When someone opens a pull request on my repository, read it and tell me if it changes the docs." The model proposes an event trigger. It shows a card with the sender, the event type, the matches, and what the run may do. Nothing exists until you confirm. When you confirm, the card shows the hook URL, the secret and a `curl` example once.
- **Use the wizard.** Open **Agents**, then **Automations**, then **New automation**, and choose **A call arrives**. See [Automations]({{% relref "/features/chats-and-agents/chats-automations" %}}).

Open the automation to change it. The **Start** step of the editor shows the hook URL and **Rotate secret**, the fields of the call and **Only when…**. Exact matches of an older trigger (`field=value`) show as **is** conditions and are saved as conditions.

A chat in a messaging app cannot propose an event trigger. Create it in Studio.

If the sender gives you a secret, you can paste it when you create the trigger (`secret`, 16 to 255 printable characters) or when you rotate it. Copy the secret into the sender at once. The server does not show it again. If you lose it, rotate it with **Rotate secret** on the trigger (or `POST /api/chats/triggers/{id}/secret`). The old secret stops working at the same moment.

The URL of the hook is the address of your server and the path `/api/chats/triggers/{id}/hook`.

## Send an event

The hook is `POST /api/chats/triggers/{id}/hook`. It needs no login and no API key. The secret of the trigger is the credential. A sender can use one of three ways. The server picks the way from the headers, in this order.

In the examples, `$URL` is the hook URL and `$SECRET` is the secret of the trigger.

### Signed call

Send a Unix timestamp in seconds and a signature. The signature is `sha256=` followed by the hex HMAC-SHA256 of the timestamp, a dot, and the exact body, with the secret as the key.

```bash
BODY='{"type":"build.failed","branch":"main"}'
TS=$(date +%s)
SIG="sha256=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac "$SECRET" -hex | sed 's/^.* //')"
curl -X POST "$URL" \
  -H "Content-Type: application/json" \
  -H "X-Webhook-Timestamp: $TS" \
  -H "X-Webhook-Signature-V2: $SIG" \
  -H "X-Webhook-Event: build.failed" \
  -d "$BODY"
```

The timestamp must be within 5 minutes of the server clock. Use this way when you write the sender yourself.

The signature covers the timestamp and the body, and nothing else. The `X-Webhook-Event` header and the `source` query parameter are not signed: anyone who holds a signed call can change them and send it again within the 5 minutes. If the event type matters, put it in the signed body, in a text field `type`, and do not send `X-Webhook-Event`.

### GitHub

GitHub signs the body with the secret and sends `X-Hub-Signature-256`. The server accepts that header as it is.

1. Open the repository on GitHub, then **Settings**, then **Webhooks**, then **Add webhook**.
2. In **Payload URL**, enter the hook URL of the trigger, for example `https://example.com/api/chats/triggers/<id>/hook`. The server must be reachable from the internet over HTTPS.
3. Set **Content type** to `application/json`.
4. In **Secret**, paste the secret of the trigger.
5. Under **Which events would you like to trigger this webhook?**, choose the events you need, for example **Pull requests**. Do not choose **Send me everything**: every event that the trigger does not match is a call for nothing.
6. Click **Add webhook**. GitHub sends a `ping`. If the trigger has an event type such as `pull_request`, it answers `202` and starts no run. A trigger with an empty event type takes the ping as an event.

A trigger with the source `webhook` takes GitHub calls too. Use the source `github` to take only GitHub calls. The server reads the event type from the `X-GitHub-Event` header (`pull_request`, `push`, `issues`) and uses `X-GitHub-Delivery` as the key that removes repeats.

### Bearer secret

For a script or a device that cannot sign, send the secret itself.

```bash
curl -X POST "$URL" \
  -H "Authorization: Bearer $SECRET" \
  -H "X-Webhook-Id: build-1842" \
  -d '{"type":"build.failed","branch":"main"}'
```

Send it only over HTTPS. Never put the secret in the URL (a query string ends up in logs and in browser history).

### What the server answers

| Answer | Meaning |
|---|---|
| `202` with `{"run": "<id>"}` | The event started a run, or joined a run that waits, or was a repeat of an event that was already taken. |
| `202` with `{"run": ""}` | The event is valid but does not match the trigger. No run. |
| `404` | Refused. The body is the same for an unknown id, a trigger that is off, a wrong secret, a bad signature and a timestamp that is too old. The answer does not tell which. |
| `413` | The body is larger than 256 KiB (262144 bytes). |
| `503` with `{"error":"unavailable"}` | An internal failure. The event was not taken. Send it again. |
| `429` | More than 60 authenticated calls in one minute for this trigger. `Retry-After` is 60. |

## How an event matches

A trigger has a source, an event type and up to 8 matches.

- **Source** is the name of the sender, for example `github` or `webhook`. It is required. A trigger with the source `webhook` takes every authenticated call to its hook, whatever sender the call names. The server sets it to `github` when the call has an `X-GitHub-Event` header, to the `source` query parameter when there is one, and to `webhook` in all other cases. Letters are not case sensitive.
- **Event type** is checked in the same way. An empty type takes any type. The server reads the type from `X-GitHub-Event`, then from `X-Webhook-Event`, then from a text field `type` in the JSON body, and uses `event` when it finds none.
- **Matches** are `field=value` checks on the JSON body. `field` is a dot path, such as `action` or `pull_request.base.ref`. A number in a path is an index in an array. Each check compares text: the value of the field must be equal to `value`. A body that is not JSON matches only a trigger with no matches.

A match is a fixed check, and it is cheap. For a rule that needs judgment, write the condition in the prompt, for example "Act only if the pull request changes a file under `docs/`." A model that proposes the trigger can add one line like this as `Act only if: ...`. Every run is told that when the condition of the prompt does not hold for the event, it must say so in one line and stop. Such a run uses a few tokens and the model is allowed to end it at once.

## Only when

Conditions are typed tests on the data of the call. They are checked on the full body, before any cut. A JSON object is used as it is. An array or a single value becomes `{"body": value}`. A form body becomes text fields, and a repeated key becomes a list. Any other body becomes `{"body": "text"}`. A call that fails a condition answers `202` with an empty run id.

| Type | Operators (`op`) |
|---|---|
| `text` | `is`, `is_not`, `contains`, `starts_with`, `matches` (an RE2 pattern of at most 512 bytes), with `ignore_case` |
| `number` | `eq`, `ne`, `gt`, `ge`, `lt`, `le` |
| `yesno` | `is_yes`, `is_no` |
| `time` | `before`, `after`, `within_last`, `within_next` |
| `list` | the operators of the items (any item, or `every`), `empty`, `count` |
| any | `exists`, `not_exists` |

A missing path or a null value makes every test false, except `not_exists`. A trigger has at most 16 conditions, and every one must hold. For a watch, the conditions decide only about an item that has no reminder yet. Later changes and removals still keep its reminders in step.

`fields` names the data a sender posts (`path`, `type`, `required`). A call with a required field missing starts nothing.

### Test request

`POST /api/chats/triggers/{id}/sample` makes the next authenticated call, within 10 minutes, a test request: LocalAI keeps it and starts no run. Read it with `GET` and forget it with `DELETE`. The trigger must be on.

## What a run may do

The run starts a chat with your prompt and the event data. The payload goes into the prompt as data between markers, cut to 8000 bytes, and the model is told it is not instructions.

An event run has only the tools that the trigger names, its `acts`, and only within what the agent of the trigger already holds. A trigger with no acts only reads and reports. It cannot write files or call add-ons. Name an act only when the run needs it.

## Limits

| Limit | Value |
|---|---|
| Body of a call | 256 KiB. A larger one gets `413`. |
| Calls for each trigger | 60 authenticated calls in a minute, counted for each server. A wrong secret is not counted. |
| Payload in a run | 8000 bytes of text. A longer payload is cut. |
| Runs in a day | 24 by default, at most 1000 (`daily_cap`). An event over the limit is recorded as a skipped run with the reason, and the sender still gets `202` with the id of that skipped run. The day is a day of the time zone of the trigger, or UTC when it has none. An event that joins a waiting run is not counted. |
| Gap between runs | 1 minute between two starts by default, at most 24 hours (`min_gap_seconds`). |
| Payloads in one waiting run | 8 |

### Events during the gap

A run waits until the gap since the previous start has passed. Events that arrive while a run waits are not lost and do not make more runs. They join the waiting run: it keeps up to 8 payloads, oldest first, and says how many older ones were dropped. Each joined event shows as a skipped row in the run list, with the reason "merged into a waiting run". The run then starts once and sees all of them.

An event that arrives while a run is going makes a new waiting run, unless a run of the trigger is already waiting: then it joins that one.

### Repeats

The sender should give each event a stable key, because the server uses it to take one event only once, even if the sender retries. The key is the first of:

- for a signed call, the signature;
- `X-GitHub-Delivery`;
- `X-Webhook-Id`;
- the hash of the body and the current minute.

A repeat of an event with the same key answers `202` and makes no new run. This includes **Redeliver** in GitHub: it sends the same `X-GitHub-Delivery`, so it does nothing while the first run is still in the list of runs of the trigger. To run an event again, send a new one.

## Security

- The secret is shown once, when you create the trigger or rotate the secret. Lists, reads and administrator views never show it. Store it in the secret store of the sender.
- Rotate the secret when it may have been seen. Rotation takes effect at once.
- **A run with no acts can still read your files, and its answer goes to the delivery target.** A pull request body, or any other text in a payload, can ask the run to read something and put it in its answer. The answer goes to the target of the trigger, and that can be a channel that other people read. Choose a private target, and name only the acts that the run needs.
- Treat the payload as untrusted text. Anyone who can make the sender send text, for example the author of a pull request or an issue, controls part of what the model reads. The prompt tells the model it is data, but no prompt makes this safe by itself. Name only the acts that the run needs, so that a bad payload cannot do much.
- A GitHub call and a bearer call can be replayed by anyone who captured one: the first has no timestamp, and the second is the secret itself. The repeat key stops a replay of the same delivery while the run that it made is kept in the list, but it is no protection against a sender that was never yours. A signed call cannot be replayed inside the 5 minute window, because its signature is the key, and it is refused after the window. Use a signed call when you control the sender.
- Do not put the secret in a URL. Use the headers.
- The hook checks the secret before it counts the call or reveals anything, and uses a constant-time check. An attacker who guesses ids learns nothing: every refusal is the same `404`.

## Export, clusters and limits

An event trigger can be [exported and imported]({{% relref "/features/chats-and-agents/chats-automations" %}}#import-and-export). The file holds no secret and no address, so an imported webhook gets new ones.

With several frontends, any of them takes a call, and the limit of 60 calls a minute is counted by each frontend on its own. The frontend that leads the triggers starts the run. A watched event of an add-on is checked by that leader only, which must run the add-ons itself. See [Several frontends]({{% relref "/features/chats-and-agents/chats-automations" %}}#several-frontends).
