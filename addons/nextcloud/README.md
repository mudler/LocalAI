# Nextcloud add-on

Connects LocalAI to a Nextcloud server. Stage 1 (this change) connects an
account with Login Flow v2 and seals the app password. The file tools are the
next stage. Plan and design: the scoping spike LAI-64 (control room note
`2026-12-18-lai-64-nextcloud-addon-inside-localai`).

## How the connection is made

1. The page calls the page-only tool `login-start` with the address the person
   typed. The add-on does an anonymous `POST <server>/index.php/login/v2` and
   returns the login address, the poll endpoint and the poll token.
2. The person opens the login address, signs in (second factor included) and
   grants access. The add-on never sees the account password and has no
   argument that could carry it.
3. The page calls `login-poll` until the status is `done`. The add-on does
   `POST <poll endpoint>` with `token=<poll token>`. Nextcloud answers 404 until
   the grant, then once `{server, loginName, appPassword}`.
4. `login-poll` returns the record `{version, server, username, appPassword}`
   (package `internal/account`, strict parse, 4096 bytes at most). The page gives
   it to the host as the credential of the connection. The host seals every
   binding credential with AES-256-GCM tied to the binding
   (`core/services/studio/connectors/seal.go`), so it is encrypted at rest. The
   add-on keeps no state: the poll token travels in the page.

Both tools are `uiOnly`: no model, chat or agent is offered them, because
`login-poll` returns a secret.

## Stage 0: what was verified, and how

No Nextcloud instance could be run (no container runtime, and the sandbox
reaches GitHub only), so the checks are against the **source and the
documentation of Nextcloud**, read from their GitHub repositories at the
commits below, plus a fake server in this repo (`nextcloudtest`) that follows
that source.

| Item | Source | Result |
|---|---|---|
| Login Flow v2 start | `nextcloud/documentation@6e16b4d` `developer_manual/client_apis/LoginFlow/index.rst`; `nextcloud/server@5cf153e` `core/Controller/ClientFlowLoginV2Controller.php` `init()` | Anonymous `POST /index.php/login/v2`, JSON `{poll:{token,endpoint}, login}`. Public page, no CSRF token. The `User-Agent` is recorded and shown as the name of the app password, so the add-on sends `LocalAI Nextcloud add-on`. |
| Poll | same, `poll()` | `POST` of the form field `token` to the endpoint: 404 `[]` until the grant (also after use or expiry), then 200 `{server, loginName, appPassword}`. The docs say the 200 is returned once and the token lives 20 minutes. |
| Login name | docs, "Login name vs. email login" | The name used to approve must match the name used to connect. The add-on stores the `loginName` Nextcloud returns. |
| App password | docs | Issued by the flow, revocable per device in the Security settings. It has the rights of the account (see the docs page); it cannot be limited to folders. |
| Returned addresses | server source | The poll endpoint and login address are built by Nextcloud from its own configured URL, so behind a reverse proxy that rewrites the host they can differ from what the person typed. The add-on does not follow such an address (the poll token would go there): it must be on the typed host and path prefix, or the call is refused. A fix is the `overwrite.cli.url` of Nextcloud. |
| `server` field of the poll answer | docs | Ignored; the connection is to the address typed. |

**Not verified in stage 0** (needs a running Nextcloud, retained for the file
tool stage, which is when they matter): WebDAV `PROPFIND` properties and `SEARCH`
grammar, OCS `cloud/capabilities` and `cloud/user`, unified search, trash bin
behaviour, rate-limit and brute-force answers, the minimum Nextcloud version
(the docs checked do not state when Login Flow v2 began), and whether an app
password can be restricted to file access. The fake server is not a substitute
for them.

## Tests

`go test ./addons/nextcloud/...` (Ginkgo, like the other add-ons). The fake
server in `nextcloudtest` can send the poll token or the person to another
host, redirect, rate limit, answer garbage and a huge body, and serve a
self-signed certificate for the pin check.
