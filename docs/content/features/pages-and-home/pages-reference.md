+++
url = "/features/pages-reference/"
disableToc = false
title = "Pages reference"
description = "The bridge, files, links, sandbox rules and routes of a page."
weight = 12
+++

Write a page yourself: the `window.localai` bridge, files next to the page, links, runs that a page starts, the sandbox rules and the routes that the UI uses. If you ask the assistant to write pages, [Pages]({{% relref "/features/pages-and-home/pages" %}}) is enough.

## The bridge

Inside the frame, `window.localai` has these calls. Each returns a promise. A
path is relative to the page's own folder.

| Call | Result |
|---|---|
| `localai.files.read(path)` | `{path, content, version, size}`. Text files only (UTF-8), at most 1 MiB. A failed call rejects with an error that has `status` (`404` for a missing file, `413`, `415`). |
| `localai.files.write(path, content, {base})` | `{path, version, size, conflict_of}`. Creates missing folders. Without `base` the file is replaced. With `base` (the `version` you read), a file that changed since is kept and your content goes to a conflict copy, named in `conflict_of`. |
| `localai.files.list(dir)` | `[{path, kind, size, version}]`. `dir` is optional; the default is the page's folder. |
| `localai.chat.send(text)` | `{sent: true, chat_id}` or `{sent: false}`. See below. |
| `localai.call(kind, id, request, {stream, signal})` | Calls a model, agent or chat the page declared in `page.json`. See [Use models and agents](#use-models-and-agents). |
| `localai.chat.completions(request, opts)` | `localai.call('model', request.model, request, opts)`. |
| `localai.agents.send(id, text, opts)` | Sends a message to a declared agent. Resolves to `{text, tools}`. |
| `localai.agents.on(id, event, fn)` | Hears `text`, `tool`, `done` or `error` of the calls made with `agents.send`. Returns a function that removes the listener. |
| `localai.ai.available(kind, id)` | `true` when the page declared that grant and the person allowed AI for this page. It does not check that the viewer may use the model or agent, so a call can still fail. Without arguments: any grant. |
| `localai.on('files.changed', fn)` | Calls `fn({paths})` when files of the page's folder change. `paths` are relative to the folder. When LocalAI cannot tell what changed (for example after the window was in the background), `fn` gets `{paths: [], resync: true}`: read again what you show. Returns a function that removes the listener. |
| `localai.on('visibility', fn)` | Calls `fn({visible})` when the page goes out of sight (the tab is hidden, or its tile on Home scrolled away) and when it comes back. Pause timers and animations while `visible` is `false`. |
| `localai.on('theme', fn)` | Calls `fn({theme})` (`'dark'` or `'light'`) when the person switches the LocalAI theme. The page is not reloaded: `data-theme` and `color-scheme` on `<html>` change by themselves, so CSS that reads them needs no code. |
| `localai.on('mode', fn)` | Calls `fn({mode, size})` when a tile changes size without a reload: a tile in a slot that opens as a card, and back. `localai.page` and the `data-mode` and `data-size` attributes of `<html>` change first. |
| `localai.page.resize(height)` | Asks for a height in pixels. Only the page area of Home uses it (see [the page area]({{% relref "/features/pages-and-home/pages-on-home#a-page-in-the-page-area-of-home" %}})); elsewhere it resolves to `{height: null}`. Without `height`, the bridge measures the document (the box of `<html>`). Resolves to `{height}`, the height after the limits. |
| `localai.page` | `{name, title, mode, size}` of the page. `mode` is `page` in the full view and in the dock, `widget` in a tile, and `area` in the page area of Home; `size` is the tile's size (`compact`, `small`, `medium`, `large`), empty in the full view, the dock and the page area. The page cannot set them. |

Example: a counter that keeps its value in `count.json`.

```html
<!doctype html>
<button id="b">Count</button>
<script>
  let count = 0
  const b = document.getElementById('b')
  const show = () => { b.textContent = 'Count: ' + count }
  localai.files.read('count.json')
    .then(f => { count = JSON.parse(f.content).count })
    .catch(() => {})   // no file yet
    .finally(show)
  b.onclick = () => {
    count++
    show()
    localai.files.write('count.json', JSON.stringify({ count }))
  }
  localai.on('files.changed', ev => {
    if (ev.paths.includes('count.json')) {
      localai.files.read('count.json').then(f => { count = JSON.parse(f.content).count; show() })
    }
  })
</script>
```

Your own writes also come back as `files.changed`. Compare the `version` you
got from `write` with the one `read` gives to skip them.

### chat.send

`chat.send(text)` never starts the assistant by itself. LocalAI shows the
message above the page with a choice of chat: the page's own chat (created on
first use, titled `Page: <title>`) or one of your recent chats. Nothing is sent
until you choose **Send**. The message is then added to the chat as your
message, starting with `From the page "<title>" (pages/<name>):`, so you can
see it in the chat before the assistant answers. **Dismiss** resolves the
promise with `{sent: false}`.

