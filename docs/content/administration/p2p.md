+++
title = "P2P"
toc = true
description = "Connect LocalAI servers, devices and workers with invite links, without opening ports"
tags = ["P2P", "Administration", "Remotes"]
categories = ["Features"]
weight = 145
+++

LocalAI P2P connects your own machines. A phone, a laptop, another LocalAI
server or a worker joins with one **invite link**. You do not open a port on
your router, and you can revoke each machine alone.

P2P gives you:

- **Paired devices.** A device pairs once and can then reach this server.
- **Remotes over P2P.** You use the models of another LocalAI server as models
  of this one. See [Remotes]({{% relref "/administration/remotes" %}}).
- **Compute nodes over P2P.** A worker of a distributed cluster joins with a
  worker invite (`local-ai worker --join <link>`) and needs no inbound port and
  no registration token. See [Workers over P2P]({{% relref "/administration/distributed-mode#workers-over-p2p" %}}).
- **Federation.** One model name served by this server and other LocalAI
  servers, with least busy or round robin routing and failover. See
  [Federation]({{% relref "/administration/federation" %}}).
- **Model-split workers.** llama.cpp and MLX workers that hold part of a large
  model join with an invite. See [Model-split workers over P2P]({{% relref "/administration/p2p-model-split" %}}).
- **A view of each connection.** You see whether a device is connected directly,
  through a hole punched in the router, or through a relay.

Only paired machines can connect. LocalAI drops every other machine as soon as
it connects.

## Turn on P2P

P2P has three modes. Set the mode on the **P2P** settings page, with the runtime
setting `p2p_mode`, or with `--p2p-mode` (environment variable
`LOCALAI_P2P_MODE`) at start:

| Mode | In the interface | What the server does |
|---|---|---|
| `off` | Off | Nothing. This is the default. |
| `connect` | Connect only | It connects out to remotes over P2P and accepts nobody. It listens on random ports only so that a hole punch can reach it, and it drops every machine that connects. It runs no local network discovery and holds no relay reservation. It has no invites and no devices. It needs no authentication. |
| `share` | Connect and share | It also accepts paired devices: it listens, mints invites, and has the devices and relays pages. |

Mode `share` needs [authentication]({{% relref "/administration/authentication" %}}).
A paired device may reach the API, and without sign-in LocalAI cannot tell the
users apart. LocalAI refuses mode `share` while authentication is off, at start
and in the settings.

P2P also needs a data path, because the server keeps its identity key there. It
does not start when you run LocalAI with `--data-path -`, unless you name the key
file with `--p2p-identity`.

1. Open **Administration**, then **This machine**, **P2P** (on a cluster, or
   when P2P is already on: **Cluster**, **Sharing**), and choose **Settings**.
2. Under **Network**, choose **Connect only** or **Connect and share**. The
   change applies at once. Without authentication, **Connect and share** is
   shown but cannot be chosen, and the page says what to turn on.

In mode `connect` the page also offers **Switch to Connect and share** when
authentication is on. The settings that matter only for sharing (relay for paired
devices, the **Relays** section) are shown only in mode `share`.

A change of a P2P setting restarts the P2P layer. Paired devices connect again by
themselves.

The first start creates the identity of the server, a key file in the data
path. Keep this file safe. The **Identity** section of the P2P settings page
shows the peer ID with a copy button. **Regenerate** makes a new key and keeps
the old one next to it as a backup. Every paired device, remote and P2P worker
pinned the old peer ID, so each one must pair again with a new invite. The
dialog asks you to confirm this before the button works.

{{% callout style="note" %}}
The old token network is removed. The flags `--p2p`, `--p2p-token` and
`--p2p-network-id`, and the matching environment variables, no longer work.
LocalAI prints a message that names the replacement and exits. The Explorer
is also removed. Federation returns as [federation groups]({{% relref "/administration/federation" %}})
of remotes over P2P. See [Moving from the old P2P network]({{% relref "/administration/p2p-migration" %}}).
{{% /callout %}}

## Pair two LocalAI instances on the same LAN

LAN pairing is off by default. Start both servers with `--p2p-lan-pairing`
(`LOCALAI_P2P_LAN_PAIRING=true`), turn on authentication and choose **Connect
and share** on both machines. Leave `p2p_mdns` enabled. Each machine advertises its peer ID, addresses,
instance name and version on the local network. Choose a public label with
`--p2p-name` if several machines have the default name.

Sign in as an administrator on each instance. When the prompt appears,
compare all four words on both screens in order. **Approve on both screens
only if the words match** and you meant to pair these machines. Reject
unexpected requests. A name alone cannot identify a machine. Each comparison
lasts up to two minutes and uses fresh random values exchanged over an
authenticated P2P stream. Repeated unsuccessful comparisons are rate limited.

Under **P2P settings → Network**, you can review pending comparisons and
turn off **Show pairing prompts in this browser** for your account. Other
administrators can still see prompts. To stop new LAN pairing for everyone
while keeping mDNS for paired peers, start the server without
`--p2p-lan-pairing`. Turning off `p2p_mdns` stops both.

After both approvals, check **Devices** on each machine. Each saves the
other as a device with P2P access. You still need to sign in to use the API.
Pairing does not grant model access, issue a key or opt into open relays.
To unpair, revoke the device on both machines. If a connection or storage
failure leaves an entry on only one machine, revoke that entry, fix the
failure and compare the new words when discovery runs again.

For a shared identity, the frontend running the P2P host owns the live
comparisons. Other frontends forward reviews and decisions to it. A restart
or ownership change ends pending comparisons. Completed pairs remain in
the shared device store. Set the same startup options on every frontend
that can run the identity.

## Sharing center

Paired instances can share things with each other from one place, **Cluster ->
Sharing**. A **share** names a resource, the audience that may use it and what
they may do with it:

| Kind | What is shared | Access |
|---|---|---|
| `folder` | A folder under the data path | read |
| `collection` | A Files collection of an account | read |
| `agent` | A saved agent, with the tools you name | invoke (chat) |
| `worker` | The compute of this machine, lent to a peer | lend |

