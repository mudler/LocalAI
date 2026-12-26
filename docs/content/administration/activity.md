+++
disableToc = false
title = "Changes"
description = "See what can be updated, what runs and what changed, and cancel or retry installs from the WebUI"
weight = 60
aliases = ["/features/activity/"]
+++

Model installs, backend installs, updates, removals and cluster staging all run
in the background. The **Changes** page (**Admin → Changes**, `/app/changes`)
is the one place for them. It has three tabs:

- **Available**: what can be updated. See
  [the Changes page of the backends]({{% relref "/models/backends#the-changes-page" %}}).
- **Running**: what runs or waits now.
- **History**: what changed, by day.

The **Activity** tab of the notification panel is a short view of the same
operations, on every page. Both are admin-only.

To see models currently loaded for inference, open **Home** (`/app`) and find
the machine widget under the message box. It shows the memory in use and lists
each loaded model and its backend, with **Stop all** under the list. Select a
model to open its logs, or use the menu at the end of its row for **Edit
configuration**, **Logs** and **Stop model**. In distributed mode the widget
shows the healthy and total nodes and the memory of each node, and each loaded
model names the nodes that hold it: select a node to open its page, or **All
nodes** to open the node list. Only an administrator gets the widget.
A loaded model can be idle; Changes reports management jobs rather than whether
a model is resident or generating output.

## The Activity tab

The **Notifications** entry in the sidebar (the bell in the header on a phone)
opens the notification panel. For an administrator the panel has two tabs,
**Notifications** and **Activity**. Everyone else sees the panel without tabs,
as before. When authentication is off, everyone is an administrator.

The panel opens on **Activity** while something is running, queued or failed,
and on **Notifications** otherwise. A tab you pick stays picked while the panel
is open. The tab has three sections, each shown only when it has something in
it:

- **Needs attention**: failed operations, kept until you dismiss them. Each row
  shows the reason, with **Retry** and **Dismiss**.
- **In progress**: one row for each running or queued operation. A row has a
  progress ring, the title (`Installing qwen3-4b`, `Updating llama-cpp`,
  `Removing whisper`), one detail line, a thin bar with the percentage, and
  **Cancel**. A queued operation says `Waiting`. The detail line joins what the
  operation reports, for example `Node 3 of 5 · Downloading · 1.2 GB / 1.9 GB ·
  48 MB/s`: the node a fan-out install has reached, the phase (`Resolving
  files`, `Downloading`, `Verifying`, `Finalizing`, `Saving configuration`),
  the bytes and the speed. A part the operation does not report is left out.
- **Recent**: operations that finished successfully in the last day, newest
  first, at most five, each with how long ago it finished (`Installed qwen3-4b`,
  `Updated llama-cpp`, `Removed whisper`). A fast install shows here, so it does
  not vanish before you see it. A cancelled operation, and a failure you
  dismissed, are not listed. **History** on the Changes page keeps them. The
  end of an operation is also one item in the **Notifications** tab (see below).

**See all changes** at the bottom opens the **Running** tab of the Changes page. The tab scrolls
inside the panel when it is long.

The sidebar entry shows the operations too. While operations run, the icon sits
in a small ring that fills with the average progress of the running operations,
and it turns while only queued operations wait. If an operation failed, the ring
is red and has a dot. The number badge counts unread notifications only;
operations never change it. With nothing running or failed, the entry looks as
it always did.

**Retry** and **Cancel** behave as on the Changes page (see below). The **Cancel**
wait of 8 seconds applies here too, with the same **Undo** toast. Closing the
panel sends a cancel that is still waiting, as leaving the page does; changing
tab does not.

When an install, removal or upgrade of a model or backend that you started
reaches its end (completed, failed or cancelled), every administrator also gets
one item in the **Notifications** tab, for example `Model qwen3-4b installed` or
`Backend whisper: install failed` with the reason. The item is written once for
each operation, by the frontend that ran it, and it is also pushed to a
subscribed browser. It is not sent to a Telegram or Slack chat. The automatic
update passes are not operations in this sense: they write their own result item
(see [Updates in the inbox]({{% relref "/models/backends#updates-in-the-inbox" %}})). A model upgrade writes its own end item (see [Model updates]({{% relref "/models/model-updates#where-you-see-it" %}})).