The page's own chat is marked as started by a page. Like a chat that a trigger
starts, it gets no tool that acts at once and cannot create triggers, because
its first message was written by a page and not by you.

Tool calls through the bridge are not available.

## Use models and agents

A page can call a model or an agent, and a page that someone shared with you
can use them too. The page still has no key and no network: LocalAI makes each
call and checks it first. A page that declares nothing cannot call anything.

Declare what the page uses in `page.json`:

```json
{
  "title": "Notes helper",
  "grants": [
    { "kind": "model", "id": "qwen3" },
    { "kind": "agent", "id": "research", "mode": "author",
      "limits": { "rate_per_minute": 20, "daily_tokens": 50000 } }
  ]
}
```

| Field | Meaning |
|---|---|
| `kind` | `model`, `agent` or `chat`. `id` names the model or agent; a `chat` grant has no `id`. |
| `mode` | `viewer` (the default): the call runs on the account of the person who opens the page, with their own model list, quota and permissions. `author`: the call runs on the account of the page's author, for signed-in people only, within `limits`. |
| `limits` | Author mode only. `rate_per_minute` and `daily_tokens` are counted for each person who uses the page. |

Author access is the author's own decision. The assistant can write the
declaration, but it only counts after the author publishes it in **AI access**
on the page (or confirms the card that the assistant shows). The author can
revoke it at any time; the next call fails. Anyone who is signed in and can
open the page can call a published model or agent directly, within the limits.
An agent published this way is one shared agent: everyone who uses the page
talks to the same agent and shares its context, and the author can read what
they write to it.

The agents and the chat that a page calls are normal chats, with tools. An
`agent` grant runs that agent with exactly the tools and skills it is
configured with, the same as when you open a chat with it. A `chat` grant runs
with the tools, MCP servers and skills that a chat of the person normally has.
The tools act with the access of the account the call runs as: in viewer mode
that is the person who opens the page, in author mode it is the author. Tools
that ask for a confirmation in a chat still ask, in that chat. The agent's own
model and instructions apply; an agent without a model of its own answers
`unavailable`. A `chat` call shows the message to the person first, as
`chat.send` does, and sends it only after they press **Send**.

Before a page with grants runs, LocalAI shows a card with each grant, whose
account it runs on, the author's limits and, for an agent or a chat, that it
runs with its tools and skills. **Allow** starts the page with AI
on. **Open without AI** starts it with every call refused (`no_access`). The
choice is kept for this version of the page. When the code of the page changes
(its hash), the person is asked again and the author's grants must be published
again.

```js
if (localai.ai.available('model', 'qwen3')) {
  const stream = localai.chat.completions(
    { model: 'qwen3', messages: [{ role: 'user', content: 'Hello' }] },
    { stream: true },
  )
  for await (const chunk of stream) out.textContent += chunk.choices[0].delta?.content ?? ''
}
const answer = await localai.agents.send('research', 'Find three sources')   // {text, tools}
```

With `localai.call`, the `request` of a model is an OpenAI chat completion
request, and the `request` of an agent or a chat is `{message: '...'}`, at most
4,000 characters: `localai.call('chat', null, {message: 'Plan my day'})`.

A call resolves to the answer. With `{stream: true}` it returns an async
iterable of the chunks (OpenAI chat completion chunks for a model;
`{type: 'text', text}` for an agent), and its
`result` property is the promise of the whole answer. `{signal}` takes an
`AbortSignal` that stops the call.

