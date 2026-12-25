# Workers without PostgreSQL: design

Status: in progress. Depends on #13983 (the `local_inference` setting).

## Goal

A single-machine LocalAI accepts workers without PostgreSQL and without NATS.
One `local-ai run` process, one SQLite file, and any number of
`local-ai worker` processes that join with a join token.

## Decisions (made, not open)

1. **Storage.** A SQLite file, one frontend only, and an in-process bus in
   place of NATS and of the PostgreSQL bus.
2. **Shape.** A worker pool beside the normal single-machine application. It is
   not distributed mode on SQLite: `--distributed` keeps its meaning and its
   requirements (accounts, PostgreSQL).
3. **Join tokens with authentication off.** Only a caller on the same machine
   may make a join token.

## Security floor

- A worker never registers and never serves without a secret.
- Nothing new listens, and no node route answers, unless the operator turns the
  pool on.
- An install that does not turn it on behaves as before. So does a distributed
  deployment with PostgreSQL and NATS.

## What the code already has

- **Transport.** A worker reaches the frontend over HTTP (register, heartbeat)
  and holds one outbound websocket to it, the tunnel
  (`GET /api/cluster/connect`). The frontend reaches the worker through that
  tunnel: control verbs, gRPC to the backends, file transfer on the bulk lane,
  logs. A frontend with no NATS server holds the tunnel route only. So workers
  need no NATS server and no inbound port, and the frontend needs no new
  listener: the tunnel is a route of the API port. No transport is added.
- **Join tokens.** `cluster.JoinTokenStore` already runs on SQLite. A token is
  stored as a hash, lasts 10 minutes and one use by default.
- **Node registry.** `nodes.NodeRegistry` already has a SQLite form for its
  leases and deadlines. Its specs run on a PostgreSQL container only, so
  nothing proves it.
- **Advisory locks.** On SQLite they are in-process locks. One frontend needs
  no more.
- **Routes.** The node, cluster and join routes exist on every install and
  answer 503 (or 404, 401) when the services behind them are absent.

## What is missing

| Piece | Today | Change |
|---|---|---|
| Proof that the registry works on SQLite | Specs need a container | `LOCALAI_TEST_DB=sqlite` runs the same specs on a SQLite file |
| Cluster settings on SQLite | `now()` in the upsert | Use the process clock on SQLite |
| Who holds a tunnel | `node_connections` table, PostgreSQL only by design (sequence, database clock, liveness join) | `tunnel.Ownership` interface; `cluster.LocalOwnership` keeps it in memory for one frontend |
| Broadcast bus | PostgreSQL LISTEN/NOTIFY floor, NATS optional | `carrier.LocalBus`, in-process, passes the broadcaster conformance suite |
| The services | Built only by `initDistributed` | `initWorkerPool` builds the subset that reaches workers |
| The secret of the data plane | Derived from `LOCALAI_REGISTRATION_TOKEN`; empty means open | Generated once, kept in a 0600 file in the data path |
| Join token with authentication off | Any caller is an admin | Loopback callers only |

The table of who holds a tunnel is not ported to SQLite. It exists so that
several replicas agree on an owner and measure a departure on one clock. One
process has nothing to agree on, and the record dies with the tunnels. The
refusals of `cluster.Registry` on SQLite stay as they are.

## The worker pool

`--accept-workers` (`LOCALAI_ACCEPT_WORKERS`) turns it on. It is refused
together with `--distributed`.

`initWorkerPool` opens `<data path>/workers.db` and builds: the join token
store, the cluster settings store, the node registry, the file manager (on the
filesystem store), the local ownership, the tunnel registry, the tunnel route
and the route table, the local bus and the broadcaster holder, the health
monitor, the smart router, the reconciler and the model cleanup. It builds no
membership, no peer link, no NATS runtime, no PostgreSQL bus and no shared
stores.

`Application.Workers()` returns the pool. `Application.Distributed()` stays nil,
so every gate on distributed mode keeps its single-machine branch: backends and
models install on this machine, chats, MCP, jobs and fine-tuning stay local.

The model loader gets the router of the pool behind the fused router of #13983.
`local_inference` is `auto` on an install that is not distributed: a load goes
to a worker when one can serve it, and runs on this machine when no worker
serves. A worker gets the backend and the model files from the frontend when
the router places a load on it.

The node routes, the tunnel route, the join token routes and the join scripts
get the services of the pool. Without the pool they answer as before.

