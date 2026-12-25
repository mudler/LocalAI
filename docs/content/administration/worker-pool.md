+++
disableToc = false
title = "Workers on a single machine"
weight = 131
description = "Let a single-machine LocalAI accept workers, with no PostgreSQL and no NATS."
keywords = ["workers","worker pool","sqlite","join token","tunnel","single machine"]
devbuild = "install"
+++

A LocalAI that runs on one machine can accept **workers**: other LocalAI processes, on the same machine or on other machines, that load models for it. You need no PostgreSQL, no NATS and no accounts. This is the **worker pool**.

It is not [distributed mode]({{% relref "/administration/distributed-mode" %}}). Use distributed mode when you need several frontends, shared state between them, or workers on NATS or P2P. Use the worker pool when you have one LocalAI and you want to add the GPU of a second machine.

| | Worker pool | Distributed mode |
|---|---|---|
| Frontends | One | Several |
| Database | A SQLite file in the data path | PostgreSQL |
| NATS | Not used | Optional |
| Authentication | Optional | Required |
| How a worker connects | One WebSocket tunnel to the API port | NATS, WebSocket tunnel or P2P |
| Models and backends of the frontend | Stay on the frontend, as on any single install | Go to the workers |

## Turn it on

Start LocalAI with `--accept-workers` (or `LOCALAI_ACCEPT_WORKERS=true`):

```bash
local-ai run --accept-workers
```

The option is off by default. Without it, LocalAI has no worker registry, makes no secret, and the worker routes answer `404` or `503` as before. With it:

- LocalAI keeps the registry of the workers, the join tokens and the model placement in `workers.db`, a SQLite file in the data path (`--data-path`).
- LocalAI makes a secret at the first start and keeps it in `worker-pool-secret` in the data path, in a file that only its user can read. See [The secret of the pool](#the-secret-of-the-pool).
- No new port is opened. A worker connects to the API port of LocalAI and holds a WebSocket tunnel to it (`GET /api/cluster/connect`). LocalAI reaches the worker through that tunnel, so the worker needs no open port and can be behind NAT.

`--accept-workers` needs a data path, and it cannot be set together with `--distributed`.

## Add a worker

### In the WebUI

Open **Workers** and select **Add worker**. The page makes a join token, shows the command to run on the new machine with the token and the address of LocalAI filled in (an install script, `docker run`, Docker Compose, Kubernetes, or the plain `local-ai worker` form), and waits. The token is hidden on the page and is in the command only when you copy it. It is not kept in the browser. When the worker connects it appears on the page as `pending`. Select **Approve** to admit it.

The commands use the address you opened the page with. If you opened it at `http://127.0.0.1:8080`, the address works on that machine only. For a worker on another machine, replace it with an address of LocalAI that the worker can reach, or set `LOCALAI_BASE_URL`.

With authentication off, LocalAI makes a token and approves a worker only for a request made on its own machine (see [Who may admit a worker](#who-may-admit-a-worker)). If you open the page from another machine, the page shows the message of the server and the command to run on the LocalAI machine instead. When no worker is connected, the **Inference placement** setting also links to this page.

### With the API

1. On the machine that runs LocalAI, make a join token:

   ```bash
   curl -s -X POST http://127.0.0.1:8080/api/cluster/join-tokens \
     -H 'Content-Type: application/json' \
     -d '{"routes":["websocket"],"label":"gpu box"}'
   ```

   The answer holds the plain `token` once, and a ready-to-copy command for each way to run a worker. The token is good for 10 minutes and one worker. The commands use the address of the request, here `127.0.0.1`. For a worker on another machine, replace it with an address of LocalAI that the worker can reach, or set `LOCALAI_BASE_URL`. See [Join tokens]({{% relref "/administration/distributed-mode#join-tokens" %}}) for the options.

2. Start the worker with the address of LocalAI and the token:

   ```bash
   local-ai worker --register-to http://<address of LocalAI>:8080 \
     --routes websocket --join-token <token>
   ```

   The worker must reach the API port of LocalAI. Nothing has to reach the worker.

3. Approve the worker, on the machine that runs LocalAI. A worker that joins waits, with the status `pending`, until you approve it:

   ```bash
   curl -s http://127.0.0.1:8080/api/nodes                         # find the id
   curl -s -X POST http://127.0.0.1:8080/api/nodes/<id>/approve
   ```

   To skip this step for one token, make the token with `"auto_approve": true`. To skip it for every worker, start LocalAI with `--auto-approve-nodes`.

After it joined, the worker holds its own credential, so it needs no token when it restarts.

## Who may admit a worker

A worker that is admitted receives the requests of your users, so LocalAI is strict about the two steps that admit one: making a join token, and approving the worker that joined with it.

- **With authentication on**, an administrator does both, from any machine.
- **With authentication off**, every caller is an administrator. So `POST /api/cluster/join-tokens` and `POST /api/nodes/<id>/approve` are answered only for a request that was made **on the machine that runs LocalAI**. Every other request gets `403` with the command to run on that machine.

LocalAI decides that a request was made on its machine from the connection, never from a header:

- The peer address of the connection is a loopback address (`127.0.0.1`, `::1`).
- The request holds no forwarding header (`X-Forwarded-For`, `Forwarded`, `X-Real-IP` and the like). A reverse proxy on the same machine connects from a loopback address for every client, and such a header is the sign of a proxy. A forwarding header can only refuse a request. It can never allow one.
- The `Host` of the request is `localhost` or a loopback address. This refuses a public name that a proxy passes on, and a name that was pointed at your machine (DNS rebinding).
- A request from a browser comes from the LocalAI page itself, not from a page of another site (`Origin` and `Sec-Fetch-Site`).

If LocalAI is behind a reverse proxy that sets no forwarding header and rewrites `Host` to a loopback name, LocalAI cannot tell a proxied request from a local one. Do not run a worker pool with authentication off behind such a proxy: turn authentication on.

API keys (`LOCALAI_API_KEY`) without authentication do not change this rule. A request needs the key as usual, and must also be made on the machine.

Nothing else turns a worker that waits into one that serves. The approval is a record of the worker, apart from its status, so a worker that waits still waits after it stops and starts again, and a worker that joins again under the same name with a new join token waits for approval again (see [Node Approval]({{% relref "/administration/distributed-mode" %}}#node-approval)). A worker that waits is not given the token that the workers and this machine use between them, so it starts no file server and no backend until you approve it, and then starts by itself. Resume and drain refuse a worker that waits, and the pool has no setting that approves workers: `join_auto_approve` is part of the cluster settings API, which a pool does not serve. A token with `auto_approve` was made on the machine, and `--auto-approve-nodes` is a start option of the operator.

The other routes follow the normal admin rule, because they give no access to a new machine: the list of the tokens (`GET`), the revocation (`DELETE`), and the rest of the node management API (list, drain, remove, labels).

## The secret of the pool

A worker never registers and never serves without a secret:

- A registration must show a join token, the own credential of a worker that joined before, or the secret of the pool. A registration with none of them gets `401`, also with authentication off.
- LocalAI derives the token of the data plane from the secret of the pool. The gRPC of a backend on a worker and the file transfer to a worker need it. A pool has no state in which they are open.

The secret is 32 random bytes, made at the first start and kept in `<data path>/worker-pool-secret` (mode `0600`). You do not need to copy it anywhere: workers get what they need when they join. If you set `LOCALAI_REGISTRATION_TOKEN`, that value is the secret and no file is made.

If you delete the file, LocalAI makes a new secret at the next start, and the workers must join again.

## Where a model runs

LocalAI asks the pool first for every model load.

- **No worker is healthy:** the model loads on the LocalAI machine, as on any single install. A pool with no worker changes nothing for your models.
- **A worker is healthy:** the model loads on a worker. LocalAI sends the model files to the worker through the tunnel when the worker does not have them, and installs the backend on the worker.

This is the `local_inference` setting with the value `auto`, which is the default on an install that is not distributed. See [Local fallback on the frontend]({{% relref "/administration/distributed-mode#local-fallback-on-the-frontend" %}}) for the exact rule: a busy or full worker, a model that does not fit and a worker that failed to load do not move the model back to the LocalAI machine. With `--local-inference=disabled`, LocalAI never loads a model itself and answers `503` while no worker can.

LocalAI asks the pool on every request, not only at the first load. When a worker can serve a model that the LocalAI machine loaded, the next request goes to the worker, and LocalAI stops its own copy after the running calls end.

## Limits

- **One frontend.** Do not start two LocalAI processes on one data path. The tunnels and their bookkeeping are in the memory of one process.
- **WebSocket tunnel only.** Workers on NATS and workers over P2P need distributed mode.
- **No cluster settings API.** `GET` and `PUT /api/cluster/settings` answer `503`. Use `auto_approve` on a token in place of the `join_auto_approve` setting.
- **Backend workers only.** Agent workers and chat workers need distributed mode.
- **After a restart of LocalAI**, the workers connect again by themselves. Until a worker is back, its models are not reachable.