The notification list does not depend on the chats: it works with the chats on
or off. Only when the server has no notification center at all (its store could
not start) does an administrator get the entry named **Activity** instead, while
an operation runs or failed, shortly after one finished, and for the rest of the
visit once one has been seen. It opens the Activity tab alone, with no
notification list, filters or browser-notification switch. Anyone else, and an
administrator with nothing to show, sees no entry; use the Changes page.

## The Changes page

The address holds the tab and the filters, so you can bookmark or share a view:

| Address | What it opens |
| --- | --- |
| `/app/changes` | **Available** |
| `/app/changes?tab=running` | **Running** |
| `/app/changes?tab=history` | **History**. `kind=backend`, `model` or `addon`, `who=person` or `auto`, and `problems=1` set the filters. |
| `/app/changes?run=<id>` | One update run: in **Running** while it runs, then in **History**. |

The old addresses `/app/updates` and `/app/activity` lead here and keep their
parameters.

### Running

An update run is one row, with who started it, its progress and its items (see
[Review and update run]({{% relref "/models/backends#review-and-update-run" %}})).
Each other operation is a row of its own, which names what is being done and to
what. A percentage and progress bar appear only once the operation is running
and has reported progress, so a queued operation and a removal show none.
Artifact-backed gallery models also report the phase, downloaded and total
bytes, and an estimate of the time left once enough of the transfer has been
observed to work one out. Every backend install, and every gallery model that
lists its files directly, reports no phase and no byte counters; those cards
show the installer's own status line instead, which names the file being
fetched and its size.

Closing the page does not stop the work. A change that ends moves to
**History**.

An install that involves workers shows a per-node list, with one row per
worker:

- a status pill: **Queued**, **Downloading**, **Worker busy**, **Done** or
  **Failed**;
- the file being transferred, with current/total bytes and a percentage;
- any error the worker returned.

An install that fans out to more than one worker also carries an **N nodes**
tag and a toggle over the list. Lists of up to four nodes start expanded, longer
ones start collapsed behind **Show N nodes**, and the toggle reads **Hide
per-node detail** while the list is open.

**Worker busy** means the worker took longer than `--backend-install-timeout`
to acknowledge but is most likely still working. It clears on its own when the
worker finishes.

### History

What ended, newest first, grouped by day. An update run is one entry that opens
to show its items. Each entry says what changed, when it ended, how long it took
and the outcome: done, failed, rolled back, not confirmed, skipped or cancelled.
An update run also says who started it (a person, or **Automatic**) and the
versions. For a single install or removal the server does not record these, so
the entry leaves them out.

A line at the top counts the changes of the last 7 days. An update run of three
backends counts as three changes.

- **Needs you** is above the days. It has the operations that failed and that
  nobody has answered yet, each with the error, **Retry** and **Dismiss**.
  Cluster staging never appears here: a staging job reports no error to the
  page, so a staging failure has to be read from the logs.
- **Retry** on an entry runs a failed install or update again. On an update run
  it is **Retry failed**, and runs again only the items that can be tried again.
- **Start again** on a cancelled install installs the same target again: a
  download that was paused continues where it stopped, and one that was
  cancelled starts over. The server does not record which of the two it was. A
  cancelled removal has no such button.

The filters are the kind (**All**, **Backends**, **Models**, **Add-ons**), who
(**Anyone**, **People**, **Automatic**) and **Only problems**. **People** and
**Automatic** list update runs only.

Cluster staging is not recorded, so a staging run leaves no entry. A model that
did not load is not a change: it is on the
[Overview]({{% relref "/administration/overview" %}}) and in the logs.

## Cancelling, retrying and dismissing

These are on the operation rows. **Pause**, **Cancel**, **Retry** and
**Dismiss** are labelled buttons. The Activity tab has **Cancel**, **Retry**
and **Dismiss**; **Pause** is on the Changes page and on the Overview. The Backends page also shows the
progress of a backend install in the backend's own row, with its **Cancel**.

- **Pause** stops a running download and keeps the bytes already fetched, so
  installing the same model or backend again continues from there.
