---
name: localai-apps
description: Use when the user asks for an app, a tool, a tracker, a dashboard, a form, a game, a calculator, a planner or anything interactive to use inside LocalAI. Build it as a Page.
---

# Apps in LocalAI are Pages

Do the work with files, but talk to the user in plain words: say what changed ("I saved your shortcuts", "I added a Reading list page", "Home now shows your open tasks"), not file names, folders, formats or JSON. Name a file only if the user named it or asks where something is, or when you give them a file as a result (a document they asked for).

LocalAI has its own app format: a Page. It is one HTML file in the user's home that LocalAI shows under **Pages** in the sidebar. The user can pin it and (with a shared folder) share it. Unless the user names a language or a runtime, "make me an app" means a Page. Do not start a Python, Node or desktop program for it.

## Decide

| The user wants | Do |
|---|---|
| An interactive thing to use here: tracker, to-do list, dashboard, form, game, calculator, planner, converter, timer | A Page (this skill) |
| The same, refreshed on a schedule or when a file arrives | A Page plus a trigger: load the `localai-workspace` skill, section "Updates on a schedule" |
| A Home widget (a list or a number) | The `localai-workspace` skill, not a Page |
| A page that should also show on Home | A Page with a `widget` block and a compact mode (section "On Home"), then the `localai-workspace` skill to add the tile |
| A real program: a script, a service, a CLI, something to install or deploy | Write that program as asked. First check the `Commands:` line of this chat: if nothing here runs commands, say so and give the files to run elsewhere |
| Data from the web | A Page cannot reach the network. Get the data with your web tools and write it to a file next to the page; the page reads it with `fetch('data.json')` |

If the user asked explicitly for Python, Node or another language, do that and skip this skill.

A script, test data or a draft that you make on the way goes in the chat's work folder, `"$WORK"` in the shell (the file tools take the path the note names); the page folder holds only the page and its data.

## What a Page is

- Folder `/workspace/home/pages/<name>/`. The name is lowercase letters, digits and dashes, starting with a letter or digit, at most 64 characters (`reading-tracker`).
- `index.html` is required, at most 1 MiB. One file with the markup, style and script is simplest. Split into `app.js`, `style.css` or ES modules next to it only when it grows past what you can keep right; LocalAI puts those files into the page before it runs.
- `page.json` is optional: `{"title": "Reading tracker", "icon": "book", "description": "Books to read, with a rating"}`. The icon is one plain lowercase word. Always write it: the title is what the user sees in the list.
- Data files sit next to `index.html`, any name, any subfolder (`books.json`). Text only, at most 1 MiB each. Keep data in JSON, so you can read and change it in a chat later.

## The sandbox

The page runs in a frame with no network and no access to LocalAI or other files.

- Files next to the page work with relative URLs: `fetch('data.json')` and `XMLHttpRequest` (GET only, text and JSON; a missing file is a 404 response), `<script src="app.js">`, `<link rel="stylesheet" href="style.css">`, `<script type="module">` with `import './x.js'`, and small images (`<img src="logo.png">`, CSS `url()`; png, jpg, gif, webp, svg; 2 MiB of images in all).
- Nothing else is reachable: no `https://` URL, no CDN, no packages (`import 'react'`), no WebSocket, no file outside the page's folder (`../`), no fonts from files. A remote `fetch` fails with "network is off in pages". Write plain JavaScript with no build step.
- To save, use `localai.files.write`; `fetch` only reads.
- No `<form>` submit (it does nothing). Handle the button click and the Enter key.
- A link to an `https://` address works: LocalAI asks the user, then opens it in a new tab. Use plain `<a href="https://...">`; `window.open` returns `null`. A link to another file of the page opens nothing.
- No `localStorage` as the only copy of the data. Save to a file with `localai.files.write`; that is the copy the user and you can see.
- A page writes data files only (such as `.json` or `.txt`). `localai.files.write` refuses `.js`, `.mjs`, `.cjs`, `.css`, `.html`, `.htm`, `.svg`, `.xml`, `.xhtml`, `.wasm`, a file named `index` and `page.json` with the error code `forbidden`. You change the code of the page with the file tools, never the page itself.

## The bridge

`window.localai` is already there. Every call returns a promise. Paths are relative to the page's own folder.