A call that fails rejects with an `Error` whose `code` is one of:

| Code | Meaning |
|---|---|
| `not_declared` | The page did not declare this grant in `page.json`. |
| `no_access` | The person did not allow AI for this page, is not signed in (author mode), or may not use that model or agent. |
| `not_published` | An author grant that the author has not published, or has revoked. |
| `rate_limited` | The grant's calls a minute are used. |
| `budget_exceeded` | The grant's tokens for today are used. |
| `aborted` | The page aborted the call. |
| `page_changed` | The page changed after it was allowed. Reload it to be asked again. |
| `unavailable` | The model, agent or server could not answer. |
| `invalid_request` | The call or its `request` is not valid: an unknown kind, no message, a message or image that is not allowed. |

Show the person a plain message for `no_access`: they chose not to use AI, and
the page should still work as far as it can.

AI works in the page you open, not in a tile on Home, a slot or the dock.

## Files next to the page

A page can name the files of its own folder with relative URLs, as a web page
does. Before the page runs, LocalAI reads them with your rights and puts them
into the page; while it runs, `fetch` and `XMLHttpRequest` read the folder.

| In the page | What happens |
|---|---|
| `fetch('data.json')`, `fetch('./data/x.json?v=2')` | Reads the file with `files.read`. The answer is a real `Response`: `200` with the text and a `content-type` from the extension, or `404` for a missing file (also `413` and `415`). `GET` and `HEAD` only. |
| `XMLHttpRequest` | The same, asynchronous only, `responseType` `''`, `text`, `json`, `arraybuffer` or `blob`. |
| `<script src="app.js">` | The script goes into the page at the same place. With `defer` or `async`, it goes to the end of the body. |
| `<link rel="stylesheet" href="style.css">` | Goes in as a `<style>`, with its relative `@import` and `url()`. |
| `<script type="module" src="main.js">`, `import './lib/x.js'`, `import('./x.js')` | The modules of the folder load from `blob:` URLs behind an import map. Cycles work. Only string specifiers that start with `./` or `../`. |
| `<img src="logo.png">`, `<source>`, `<video poster>`, CSS `url()` | Images (png, jpg, gif, webp, avif, bmp, ico, svg) go in as `data:` URLs. |

What does not work:

- The network: an `http:`, `https:` or `//host` URL. `fetch` rejects with
  `TypeError: network is off in pages; put the data in a file next to the page`;
  a script, style sheet or image with such a URL stays blocked by the policy.
- Files outside the page's folder: `../`, an absolute path, `%2e%2e/`, a
  backslash. They are never read.
- Packages (`import 'react'`), fonts from files, audio and video files, and
  binary files through `fetch` (the bridge reads UTF-8 text only).
- Writes through `fetch`: save with `localai.files.write`.

The files that go into the page are at most 4 MiB in all, and the images at
most 2 MiB. A script, style sheet or module that does not load (missing,
outside the folder, too large) shows a short notice at the bottom of the page
and a message in the browser console; an image that does not load gives only
the console message. When one of the files that went in changes, the page
reloads, as it does when `index.html` changes. Data read with `fetch` does
not reload the page: listen to `files.changed`.

## Links

A page cannot open a window or leave its frame. A click on a link to an
`http` or `https` address (also with Ctrl, Cmd or the middle button, or the
Enter key) and `window.open(url)` ask LocalAI instead: a bar above the page
shows the site, the whole address and **Open** and **Cancel**. **Open** opens
the address in a new tab with `noopener` and `noreferrer`; **Cancel** does
nothing. When the host is in punycode (letters of other alphabets, such as
`xn--pple-43d.com`), the bar also says how it reads (`аpple.com`), since it
may imitate another site.

- A link to `#id` scrolls the page to that element.
- A link to a file of the page (`other.html`) opens nothing; the console says
  why.
- `javascript:`, `data:`, `file:`, `blob:` and `//host` links and addresses
  with a user name or password are refused, with a message in the console.
- The bar shows one link: a new one replaces it. A page asks at most 5
  links at once, then one every 3 seconds.

`window.open` returns `null` in a page.

## A page that starts a run

