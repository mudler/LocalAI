# Allow SSH to an exact sandbox destination

An administrator can permit Git over SSH to `github.com:22` without enabling SSH to other hosts. This proposal changes isolated Sandbox commands only. Existing installations have no exceptions after upgrade.

## Administrator setting

Add **SSH destinations** under **Add-ons → Sandbox → Settings**. Each entry requires an exact DNS hostname and port. Reject wildcards, URLs, bare hosts, and malformed entries at save time on the server. Reuse existing hostname normalization and bounds. The initial scope covers SSH on port 22; do not relax the global port list or introduce an SMTP exception. Only an administrator can save this setting. Explain that an entry permits connections to that endpoint, not only read-only Git operations.

## Enforcement

The host evaluates each new connection. An SSH destination can satisfy the port restriction for that exact pair only. Neither an ordinary allowed host nor an approval in chat can grant a restricted port. An effective network limit or chat preset of Off takes precedence. For Custom and All, preserve explicit chat denials, address checks, rate limits, and audit records. Removing an entry denies new SSH connections to that destination. Do not give the guest direct network access.

Configure the guest SSH client to use the sandbox proxy for these connections. Keep SSH host-key verification and user authentication intact. Do not forward the server's SSH agent or import server credentials. Distinguish a policy denial from an SSH authentication failure without logging key material.

## Acceptance checks

Use a disposable SSH Git server with a known host key and a read-only test identity available only in the guest. The fixture must not require production credentials or a connection to GitHub.

- Clone a seeded repository from inside the sandbox and verify its checked-out commit. The same clone must fail before the administrator grants the exact destination and after the administrator removes it.
- With the grant active, deny an unlisted hostname on port 22, including a different name for the same address. An explicit chat denial, chat Off, and ceiling Off each prevent the clone.
- Reject wildcard grants and non-admin writes. Verify that upgrades preserve the default denial and HTTPS clones still work.
- Reject an unexpected SSH host key. Verify that a missing credential fails authentication rather than triggering fallback to host credentials.

No deployment or production policy change is part of this design.
