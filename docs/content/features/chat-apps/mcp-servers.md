+++
url = "/features/chats-connectors/mcp-servers/"
disableToc = false
title = "MCP servers"
description = "Add MCP servers to give your chats and agents more tools, and choose which addresses they may reach."
weight = 20
devbuild = "feature"
+++

Add an MCP server to give your chats and agents more tools. You add a server by its address, or as a local command if you are an administrator, and chats use its tools like any other. A local command is refused in a cluster.

## MCP servers

An MCP connector is an MCP server that you define. It is stored on the server,
as one of your records, so every browser and session of yours sees the same list.
(The old chat page kept such servers in the browser and reached them through a
proxy; see [Import from this browser](#import-from-this-browser).)

A connector is yours alone. Another user never sees, edits, tests or uses it.
You need the `mcp` feature, and `LOCALAI_DISABLE_MCP` turns it off for the
whole instance. Both are checked each time a chat uses a connector, not only
when you save it.

### Add one

On the **MCP servers** tab of **Connections** (`/app/mcp-connectors`) choose **New connector**.
A side sheet opens:

1. Administrators choose the kind first: **Remote server** (an address over
   http or https) or **Local command** (see the table below). Other users add
   remote servers only.
2. Give it a name (unique among your connectors) and an address. The sheet
   checks the address as you type: it must start with `http://` or `https://`
   and must not hold a user name or password.
3. Under **Authentication**, leave **Auto** selected to try the new remote
   server without credentials. If the server rejects initialization with
   HTTP 401 or 403 and provides matching OAuth metadata, LocalAI switches
   the saved connector to OAuth and opens the provider’s sign-in page.
   Other failures show the test error. You can also choose **None** to skip
   OAuth discovery, [OAuth 2.0](#oauth-sign-in) to sign in directly, or
   **Token or headers** to supply credentials. Switching away from **Token
   or headers** removes stored credentials when you save.
4. **Save and test** saves the connector switched off, then connects with what
   was saved and lists the tools, each with the description its server gives.
   If the test works, **Turn on** switches it on; **Keep it off** closes the
   sheet. If it fails, the sheet gives the reason (a refused sign-in says to
   check the token or the headers) and offers **Test again**.

Escape, Cancel and the close button ask before they drop typed changes.

```
curl -X POST .../api/chats/mcp-connectors -H 'Content-Type: application/json' -d '{"name": "Docs", "transport": "http", "url": "https://mcp.example/mcp", "token": "...", "headers": {"X-Team": "blue"}, "enabled": false}'
curl -X POST .../api/chats/mcp-connectors/<id>/test
# {"ok": true, "tools": ["search", "fetch"], "tool_details": [{"name": "search", "description": "Search the docs."}, {"name": "fetch"}]}
curl -X POST .../api/chats/mcp-connectors/<id>/enable
```


To check for OAuth in an API client, test an anonymous connector with
`POST /api/chats/mcp-connectors/{id}/test?detect_oauth=true`. If the response
includes `"oauth_available": true`, update that connector with `"oauth": true`
and [start sign-in](#oauth-sign-in). The test itself never changes the connector.

With authentication on, add `-H "Authorization: Bearer $API_KEY"` to each request.

### The list and the details

Each connector is a row with its state, where it points (the host only, never
the path or the query of the address), its tools, what is saved for it and when
it was last tested. The state is one of:

| State | Meaning |
|---|---|
| **Connected** | The last test connected. |
| **Needs sign-in** | The last test was refused for its credential (for example a `401`). **Replace token** opens the sheet on the token field. |
| **Can't connect** | The last test failed; the row gives the reason. |
| **Not tested** | It is on, but it was not tested in this browser since it last changed. |
| **Off** | It is switched off. Chats and agents do not use it. |

The last test of each connector is kept in this browser only (in
`localStorage`, without the address or any secret), so the page shows the last
known state with its time after a reload. A change of the address or of what is
saved makes it stale. **Test all** in the toolbar tests every connector that is
on.

The switch on a row applies at once. With four or more connectors, a search
(by name or address) and a filter (**All**, **On**, **Needs attention**,
**Off**) appear above the list. A click on a row opens its details beside the
list (over the page on a narrow screen): the switch, the last test with the
reason when it failed, the tools with their descriptions (with a search when
there are many), how it connects, and what is saved. **Remove** asks first; it
deletes the connector with its saved secrets.

`GET`, `PUT` and `DELETE /api/chats/mcp-connectors/{id}` read, replace and
delete one, and `POST .../enable` and `.../disable` switch it. You can have 20.
A test of a server that cannot be used is a `200` with `ok: false` and the
reason.

| Transport | What it is |
|---|---|
| `http` | A remote server. Streamable HTTP is tried first and the legacy SSE transport is the fall back. The address must be `http` or `https`, with no user name or password in it. |
| `stdio` | A command run on the host of the frontend, with `command`, `args` and `env`. Administrators only, and refused in distributed mode. |

A tool of a connector can have an interactive page; see [MCP Apps](#mcp-apps).

### Discover settings

Enter the remote address without a query or fragment, then choose **Discover
settings** under **Authentication**. LocalAI tries an anonymous MCP
initialization and reads public OAuth metadata. It does not send saved
credentials, call tools, save a connector, register a client or start sign-in.

- A public server can report its name, version, MCP protocol version and
  support for tools, prompts and resources. Individual operations may still
  require authentication.
- For OAuth, the preview shows the issuer, registration methods, PKCE with
  S256, token refresh, revocation and the resource’s scopes when advertised.
  A listed registration method does not guarantee that the provider will
  accept your callback. If neither method is advertised, enter a public
  client ID from your provider.
- If the server requires OAuth and advertises S256, **Auto** selects
  **OAuth 2.0** so you can review the scopes before connecting. Discovery
  keeps an explicit authentication choice. Changing the address clears the
  previous results.

The API equivalent is `POST /api/chats/mcp-connectors/discover` with
`{"url":"https://mcp.example/mcp"}`. The response includes `anonymous` and
available server details. The optional `oauth` object includes `issuer`,
`dcr`, `cimd`, `pkce_s256`, `refresh_token`, `revocation`, `scopes_supported`
and `default_scopes`. A false capability flag means it was not advertised
or the endpoint was unsuitable for LocalAI.

### OAuth sign-in

For a personal Streamable HTTP server, enter its HTTPS address without a query
or fragment. Select **OAuth 2.0**. Leave the client ID and scopes blank for
automatic setup. If the provider gave you a public client ID, enter it here.
Choose **Discover settings** to see the permissions before saving.
The checked defaults come from the server’s authentication challenge, or
from the resource’s supported scopes if the challenge names none. Select
the permissions you want or type scope names separated by spaces. LocalAI
sends the same selection during dynamic registration and authorization.
Changing the selection can require a new registration. Saving with OAuth
replaces any bearer token and custom headers.

LocalAI also selects `offline_access` by default when the MCP resource
advertises it, including in Auto mode. This requests a refresh token so
LocalAI can renew access. Clear the checkbox or supply an explicit scope
list without `offline_access` to skip that request. If the provider returns
`expires_in` after sign-in, connector details show when the current access
token expires. A refresh can extend the connection beyond that time.

1. Choose **Connect**. LocalAI saves the connector switched off, discovers the
   provider and opens its sign-in page in the same tab.
2. Check the provider's address and requested permissions before you approve.
   Sign in there. The provider sends your browser back to LocalAI.
3. LocalAI lists the tools and shows the granted permissions in the details
   pane. Turn the connector on when you want chats or agents to use it.

LocalAI uses the authorization code flow with PKCE (S256). It prefers a
supplied public client ID, then dynamic client registration (DCR), then an
HTTPS client metadata document at `/.well-known/localai-mcp-client.json`.
When the provider supports both methods, LocalAI registers directly so the
provider does not need network access to a private LocalAI instance.
LocalAI reuses the issued client ID for the same issuer, callback and scopes. Your
browser must still be able to reach the callback. If you register a client
manually, select a public client without a secret and register the exact
callback address, including any proxy path prefix. For example,
`https://localai.example/api/chats/mcp-connectors/oauth/callback`.
If the provider returns `invalid_redirect_uri`, compare the callback in the
error with the address you use to reach LocalAI. Some providers allow dynamic
registration only for native apps and require manual registration for a
web callback. If the address is correct, try **Use a loopback callback**
under **OAuth 2.0** (see [Loopback callbacks](#loopback-callbacks)) or register
the web callback manually and enter the issued public client ID.

Set `LOCALAI_BASE_URL` to the public HTTPS origin or configure a trusted
reverse proxy. HTTP is accepted for loopback development. The private address
policy also applies to discovery and token requests.

LocalAI encrypts the login and refresh tokens in the connector store. It
refreshes access on demand and asks you to reconnect if the grant expires
without a usable refresh token. If a tool needs additional permissions, edit
the scopes and connect again. LocalAI never automatically repeats a tool call
after an authorization failure. **Disconnect** switches the connector off,
removes the local login and requests revocation when supported. Switching
the connector off alone keeps the login.

For an API integration, create the connector with `"oauth": true` and optional
`client_id` and `requested_scopes` strings. Send
`POST /api/chats/mcp-connectors/{id}/oauth/start` from the signed-in browser,
retain its HttpOnly cookie and navigate to the returned `authorize_url`.
The callback needs the same user and browser. A new start replaces a pending
login, which expires after ten minutes. Read the connector's `oauth.state`
and `oauth.scopes` after the redirect. Use
`POST /api/chats/mcp-connectors/{id}/oauth/disconnect` to disconnect.
The response's `revoked` flag indicates whether the provider confirmed
revocation.

### Loopback callbacks

Keep the default web callback when the provider accepts it. If the provider
requires a localhost callback and allows a different loopback port for each
login, you can finish sign-in manually, even when LocalAI runs on another machine.

1. Under **Authentication**, choose **OAuth 2.0**, check **Use a loopback
   callback** and save the connector. Choose **Connect** if prompted.
2. Select **Open sign-in page** and approve access in the new tab.
3. When the browser reaches `http://127.0.0.1:<port>/`, a connection error is
   expected. LocalAI doesn't start a listener on your computer. Check that the
   address matches the one shown in LocalAI, then copy the entire URL from the
   address bar, including the query string.
4. Return to the original tab, paste it into **Callback URL** and select
   **Finish sign-in** within ten minutes of starting the login.

The URL contains a private, single-use authorization code. Only paste the URL
from your own sign-in. Avoid shared clipboards and never send the URL in chat.
Use a trusted device because a local program listening on the chosen port
could receive the redirect. LocalAI uses PKCE to bind the code to the login.

For dynamic registration, LocalAI requests
`http://localhost/api/chats/mcp-connectors/oauth/callback`. The sign-in request
uses the same path on `127.0.0.1` with a randomly chosen port. For API clients,
set `"loopback_callback": true` alongside `"oauth": true`. When the start response
includes `"loopback_callback": true`, keep the original browser session and
send the full URL as `{"callback_url":"..."}` to
`POST /api/chats/mcp-connectors/{id}/oauth/complete`. Success returns HTTP 204.

### Secrets

The token, the headers and the environment of a command are sealed in the
database or the JSON files, with the same key and the same method as the Telegram
tokens, and tied to the connector and its owner. They are write-only: the API
returns only `has_token`, `has_headers` and `has_env`. A `PUT` that leaves them
out keeps the stored values; an empty value clears them. They are never logged,
never put into a tool result or the model's context, and an error message never
repeats them or the query of the address.

### Which addresses a connector may reach

A connector makes the server connect to an address you choose. To stop it being
used to probe the internal network, a connector may reach only public hosts:

- The check is made **when the connection is opened**, on every address the name
  resolves to, and on every redirect. A name whose answer changes between the
  check and the connection (DNS rebinding) is refused too.
- Loopback, link-local, private (RFC 1918 and unique local), shared address space,
  cloud metadata and unspecified addresses are refused, for IPv4 and IPv6.
- An address that is plainly internal (an IP literal or `localhost`) is refused
  when you save or switch on a connector. A disabled connector may be saved with
  one, so that an import or a conversion can make it, but it cannot be switched on.

An administrator can allow private addresses with the runtime setting
`mcp_connectors_allow_private` (Settings, Access and security; default off; no
restart needed). Turn it on only when your users are trusted: with it, a connector
can reach services on the server's own network. Cloud metadata addresses stay
refused even then, and a request does not use a proxy from the environment. Turning it off closes the open
sessions that were made to such addresses: a tool handed out before is refused,
and the next turn connects again under the new rule. Likewise, a user who stops
being an administrator loses their running local commands at their next use.

A local command (`stdio`) runs without a shell, with a minimal environment
(`PATH`, `HOME`, `LANG`, `LC_ALL`, `TMPDIR`, `TZ`) plus the variables you sealed, and with a
time limit to start and to answer. It runs on the frontend, as the LocalAI process.
When a local command fails to start, to answer or to run a tool, LocalAI keeps
the last 4 KB of what it wrote to its error stream. The connection test shows
it in the connector details as **Last output from the command**, apart from the
one-line reason, and the server log has it too. The sealed values are replaced
with `***` first. The API returns it as `output` in the answer of
`POST /api/chats/mcp-connectors/{id}/test`.

### How chats use them

To reserve a connector for specific agents, open its details and turn off
**Use in chats**. Leave the connector enabled and select it in each agent
that needs it. This is the same as checking **Only for agents** in the edit
form. You can set it before enabling the connector. Switching the connector
off and back on preserves this choice.

- **A chat with no agent** gets the tools of all your enabled connectors, next to
  the MCP servers its model has, except the connectors marked **Only for agents**.
- **Only for agents** (`agents_only` in the API, off by default) keeps a connector
  out of every chat without an agent: its tools are not sent to the model and the
  tools panel of such a chat does not list it, nor does it serve its MCP Apps
  there. A saved agent that names it uses it as before, and the connector stays
  enabled. Use it for a connector you made for one agent, so its tool schemas do
  not take room in the context of every plain chat. Like `enabled`, the field is
  part of every `PUT`: a body without it sets it to `false`.
- **A saved agent** names a connector as `connector:<id>` in its `mcp_servers` list;
  a name without the prefix is a server of the model. The agent form lists both,
  with the connectors marked **Only for agents**, which the tools panel of a new
  chat leaves out. A client reads that list with
  `GET /api/chats/draft/tools?for=agent`. The agent holds the ID, so renaming a
  connector does not break it.
- **A connector that cannot be used** (switched off, deleted, not yours, the
  address refused or the server down) gives the model a note, "unavailable this
  turn: MCP connector Docs (cannot be reached)", and never fails the turn.
  A server that stays down is tried less and less often, at most once a minute;
  saving the connector tries it again at once.
- **A slow server** does not hold the turn: the servers of the model and the
  connectors are asked side by side, and one that has not listed its tools
  after 15 seconds is left out, with a note that it did not answer in time.
  In distributed mode a frontend reuses the tool list of a model's servers for
  up to 30 seconds. Each frontend keeps its own list and its own count of
  failures, so for that long two frontends can offer different versions of a
  tool; every call still goes to the server.
- **Triggers and sub-agents** follow the rules of agents: a trigger with an agent
  gets what the agent names; a sub-agent gets the tools its parent names.
- **Tool names.** A tool cannot take the name of a built-in tool or the add-on
  namespace; it is dropped. When two connectors (or a connector and the model)
  offer a tool with the same name, each gets the connector's name in front:
  `docs__search`, `mail__search` (the connector's name in lower case, two underscores, the tool). The names do not change while the connectors stay as they are.
- **Limits.** A call has the time limit of the model's MCP tools (360 seconds), so a research or document tool that takes minutes finishes, and its output is cut at 64 KiB like the output of the chat's own tools.
- **Files.** A tool can return files as embedded resources in its result. They are
  part of the chat's own files: they are saved in the chat's work folder, under
  `tool-files/<8 hex characters>/` (one folder for each call), and the result
  that the model reads ends with `Files saved:` and one path on each line. They
  are saved whenever file storage and the chat work folder (the setting
  `chats_work_folder`) are on and the request is not zero-retention, whichever
  tools the chat has and without a write grant. A chat that has no folder yet
  gets one, on its first turn as later. An agent's read-only folder is never
  written. A run that may not call the tool writes nothing. A sub-agent saves in
  its parent's chat folder.
  The chat counts them as made by a tool, as a file that `write_file` makes: they
  are listed under the call, the Files pane does not show them as your uploads,
  and they are part of the chat's changes (the parent's, for a sub-agent). Each
  file is one change, so you can undo it alone in the history of **Files**. When
  you answer a message again or edit it, the files stay.
  A chat on a messaging app does not send them with its answer, unless the agent
  attaches one (see [Files the agent makes]({{% relref "/features/chat-apps/answers#files-the-agent-makes-send_files" %}})).
- **Limits of files.** One result keeps at most 10 files and 64 MiB in all. An
  administrator sets both in **Settings > Tools**
  (`chats_mcp_result_max_files` and `chats_mcp_result_max_mb`, see
  [Runtime settings]({{% relref "/administration/runtime-settings" %}})). One
  chat also holds at most 1024 MiB of such files under `work/tool-files/`, its
  sub-agents' included (`chats_mcp_result_total_mb`). Past it, a file is not
  saved and the result says so. Files you delete no longer count. The
  result names a file that is not kept or cannot be saved. A file that holds a
  secret of the connector is not kept. A tool with an MCP App page does not save
  files, and its result says so. A check of a wait (`wait_for`) saves no files:
  a change of a file still counts as a change, and the model calls the tool to
  get the files.
  When a result has no text of its own, the model also reads the text of the text
  files in it, cut like other tool output, so a document is not lost when no file
  is saved. It never reads the bytes of a binary file.
- **In a messaging chat** every MCP tool counts as a change, also one that only
  reads. The sender needs `tools.write`, or is paired with the bot (see
  [Who may use a bot]({{% relref "/features/chat-apps/access" %}})). A message that
  you type into the chat on the web page has them too.
- **Per chat switches.** The tools panel of a chat lists the connectors and the
  model's MCP servers with a switch each. See [Chats]({{% relref "/features/chats-and-agents/chats-tools#mcp-tools" %}}).

### Connectors of a plugin

A [plugin]({{% relref "/features/plugins" %}}) can declare remote MCP servers. When you turn the plugin on, each `http` or `sse` server of it becomes one of your connectors, named `<plugin>:<server>`, and turning the plugin off removes them. The connector belongs to the plugin: the list shows `plugin_install` and `plugin_server`, and a change, a switch or a delete answers `403`; turn the plugin off instead. The Connectors page shows such a connector with **Plugin: `<name>`**, without Edit and Remove, and its details link to the plugin on the Plugins tab. Plugin connectors do not count against your 20 connectors; one plugin makes at most 5, and its further servers get none.

- The address and the headers come from the plugin. `${CLAUDE_PLUGIN_ROOT}` expands, `${VAR:-default}` takes its default, and `${VAR}` never reads the server's environment: a server that needs a value nothing gives gets no connector. `${user_config.KEY}` takes your [settings of the plugin]({{% relref "/features/plugins#plugin-settings-userconfig" %}}); the server gets its connector when you have saved them. Headers are sealed like the headers you type.
- A `ws` server gets no connector, and a `stdio` server runs in the Sandbox in a later version.
- A chat gets the tools while the plugin is on for it: not switched off in the chat, and, for a chat with an agent, granted in the agent's `plugins` list. The connector needs no entry in `mcp_servers`. Unattended runs need `act.spend` for them, as for the other connectors.
- After an update of the plugin, the connector follows the new package at the next turn of a chat; an address that changed moves with it, except for a server that uses your settings, which waits for you to confirm a new host. The same address rules apply: a plugin cannot reach a private address unless an administrator allows it.

### MCP Apps

A connector can offer MCP Apps: tools that declare an interactive HTML page in
`_meta.ui.resourceUri`. Chats show the page under the tool line as soon as the
call ends, while the turn goes on. The server
holds the MCP connection, so the page works for a connector like any other tool:
the page is read from the connector, and its tool calls go to the connector,
with the connector's own credential. The credential never reaches the browser.

- Only the owner's chat, with the connector enabled and not switched off in the
  tools panel of that chat, can read a page or call a tool for it. A saved agent
  must name the connector.
- Only a `ui://` resource that a tool of the connector declares is read.
- A tool whose `_meta.ui.visibility` does not include `"app"` cannot be called
  by a page. A tool whose visibility does not include `"model"` is not offered
  to the model.

See [Chats]({{% relref "/features/chats-and-agents/chats-tools#interactive-tool-pages-mcp-apps" %}}) for the routes and
the sandbox.

### Import from this browser

If the old chat page kept MCP servers in this browser (`localStorage`), the
MCP connectors page offers **Import N servers from this browser**. It shows each name and
address, never a header value, and makes a switched-off connector for each one.
A token or header leaves the browser only for a server the API accepted; the
ones that failed stay in the browser with the reason.
