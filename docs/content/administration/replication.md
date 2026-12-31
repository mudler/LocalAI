+++
title = "Replication and backup"
description = "Send LocalAI datasets to a trusted receiver, retain earlier copies and rehearse a restore."
weight = 86
keywords = ["backup", "replication", "recovery", "SQLite", "standby"]
+++

A standalone LocalAI server can follow changes continuously or send scheduled
snapshots to a second instance. Choose a strategy for each dataset.
The **primary** runs the application. The **receiver** stores recovery points
without loading models, running add-ons or starting jobs. It can also forward
application traffic. Replication is off by default.

Use a receiver in the **same trust zone**. Files can include account data,
private keys, conversations, access grants, API keys and executable packages.
The receiver can read these files. Protect both disks, the pairing secret and
all restore directories accordingly. Use one private store per primary.
Keep a separate offline copy if you need protection against losing the receiver.

## Pair two instances

On the receiver, choose a private folder outside all source directories.
Initialize one pairing secret. Copy that file privately to the primary. Do
not use a LocalAI API key or put the secret in a model configuration.

```sh
local-ai replication init --token-file /private/pair.key
local-ai replication serve --root /private/replica --token-file /private/pair.key \
  --listen 0.0.0.0:9097 --tls-cert /private/server.crt --tls-key /private/server.key
```

On the primary, supply the receiver address and the local copy of the file.

```sh
local-ai run --replication-url https://replica.example.org:9097 \
  --replication-token-file /private/pair.key
```

Use certificates trusted by the primary. Only literal loopback IP addresses
allow HTTP. For a rehearsal on one machine, omit the listen and TLS flags
and use `http://127.0.0.1:9097`. Put the two instances on separate disks or
hosts for disaster recovery. A receiver never follows an application login
flow. Restrict access to the receiver and rotate the pairing file on both
machines together.

In the desktop launcher, **Storage → Replication and backup** has the same
[startup options]({{% relref "/reference/cli-reference#replication-flags" %}}).
By default LocalAI remembers the choice saved in the web app. Use
`--replication-enable` only if each start should override that choice and
turn replication on. The primary keeps its policy and progress in
`data/replication/state.json` outside the replicated datasets.

These are node-local settings. A distributed frontend or a dedicated add-on
owner cannot start the primary scheduler. It needs a persistent data path
and access to every configured source. The pairing address and key file
are startup options so changing an admin setting cannot redirect backups.

## Choose what to protect

Open **Settings → Replication and backup** as an administrator. Review each
dataset, choose continuous replication or a schedule and the history period,
then turn on **Enable
replication** and save. An add-on's management page links to its own entries.
Use **Sync now** for a full source scan and **Verify now** for a fresh check
of the stored data. Both run in the background. Check the result and time
of the last success for each dataset.

| Dataset | Default | Contents |
|---|---|---|
| `core.state` | Required, 30 seconds | Account and chat stores, credentials, workspace files, local state and other persistent files in the data directory |
| `core.configuration` | Required, 30 seconds | Dynamic configuration and branding, including saved runtime settings |
| `core.uploads` | Required, 60 seconds | Files API uploads |
| `core.collections` | Required, 60 seconds | Collection files, user collections and source documents |
| `core.content` | 5 minutes | Generated images, video, audio and other generated content |
| `core.models` | Inventory, hourly | Model YAML and configuration sidecars, names, sizes and hashes of the other files |
| `core.backends` | Inventory, hourly | Names, sizes and hashes of installed backend files |
| `core.addons` | Required, 60 seconds | Owner journal, grants, trusted publishers and registry state |
| `core.packages` | Full, hourly | Installed add-on packages |
| `addons.<id>` | Required, 30 seconds | Installed add-on data except declared caches, temporary exports and separately declared datasets |
| `core.backend-logs`, `core.traces`, `core.telemetry` | Off | Local log and trace folders and the separate worker history database, when present |
| `core.postgres`, `core.collection-postgres` | Off unless a standby is named | Flush progress of operator-managed physical standbys |

A dataset appears when its source is configured or discovered. A database
shared by several features is one unit. For example, disabling separate
telemetry cannot remove usage rows from the accounts database. Only files
already persisted by LocalAI enter a snapshot. Nothing here captures requests
in flight, process memory, environment variables, external log sinks or private
keys supplied from outside the configured directories.

**Inventory only** records hashes and sizes. Model metadata (`.yaml`, `.yml`,
`.json`, `.txt`, `.tmpl` and Jinja templates) is copied even in this mode.
**Selected files** also copies the exact relative paths or directory trees
you list, one per line. A missing selection fails the capture. **Full copy**
protects all regular files in scope. Keep private model weights and
irreplaceable backend builds in a full or selected copy. Reinstall referenced
files from their source and check their recorded SHA-256 before use.

