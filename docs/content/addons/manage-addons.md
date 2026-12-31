+++
title = "Manage add-ons, data and updates"
description = "Turn add-ons on and off, back up and restore add-on data, and check for and apply updates."
weight = 14
+++

Turn add-ons on and off, back up and restore their data, and check for and apply updates. An administrator does all of this on the **Add-ons** page. For the short version, see the [Add-ons user guide]({{% relref "/addons/user-guide" %}}).

## Replicate an installed add-on

For a standby in the same trust zone, open **Replication and backup** on the
add-on details page. This opens the administrator's policy page with the
add-on first. The owner journal, grants, package files and add-on state have
separate policies. Keep the parent dataset and its dependencies when restoring
a group. For a different user population or a change in account identities,
use the portable recovery procedure. For an instance restore that keeps
identities, see [Replication and backup]({{% relref "/administration/replication" %}}).

## Add-ons page and management

The web UI serves one page for add-ons at `/app/addons`, called **Add-ons**. It is
shown to a caller who holds the `addons` feature or the `plugins` feature, and to anyone who can open a built-in
tile (none today). Studio and Talk are add-ons: they are listed only while they
are installed. The first tab is **My add-ons**. Administrators also
reach **Find add-ons** and **Sources**. The tabs are a
convenience: the owner checks administration again on every call, so a request that skips
the page is denied the same way (403).

