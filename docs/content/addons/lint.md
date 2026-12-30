+++
title = "Lint an add-on"
toc = true
description = "Check an add-on zip or package folder against the add-on contract before you install it."
weight = 55
+++

`local-ai addons lint` checks an add-on against the add-on contract, on your machine, before you install it. It applies the same rules the installer applies when it stages a package, but it keeps going after the first problem and lists all of them. You fix a package in one round instead of one refusal at a time.

The command installs nothing, starts nothing and needs no running server.

## Run it

Lint a zip file:

```bash
local-ai addons lint dist/addons/hello-0.1.0-linux-amd64.zip
```

Lint an unpacked package folder (the folder that holds `manifest.json` and the built executable):

```bash
local-ai addons lint path/to/package
```

Lint a source tree before you build it. The executable does not exist yet, so `--source` skips that one check:

```bash
local-ai addons lint --source examples/addon-hello
```

For scripts and CI, `--json` writes the report as JSON:

```bash
local-ai addons lint --json dist/addons/hello-0.1.0-linux-amd64.zip
```

The command exits with status 0 when there is no error, and with a failure status when there is at least one. Warnings never change the status.

## Read the report

```text
lint: hello 0.1.0 (path/to/package)
error   executable_missing       hello: the executable hello named by the manifest is not a regular file in the package
error   ui_asset_missing         ui/index.js: the UI file ui/index.js is declared by the manifest but is not a regular file in the package
failed: 2 error(s), 0 warning(s)
```

Each line is a severity, a stable code, the file it is about and a message. An **error** is something the installer refuses the package for. A **warning** is accepted by the installer but worth fixing.

## What it checks

For a zip, the command first runs the checks of `local-ai addons inspect`: the zip is a regular zip, its paths are safe, it holds no links, it is within the size and file limits, every file matches the digest list, and the digest list agrees with `manifest.json`. A zip that fails here is reported with a `zip_invalid:<reason>` code and nothing else, because its files cannot be trusted. Unpack the zip and lint the folder to see the other findings. A zip that passes is unpacked into a private temporary folder, linted like a folder, and removed.

For a folder, the checks are:

| Code | Severity | Rule |
|---|---|---|
| `manifest_missing` | error | `manifest.json` is a regular file at the root of the package. |
| `manifest_invalid` | error | The manifest parses strictly (no unknown fields) and passes the rules of the [manifest reference]({{% relref "/addons/contract-reference/manifest" %}}) that do not depend on a host: identity, version, tools, host operations, network, UI contributions and more. The message names the rule. |
| `host_incompatible` | error | The manifest fits this build of LocalAI: the feature level and the UI SDK it needs are not newer than the ones this LocalAI offers. |
| `executable_missing` | error | The executable named by the manifest is a regular file, not a link. Skipped with `--source`. |
| `executable_not_runnable` | error | The executable has the owner execute bit. A Windows executable has a name that ends in `.exe`. A package that runs in WSL 2 is not checked for the bit. |
| `ui_asset_missing` | error | The UI entry and each CSS file named by `capabilities.ui` are regular files in the package. |
| `image_invalid` | error | The icon and glyph named by `capabilities.ui` are regular files of an allowed type and size, and their bytes carry the signature of that type. |
| `skills_invalid` | error | The `skills/` folder follows the skill rules of the installer: one folder per declared skill, plain text files within the limits, a valid `SKILL.md` for each. |
| `no_skill` | warning | The add-on has tools but no skill, so the assistant gets no guidance on when to use them. |
| `other_platform` | warning | The manifest is for another operating system or architecture than this machine. The installer refuses it here; it is fine if you build for another machine. |

The lint does not check what a package may do on a host. Host operations, credentials and network access are decisions of the administrator who installs the package, and they are shown in the install dialog. Use `local-ai addons inspect` to see what a zip asks for.

## Where it fits

1. Build the package (`scripts/addons/zip.sh`, see [Build your own add-on]({{% relref "/addons/build-your-own" %}})).
2. Run `local-ai addons lint` on the zip.
3. Fix every error, then install the file.

The rules live in `pkg/addons/lint`. The manifest and skill rules are the ones of `pkg/addons/contract` and the installer, so the lint cannot drift from them.
