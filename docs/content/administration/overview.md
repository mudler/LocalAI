+++
title = "Admin overview"
weight = 20
aliases = ["/operations/overview/"]
description = "The Overview page of the Admin section shows if anything is wrong with your LocalAI instance."
keywords = ["operate","admin","monitoring"]
+++

**Admin → Overview** (`/app/operate`) is the front door to the Admin section. It
answers one question, is anything wrong, without you having to open four other
pages.

The page opens with its scope (**Single node** or **Cluster, 4 nodes**) and one
sentence: **Everything is running.** or **2 things need you.** On a new
installation, with no backend, no model and nothing loaded, it says **Nothing is
running yet.** and offers **Install a backend** and **Browse models**.

## Needs you

The first card lists only things that want a decision, most urgent first. Each
row has the button that deals with it:

- a worker that is not answering, with **Open worker**
- a model whose last load failed, with **Open log**, **Try again** and
  **Dismiss**. On a cluster the row says on how many workers it fails.
  **Try again** is not there while another worker has the model loaded: the
  cluster tries the failed worker again when it needs one more copy.
  The row gives the same likely reason as the log page
- a model whose backend crashed, with **Open log**, **Load again** and
  **Dismiss**. The row says how the process ended. It is there while nothing runs
  in place of the crashed process, and also when the model crashed three times or
  more in the last hour. A crash that ended a load is told by the failed load, and
  a stop by LocalAI is not a crash. See
  [How a process ended]({{% relref "/models/backends#how-a-process-ended" %}})
- an operation that failed, with **Retry** and **Dismiss**
- an update run in which an update did not finish, with **Review**, which opens
  the run in the History of Changes, and **Dismiss**
- an add-on update that asks for new access, with **Review**
- sign-ups waiting for approval (with sign-in on), with **Approve** (or
  **Approve all** for several) and **Review**

