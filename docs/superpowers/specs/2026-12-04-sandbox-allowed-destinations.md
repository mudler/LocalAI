# Allow exact sandbox destinations on any TCP port

This design supersedes the SSH-only destination design. Under Add-ons → Sandbox → Settings, an administrator enters exact `host:port` pairs in **Allowed destinations**. Accept valid TCP ports 1–65535, including 22 and 25. Reject missing ports, ranges, and wildcards. Do not add the port to the global port list. An empty list changes no existing behavior.

An exact grant authorizes only the named endpoint for the authenticated Sandbox add-on. The host checks current policy on each new proxy request. Other hosts on the same port and other ports on the same host still require their own authorization. Chat Off, ceiling Off, explicit denials, address protections, and auditing remain in force. Revocation affects new connections. The chat denial control and its API must identify both host and port.

This is a destination permission, not a direct network device or a promise that every client supports proxies. Keep the existing SSH proxy integration and host-key verification. Document how the sandbox handles HTTP and proxy-aware TCP clients, including existing protocol constraints on web ports.

Acceptance: test two different granted ports on one host. Exercise Git over SSH and a real non-SSH request on a non-default port through the proxy. Revoke one pair and confirm that the other still works. Verify negative cases for a different host, a different port, wildcards, non-admin writes, explicit chat denial, chat Off, ceiling Off, and other add-ons. Verify that ports 22 and 25 remain unavailable globally but can each be granted to a specific endpoint.
