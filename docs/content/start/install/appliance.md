---
title: "Appliance (ISO)"
description: "Install LocalAI as the operating system of a machine, from an ISO"
weight: 75
keywords: ["appliance", "iso", "kairos", "hadron", "bare metal", "install"]
---

The appliance turns a whole machine into a LocalAI server. It is an ISO of
[Kairos](https://kairos.io), an immutable Linux system, on its
[Hadron](https://github.com/kairos-io/hadron) base, with LocalAI added as a
system extension and started at every boot. Install it on a computer you
dedicate to LocalAI: the installer erases the disk you choose.

The appliance is for x86-64 (amd64) computers. It boots with Secure Boot turned
off. The ISO has no GPU drivers yet.

## Download

| Build | Where |
|---|---|
| A release | `kairos-hadron-<Hadron version>-core-amd64-generic-<LocalAI version>.iso` and its `.sha256`, assets of the [release](https://github.com/mudler/LocalAI/releases) |
| The latest master | The **appliance ISO** workflow run of the master commit, in the Actions tab. The ISO is in the run's artifact `local-ai-appliance-<version>-amd64.iso` (you must be signed in to GitHub to download it) |
| A pull request | The **appliance ISO** run of the pull request, if it changes the appliance. A pull request from a fork or opened by Dependabot builds the LocalAI extension but no ISO, because its workflow cannot publish the extension (see below) |

The ISOs from a release and from CI do not contain LocalAI. LocalAI is built
into a separate file, the extension, which CI publishes to
`ghcr.io/mudler/localai-appliance-extension`. Each ISO names the extension by
its digest (`oci://ghcr.io/mudler/localai-appliance-extension@sha256:<digest>`),
so an ISO always installs the LocalAI it was built with.

Check the download, with the ISO and its `.sha256` file in the same folder:

```bash
sha256sum --check kairos-hadron-*.iso.sha256
```

## Install

1. Write the ISO to a USB stick (for example with `dd` or balenaEtcher), and
   boot the machine from it with Secure Boot off.
2. The ISO starts the Kairos installer. Pick the disk and create the user you
   will log in with on the console or over SSH. See
   [Kairos installation](https://kairos.io/docs/installation/) for the
   installer and its options.
3. When the install ends, remove the stick and boot from the disk.

LocalAI does not run on the live system of the ISO, only on the installed one.

LocalAI is not part of the operating system image. It is a separate file, a
[system extension](#the-system), and the installer puts it on the disk. An ISO
you build yourself (see [Build the ISO](#build-the-iso)) carries the extension.
The ISOs from a release or from CI download it from
`ghcr.io/mudler/localai-appliance-extension` during the install, so the
machine needs internet access. If the download fails, the install stops with
`could not install the declared extensions` and tries again.
The disk does not boot until an install has finished. Running
`kairos-agent sysext install <the reference in /etc/kairos/90_local-ai.yaml>` on
the live system prints the reason, for example `DENIED: requested access to the
resource is denied` when the reference does not exist.

### Unattended install

Kairos reads a cloud-config. This one installs to the first disk without
asking, and adds a user that logs in with an SSH key:

```yaml
#cloud-config
install:
  auto: true
  device: /dev/sda
  poweroff: true
users:
  - name: kairos
    groups: [admin]
    ssh_authorized_keys:
      - ssh-ed25519 AAAA... you@example.com
```

Pass it to the ISO as described in
[Kairos automated installation](https://kairos.io/docs/installation/automated/),
or bake it into an ISO you build yourself (see [Build the ISO](#build-the-iso)).

## First start

After the installed system boots, LocalAI listens on port 8080. Open
`http://<address of the machine>:8080`.

Sign-in is on. **The first account you register becomes the administrator**,
so create it right after the first boot: until then, anyone who can reach port
8080 can register it. Later accounts are ordinary users. See
[Authentication]({{% relref "/administration/authentication" %}}) to change
registration or to add GitHub or OIDC sign-in.

## The system

| What | Where |
|---|---|
| LocalAI | A system extension, `/var/lib/kairos/extensions/local-ai.sysext.raw`, merged into `/usr` at boot. It provides `/usr/bin/local-ai` and `local-ai.service`, which runs as the user `localai` (in the `video` and `render` groups) |
| Models, backends, chats, settings | `/var/lib/local-ai`, kept across reboots |
| Logs | `journalctl -u local-ai.service` |
| Settings | Environment of `local-ai.service`. Add your own with `sudo systemctl edit local-ai.service`, for example `Environment=LOCALAI_THREADS=8` |
| Hostname | `local-ai-` and the first 4 characters of `/etc/machine-id`, unless your cloud-config sets one |

The rest of the system is read-only and comes from the image.

A [system extension](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysext.html)
is a file that systemd merges into `/usr` at boot. `systemd-sysext list` shows
the installed ones. You can add your own, for example `htop`, by listing it
under `install.extensions` in the cloud-config of the install, which installs it
next to LocalAI.

An upgrade of the operating system with `kairos-agent upgrade` keeps LocalAI and
its data. To get a newer LocalAI, install the newer ISO.

**A state reset removes LocalAI.** The reset (the `state reset` entry of the
boot menu) wipes the partition that holds the extension, so the machine boots
with the operating system alone and no LocalAI, until
[kairos-io/kairos#6417](https://github.com/kairos-io/kairos/issues/6417) is
fixed. Install the ISO again to get it back.

Audio conversion needs `ffmpeg`, which the appliance does not have yet, so
non-WAV audio uploads fail.

## Build the ISO

The ISO is built by `.github/workflows/appliance.yml` with Kairos's reusable
factory workflow. To build it on your machine you need Docker with buildx:

```bash
make appliance
```

The ISO lands in `build/appliance/`, with the LocalAI extension on it. The
target first builds LocalAI from your checkout with goreleaser and
`.goreleaser.yaml`, as the release and the appliance workflow do
(`make appliance-binary`). The binary is static, because Hadron is a musl
system with no glibc. If goreleaser is not installed, the Makefile downloads
it. To skip that build, pass a static binary, for example a release one:

```bash
curl -fL -o local-ai-linux-amd64 \
  https://github.com/mudler/LocalAI/releases/download/<version>/local-ai-<version>-linux-amd64
chmod +x local-ai-linux-amd64
make appliance APPLIANCE_BINARY=$PWD/local-ai-linux-amd64
```

| Variable | Default | What it does |
|---|---|---|
| `APPLIANCE_BINARY` | empty: build from the checkout | The static `local-ai` binary to put in the appliance |
| `APPLIANCE_VERSION` | `git describe --tags --match 'v*'` | The version the built binary reports |
| `APPLIANCE_CLOUD_CONFIG` | empty | A cloud-config to bake into the ISO, such as the [unattended install](#unattended-install) |
| `APPLIANCE_DIR` | `build/appliance` | Where the ISO is written |
| `APPLIANCE_EXTENSION_REF` | empty | An `oci://<registry path>@sha256:<digest>` reference for the installer to download the extension from. Set it only for `make appliance-image`, which then builds an OS image for an ISO made without `--extension`. `make appliance` stops when it is set, because that ISO already carries the extension |
| `APPLIANCE_IMAGE` | `local-ai-appliance` | The name of the OS image in your Docker |
| `APPLIANCE_EXTENSION_IMAGE` | `local-ai-appliance-extension` | The name of the LocalAI extension image in your Docker |
| `AURORABOOT_IMAGE` | `quay.io/kairos/auroraboot:v4.9.3` | The [AuroraBoot](https://kairos.io/docs/reference/auroraboot/) image that makes the ISO and the extension |

`make appliance-image` builds only the OS image, which has no LocalAI. Its build
ends with `appliance/check-image.sh`, which fails the build if LocalAI is in the
image, if the install configuration `/etc/kairos/90_local-ai.yaml` is wrong
(the download of the extension must pin a digest and its failure must stop the
install), or if the persistent storage is missing.

LocalAI is a [systemd system extension](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysext.html),
a separate file that systemd merges into `/usr` of the OS at boot. It holds
`/usr/bin/local-ai`, `local-ai.service` and the `localai` user. `make
appliance-extension` builds it into `build/appliance/local-ai.sysext.raw`, using
the same `APPLIANCE_BINARY` as the other targets. The build runs
`appliance/extension/check-extension.sh`, which fails if the binary, the
service or the user is missing.
