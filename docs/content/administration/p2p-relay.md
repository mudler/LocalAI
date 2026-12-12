+++
title = "Run your own relay"
toc = true
description = "Run a gated relay that lets your paired devices connect when direct connections fail"
tags = ["P2P", "Administration", "Relay"]
categories = ["Features"]
weight = 146
+++

A **relay** is a small server on the public internet. It passes the traffic of
two machines that cannot connect directly. Use one when both machines are
behind routers that block direct connections. See [P2P]({{% relref "/administration/p2p" %}}).

LocalAI provides an open relay at `relay.localai.io`. To control who can use a relay, run your own gated relay instead. A relay needs no models or web UI.

LocalAI relays follow the libp2p
[circuit relay v2](https://github.com/libp2p/specs/blob/master/relay/circuit-v2.md)
protocol. The traffic is encrypted between the two machines. The relay cannot read
it. It sees the peer IDs, the addresses and the number of bytes.

A LocalAI relay is **gated**. It serves only the machines that your LocalAI
server has paired. A machine that is not on the list is dropped as soon as it
connects.

## Start a relay

Use the `localai/relay` image. It holds one small program and nothing else, for
`linux/amd64` and `linux/arm64`. The same image is at
`quay.io/go-skynet/local-ai-relay`.

```bash
docker run -d --name localai-relay --restart unless-stopped --network host \
  -v localai-relay:/data \
  localai/relay
docker logs localai-relay
```

You can also run the same relay from the `local-ai` binary. It takes the same
options:

```bash
local-ai p2p relay
```

Use `--network host` on Linux. Docker's port proxy can replace the source address
of a client, and that breaks the limits for each address. If you cannot use host
networking (Docker Desktop, rootless Docker), publish the port instead and set
the public address:

```bash
docker run -d --name localai-relay --restart unless-stopped \
  -p 4001:4001/tcp -p 4001:4001/udp \
  -v localai-relay:/data \
  localai/relay --public-ip <public IPv4 address>
```

The `relay` folder of the source tree has a Dockerfile, a Compose file, a systemd
unit and a cloud-init file.

### Image tags

| Tag | Content |
|---|---|
| `latest` | The newest release. |
| `v<version>` | One release, for example `v5.0.0`. |
| `master` | The development version. |

To build the image from a source tree, run this command in its root folder:

```bash
docker build -f relay/Dockerfile -t localai/relay .
```

### Ports and the firewall

The relay uses one port number, 4001 by default, for TCP and for UDP (QUIC).
Allow both in the firewall and in the security group of your cloud provider.
Nothing else is needed. Use `--port` to change the number.

### The public address

The relay must tell clients which address to use. These ways work, from the most
reliable:

1. `--public-ip <address>` or `--announce <multiaddr>`. Always right. You need
   one of them on AWS, Google Cloud, Oracle Cloud and other providers with 1:1
   NAT, where the network card has only a private address.
2. A public IPv4 address on a network card. The relay finds it by itself. Most
   small virtual machine providers work this way.
3. If the relay finds no public address, it prints a warning and the private
   addresses. Clients outside your network cannot use it.

The relay does not ask an outside service for its address. That would be a call
to a third party, and it would tell that party that your relay exists.

On start the relay prints its peer ID, its addresses and the next step. The
addresses are in this order: public first, loopback last. Without an admin, it
also prints a claim code:

```text
LocalAI relay 1  mode: UNCLAIMED  admins: 0  paired peers: 0  data: /data
limits: 1 GiB / 30m0s per circuit, 128 circuits (16 per peer), 128 reservations (8 per IP), no bandwidth limit
PEERID 12D3KooW...
RELAY_ADDR /ip4/203.0.113.10/tcp/4001/p2p/12D3KooW...
RELAY_ADDR /ip4/203.0.113.10/udp/4001/quic-v1/p2p/12D3KooW...
Firewall: allow inbound 4001/tcp and 4001/udp (or the port you set), also in the security group of your cloud.
CLAIM_CODE A972-F9B0-048A
This relay has no admin yet. The first server that sends the code becomes its admin.
On your LocalAI server run:
  local-ai p2p relays add /ip4/203.0.113.10/tcp/4001/p2p/12D3KooW... --claim A972-F9B0-048A
```

The banner never shows the key of the relay. For scripts, `--json` prints the
same facts as one JSON line.

## Connect your server to the relay

A relay needs an **admin**: a LocalAI server that it trusts. There are two ways.

**Claim the relay.** If you start the relay with no admin, it prints a one-time
claim code on its console. In LocalAI, open the **P2P** settings page, then
**Relays**, and choose **Run a relay**. Paste the relay address and choose
**Check reachability**. The check finds that the relay has no admin and asks
for the claim code. The first server that presents the code becomes the admin. The code stops working after
that. This way you do not copy the peer ID of the server to the relay host.

**Name the admin.** Give the peer ID of your server when you start the relay:

```bash
docker run -d --name localai-relay --network host -v localai-relay:/data \
  localai/relay --admin <peer ID of your server>
```

You can repeat `--admin`, or set `LOCALAI_RELAY_ADMINS=id1,id2`. Find the peer ID
with `local-ai p2p id`, or on the **P2P** page.

The **Run a relay** dialog shows these commands with the peer ID of your server
filled in. Paste the address the relay prints, choose **Check reachability**, and
then **Add relay**. The check shows three steps: a reserved slot, a circuit test
through the relay, and the allowlist push. The dialog stores nothing until you
add the relay. When the address names another peer ID than the relay has (for
example after the relay restarted without its key volume), the dialog shows both
IDs.

Or add the relay with:

```bash
local-ai p2p relays add <relay address> --label <name>
```

The command talks to the running server. It uses `--server` (default
`http://127.0.0.1:8080`) and an admin API key from `--api-key` or
`LOCALAI_API_KEY`. The other commands are `local-ai p2p relays list`, `check`,
`sync`, `claim` and `remove`.

Press **Check** on the **Relays** page, or run `local-ai p2p relays check`. The check connects to the relay, makes a
reservation, reads the status and compares the lists. It reports one of these
states:

| State | Meaning |
|---|---|
| In sync | The relay knows this server as admin and has the same paired devices, and the backend nodes that fit. |
| Out of sync | The lists differ. Choose **Sync now**. |
| Open | The relay is open. See below. |
| Unclaimed | The relay has no admin. Claim it with the code. |
| Not admin | The server is a member, not an admin. Another server added this relay. |
| Denied | The relay does not know this server. Check `--admin`. |
| Unreachable | No connection. Check the address and the firewall (port 4001, TCP and UDP). |

The server keeps the relay up to date. It sends the full list when it connects,
and a change each time you pair or revoke a device. It compares the lists every
minute.

## Backend nodes that serve split workers

In a cluster, a backend node that registered with the registration token is not
a paired device. When it is a split server with
[model-split workers]({{% relref "/administration/p2p-model-split" %}}#relays-for-the-nodes)
attached, the server adds the P2P host of the node to its list on the relay,
after the paired devices, so that the workers can reach the node through the
relay. The server removes it when the node is deleted, stops being a split
server, loses its last worker or registers with a registration token that is no
longer valid.

The paired devices always come first. When the list does not fit in
`--max-peers-per-admin`, nodes are left out and the **Model-split workers**
group on the **Nodes** page says **Relay: refused** with the reason. Raise the
option where the relay runs to make room. The relay tells its admins this
limit in the `max_peers` field of its answers.

## Admins and shared relays

Each admin has its own list of devices and can change only its own list. Several
servers can share one relay. A device of one server cannot reach a device of
another server through the relay.

If you remove an admin from `--admin` and restart, the relay forgets its list.
To forget every admin and start unclaimed, use `--reset-admins` once.

## Invites and the relay

A device invite can include your relay. Then a new device joins through the relay
even if no direct connection works. When you create the invite, the server
registers a one-time **pass** on the relay. The pass is valid for the time of the
invite. The new device shows it to the relay, and the relay lets this one device
connect. After the device redeems the invite, it stays on the list until you
revoke it.

If the server cannot reach the relay when you create the invite, the invite has
no pass. The interface tells you.

## Limits

| Option | Default | Meaning |
|---|---|---|
| `--circuit-max-bytes` | 1 GiB | Data for each connection and direction. `0` means no limit. |
| `--circuit-max-duration` | 30m | Time for each connection. `0` means no limit. |
| `--max-circuit-bytes` | 8 GiB | Ceiling for the data limit that an admin may set from LocalAI. `0` means no ceiling. |
| `--max-circuit-duration` | 24h | Ceiling for the time limit that an admin may set from LocalAI. `0` means no ceiling. |
| `--max-rate-limit` | none | Ceiling for the speed limit that an admin may set from LocalAI, in bytes per second. `0` means no ceiling. |
| `--max-circuits` | 128 | Connections through the relay at the same time. |
| `--max-circuits-per-peer` | 16 | Connections for each machine. |
| `--max-reservations` | 128 | Machines that wait for a connection. |
| `--max-reservations-per-ip` | 8 | The same, for each IP address. |
| `--max-conns-per-ip` | 32 | Connections for each IP address. |
| `--conn-burst-per-ip` | 128 | New connections that one IP address may open at once. |
| `--conn-rate-per-ip` | 2 | New connections for each second that one IP address may open after the burst. `0` means no limit. |
| `--conn-burst-total` | 1000 | New connections that all addresses together may open at once. |
| `--conn-rate-total` | 200 | The same for each second, for all addresses together. `0` means no limit. |
| `--max-peers-per-admin` | 1024 | Devices in the list of one admin. |
| `--rate-limit` | none (open relay: 64 KiB/s) | Speed limit for each connection and direction, in bytes per second. `0` removes the limit and prints a warning for an open relay. |
| `--total-rate-limit` | none | Speed limit for the whole relay, in bytes per second. |
| `--pending-ttl` | 10m | How long a device that came in with a pass stays a member until its server confirms it. |

When a connection reaches its data or time limit, the relay closes it. LocalAI
connects again by itself.

### Change the limits from LocalAI

An admin server can change the data, time and speed limits of a relay without
starting it again. On the **Relays** page, the limits button of a relay opens a
form with the three values. **No limit** removes all three and shows a warning,
because then one paired device can use all the bandwidth of the relay. The same
change is `PUT /api/p2p/relays/{id}/limits`, and the Assistant has the tools
`get_p2p_relay_limits` and `set_p2p_relay_limits`.

- A new speed limit applies to the next connection. Connections that are open
  keep their old speed.
- Only an operator of the relay can change the limits: a server named with
  `--admin`, or, when you named none, the server that claimed the relay. The
  limits are shared by every admin of a shared relay.
- A second change of the data or time limit within 30 seconds of the last
  one is refused, because each one restarts the circuit service. If the
  circuit service cannot start with the new values, the relay starts it again
  with the old ones and the change is not saved.
- A new data or time limit makes the relay restart its circuit service. The
  reservations are dropped, connections that are open keep their old limits
  until they close, and the relay closes the connections of the other machines
  so that they reserve again. Paired devices connect again through the relay
  within a short time.
- The relay saves the values in `limits.json` in its data directory. At the next
  start, these values win over the options above. Delete the file to use the
  options again.
- Any admin of a shared relay can change these limits, and they apply to
  everyone on the relay. For this reason, you set a ceiling (see below).
- Only a gated relay that lists the server as admin accepts the change. For an
  open relay, or a relay where the server is only a member, the form shows the
  limits and you set them with the options above where the relay runs.

### Set a ceiling for the limits

You, the operator of the relay, set the highest value that an admin may choose
for each of the three limits, with `--max-circuit-bytes`,
`--max-circuit-duration` and `--max-rate-limit`. The relay refuses a change
above the ceiling with an error that names the ceiling, for example
`the circuit data limit of 20 GiB is above the ceiling of 8 GiB set by the relay operator`.
It never lowers a value to the ceiling by itself. A ceiling also forbids
removing the limit, because "no limit" is above every ceiling. The limits
dialog shows the maximum next to each field, checks the values before it
sends them, and shows the error of the relay if the relay refuses them.
The ceiling is part of the answer of `GET /api/p2p/relays/{id}/limits`
(`ceiling`), and of `get_p2p_relay_limits`. In both, `0` means no ceiling.

- The defaults are 8 GiB of data and 24 hours for each connection. They are
  above the default limits (1 GiB and 30 minutes), so admins can raise them
  without a change of the options. The default speed ceiling is none, because a
  gated relay has no speed limit by default.
- An admin cannot change the ceiling. It is an option of the relay, and you
  change it where the relay runs.
- The limit options (`--circuit-max-bytes`, `--circuit-max-duration` and
  `--rate-limit`) must be inside the ceiling. If not, the relay does not
  start and the error names the limit. If you use a ceiling, set each limit
  that has one to a value that is not `0`.
- If `limits.json` from an earlier run is above a new ceiling, the relay
  uses the ceiling for that value when it starts and logs a warning. The file
  stays as it is until an admin changes a limit.
- Set a ceiling to `0` to give admins full control, as before.

The other options in the table are read when the relay starts. The connections per
machine are one of them.

Many devices can share one home or mobile address. Raise `--max-conns-per-ip` and
`--max-reservations-per-ip` if your users are behind one address.

### Connection rate

The relay also limits how fast new connections arrive, before any device has
shown that it is a member. A stranger can open a connection, so this limit
protects the relay from a flood. It has two parts: one for each IP address (an
IPv6 `/56`) and one for all addresses together. Each part is a burst that is
available at once and a rate that refills it. The default burst for one address
is large (128) because the devices of a home, an office or a mobile network
share one address and often connect together, for example when they redeem
invites. Connections from the same machine (loopback) are never limited.

When the limit refuses a connection, the other side sees `failed to negotiate
security protocol: EOF` and the relay logs `rate limit exceeded`. Raise
`--conn-burst-per-ip` if many devices share one address. Keep the total rate:
it is the limit for a flood from many addresses. These are start options. They
are not part of the limits that a server can change.

## Other options

| Option | Environment variable | Meaning |
|---|---|---|
| `--admin <peer ID>` | `LOCALAI_RELAY_ADMINS` | An admin server. Repeat it, or separate IDs with commas. |
| `--data-dir` | `LOCALAI_RELAY_DATA` | Folder for the key and the lists. Default: `localai-relay` in the user config folder, `/data` in the image. |
| `--port` | `LOCALAI_RELAY_PORT` | Port for TCP and QUIC. Default 4001. |
| `--listen <multiaddr>` | `LOCALAI_RELAY_LISTEN` | Exact listen address. Replaces `--port`. |
| `--public-ip <address>` | `LOCALAI_RELAY_PUBLIC_IP` | Public IPv4 address to announce. |
| `--announce <multiaddr>` | `LOCALAI_RELAY_ANNOUNCE` | Exact addresses to announce. |
| `--open` | `LOCALAI_RELAY_OPEN` | Open mode. See below. |
| `--issuer-keys`, `--deny-tenants`, `--token-skew`, `--max-token-life` | | Token mode. See the options in [Token mode](#token-mode). |
| `--allow-private-addrs` | | Hand out private addresses too. For a relay on a local network. It turns on by itself when the relay has no public address. |
| `--reset-admins` | | Forget the admins and their lists, and start unclaimed. |
| `--json` | | Print the banner as one JSON line. |

## Token mode

In **token mode**, the relay admits only servers that present a short-lived
enrolment token. You run an **issuer**: a service of yours that signs tokens
with a private key. The relay holds only the matching public keys, so it can
check a token but cannot make one. A token names one **tenant** (the party the
server belongs to), one peer ID and an expiry time. A server enrols by sending
its token to the relay. The relay then treats that server as an admin with its
own list of devices, as described above, and applies the quotas of the tenant.
Because the token names one peer, a token that is copied to another machine is
refused. The server renews its token before it expires, and again each time it
starts.

Start the relay with the key file and at least one operator:

```bash
docker run -d --name localai-relay --network host -v localai-relay:/data \
  -v /etc/relay/issuer.keys:/etc/relay/issuer.keys:ro \
  localai/relay --admin <peer ID of your server> --issuer-keys /etc/relay/issuer.keys
```

Token mode and open mode exclude each other. Token mode needs `--admin`: the
operator is the only server that can change the limits of the relay. A server
that enrols with a token never changes them. The relay never prints or
makes a claim code in token mode, and the banner says `token mode`
(`"tokens": true` with `--json`). The banner shows no `local-ai p2p relays add`
command, because a plain add without a token is refused. Servers enrol with a
token from your issuer.

| Option | Environment variable | Meaning |
|---|---|---|
| `--issuer-keys <file>` | `LOCALAI_RELAY_ISSUER_KEYS` | File of issuer public keys. This turns token mode on. |
| `--deny-tenants <file>` | `LOCALAI_RELAY_DENY_TENANTS` | File of tenant ids that the relay refuses. |
| `--token-skew <duration>` | `LOCALAI_RELAY_TOKEN_SKEW` | Clock difference to tolerate when the relay checks a token. Default 2m. It widens the start of the validity window only. A token is never valid after its expiry time. |
| `--max-token-life <duration>` | `LOCALAI_RELAY_MAX_TOKEN_LIFE` | Longest time from now to the expiry of a token that the relay accepts. Default 168h (7 days). A token that lives longer is refused. At start, the relay drops the enrolments that last longer than this. |

### Tenants are kept apart

A peer belongs to one tenant at a time. A server cannot add the peer ID of a
server or a device of another tenant to its list: a single add is refused,
and a full list leaves that peer out (the server then shows that its list
differs). Two servers of the same tenant can share a device. When a server
enrols, it leaves the lists of other tenants. When a device uses a pass, it
leaves the lists of other tenants and joins the tenant of the pass. A server
whose token names a new tenant starts with an empty list. So a tenant cannot
reach, slow down or disconnect the peers of another tenant.

### The token format

The `core/services/p2prelay/relaytoken` package of LocalAI signs and checks
tokens; an issuer written in Go can use it. An issuer in another language
writes the same form:

- A token is `base64url(payload) "." base64url(signature)`, both without
  padding.
- The payload is a JSON object with these fields and no others: `v` (always
  `1`), `iss` (the name of the issuer), `kid` (the key id, required), `ten`
  (the tenant id, required), `peer` (the peer ID of the server, required),
  `iat` and `exp` (the issue and expiry times, in Unix seconds), and the
  optional quotas `mm` (devices), `mp` (open passes), `mc` (circuits at
  once) and `rate` (bytes per second for each circuit). A quota of 0 or a
  missing quota means the default of the relay.
- The signature is the Ed25519 signature of the bytes
  `localai-relay-enrolment-v1` and a newline, followed by the payload bytes
  exactly as they are sent.

The relay refuses a token with an unknown field, an unknown key id, an
expiry that is not after the issue time, or an expiry further away than
`--max-token-life`.

### The key file

One key for each line: a key id, a space, and the base64 of the 32-byte Ed25519
public key. A line that starts with `#` and an empty line are ignored. The
relay refuses to start when the file is missing, has no key, repeats a key id
or has a key of the wrong size. It reads the file only at start: restart the
relay after a change.

```text
# issuer keys
2026-12 dFdBSYeYwZhasxDCBhSF1bJg0k0tLsz8jNE1C8TjeAM=
```

Never put a private key in this file.

### Rotate keys

The id in the token selects the key that checks it. To rotate without a break:

1. Add the new public key under a new id (for example `2027-01`) next to the old
   one, and restart the relay.
2. Make the issuer sign with the new key.
3. Wait until the last token that the old key signed has expired. That is the
   lifetime your issuer sets, up to the maximum of the relay
   (`--max-token-life`). Servers renew their tokens by themselves.
4. Remove the old id from the file and restart the relay. A token that names a
   removed id is refused.

To retire a key at once, for example after a leak, remove its id right away and
restart the relay. The relay records the key id of each enrolment, and at start
it drops the enrolments of a key that is no longer in the file, with their
devices. The servers that hold a token of this key must enrol again with a new
one. Because of `--max-token-life`, a token that a leaked key signed cannot
outlive that time, even if it names a later expiry.

### Refuse a tenant

Put one tenant id on each line of the deny file. `#` starts a comment.

```text
# stopped on 2026-12-01
tenant-a
```

The relay re-reads the file when its modification time changes. It looks at most
every 30 seconds. If the new file cannot be read, the relay keeps the last good
list and logs a warning. With `--deny-tenants`, the file must exist when the
relay starts. `--deny-tenants` without `--issuer-keys` is an error, because
only token mode has tenants. A refused tenant cannot enrol, and its servers
lose their membership.

### Quotas and limits

The token can carry quotas for its tenant: the number of devices in the list of
a server, the number of open passes, the number of circuits at once and a speed
limit for each circuit. The relay applies them to that tenant only. The
relay-wide limits above still apply to everyone.

A quota can only lower a limit of the relay, never raise it. The number of
devices and the number of open passes count over all the servers of the
tenant together, and without a quota the per-admin limit of the relay
(`--max-peers-per-admin` devices, 64 open passes) is that total. So a tenant
with three servers shares one total between them, while a claimed admin has it
alone. Give the quota in the token if a tenant needs more servers. The circuit
quota also counts over the whole tenant. One device can hold at most half of a
small circuit quota (at least one circuit, at most four) in connections that
are still opening, so that one device cannot keep the others out.

Tenant ids are not tied to a key id: two keys that sign the same tenant id
name the same tenant. Use one issuer for each relay.

The relay has **no cap on the total bandwidth of a tenant** in this version. A
rate limit is for each connection (`--rate-limit`) or for the whole relay
(`--total-rate-limit`). Use the quotas for the number of devices and
connections, and the limits above for speed.

## Open mode

```bash
local-ai p2p relay --open
```

An **open relay** admits any machine. Use it only if you accept that strangers can
use your bandwidth. The relay prints a warning at start and every ten minutes,
and it reports the mode `open`. An invite can include an open relay. The device
shows a warning before it connects.

An open relay has a default speed limit of 64 KiB per second for each
connection. The data and time limits stay at the defaults above. You can raise
the speed limit with `--rate-limit`, or remove it with `--rate-limit 0`. The banner then
prints a warning, because one connection can use all the bandwidth of the host.

## Keys and backups

The relay keeps two files in its data directory (`/data` in the image):

- `relay.key`, the identity key of the relay.
- `allowlist.json`, the lists of the admins.
- `limits.json`, the limits an admin set from LocalAI. It exists only after a change.

Both files can be read by the relay user only. Keep the volume. If you lose
`relay.key`, the relay gets a new peer ID, and every server and every invite that
uses the old address must be updated. Back the volume up and do not share it. The
key is a secret, but `allowlist.json` holds only peer IDs and labels, and the
relay rebuilds it from its admins.

## Security notes

- Keep the relay software up to date.
- Use a gated relay. Use open mode only for a test, with the default speed limit.
- The relay logs peer IDs, addresses, decisions (allowed or denied) and the
  number of bytes for each connection. It never logs content.
- A relay sees which paired machines talk to each other, and when. If this is a
  problem, run the relay yourself on a machine that you trust.