The audience is every paired instance (`all`), listed instances (`peers`), the
members of [sharing groups](#sharing-groups) (`groups`), or the devices of
local accounts (`people`). Pairing stays the root of trust: an instance that is
not paired is refused at the handshake, whatever a share says. There is no API
key on the wire: the identity of a call is the paired peer ID.

Sharing needs mode `share` and a data path, and runs on the P2P connection that
pairing opened: no extra port. One stream, `/localai/share/1`, carries
everything: `catalog` (what a peer offers me), `open` (start one call on a
share: `kind`, the share ID, the operation) and `cancel`. The older streams
`/localai/fileshare/1` and `/localai/agentchat/1` stay as aliases and ask the
same checks. One function decides every call (kind, state, audience, access),
and a revocation ends the running calls at once: deleting or pausing a share,
changing its audience, editing a sharing group, or revoking a device.

**I share** lists your shares with their audience and state, and **Share
something** opens the one Share modal: the kind, the resource, the audience and
the access. Each row can be paused, edited or revoked. **Shared with me** lists
what the paired instances offer you, and the device cards at the top show what
flows each way for every paired device.

### Folders and collections

Read-only. The owner shares a folder under the data path (for example `docs`)
or a collection. The server refuses a path that leaves the data path (`..`, a
symlink that points outside), the data path itself, and the folders that hold
the P2P identity key or the share list. Symlinks inside a shared folder are not
followed or listed. A collection is shown as one flat folder of its documents.

The other instance **mounts** a share in Files and reads it with the `remote`
parameter of the Files routes, where `remote` is `<peer ID>:<share ID>` (the
`ref` that the catalog gives):

```bash
curl "$LOCALAI/api/chats/files?remote=$REF&path=/"
curl -O -J "$LOCALAI/api/chats/files/content?remote=$REF&path=/notes/todo.txt"
```

Only administrators may read a mounted share, because a mount belongs to the
instance. Every write route refuses the parameter (`403 read_only`). Nothing
syncs: a file is pulled when you open it and kept in a **pull cache**; **Clear
cache** empties it and keeps the mount.

A file moves in chunks of up to 8 MiB, each on its own stream, and a transfer
that stops resumes where it stopped, as long as the file did not change. A
relayed path is fine for listing, but a bulk transfer needs a direct connection
or a relay without a data limit (see [What "Limited" means](#what-limited-means)).
When the owner revokes the share the other instance drops the mount and its
cache; when the owner is only offline, the cache answers, marked `remote.stale`,
and a file never read gives `502 owner_offline`.

### Agents with tools

An agent share runs the chat on the owner, as the account that owns the agent,
with the owner's models and instructions. The caller's system messages and
tools are dropped. A share exposes **no tool** unless the owner names it
(`params.tools`, from the tools of the agent: `addon:<id>`, `mcp:<name>`,
`skill:<name>`). With tools named, the turn runs as a chat of the agent on the
owner (origin `p2p`), the named tools execute there with the owner's
connections, and every other tool of the agent is off. The caller sees the text
and the names of the tool calls (`localai_tool` chunks), never their arguments
or credentials. A tool that needs a consent (a host command, an egress rule)
ends the turn, since nobody is there to answer for a peer.

```bash
curl -X POST $LOCALAI/api/p2p/shares -H 'Authorization: Bearer ADMIN_KEY' \
  -H 'Content-Type: application/json' -d '{
    "kind": "agent", "ref": "AGENT_ID",
    "audience": {"mode": "peers", "peers": ["12D3KooW..."]},
    "params": {"tools": ["addon:notes"]}
  }'
```

### Lending a worker

A `worker` share lends the compute of this machine to a paired instance
without a new invite: the pairing is the trust. The borrower asks for a lease
(**Use this worker** under Shared with me). On the lender, **Review** opens the
approval: what the machine offers (GPU memory, CPU, memory) and the caps for
this borrower; **Approve** activates the lease, **Refuse** ends it. A share
with `auto_approve` accepts borrowers of its audience. While the lease is open
the lender sends a heartbeat on its control stream. On approval the borrower
registers a node in its registry, shown as **Lent by <peer>** and not placed
on until an administrator approves it. When the lender revokes the lease or
the share, or the audience drops the borrower, the borrower drains the node and
deregisters it. The tunnel lanes of the lent worker are those of a worker that
joined with an invite; this release carries the lease, the approval, the
heartbeat and the revoke, and registers the node.

### Sharing API

| Route | What |
|---|---|
| `GET /api/p2p/shares` | The shares of this instance |
| `POST /api/p2p/shares` | Make one: `kind`, `ref`, `name`, `audience`, `params` |
| `PATCH /api/p2p/shares/{id}` | Change name, audience, state (`active`, `paused`) or settings |
| `DELETE /api/p2p/shares/{id}` | Revoke |
| `GET /api/p2p/shares/resources?kind=` | What can be shared, and the peers, groups and people to choose |
| `GET /api/p2p/shared-with-me` | The catalogs of the paired instances |
| `POST`, `DELETE /api/p2p/shares/remote/mounts[/{peer}/{share}]` | Mount, unmount |
| `DELETE /api/p2p/shares/remote/mounts/{peer}/{share}/cache` | Empty the pull cache |
| `GET /api/p2p/leases`, `POST /api/p2p/leases/{id}` | Leases of lent workers; decide `approve`, `deny`, `revoke` |
| `POST /api/p2p/shared-with-me/borrow` | Ask a peer to lend a worker |

Shares live in `<data path>/p2p/shares.json` on the frontend that runs the P2P
identity; the pull cache is in `<data path>/p2p/fileshare-cache`.

## Pair a device or a remote

Sharing needs mode `share` (**Connect and share**). In another mode the
**Devices and invites** page says which mode is on and links to the settings.

1. Open **Cluster**, then **Sharing**, then **Share this instance**.
2. Choose what to share: a **device** (a launcher, a phone or a laptop) or a
   **remote** (another LocalAI server that will use your models). For a remote,
   choose the **Models** it may use: **All models** (the default) or **Choose
   models**, then tick the models. **Make invite** stays off until you tick at
   least one model.
3. Give it a label and choose how long the invite is valid: 10 minutes, 1 hour
   or 1 day. The default is 10 minutes. Each invite works once.
4. Choose **Make invite**. Copy the link, or scan the QR code. QR codes exist for
   devices and remotes only.
5. On the other machine, paste the link in the launcher (**Add server**, then
   **Invite link**), or on another LocalAI in **Models**, **Connect a remote**,
   **Invite link**. See
   [Remotes over P2P]({{% relref "/administration/remotes#remotes-over-p2p" %}}).

The dialog shows what the link carries: the peer ID of your server, the relay
it names, and whether a relay pass was registered on that relay. It also warns
when the invite can pair only over a direct connection:

- **No relay.** The server has no relay and knows no public relay for hole
  punching. A device behind a strict NAT cannot connect. Add a relay, or run
  one.
- **Hole punching only.** The server has no relay of its own, but the link names
  public relays for hole punching. Devices can connect by hole punching. About
  3 in 10 networks block it. Add a relay, or run one, so that every device can
  connect.
- **No relay pass.** The relay did not answer when the invite was made, so no
  pass is registered on it. Make the invite again when the relay is back.
- **Open relay.** The link names a relay that anyone can use. It may limit the
  speed of each connection.

When the server has no public address, the dialog also says so, and what that
means for this invite: with public relays in the link, a device outside your
network connects by hole punching; without them, only a device on the same
network can pair until the server finds a public relay or you add one.

The link is shown once. The list of pending invites does not show it again.

### Choose a relay

P2P is off by default. Setting a relay does not turn it on. When P2P is on, LocalAI prefers a direct connection. If you have not configured a relay, LocalAI uses `relay.localai.io`. These addresses reach the same peer over TCP and QUIC:

```text
/dns4/relay.localai.io/tcp/4001/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp
/dns4/relay.localai.io/udp/4001/quic-v1/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp
```

To replace the default, use one of these settings, in order of precedence:

1. Pass `--p2p-relay <multiaddr>` once per address.
2. Set `LOCALAI_P2P_RELAYS` to a comma-separated list of addresses.
3. Configure your relays on the **Relays** page.

LocalAI uses the entire list from the first source you set. If those relays are unreachable, it does not try the built-in relay. To use direct connections only, pass `--p2p-relay none` or set `LOCALAI_P2P_RELAYS=none`. Do not combine `none` with an address.

New invites have **Allow open relays** checked by default. LocalAI tries a direct connection first. If it fails and both people leave the box checked, the open relay named in the invite can carry their encrypted traffic. Clear the box when creating or accepting the invite to exclude open relays while still allowing direct connections. Accepting an older invite does not add routes to it.

**Public relays in the link.** With `allow_open_relay` enabled, an invite can include up to two public relay hints for hole punching. A hint helps the device establish a direct connection; it does not authorize the relay to carry application data. Set `omit_relay_hints` to `true` to leave hints out of an invite even when open relays are allowed.

**Addresses in the link.** The link carries up to four direct addresses of the
server: public ones first, then the private addresses of its local networks
(RFC 1918 IPv4 and unique local IPv6; loopback and link-local addresses are
never used). With them, a device or a remote on the same network redeems the
link with no relay, no internet access and no multicast discovery, also when it
runs in mode `connect`, which does not run discovery. A paired remote keeps the
addresses of its link and uses them to reconnect.

A link with private addresses tells whoever holds it which networks the server
is on. Pass `"omit_lan_addrs": true` to `POST /api/p2p/invites` to leave them
out when the link will go to someone outside that network. Without public
addresses and without a relay, such a link has only the peer ID, and only
a device that finds the server by local network discovery can redeem it.

When the device redeems the link, the dialog shows a **confirmation phrase** of
four words, and the device shows the same phrase. Check that both phrases
match. If they differ, someone else used the invite: choose **It does not
match: revoke**, which revokes the device at once.

A **device** invite gives access to the server only. The person still signs in as
before. A **remote** invite also gives the other server an API key that reaches
the models and nothing else. With **All models**, that key may use every model
of this server that a client key may use (a model with tools attached is left
out), also models you add later. With **Choose models**, it may use only the
models you ticked. A model that does not exist, or has tools attached, is
refused when the invite is made. The invite and the **Devices and invites**
page show what was granted: **All models** or the number of models, with the
names in the tooltip. With the API, `all_models: true` in
`POST /api/p2p/invites` grants every model and `models` limits the key to the
models it lists; the two together get `400`. An invite with neither still
grants every model, as before `all_models` existed.

The key of a remote belongs to your user account, so a remote invite needs a
signed-in user account. The API key set with `LOCALAI_API_KEY` (or
`--api-keys`) has no account: an invite of kind `remote` made with it gets
`409` and the dialog says to sign in with a user account. Device invites work
with that key too.

The **Devices and invites** page lists the pending invites, with the time left
and the relay that holds the pass, and the paired devices, with the path of
each one. **Cancel** cancels an invite and its relay pass. **Revoke** revokes a
device: LocalAI closes its connections at once, removes it from your relays,
and for a remote also revokes its API key. The other devices keep working.

### Connect a remote with an invite link

On the server that will use the models, open **Home** (on the first run, choose
**On another server or service**) or the remotes list, choose **Connect a
remote**, then **Invite link**, and paste the link. LocalAI reads the link
before it sends anything and shows the server, the relay pass, the path it will
try and the expiry. **Connect** redeems the invite and saves the remote; then
choose the models to add.

If P2P is off, **Connect** turns it on in mode `connect` (**Connect only**)
first. In that mode the server dials out and accepts nobody, so it needs no
authentication.

If both networks block direct connections and the relay does not answer, the
page says so and lists what helps: run a relay, forward UDP and TCP port 4001, or
try from another network.

## Chat with an agent on another instance

Two paired instances can share agents. The owner shares a saved agent with the
peers it paired with, and a paired peer lists it as a **remote** agent and
chats with it. The chat runs on the **owner**, with the owner's models and
instructions. Nothing of the other machine is read: only the chat messages and
the streamed answer cross the connection.

Requirements: both instances run P2P in `share` mode and are
[paired]({{% relref "/administration/p2p" %}}#pair-two-localai-instances-on-the-same-lan)
with each other, once from each side. Agents and accounts must be on.

### Share an agent (owner)

Share an agent from **Cluster -> Sharing** (see [Agents with tools](#agents-with-tools)),
or with the older route, which keeps working and shares with no tool:

```bash
curl -X POST http://localhost:8080/api/p2p/agent-shares \
  -H 'Authorization: Bearer ADMIN_KEY' -H 'Content-Type: application/json' \
  -d '{"agent_id": "AGENT_ID", "peers": ["12D3KooW..."], "name": "Writer"}'
```

A peer sees the name and the description of the share, never the agent ID, the
owner account or the instructions.

**Revocation is immediate.** Stopping a share, narrowing its audience so that it
no longer names a peer, or revoking the device of a peer ends the chats that are
running on it, and the next request is refused.

### Chat with a remote agent (client)

```bash
# The agents the paired peers share with this instance
curl -H 'Authorization: Bearer KEY' http://localhost:8080/api/p2p/remote-agents

# Chat: the body is a normal chat completion request; the answer streams back
curl -N -X POST http://localhost:8080/api/p2p/remote-agents/PEER_ID/SHARE_ID/chat/completions \
  -H 'Authorization: Bearer KEY' -H 'Content-Type: application/json' \
  -d '{"messages": [{"role": "user", "content": "Hello"}]}'
```

Each remote agent comes with `instance`, the name of the owner instance (the
name of the paired device), and `remote: true`, for a badge such as *on Home
Server*. The calls need the `p2p_pair` feature, like the other routes a user has for P2P. They go to the
local server, which forwards them over the P2P stream `/localai/agentchat/1`.

### How the chat runs

- The owner runs the request as the account that owns the agent, through its
  own chat route, so that account's feature gates, model allowlist and quota
  apply. No API key crosses the connection: the paired peer ID is the
  credential, and the same pairing that lets the peer in is the one you revoke.
- The agent's model and instructions are used. The system messages and the
  tools of the caller are dropped, and the answer always streams.
- A share that names no tool is a plain model chat. A share that names tools
  runs them on the owner, as above; the other tools of the agent stay off.
- The caller's local files are never exposed. A folder is visible to the
  agent only if the owner instance has it mounted.
- Distributed mode: the agent chat is served by the frontend that runs the P2P
  identity only.

## Users pair their own phones

A user who has the feature **Pair own devices (P2P)** (`p2p_pair`) can pair
their own phone. The phone then signs in as that user, with no password: see
[Device sign-in](#device-sign-in). The feature is off by default. Turn it on
for one user on the **Users** page, or change its default for every user (see
[Feature defaults]({{% relref "/administration/authentication#feature-defaults" %}})).
Administrators always have it.

In the web UI the user opens **Account > My devices** and presses **Pair a
phone**. The tab shows only to a user with the feature while the server is in
mode `share`. The dialog asks for a name and a life, up to the limit, and shows
the QR code and the link. An administrator who pairs their own phone is told
that the phone gets an admin session. The tab lists the user's phones, with the
path and the last-seen time, and the invites that wait; the user renames or
revokes a phone and cancels an invite there.

The administrator finds the matching controls in three places. On **Users**,
the access sheet of a user has the switch **Pair own devices (P2P)** and, under
it, **On by default for users**, which changes the default at once for every
user whose access does not set the feature. In **Sharing > Settings**, the
section **User pairing** edits `p2p_user_pairing`. In **Sharing > Devices and
invites**, the device table has an **Owner** column, a **Signs in** tag on each
device that signs in, and a filter by owner.

The user mints the invite with `POST /api/p2p/me/invites`. The body takes a
`label` and `ttl_seconds` only. The server fixes the rest: the kind is `device`
with sign-in, the invite grants no models, and the relays, open relays and local
addresses come from the setting `p2p_user_pairing`. A user sees and changes only
their own sign-in invites and devices; any other ID gets `404`. This includes
the invites and devices without sign-in that the user minted as an
administrator (workers, remotes, laptops): they belong to the instance, so a
demoted administrator cannot list, rename or revoke them through these routes. A client key cannot use
these routes, and neither can the API key of `LOCALAI_API_KEY`, which has no
account (`409`, error type `needs_account`).

Limits keep the pairing window small, because every pending invite lets unknown
machines connect to the redeem route:

| Limit | Default | Where |
|---|---|---|
| Active devices of one user | 5 | `max_devices`, checked when the user mints and again when the device redeems |
| Pending invites of one user | 2 | `max_pending` |
| Life of an invite | 1 hour | `max_ttl_seconds`; a longer `ttl_seconds` gets `400` |
| Invites one user mints in an hour | 10 | fixed |
| Pending sign-in invites on the server | 20 | fixed |

A mint over a limit gets `429` with error type `limit_reached` and a message
that names the limit.

The administrator edits `p2p_user_pairing` with `GET` and `PUT
/api/p2p/user-pairing`. It is kept in the authentication database, so every
frontend of a cluster uses the same value. A `PUT` changes only the fields it
names:

```bash
curl -X PUT http://localhost:8080/api/p2p/user-pairing \
  -H "Authorization: Bearer <admin-key>" \
  -H "Content-Type: application/json" \
  -d '{"relays": "auto", "allow_open_relay": false, "omit_lan_addrs": false, "max_devices": 5, "max_pending": 2, "max_ttl_seconds": 3600}'
```

`relays` is `auto` (the relays of this server) or `none`. `max_devices` is 1 to
100, `max_pending` 1 to 20 and `max_ttl_seconds` 60 to 86400. A change applies to
the next invite and the next redeem; devices and invites that exist stay.

The device list of the administrator shows the owner of each device
(`owner_id`, `owner_name`) and whether it signs in (`sign_in`).
`GET /api/p2p/devices?owner=<user ID>` lists the devices of one user. A device of
an administrator also shows in that administrator's own list.

## Sharing groups

A sharing group is a named set of paired devices and local accounts, such as
"family". You define it on the instance that holds the pairings (the hub).
You then assign resources to the group, and every member sees what its groups
share. A resource can be in zero, one or several groups.

A sharing group is not a federation group. A [federation group]({{% relref "/administration/remotes" %}})
(Swarm, P2P, Federation) is one model name that several instances serve, with
routing and failover. A sharing group says who sees a resource. A federation
group is itself a resource you can share, and a remote over P2P can be a member
through its peer ID.

What can be shared today:

| Kind | Resource |
|---|---|
| `remote` | A remote: a saved connection to another server. Only its name and ID are shown to members; the address and the key stay on the hub. |
| `federation` | A federation group, by its model name. |

Folder and agent shares use the same assignment model. A kind appears in the
table and is accepted by the API once the server registers it; until then
`POST /api/p2p/groups/{id}/shares` answers 400 for it.

Open **Swarm, P2P, Groups** to manage them. The page lists the groups and shows a
table with one row per resource and one column per group; a ticked cell shares
the resource with that group, and each change applies at once. A group has:

- `members`: peer IDs of paired devices (kind `device` or `remote`; workers and
  split nodes are not accepted). A member that is revoked later stays in the
  group, shown as unpaired, and sees nothing until you remove it.
- `people`: IDs of local accounts. They are kept with the group for the
  folder and agent shares; they give no access to remotes.
- `shares`: the resources, as `{kind, id}`.

The names of the groups are unique, ignoring case. A group has at most 100
members, 100 people and 500 shares, and a server at most 100 groups.

The groups live in the authentication database when there is one, so every
frontend of a cluster sees the same groups. Otherwise they are in
`p2p/p2p-groups.json` under the data path.

A member instance reads what it is shared with `GET /api/p2p/groups/shares`,
served over P2P only to a paired device. The answer has each resource once, with
the groups that give it, and nothing else: no address, key or path. A device that
is in no group, or that was revoked, gets an empty list. A resource that was
deleted drops out of every group's view.

## How machines connect

LocalAI tries three paths in this order:

1. **Direct.** Both machines are on one network, or one of them is reachable from
   the internet.
2. **Hole punching.** Both machines use a relay for a short time to agree on a
   direct connection through their routers. The relay can be a public libp2p
   relay. A public relay only helps to set up the connection. It never carries
   your data.
3. **Relayed.** If the routers block direct connections, the traffic goes through
   a relay that you run. See [Run your own relay]({{% relref "/administration/p2p-relay" %}}).

The **P2P** page shows the path of each device:

| Path | Meaning |
|---|---|
| Direct | A direct connection. No limits. |
| Hole-punched | A direct connection that was set up through a relay. No limits. |
| Relayed | The traffic goes through a relay. See below. |

The project does not run relays. About 3 in 10 pairs of networks need one.

### What "Limited" means

A relay can limit a connection. It may stop a connection after some data or
some time, and it may limit its speed. A connection like this shows **Limited**,
together with its limits. LocalAI reads these limits from the relay and decides
for each request:

- Pairing and small requests use any relay, also a public one.
- Large transfers need a direct connection, or a relay with a large enough limit.
- A model-split worker that is reachable only through a relay still pairs and
  shows on the Nodes page, but it is slow. LocalAI shows a warning and you
  choose **Use anyway**. Through a relay of yours that limits each
  connection, the worker runs until the relay cuts the connection; you can
  raise or remove the limits. A public relay never carries model layers. See
  [Model-split workers over P2P]({{% relref "/administration/p2p-model-split" %}}#paths-relays-and-use-anyway).

When a relayed connection ends at its limit, LocalAI connects again and tries to
get a direct connection.

## Settings

These settings are on the **P2P** settings page, under **Network**. A switch
applies at once; a list or a number applies with its **Save** button. They are
runtime settings: the names below are the keys of `/api/settings` and of
`runtime_settings.json`.

| Setting | Default | Meaning |
|---|---|---|
| `p2p_mode` | `off` | `off`, `connect` or `share`. See [Turn on P2P](#turn-on-p2p). |
| `p2p_public_dht` | on | Finds public relays for hole punching through the public DHT. Invite links name up to two of them, so that a device can reach a server behind a NAT. Off, links name none. The DHT uses about 0.5 to 0.9 MB per minute. |
| `p2p_bootstrap_peers` | empty | Your own list of bootstrap peers, addresses that end in `/p2p/<peer ID>`. Empty uses the public bootstrap peers while the public DHT is on. |
| `p2p_relays` | empty | Your own relays: a list of `{id, addr, label}`, where `addr` ends in `/p2p/<relay peer ID>`. Manage them on the **Relays** page. |
| `p2p_relay_paired` | on | "Via your server": this server relays for its paired devices. Mode `share` only. |
| `p2p_relay_mode` | `auto` | When this server relays for its devices: `auto` while it is reachable from the internet, `on` always, `off` never. |
| `p2p_relay_rate_limit` | 0 | Bandwidth limit of each relayed connection through this server, in bytes per second. 0 is no limit. |
| `p2p_mdns` | on | Finds machines on the local network. Mode `connect` never runs it. |

Command-line flags, read at start:

| Flag | Environment variable | Meaning |
|---|---|---|
| `--p2p-mode` | `LOCALAI_P2P_MODE` | The mode at start. The setting `p2p_mode` wins when the flag keeps its default. |
| `--p2p-listen` | `LOCALAI_P2P_LISTEN_MADDRS` | Addresses to listen on in mode `share`. The default is TCP and QUIC on every interface, on random ports. Mode `connect`, `local-ai p2p pair` and the Android app always use the default. |
| `--p2p-bootstrap` | `LOCALAI_P2P_BOOTSTRAP_PEERS_MADDRS` | Bootstrap peers at start (setting `p2p_bootstrap_peers`). |
| `--p2p-name` | `LOCALAI_P2P_NAME` | Public LAN pairing name, up to 64 bytes. Defaults to `LocalAI`. |
| `--p2p-lan-pairing` | `LOCALAI_P2P_LAN_PAIRING` | Discover and pair new instances on the LAN in mode `share`. Needs mDNS. Defaults to false. |
| `--p2p-identity` | `LOCALAI_P2P_IDENTITY` | The identity key file. The default is `p2p/identity.key` under the data path. |

## HTTP API

The routes are for administrators, except three groups: the `/api/p2p/me`
routes, for a user who has the feature `p2p_pair` (a client key is refused);
and redeem, routes, device session and `groups/shares`, which are served only over P2P. The
routes of invites, devices and relays need mode `share`. In another mode they answer 409 with a message that
names the mode.

| Route | What it does |
|---|---|
| `GET /api/p2p/lan` | Returns `enabled`, the local `name` and pending `peers` with `peer_id`, `name`, `version`, `session_id`, four `words` and the local `approved` state. |
| `POST /api/p2p/lan/decision` | Takes `{peer_id, session_id, approve}` after a person compares both screens. Returns 204 for a recorded decision, 400 for missing fields and 409 for a stale or already decided session. |
| `GET /api/p2p/status` | Mode, peer ID, addresses, reachability, relay reservations (`reservations`; `hint_relays` lists the ones on public relays, which invites name for hole punching), whether the server relays for its devices, and the number of pending invites and devices. Works in every mode. |
| `POST /api/p2p/invites` | Creates an invite: `{kind, label, ttl_seconds, models, all_models, relays, allow_open_relay, omit_lan_addrs, omit_relay_hints}`. `kind` is `device`, `remote`, `worker` or `split`. `models` limits the key of a remote. `all_models: true` grants every model a client key may use, explicitly; it is refused (`400`) together with a non-empty `models`. With neither, the key may use every model a client key may use. A model that does not exist or has tools attached gets `400`. A remote invite made without a user account (the API key of `LOCALAI_API_KEY`) gets `409` with error type `needs_account`. `relays` is `"auto"`, `"none"` or a list of relay IDs. `omit_lan_addrs: true` keeps the private addresses of this server out of the link (see above). `omit_relay_hints: true` keeps the public relays for hole punching out of the link (see above). The answer has the link (shown once), whether a relay pass was registered, `hints` (how many public relays the link names), and the warnings: `no_relay`, `punch_only`, `relay_unreachable`, `open_relay` and `no_public_addr`. |
| `GET /api/p2p/invites` | The invites and their state: `pending`, `used`, `expired` or `canceled`, and `relay_pass`, the relay that holds the pass. A used invite also has `device_peer_id` and `phrase`, the confirmation phrase the device was shown. A remote invite has `all_models` or `models`, what it grants. |
| `DELETE /api/p2p/invites/{id}` | Cancels a pending invite and its relay pass. |
| `GET /api/p2p/devices` | The devices, with the path of each one: `direct`, `hole_punched` or `relayed`, and the relay limits. A remote has `all_models` or `models`, what its key may use. A LAN pair has `lan_paired: true`. Each device has `owner_id`, `owner_name` and `sign_in`. `?owner=<user ID>` lists the devices of one user. |
| `PATCH /api/p2p/devices/{id}` | Renames a device: `{label}`. |
| `GET /api/p2p/shares` | The folder shares this instance offers: `id`, `name`, `kind` (`path`; `collection` is reserved), `path`, `access` (`read`), `peers` and `created_at`. |
| `POST /api/p2p/shares` | Shares a folder: `{name, path, peers}`. `path` is inside the data path (relative, or absolute inside it). `access` may be `read` only. A path outside the data path, the data path itself, the identity folder or a file gets `400`; a name in use gets `409`; `peers` must be paired peers. |
| `DELETE /api/p2p/shares/{id}` | Revokes a share and closes the streams that read it. |
| `GET /api/p2p/shares/remote` | "Shared with you": for each paired instance, whether it answered, whether the path is relayed, and its shares with `ref` and `mounted`; and the `mounts`. |
| `POST /api/p2p/shares/remote/mounts` | Mounts a share in Files, read-only: `{peer, share}`. |
| `DELETE /api/p2p/shares/remote/mounts/{peer}/{share}` | Unmounts it and deletes its cache. |
| `GET /api/p2p/agent-shares`, `POST /api/p2p/agent-shares`, `DELETE /api/p2p/agent-shares/{id}` | The agents this instance shares with paired peers (administrators). `POST` takes `{agent_id, name, description, peers}`; a peer that is not paired gets `400`. See [Chat with an agent on another instance](#chat-with-an-agent-on-another-instance). |
| `GET /api/p2p/remote-agents`, `POST /api/p2p/remote-agents/{peer}/{share}/chat/completions` | The agents paired peers share with this instance, and a streamed chat with one of them (users with the `p2p_pair` feature). |
| `DELETE /api/p2p/devices/{id}` | Revokes a device. |
| `GET`, `POST /api/p2p/relays` | Lists the relays, or adds one: `{addr, label, claim_code}`. |
| `DELETE /api/p2p/relays/{id}` | Removes a relay. |
| `POST /api/p2p/relays/{id}/check`, `/sync`, `/claim` | Checks a relay, pushes the paired set to it now, or claims it with its code: `{code}`. |
| `GET /api/p2p/split-workers` | Lists the model-split workers with their state and path. See [Model-split workers over P2P]({{% relref "/administration/p2p-model-split" %}}#http-api-and-assistant). |
| `PATCH /api/p2p/split-workers/{id}` | `{allow_slow_path}`: uses a worker over a relay ("Use anyway"), or stops. |
| `GET`, `POST /api/p2p/groups` | Lists the sharing groups, or makes one: `{name, members, people, shares}`. 400 for an unknown peer, account or resource, 409 when the name is taken. |
| `GET`, `PATCH`, `DELETE /api/p2p/groups/{id}` | Reads, changes (a field left out stays; `members`, `people` and `shares` are replaced as a whole) or deletes a group. |
| `PUT`, `POST`, `DELETE /api/p2p/groups/{id}/shares` | Replaces the shares `{shares: [{kind, id}]}`, adds one `{kind, id}`, or removes one (`?kind=` and `?rid=`). |
| `GET /api/p2p/groups/matrix` | The table of the Groups page: `groups`, `kinds` that can be assigned, and `rows`, each resource with the IDs of its `groups`. |
| `GET /api/p2p/groups/shares` | Served over P2P only, to a paired device: what its sharing groups share with it. |
| `GET`, `PUT /api/p2p/relays/{id}/limits` | Reads the limits of a relay (`circuit_bytes`, `circuit_seconds`, `rate_bps`; 0 is no limit) and whether this server may change them, or changes them: a field left out stays. A new data or time limit restarts the circuit service of the relay (`restarted` is `true`). `409` when this server is not an admin of the relay or the relay is open. |
| `GET`, `PUT /api/p2p/user-pairing` | Reads or changes the setting `p2p_user_pairing`: `{relays, allow_open_relay, omit_lan_addrs, max_devices, max_pending, max_ttl_seconds}`. A field left out stays. See [Users pair their own phones](#users-pair-their-own-phones). |
| `POST /api/p2p/identity/regenerate` | Makes a new identity. The body must be `{"confirm": true}`. Every device must pair again. |
| `GET /api/p2p/me` | For a user with `p2p_pair`: whether a device can pair now (`available`; `reason` is `not_share` in another mode), the limits, and the number of own devices and pending invites. |
| `POST /api/p2p/me/invites` | For a user with `p2p_pair`: mints a sign-in invite for an own device: `{label, ttl_seconds}`. Any other field is ignored. The answer is the one of `POST /api/p2p/invites`. |
| `GET /api/p2p/me/invites` | For a user with `p2p_pair`: the own pending invites. |
| `DELETE /api/p2p/me/invites/{id}` | For a user with `p2p_pair`: cancels an own invite and its relay pass. |
| `GET /api/p2p/me/devices` | For a user with `p2p_pair`: the own devices, with path and last-seen time. |
| `PATCH /api/p2p/me/devices/{id}` | For a user with `p2p_pair`: renames an own device: `{label}`. |
| `DELETE /api/p2p/me/devices/{id}` | For a user with `p2p_pair`: revokes an own device and ends its sessions. |
| `POST /api/p2p/redeem` | Redeems an invite: `{v: 1, code, name, platform}`. Served **only over P2P**; the normal HTTP listener answers 404. |
| `GET /api/p2p/routes` | The current routes to this server, for a paired device: `{server, addrs, relays, hints}`. Served **only over P2P** and only to a paired device; the normal HTTP listener answers 404. |
| `POST /api/p2p/device/session` | Signs a paired sign-in device in as its owner: `{credential}` as JSON, or the form field `credential`. Sets the session cookie; a form post gets `303` to `/`, JSON gets `200` with the user. Served **only over P2P** and only to a paired device; the normal HTTP listener answers 404. See [Device sign-in](#device-sign-in). |

The redeem route takes the peer ID of the caller from the P2P connection. A
wrong, used, canceled or expired code all get the same answer, 410, so the route
does not tell which codes exist. After 5 wrong codes from one peer in an hour,
or 60 from all peers in a minute, it answers 429.

While an invite is pending, a machine that is not paired may connect, but it may
call only the redeem route. Every other request gets 403.

The routes route has the lists of an invite link minted now with `"relays":
"auto"`, without the code and the pass: the direct addresses (public ones, then
local network ones), every gated relay of this server, also when the invite of
the device named fewer or none, and up to two public relays for hole punching
(`hints`). The local network addresses are left out when the invite of the
device was created with `"omit_lan_addrs": true`. A paired device asks
for them while it is connected, so it still finds this server after a relay
reservation moves or an address changes. The Android app and the desktop
launcher (through `local-ai p2p forward`) ask when a connection opens and every
10 minutes after, and keep the new lists for this server. A peer that is not
paired gets 403.

### Device sign-in

A device that redeemed a sign-in invite gets a device credential in the redeem
answer (`device_credential`, shown once), with `sign_in: true` and
`owner_name`, the account it signs in as. The server keeps only a keyed hash of
the credential. The device posts the credential to `POST
/api/p2p/device/session` over P2P and gets a normal web session of its owner,
with the rights of the owner and no more. The route checks, in this order:

1. the peer of the connection is an active device that was paired with sign-in;
2. the credential is the credential of that device;
3. the owner is an active user;
4. the owner still has the feature **Pair own devices (P2P)** (`p2p_pair`).
   Administrators always have it.

Every other case gets the same `403`, so the route does not tell which check
failed. Wrong credentials have their own limit, counted for the peer alone:
after 5 in an hour from one peer the route answers `429` to that peer. The
limit does not count by network source, because the P2P connection proves the
peer, and it does not share the count of wrong invite codes, so peers behind
the same relay or NAT cannot lock each other out. The credential works only
from the peer that redeemed the invite, because the route reads the peer ID
that the P2P connection proved. It is not an API key: the normal HTTP listener
does not accept it.

The session is bound to the device. LocalAI accepts it only on a request that
arrives over P2P from the device that opened it, and only while that device is
active and signs in. The same cookie or `Authorization: Bearer` token on the
normal HTTP listener, or over P2P from another paired peer, gets `401`. The app
on the phone always reaches the server through its P2P forwarder, so this does
not limit normal use. Each request with such a session reads the device row by
its ID from the shared database, so a revoke takes effect on every frontend at
once.

A device keeps one live session. When it signs in again, the new session
replaces the earlier ones of that device.

Revoking a device ends the sessions it opened. If the server cannot delete
those sessions, the revoke answers an error; the device is revoked all the
same, and its sessions no longer work. When an administrator disables
or deletes a user, the server revokes the sign-in devices of that user and ends
their sessions. Every frontend also leaves the sign-in devices of a user who is
not active out of its allowlist at its next reload. Devices without sign-in (an
admission-only phone or laptop, a remote, a worker) stay: an administrator pairs
them for the instance, not for the account that made the invite. Taking
`p2p_pair` away from a user keeps the devices of that user, but they can no
longer open a new session.

The in-process relay ("Via your server") does not let a sign-in device, or a
device of a user who is not an administrator, hold a reservation or open a
circuit: such a device never waits for connections, and it talks to the server
directly, so it has no use for a circuit through the server.

A device that was away too long can have routes that are all out of date. Send
it a new invite: the app sees that it already has this server, dials the routes
of the invite and does not redeem the code. It saves new routes only when this
server gives them over that connection. Then cancel that invite.

The LocalAI Assistant has the tools `get_p2p_status`, `list_p2p_devices`,
`list_p2p_invites`, `list_p2p_relays`, `get_p2p_relay_limits`,
`list_p2p_split_workers`, `revoke_p2p_device`, `cancel_p2p_invite`,
`set_p2p_relay_limits`, `set_p2p_split_slow_path`, `set_p2p_split_node`,
`get_p2p_user_pairing` and `set_p2p_user_pairing`. It cannot create invites: a link is a credential.

## Several frontends

In [distributed mode]({{% relref "/administration/distributed-mode" %}}) one frontend
runs P2P for each identity key. You can use the P2P pages and API through any
frontend, also behind a load balancer.

The mode (`p2p_mode`), `p2p_public_dht` and `p2p_bootstrap_peers` are cluster
settings: a change through any frontend starts, stops or restarts P2P on every
frontend. A frontend whose environment sets a stricter mode (for example `off`)
keeps that mode: it neither runs P2P nor forwards to a frontend that does. The
relays (`p2p_relays`, `p2p_relay_paired`), the relay service (`p2p_relay_mode`,
`p2p_relay_rate_limit`) and `p2p_mdns` stay settings of each frontend.

### Frontends that share an identity

The key is in `<data path>/p2p/identity.key` unless `--p2p-identity` names another
file. Frontends that share a data path (one volume mounted by several replicas,
which Files needs when there is no S3 storage) share that key and so one peer ID.
Nothing needs to be configured for this:

- One frontend holds a lock on the peer ID in the database and runs P2P. Paired
  devices, workers and remotes connect to it.
- The others send every P2P request (status, invites, devices, relays, split
  workers, the identity and the pairing of signed-in users) to it over the
  [peer link]({{% relref "/administration/distributed-mode" %}}#peer-link), and
  answer what it answers. The frontend that receives a request authenticates and
  authorizes it; no cookie, key or header is forwarded. Only the frontends and
  chat workers of the cluster can open the peer link.
- A request that was sent and got no answer returns `503` and is not sent again:
  check the result before you repeat it.
- When the frontend that runs P2P stops, another one takes over with the same
  peer ID, so devices stay paired. After a clean stop this takes a few seconds.
  After a crash the database first has to drop its session (at once when the
  process dies, about 30 seconds when its machine does), then another frontend
  retries within 10 seconds.
- While no frontend that runs P2P can be reached, the status of P2P says so and
  the other P2P requests return `503`. Disabling or deleting a user still revokes
  the sign-in devices of that user.
- The frontend that runs P2P keeps the identity when its host restarts after a
  change of settings.
- The relays go with the identity. The frontend that runs P2P records its
  `p2p_relays` list (addresses and labels, no secret) in the database, and a
  frontend that takes the identity over uses that list and saves it as its own,
  an empty list included once relays were removed. A change of `p2p_relays` on a
  frontend that does not run P2P is replaced at the next takeover: change relays
  on the **Relays** page, which any frontend forwards. A frontend started with a
  relay override from its flags or environment uses the override and records
  nothing.
- The relay pass of an invite and the counts of wrong invite codes and device
  credentials are kept in the memory of the frontend that runs P2P, so the limits
  apply to the whole cluster. They are lost when another frontend takes over: it
  cannot cancel a pass made before, which ends with the time limit of the invite,
  and the counts start again.

While a host runs, its frontend checks the lock every 15 seconds; when the lock
is lost (for example after the database session ends), the host stops at once and
starts again once the lock can be taken. When the database cannot be reached, the
retries grow less frequent, up to every 5 minutes.

During a rolling upgrade, a frontend of the new release that finds the identity
run by an older release does not run P2P and cannot forward to it. Its status
says that another frontend runs the identity, until the old one is replaced.

### Frontends with separate identities

To run a P2P host on every frontend, give each one its own `--p2p-identity`, on a
disk of its own or at a path that differs per replica, and keep that file across
restarts. Nothing is forwarded between them. An invite names the frontend that
created it, so the device pairs with that frontend, and each frontend keeps its
own relay passes and attempt counts. Devices and invites are in the shared
database, so every frontend lists them. When a frontend pairs or revokes a
device, it tells the others over the message bus; every frontend also reloads its
allowlist every 30 seconds.

## Command line

These commands are not final.

```bash
local-ai p2p id        # the peer ID and the addresses of this server
local-ai p2p status    # reachability and the path of each device
local-ai p2p relays list|add|remove|check
local-ai p2p pair --invite <link>
```

## Troubleshooting

**The device cannot connect.**
Open **Cluster**, **Sharing** on the server and check that the server shows a peer ID
and that the device is listed. If the invite was used or has expired, create a
new one.

**Both networks block direct connections.**
Some routers (for example mobile networks, or routers that map every connection
to a different port) block hole punching. The device then shows **Relayed**, or
it does not connect at all. Add a relay that you run on a public server. See
[Run your own relay]({{% relref "/administration/p2p-relay" %}}). Then create a
new invite. The invite carries the address of the relay and a one-time pass, so
the new device can join through it.

**The invite says "no relay pass".**
The server could not reach the relay when it created the invite. The device can
still pair if a direct connection works. Check the relay on the **Relays** page,
then create a new invite.

**A relayed connection stops after some time.**
The relay limits the data or the time of each connection. Your own relay has
generous limits. An open relay has a low speed limit. LocalAI connects again by
itself. To raise the limits of your own relay, use the limits button on the **Relays** page, or see
[Run your own relay]({{% relref "/administration/p2p-relay" %}}).

**A model-split worker is slow.**
The worker is reachable only through a relay. Move the worker to a network that
allows direct connections, or use a relay with more bandwidth.

**All devices were disconnected after a restore.**
The identity key changed. The devices pin the identity of the server, so they
refuse the new one. Restore the key file, or pair the devices again.