- **Cancel** is offered while an operation is queued, whatever it is, and while
  an install is running. It is not offered once a removal has started: a
  removal in progress cannot be interrupted, so the window to call one off is
  the queue, before a worker picks it up. Cancelling there stops it before
  anything is touched. For artifact-backed gallery models, cancelling an active
  download leaves its partial files in place so a later install resumes rather
  than starting over. A cancelled operation leaves **Running**
  and appears in **History** as cancelled.

  **Cancel waits for 8 seconds before it is sent.** The row says "Cancelling
  unless you undo" and a toast offers **Undo**. The server cannot take a cancel
  back, so the wait in the browser is the whole undo: while it runs nothing has
  been stopped and the download carries on. Closing the toast cancels at once,
  asking to cancel a second download ends the first one's wait, and leaving the
  page sends a cancel that is still waiting. A job that finishes during the wait
  is left alone.
- **Retry** is offered on a failed install or update. It acknowledges the
  failure, which moves it to its day in **History**, and starts the same work again: an
  install again, or an update again for a failed backend update (on one node,
  for a node-scoped one). It is not offered on a failed removal, which is not
  restarted by reinstalling, or on a failed staging job.
- **Dismiss** acknowledges the failure without
  retrying. The operation moves to its day in **History** as failed; it is not
  deleted.

{{% callout style="note" %}}
Retrying a model that was installed with an explicit `variant` reinstalls it
with automatic variant selection, because the variant is not carried on the
operation. If you pinned a build, reinstall it from the Models page or the API
with the `variant` you want rather than using **Retry**. See
[Model Gallery]({{% relref "/models" %}}) for variants.
{{% /callout %}}

## What the server keeps

- **Update runs** are kept for 30 days, the newest 200, also after a restart and
  after you dismiss their result (see
  [Upgrade runs]({{% relref "/models/upgrade-runs" %}})).
- **Single installs and removals**: the last 50, without who did them or the
  version. On a standalone server they are in memory, so a restart loses them.
  In [distributed mode]({{% relref "/administration/distributed-mode" %}}) they
  are in PostgreSQL: it is the same record on every replica and it survives
  restarts.

The page has no button that empties the history. The API can empty the record of
the single operations (see below).

## The sidebar count

The **Admin** entry in the sidebar carries a badge whenever something is in
flight, showing how many operations are running or queued. If any failure is
waiting to be acknowledged, the badge turns red and counts the failures
instead, so the number always reports the thing that most wants your attention.

## API

Both surfaces are backed by these endpoints. All of them are admin-only when
[authentication]({{% relref "/administration/authentication" %}}) is enabled.

| Method   | Path                             | Description                                                              |
| -------- | -------------------------------- | ------------------------------------------------------------------------ |
| `GET`    | `/api/operations`                | Running, queued and failed operations, least advanced first. `taskType` is `installation`, `upgrade`, `deletion` or `staging`. |
| `POST`   | `/api/operations/{jobID}/cancel` | Cancel a queued operation, or a running install. Not a running removal.  |
| `POST`   | `/api/operations/{jobID}/pause`  | Pause a queued operation or running download and preserve partial data.  |
| `POST`   | `/api/operations/{jobID}/dismiss`| Acknowledge a failed operation and move it into the record.               |
| `GET`    | `/api/operations/history`        | List finished operations, newest first.                                   |
| `DELETE` | `/api/operations/history`        | Clear the record. Live operations are untouched.                          |

Pausing preserves the download's `.partial` file. Start the same model or
backend installation again to resume from the saved bytes when the origin
supports HTTP Range requests. Cancelling intentionally discards partial data.

Both `GET` endpoints wrap their list in an `operations` key rather than
returning a bare array:

```bash
# What has finished
curl http://localhost:8080/api/operations/history \
  -H "Authorization: Bearer <admin-key>"
```

```json
{
  "operations": [
    {
      "id": "localai@qwen3-4b",
      "name": "qwen3-4b",
      "jobID": "6f1b0c2e-...",
      "isBackend": false,
      "taskType": "installation",
      "outcome": "completed",
      "startedAt": "2026-07-27T10:02:11.482913574Z",
      "finishedAt": "2026-07-27T10:03:23.117402881Z"
    }
  ]
}
```

`nodeID` is present when the operation was scoped to a worker, and `error`
when the `outcome` is `failed`. The `outcome` is one of `completed`, `failed`
or `cancelled`. The `taskType` is `installation`, `deletion` or, for a backend
update, `upgrade`.

```bash
# Forget the record
curl -X DELETE http://localhost:8080/api/operations/history \
  -H "Authorization: Bearer <admin-key>"
```

The `DELETE` answers `500` with an `error` if the record could not be cleared,
which in distributed mode means the rows are still there. It never reports
success on a record it did not clear.