For models, backend libraries and add-on packages, a relative symbolic
link to a regular file already copied in that dataset can be restored.
Chains are flattened to the final file. Windows restores these names using
hard links. Include both the name and its target in a selection. Directory
links, absolute paths, missing targets and links outside the selected
files are skipped and counted. Other datasets skip all links. Review
the counts and any platform-specific dependencies before a cutover.

## Follow changes continuously

Expand a dataset and turn on **Continuous replication**. Save the change
and wait for a confirmed recovery set. The switch is off by default,
including for newly discovered add-on datasets. The choice is local to the
standalone primary. The command `replication snapshot` remains a one-time copy.

| Source | How changes reach the receiver |
|---|---|
| SQLite in WAL mode | A built-in Litestream worker sends a base snapshot followed by compressed LTX files containing committed page changes. The settings page counts SQLite streams in the last confirmed point. |
| SQLite in rollback journal mode | File notifications trigger consistent database snapshots. The original journal mode stays in place. |
| Files, logs, model weights, file-based collections and add-on data | LocalAI watches included directories recursively and batches changes for about one second. A new point reflects additions, edits, renames and deletions. Selection and inventory rules still apply. |
| Trusted publishers | A file change triggers a consistent bbolt read transaction. |
| S3 workspace blobs | LocalAI polls object membership every five seconds or at the selected interval if shorter. It downloads new content addresses and records deletions. |
| PostgreSQL | PostgreSQL streams the WAL to an operator-managed physical standby. LocalAI checks its flush position every five seconds or at the selected interval if shorter. A check can wait up to ten seconds for a slow standby. |

The **Rescan interval** catches missed notifications. Use it even on local
disks. Where the OS cannot watch the tree, LocalAI polls while retrying the
subscription. Continuous replication is asynchronous. Several writes can
share a point and an outage can delay publication. **Sync now** forces a
fresh scan. Keep using **Verify now** for a complete integrity check.

### SQLite and Litestream

