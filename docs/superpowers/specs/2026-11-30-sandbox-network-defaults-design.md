# Allow public internet access in a new Sandbox installation

## User experience

On a fresh installation, a user installs the official Sandbox, starts a chat, and runs `curl https://example.com`. The request succeeds without an approval card, extra host grants, environment variables, or a restart. The shared server supplies this default on every supported isolated backend, including the VM in the macOS launcher. This does not change host-shell permissions.

## Policy

Use the existing public-host preset for both the installation ceiling and the new-chat default. Keep the existing port list, proxy, audit, address validation, and transfer limits. Public access permits sending data as well as downloading it; describe this in settings. Do not grant unrelated host operations or enable blanket grants. Bind automatic setup to the trusted official Sandbox installation, not merely an add-on with the same name.

Administrators can select Off or restrict hosts in Add-ons → Sandbox → Settings. A chat cannot override a server restriction. Show a read-only explanation when host policy prevents network access, instead of hiding the section. A locked administrator policy does not trigger an approval card. Do not expose policy editing to unauthorized users.

## Controls at three levels

- **Add-ons → Host access → Sandbox:** show the network-check permission as granted for a fresh official Sandbox install. Leave blanket host access off.
- **Sandbox → Settings:** start the administrator ceiling at **Allow all** for public hosts on allowed ports.
- **Chat → Tools → Network:** keep the existing selector. Each new chat starts at **Allow all** on a fresh install. A user can choose **Off**, **Custom**, or **Allow all** within the administrator ceiling. Changing one chat does not change the default or another chat.

Acceptance: create chats A and B. Switch A to Off. A cannot fetch a public URL; B still can without a prompt. Reopen A and verify Off persists. Restore A to Allow all and verify the next fetch succeeds. Set the administrator ceiling to Off and verify neither chat can override it.

## Upgrades

Apply new defaults only to new installations. Preserve effective policy on upgrades, including a previous implicit Off when its provenance cannot be distinguished from an administrator choice. Preserve existing chat choices, grant revocations, and deployment deny rules after restart or add-on updates.

## Acceptance checks

- Fresh official install: a new chat reaches a public HTTPS test endpoint. No approval request is emitted. Verify the shared decision path and exercise each supported backend in platform CI.
- Private, loopback, link-local, metadata, server-owned addresses, and disallowed ports retain existing protections. No raw guest networking is added.
- An administrator switches to Off: the next connection is denied, including in an existing chat. The network section remains visible and explains the restriction.
- A restricted install, a revoked grant, a third-party Sandbox lookalike, and an upgraded legacy install do not acquire broader access.
- Reinstalling the add-on or restarting the server does not reset administrator settings. A new chat inherits the effective installation policy.