Updates that can start are not a problem, so they are not here (see
[Happening now](#happening-now)).

**Retry** installs the failed model or backend again, after moving the failure
into the [History]({{% relref "/administration/activity#history" %}}) of
Changes, and **Dismiss** moves it there without retrying.
A failed load leaves the list when the model loads, or when you dismiss it.
**Dismiss** hides it for every administrator until the model fails again.
**Approve** activates the people who signed up, with the same call the Users
page makes. When nothing needs you the card says so in one line. There is no
green panel: a status page that shouts when everything is fine teaches you to
stop reading it.

The count on the **Overview** item of the sidebar is the number of rows in this
card.

## Happening now

The running update run and the other operations, with their progress, **Cancel**,
and **Pause** for a single install. **See running** opens the
[Running tab]({{% relref "/administration/activity#running" %}}) of Changes.
Below is one quiet line for the updates that can start: which ones install
automatically and which ones wait for you. **See updates** opens Changes and
starts nothing.

## The cards

Then come up to three cards. A part whose data could not be read says so.

- **Models** shows how many models are loaded and installed, and names the
  loaded ones.
- **Cluster** (distributed mode) shows how many workers are online, how many
  requests are in flight, and a memory meter for each worker, with the free
  space of the models disk. On a single install the card is **This machine**:
  the GPU memory, the system memory and the free space of the models disk.
- **Traffic** shows the requests, the share that failed and the p95 latency of
  the last 24 hours, counted server-side by `GET /api/traces/summary`, with a
  bar for each time bucket. It links to **Usage**.

## Recent changes

The last five changes, with who made them and the outcome when the server knows
it. **All changes** opens the
[History]({{% relref "/administration/activity#history" %}}).

The traffic figures come from one call:

```bash
curl http://localhost:8080/api/traces/summary?hours=24 \
  -H "Authorization: Bearer <admin-key>"
```

```json
{
  "total": 18402,
  "errors": 37,
  "p95_ms": 842,
  "window_hours": 24,
  "buckets": [{ "start": "2026-08-02T09:00:00Z", "count": 1520, "errors": 3 }]
}
```

`hours` defaults to 24 and is capped at 168. Only 5xx responses and transport
errors count as failures. A 4xx means the caller got the request wrong, so it
says nothing about the installation. `p95_ms` is a nearest-rank percentile, not
the slowest request. The endpoint exists so a dashboard wanting three numbers
does not fetch the whole trace list to count it. An installation that has
recorded nothing says so rather than showing zeroes dressed as telemetry.

The page polls every 15 seconds while it is open, and asks for nothing on other
pages.

## This machine

On a single-node install, **Admin → This machine** (`/app/nodes`) shows the
host and everything loaded on it. This includes an install that
[accepts workers]({{% relref "/administration/worker-pool" %}}) and has none yet:
the sidebar entry reads **Workers**, the page shows this machine, and **Add
worker** adds the first one. When a worker joins, the page lists the workers,
and **This machine** is the first row of that list and opens this view. It has
the columns of a worker, but you cannot select, drain or remove it. A frontend
in [distributed mode]({{% relref "/administration/distributed-mode" %}}) is not a
worker and has no row: **This controller** above the list opens its own memory,
disk and CPU readings. The **History** tab of **Workers** charts the memory in use
across the machines since you opened Administration. The page of this machine
also charts its CPU share since you opened that page. The page shows:

- **GPU memory** as one bar, with what is free and a note that the next model
  must fit in that, or a loaded model has to be stopped first. With several GPUs
  each one gets its own line. A host without a GPU says so instead of drawing
  an empty bar.
- **Models in host memory**: one bar split by running model, so you can see
  which model is holding memory. LocalAI reports the resident memory of each
  backend process, not the GPU memory of each model, so the split is of host
  RAM and no model is shown with a GPU size.
- **The machine**: VRAM, RAM, CPU and the models disk, each with a bar, a
  percentage and what is left. A reading the host does not report is shown as
  "No data", never as zero.
- **Running models**: tokens per second and median time to first token, search,
  sort by memory, CPU or uptime, open a model's logs, or stop it. Stopping asks for confirmation; the model loads again on
  its next request.

The page polls `GET /system` and `GET /api/resources` every five seconds. The
per-model readings come from the `process` block of
[`GET /system`]({{% relref "/reference/system-info" %}}); the host CPU and disk
readings come from the `cpu` and `disk` fields of `GET /api/resources`.

**Live readings** shows the total output, output per stream, number of streams generating now, and prompt processing speed.
The rates cover the last 10 seconds. Focus the chart and use the arrow keys to inspect the last minute.
A dash means no reading. See [how Workers calculates each rate]({{% relref "/administration/distributed-mode#throughput-latency-power-and-gpu-telemetry" %}}).

The current sample comes from `telemetry.live` in `GET /api/resources` and each model's `live` object in `GET /system`.
`GET /api/resources/history?window=1h` returns the last minute of live samples separately from the 30-second history points.
The four history charts show output while generating, GPU use, memory, and GPU power.

**1h, 6h, 24h and 7d** choose the time that the four charts cover, with a
summary under each: average rate, the rate that 95% of requests beat and total
tokens; median and 95th percentile of the time to first token; average and peak
of GPU use and memory; average power and energy. The **History** tab shows one
bar for each day for tokens, rate, time to first token and GPU energy, over 7,
30 or 90 days, and the last 7 days against the 7 before. The 30 second points of
the last hour are in memory; the longer windows and the days are
[stored]({{% relref "/administration/distributed-mode#stored-history" %}}) in
the account database, or in `worker_history.db` under the data path when there
is none. `GET /api/resources/history/daily?days=30` returns the days of this
machine.

**Add a machine** reveals the command to start LocalAI in distributed mode, and
a link to the steps for adding a worker. Once distributed mode is on, the same
route becomes the Workers page and the **Server** group of the sidebar is named
**Cluster**.

Models and backends no longer live under a nested Host page. Use **Models →
Installed** for model runtime and configuration actions, and **Admin →
Backends** (Installed view) for installed backend actions. The overview links into
those pages rather than duplicating their inventories.

Old `/app/manage` bookmarks remain supported. They redirect with replace
semantics to the matching Installed Models or Installed Backends view while
preserving legacy search, filter, selection, variant, and development flags.

## The Administration sidebar

Click **Administration** in the sidebar and the sidebar changes: a **LocalAI**
link at the top leads back, and the pages of the Admin section are listed in
groups. There is no tab bar over the pages. The group that holds the page you
are on is always open, and a breadcrumb above the page title says where you are.

- **Overview** (this page) and **Changes** (updates, running operations and
  history, see [Changes]({{% relref "/administration/activity" %}})), without a
  heading. **Notifications** opens the notification panel.
- **Server** (single install): **This machine**, **Backends**, **Failover**,
  **Logs** and **Sharing**.
- **Cluster** (the same group with distributed mode on): **Workers**,
  **Placement**, **Backends**, **Logs** and **Sharing**. **Placement** is one
  page with two views, **Rules** and **Failover**. An old `/app/failover`
  address opens the Failover view on a cluster.
- **Traffic** (folded until one of its pages is open): **Overview**, **Usage**,
  **Models**, **Traces**, **Middleware** and **Prometheus**.
- **Access**: **Users** and **API keys** (with authentication on) and **Chats of
  all users** (with Chats on).
- **Settings**, and an **API reference** link that opens the API documentation.

Every page keeps its own URL, and a page such as a worker's detail keeps its
item highlighted. A few items carry a live value: the number of things that need
you on **Overview**, the updates that need a person on **Changes**, workers on **Workers**, running models on **This machine**,
sign-ups waiting for approval on **Users**, and failed requests on the folded
**Traffic** group. On a tablet the sidebar is an icon rail, and on a phone it
is the menu drawer.

Press **Ctrl K** (**Cmd K** on a Mac), or click **Search** at the top of the
sidebar, to open the command palette on any Administration page. It finds
pages and, once you type, settings, users (with authentication on) and
workers (on a cluster). Use the arrow keys and **Enter**; **Escape** closes it.

Those values are **orientation, not an alarm**. The sidebar only shows them
while you are in the Admin section, so anything urgent also appears in the Needs
you row and on the badge on the **Administration** entry of the main sidebar,
which is always visible.