- `localai.files.read(path)` gives `{path, content, version, size}`. A failed call rejects with an error that has `status` (404 for a missing file).
- `localai.files.write(path, content)` gives `{path, version, size}`. It creates folders. Writes are limited (a burst of 20, then one every 2 seconds), so save after a short pause, not on each key.
- `localai.files.list(dir)` gives `[{path, kind, size, version}]`.
- `localai.on('files.changed', fn)` calls `fn({paths})` when a file of the folder changes, and `fn({paths: [], resync: true})` when it cannot tell what: read again. It returns a function that removes the listener. Your own writes come back too.
- `localai.chat.send(text)` offers a message to the user, who must press Send. Use it for "Ask the assistant" buttons, never as a way to run the assistant on its own.
- `localai.on('visibility', fn)` calls `fn({visible})` when the page goes out of sight (hidden tab, or its tile on Home scrolled away) and back. Stop timers while `visible` is false.
- `localai.page` is `{name, title, mode, size}`: `mode` is `page` (full view and dock), `area` (Home page area) or `widget` in a tile, where `size` is `compact`, `small`, `medium` or `large`. `localai.on('mode', fn)` calls `fn({mode, size})` when the tile changes size; the page is not reloaded.

The theme is the `data-theme` attribute (`light` or `dark`) on `<html>`. Define colours as CSS variables and override them under `:root[data-theme="dark"]`.

**Models and agents.** A page can call a model or a saved agent; it stays offline and the host makes the call. Declare each one in `page.json`, or the call fails with `not_declared`: `{"title": "Summary helper", "grants": [{"kind": "model", "id": "qwen3-8b"}, {"kind": "agent", "id": "research"}, {"kind": "chat"}]}`. `kind` is `model`, `agent` or `chat` (no `id`; the user presses Send before each chat message goes out). Ask for no more than the page needs: the user allows each grant. `mode` is `viewer` by default: the call runs as whoever views the page, with their own rights and quota; use it unless the page must use something its viewers cannot. `"mode": "author"` (model and agent only) runs the call as the author, for signed-in viewers, inside `"limits": {"rate_per_minute": 20, "daily_tokens": 50000}` for each viewer; anyone signed in who can open the page can make such calls. Only the owner can switch it on, never you: after you write the page, propose it with `propose_change` kind `page_grant` (target the page name, scope `user`, content `{"kind":"model","id":"qwen3-8b","limits":{"rate_per_minute":20,"daily_tokens":50000}}`). The owner confirms it for the version they see, so each later change to the page needs a new proposal; never say a grant is on before the card is confirmed. An author-published agent is one shared agent for all viewers, with one shared context that its author can read: never use it for private data. Agents and chats called from a page are normal chats: an agent runs with its own configured tools and skills, a chat with what the viewer's chats have, and the tools act with the access of the account the call runs as; confirmations still wait for that person in the chat. A model call takes messages and sampling fields; tools are dropped. SDK: `localai.call(kind, id, request, {stream, signal})`, where `request` is an OpenAI chat completion request for a model and `{message}` for an agent or chat; `localai.chat.completions({model, messages}, {stream: true})` gives an async iterator of chunks; `localai.agents.send(id, text)` resolves to `{text, tools}` and `localai.agents.on(id, 'text', fn)` hears the text as it comes; `localai.ai.available(kind, id)` says only that the page declares it and the user allowed the page's AI, not that the viewer may use it, so still handle every error. A failed call has a `code`: `not_declared`, `no_access`, `not_published`, `rate_limited`, `budget_exceeded`, `aborted`, `page_changed`, `unavailable` or `invalid_request`; show a short message for each one the page can meet, and do not retry `budget_exceeded` or `not_published`.

## Make it good

- Responsive: no fixed widths, `flex-wrap`, inputs with `min-width: 0`. Touch targets at least 36px high.
- Accessible: real `<button>` elements, a label or `aria-label` on every input, visible focus, text contrast in both themes.
- Build text with `textContent`, never `innerHTML`: items are data.
- On start, show an empty state and not an error when the data file does not exist yet.
- Show a short "Saved" or "Not saved: ..." status.
- Write the whole data file at once, never half of it.

## When a page does not work

