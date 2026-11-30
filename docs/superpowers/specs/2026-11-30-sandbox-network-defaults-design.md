# Allow public internet access in a new Sandbox installation

## User experience

On a fresh installation, a user installs the official Sandbox, starts a chat, and runs `curl https://example.com`. The request succeeds without an approval card, extra host grants, environment variables, or a restart. The shared server supplies this default on every supported isolated backend, including the VM in the macOS launcher. This does not change host-shell permissions.

## Policy

Use the existing public-host preset for both the installation ceiling and the new-chat default. Keep the existing port list, proxy, audit, address validation, and transfer limits. Public access permits sending data as well as downloading it; describe this in settings. Do not grant unrelated host operations or enable blanket grants. Bind automatic setup to the trusted official Sandbox installation, not merely an add-on with the same name.

Administrators can select Off or restrict hosts in Add-ons → Sandbox → Settings. A chat cannot override a server restriction. Show a read-only explanation when host policy prevents network access, instead of hiding the section. A locked administrator policy does not trigger an approval card. Do not expose policy editing to unauthorized users.

## Upgrades

Apply new defaults only to new installations. Preserve effective policy on upgrades, including a previous implicit Off when its provenance cannot be distinguished from an administrator choice. Preserve existing chat choices, grant revocations, and deployment deny rules after restart or add-on updates.

## Acceptance checks

- Fresh official install: a new chat reaches a public HTTPS test endpoint. No approval request is emitted. Verify the shared decision path and exercise each supported backend in platform CI.
- Private, loopback, link-local, metadata, server-owned addresses, and disallowed ports retain existing protections. No raw guest networking is added.
- An administrator switches to Off: the next connection is denied, including in an existing chat. The network section remains visible and explains the restriction.
- A restricted install, a revoked grant, a third-party Sandbox lookalike, and an upgraded legacy install do not acquire broader access.
- Reinstalling the add-on or restarting the server does not reset administrator settings. A new chat inherits the effective installation policy.