The sidebar has the items **Chat**, **Models** and **Add-ons**. **Add-ons** opens the page at
`/app/addons`. See [Add-ons in the sidebar](#add-ons-in-the-sidebar) for the pinned add-ons. Operators who
need the previous sidebar can set `LOCALAI_LEGACY_NAVIGATION=true` (flag
`--legacy-navigation`); it also brings back the Add-ons hub, a one-tab bar over `/app/addons` that the legacy sidebar lists. The switch is a rollback aid and is removed one release after the
new navigation ships; the UI reads it from the `addon_navigation` key of `/api/features`.

### Add-ons in the sidebar

A pinned add-on is an entry of the sidebar, with its icon and title, after **Add-ons**. The collapsed sidebar shows its icon, and the mobile menu lists it too. A pin whose add-on is stopped is dimmed and opens the [page of the add-on](#the-page-of-an-add-on); a pin whose add-on
was removed or that you may not see is not drawn.

- **Pin your own.** Use **Show in sidebar** in the menu of a card or of an add-on page. **Remove from sidebar** takes it out. Pins belong to you, follow you across browsers, and are capped at eight.
- **Arrange them.** **Account > Navigation** lists every pinned add-on. Move, rename or hide it there, as for a built-in entry (see [Navigation]({{% relref "/features/chats-and-agents/make-localai-yours#navigation" %}})). Hiding an entry there does not remove the pin. Accounts that cannot open that tab, because they have no chats, have **Move earlier** and **Move later** in the add-on menu for their own pins.
- **Pin for everyone.** An administrator has **Pin for everyone** and **Unpin for everyone** in the same menu, when authentication is on. Every account that may see the add-on gets the entry, before its own pins, in the order the administrator pinned them. At most eight add-ons can be pinned for everyone, and they do not count against a person's own eight. A change reaches other people at their next page load.
- **Remove a pin that is for everyone.** **Remove from sidebar** hides it for you only, and stays so if the administrator pins it again. **Show in sidebar** brings it back.

### The Plugins tab

The page has a **Plugins** tab for everyone who holds the `plugins` feature, which is on by default. It manages the plugins in the Claude Code plugin format: skills, commands and remote MCP servers that LocalAI reads from plugin marketplaces. Plugins are not add-ons, and they do not need the add-on runtime: with the runtime off (`addons` false in `/api/features`), `/app/addons` still opens, with the Plugins tab alone.

The tab has three views, addressed as `/app/addons?tab=plugins&view=browse|installed|marketplaces`:

- **Browse** lists the plugins of the active marketplaces. A card shows what the plugin adds and whether it runs code, when an install, a review or the curated list says so.
- **Installed** lists the installs for everyone and your own, with your switch, **Update**, **Details**, **Roll back** and **Remove**. `&install=<ID>` opens the details of one install.
- **Marketplaces** lists the marketplaces. Administrators add, refresh, switch and remove them here.

`&plugin=<name@marketplace>` opens the review of that plugin, the link that `local-ai plugins install` and the LocalAI Assistant give for a plugin that runs code. An administrator installs a plugin that runs code, for everyone, from the browser only; a user installs a plugin that runs no code for themselves while `plugins_user_installs` is on. See [Plugins]({{% relref "/features/plugins" %}}) for the rules, the API and the settings.

A tab is addressed as `/app/addons?tab=browse|libraries|plugins`; My add-ons has no `tab`. What the
former Installed tab showed is on the [page of each add-on](#the-page-of-an-add-on), so
`?tab=installed` opens My add-ons. The management link of an app
(`/app/addons?manage=ID`) opens the **Updates and data** tab of that add-on.

### Add-on page addresses and model actions

Open add-on pages through My add-ons or their declared navigation entries.
The canonical address is `/app/addons/<id>/<page>`, with an optional relative
suffix beneath the declared page. Historical standalone generator and add-on
addresses are not registered and show Not Found. There is no compatibility
support window for these unreleased routes.

Installed-model inspectors, gallery Open actions and model details resolve
`capabilities.ui.modelActions` from the authenticated installed Apps list.
A declaration names a model capability, a declared page and an optional safe
relative path. Core does not map provider IDs to private page paths.

One usable provider opens with one click. Multiple providers appear as named
choices in the action menu, sorted by provider ID. When none is usable, the
capability label remains without a dead link or an install promotion.
Chat and completion keep their native destinations.

The host sends the selected model as a URLSearchParams value under `model`.
Slashes, colons, Unicode and query delimiters remain part of the model name.
Each click refreshes the actor-filtered installed list and checks the captured
provider, page, path, generation, immutable entry and authentication authority.
A changed installation or session refuses the stale action instead of choosing
another provider. Projection does not load add-on code or query the catalog.
Talk still lands on its existing page; this does not change its pipeline.

The legacy navigation switch changes the sidebar and hubs only. It does not
restore removed addon-specific route registrations.

### The Studio add-on

The Studio add-on (`studio`) is a packaged add-on. It is not shipped with LocalAI: install
it from **Find add-ons** with **Install**, then turn it on. Once it is usable, it appears in
My add-ons and can be shown in the sidebar. Until then the sidebar, My add-ons and the Home `/studio`
command do not list it, and the old Studio links open the add-on page, which says the
add-on is not available.

| Page | Path | Who sees it |
|---|---|---|
| Studio (main page) | `/app/addons/studio/studio` | users with the `addons` feature |

The tab is the one path segment after the page: `/app/addons/studio/studio/images`,
`.../video`, `.../threed`, `.../tts`, `.../sound`, `.../transform` and `.../diarization`.
The overview is the page without a tab. A model travels as `?model=<id>` and a result as
`?work=<id>`. A tab whose feature is off for the user (`3d`, `audio_diarization`,
`audio_transform`) is not listed.

The pages call core routes with the signed-in user's own session (see "Core routes from
add-ons"): `/v1/images/generations`, `/v1/images/upscale`, `/video`, `/3d/*`, `/tts`,
`/v1/audio/speech`, `/v1/sound-generation`, `/audio/transformations`,
`/v1/audio/diarization`, `/api/models/*`, `/api/resources` and `/api/operations`. The
core keeps these routes and checks every call again, so the page never widens what a
user may do. The history stays in the browser, under the same keys as before the move,
so what a person made earlier is still there when the add-on is installed. The words are
the `media` locale files of the web UI, in every language the web UI has.

### The Talk add-on

The Talk add-on (`talk`) is a packaged add-on, separate from Studio. Install it from
**Find add-ons** with **Install**. It adds the page `/app/addons/talk/talk` (main page) for
users with the `addons` feature. The page opens a WebRTC session to a realtime pipeline
through `/v1/realtime/calls` and reads the pipeline list from `/api/pipeline-models`, with
the signed-in user's own session; the core keeps both routes. The page uses the MCP servers
that the person added in the browser, the same list as Chat. The words are the `talk` locale
files of the add-on, in every language of the web UI.

### The Talking Head add-on

The Talking Head add-on (`talking-head`) is a packaged add-on. Install it from **Find
add-ons** with **Install**. It adds the page `/app/addons/talking-head/talking-head` (main
page) for users with the `addons` feature. The page calls `/v1/audio/transcriptions`,
`/v1/chat/completions`, `/tts` and `/video` with the signed-in user's own session, and reads
the models from `/api/models/capabilities` and `/api/pipeline-models`. Its **Set up talking head** sheet
installs the models from the gallery (`/api/models/install/:id`, progress from
`/models/jobs/:uuid`) and writes a pipeline model (`/models/import`); these routes are for
administrators only. It declares a model
action for video models (`FLAG_VIDEO`), so **Open** on a video model offers it next to
Studio. The portraits and the settings stay in the browser. The words are the `head` locale
files of the add-on, in every language of the web UI. See [Talking Head]({{% relref "/addons/catalogue/models-and-media/talking-head" %}}).

### The Voice add-on

The Voice add-on (`voice`) is a packaged add-on. It is not shipped with LocalAI: install it
from **Find add-ons** with **Install**, then turn it on. Once it is usable, it appears in
My add-ons and can be shown in the sidebar.

The add-on has one page, `/app/addons/voice/voice`, and one entry in My add-ons. Its
sections are tabs of that page, and the tab is the next segment of the address:

| Tab | Path | Who sees it |
|---|---|---|
| Recognition (default) | `/app/addons/voice/voice/recognition` | users with the `voice_recognition` feature; the tab shows an off notice for anyone else |
| Library | `/app/addons/voice/voice/library` (the form to add a voice is `.../library/new`) | administrators |
| Text to speech | `/app/addons/voice/voice/speech` | users with the `addons` feature; the server refuses the speech call without `audio_speech` |
| From a recording | `/app/addons/voice/voice/recording` | users with the `addons` feature |

The earlier page addresses (`/app/addons/voice/recognition`, `.../library`, `.../create`
and `.../speech`) still open: each one redirects to its tab and keeps the query string
(`?model=`, `?selected=`, `?voice=`).

All of these also need the `addons` feature to see the tile. The pages call core routes
with the signed-in user's own session (see "Core routes from add-ons"): `/v1/voice/*` for
recognition (verify, analyze, embed, register, identify, forget), `/api/voice-profiles`
for the library and `/v1/audio/speech` for the speech page. The core keeps the voice
registry and these routes; the server checks every call again, so an add-on page never
widens what a user may do.

The **Recognition** tab is the workbench: who is this, same person, the people this
browser enrolled, and the analyze and embedding tools under **More tools**. **Library**
manages the reference recordings that text-to-speech can use and is shown to
administrators only. **Text to speech** speaks text with a voice model. **From a
recording** links to the diarization workspace of Studio. The Face add-on shares the same
views, built from one source directory into each add-on.

### The Face add-on

The Face add-on (`face`) is a packaged add-on, separate from the Voice add-on. It is not
shipped with LocalAI: install it from **Find add-ons** with **Install**. Once it
is usable, it appears in My add-ons and can be shown in the sidebar.

| Page | Path | Who sees it |
|---|---|---|
| Recognition (main page) | `/app/addons/face/recognition` | users with the `face_recognition` feature; the page shows an off notice for anyone else |

The tile needs the `addons` feature. The page calls core routes with the signed-in user's
own session (see "Core routes from add-ons"): `/v1/face/*` (verify, analyze, embed,
register, identify, forget) and the model list. The core keeps these routes and the face
registry; the server checks every call again, so the page never widens what a user may do.

The page holds the face recognition workbench and the management of the known faces: the
people this browser enrolled, the enrol form and the removal behind Undo. It has no
administrator-only part, so every user who holds `face_recognition` can use all of it. The
detect-and-analyze and embedding tools are under **More tools**. The Voice add-on shares the
same views, built from one source directory into each add-on.

### The Fine-tuning and Quantization add-ons

The Fine-tuning add-on (`fine-tuning`) and the Quantization add-on (`quantization`) are
packaged add-ons. They are not shipped with LocalAI: install them from **Find add-ons**
with **Install**. Once usable, they appear in My add-ons and can be shown in the sidebar.

| Add-on | Page | Path | Who sees it |
|---|---|---|---|
| `fine-tuning` | Fine-Tune | `/app/addons/fine-tuning/jobs` | users with the `fine_tuning` feature; the page shows an off notice for anyone else |
| `quantization` | Quantize | `/app/addons/quantization/jobs` | users with the `quantization` feature; the page shows an off notice for anyone else |

Canonical links open the add-on shell, which reports unavailable installations. The pages call
`/api/fine-tuning/*` and `/api/quantization/*` with the signed-in user's own session (see
"Core routes from add-ons"); the core keeps these routes and checks every call again.
Both add-ons offer chat tools that start a job. In the chats a tool call starts it at once; on other surfaces it is a proposal that waits for a person to confirm. They
reach the engine through [Host operations]({{% relref "/addons/contract-reference/host-operations#host-operations" %}}), and a tool can control only
a job that a tool started. See [Fine-tuning]({{% relref "/models/training/fine-tuning" %}}#fine-tuning-is-an-add-on) and
[Quantization]({{% relref "/models/training/quantization" %}}#quantization-is-an-add-on).

### My add-ons

My add-ons is a grid of cards with a search box. The built-in cards (none today) come
first, then the installed add-ons by identifier. A card shows the icon, the name, the state
(**On**, **Off**, or the state the host observed, such as **Starting** or **Failed**), the
description, **Adds a page** when the add-on has a page and the number of **chat tools** when
it has tools. A running add-on with a page also has an **Open** link. Each card has one
overflow menu with **Show in sidebar** (or **Remove from sidebar**), **Details**, and, for an
administrator, **Remove**, with the actions of [Add-ons in the sidebar](#add-ons-in-the-sidebar).
Showing a ninth add-on of your own in the sidebar opens a dialog that asks you to remove one
first. Selecting a card, or **Details**, opens the [page of the add-on](#the-page-of-an-add-on)
and never its main page, because the main page needs a live process. Administrators also
see **Find add-ons**.
A caller without the `addons` feature sees only the built-in cards (none today), and the page does not
call `GET /api/addons/apps` for that caller.

With nothing installed, an administrator sees three add-ons from the sources, each with
**Install**, and a link to **Find add-ons**. A search that matches nothing says
that no add-on matches it.

The page draws `GET /api/addons/apps`: the icon from the host's icon route, the
title in the interface language (falling back to the default text and then to the
identifier), the description, a state chip (`running`, `starting`, `failed`, `stopped`),
an **update pending** chip when the owner's cached check reports one, an **Open** link only when the entry
has a `mainPage`, and a tool summary. Icons always
come from the same origin; the page never loads an image from a manifest or a library.

The list is read again every 5 seconds (30 seconds in a hidden tab). A failed read
doubles the wait up to 60 seconds, keeps the last list on screen and says it may be
out of date. Leaving the page cancels the pending read. Administrators see **Turn on** and
**Turn off** on an entry that carries the `admin` object. They send
a fresh operation ID with the generation that was listed and keep that ID for
retries of that one action: once the operation is final (completed, failed or refused)
the ID is dropped, so the next click is a new operation and is never answered from an
old one. After `outcome_unknown` the page reads the original
operation with `operation-status` and never submits a second one. If the reads end
without a final answer, the add-on shows **Check status** (one more read of the same
operation) and **Dismiss**, and no other action on that add-on is sent until one of them
is used. After a `completed` status the page reads the list again and says so when the
add-on did not change, because the owner answers a replayed operation with its old status
and applies nothing. A 403 (a stale
generation or no permission) and a 503 are shown with the same words everywhere on the
page, and the list is read again.

The Open link points at `/app/addons/{id}/{page}`, the page of the add-on described in
[Add-on pages]({{% relref "/addons/contract-reference/apps-and-pages#add-on-pages" %}}) below.

### The Installed list: attention, views and bulk actions

The Installed tab draws its rows on the page itself, with a hairline between them. The state
of a row is a dot and a word. Only a state that needs a person is coloured: amber for **Needs
setup** and **Waiting for approval**, red for **Failed**, and the accent colour for an update.

When something needs a person, one strip above the list names it: a failed add-on, a
connection that needs setup, or a new version that waits for approval. One item shows its
sentence and its action. Several items show a count, one sentence, and **Review all**, which
opens a list with one line and one action per item. Each row keeps its own action, and the
decision (**Set up**, **Review and approve**) is the filled button.

The toolbar has the search box, the **All**, **Running** and **Off** filter and an **Updates**
button with the number of add-ons that have an update. The **List** and **Table** switch
chooses the view. The choice is kept in the browser. On a narrow screen only the list is
shown.

The table has the columns Name, State, What it adds, Version and Source. Name, State and
Version sort: a click sorts ascending, a second click descending and a third click returns to
the order of the list. The sorted column has `aria-sort`. Each row has a checkbox, and the
header checkbox selects every row that is shown. A selection shows a bar with the actions
that fit it, with the number of add-ons each applies to:

- **Update** applies to the add-ons that have an update the page can start.
- **Turn on** and **Turn off** apply to the add-ons in the matching state.
- **Remove** asks first, names the number of add-ons and lists them.

An action runs as a sequence, one add-on at a time, and each row shows its progress. If one
add-on fails, the others still run. The failed row stays selected and keeps its reason until
the summary is closed. These actions are for administrators.

On **Find add-ons**, a card is outlined and takes a fill when the pointer or the keyboard
focus is on it. The **Add to queue** checkbox shows at the corner of the card then, and it is
always shown on a touch screen. **Details** opens a side sheet with what the add-on adds and
its facts. When no update check has run, a quiet line next to the result count says so, with
**Check now**.

### The page of an add-on

Each installed add-on has a page at `/app/addons/<id>`. Its header has the name, the state,
the description, the version, **Open** (when the add-on has a main page), **Turn on** or
**Turn off** for an administrator, and a menu with the sidebar actions and **Remove**. The
tabs are in `?tab=`:

| Tab | Address | Who | What it holds |
|---|---|---|---|
| **Overview** | no `tab` | everyone | where your setup stands, the description, screenshots when the host lists images, what the add-on adds (its pages from `ui.navigation` and its chat tools), its skills and connections, and the version, source, ID and data size |
| **Your setup** | `tab=setup` | everyone, when the add-on asks to act for you | the agents, the connection, the model and the other choices of [your setup]({{% relref "/addons/user-guide#set-up-an-add-on-that-acts-for-you" %}}) |
| **What it may do** | `tab=permissions` | when the add-on asks to act for you, and administrators | what you allow it, read only, and for administrators the [host access]({{% relref "/addons/contract-reference/host-operations" %}}) of this add-on, whose switches apply at once |
| **Settings** | `tab=settings` | administrators, when the add-on has settings | the add-on's settings section and its host controls |
| **Updates and data** | `tab=updates` | administrators | health (with the install time), trust, compatibility, storage, data recovery, updates and **Remove** |

A link to a tab that the caller does not have opens the nearest one: a settings link opens
**Your setup**, or **Overview**. The addresses of earlier versions still work:
`/app/addons?detail=<id>` opens the page, `&view=settings` its **Settings** tab, and
`/app/addons?manage=<id>` its **Updates and data** tab. `setup=1`, with an optional
`role=`, opens the [setup panel]({{% relref "/addons/user-guide#set-it-up-with-an-agent" %}})
over **Your setup**: both `/app/addons/<id>?tab=setup&setup=1` and
`/app/addons?detail=<id>&setup=1` do. A hidden tab is a convenience only:
the server checks the caller again on every call.

`/app/addons/<id>` is the page in **Add-ons**, not the add-on's own main page, which is
`/app/addons/<id>/<page>`. One exception keeps older links working: when an add-on opens the
bare address of an add-on with `sdk.navigation.openApp`, with no `tab` or `setup`, the host
goes to that add-on's main page.

After an add-on that acts for you is installed, **My add-ons** shows a **Set up** prompt that
opens **Your setup**. **Later** hides it. Nothing is chosen for you.

### Management actions

All of these go through `POST /api/addons/dispatch`, are administrator-only on the owner,
and take strict arguments: an unknown field is a denial. The reads change nothing. The
writes keep the operation identity and outcome-unknown rule of the lifecycle actions.

| Action | Kind | Arguments | Payload |
|---|---|---|---|
| `catalog-search` | read | `text`, `kind` (`addon` by default, `backend` or `all`), `sourceId`, `offset`, `limit` (at most 100) | `{releases, total, failed}`; only releases for the owner's configured target platform are listed, and `total` counts that set. `failed` is present when a library could not be read (see below) |
| `catalog-details` | read | request `addonId`; `sourceId`, `version` | `{release, installed}`; `installed` is `null` or `{version, generation, enabled}` |
| `catalog-sources` | read | none | `{sources}`; each source has `refresh` once the owner fetched it |
| `addons-installed` | read | none | `{addons}`, the installed view below; `preinstallFailures` when entries of a [preinstall file]({{% relref "/addons/install-and-update#preinstall-add-ons" %}}) failed |
| `catalog-source-save` | write | one source: `id`, `name`, `url`, `enabled`, `policy`, `authReference`; `removed: true` deletes it | the stored source |
| `catalog-source-refresh` | write | `sourceId` | `{sourceId, count, checkedAt, lastSuccess}` |
| `upgrade` | write | `sourceId`, `version` | the operation status |

A library carries a **reference** to a credential, never a secret. `authReference` must be
the name of a credential the owner configured; any other value is denied and is not
stored or shown back. The URL of a library cannot carry credentials or a query. A
browser session cannot turn on the plaintext loopback opt-in for a library that does not
already have it. Removing a library never touches installed addons: they stay installed,
keep their data and keep running.

A refresh is a write because it makes the owner fetch a remote document. A library that is
disabled, unreachable or invalid answers 503 with `outcome_unknown` and the original
operation ID, like any other write whose result cannot be proved; the `refresh` object of
`catalog-sources` says what the owner last learned (`checkedAt`, `lastSuccess`, `count`,
`failed`, and `error`, the reason the last fetch failed).

One library that fails does not empty the list. `catalog-search` without a `sourceId`
answers with the releases of every library that loaded, and `failed` names each library
that did not: `{sourceId, name, error, lastSuccess}` (`lastSuccess` is absent when the
library never loaded). A library that was never fetched yet is left out without a report.
The releases of a failed library are not listed, because the owner cannot resolve or
install them until the next good refresh. A request that names the failing library
(`catalog-search` with its `sourceId`, `catalog-details`) answers with the refresh error, and
so does a search when every library failed.

### Installed view

Each entry of `addons-installed` has `id`, `title`, `description`, `icon`, `version`,
`generation`, `enabled`, `state` (the process observation, separate from `enabled`),
`sourceId`, `channel`, `selection`, `verification` (`sha256` or `sha256+sigstore`),
`digest`, `platform` (`os`, `arch`), `compatibility` (the `host`, `api`, `protocol` and
`dataFormat` ranges of the manifest), `tools`, `toolCount`, `hasUI`, `mainPage`,
`launchMode`, `generations` (retained installed generations), `restarts` (supervisor restart
attempts since the add-on last ran stably), `storage` (`bytes` and `truncated` for the retained data) and `update`.

The size of the retained data is read in small batches, never follows symbolic links, and
stops after 20000 entries or about 0.75 seconds, whichever comes first; `truncated` is then
true and `bytes` is a lower bound. The owner keeps the last result for 30 seconds, so a
page that polls does not walk the tree again.

`update` is the owner's update check of the add-on: `state`, `available`, the candidate
`version` and `digest`, `checkedAt`, `lastSuccess`, `stale`, `reasons` and a redacted
`error` class. It is absent when the owner cannot answer for the add-on, and then the page
says that the update status is unknown. The page never compares version labels itself and
never reads a failed check as current. See
[Update detection and upgrade](#update-detection-and-upgrade). Process output is not
collected in this release, so the page has no log view; the `state` and `restarts` fields
are the health evidence it shows.

An add-on that the [preinstall file]({{% relref "/addons/install-and-update#required-add-ons" %}}) requires
cannot be turned off, removed or purged.

Uninstalling stops the addon and removes its package from use. Its data, identity and
grants are kept, so a later install of the same addon picks them up. The page says so
before it submits the uninstall.

## Data recovery

An add-on's data is the data the owner keeps for it under `<root>/data/<id>`, the owner's
records of its resources and shares, and the proposals made against it. Recovery keeps
that recoverable. It is administrator-only, it is never a tool, and the owner decides
every step. Replacing a package alone never restores data: the previous package is
kept, but it does not make the data it could not read readable again.

### Portable backups

Portable backups move add-ons and their data to another instance in one encrypted file.
There are two entry points. Both use the same panel and the same safety checks.

- **One add-on.** Open **Add-ons → Details → Data recovery → Portable backups**. The panel exports and
  restores that add-on only. It shows the add-on, its dependencies and its exclusions, and no list of other add-ons.
  It restores only an archive that holds exactly that add-on. If the archive also holds other add-ons, the panel
  refuses the restore and names them. The owner restores every add-on in an archive and cannot pick one, so
  restoring such a file here would replace the others without you choosing them. If the archive does not hold the
  add-on at all, the panel refuses it too. To restore an archive of many add-ons, use the entry point below.
- **All add-ons.** On the **Add-ons** page, choose **Back up / restore all add-ons**. The sheet lists the installed
  add-ons with their state, version, dependencies and exclusions. Use **Select all** or pick add-ons one by one.
  Add-ons that cannot move in a file, such as Sandbox, are listed and stay disabled. One file holds up to 64 add-ons.
  Select fewer and export again for the rest. If you select an add-on without one it requires, the list warns you.

Use a trusted browser and an administrator session on each instance. Keep the passphrase separate from the download.
LocalAI cannot recover a lost passphrase. Anyone with both the file and passphrase can read the credentials inside.
The passphrase field hides the text by default and has a **Show** button. A length bar helps you choose a longer
passphrase. The only rule the owner enforces is 12 characters.

1. Install compatible packages on the destination. Match the source, channel, publisher and data format.
   Packages without a verified publisher identity must match the package digest.
2. On the source, choose the add-ons (or open the one add-on). Review dependencies and exclusions. Enter a passphrase of at least 12 characters.
   Export briefly stops the selected add-ons, snapshots SQLite databases and regular files, and resumes the add-ons.
   Pending proposals and instance keys stay on the source.
3. On the destination, choose the file (drop it on the target or pick it), enter its passphrase and preview the restore.
   Map every required account and agent to a distinct destination ID, even when the IDs match.
   For an installation without accounts, use `local-owner`. Import missing agents first, then preview again.
   The owner checks account access and grant revocations. Missing required references block the restore.
4. Review the conflicts. The panel lists them in a warning. Confirm replacement only if you want to replace the listed data and resource access rules.
   The owner stages and verifies the files before it swaps directories. It retains the previous directories under
   `recovery/<id>/previous-<operation>` and records the restore under `portable`. Retrying the same encrypted file
   returns the recorded result. To migrate later edits, export a new file.
5. Check each restored add-on. Keep the connector packages running for validation. The panel then lists the paused
   connectors and the steps to finish. Stop listeners on the source, then confirm handoff on the destination. A disabled bot stays disabled. Send a test message and check for one reply.
   If the connector rejects a token, the entire batch stays paused. Renew the credentials on the source
   and export a new file. Renew OAuth authorizations and re-enter registry or relay credentials when prompted.

The encrypted archive can contain up to 64 MiB, including metadata and base64 encoding of files.
The request can use up to 96 MiB. Check the proxy body limit and any explicit `--upload-limit`.
LocalAI processes one archive at a time in memory. The file uses Argon2id and AES-256-GCM.
Only restore files from a trusted source. The passphrase authenticates the file contents, and anyone
who knows it can create another archive.

#### What moves

All supported packages include their regular data files and active resource records. Backups exclude
`tmp`, `exports`, declared caches, pending proposals, chat history and conversation selections.
Symbolic links and special files outside the excluded directories block export.
Remote service data, host workspaces, model files and deployment settings stay where they are.

| Add-on | Local data and external requirements |
| --- | --- |
| Tables | Databases, schemas, retained undo history, operation ledger and mapped resource grants |
| Calendar, Contacts, Studio | SQLite calendars, address books and generation history. Install packages with owner reference declarations. |
| Slack, Discord, Telegram | Bot bindings, credentials and offsets. Slack and Discord also keep followed threads. Chat history, connector shares, sender logs and pending pairing codes stay behind. |
| Google Drive, Gmail, GitHub, Mail, Jellyfin, SSH | Local journals and supported bindings. Reconnect external services and renew OAuth credentials. |
| Home Assistant, Kubernetes, PiKVM | Local journals and policies or settings. Check the remote endpoints before use. |
| Fine-tuning, Quantization | Job journals. Stop jobs before export. Models, training inputs and compute resources require separate provisioning. |
| Web | Search settings and provider keys. Check provider access. |
| Office | Generated documents in host workspaces require a separate transfer. |
| Sandbox | Unsupported. Guests, mounts and images need a separate migration. Choose the backend and approve host execution on the destination. |
| Face, Talk, Voice, NostrFace Search, Ollama Search, PirateFace Search | No independent persistent store in these packages. They use host services or remote providers. |

Connector export, restore and handoff require one LocalAI process. Distributed and dedicated owners cannot drain every listener.
Connector owners need access to chats, connectors, the selected add-on and their own destination agent and model.
Resolve duplicate bots and connection limits before handoff. Bindings with broad access may require manual setup.
Add-on host grants and agent delegations require destination approval.

The UI uses `POST /api/addons/recovery/portable/` with the suffixes `inventory`, `export`, `preview`, `restore` and `handoff`.
Each request requires the administrator's own browser session and `X-LocalAI-Confirm` equal to `operationId`.
These routes have no MCP tools.

### Backups

`POST /api/addons/{id}/recovery/backup` makes one backup. The owner blocks new admission
for the add-on's resources, makes its pending proposals invalid, drains the work that was
admitted (bounded), stops the add-on and copies its data: every SQLite file is written
with `VACUUM INTO`, so the write-ahead log is part of the copy and the copy holds no log
of its own. Scratch directories named `exports` and `tmp` are not copied, and symbolic
links are never followed. The cache folders that the installed package declares in
`data.cache` (see [Cache folders]({{% relref "/addons/contract-reference/manifest#cache-folders" %}}))
are not copied, hashed or counted either: they hold files the add-on makes again, such as
unpacked trees or copies of its programs, so a backup and the time the add-on is stopped for
it do not grow with them. The backup `manifest.json` lists them under `cache`. The owner's access state (resources and shares), the proposals
of the add-on and the conversation selections are copied beside it.

The server's SQLite engine must understand the schema of each add-on database
before it can back it up or verify it. Server builds with and without cgo
can include different SQLite versions. Test recovery on the intended target
before an upgrade or downgrade. See [continuous replication]({{% relref "/administration/replication#follow-changes-continuously" %}})
for instance backups that also keep the original accounts and grants.

Ordinary files are copied sparsely so holes in files such as Sandbox VM disks do not
become allocated zero-filled regions in the backup. Their logical size and digest stay
the same. The free-space check counts the space each file has allocated, not its
logical size, so a large sparse disk with little data does not block a backup. On
Windows the copy does not keep holes, and the check uses logical sizes.

A backup is a directory `<root>/backups/<id>/<backupId>` of mode `0700` with files of mode
`0600`. Its `manifest.json` records the creation time, the reason (`manual`, `upgrade` or
`restore`), the ownership mode, the package digest, trusted source, channel,
verification level and data format, and the size, `sha256` and, for a SQLite file, the
schema version of every file. The backup is verified while it is still private: every
digest is read again and every SQLite file passes `PRAGMA integrity_check`. Only then is
it renamed into place and flushed. A backup that fails, is cancelled or does not fit
leaves nothing behind, and the add-on is started again if it was meant to run.

The free space is checked before anything is copied: it must be at least the allocated
size of the data (without the cache folders) plus a margin of 16 MiB or a tenth of the data. A backup that does not fit
answers `503` with the type `insufficient_storage` and changes nothing.

Retention is explicit: the owner keeps `BackupKeep` backups per add-on (default three)
and removes older ones, and with `BackupMaxAge` also those older than that. The newest
verified backup and the recovery copy of an upgrade are never removed by retention, and
`POST .../recovery/delete-backup` refuses them with `sole_recovery_copy`: the only
verified recovery copy is never removed silently. A purge with an explicit scope is the
way to remove them. `POST .../recovery/prune` applies the policy now.

### Upgrade of an add-on that has data

An `upgrade` of an add-on that has a data directory runs this order, and every step is
recorded before it runs:

1. The trusted identity of the staged package is compared with the installed one: the
   same add-on from the same source and channel with the same verification level. A
   different one is refused before anything stops. The same rule holds for a reinstall of
   retained data. A package that declares an older data format than the data is refused.
   The one exception is an administrator's [move of an uploaded add-on to a
   library]({{% relref "/addons/install-and-update" %}}#move-an-uploaded-add-on-to-a-library),
   which also puts the backup back after a candidate that fails with a new data format.
2. Admission is blocked, proposals are invalidated, admitted work drains and the add-on
   stops.
3. A verified backup is made.
4. The package is published and the candidate generation is started while nothing else
   touches the data. That start is the migration under exclusive ownership: an add-on
   migrates its own data when it starts and writes its progress to `migration.json` in
   its data directory (`state` is `running`, `complete` or `failed`, with `from`, `to`
   and `error`). The start is the runtime's health check; a `migration.json` that does
   not say `complete` fails the upgrade. Tables does this with `Store.Migrate(ctx,
   fromVersion, toVersion)`: each database changes in one transaction, the version of
   the store is recorded last, a run that stopped is resumed, and data in a newer format
   than the executable reads is refused and left as it is.
5. Only when the candidate is healthy is the generation published, with the journal
   ordering of a plain upgrade.

A failure at any step before the publication is undone. When the data was not touched,
the old generation runs again. When the candidate began to migrate and the format is the
same, the verified backup is put back before the old generation starts, and what the
candidate left is kept as a recovery copy. The cache folders of the backup come back
empty, never with what the candidate left in them, and the old generation fills them
again. The cache that was there before the upgrade stays in the recovery copy until it is
purged. When the migration changes the data format and
fails, the add-on stays unavailable in the state `needs-recovery`: the previous package
is retained and so is the verified backup, but the previous package cannot read data the
new one began to change, so nothing starts it. The administrator restores the backup or
purges the data. While the state lasts, the backup that was made for it is always kept:
retention, a prune and a delete do not remove it, and a manual backup is refused, because
a copy of half migrated data must not look like the newest good one. A restart finds the operation at its recorded phase and applies one
rule: a generation that was not published is undone, and a published one is finished.

Add-ons without data keep the plain upgrade and start the candidate as before.

### Restore

`POST /api/addons/{id}/recovery/restore` restores one backup. The add-on must not be
running, except a [required add-on]({{% relref "install-and-update#required-add-ons" %}}) that is
on, which LocalAI stops for the restore and starts again. The request carries the add-on ID typed as `confirm`. The backup must
belong to the add-on named in the route: a backup of another add-on is refused with
`invalid_request` before anything is touched. The backup is verified before anything changes. Its files are staged beside the data and swapped in
atomically; the data they replace stays as a recovery copy, named `previous-<id>`, until
an administrator purges it. A crash at any point is settled by the owner on restart:
before the swap the restore is undone, from the swap on it is finished.

The answer lists warnings: the time the data goes back to, how many changes the owner
applied after the backup (their effects are gone), and the shares that were not
restored. Restoring never gives back access:

- Every owner and every grant is checked again against the current accounts. An account
  that is gone, paused or pending is not restored.
- The owner keeps a durable log of lowered access (a removal or a lowering of a role),
  compacted per person and resource: a later, stricter lowering replaces the ones it
  covers, so frequent changes of other people never push a removal out. A grant that was
  removed after the backup is not restored, and one that was lowered is restored at the
  lower role. The cutoff is the moment the access state was read for the backup, taken
  under the same lock, and the add-on's admission hold also stops changes of its grants.
- The log has a hard size limit. When it must drop entries, it records the time up to
  which it may be incomplete. A restore from a backup older than that time restores the
  data and no access at all: no owner has to be trusted to be still valid, so the
  resources come back with their owner only and the answer says so
  (`historyTruncated`). The owner shares them again.
- Proposals that were pending are cancelled. Operations that were executing, or whose
  outcome was unknown, become `outcome_unknown` and are looked up by receipt of the
  restored add-on; they are never applied again.

A backup made in local-owner mode needs an explicit ownership mapping,
`{"local-owner": "<account id>"}`, to be restored in named-user mode; there is no
wildcard and no default, and the target must be a current account. Data of named users
is refused in local-owner mode. The mode of a stopped installation can be changed with
`policy.MigrateOwnership`: it writes a backup of the policy store first, takes the same
mapping, and refuses to move populated named-user data to the local owner.

Repeating the `operationId` of a restore returns its receipt and does not restore again.

### Purge of retained data

`POST /api/addons/{id}/purge` removes retained data. It is not the deletion of a
database and not an uninstall, which never remove retained data. The add-on must be
uninstalled or disabled and not running, the request carries an explicit scope
(`data`, `backups`, `recoveryCopies`) and the add-on ID typed as `confirm`. The purge is
recorded before it starts and finished by the owner after a crash. It touches no other
add-on and removes the owner's records of the add-on's resources only when `data` is in
the scope. Purging the data also removes the OAuth client an administrator approved for
the add-on. An uninstall keeps that client, so a reinstall needs no new approval.
Purging the data clears `needs-recovery`. A purge of a
[required add-on]({{% relref "install-and-update#required-add-ons" %}}) is refused with
`required_by_deployment`, except a purge of its data only while it needs recovery. The
add-on does not have to be off for that purge.

`GET /api/addons/recovery/retained` lists the add-ons that are not installed and still
have data, backups or data copies on the server, with their size. While `hasData` is
true, only a package from the same library, channel and signer can be installed. The
scope `data` alone removes that limit: backups and data copies do not hold an install
back, and they stay until their own scope is purged. An installed add-on is never in the
list.

To purge the data of an uninstalled add-on in the web UI:

1. Open **Add-ons** as an administrator and go to **Installed**.
2. Under **Uninstalled add-ons with data**, select **Delete data…** on the add-on.
3. Choose the scope, type the add-on ID and select **Purge…**. This cannot be undone.

### Routes and rules

| Route | What it does |
|---|---|
| `GET /api/addons/{id}/recovery` | state, backups with their verification state, retention |
| `GET /api/addons/recovery/retained` | uninstalled add-ons that still have data, backups or data copies |
| `POST /api/addons/{id}/recovery/backup` | make a backup |
| `POST /api/addons/{id}/recovery/verify` | read a backup completely and record the result |
| `POST /api/addons/{id}/recovery/restore` | restore a backup |
| `POST /api/addons/{id}/recovery/delete-backup` | delete a backup that is not the sole recovery copy |
| `POST /api/addons/{id}/recovery/prune` | apply the retention policy now |
| `POST /api/addons/{id}/purge` | purge retained data |

All of them need a named administrator. Every mutation is accepted only from the
administrator's own browser session: a same-origin fetch whose `X-LocalAI-Confirm`
header equals the `operationId`; an API key, a tool call or an MCP session is refused.
Each is decided by the owner, so a forwarding frontend gives the same typed answer, and
a lost reply is `outcome_unknown` with the original `operationId`. Typed refusals are
`needs_recovery`, `addon_running`, `busy`, `backup_not_found`, `backup_corrupt`,
`incompatible_format`, `identity_changed`, `mapping_required`, `mapping_invalid`,
`downgrade_unsupported`, `sole_recovery_copy`, `confirmation_mismatch`,
`operation_conflict`, `invalid_request` and `insufficient_storage`. None of these is a
tool: no MCP tool, model tool, proposal or typed dispatch of a model maps to them, and
the manifest of an add-on cannot declare them.

The Add-ons page shows the recovery state of an installed add-on: the backups with
their size and verification state, a banner for `needs-recovery` with the actions
restore and purge, the phase of an upgrade in progress and the warnings of the last
restore. The data of uninstalled add-ons is in a list below the installed ones.

## Update detection and upgrade

The owner knows what is installed and which library and channel it came from, so the
owner decides whether an update exists. A browser never compares versions and never
chooses the library. Detection and upgrade are two different things: a check only
reads, and an upgrade is one explicit administrator action that names the exact
candidate.

### States

`GET /api/addons/{id}/update` returns one of these states:

| State | Meaning |
|---|---|
| `unknown` | No check has run for the installed package. |
| `up-to-date` | The library offers nothing newer for the selection the add-on was installed from. |
| `update-available` | A compatible candidate exists and differs from the installed package. |
| `incompatible` | A candidate exists that this host cannot run. `reasons` names `platform`, `host-version`, `api-version`, `protocol-version`, `sdk-version` or `data-format`. |
| `check-failed` | The owner could not tell. `error` is a class: `source-unavailable`, `refresh-failed`, `credential-unavailable`, `not-listed`, `ambiguous-release`, `canceled` or `internal`, and `lastSuccess` is when the library was last read. A failed check is never shown as up to date. |
| `integrity-error` | The library lists the installed immutable version with another digest. It is never an update. |

The status also carries `installedVersion`, `installedDigest`, `candidateVersion`,
`candidateDigest`, the `sourceId`, `channel` and `selection` the add-on came from,
`checkedAt`, `stale` (the answer rests on data older than the time to live) and
`throttled` (an explicit refresh was not run because one ran moments ago).

### How the candidate is chosen

- A moving channel (`development`, a `branch-*` channel, `latest`) compares resolved
  digests. A different digest is an update even when the version label is the same.
- A development build installed from a mutable entry (a moving tag such as
  `0.0.0-development`, with no digest in the library) is compared by the digest that its tag
  names. Its label is not compared as a version. An explicit check (**Check now** on the
  Changes page, **Check again** or the automatic update) resolves the tag in the registry and keeps the
  digest, so a later status read compares against it and does not use the network. Before
  the first explicit check the state is `unknown`. When the tag names another build, the
  state is `update-available` with that digest as `candidateDigest` and the label with the
  first 12 hex digits of the digest as `candidateVersion`. A tag that cannot be resolved is
  `check-failed` with `refresh-failed`. The upgrade resolves the tag again and refuses with
  `candidate_changed` when the tag moved after the check.
- An add-on installed from a version label is immutable. The owner offers the highest
  greater version of the same major version, and never a pre-release to a stable
  install. The catalog entry of the installed version with another digest is an
  `integrity-error`: an immutable version was rewritten.
- The library and the channel never change by themselves. An entry of another channel or
  another library is never offered, whatever its version.
- A catalog entry may carry an optional `requires` object with `host`, `api`,
  `protocol`, `dataFormat` and `sdk` ranges (`{"min": 1, "max": 2}`). It is a hint for the
  check only: the manifest of the verified package is checked again when the candidate is
  staged. A candidate whose data format ends below the installed one is incompatible. The
  `sdk` range is only checked for a package that declares one, so a package without a UI
  is not refused for it.

### Cache, refresh and credentials

The check and its cache live on the owner only, like the journal they read: a forwarding
frontend asks the owner and never keeps an answer of its own. The cache is bounded for each
add-on (default 256 entries, 15 minutes) and ends with the owner. A
status read answers from it or evaluates the library data the owner already holds; it never
uses the network. `POST /api/addons/{id}/update/check` fetches the library again through
the credential reference the library is configured with, at most once per interval for an
add-on and for a library (default 15 seconds; `UpdateCacheTTL` and `UpdateRefreshInterval` of the
add-on configuration change the two defaults), and then returns the new status. A secret,
an address or the text of a failure never appears in a status. Checks never apply an
update.

### Who sees what

Anyone who holds the addons feature and may see the add-on reads the status: an
administrator any installed add-on, everyone else an enabled one. A caller who is not an
administrator gets the state, the versions, the times and the reasons, without the
library, channel, selection or digests. Checking and upgrading are administrator-only and
accepted only from the administrator's own browser session (same-origin fetch,
`X-LocalAI-Confirm` equal to the `operationId`); an API key is refused, whatever its
role. The owner decides again on every call, from every frontend.

### Routes

| Route | Who | What |
|---|---|---|
| `GET /api/addons/{id}/update` | Feature holders | The owner's status, redacted for non-administrators. |
| `POST /api/addons/{id}/update/check` | Administrator, browser session | Fetch the library again and return the status. Applies nothing. |
| `POST /api/addons/{id}/upgrade` | Administrator, browser session | Upgrade to the candidate that was checked. |
| `POST /api/addons/dispatch` | Administrator | The typed actions `update-status`, `update-check` and `update-upgrade` (arguments `expectedDigest` and `candidateDigest`) give the same answers; the plain `upgrade` action of earlier releases still works and is not pinned. |

No MCP tool maps to these routes. A read-only status tool may be exposed later.

### The upgrade

`POST /api/addons/{id}/upgrade` takes `operationId`, `expectedDigest` (the digest of the
installed package the caller saw), `candidateDigest` (the digest of the candidate the
check resolved) and optionally `generation`. The owner then:

1. refuses, before it records anything, an installed package that is not the expected one
   (`409 stale_installed`), a candidate that is not the one the library resolves now
   (`409 candidate_changed`), an incompatible candidate (`409 incompatible`), a rewritten
   immutable version (`409 integrity_error`), and the same transition under another
   operation ID that has not failed (`409 upgrade_conflict`). A library that cannot be
   read is `503 check_failed`;
2. stages and verifies the candidate, never changing the library, the channel or the
   trusted identity of the package;
3. for an add-on with data, backs it up, drains it and migrates it under the data recovery
   described above, and publishes the new generation only when it starts.

The route records the upgrade and returns at once with the operation in the
`accepted` phase and a `jobId`. The upgrade then runs in the background on the
server's operation queue, the same queue and limit as backend operations
(**Concurrent Backend Operations**): you can submit the upgrades of several
add-ons at once and close the page. The add-on owner still runs one add-on
operation at a time, so they run one after the other. The upgrade shows in
`GET /api/operations` (`isAddon`, `taskType` `upgrade`) with its step, and
`POST /api/operations/{jobId}/cancel` cancels it while it waits or downloads.
The pins are checked again when it starts. A restart fails an upgrade that is
still queued or running with the code `interrupted`; the last good generation
keeps running. Read the result with `operation-status` and the same
`operationId`.

Repeating an `operationId` returns the recorded result and does not run again, from
any frontend. Two requests with the same pins and different operation IDs run once: the
second is `upgrade_conflict`, in flight or finished. Two upgrades to different candidates
from the same installed package are serialized by the installed digest, and the loser is
`stale_installed`. A candidate that fails to stage, fails its compatibility check at
execution, does not start or is canceled keeps the last good generation running, or leaves
the add-on in the explicit recovery state described under data recovery. The previous
installation is never deleted. `409 upgrade_failed` says that the attempt failed; a new
attempt needs a new operation ID. After `outcome_unknown`, read `operation-status` with
the same ID and do not submit a new upgrade.

### Automatic upgrade

By default add-ons upgrade only when an administrator starts the upgrade. The
setting **Update add-ons automatically** (`auto_upgrade_addons` in the runtime
settings, flag `--auto-upgrade-addons` or `LOCALAI_AUTO_UPGRADE_ADDONS`) is off by
default, like the matching setting for backends. When you turn it on, the owner checks
the library of every installed add-on shortly after start and then every six hours,
the same schedule as the backend update check. When a library lists a newer version
for the channel the add-on was installed from, the owner runs the same pinned upgrade
that the **Update** action runs. The digest and signature checks, the compatibility
checks, the data backup and the recovery behavior above all apply, and an upgrade that
fails any of them changes nothing and is written to the log. An automatic upgrade never
changes the library, the channel or the trusted signer. A candidate that failed is not
tried again until the library lists a different one. With the setting off, nothing
upgrades by itself. Each scheduled pass reads the current owner-host policy, so
changes take effect without a restart. If the owner policy is unavailable, the
pass skips upgrades and logs an error; it does not use frontend-local settings.

On a server that keeps upgrade runs, the pass starts one run with the source `auto` for the add-ons it would upgrade, with the same rules, and the run writes its own items to the inbox (see [Automatic updates are runs]({{% relref "/models/upgrade-runs#automatic-updates-are-runs" %}})). A release that waits for approval then ends as a failed item of the run that says it is held. A server without runs upgrades inside the pass, and the next paragraph applies.

At the end of a pass the owner writes one item to the inbox of the administrators when it did something: "Add-ons: 1 updated automatically, 1 waiting for approval". It names the add-ons that were upgraded, the ones that failed, and the ones that wait for an administrator because the new version needs host access that nobody approved (an automatic upgrade never approves). A failure or a wait links to the updates that need you. A pass that did nothing writes nothing, and the same add-on failing or waiting for the same candidate again is not written again, also after a restart. The owner is the only writer, so the item exists once in a cluster. With the setting off nothing is written, and add-on updates are not in the backend digest of the inbox; see [Updates in the inbox]({{% relref "/models/backends#updates-in-the-inbox" %}}).

### On the Changes page

**Admin → Changes** lists the add-ons that have an update, next to the backends, with
the same states: ready, failed, held for approval, and cannot update. The switch
for automatic add-on updates is on the heading of the add-ons. The page shows
the time of the last add-on check and **Check now** reads the library of every installed
add-on again. A held upgrade opens the same approval dialog as in Apps. An upgrade or a
check needs the administrator's own browser session, as everywhere else. See [Backends]({{% relref "/models/backends#the-changes-page" %}}).

### In the page

The Installed list and the management sheet show a badge with the candidate version and
the short digest, and the compatibility reasons of an incompatible candidate. An
administrator gets **Check again** on one add-on, with the time of the last check, and
**Update** when the state is `update-available`. **Update** opens a confirmation that names the
library, the channel, the installed and the new version and digest, and says that the data
of the add-on is backed up first. It then shows progress and, on failure, the error and the
kept version. Anyone else sees the status without actions.

The **Update** action is on the card of the add-on in the list and on its entry in **Find
add-ons**, next to the update notice, and in its details. All of them open the same
confirmation.

When the notice is shown but the update cannot start, the card says why instead of hiding the
action:

| What the card says | Cause | What to do |
|---|---|---|
| Only an administrator can update it | Your account is not an administrator. | Ask an administrator. |
| The update is not confirmed yet | The check did not resolve a candidate to pin (no digest). | Select **Check again**. |
| The library names no build to install | A check ran and the owner still reports an update without a digest to pin. | Check again later. |
| The last check failed | The library could not be read. | Select **Check again**. |
| The update cannot run here, with the reasons | The state is `incompatible`. | None until the host or the platform fits. |
| The library lists this version with different contents | The state is `integrity-error`. It is never an update. | None. |
| The data needs recovery first | The add-on is in the recovery state. | Restore a backup in the details, then update. |
| The latest check found no update | The list showed a cached notice that a newer evaluation no longer supports. | Select **Check again**. |

After **Check again**, the card shows the answer of the check: "Checked just now" (or the
time of the check) and what the check found, for example that the add-on is up to date. When
the check found an update with a digest, **Update** replaces the reason. A check that fails
shows why, and you can run it again.

The Apps page has no bulk update and no check of all add-ons. **Open Changes** in its
bar goes to the Changes page, where **Update N ready** opens a review and then starts an
update run on the server. The run updates the add-ons one at a time, after the
backends; a failure does not stop the others, and a held one waits for approval. And
**Check now** reads the library of every installed add-on again. A check applies
nothing, and an add-on that cannot be checked does not stop the others. Add-ons that
share a library are all checked, whether they are turned on or off, and every one with a
newer build is listed together. An installed version that this server can no longer run
cannot be turned on: the server says so and you update it first.

An update started from the list, the details, **Find add-ons** or the Changes page keeps
running when you leave the page. It appears in the **Running** tab of the Changes page,
with progress and **Cancel**, and in **History** when it ends. Cancel stops the request, and the page then
reads the operation to report what the owner did. The list of updates is kept by the
browser that started them, so it is lost on a page reload. Background tracking continues
across navigation only within the same authentication session. An authentication
refresh, account or permission change, logout initiation, or removal of the
authentication provider expires pending observations. Late replies then cannot
verify an update or publish its result into the new session. This does not undo
an operation already accepted by the server.

While the add-on service restarts (an upgrade restarts it), the page cannot read the
operation and the server answers 503. The page then waits longer before each new read, 2,
4, 8 and up to 30 seconds, and the upgrade says *Waiting for the add-on service to start*
with the time of the next check; **Check now** in the details reads it at once. The Tools
menu of a chat does the same for the state of the Sandbox: it says that the Sandbox is
starting and reads its state again by itself, with the same back-off.

### Trusted publishers

Signed-in administrators can open **Add-ons → Host access → Trusted publishers**.
Import the publisher’s public Sigstore trusted-root file, enter the exact OIDC
issuer and certificate signer identity, and list one fully qualified OCI
repository per line. A repository does not include siblings or descendants.
Review the owner’s SHA-256 fingerprint against one obtained independently
through an authenticated channel to the publisher. A checksum distributed with
the file is not independent. Editing the entry requires another review.

Publisher trust applies only to add-ons. If a library index is verified using
an enrolled publisher, only its add-on entries are available. Backend entries
in that index cannot be listed or installed through the library. This does not
disable separately configured backend galleries or change which entries are
available from an independently public-verified library index.

Adding a publisher does not install an add-on or grant permissions. Removing
one withdraws that trust for future verification without uninstalling add-ons.

Publisher management needs a named administrator’s browser session; an API key
is not a substitute. In the installed add-on’s Trust section, a signature
checked with a repository-scoped publisher is identified separately from a
digest-only check. Its signer is shown without marking the package official.

A successful preview does not guarantee installation. If publisher verification
fails when the operation runs, its failed status records the specific refusal
(for example, an unrecognized publisher or a repository outside the approved
scope). Reopening the operation does not re-run the install.
