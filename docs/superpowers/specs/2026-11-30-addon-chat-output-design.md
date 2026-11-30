# Deliver add-on output files to a chat

The host publishes files based on the SDK result, not the identity of the add-on. An add-on author can return `report.txt` without registering a renderer, a tool name, or a filename with the host.

## Contract

Reuse `contract.Result.Outputs`, `OutputDescription`, and `OpenOutput`. A descriptor identifies an output by its opaque handle, display name, media type, and retained size. Preserve existing wire behavior for producers without output files. Add optional, producer-neutral fields only where needed for preview and capture status. Distinguish incomplete capture from a preview shortened to fit a message. The add-on owns the meaning of its payload. The host does not parse commands, exit codes, stdout, or stderr.

## Publication and delivery

The host authenticates the output reader, validates the descriptor, and verifies the retained size before publishing. The host generates chat-scoped references. Never accept a path or URL from a producer as a published reference. Enforce quotas and bounds on names, descriptor counts, and previews. Treat names, previews, and payloads as untrusted. Keep opaque handles out of model responses and the browser. Serve downloads as attachments; never render arbitrary producer content as active HTML.

The chat tool result and UI consume the same published references. Budget the serialized receipt before adding previews. Preserve the existing permission checks and the distinction between an execution failure and a publication failure. Immediate execution, approval in chat, approval in a browser, and replay must deliver to the originating chat without duplicate execution. Keep the existing verified storage, deletion, and isolation guarantees.

## Acceptance

- A non-SSH fixture returns `report.txt` through the SDK. After approval, use the reference from the actual receipt in `read_file` and verify the full contents. The same receipt renders a download in the generic tool card.
- The fixture requires no changes outside its own package to select publication, a tool adapter, or a renderer. Audit production changes in the host, storage, and UI for producer-specific identifiers, filenames, and payload parsing.
- Keep the 3 MiB SSH test under the add-on. Verify that one execution yields readable, redacted output and preserves the add-on's exit status.
- Exercise malformed descriptors, missing output, quotas, cross-chat access, deletion, duplicate approval, and an older producer without the extension. No consumer may infer a file path from untrusted payload text.
