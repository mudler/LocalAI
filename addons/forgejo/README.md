# Forgejo add-on

Connects LocalAI to an existing Forgejo instance (address and access token) and gives chats and agents tools for code, issues and pull requests. It is modelled on `addons/github`. It does not host or package a Forgejo server.

User documentation: `docs/content/addons/catalogue/services/forgejo.md`.

## Layout

| Path | What |
|---|---|
| `manifest.json` | Add-on manifest: tools, the credential slot (`instance` is the address, the secret is the token), the connector kind. |
| `cmd/forgejo` | The executable. |
| `internal/fgapi` | REST client for `/api/v1`. Checks the instance address (`ParseBase`). Never stores or logs the token. |
| `internal/tools` | The read tools, and the write tools with preview, apply and receipt (journal in the data dir). |
| `internal/platform` | The connector route; it carries no messages. |
| `package/platforms.yaml` | Release matrix. All platforms are `enabled: false` until a native check has passed on a runner of that platform. |

Tools: `search-code`, `read-file`, `list-tree`, `search-issues`, `get-issue`, `get-pr`, `get-pr-diff`, `check`, `list-repos`, and the write tools `create-pr`, `create-issue`, `comment-issue`, `comment-pr`, `edit-issue`, `add-labels`.

## Differences from the GitHub add-on

- The instance address is the resource key of the credential (optional in tool arguments, as in the Home Assistant add-on), so there is no per-repository allow list.
- `search-code` scans files itself, because the stable Forgejo API has no code search.
- `create-pr` is new; `review-comment-pr` and the UI page are not ported yet.

## Test

```
go test ./addons/forgejo/...
```

The tests use an in-process fake Forgejo and check the manifest against `contract.ValidateManifest`.
