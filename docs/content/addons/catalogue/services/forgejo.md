+++
disableToc = true
title = "Forgejo"
description = "Let agents read repositories, issues and pull requests on your own Forgejo instance, and open pull requests if you allow it."
weight = 45
keywords = ["forgejo", "gitea", "repository", "issues", "pull request", "add-on"]
+++

Agents can read the repositories of a Forgejo instance you already run: code, files, issues, pull requests and their diffs. If you allow writes, they can also open pull requests and issues and comment.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | Tools to search code, read files, list a tree, search and read issues and pull requests, read a diff. With writes allowed: open a pull request, open an issue, comment on an issue or a pull request, change a title or close and reopen, add labels. It cannot merge, delete, push code, create branches, approve or request changes. |
| Needs | A running Forgejo instance that LocalAI can reach, its address (for example `https://git.example.org`) and an access token. |
| Does not do | It does not install, host or manage a Forgejo server and has no server page of its own. |

The address and the token are the two values of a connection. The host keeps the token and sends it with each call; the add-on stores none. The address must be `https://`, or `http://` on a loopback, private-network or local-name address. A model cannot name another address: a call that names one is refused.

## Token scopes

Create the token in Forgejo under **Settings, Applications**. Reading needs `read:repository` (and `read:issue` for issues). Writing needs `write:issue` for issues and comments and `write:repository` for pull requests. Give the token access only to what the agents need.

## Tools

| Tool | Kind | Does |
|---|---|---|
| `search-code` | read | Finds text in the files of one repository. Forgejo has no code search API, so the add-on scans up to 300 text files itself (256 KiB or less each) and reports when it stopped. Give `path` to narrow it. |
| `read-file`, `list-tree` | read | Open a file (cut at 96 KiB, with an offset to continue) or list a folder. |
| `search-issues`, `get-issue` | read | Search or list issues and pull requests; read one thread with its comments. |
| `get-pr`, `get-pr-diff` | read | Read a pull request and its reviews; list the changed files or read one file's patch. |
| `list-repos` | read | List the repositories the token reaches. |
| `create-pr` | write | Open a pull request from an existing `head` branch into `base`. |
| `create-issue`, `comment-issue`, `comment-pr`, `edit-issue`, `add-labels` | write | Open an issue, comment, change a title or state, add labels by name. |

Write tools follow the write mode of the connection: refused, held as a proposal for you to approve, or applied at once. Each write is made once; if the add-on cannot tell whether a request arrived, it reports the result as unknown and does not repeat it. Text that looks like a token or a private key is refused before it is sent.

Everything read from Forgejo is text others wrote and is handed to the model marked as untrusted data.

## How it differs from the GitHub add-on

It follows the same design, with these differences:

- The instance is yours, so the connection holds its address. There is no list of allowed repositories: the token decides what is reachable.
- Code search is done by the add-on, as above.
- `create-pr` exists here. Line comments on a diff (`review-comment-pr`) do not yet.
- It has no page in the web UI yet; connections use the host's generic connection form.

## How it differs from the enterprise add-ons

This is an open-source add-on that lives in `addons/forgejo` of the LocalAI repository and is built, packaged and released with the other add-ons here. The enterprise add-ons (such as Foreman and Business) are separate products with their own repository, UI and release. This add-on has no dependency on them and needs none of them.

## Not verified yet

The tools were tested against a fake server that follows the documented Forgejo API, not against a real Forgejo instance. In particular, check labels by name on `add-labels` and `create-issue` (needs a Forgejo release that accepts names), and `/pulls/{n}.diff` and the branches endpoint on your version.