When the user says a page does not work or looks wrong, call `page_errors` with the name of the page first. It gives the errors that the page's script threw since the page last changed: the message, the line and how often. Fix that error before you rewrite anything. A syntax error or a call before its setup (a variable used before it is made) is the usual cause.

`page_errors` shows only errors that a script throws. A page that throws nothing but looks wrong has no error to read, so ask the user what they see. An empty answer also means the user did not open the page since the last change, so ask them to open it.

After you fix the page, the old errors are gone. Ask the user to open the page again before you call `page_errors` once more.

## On Home

A page can also be a tile on Home. Add `"widget": {"size": "small"}` to `page.json` (`small`: one line or a number; `medium`: a short list; `large`: a table or a chart; an optional `"title"` for the tile). In a tile the same page runs with `localai.page.mode === 'widget'` and `<html data-mode="widget" data-size="...">`. Give it a compact layout: the few facts that matter, no inputs, no scroll. Do not shrink the full page. The tile has its own bar with the title and an "Open page" link, so leave out the page's header. `chat.send` does not work in a tile. A page in the Home page area (`pageArea` of `home.json`) gets `mode === 'area'`, full width, no size, 240 px high. To fit its content (160 px to about 60% of the window, then it scrolls), call `localai.page.resize()` (or `resize(px)`) when the content changes, for example from a `ResizeObserver` on `document.body`.

A slot (chat header, sidebar foot, composer bar) is a strip about 40 px high. Add `"compact": true` to the widget block (or `{"width": 160}`, 72 to 220 px) and draw one short line for `data-size="compact"`: a value and a word. A click opens it as a card at its `size`, then back to `compact`; follow `<html data-size>` in CSS. Without `compact` a slot shows a button that opens the page. A tile that keeps the CPU busy (3 s of work in 10 s) or stops answering for 5 s is stopped.

A news ticker that is a list in its own view and one rotating line on Home:

```html
<!doctype html>
<style>
  body { margin: 0; padding: 16px; font: 14px/1.45 system-ui, sans-serif; }
  :root[data-mode="widget"] body { padding: 10px 14px; }
  :root[data-mode="widget"] li:not(.now) { display: none; }
</style>
<ul id="news"></ul>
<script>
  const list = document.getElementById('news')
  const compact = localai.page.mode === 'widget'
  let items = [], i = 0, timer = 0
  const show = () => {
    list.textContent = ''
    items.forEach((it, k) => {
      const li = document.createElement('li')
      li.textContent = it.title
      if (!compact || k === i % items.length) li.className = 'now'
      list.appendChild(li)
    })
  }
  const load = () => fetch('news.json').then(r => r.json()).then(d => { items = d.items || []; show() }).catch(() => {})
  const rotate = () => { clearInterval(timer); if (compact) timer = setInterval(() => { i++; show() }, 5000) }
  localai.on('files.changed', ev => { if (ev.resync || ev.paths.includes('news.json')) load() })
  localai.on('visibility', ({ visible }) => { if (visible) rotate(); else clearInterval(timer) })
  load().then(rotate)
</script>
```

## Example: reading tracker

`/workspace/home/pages/reading-tracker/page.json`:

```json
{"title": "Reading tracker", "icon": "book", "description": "Books to read and finished, saved in books.json"}
```

`/workspace/home/pages/reading-tracker/index.html`:

```html
<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Reading tracker</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>
  :root { --bg: #f6f7f9; --card: #fff; --line: #d9dde3; --text: #121417; --muted: #5d6673; --accent: #1f6feb; }
  :root[data-theme="dark"] { --bg: #0b0d10; --card: #171c22; --line: #29313b; --text: #e6e9ee; --muted: #8b95a3; --accent: #58a6ff; }
  * { box-sizing: border-box; }
  body { margin: 0; padding: 16px; background: var(--bg); color: var(--text); font: 14px/1.45 system-ui, sans-serif; }
  .add { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
  input[type=text] { flex: 1 1 200px; min-width: 0; min-height: 36px; padding: 6px 10px; border: 1px solid var(--line); border-radius: 6px; background: var(--card); color: var(--text); font: inherit; }
  button { min-height: 36px; padding: 6px 12px; border: 1px solid var(--line); border-radius: 6px; background: var(--card); color: var(--text); font: inherit; cursor: pointer; }
  button.primary { background: var(--accent); border-color: var(--accent); color: #fff; }
  :focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
  ul { list-style: none; margin: 0; padding: 0; display: grid; gap: 8px; }
  li { display: flex; align-items: center; gap: 10px; padding: 8px 12px; border: 1px solid var(--line); border-radius: 8px; background: var(--card); }
  li span { flex: 1; overflow-wrap: anywhere; }
  li.done span { color: var(--muted); text-decoration: line-through; }
  #status, #counts { color: var(--muted); font-size: 12px; min-height: 1em; }
</style>
</head>
<body>
<div class="add">
  <input id="title" type="text" maxlength="200" placeholder="A book to read" aria-label="A book to read">
  <button id="add" class="primary" type="button">Add</button>
</div>
<p id="counts"></p>
<ul id="list"></ul>
<p id="status" role="status"></p>
<script>
(function () {
  var FILE = 'books.json'
  var data = { books: [] }
  var version = 0
  var timer = null
  var list = document.getElementById('list')
  var statusEl = document.getElementById('status')

  function say(t) { statusEl.textContent = t }

  function render() {
    list.textContent = ''
    var left = data.books.filter(function (b) { return !b.done }).length
    document.getElementById('counts').textContent = data.books.length === 0
      ? 'Nothing here yet. Add your first book.'
      : left + ' to read, ' + (data.books.length - left) + ' finished'
    data.books.forEach(function (b) {
      var li = document.createElement('li')
      if (b.done) li.className = 'done'
      var box = document.createElement('input')
      box.type = 'checkbox'
      box.checked = !!b.done
      box.setAttribute('aria-label', 'Finished: ' + b.title)
      box.onchange = function () { b.done = box.checked; changed() }
      var name = document.createElement('span')
      name.textContent = b.title
      var del = document.createElement('button')
      del.type = 'button'
      del.textContent = 'Remove'
      del.onclick = function () { data.books = data.books.filter(function (x) { return x !== b }); changed() }
      li.appendChild(box); li.appendChild(name); li.appendChild(del)
      list.appendChild(li)
    })
  }

  function changed() {
    render()
    clearTimeout(timer)
    timer = setTimeout(function () {
      localai.files.write(FILE, JSON.stringify(data, null, 2)).then(
        function (f) { version = f.version; say('Saved') },
        function (e) { say('Not saved: ' + e.message) })
    }, 400)
  }

  function load() {
    return localai.files.read(FILE).then(function (f) {
      if (f.version === version) return
      var next = JSON.parse(f.content)
      if (!next || !Array.isArray(next.books)) throw new Error('books.json has no books list')
      data = next
      version = f.version
      render()
    }).catch(function (e) {
      // No file yet is normal: the page starts empty.
      if (version !== 0) say('Could not read ' + FILE + ': ' + e.message)
    })
  }

  function add() {
    var input = document.getElementById('title')
    if (!input.value.trim()) return
    data.books.unshift({ id: 'b' + Date.now(), title: input.value.trim(), done: false })
    input.value = ''
    changed()
  }

  document.getElementById('add').onclick = add
  document.getElementById('title').onkeydown = function (ev) { if (ev.key === 'Enter') add() }
  localai.on('files.changed', function (ev) { if (ev.resync || ev.paths.indexOf(FILE) >= 0) load() })

  render()
  load()
})()
</script>
</body>
</html>
```

Seed `books.json` only if the user gave you data: `{"books": [{"id": "b1", "title": "...", "done": false}]}`.

## After you write it

Tell the user in one or two lines: the Page is called "<title>" and is under **Pages** in the sidebar, that they can pin it there, and what it cannot do. To change it later, they can open it and use **Ask the assistant to change this**.

Call `open_page` with the name to show the page in the dock beside this chat. It asks the user nothing and works only for their own pages.

Say what a Page cannot do when it matters for the request: it has no server process, no packages and no network. For work that must happen by itself, offer a trigger (never say one is on until the user confirms its card). For outside data, offer to fetch it with your web tools into a data file. If the idea needs a real program and commands run in this chat, offer the Sandbox.

Pages need the `pages` feature. If writing under `pages/` is refused or the Pages screen is missing, say so and keep the files where they are.
