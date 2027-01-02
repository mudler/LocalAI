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
| `/app/changes?tab=history` | **History**. `kind=backend`, `model` or `addon`, `who=person`, `assistant`, `api_key`, `auto` or `addon`, and `problems=1` set the filters. |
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

A model install that you pause stays in this list, after what runs, with
**Resume** and **Cancel**. It stays there also after a restart (see
[Pause and resume](#pause-and-resume)).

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
It also says who asked for it and the version, when the server knows them:

- a person, by name when the server has accounts;
- **Assistant**: a tool call of the [LocalAI Assistant]({{% relref "/features/chats-and-agents/localai-assistant" %}}), with the name of the person who chatted;
- **API key**: a request with a key instead of a browser session, with the name of the owner of the key when it has one;
- **Automatic**: a scheduled update or cleanup of the server;
- **Add-on**: an add-on that installed something for itself.

The version is the one the gallery or the installed copy names. Many models have
none, and the entry then leaves it out. In a cluster the version of a backend
that picks its build for the hardware is not known either. Entries from before LocalAI recorded
this have no name and no version.

A line at the top counts the changes of the last 7 days. An update run of three
backends counts as three changes.

- **Needs you** is above the days. It has the operations that failed and that
  nobody has answered yet, each with the error, **Retry** and **Dismiss**.
  Cluster staging never appears here: a staging job reports no error to the
  page, so a staging failure has to be read from the logs.
- **Retry** on an entry runs a failed install or update again. On an update run
  it is **Retry failed**, and runs again only the items that can be tried again.
- **Start again** on a cancelled install installs the same target again. A
  cancelled removal has no such button, and neither has a model that was
  imported: no gallery lists it, so import it again.

#### Roll back

LocalAI keeps the version that an update replaces: one previous version of each
backend and each model. **Roll back** is on the entry of that update. It goes
back to the version from before it.

The button is only on an entry that the server can undo now. The server decides
that each time the page reads the list. An older update of the same backend or
model has no button, because only the last replaced version is kept. Neither
have add-ons (their update has its own backup), installs and removals.

A dialog says what happens before anything starts:

- the version that comes back;
- for a model, the size of the files that must be downloaded again, if any, and
  whether edits that you made to its settings after the update are undone;
- on a cluster, the nodes that keep the version they have, each with the reason.

A roll back is a change of its own in the history, with who did it. The kept
version is checked first: a backend must start, a model must load. If the check
fails, the current version stays and the entry says why. The version that the
roll back replaced is then the kept one, so **Undo roll back** is on the entry
of the roll back.

After a roll back the backend or model is **on hold**: automatic updates skip
it, and so does **Update N ready**. It stays on hold until you update it from its
own row under **Available**, or press **Release hold** there. The confirmation of
the update says that it ends the hold. An undo ends the hold too.

**Previous versions**, at the end of the tab, shows how many versions are kept
and the disk space they use. **Show them** lists each one, also the ones that
cannot be put back now with the reason, and **Delete** or **Delete all** frees
the space. The switch turns keeping off. Off means that the next update keeps
nothing; it does not delete what is kept already. It is the setting
`keep_previous_versions` (`--keep-previous-versions`, on by default).

What is kept, and when a roll back is not possible, is different for each kind.
See [backends]({{% relref "/models/backends#going-back-to-the-previous-build" %}})
and [models]({{% relref "/models/model-updates#going-back-to-the-previous-version" %}}).

The filters are the kind (**All**, **Backends**, **Models**, **Add-ons**), who
(**Anyone**, **People**, **Assistant**, **API key**, **Automatic**, **Add-on**)
and **Only problems**. A filter by who leaves out the entries that do not say who.

Cluster staging is not recorded, so a staging run leaves no entry. A model that
did not load is not a change: it is on the
[Overview]({{% relref "/administration/overview" %}}) and in the logs.

## Cancelling, retrying and dismissing

These are on the operation rows. **Pause**, **Cancel**, **Retry** and
**Dismiss** are labelled buttons. The Activity tab in the notification inbox
also shows **Pause** for an eligible model install. The Backends page shows
the progress of a backend install in its own row, with **Cancel**.

- **Pause** stops an eligible model download and keeps the bytes already
  fetched. Use **Resume** to continue the same install.
- **Cancel** is offered while an operation is queued, whatever it is, and while
  an install is running. It is not offered once a removal has started: a
  removal in progress cannot be interrupted, so the window to call one off is
  the queue, before a worker picks it up. Cancelling there stops it before
  anything is touched. For artifact-backed gallery models, cancelling an active
  download leaves its partial files in place so a later install resumes rather
  than starting over. A cancelled operation leaves **Running**
  and appears in **History** as cancelled.

  **In Changes, Overview and the inbox, Cancel waits for 8 seconds before it
  is sent.** The row says "Cancelling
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

### Pause and resume

**Pause** is on a model install that is queued or downloads. It keeps the part
that is downloaded and the request (the variant and the settings you chose), and
the install waits in **Running**. Use **Pause** and **Resume** from Changes,
the Overview, the inbox's Activity tab, or the model's details page. A backend
image download only offers **Cancel** because it cannot resume.

- The download goes on from the part that is on the disk of the server, when the
  origin supports HTTP Range requests. Otherwise that file starts again.
- LocalAI removes partial downloads older than 24 hours when it starts. An
  install that was paused longer than that can still be resumed after a restart,
  but downloads everything again.
- In [distributed mode]({{% relref "/administration/distributed-mode" %}}) any
  frontend can resume it. If the frontends do not share the models directory,
  one that does not have the partial file starts the download again.
- Installing the same model again, or removing it, takes it out of the paused
  list. **Cancel** does the same and records the install as cancelled. The
  partial file then goes with the next cleanup of old partial downloads.

## What the server keeps

- **Update runs** are kept for 30 days, the newest 200, also after a restart and
  after you dismiss their result (see
  [Upgrade runs]({{% relref "/models/upgrade-runs" %}})).
- **Single installs, updates and removals** of models, backends and add-ons are
  in the change log, with who and the version. The same two settings limit it:
  30 days and the newest 200, counted apart from the update runs. A paused
  install is not removed by them.

The change log is in the database of the accounts when
[authentication]({{% relref "/administration/authentication" %}}) is on, else in
the SQLite file `change_log.db` under the data path. In
[distributed mode]({{% relref "/administration/distributed-mode" %}}) it is in
the shared PostgreSQL database: every frontend writes and shows the same log. The
first start with the change log copies the operations that database already had,
without who and version. A server with no database and no data path keeps the last
50 in memory only, so a restart loses them, and it cannot pause an install.

An operation that a stop of the server interrupted is recorded as failed, with
the reason.

Not in the change log: models that the start command or a configuration file
installs, a backend that is installed because a model needs it (the entry of the
model is the change), and removals of plugins.

The page has no button that empties the history. The API can empty the change log
(see below); the update runs stay.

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
| `GET`    | `/api/operations`                | Running, queued and failed operations, least advanced first, and in `paused` the paused installs, if there are any. `pausable` is true for an operation that can be paused. `taskType` is `installation`, `upgrade`, `rollback`, `deletion` or `staging`. |
| `POST`   | `/api/operations/{jobID}/cancel` | Cancel a queued operation, a running install or a paused one. Not a running removal. |
| `POST`   | `/api/operations/{jobID}/pause`  | Pause a queued or running model install. Answers `400` for an operation that cannot be paused. |
| `POST`   | `/api/operations/{jobID}/resume` | Start a paused install again. The answer has the new `jobID`; `409` means that it is not paused (any more). |
| `POST`   | `/api/operations/{jobID}/dismiss`| Acknowledge a failed operation and move it into the record.               |
| `GET`    | `/api/operations/history`        | List finished operations, newest first.                                   |
| `DELETE` | `/api/operations/history`        | Clear the record. Live operations are untouched.                          |
| `GET`    | `/api/previous-versions`         | The kept previous versions, with `available`, `reason`, `size`, `change_id` (the `jobID` of the update that replaced it) and, on a cluster, `nodes`. `total_size` is the disk space of all of them, `keep` the setting. |
| `POST`   | `/api/previous-versions/{kind}/{name}/rollback` | Roll back; `kind` is `backend` or `model`. Answers the `jobID` of the operation. `404` with code `no_previous` when nothing is kept, `409` with the reason as code when it cannot work now, or `run_active` while an upgrade run runs. |
| `DELETE` | `/api/previous-versions/{kind}/{name}` | Delete one kept version. On a cluster `error` names the workers that did not answer: they may still keep one. |
| `DELETE` | `/api/previous-versions`         | Delete every kept version.                                               |
| `POST`   | `/api/backends/release-hold/{name}` | End the hold of a backend that was rolled back.                       |

Pausing preserves the download's `.partial` file; cancelling a running install
discards it. A [model upgrade]({{% relref "/models/model-updates" %}}) that is
paused through the API ends as cancelled and keeps its partial files for the next
upgrade to the same version; it is not in `paused`.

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
      "source": "person",
      "userID": "2b1f7c0a-...",
      "startedAt": "2026-07-27T10:02:11.482913574Z",
      "finishedAt": "2026-07-27T10:03:23.117402881Z"
    }
  ],
  "retention": { "days": 30, "keep": 200 }
}
```

`nodeID` is present when the operation was scoped to a worker, and `error`
when the `outcome` is `failed`. The `outcome` is one of `completed`, `failed`
or `cancelled`. The `taskType` is `installation`, `deletion` or, for a backend
update, `upgrade`.

`source` is `person`, `api_key`, `assistant`, `auto` or `addon`, and `userID` the
account, or for `addon` the add-on. `fromVersion` and `toVersion` are the versions
before and after. `inRun` marks an operation of an update run, `wasPaused` an
install that was paused, so that its times are not how long it took, and
`imported` an install that no gallery lists. A field that the server does not
know is left out. `retention` has the limits of the change log (`0` is no limit);
it is left out when the server has no change log.

```bash
# Forget the record
curl -X DELETE http://localhost:8080/api/operations/history \
  -H "Authorization: Bearer <admin-key>"
```

The `DELETE` answers `500` with an `error` if the record could not be cleared,
which in distributed mode means the rows are still there. It never reports
success on a record it did not clear.