A page cannot call the assistant on its own, but it can write files, and a
[file trigger]({{% relref "/features/chats-and-agents/chats-agents" %}}#triggers) can watch a folder of the
page. Each file the page writes there starts a run, which answers by writing a
file the page reads back.

1. The assistant makes the folder `pages/ask/requests/` (a trigger needs a
   folder that exists) and proposes a trigger:
   `{"when": {"file_arrives_in": "/pages/ask/requests"}, "prompt": "Read the request file named in this message, do what it asks, and write the answer to pages/ask/answers.json.", "writes": "pages/ask/answers.json"}`.
   You confirm it on its card.
2. The page writes a request:
   `localai.files.write('requests/' + Date.now() + '.json', JSON.stringify({text}))`.
3. The page listens for the answer:
   `localai.on('files.changed', (ev) => { if (ev.paths.includes('answers.json')) show() })`.

Every request is one run, so it costs tokens. A page cannot start runs in a
loop: a file waits until it has not changed for 30 seconds, a file that changes
again after a run began waits for the trigger's minimum gap (one minute by
default), the run's own writes start nothing, and the trigger has a daily limit
(24 runs by default). The bridge also limits writes (below).

## The sandbox

- The frame is `<iframe sandbox="allow-scripts">` without `allow-same-origin`.
  The page has an opaque origin: it cannot read LocalAI's cookies, storage or
  DOM, cannot navigate the LocalAI window, open pop-ups or submit forms.