### Secret

At the first start with the pool, the frontend makes 32 random bytes and writes
them to `<data path>/worker-pool-secret` (mode 0600). It is the registration
token of the pool unless `LOCALAI_REGISTRATION_TOKEN` is set. The data plane
token is derived from it, so the gRPC of a backend and the file routes of a
worker are never open. It is never in a setting, a log line or an API answer.

A registration must carry a join token, the registration token, or the own
credential of a node. A registration with no proof is refused on a pool
whatever the authentication setting is.

### Admitting a worker when authentication is off

Two steps admit a worker: a join token is made, and the worker that joined
with it is approved. With accounts, an admin does both, as in a cluster.
Without accounts every caller is an admin, so both routes
(`POST /api/cluster/join-tokens` and `POST /api/nodes/:id/approve`) take one
more check, `middleware.RequireLocalOperator`:

- The peer address of the TCP connection is a loopback address. No header is
  read to decide this.
- The request has no forwarding header (`Forwarded`, `X-Forwarded-*`,
  `X-Real-IP`, `Via` and the like). A reverse proxy on the same host makes every
  request look local; a request that says it was forwarded is refused, even
  when the proxy is trusted.
- The `Host` header names a loopback host. This stops DNS rebinding, where a
  page of another site reaches `127.0.0.1` under its own name.
- `Origin`, when present, is a loopback origin, and `Sec-Fetch-Site`, when
  present, is `same-origin` or `none`. This stops a cross-site request from a
  browser on the same machine.

A refusal is 403 and says how to do the step on the host. The check applies to
every join token and every approval, not only the first.

The paths from `pending` to a node that serves, and what covers each on a pool
with authentication off:

| Path | Cover |
|---|---|
| `POST /api/nodes/:id/approve` | The local operator check |
| A join token with `auto_approve` | The token is made behind the local operator check |
| The `join_auto_approve` setting (default of the above) | Only the cluster settings API writes it, and a pool answers 503 there |
| `--auto-approve-nodes` | A start option of the operator, not a request |
| Open registration approved at once | A pool has no open registration: a registration always needs a secret |
| Resume, drain, heartbeat, the health monitor | They refuse or skip a pending node, in every mode |
| A worker that stops and registers again | The approval is the `approved_at` record, not the status: a node with no approval stays `pending` |
| A registration under the name of an approved node | Without the credential of the node it is a new holder of the name, and it waits for approval |
| MCP tools and the LocalAI Assistant | No tool approves a node or makes a join token |

A reverse proxy that strips or does not add forwarding headers and rewrites
`Host` to a loopback name cannot be told from a local caller. The docs say to
turn on authentication before the API is published through a proxy.

## Limits

- One frontend. `workers.db` is opened by one process.
- A restart forgets which tunnels were held. Workers dial again within seconds.
- With a healthy worker, `auto` sends every load to the workers. "This machine
  first" needs the `preferred` placement that #13983 removed.
- Agent workers and P2P workers are not wired to the pool.
- Backend management from the UI targets this machine, not the workers. A
  worker installs a backend when a load is placed on it.

## Pull requests

Each is mergeable on its own and changes nothing for an existing install.

1. **Registry specs on SQLite.** The test switch, dialect-neutral spec helpers,
   the cluster settings fix, this document.
2. **Local carriers.** `tunnel.Ownership`, `cluster.LocalOwnership`,
   `carrier.LocalBus`, with specs. Nothing uses them yet.
3. **Local operator check.** `middleware.RequireLocalOperator` with specs for
   the proxy, DNS rebinding and cross-site cases. Nothing uses it yet.
4. **The pool.** The flag, `initWorkerPool`, the secret, the wiring of the
   loader and the routes, the docs, and a spec that registers a worker with a
   join token.
5. **UI** (later). The Add worker step on an install with the pool.

## Verification

- Go specs for each piece, red first, with no container.
- The nodes and cluster suites with `LOCALAI_TEST_DB=sqlite`.
- One real run: a frontend with SQLite and no PostgreSQL, one worker process on
  the same machine, a join token, a request served by the worker.

## Decisions

Decided by the maintainer:

- `--accept-workers` stays a flag. The pool does not start on the first join
  token.
- With authentication off, the approval of a pending worker is bound to this
  machine under the same rule as the join token.
- "This machine first" placement is left for later.
