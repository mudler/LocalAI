+++
title = "Install and update add-ons"
description = "The Add-ons page, the official library, installing from a file, library sources and the backends in the library."
weight = 12
+++

Find an add-on in a library, install it, and install one from a file. This page also says where libraries come from and which backends a library offers. An administrator does all of this on the **Add-ons** page. For the short version, see the [Add-ons user guide]({{% relref "/addons/user-guide" %}}).

## The Add-ons page

**Installed** lists the add-ons you installed in groups: chat apps, tools and
services, and media and models. The group comes from what the add-on gives
LocalAI. An add-on that serves a messaging connection is a chat app. One that
gives chat tools is a tool. One that has only a page is under media and models.
Each row shows the icon, the name, one state, one line of what the add-on does
and the one action that fits the state: **Open**, **Update** or **Set up**.
**Pin**, **Details** and **Remove** are in the menu of the row.

When something needs setup, one strip above the list says so. It names each
add-on that is not running and each add-on with a connection that cannot answer
yet, for example because no token is saved. **Set up** opens the details of that
add-on.

The details open beside the list. They show what the add-on can do, its
connections, who made it and how it was checked. **Remove** is the last item.
The connections show the agent that answers and who it accepts, in words.

**Find add-ons** shows the library as cards, with a search field and a category
filter. Each card has one control: **Install**, **Installed** or **Update to**
a version. The category comes from what the library says the add-on gives:
tools, a page, or the id of a first-party add-on. The filter narrows the page
of results that is on screen.

### The install queue

Installs from a library run in the background, in the order you queued them.
They share the queue and the limit of backend operations (**Concurrent Backend
Operations** in the runtime settings), and the add-on owner installs one add-on
at a time. You can queue several add-ons at once:

1. In **Find add-ons**, tick **Add to queue** on each add-on to install, then
   choose **Review and queue**. For one add-on, choose **Install**.
2. Review the host access of each add-on and accept it (**Accept and next**, or
   **Skip** to leave one out). Nothing is queued until you finish the last one. When the library lists
   the host operations of the package, the list shows at once. When it does not,
   the server downloads the package to read it first.
3. The add-ons go to the queue. Each row shows the step (queued, resolving,
   verifying, downloading, checking, committing), a progress bar with the bytes
   downloaded, and **Cancel** while the install can still stop.

When UI grants are locked, review still works for library installs. You can
queue an add-on that needs no host access or whose required operations are
already allowed. The review cannot grant missing operations, even with blanket
approval on. Optional operations without a grant stay off. A refused install
says that it was not queued and whether sign-in being off or the administrator
locked the changes. The server checks
the verified package against policy; if a required operation is denied, the
refusal names it when the server supplies its name. This exception for library
installs does not apply to unsigned files.

While UI grants are locked, an update without a review is also held when the
library of the add-on changed its address or signer. The official library is the
exception: its address and signer name the LocalAI release, so they change with
every release. The update proceeds when the new package carries the signature of
the official add-on workflow. An update that is held is reported as
`approval_required`, and one that a deny rule stops as `blocked_by_policy`.

The queue does not turn an add-on on. When its install ends, the add-on shows in
**My add-ons** as off: turn it on there. The notification center tells you when
an install ends, fails, or needs you.

Each install is an operation of the server, like a model or backend install, so
it also shows in the operations list of the other pages. Cancel works while the
install waits and while it downloads; the server removes what it had downloaded.
Once the package is being written, the install can no longer stop.

The server checks the package again when it installs it. If the verified
package asks for host access that you did not review, the server installs and
grants nothing, and the row asks you to review the add-on again. A failed
install offers **Retry**, which asks for the host access review again, and
**Dismiss**.

The queue is not kept across a restart of the server. An install that is queued
or running when the server stops is recorded as interrupted, and is never
started again by itself: queue it again.

With several frontends, each frontend runs the installs that were queued
through it, and the add-on owner still runs one add-on operation at a time. The
rows show on every frontend. The download progress in bytes shows only when the
frontend and the add-on owner are the same process; otherwise the row shows the
step only.

An upgrade through `POST /api/addons/{id}/upgrade`, and an add-on item of an
[upgrade run]({{% relref "/models/upgrade-runs#add-on-items" %}}), is an upgrade
run of one item or part of a larger run: while another run runs it is refused
(the route answers `409` with type `run_active`), and its answer adds the run. A run
upgrades an add-on for the administrator who started it, with the same checks
and the same browser session rule as the explicit upgrade.