Upgrade the receiver before enabling continuous SQLite replication. It must
understand the `sqlite-ltx` file kind. Earlier receivers can still accept
scheduled snapshots. No separate Litestream installation, service or network
listener is needed. One child of the LocalAI executable reads the WAL outside
the application's SQLite lock domain. The worker needs access to the source
database and its sidecars. [Litestream](https://litestream.io/how-it-works/)
creates `_litestream_seq` and `_litestream_lock` in each streamed database
and periodically checkpoints the WAL. Avoid running a second Litestream
worker on the same file. Allow room in the private `data/replication`
directory for the local LTX files and a staged copy. Keep WAL databases on
filesystems with reliable SQLite locking.

Every point names the complete list of LTX files needed to recover each
database. Points share unchanged chunks. The receiver checks transaction
order and reconstructs the requested position before checking its integrity
and attachment references. The outer file digest identifies the ordered
LTX plan. Each segment has its own byte digest. The worker compacts batches
of changes separately so a busy database can keep its original base. A
restart, policy change, database replacement or long delta chain can start
a new base snapshot. Allow for local disk space and CPU on the receiver
to rebuild and check the database at each new recovery point.
The previous recovery set stays available while the next one is prepared.
A restore produces a regular SQLite database with no dependency on a
running worker. Older points and pins remain usable.

With continuous replication off, changes at the top of an asset directory
still trigger a scan after a short quiet period. Scheduled scans catch
nested changes. The first inventory and manual syncs read every selected
and referenced file. Regular scans reuse the last in-memory file identity,
size and modification time for unchanged large blobs.
The receiver requests missing SHA-256 chunks only. Network interruptions can
leave reusable chunks, never a partially published file. Keep temporary
disk space available for standalone database copies and validation. Each
dataset manifest is limited to 32 MiB. Split very large file inventories
into smaller datasets if the manifest exceeds this limit.

## Consistency and verification

Each dataset is a consistency group. A point becomes visible only after the
receiver validates its manifest and bytes. It reconstructs SQLite snapshots,
runs an integrity check and validates declared attachment references and
hashes. For scheduled snapshots, SQLite reads committed state including
the WAL through `VACUUM INTO`. The receiver stores a standalone database
in 64 KiB chunks. This method reads the database again when it changes
and can change physical page positions. Use explicit primary keys for
persistent application IDs. Ordinary files and LTX segments use 4 MiB chunks.

The **recovery set** names the published point for each included dataset.
The receiver replaces that list atomically, so the default restore does not
mix retired data into a new selection. A required dataset needs an initial
point before the first set can be published. A previously confirmed point can
stay active during an outage. Optional datasets can join later. Check status
and the recovery report for gaps. There is no single transaction across
independent databases, external object stores and files. Quiesce writers and
take a final snapshot before a planned cutover, especially for add-ons with
background jobs or a file-based vector index.

A verification reads the stored bytes again. The default interval is 24 hours.
Set it to zero to disable periodic checks. A damaged chunk fails verification
and is quarantined so the next transfer can repair it. Restores repeat the
same checks. The receiver parses runtime settings with its local settings
type. Protocol, source version, format and dataset version travel separately.
A known validator refuses an unsupported version. Unknown application formats
can pass file integrity checks without proving that a particular application
version can open them. Rehearse a restore with the exact target version before
an upgrade or downgrade.

For PostgreSQL, set `--replication-postgres-standby` to the standby's
`application_name`. For a separate PostgreSQL collection store, use
`--replication-collection-standby`. The database login needs visibility of
`pg_stat_replication`. The check expects one matching streaming standby to
confirm the sampled primary flush position within ten seconds. Set up, back
up and restore those databases separately. LocalAI does not create replication
slots, change transaction settings or promote a database. S3 workspace blobs
are verified against their content addresses and restored under
`data/chats/blobs`. Scheduled scans list the object keys and reuse verified
hashes for existing blobs. Sync and verify read the objects again. Reconfigure or repopulate external storage before serving.

## Pause writes during an outage

Enable **Pause writes when a required copy falls behind** and set the grace
period in seconds (default 900). A required copy that fails, disappears or
stops reporting can pause new writes across the instance. A discovery or
publication failure can also pause writes. Timers survive a restart. With
zero grace the first required copy must succeed before writes start.
An inventory cannot be required.

The primary rejects new mutating HTTP requests and inference with HTTP 503,
`replication_overdue` and `Retry-After`. Administrators can still sign in,
change the policy and retry. Reads remain available. Chat scheduling and
add-on dispatch also check admission. Once the required copies catch up,
admission resumes. A removed required dataset stays visible until it returns
or an administrator turns it off.

This is an asynchronous admission policy. In-flight requests, internal
maintenance and independent processes may still write. The grace period
allows changes before an outage stops new requests. A successful API write
does not guarantee that the receiver already has it.

## One-time backup

For a private copy of the instance or a stopped primary, run a single sync
with the real source paths. Include every directory you want represented in
the new set. Use a separate receiver root for a partial rehearsal. The command
uses its own policy map and does not start the application.

```sh
local-ai replication snapshot --url https://replica.example.org:9097 \
  --token-file /private/pair.key --data-path /srv/localai/data \
  --configuration /srv/localai/configuration --models /srv/localai/models \
  --content /srv/localai/outputs --policies /private/policies.json
```

Other optional paths are `--database` for a SQLite file, `--uploads`,
`--backends`, `--collections`, `--collection-db` and `--addons` for a custom
add-on owner directory. Supply a JSON object to override default policies.
Omit `--policies` for the defaults.

```json
{
  "core.models": {
    "mode": "selected",
    "paths": ["private/model.gguf"],
    "interval_seconds": 3600,
    "retention_days": 30,
    "required": true
  }
}
```

An offline snapshot sees local files only. A running owner may hold an
exclusive database lock. Use the in-process scheduler for live backups.

## Retain history and restore

The receiver keeps the current set, pinned points and unexpired history.
Ordinary history defaults to 30 days. Logs and telemetry default to 7 days
when enabled. Zero days keeps history indefinitely. The receiver's own
`--minimum-days` defaults to 7. The longer period wins. A superseded copy
gets its recovery window from replacement. History lifetime applies to
recovery points, not individual rows inside a live database or log. Configure
source retention and rotation too. Pruning runs hourly. Shared chunks are
reclaimed only after the last retained reference disappears, with a 24-hour
safety window for new uploads.

List recovery points on the receiver. Use `--current` to see which points
belong to the published set. An individual point can be newer than the
published set after an interrupted sync. Stop the receiver before offline
verification, pinning, pruning or restoring. Use a **new directory**.

```sh
local-ai replication list --root /private/replica
local-ai replication list --root /private/replica --current
local-ai replication verify --root /private/replica --dataset core.state
local-ai replication pin --root /private/replica --dataset core.state
local-ai replication restore --root /private/replica --into /private/drill
```

`verify` and `pin` accept `--id` for an earlier point. Use `pin --release`
to remove a pin. Run `replication prune` with the same retention floor as
the receiver to collect expired history manually. The primary has no delete,
prune or restore operation on the receiver.

By default a restore uses the published set. For a partial restore, repeat
`--point dataset=receipt` for every dependency. A bare dataset selects its
latest individual point. For example, an add-on needs `core.addons` and a
child group needs its parent add-on. Review `recovery.json`, the hidden
per-dataset manifests and, for a complete restore, `recovery-set.json`.
Confirm external databases, referenced assets and skipped links separately.

Restore under a private parent with space for the reassembled files. Map
`data`, `configuration`, `content`, `uploads`, `models` and `backends` to
the corresponding startup paths. An external SQLite file appears under
`database`. Custom collection paths appear under `collections-state` and
`collections-db`. A custom add-on owner root is restored under
`data/addons`. Supply environment settings, external credentials and
certificates again. Pairing secrets and coordinator progress stay on the
source. Check add-on versions, executable architecture, permissions and
grants before starting anything.

The restore command never starts a recovered executable. Test the copy
on an isolated network. Stop or fence the old primary and its jobs before
giving the recovered instance production access. Promotion is manual.

## Optional application traffic

On `replication serve`, `--primary-url https://primary.example.org` forwards
ordinary application requests, including writes, inference and reads that
depend on account permissions. The receiver serves matching immutable UI
assets locally. Unknown asset versions fall back to the primary. Protect this
listener like the primary itself and configure trusted proxy settings there.

For an independent, read-only list of **all** top-level configured model names,
create a second secret with `replication init` and pass it to the receiver with
`--catalog-token-file`. That bearer token allows only `GET /v1/models` and
`GET /models` without query parameters. It has no user filters. The response
identifies the active copy in `LocalAI-Replica-Point` and works while the
primary is down. The catalog does not guarantee inference availability.
No client presenting a receiver token can use it for application writes.

## Register a dataset

An installed add-on can declare [replication datasets]({{% relref "/addons/contract-reference/manifest#replication-datasets" %}})
without access to the receiver or its credentials. Put files and the
database that references them in the same dataset. The owner discovers
new groups on the next refresh or manual sync.

For a Go subsystem, use `core/services/replication`. Pass providers to
`Application.StartReplication` or use `Local.Extra` with a custom
coordinator. A provider has two required methods.

- `Dataset` returns a stable ID, format and version, supported modes,
  default policy and dependencies. A recovery set must contain all the
  dependencies of every included point. Give each provider its own
  relative restore paths.
- `Capture` writes a consistent export to the supplied `Writer`. Call
  `Add` serially with a relative path, kind, file mode and reader. Use
  `Inventory` for deliberately omitted files. Honor cancellation and
  return an error if the group changes in a way that invalidates the
  export. Use `Tree` for ordinary directories and files.

Implement `RevisionSource` for a cheap indication of change. A revision
must cover every input, including database sidecars. A `ChangeSource`
may signal a rescan from `Subscribe` until its context is canceled.
Scheduled scans remain the fallback. With `continuous: true` a provider
without a subscription is polled at most five seconds apart when idle.
Use a tree's `CoreDB` or an add-on's database declarations to identify
managed SQLite files. Ordinary uploaded SQLite files stay opaque. Custom
primary-side validators that need standalone files continue to receive
snapshots. To monitor native replication, use
`External` and implement `Monitor.Check`. Return a non-sensitive position
only after the external system confirms durability.

A `Validator` can check a private reconstructed filesystem on the primary.
Register trusted receiver checks by format and version with
`Store.RegisterValidator`. A `Reference` exists in the manifest only.
Check for `Link` entries, skipped links and references accordingly. The receiver never runs
validator code supplied over the wire. The routing envelope and file
manifest are separate types. The current protocol sends readable data
to the paired receiver and requires that host to be trusted.

## Administration API

| Method and route | Purpose |
|---|---|
| `GET /api/replication` | Read dataset policies, progress, activation time and the write block |
| `GET /api/replication/history?dataset=core.state` | List up to 250 recent points for one dataset |
| `POST /api/replication/run` | Queue `{"action":"sync"}` or `{"action":"verify"}` |
| `PUT /api/replication` | Save `settings` and the last observed `revision` from the administrator's own browser tab |

Set `settings.policies[dataset].continuous` to `true` to follow changes.
The last confirmed receipt includes `sqlite_streams` when it contains
Litestream databases. All four routes require administrator access. A stale settings revision
returns HTTP 409. LocalAI Assistant exposes `replication_status` and
`run_replication`. Policy changes remain in the administrator's browser.