- The page is loaded with this content security policy in front of its own
  markup:

  ```
  default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline';
  img-src data:; font-src data:; connect-src 'none'; frame-src 'none';
  form-action 'none'; base-uri 'none'; object-src 'none'
  ```

  The network is blocked for `fetch`, `XMLHttpRequest`, WebSocket, external
  scripts, styles, fonts and images, and nested frames. Images work as
  `data:` URLs. Links open only after you confirm them (see [Links](#links)).
  A page with ES modules of its folder also has `blob:` in
  `script-src`: its modules load from `blob:` URLs that the frame makes
  itself, which reach no network. `fetch` and `XMLHttpRequest` of the page
  are replaced by the bridge reads of [Files next to the
  page](#files-next-to-the-page).
- A page can still navigate its own frame to another address. LocalAI sees
  the second load, closes the bridge and shows "The page tried to open another
  address" with **Reload**. The request of that navigation has left the
  browser by then, so do not run a page you do not trust with data you would
  not share.
- The bridge is a `MessageChannel` that LocalAI hands to the frame when it
  loads. Every call is checked by the server with your rights: a path that
  leaves the page's folder (`..`, an absolute path, a backslash, a control
  character) is refused. The workspace has no symbolic links, so a link cannot
  lead out of the folder either.
- A page runs as you: what it writes is saved as your change, and shows in the
  file history as "Page <name>: save <file>". Undo works as for any other
  change.

## API

The UI uses these routes. They need the `chats` and `pages` features (the dock routes need only `chats`).

| Route | Use |
|---|---|
| `GET /api/chats/pages` | List your pages, each with its `widget` block when it has one. |
| `GET /api/chats/pages/{name}` | A page with its `index.html` as `html`. |
| `GET /api/chats/pages/{name}/files?dir=` | `files.list` |
| `GET /api/chats/pages/{name}/file?path=` | `files.read`. With `encoding=base64` the file must be an image (by extension) and `content` is its bytes in base64, with `media_type`. The UI uses it to put images into the page; the bridge reads text only. |
| `PUT /api/chats/pages/{name}/file` | `files.write`, body `{path, content, base}` |
| `POST /api/chats/pages/{name}/chat` | `chat.send` after you chose Send, body `{text, chat_id, model}` |
| `POST /api/chats/pages/{name}/ai` | `ai.call`: every AI call of the page, a viewer-mode model too, body `{kind, id, request}`; answers `text/event-stream`. See [Calls to models and agents](#calls-to-models-and-agents). |
| `POST /api/chats/pages/{name}/errors` | An error that the script of your own page threw, body `{message, stack, file, line, column, count}`. The UI sends it; the assistant reads the errors with `page_errors`. `200` with `recorded` (false for browser noise), `429` when reported too fast. There is no route to read them back and none for shared pages. |
| `GET /api/chats/{id}/dock` | The dock of a chat: `{open, tabs: [{page, folder}], active, width}`, or `null`. The chat's detail (`GET /api/chats/{id}`) carries it as `dock`. |
| `PUT /api/chats/{id}/dock` | Replace the dock of a chat: at most 6 tabs, each page once (`folder` is the `folder_id` of a shared page, absent for your own), `active` the index of the tab in front, `width` 0 (the default) or 320 to 4096. A dock with no tab clears it. `400` out of bounds, `409` for a sub-agent run. The chat's event stream sends `dock` when it changes. |
| `GET /api/chats/page-starters` | The starter pages. |
| `POST /api/chats/page-starters/{id}/copy` | Copy a starter into `pages/`. |
| `PUT /api/chats/pages/{name}/consent` | Allow a version of your own page that others can edit (`others_can_edit`), body `{hash, once}`. `409` when the page changed since you read it. A visit (`once`) answers with a `token`. `embed` is refused with `400`: such a page never runs on Home, in a slot or in the dock by itself. A page that nobody else can edit needs no consent and answers `404`. Own browser session only (see below). |
| `DELETE /api/chats/pages/{name}/consent` | Stop allowing it. Own browser session only. |
| `GET /api/chats/pages/{name}/shares` | Who the page is shared with: `{name, enabled, hash, allowedCount, grants: [{userId, displayName, role, consent}]}`. `role` is `view`, `use` or `edit`. `userId` is an account ID, or `@everyone` (with an empty `displayName`). `consent` is `none`, `allowed` or `changed` for a named account, and absent for `@everyone`. `hash` is the current version, and `allowedCount` is how many named accounts allowed it. `enabled` is `false` when an administrator turned off the pages that people share; you can still list and take back. |
| `PUT /api/chats/pages/{name}/shares` | Share the page or change a role, body `{principal, role}`. `principal` is an account ID from the picker, or `@everyone`. `edit` for `@everyone` answers `400`. A lower role or a removed grant drops the consent of that account. Safe to repeat. The answer is the list of grants. |
| `DELETE /api/chats/pages/{name}/shares/{principal}` | Stop sharing with an account or with everyone. It works while sharing is off. Safe to repeat. |
| `GET /api/chats/pages/{name}/grants` | What the page asks to use and what you published: `{hash, declared: [{kind, id, mode, limits}], published: [{kind, id, limits, confirmed_at, stale}]}`. `declared` is the `grants` block of `page.json` (see [Models and agents](#models-and-agents)). `stale` is set on a grant you confirmed for an earlier version of the page: it does not work until you publish it again. Own browser session only. |
| `PUT /api/chats/pages/{name}/grants/published` | Publish a model or an agent for the page, as you, body `{kind, id, limits, hash}`. The page must declare it with `"mode": "author"` (`409` otherwise). `limits` default to the page's own; `rate_per_minute` is 1 to 600 and `daily_tokens` 1 to 10000000, for each viewer. A `hash` that is not the current version answers `409` and publishes nothing. Same effect as confirming a `page_grant` card. Own browser session only. Safe to repeat. |
| `DELETE /api/chats/pages/{name}/grants/published/{kind}/{id}` | Take it back. It holds from the next call of the page. Safe to repeat. Only a model or an agent is ever published. Own browser session only. |
| `GET /api/chats/pages/shares/search?q=` | The user picker: 3 to 64 characters of a display name, at most 20 results, each `{id, displayName}` and nothing else. 20 searches at once, then one every 2 seconds (`429 rate_limited`). |
| `GET /api/chats/shared-folders` | Your shared folders, with your `mode` and how many `pages` each has. `folder_id` of a shared page is the `id` of its folder. |
| `GET /api/chats/shared-pages` | The pages of your shared folders: `folder`, `folder_id`, `author_id`, `author_name`, `writable`, `hash`, `code_files`, `widget`, `consent` (`none`, `allowed`, `changed`), and `enabled`. |
| `GET /api/chats/shared-pages/{folder_id}/{name}` | A shared page with `html`, `lines` and `consent` (`state`, and for the version you allowed `allowed_at`, `size`, `meta_size`, `lines`, and `embed` when you allowed it on Home, in the slots and in the dock). |
| `PUT /api/chats/shared-pages/{folder_id}/{name}/consent` | Allow a version, body `{hash, once, embed}`. `409` when the page changed since you read it. A visit (`once`) answers with a `token`. `embed` also allows it on Home, in the slots and in the dock (a lasting consent, so not with `once`: `400`); a lasting consent to the same version keeps `embed`. |
| `DELETE /api/chats/shared-pages/{folder_id}/{name}/consent` | Stop allowing it. |
| `POST /api/chats/shared-pages/{folder_id}/{name}/ai` | `ai.call` of a shared page. See [Calls to models and agents](#calls-to-models-and-agents). |
| `GET .../files`, `GET` and `PUT .../file`, `POST .../chat` | The bridge of a shared page, as above. Each call sends `X-LocalAI-Page-Hash` (the version that runs) and, for a visit, `X-LocalAI-Page-Visit`. Without a consent: `403 page_not_allowed`. A read of a file of code by a frame of an older version: `409`. |

With shared pages off, every shared-pages route but the list and the revoke
answers `403 shared_pages_off`.

### Models and agents

A page can ask to call a model or a saved agent. It lists what it needs in the `grants` block of `page.json`:

```json
{
  "title": "Summary helper",
  "grants": [
    {"kind": "model", "id": "qwen3-8b"},
    {"kind": "agent", "id": "research", "mode": "author",
     "limits": {"rate_per_minute": 20, "daily_tokens": 50000}},
    {"kind": "chat"}
  ]
}
```

- `kind` is `model`, `agent` or `chat`. `id` names the model or the saved agent and is left out for `chat`. A page has at most 16 grants, one for each model or agent.
- `mode` is `viewer` (the default) or `author`. In `viewer` mode the call runs as the person who views the page, with their own session, model list, quota and permissions. In `author` mode it runs as the author of the page, for signed-in viewers only, inside `limits`: each viewer has their own rate and their own daily token count. `limits` belong to `author` mode (`chat` has no author mode). Without limits an author grant gets 20 calls a minute and 50000 tokens a day.
- A page without `grants` cannot call anything. The block is a request and grants nothing by itself.
- A grant in `author` mode works only after the author **publishes** it for the version of the page that runs: in the settings of the page, or by confirming a `page_grant` card that the assistant proposed. The assistant can only propose it, never confirm it. Any change to the code of the page, its `page.json` included, needs a new confirmation, and the viewers are asked again too. The author can take the grant back at any time; it stops at the next call.
- An agent that the author publishes is one shared agent: all viewers talk to the same agent with the same context.

`PUT /api/chats/pages/{name}/grants/published` and the `page_grant` card have the same effect.

### Calls to models and agents

The page stays offline: the UI makes the call for it with `POST .../ai`. A call
that `page.json` does not declare is refused.

Who the call runs as:

- **Viewer mode.** The call runs as the person who views the page, with their
  model allowlist, quota and features. An `agent` grant names one of the
  viewer's own agents.
- **Author mode.** On your own page the call runs as you. On a page that a
  person shared with you, the call runs as that person (the author), for
  signed-in viewers only. The grant in `page.json` is only a request: it works
  after the author publishes it for the current version of the page. A change
  to the page's code needs a new publish, and the author can revoke a publish;
  the next call is refused. A page of a folder that an administrator shared has
  no author, so its author-mode grants never run.
- **Limits.** Each viewer of an author-mode grant has a rate per minute and a
  token budget per day (UTC), and at most 2 calls at once on one page. The
  limits are those the author published, not those in `page.json`. A missing
  or zero limit is 20 calls a minute and 50,000 tokens a day. A call reserves
  its share of the day when it starts (at most 100,000 tokens, never more than
  is left), may use no more, and gives back what it did not use. The tokens are
  counted from the answer as it streams; an aborted call is charged at least
  an estimate of its prompt. Only the daily budget is stored, in the auth
  database, so the frontends of a cluster share it. The rate limit and the
  calls at once are counted on each frontend (per instance).
- **One shared conversation.** An author's `agent` grant is one chat in the
  author's account that every viewer shares. The author can read it, and the
  agent remembers what earlier viewers wrote. One turn of it runs at most 2
  minutes (5 minutes for a call that runs as the viewer). The calls of the
  viewers take turns in the order they came: a viewer has at most one call
  running or waiting, and a call that waits more than a minute answers
  `unavailable`. A `chat` grant runs as the viewer only: a `chat` grant in
  `author` mode is refused.
- **Tools and skills.** The chats that the page SDK uses are normal chats of
  the account the call runs as, and they appear in its chat list titled
  `Page: <title>`. An `agent` grant runs the agent with the tools and skills
  it is configured with, nothing more and nothing less. A `chat` grant has what
  a chat of the viewer normally has. The tools act with the access of that
  account: in viewer mode the page's code can make the viewer's tools act for
  the viewer, which is why the viewer must allow the version of the page
  first. Changes that a chat proposes and tools that ask for a confirmation
  still wait for the person in that chat; the page cannot confirm them. A
  page's chat keeps what is said in it, so in incognito the `agent` and `chat`
  kinds answer `no_access`.

The body is `{kind, id, request}`. Each call sends `X-LocalAI-Page-Hash`, the
hash of the page as `GET /api/chats/pages/{name}` or the shared pages list gives
it, and for a visit allowed once `X-LocalAI-Page-Visit`. A shared page and an
own page that others can edit also need your consent to that version.

- `model`: `request` is an OpenAI chat completion request. Only the messages
  and the sampling fields are kept (`messages`, `temperature`, `top_p`,
  `top_k`, `max_tokens`, `max_completion_tokens`, `stop`, `seed`,
  `presence_penalty`, `frequency_penalty`, `response_format`,
  `reasoning_effort`). A message keeps `role` (`system`, `user` or
  `assistant`), `content` and `name`; `tool` messages and tool calls are
  dropped, and so are `tools`, `tool_choice`, `metadata` and every other field.
  The server sets `model` to the grant's model and always streams. An image
  must be a `data:image/` URL. In author mode, `max_tokens` is at most the
  call's reservation less an estimate of the prompt. The answer is a stream of
  OpenAI chat completion chunks that ends with `data: [DONE]`.
- `agent` and `chat`: `request` is `{"message": "..."}`, at most 4,000
  characters. With `chat` in viewer mode, `model` can choose the model of a new
  chat; otherwise the chat takes the model of the viewer's most recent chat. An
  `agent` runs on its own model; an agent without one answers `unavailable`.
  The message goes to a chat of the page (one for each page, kind and agent).
  The answer is a stream of `{"type":"text","text":"..."}` lines and a
  `{"type":"tool","name":"..."}` line for each tool the turn starts, then
  `{"type":"done"}` and `data: [DONE]`. One call at a time runs in such a chat on a frontend; the others wait
  as described above.

A refusal before the stream answers with JSON
`{"error":{"code":"...","message":"..."}}`. A failure during the stream is a
`data:` line with the same object. The codes:

| Status and code | When |
|---|---|
| `403 not_declared` | `page.json` does not declare this `kind` and `id`. |
| `403 no_access` | No pages feature, no consent to this version, no such page, or the account the call runs as may not use the model or agent. A page you cannot reach answers `404 no_access`. |
| `403 not_published` | An author-mode grant that the author has not published for the current version, or revoked, or an author whose account is no longer active. |
| `429 rate_limited` | Too many calls a minute, 2 calls of the viewer already run on the page, or the quota of the model is spent. |
| `429 budget_exceeded` | The viewer's daily budget of this grant is spent, or the prompt is longer than what is left. In the stream: an agent turn used what was left and was stopped. |
| `409 page_changed` | `X-LocalAI-Page-Hash` is missing or is not the current version: reload the page. |
| `400 invalid_request` | The body or `request` cannot be read, or a message or image is not allowed. |
| `503 unavailable` | The model, the agent or a store cannot answer now. |
| `aborted` | The page stopped the call. The server never sends it; the page SDK reports it. |

### Sharing one of your pages

The share routes and the consent routes of an own page accept only your own browser session: a same-origin fetch with the header `X-LocalAI-Confirm` set to the page name (to the word `pages` for the picker), no API key, and no tool, agent or MCP marker. A call that does not fit answers `403` with the type `not_human_surface`. No MCP tool maps to these routes, because sharing and consent are never a tool. A page that is not yours and a page that does not exist get the same `403` (`authorization_error`). The routes need accounts: without them, they answer `409 sharing_disabled`.

These fields of a page in `GET /api/chats/pages` and `GET /api/chats/pages/{name}` are new:

| Field | Where | Meaning |
|---|---|---|
| `shared_with` | Your own page | How many accounts you shared it with (Everyone counts as one). |
| `shared_allowed` | `GET /api/chats/pages/{name}` | How many named accounts allowed the current version. |
| `others_can_edit` | Your own page | Another account has the Edit role. The page then has `hash`, `code_files`, `meta_size` and `consent` (`none`, `allowed`, `changed`), and it runs only after you allow its version. |
| `hash` | Your own page | Sent when the page is shared or others can edit it: the version that consents are kept against. |

The answer of `GET /api/chats/pages/{name}` for a page that others can edit also has `lines` and `consent` (`state`, `allowed_at`, `size`, `meta_size`, `lines`), as for a shared page. The consent never has `embed`.

For a page that others can edit, each bridge call of the page (`files`, `file`, `chat` under `/api/chats/pages/{name}/`) must send `X-LocalAI-Page-Hash` (the version that runs) and, for a visit allowed once, `X-LocalAI-Page-Visit`. Without a valid consent the call answers `403 page_not_allowed`, and a read of a file of code by a frame of an older version answers `409`. A page that nobody else can edit needs neither header.

For a page that a person shared with you, `GET /api/chats/shared-pages` and `GET /api/chats/shared-pages/{folder_id}/{name}` have these fields:

| Field | Meaning |
|---|---|
| `user_shared` | `true`: a person shared it, and no administrator checked it. |
| `role` | What you may do: `view`, `use` or `edit`. |
| `owner_name` | The name of the person whose home holds it. |
| `author_name` | Who last wrote its `index.html`. The account ID is not sent. |
| `turned_off` | `true` when an administrator turned off the pages that people share: the page is listed and does not open. |

Such a page has no `folder` and no `path`, because they would name the owner's account. `GET /api/chats/shared-pages` also has `user_shares_enabled`, which is `false` when the pages that people share are turned off. The bridge of such a page writes into the page folder of its owner: with `view`, a write answers `403`; with `use` or `edit`, a data file is saved and a code file is refused with `403`, so the page cannot change its own code.

The error types, besides those of the chats API:

| Status and type | When |
|---|---|
| `403 not_human_surface` | The call is not from your own browser session. |
| `403 authorization_error` | The page is not yours, or does not exist, or the call is not allowed. |
| `403 page_not_allowed` | The version that the frame runs is not allowed. |
| `403 user_page_shares_off` | An administrator turned off the pages that people share, and you open one. |
| `409 sharing_disabled` | Pages cannot be shared on this server, or an administrator turned sharing off (a new share or a search). |
| `409 conflict` | A limit (200 grants a page, 100 folders and pages a person), or a page that changed while you reviewed it. |
| `400 invalid_request_error` | A role that is not `view`, `use` or `edit`, `edit` for `@everyone`, or a person who is not an active account. |
| `429 rate_limited` | Too many searches for people. |

The setting that turns this off is `user_page_shares_enabled` (see [Runtime settings]({{% relref "/administration/runtime-settings" %}})).

There is no quota on what a person with the Use or Edit role writes into the page folder. The limits are those of the bridge: 1 MiB for each write, the write rate limit of [Limits]({{% relref "/features/pages-and-home/pages#limits" %}}), and 256 MiB for each file written through Files or a chat.

```bash
curl -s http://localhost:8080/api/chats/pages -H "Authorization: Bearer $KEY"
# {"pages":[{"name":"tasks","path":"/pages/tasks","title":"Tasks board",
#   "source":"own","author":"assistant","updated_at":"2026-10-29T09:00:00Z",
#   "updated_by":"you","rev":42,"size":5120}]}

curl -s -X PUT http://localhost:8080/api/chats/pages/tasks/file \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"path":"tasks.json","content":"[]"}'
```

The answers use the error types of the chats API: `400` for a bad name or path,
`403` when the feature is off or a page tries to write code (anything but a data file), `404` for
a page or file that does not exist (also another user's), `413` for a file over
1 MiB, `415` for a file that is not text and `429` for too many writes or
messages.