An install from a file (see [Install from a file](#install-from-a-file)) does not
use the queue. It runs at once, and you can close its dialog while it runs: the
page then shows the install in progress, on the row of the add-on when it is an
upgrade. If it fails after you closed the dialog, the page shows the reason in a
notice that stays until you close it. **Try again** opens the dialog on the same
file with a new review, because the first approval is used up.

The approval of an upgrade that waits for host access (**Review and approve**) goes
to the same queue. After you approve, the dialog can be closed. The row of the
add-on shows the upgrade as queued ("Queued, waiting for a free slot"), then
running with its progress, then the result, as for any other upgrade. **Cancel**
on the row, or in the dialog when you open it again, stops it while it waits and
while it can still stop. After a cancel the row returns to its state, the
version that runs keeps running, and the approval is asked again.

If the new version does not start, the previous version keeps running and the
page shows a generic failure. The server log has the reason in the
`Addon operation failed` line. It names a stage, for example
`process_exited_before_handshake`, `readiness_timeout` or
`executable_missing`, and, when the process ended, its exit status and the last
line that it wrote (cut to 200 bytes, without credentials). The log is the only
place with this text; it is not part of the API answer.

The API is `POST /api/addons/host-grants/queue`, which takes the same approval
as `POST /api/addons/host-grants/install` for each add-on and answers with the
job ID of each install. An item with `"action": "upgrade"` queues the upgrade of
an installed add-on (the pins `expectedDigest` and `candidateDigest` are optional,
both or neither); without `action` the item is an install. A local file is never
queued. Like every change of host access, it accepts only the
administrator's own browser session. Read the progress with `GET /api/operations`
(the rows with `isAddon`) and cancel with `POST /api/operations/{jobID}/cancel`.

### Add-on icons

Every add-on has an icon. The page picks it in this order:

1. **The icon file of the add-on.** Set `ui.icon` in the manifest to a path in
   the package. The file is a PNG, WebP or JPEG of at most 256 KB, never an
   SVG. Make it 256 by 256 pixels, a rounded tile with the mark drawn on it, so
   that it reads on a light page and on a dark page. First-party add-ons commit
   this file as `ui/icon.png`.
2. **A generated tile.** An add-on built with the shared builder
   (`addons/internal/uibuild`) and without an icon file gets a tile of its own
   colour with a white line glyph. Pass `glyph` to the builder to choose one of
   the glyphs in `addons/internal/uibuild/glyphs.mjs`.
3. **A drawn tile in the page.** The host serves an icon file only for an
   installed package. For an add-on that is not installed, or whose file does
   not load, the page draws a tile with a glyph of its own icon set for the
   first-party add-ons it knows, and the first letter of the name for any other.

The page never loads an icon from another host.

#### The glyph

The chat composer draws an add-on button like the host's own buttons: a
one-colour glyph in the text colour, not the coloured tile. Set `ui.glyph` in
the manifest (feature level 14) to a PNG or WebP of the mark alone, white on a
transparent canvas. Only the alpha channel counts. Without a glyph the button
shows the first letter of the title in an outline. The gallery, settings and
the other pages keep the tile.

First-party add-ons commit the glyph as `ui/glyph.png` next to `ui/icon.png`,
and the builders copy it into the package. Make it from the icon with:

```sh
node addons/internal/uibuild/glyph.mjs addons <id>
```

It keeps the white mark of the tile, with smooth edges, and makes the tile
transparent. A test fails when a committed glyph is not the one the script
makes from the committed icon, so run the script again after you change an
icon.

The first-party add-ons for services (Slack, Telegram, Discord, GitHub, Gmail,
Google Drive, Home Assistant and Jellyfin) use the logo mark of the service on their tile, taken
from [Simple Icons](https://simpleicons.org) (CC0 data) and drawn in white on
the add-on colour. The mark identifies the service the add-on connects to. The
trademark stays with its owner, and the mark does not mean that the owner made
or endorses the add-on. Record the source and version in `ui/ICON-SOURCE.md`
next to the icon. When no mark is available, as for PiKVM, ship a generated
tile with a generic glyph. For a third-party add-on, use a company mark only
when you have the right to.

## The official library

On the first start, when the owner has no `sources.json` in the `addons` folder yet,
LocalAI registers one library with the ID `official`. It is a YAML index of the
first-party add-ons (Tables, Voice, Face, Fine-tuning, Quantization, Studio, Talk, Simple Office,
Sandbox and Web, plus the other first-party add-ons including Google Drive and Gmail). The index has one entry for each enabled platform of each add-on, so an
install on Linux (amd64 or arm64), on macOS (Apple silicon or Intel) and on Windows (amd64) finds the add-ons for
its own platform. The Sandbox add-on runs on Linux, and on macOS with Apple silicon through Virtualization.framework. It has no package for macOS on Intel. Its Windows package runs the Linux add-on in WSL 2, and it stays disabled until a Windows runner with WSL shows its native check passing, so the
official library has no Sandbox entry for Windows yet.

Which index the library reads depends on the build:

| Build | Index | Entries | Signer the library requires |
|---|---|---|---|
| A release (the version is a `v<semver>` tag) | `addons-index.yaml`, an asset of that GitHub release | Pinned by digest to the packages the release built | The package workflow run of that tag (`refs/tags/v<semver>`) |
| Any other build (master, a source build, a commit after a tag) | `gallery/addons/index.yaml` on the master branch | The mutable `development` builds | The package workflow run on master (`refs/heads/master`) |

```
https://raw.githubusercontent.com/mudler/LocalAI/master/gallery/addons/index.yaml
https://github.com/mudler/LocalAI/releases/download/v<version>/addons-index.yaml
```

So a release installs the immutable, tag-pinned packages that the same release built and
signed, and never a development build signed by master. The first start writes the index
and signer of the running build into `sources.json`. After an upgrade, the next start moves
the `official` library to the index and signer of the new build; a library that you pointed at
another URL is left as it is.

GitHub answers a release asset URL with a redirect to a short-lived URL on its object
store. LocalAI follows a redirect of a library index or of an archive download only to an
https URL on a GitHub download host (`github.com`, `raw.githubusercontent.com`,
`objects.githubusercontent.com`, `release-assets.githubusercontent.com`), at most five
times, and never to an address on a private network. It does not send the credential of
the library to the redirect host. Any other redirect fails the refresh, and the server log
names the reason. The content keeps its own checks: the signature policy of the library and
the digest of each entry.

A library behind another CDN, object store or mirror can list those hosts in
`redirectHosts` (**Redirect hosts** on the Libraries tab): at most eight plain host
names, without a scheme, port or wildcard. The same rules apply to them as to the GitHub
hosts. A redirect that stays on the host of the library is followed without listing it,
still over https and still only to a public address. Sending `"redirectHosts": []` with
`catalog-source-save` clears the list; a save without the field keeps it.

The index has the same format as the other libraries (see
[Catalog document and limits]({{% relref "/addons/contract-reference/packages-and-runtime#catalog-document-and-limits" %}})). A package that the named
workflow run did not build and sign is refused at install.

`gallery/addons/index.yaml` is generated, never edited by hand:

```bash
sh scripts/addons/catalog.sh --channel development \
  --repository quay.io/go-skynet/local-ai-addons --out gallery/addons/index.yaml
```

CI runs the same command with `--check` and fails when the committed file is stale, for
example when a platform is enabled in `addons/<id>/package/platforms.yaml` or a manifest
changes. The release index is rendered by the add-on package workflow when a `v<semver>` tag
is pushed and attached to the release when it is published (see
[Preparing a release](https://github.com/mudler/LocalAI/blob/master/.agents/preparing-a-release.md)).

### Add-ons that are not built in

Studio, Talk, Voice, Face, Fine-tuning, Quantization, Simple Office and Web are not part of the LocalAI
binary or image. A fresh install has none of them. The old links to the pages they replaced
open the add-on page, which says the add-on is not available
until it is installed.

To get them on a new install:

1. Sign in as an administrator (with authentication off, you already are one) and open
   **Add-ons**, then **Find add-ons**. The list is the official library for this machine's
   operating system and architecture.
2. Pick the add-on and choose **Install**. The add-on goes to the install queue (see
   [The install queue](#the-install-queue)). The install checks the signature
   against the library policy before anything runs. When it ends, turn the add-on on. Studio is the usual first one: it holds the
   image, video, 3D, speech, sound and audio tools.
3. The add-on then appears in **My add-ons**. Use **Show in sidebar** to pin it.

An install needs the network to reach the library and the package registry. A machine
without it can run a private library (see [Private catalog service]({{% relref "/addons/contract-reference/packages-and-runtime#private-catalog-service" %}})) that
mirrors the packages. `--addons-official-library=false` starts without the official library, and
`--addons-enabled=false` turns the add-on owner off, so nothing can be installed.
Installed add-ons live in the `addons` folder under the data path, so keep that path on a
volume in a container, or the add-ons must be installed again after the container is replaced.

The first start writes `sources.json`, and from then on that file is the record of
your choices. If you remove the `official` library (in the Add-ons page or through the
source routes), it stays removed, and a `sources.json` you already have is never
changed. To start without it, set `--addons-official-library=false` before the first
start. To get it back, add a source with the URL above, or enable it again (see
[Library sources](#library-sources)).

### Upgrading: Studio and Talk are add-ons now

Studio (image, video, 3D, speech, sound and audio) and Talk (realtime voice) used
to be pages of LocalAI. They are add-ons now, and two things change at the upgrade:

- **Nothing is installed for you.** No add-on is preinstalled. Studio and Talk
  appear only after an administrator installs them from the library (see
  [Add-ons that are not built in](#add-ons-that-are-not-built-in)). Until then the
  old links open a page that says the add-on is not available.
- **Users need the `addons` feature.** With authentication on, every add-on page is
  behind the `addons` feature, which is off by default for a user. A user who had
  the image, speech or realtime features but not `addons` loses Studio and Talk at
  the upgrade. The upgrade does not grant `addons` to anyone. An administrator
  always has it.

To restore access:

1. Install Studio and Talk: **Add-ons**, **Find add-ons**, then **Install and turn
   on** for each. A machine with no access to the network installs them from a
   private library that mirrors the packages (see
   [Private catalog service]({{% relref "/addons/contract-reference/packages-and-runtime#private-catalog-service" %}}) and
   [Library sources](#library-sources)).
2. Grant the `addons` feature to each user who should keep them, in
   **Administration → Access → Users** (see [Chats permissions]({{% relref "/administration/chats-deployment#permissions" %}})
   for the same screen). The calls the pages make still need the user's own
   features: `images` for an image, `audio_speech` for speech, and so on.

With authentication off there are no user features: the one person is an
administrator and sees every installed add-on.

**Release notes.** The paragraph below is ready to copy into the release notes:

> **Studio and Talk are add-ons.** Studio (image, video, 3D, speech, sound and
> audio) and Talk (realtime voice) moved out of LocalAI into add-ons. Nothing is
> preinstalled: after the upgrade an administrator installs them from **Add-ons →
> Find add-ons** (an air-gapped host uses a private library that mirrors the
> packages). With authentication on, the add-on pages need the `addons` feature,
> which is off by default and is not granted at the upgrade, so users who used
> Studio or Talk lose access until an administrator grants `addons` to them in
> **Administration → Access → Users**.

## Install from a file

You can install an add-on from one file, with no registry. Use it for an add-on
you built yourself, for a build you want to try before it is published, and for
a host that cannot reach a library. The file is an unsigned add-on zip,
described here, or a [signed bundle](#signed-bundles) (see
[Install a signed file](#install-a-signed-file)).

A zip holds one add-on for one platform. It holds the files of the add-on
package: `manifest.json`, the executable, the UI files and icon, the skills and
the files the platform needs at run time. It also holds `zip-manifest.json`,
which lists each file with its sha256 and size. The file name is
`<id>-<version>-<os>-<arch>.zip`. A `.sha256` file in `sha256sum` format goes
with it.

### Trust

Nothing signs an add-on zip, so LocalAI cannot tell who made it. The zip checks
the files against the digests it lists. That finds a damaged or mixed-up file.
It does not prove where the file came from. You choose what you install: an
add-on from a file is trusted as far as you trust the file. LocalAI does not try
to protect you from a hostile add-on that you install on purpose.

The install dialog shows, before you confirm:

- the sha256 of the whole file, the add-on ID and version, the platform and the
  host API range of the manifest;
- the host operations the add-on asks for, in the same step as for a library
  add-on. A local file is never official, so the official-only blanket approval
  grants it nothing;
- the notice "Local file, unsigned";
- the operations that this deployment cannot run, in a separate block ("not
  available on this deployment"). On a deployment with distributed mode or
  separate add-on roles, these are the node-bound operations. An optional one is
  listed and cannot be approved; the install goes on without it. A required one
  blocks the install. The same block shows in the upgrade approval. **Host
  access** refuses to add such an operation to an add-on, and still lets you keep
  or remove one that the add-on holds. See [Host
  policy]({{% relref "/addons/contract-reference/host-policy#the-install-step" %}}).

### Unsigned files that ask for control

This section covers every unsigned package: a file from **Install from file**,
and a package from a library that requires no signature. A package can ask for
control of the instance: a privileged
[host operation]({{% relref "/addons/contract-reference/host-operations" %}}),
or registry hosts in `capabilities.credentialHosts`. For such a package the
install dialog and the upgrade approval say: "Nothing signs this file, so
LocalAI cannot tell who made it. It asks for control of this instance,
including its download credentials." You must also tick "I trust this file and
want to give it this control." The box is empty at the start, and empty again
for another package or a new review.

The server enforces the tick. The approval body of
`POST /api/addons/host-grants/install` and of each item of the queue must hold
`"approve": {"acknowledgeUnsigned": true, ...}` for an install and for an
upgrade or replacement. Without it the answer is `unsigned_not_acknowledged`
and nothing is installed. This applies also when the privileged operation is
optional and you leave it unticked. The preview says that a package needs it
with `acknowledgeUnsignedRequired`.

- An install or upgrade with no approval is refused with `approval_required`. An
  automatic upgrade holds the new version and asks for your approval. The old
  version keeps running.
- Only an administrator's own browser session can approve. API keys and the
  command line cannot.
- The grants of an unsigned package belong to its exact bytes, so a newer one
  needs a new approval.
- A lock of the UI grants and the deny rules still win. Under a lock, a file
  that asks for control cannot be installed, and neither can a library package
  that would hold a privileged operation. A library package whose privileged
  operations stay off installs and upgrades without the tick.
- Blanket approval never grants a privileged operation.
- The host audit records who ticked the box (`acknowledge-unsigned`).

### Install

On the Add-ons page, an administrator selects **Install from file** and picks
the zip. The server checks the file and shows the install dialog. Then:

- A new add-on is installed and turned on.
- A file with the same ID as an installed add-on and a higher version is an
  upgrade. It goes through the same generations, backup, migration and recovery
  as every upgrade. It does not change whether the add-on is on or off.
- A file with the same version as the installed one is refused.
- A file with a lower version is refused unless you tick the confirmation in the
  dialog. An older version may not read data that a newer version wrote. The
  data format rules of recovery still apply to it.
- An add-on that came from a library, or from a signed file, and one that came
  from an unsigned zip have different trusted identities. When the add-on has
  retained data, the owner refuses a switch between them. To switch, uninstall
  the add-on and delete its data, then install the other one. The one exception
  is that an administrator can [move an uploaded add-on to a
  library](#move-an-uploaded-add-on-to-a-library) and keep the data.

From a terminal, `local-ai addons lint <file>` checks a zip against the add-on
contract and lists every problem (see [Lint an add-on]({{% relref "/addons/lint" %}})).
`local-ai addons inspect <file>` checks a zip on your machine
and prints what it holds. `local-ai addons install <file>` checks it, uploads it
to a running server and prints the link of the page that finishes the install:

```bash
local-ai addons install dist/addons/web-0.1.0-linux-amd64.zip \
  --target http://localhost:8080 --api-key "$LOCALAI_API_KEY"
```

The command never installs by itself. The install needs the host access review
and the confirmation of an administrator in their own browser session, like
every change of what an add-on may do on the host. `--target` and `--api-key`
come from `LOCALAI_TARGET` and `LOCALAI_API_KEY` when you leave them out.

### Install a signed file

**Install from file** also takes a [signed bundle](#signed-bundles). The server
verifies its signature before it extracts anything, against the signer that the
bundle states. A bundle that states no signer is refused. The server uses the
public Sigstore trust root, so a host with no copy of it needs network access
for this step.

For a **new** add-on with no prior installation, retained data or inherited
grants, an authenticated administrator may see **Publisher unverified** in two cases:

- The transparency entry is absent, but the currently valid signing certificate,
  SCT, identity and payload signature pass the host's other checks.
- For a compatible bundle from an unfamiliar authority, the payload signature
  matches the exact OCI digest using the public key in the file. The publisher
  and transparency entry **are not verified**. Upload only the ZIP; no key,
  trust root or extra setting is needed. A signature made by an attacker with
  their own key can pass this integrity check. Approve only a file you obtained
  independently and intended to install.

This second case is limited to a current P-256 code-signing leaf, one SCT and
one SHA-256 hashedrekord inclusion promise from unfamiliar authorities. The
owner checks the signature, certificate identity claims against the stated
policy, and the log record’s certificate, signature and digest bindings. It
cannot authenticate the certificate issuer, SCT, log promise or signing time:
consistent forgeries are indistinguishable from genuine private-authority
signatures. The publisher's claims confer no signer or library privileges.
The ordinary host trust must be available to distinguish unfamiliar keys.
Known issuer or log conflicts, configured library claims, expired certificates,
additional entries, inclusion proofs and unsupported formats are refused
rather than dropping evidence. Ordinary verified installs are unchanged.

Compare the whole-file
SHA-256 and the file-supplied ID and version. **Allow this file once** does
not install anything. Select the operations, review their credential hosts,
approve the permissions, then choose **Confirm install**. Cancelling leaves
inventory and grants unchanged.

Permission to confirm expires after five minutes. An installed or cancelled
outcome remains readable for ten minutes in the same administrator session;
reading it cannot repeat the installation. A stale review requires a fresh upload. After a lost reply use
**Check status**, not a second confirmation. The receipt and owner operation
journal record the file digest, actor, time, reason and explicit grants; no
signer or library is registered. This choice is not available from an API key,
preinstall, update or library operation.

An operator can disable one-file publisher exceptions on the add-on owner
with `--addons-require-verified-manual-files` (or
`LOCALAI_ADDONS_REQUIRE_VERIFIED_MANUAL_FILES=true`). This does not change
the verification policy of a library or a deployment preinstall, and does
not change the separate unsigned ZIP format.

When this server already has a library with the ID that the bundle names, the
address must be the same and the signature must also pass the policy of that
library. A bundle of a library that an administrator removed is refused. A
bundle that names a new library ID with the address of a library that this
server has, or removed, is refused with `library_url_in_use`. Another spelling of
the same address counts as the same address. (Only a library that LocalAI ships
keeps a record of its removal.)

The dialog shows, in place of the "unsigned" notice, the signer, the sign-in
provider that vouched for the signer, and the library address. The signature
covers the signer and the package. It does not cover the library ID or address:
they are what the file states. Check them before you approve. The approval holds
for the signer and library that the dialog showed.

An upload or a preview adds no library. When the install completes and this
server does not have the library, LocalAI adds it, with the signer as its
signature policy. Later releases then come from the library like those of any
library add-on. A failed install adds no library. The receipt records the
library, not `local-file`.

A library that a file added serves only the add-ons that you installed from its
files. The library page does not list its other add-ons, and LocalAI installs
and offers updates for none of them. This does not change when another library
is off, not yet fetched or failing. It never conflicts with another library.

To browse such a library, add it yourself: remove it and add it again, with the
same ID and address. You can also add its address under another ID. A library
that the deployment's preinstall file names is not limited in this way.

When the add-on is installed or has retained data, a signed file must come from
the same library ID and channel as the installed package, with the same data
format or a newer one. For a library that this server does not have, the signer
must also be the same: the label and the whole signer policy (sign-in provider,
identity or identity pattern, and source repository). A package that an earlier
release installed records only the label, and only the label is compared.
Otherwise the install is refused with `identity_changed`
or `incompatible_data_format`. Data that an unsigned zip wrote is not given to a
signed file, also after an uninstall that kept the data. To switch,
[delete the data]({{% relref "manage-addons#purge-of-retained-data" %}}), or
[move the add-on to a library](#move-an-uploaded-add-on-to-a-library) that
offers it.

`local-ai addons inspect` and `local-ai addons install` read add-on zips only.

### Move an uploaded add-on to a library

You installed an add-on from an unsigned zip, and a library now offers a signed
release of it. An install or upgrade from that library is refused, because the
new publisher would get data that another package wrote. As an administrator you
can approve exactly that, once: on the page of the add-on, select **Move to this
library**. The button shows only for an add-on from an unsigned file that a
library with a required signature lists.

The dialog names where the add-on comes from now and where it moves to, with the
signer and the host operations that the new package asks for. Tick that the new
publisher gets all the data of the add-on, then select **Move**.

The server moves the data only when all of these are true:

- The installed package, or the package that wrote the retained data, came from
  a file with no signature. A signed file, a file that you allowed once with
  **Publisher unverified** and a library package do not qualify. Data never
  moves between two signed publishers: a move is also refused when an earlier
  installed version of the add-on was signed by someone else.
- The target is a signed release of a configured and enabled library, of the
  same add-on. The signature passes the policy of the library, or a publisher
  that you [enrolled]({{% relref "/addons/manage-addons" %}}#trusted-publishers) for it.
- The version is not older. Versions compare as semantic versions, so `0.4.0` is
  newer than `0.3.6-dev.4`.
- The data format is the same or newer.
- Host grants can be changed: sign-in is on and the deployment does not lock
  them.

What a move does:

1. It takes a [recovery backup]({{% relref "/addons/manage-addons" %}}#backups).
   When the backup fails, nothing changes.
2. It upgrades the add-on in place, without an uninstall. The agent choices,
   connections, permissions and notices of every person stay, and the add-on
   stays on or off.
3. Operations that were approved for the uploaded package alone, such as
   operations that control the instance and registry credential hosts, need your
   approval again.
4. When the new package does not start, the server puts the backup back and the
   previous version runs again, also when the new package uses a newer data
   format.
5. The install journal of the owner records the move: who, when, and the old and
   new origin, version and digest.

The move is one way. The data cannot go back to an unsigned file, and a backup
taken before the move cannot be restored while the add-on comes from the
library.

The page offers the move for an installed add-on. For retained data of an add-on
that you removed, install the same file again and then move it, or use the API.

Only your own browser session can move data. An API key, a bearer token, an MCP
session, an agent, an add-on, an automatic update, the install queue and a
preinstall file cannot. The API is the host access API:

- `POST /api/addons/host-grants/preview` with `"move": true`, `sourceId`,
  `addonId` and `version`. The answer has `move.previousReceipt`, which names the
  package that the data comes from.
- `POST /api/addons/host-grants/install` with the approval, action `upgrade`
  (`install` for retained data) and
  `"move": {"previousReceipt": "...", "confirm": true}`. The header
  `X-LocalAI-Confirm` is `addonId@digest@previousReceipt`.

The approval holds for the two packages that the preview showed. When either one
changed in the meantime, the answer is `approval_stale`. Other refusals are
`move_source_not_upload`, `move_target_unverified`, `move_other_addon`,
`move_version_older`, `move_other_publisher` and `incompatible_data_format`.

### Going back to an older LocalAI

Two files in the `addons` folder of the data path get fields that a LocalAI
before signed files and privileged operations does not know. That LocalAI
refuses a file with an unknown field as a whole:

- `host-grants.json` gets them when an administrator approves a privileged
  operation (such as `credentials.set`, `p2p.relays.credential.set`, `branding.set` or
  `setup.complete`) or the hosts of `credentials.set` or `p2p.relays.credential.set`. The older LocalAI starts, logs that
  the host grants store is unreadable, and no add-on can call any host
  operation.
- `sources.json` gets them when an install from a signed file adds its library.
  The older LocalAI does not start: it cannot read its add-on libraries.

Before you go back, do this on the newer LocalAI:

1. Uninstall the add-ons that hold a privileged operation. An uninstall removes
   the grants of the add-on with their new fields. You can keep the data of the
   add-on.
   A [required add-on](#required-add-ons) cannot be uninstalled: first set
   `"required": false` in its preinstall entry, or remove the entry, and restart.
2. On the **Sources** tab, remove each library that a signed file added.

You can also stop LocalAI and put back copies of the two files that you made
before the upgrade. The grants and libraries made since then are then lost.

### When sign-in is off or the grants are locked

An unsigned file installs only where UI host grants work. While sign-in is off,
and when a deployment locks the UI grants, the owner refuses to stage a file
(`403 locked_by_deployment`) and the dialog says so. Turn the UI grants on
knowingly with `--addon-host-ui-grants-without-auth`, or turn sign-in on. A
package from a file replaces a package from another library or signer only with
the approval of the dialog, like any package from another source.

### What the server does with the file

The routes are administrator-only. `POST /api/addons/files` takes the file as a
multipart form with one part named `file`. An administrator's session or API key
can stage a file, because staging runs nothing and changes no add-on.
`GET /api/addons/files/{fileId}` reads a staged file and
`DELETE /api/addons/files/{fileId}` removes it. The answer of the upload has the
file ID, the sha256, the add-on ID, title, version, platform and API range, the
host operations the manifest asks for, how the file relates to the installed
add-on (`new`, `upgrade`, `same` or `downgrade`) and the origin. For a signed
bundle the origin is "signed file", and the answer also has `signed`, `signer`
(empty for the official library, which sets `official`), `issuer`, `libraryId`,
`libraryUrl` and `newLibrary`. The approval of a signed bundle binds to the
signed digest that `preview` answers, not to the sha256 of the file.

The owner keeps the file in a private folder of its own storage for one hour.
The file belongs to the user that uploaded it, and no other user can read or
install it. The owner deletes the folder at start and the file after the
install. The install is the host access `preview` and `install` with
`sourceId` set to `local-file` and `version` set to the file ID. They keep every
rule of the host access routes: only the administrator's own browser session can
install, the preview nonce and the digest bind the install to this file, and the
install body has `downgrade: true` to confirm an older version. The plain
`dispatch` install does not take a file. No MCP tool maps to these routes.

The owner refuses a file, with the rule it broke as the error type, when:

| Type | Rule |
|---|---|
| `bad_zip` | It is not a zip, it is damaged, it is empty or it uses an unsupported compression. |
| `unsafe_path` | A path is absolute, has `..`, a backslash, a drive letter or a NUL, is not clean, or repeats (also when only the case differs). |
| `unsupported_entry` | An entry is a link or a special file. |
| `too_large` | The zip, or the files together, are over the add-on size limit (512 MiB). |
| `too_many_files` | It holds more than 10000 files. |
| `compression_ratio` | A file over 1 MiB expands more than 200 to 1. |
| `bad_manifest` | `zip-manifest.json` is missing or invalid, or `manifest.json` does not match it. |
| `digest_mismatch` | A file is missing, extra, or has another size or sha256 than the list. |
| `wrong_platform` | The zip is for another operating system or architecture than the host. |
| `bad_mode` | A file other than the declared executable has an executable bit. |
| `bad_bundle` | A signed bundle is incomplete or its descriptor is invalid. |
| `bundle_refused` | The signature, signer or library of a signed bundle did not pass. The server log has the cause. |
| `library_removed` | An administrator removed the library of a signed bundle. |
| `library_url_in_use` | A signed bundle names a new library with the address of one that this server has or removed. |

The add-on package rules apply after that, as for a library package: the
manifest against the host, the executable, the UI files, the icon and the skills.
A manifest that needs a newer LocalAI or another UI SDK range is 403 with the
error type `needs_newer_host` or `sdk_incompatible`, as
[Feature level]({{% relref "/addons/contract-reference/manifest#feature-level" %}})
and [SDK versions]({{% relref "/addons/contract-reference/manifest#sdk-versions" %}})
describe. The owner sets the file modes itself.

In a deployment with a separate owner, you upload to any frontend. The frontend
keeps no copy: it sends the bytes to the owner in chunks of 1 MiB over the
signed carrier, and the owner enforces the size limit while it receives them.
The owner must be a version that knows the file calls, or the page says that the
owner is unavailable.

### Build a zip

`make addons-zip` builds the zip files from the add-ons in the repository. It
calls `scripts/addons/package.sh` to build and verify the OCI package of each
add-on and platform, then writes the zip from that verified package. There is no
second build path: the zip holds the same files as the registry package.

```bash
# One add-on, for the platform of this machine
make addons-zip ADDON=web

# Every add-on, for the platform of this machine
make addons-zip

# Other platforms need the native executables
make addons-zip ADDON=web PLATFORMS=linux/amd64,darwin/arm64 \
  ADDON_EXECUTABLES=/path/to/executables
```

The files go to `dist/addons` (`ADDONS_ZIP_DIR` changes it):

```text
dist/addons/web-0.1.0-linux-amd64.zip
dist/addons/web-0.1.0-linux-amd64.zip.sha256
```

| Variable | Meaning |
|---|---|
| `ADDON` | One add-on ID. Without it, every add-on that has a platform file. |
| `PLATFORMS` | A comma-separated list of `os/arch`. The default is the platform of this machine. |
| `ADDON_EXECUTABLES` | For a platform other than this machine: a folder with `<os>-<arch>/<executable name>`, built natively. |
| `ADDON_VERSION` | The version. The default is the version in the manifest of the add-on. |
| `ADDON_LOCAL_CHECK` | Set it to build a platform that the platform matrix has not enabled yet. |
| `ADDON_ROOT` | The folder of an add-on that lives in another repository. See [Build an add-on in your own repository](/features/addon-sdk/). |
| `ADDON_EXECUTABLE` | A built executable to pack, instead of building one. Use it with one platform. A relative path is relative to the directory where you start `make`. |
| `ADDONS_ZIP_DIR` | The output folder. |

The build needs Go and Node.js, as `package.sh` does. No add-on needs a C
toolchain. Without `ADDON`, the Sandbox add-on is skipped unless
`SANDBOX_GUEST_IMAGE` is set, because its executable needs the reference of its
guest image (see `scripts/addons/package.sh`). The same layout gives the same
zip bytes, so you can rebuild a file and compare the sha256.

To build and install one add-on:

```bash
make addons-zip ADDON=web
local-ai addons install dist/addons/web-0.1.0-linux-amd64.zip
```

## Signed bundles

A signed bundle is one file that carries a signed add-on release for one
platform, so that you can move it to a host with no access to a registry. It is
a zip file that holds:

| Entry | Content |
|---|---|
| `localai-bundle.json` | The add-on, version, platform, image reference, signed digest, and the library with the signer it requires. |
| `signature.sigstore.json` | The Sigstore bundle of the signature, as the registry holds it. |
| `oci-layout`, `index.json`, `blobs/sha256/` | An OCI layout with the signed index (or manifest) byte for byte, and the manifest, config and layers of one platform. |

Export a release on a machine that can reach the library and its registry:

```bash
local-ai addons export <addon-id> \
  --source <library-id> \
  --version <version> \
  --platform linux/amd64 \
  --out <addon-id>-linux-amd64.bundle.zip
```

The command reads the library sources under `--data-path`, as `local-ai library`
does, so the server does not need to run. `--version` takes a version or a
channel of the library. The library must require a signature. For a private
registry, the command uses the same registry credentials as the server.

The command checks that each file in the bundle matches its digest. It does not
verify the signature: the host that installs the bundle does that, with its own
trust root and the signer it expects. Nothing signs `localai-bundle.json`, so
the signer it names is only a claim of who made the file.

An image can have more than one signature, for example after the signing
repository was renamed. An install from a library accepts it when one of the
signatures satisfies the signer policy by itself. A bundle holds one signature:
the export takes the one that satisfies the policy of the library, or the first
one when none does.

A bundle is limited to 512 MiB and 10000 files. Install it with
[Install from file](#install-a-signed-file), or at start with a preinstall file.
`local-ai addons install` does not read signed bundles.

## Preinstall add-ons

A preinstall file names add-ons that LocalAI installs at start from signed
bundles, with no network. Use it for an image or a deployment that must come up
with an add-on already there. Name the file with `--addon-preinstall` or
`LOCALAI_ADDON_PREINSTALL`:

```json
{
  "schemaVersion": 1,
  "trustedRoot": "/etc/localai/trusted_root.json",
  "addons": [
    {
      "id": "fixture-distro",
      "bundle": "/usr/share/localai/fixture-distro.bundle.zip",
      "required": true,
      "credentialHosts": ["registry.example"],
      "library": {
        "id": "fixture",
        "url": "oci://registry.example/lib:latest",
        "channel": "",
        "issuer": "https://issuer.example",
        "identity": "https://ci.example/release"
      }
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `trustedRoot` | Required. A Sigstore trusted root file, at most 1 MiB. Signatures are verified against it, offline. |
| `id`, `bundle` | The add-on and the absolute path of its signed bundle. At most 32 add-ons, each listed once. |
| `library` | The library the bundle belongs to. `id`, `url` (`oci://` or `https://`), `issuer` and either an exact `identity` or an anchored `identityRegex` are required. A pattern requires `sourceRepository` (an exact HTTPS caller repository); an exact identity can also pin the caller. `channel` must be the channel the bundle was exported from, or empty when it has none. The bundle's signature must satisfy this deployment signer policy, whatever the bundle states. |
| `required` | Optional. `true` stops anyone from turning off, removing or purging the add-on. See [Required add-ons](#required-add-ons). |
| `credentialHosts` | Optional. The hosts for which the add-on may set a credential with `credentials.set` (registry hosts) or `p2p.relays.credential.set` (the hosts of relays), when the policy file grants that operation. For a relay, the host is the DNS name or IP address of the relay address, without a port; name it that way. They apply only to the package that matches `library`. It takes `host` or `host:port` names, without a scheme, path, wildcard or user. See [Registry credentials]({{% relref "/addons/contract-reference/host-operations#registry-credentials" %}}). |

The file is at most 64 KiB and is read once. An unknown, repeated or `null`
field, a relative path or an invalid value stops the start.

At each start, for each entry:

- A missing add-on is installed and enabled, before any add-on process starts.
  This includes an add-on in the file that you uninstalled: it is installed
  again. Remove its entry to keep it away.
- A bundle older than the version that last used retained data is not installed
  over that data. The entry fails and the data is not changed.
- An older installed version is upgraded once the add-on owner runs, as a
  library upgrade is: data is backed up first. A disabled add-on stays
  disabled.
- The same or a newer installed version is left as it is. A bundle never
  downgrades.
- The library is added when the host does not have it, after the entry passes
  its checks. A library with the same ID and another URL or signer fails the
  entry and is not changed.
- A library that you added, or that a preinstall added, and that you remove is
  added again at the next start, when the entry passes its checks. A library
  that LocalAI ships (such as the official one) stays removed. An entry that
  names it fails with `library_conflict`, and its add-on is not installed or
  upgraded.

An upgrade of an add-on with data takes a backup first. When such an upgrade
does not complete, LocalAI does not try that bundle again: each start reports
`upgrade_failed_before` and takes no new backup. A bundle with another signed
digest is tried. A start that stops during the upgrade counts as a failure. To
try the same bundle again, remove `preinstall-failed.json` from the add-on
folder (`addons` in the data folder) while LocalAI is stopped. A bundle that is
refused for a missing host operation, another signer or another data format is
not held: it is checked again at the next start. A refusal that comes later is
held, also when no backup was taken, for example while another backup operation
runs or when the add-on needs recovery.

An upgrade, or a reinstall over retained data, must keep the library ID,
channel and data format of the installed package. When the host does not have
the library, the signer must also be the recorded one. While an entry fails
that check, LocalAI does not add its library.

### Backends from your own gallery

An add-on that installs backends with `backends.install` gets them from the
backend sources of the server. By default, the first start registers the
official backend library, and the server then reads the library and not the
galleries of `LOCALAI_BACKEND_GALLERIES`. A deployment that ships its own
backend gallery sets `--addons-backend-library=false`
(`LOCALAI_ADDONS_BACKEND_LIBRARY=false`) on every start, with the gallery in
`LOCALAI_BACKEND_GALLERIES`. Otherwise `backends.install` of a backend that is
only in that gallery fails.

### Required add-ons

An entry with `"required": true` protects the installed add-on while the
preinstall file lists it that way. The file is read once at start. Nothing else
sets or lifts the requirement: not the add-on, its bundle or the API.

For a required add-on, LocalAI refuses these with `required_by_deployment`, for
every caller:

- turn off (the `disable` action and `POST /api/addons/apps/{id}/stop`);
- remove (the `uninstall` action);
- purge of its data, backups or recovery copies, except as described below;
- an upgrade to a package with another library ID, library URL, channel or
  signer, such as an unsigned file from **Install from file**.

The Add-ons page does not show these controls. The app list
carries `admin.required: true`, and `addons-installed` carries `required: true`.

These still happen: upgrades from the same library and signer, the return to the
previous version after a failed upgrade, restarts of the add-on process, backups
and the shutdown of LocalAI.

The requirement covers only an installed add-on whose library ID, URL, channel
and signer are those of the entry, with a verified signature. The address of the
official add-on library names the LocalAI release, so after an upgrade of LocalAI
an entry with the new address still covers an add-on installed from the official
library under an older one. It does not cover:

- an add-on that is not installed, for example after its entry failed;
- an add-on of another signer or library that holds the same ID.

You can restore a backup of a required add-on that is on, also while it runs,
crashes or returns bad data. LocalAI stops it, restores the data and starts it
again. It starts it again also when the restore fails, unless the data then needs
recovery. The add-on stays required.

When the data needs recovery and no backup is usable, you can purge the data of a
required add-on: send only `data` in the scope. The add-on stays installed and
required, and LocalAI starts it with empty data. Backups and recovery copies
cannot be purged.

A required add-on that was off before the file required it stays off. Turn it on;
it cannot be turned off again.

An administrator can still add a deny rule or revoke a grant in **Host access**.
An add-on that loses an operation it requires does not run, also when it is a
required add-on.

A preinstalled add-on gets only the host operations that the [host
policy]({{% relref "/addons/contract-reference/host-policy" %}}) grants it. No
blanket approval and no first-install default applies, and deny rules win. An
entry whose add-on requires an operation it does not have fails. The policy
grants [privileged
operations]({{% relref "/addons/contract-reference/host-policy#privileged-operations" %}})
only to the library and signer of the entry.

A failed entry does not stop LocalAI, and the other entries still apply. A
truncated or changed bundle installs nothing. The server log has the cause, and
the `addons-installed` management read lists each failure in
`preinstallFailures` with `addonId`, `code` and `reason`:

| `code` | Cause |
|---|---|
| `trust_root_unreadable` | The `trustedRoot` file cannot be read. |
| `bundle_refused` | The bundle is missing, damaged or not signed by the entry's signer. |
| `bundle_mismatch` | The bundle is of another add-on, library or channel than the entry. |
| `library_conflict` | The library cannot be used or added. |
| `identity_changed` | The bundle may not replace the installed package or take its data. |
| `incompatible_data_format` | The bundle cannot read the data of the installed version. |
| `host_access_missing` | The add-on requires a host operation it does not have. |
| `install_failed` | The install or upgrade failed. |
| `upgrade_failed_before` | The upgrade to this bundle, of an add-on with data, failed at an earlier start. |
| `older_than_data` | The bundle is older than the version that last used the retained data. |

The preinstall file works on a single node only. LocalAI does not start when it
is set in distributed mode, with the `owner` or `frontend` add-on role, or with
add-ons turned off.

When LocalAI cannot write the add-on folder, it turns add-ons off and starts
anyway. The server log then has one error for each preinstall entry. No
`addons-installed` list exists in that state.

## Library sources

A library source is a place LocalAI reads entries from. There are three kinds:

| Kind | What it provides | Read by |
|---|---|---|
| `addon` | Add-ons, as a library index | The Add-ons catalog |
| `backend` | Backends, as a library index or a backend gallery index | The Backends page, and the add-on catalog for a library |
| `model` | Models, as a library index or a model gallery index | The model gallery |

All sources of all kinds are in one store, `addons/sources.json` under the data path.
`local-ai library` (see the [CLI reference]({{% relref "/reference/cli-reference" %}}#library-sources)), the
HTTP routes below and the Sources tab work on the same store with the same code, so
a change made in one place shows in the others.

A source can be a default: one that LocalAI ships (the official add-on library, the
model library and gallery index, and the backend library and gallery index). Of the two
model sources and the two backend sources only one is on by default, the one the build
reads (see [Which source a build reads]({{% relref "/models/backends#which-source-a-build-reads" %}})). A default is marked `default`. If
you remove a default, LocalAI keeps a record of the removal (a tombstone, `removed:
true`), so the default does not come back at the next start. Turn the source on again
to bring it back. A source you added is deleted when you remove it.

### The Sources tab

The Sources tab of the Add-ons page lists the sources of all three kinds. Use the kind
filter to show only add-ons, backends or models. Each source shows its kind, a Default
badge for a shipped default, and its state: enabled, disabled, removed or, while the
official libraries are off, off. Administrators can add a source (kind, format, name and
address), turn a source on or off, and remove it. A removed default stays in the list
with a Restore button. An add-on source can also be edited, to set its signature policy
and credential reference, and refreshed. Backend and model sources have no signature
policy of their own.

### Conflicts

When two libraries list the same entry, LocalAI does not choose silently:

- A source you added wins over a default. The default is ignored for that entry.
- A source that a [signed file](#install-a-signed-file) added serves only the
  add-ons installed from its files, and takes no part in these rules.
- Two sources you added that list the same entry are a conflict. LocalAI refuses to
  install or resolve that entry until you turn one of the sources off or remove it.

The list shows the message next to each source that clashes. Only sources that LocalAI
fetches as a library index can clash, so gallery-format sources never show a conflict.

### Use official libraries

The setting `official_libraries` (default on) switches all default sources of all
three kinds at once. In the Settings page it is the toggle **Use official libraries**,
in the group Backends and galleries. On the command line it is
`--official-libraries` (`LOCALAI_OFFICIAL_LIBRARIES`).

When it is off, LocalAI does not read the default sources. The default add-on library,
model gallery index and backend gallery index are not used for search, install or
update checks. They stay in the store, still marked `default`, and the Sources tab shows
them as off (`suspended: true` in the routes). Each source keeps its own enabled state, so turning the
setting back on restores exactly what was there. Sources you added are not affected. The
change applies at once, with no restart. On a frontend the switch is read-only: the
owner's value applies, and a change there reaches the frontends within 60 seconds.

The same setting suspends the default marketplaces of [plugins]({{% relref "/features/plugins" %}}),
such as the curated LocalAI marketplace, in the same way.

### Source routes

The routes are for administrators. A caller who is not an administrator gets `403`, and a
caller who is not signed in gets `401` when authentication is on. They are not add-on
routes, so they do not need the add-ons owner to run. On a frontend they go to the owner
(see [Frontend limits]({{% relref "/addons/contract-reference/owner#frontend-limits" %}})).

| Method and path | What it does |
|---|---|
| `GET /api/library/sources` | List every source of all kinds, tombstones included |
| `POST /api/library/sources` | Add a source: `{"kind": "addon\|backend\|model", "url": "...", "id": "...", "name": "...", "format": "library\|gallery", "issuer": "...", "identity": "...", "identity_regex": "...", "source_repository": "..."}`. `id`, `name`, `format`, `issuer`, `identity`, `identity_regex` and `source_repository` are optional. `issuer` and `identity` go together and apply to an `oci://` add-on library only: its artifact must then be signed by that issuer and that exact identity, for example `{"kind": "addon", "url": "oci://registry.example/fixture-addon/library:1", "issuer": "https://issuer.example", "identity": "signer@registry.example"}`. One without the other, or either on another kind of source, is `400`. `identity_regex` can take the place of `identity` only together with `source_repository` (see [Signer identity pattern for an add-on library](#signer-identity-pattern-for-an-add-on-library)); a pattern alone is `400`. The same kind and URL twice, or a taken id, is `409`. An add-on library at an `http` address of this machine is `400`: the owner refuses packages that do not come over `https`, so such a library would never list anything |
| `PUT /api/library/sources/{id}` | Change a source: `{"url": "...", "mirrors": [...]}`. A field you leave out stays as it is, and one of them must be set. A new `url` is checked as `POST` checks it (`400`), is `409` when another source of the same kind has it, and is stored at once. What was fetched from the old address is dropped, and the source is read again from the new one. The `url` of a fixed source, one a signed package approved, cannot be changed (`409`). `mirrors` replace the mirrors of a model or backend source; an empty list clears them |
| `POST /api/library/sources/{id}/enable` | Turn a source on. This also brings back a removed default |
| `POST /api/library/sources/{id}/disable` | Turn a source off without removing it |
| `DELETE /api/library/sources/{id}` | Remove a source. A default leaves a tombstone |

The list answers `{"sources": [...], "officialLibraries": true}`. Each source has `kind`,
`id`, `name`, `url`, `format`, `enabled` (what LocalAI does with it), `default`, `removed`,
`suspended`, `conflict` (the message, when there is one), `policy` and, for an add-on
source, `refresh` (the last fetch). A source that does not exist is `404`. Changes to
model and backend sources apply to the running server. No MCP tool maps to these
routes.

### Add-on libraries in an OCI registry

An add-on library can be an artifact in an OCI registry, not only a file at an `https`
address. Give the source an `oci://` address:

```bash
local-ai library add oci://registry.example/libraries/fixture-addon:1 --kind addon
```

The artifact must have the type `application/vnd.localai.library.v1` and must hold one
file named `index.yaml`, the library index. An image or an artifact of another type is
refused. LocalAI keeps an unpacked copy under the add-on data directory and reads the
registry again only when that copy is older than one hour. If the registry cannot be
reached, the last good copy answers. A copy is never used after the signature check
fails, or after the registry refuses the credentials when LocalAI resolves the address.
A `401` or `403` on a later read of the artifact content counts as an outage, so the last
good copy, which passed its checks when it was stored, can answer.

The registry uses the same credentials as backend libraries. Write a rule for the
registry host in the [credentials file]({{% relref "/models/private-sources" %}}), and
keep the secret in the environment:

```yaml
- match: registry.example
  username: reader
  password_env: LIBRARY_REGISTRY_PASSWORD
```

Without a matching rule or docker login, a private registry answers `401` or `403` and
the source refresh fails with a credential error. At start, LocalAI logs one warning when
an `oci://` add-on library is on and no credentials file was loaded: neither
`<data-path>/credentials.yaml` nor the file that `LOCALAI_CREDENTIALS_FILE` names. The warning also shows for a setup that relies on docker login alone; it is then only a reminder.

The add-on owner process reads the credentials file, not the browser and not a frontend.
Put the file, and the variables it names, on the machine where the add-on owner runs.

To require a signature, add `--issuer` and `--identity` together:

```bash
local-ai library add oci://registry.example/libraries/fixture-addon:1 --kind addon \
  --issuer https://issuer.example --identity signer@registry.example
```

LocalAI then resolves the artifact to a digest, checks that the artifact is signed by
that issuer and that identity, and only then pulls it. A failed check lists nothing. The
identity is an exact string. If you write a regular expression in `--identity`, LocalAI
stores it as the literal text, and it will not match any signer. To name the signer by a
pattern, use `--identity-regex` with `--source-repository`, as the next section shows.

### Signer identity pattern for an add-on library

A publisher often signs with a shared, reusable signing workflow. The signer identity of
such a signature names the shared workflow, not the repository that called it, so a
pattern for that identity also matches a signature that the same workflow made for any
other repository. For this reason an add-on library accepts a pattern only together with
the source repository. The source repository is compared exactly with the
source-repository extension of the signing certificate, so it pins the repository that
the signature was made for:

```bash
local-ai library add oci://registry.example/libraries/fixture-addon:1 --kind addon \
  --issuer https://token.actions.githubusercontent.com \
  --identity-regex '^https://github\.com/example-org/signing-workflows/\.github/workflows/sign\.yml@refs/tags/v.+$' \
  --source-repository https://github.com/example-org/example-repo
```

The REST request takes the same values as `identity_regex` and `source_repository`.
The rules:

- The pattern must be one expression that starts with `^` and ends with `$`. Set
  `identity` or `identity_regex`, not both.
- The source repository is an `https` URL, such as `https://github.com/<owner>/<repo>`,
  with no spaces around it. It is valid only when a signature is required.
- A pattern without a source repository is refused for an `oci://` add-on library and
  for an add-on install. An exact identity is valid with or without a source repository.
- The Sources editor of the Add-ons page has a Source repository field next to the
  signer identity and the identity pattern.

The install dialog still warns about an add-on that is not from the official library.
For an add-on of a library with a pinned signer, the notice reads "Signed by
`<identity>`. Not reviewed by LocalAI." and names that identity. It is the identity you
pinned. When the library names the signer by a pattern, the notice names the source
repository instead, because that is the value the check compared exactly. LocalAI records it when the package is verified, and the catalog never takes it
from the library index. The install confirmation stays.

## Backends in the library

A library lists more than add-ons. Every entry has one schema and an optional `kind`
field. The kinds are:

| Kind | What the entry installs | State |
|---|---|---|
| `addon` | A supervised add-on package. It is the default: an entry without `kind` is an add-on, so every index written before kinds existed stays valid. | Supported |
| `backend` | A backend image for the backends directory. | Supported. The backend library is the source of the backends. |
| `model` | A model. | Reserved. No reader installs it yet. |

The backend library (`gallery/backends/index.yaml`) is the source of truth of the
backends, the way the model library is for the models. The backend gallery
(`backend/index.yaml`) is a generated copy of it. A tagged build before the cutover reads
the gallery by default; a build from master reads the library. See
[The backend library](#the-backend-library). A library entry of kind `backend` can also be
installed by digest from the Find add-ons tab, as described below.

### How a reader treats an unknown kind

A reader keeps the entries of the kinds it knows and skips every other entry. It does
not read the fields of a skipped entry, so a newer kind can carry fields this version has
never seen. The index is not refused. A skipped entry is reported in two places:

- the refresh result and the state of the library have `skipped` (a count) and
  `skippedKinds`. The Sources tab shows them;
- the refresh writes a warning to the log.

A kind that is not a plain lowercase name, or that is not text, is a malformed entry
and the index is refused. An unknown field on an entry of a known kind is still refused.
Search lists add-ons unless the caller asks for a kind: `catalog-search` takes an optional
`kind` argument (`addon`, `backend` or `all`).

### A backend entry

```yaml
- kind: backend
  id: cpu-local-store           # the backend name, also its directory name
  alias: local-store            # optional: the name a model uses
  name: cpu-local-store
  description: Local Store is a local-first vector database.
  license: MIT
  icon: https://example.com/local-store.png
  urls:
    - https://github.com/mudler/LocalAI
  tags: [vector-database, CPU]
  version: 0.0.0-latest.0a1056fd8633
  channel: latest
  schemaVersion: 1
  artifact: oci://quay.io/go-skynet/local-ai-backends:latest-cpu-local-store
  digest: sha256:0a1056fd863328adf9d1097808aa2b52f68c4ca2e5385100a754755b3ca6218f
  mirrors:
    - oci://localai/localai-backends:latest-cpu-local-store
  capabilities:
    default: cpu-local-store
    metal: metal-local-store
  os: linux
  arch: amd64
```

One entry is one image for one platform, so a backend built for several platforms has
several entries with the same `id`. The reader is strict: an unknown field on an entry of
kind `backend` is refused. These fields are for a backend only and an add-on entry that sets
one is refused:

| Field | What it holds |
|---|---|
| `schemaVersion` | The version of the shared entry header. Absent means 1. A host refuses a higher one. |
| `license`, `urls`, `tags` | Display text, as in the gallery. `urls` are `http` or `https`. |
| `icon` | The URL of the icon, `https` only. The add-on `ui.icon` stays a path in the package. LocalAI never fetches the icon: the browser loads it. |
| `mirrors` | Fallback images of the same backend, tried in order. Each is an `oci://` image. The install pins a mirror with the digest of the artifact. |
| `capabilities` | A map from a host capability (`default`, `nvidia`, `metal`, ...) to the `id` of the concrete backend that serves it. |
| `mutable` | The artifact is a moving tag, such as a development image. The entry has no `digest`. |

The `digest` is the digest of the image for the platform. The install uses the image by
digest and never by tag. A backend entry must use an `oci://` artifact. It has no main
page or `ui.icon`, and only a backend entry can set `alias`. The backend name is a directory
name: it has no `/` and no `..`.

**Meta backends.** An entry with `capabilities` and no `artifact` is a meta backend, such
as `llama-cpp`. It has no `digest`, `os`, `arch` or `mirrors`, and it is listed for every
platform. Installing it installs the backend its capability names for this host, in the
same library and the same channel, pinned and verified like any other. A meta backend that
names nothing for the host, or names a backend the library does not have, is refused.

**Development images.** A `master-` image is rebuilt all the time, so the library cannot
pin it. Its entry keeps the tag, has `channel: development` and `mutable: true`, and has no
`digest`. The install resolves the tag to a digest, verifies that image, and records the
digest it installed in `metadata.json`.

### Signer identity pattern

The signature policy belongs to the library, as for add-ons. A backend library can name
the signer with `identityRegex` instead of an exact `identity`, so images that the merge
workflow signed on master and on a tag both verify:

```json
{
  "requireSignature": true,
  "issuer": "https://token.actions.githubusercontent.com",
  "identityRegex": "^https://github\\.com/mudler/LocalAI/\\.github/workflows/backend_merge\\.yml@refs/(heads/master|tags/.+)$"
}
```

Set `identity` or `identityRegex`, not both. The pattern must be one expression that
starts with `^` and ends with `$`. A pattern with a top-level alternation, such as
`^a|b$`, is refused, because one branch would match a part of the identity only. A
policy can also set `sourceRepository`, the `https` URL of the repository the signature
must be made for. A backend install accepts a pattern alone. An add-on install accepts
a pattern only together with `sourceRepository`, and refuses it before it downloads
anything otherwise (see
[Signer identity pattern for an add-on library](#signer-identity-pattern-for-an-add-on-library)).

### Install a backend from a library

An administrator installs a backend from the Find add-ons tab of the Add-ons page. The entry
shows its kind. The page sends the install to the backend route, not to the add-on
lifecycle. The page installs an add-on and turns it on in one action (Install and turn
on); the install itself leaves an add-on disabled. A backend has no on or off: it is
ready to use when the install ends, and its button says Install.

The route is `POST /backends/library/install`. It is for administrators and exists where
the libraries are: on the instance that runs the add-on owner, and on a frontend, which asks the
owner to resolve the entry and installs the backend on its own node:

```bash
curl -X POST http://localhost:8080/backends/library/install \
  -H 'Content-Type: application/json' \
  -d '{"sourceId":"official-backends","name":"cpu-local-store","version":"latest"}'
```

The request names the entry and nothing else. The library resolves the image, the digest
and the policy, so a request cannot change them. The install:

1. resolves the entry of kind `backend` for this platform;
2. refuses it when `--require-backend-integrity` is on and the library does not require a
   signature;
3. pins the image by digest, verifies the signature before it fetches any layer and refuses
   an image over the size limit (the layers are summed from the manifest);
4. installs with the same code as the gallery, so the backend lands in the same directory
   with the same `metadata.json`, plus `library`, the ID of the library it came from.

The request answers at once with a job, the same kind of job the backend gallery uses:
`{"id": "...", "status_url": ".../backends/jobs/<id>"}`. Read `GET /backends/jobs/<id>` to
follow it. The `phase` of the job is the step it is in, in this order: `resolving`,
`verifying` (only when the library requires a signature), `size`, `fetching` (with
`progress` and the sizes of the fetch) and `writing`. A job that ends has `processed` set.
It ends with the phase `done` and `message` `completed`, or with `error` set and the
`phase` of the step that failed. The Find add-ons tab shows these steps. Refusals that depend on
the entry arrive this way: an unknown entry, a name installed from another origin (a
gallery, another library or a manual install; nothing changes), an image over the size
limit, a library that strict mode refuses. The request itself answers `400` when it does
not name an entry and `409` when the same backend is already being installed, also when an
upgrade run installs it, or when an upgrade run runs (type `run_active`; wait for the run or
cancel it). A job can be cancelled from the Operations page until it writes the metadata,
and runs for at most one hour. Installing again from the same library is a reinstall.

### Library backends on the Backends page

The Backends page marks a backend that came from a library with the library ID, and the
detail view shows the digest that `metadata.json` pinned. A backend of a gallery has no
mark, and the gallery update check is the one of the Changes page.

When the cached index of the library lists a different build than the one installed, the
backend shows "Update available" and an Update button in its row. The check is
`GET /backends/library/updates`. It reads the index the last refresh cached, so it does
not use the network, and it installs nothing. The build to compare is the one in the
channel of the installed version. If the library no longer lists that version and has
more than one channel, the check says nothing instead of guessing. The Update button
starts the same install as above, with the same steps, for the version the check names.
There is no automatic upgrade.

The LocalAI Assistant and `local-ai mcp-server` expose this check as the read-only
`list_backend_library_updates` tool. Taking an update stays a confirmed
`install_library_backend` call.

To browse a custom backend library after refreshing it, open **Backends**,
choose **Catalog**, and select the library under **Filters**. The list shows
builds for the host platform. Choose **Install** to install a build from that
library. To search across the gallery and your custom libraries together,
clear the library filter and enter a search term.

A library install touches only the node that serves the request. In a distributed
deployment the backend is installed on that node only; the per-node routes of the backend
gallery are unchanged.

### Size limits

The limit is on the compressed size of the package or image, by kind:

| Kind | Default | Configure |
|---|---|---|
| `addon` | 512 MiB | No |
| `backend` | 8 GiB | `--addons-backend-max-bytes` |

### The backend library

`gallery/backends/index.yaml` is the backend library. It lists every backend of the
backend gallery: 1088 backends (934 concrete backends and 154 meta backends) in 1240
entries, because a backend built for several platforms has one entry for each. LocalAI
registers it on the first start as the source `official-backends`, next to the backend
gallery `localai-backends`, and a source you remove stays removed. To add it again later,
use the Sources tab with this URL and the policy above:

```
https://raw.githubusercontent.com/mudler/LocalAI/master/gallery/backends/index.yaml
```

LocalAI reads this index from the index mirror, `https://index.localai.io/backend-library`,
first and from the URL above second. The mirror serves the same file. If it is down, or
answers with something that is not a valid index, LocalAI reads GitHub. The mirror changes
nothing about trust: the index is not signed, the entries pin the image digests, and each
image must still carry the signature the policy above asks for. A source saved with the
GitHub URL keeps working with no change to the stored record. A source whose URL you
changed, or that uses a credential, is read from its own URL only.

The library is the source of truth. To add or change a backend, change the library; see
[Backends]({{% relref "/models/backends#the-backend-library-and-the-generated-gallery" %}}).
The digests are never edited by hand. Pin them again after the backend images are rebuilt;
this is the only command that reads the registry:

```bash
go run ./scripts/backends/cmd/backendcatalog \
  --library gallery/backends/index.yaml --repin
```

A release image that the registry has no image for when the library is rendered is marked
`mutable` and has no digest, and the command lists it. It installs by its tag until it is
pinned.
