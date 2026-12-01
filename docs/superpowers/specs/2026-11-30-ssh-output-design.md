# Read SSH command output without running the command again

An SSH run executes once under its existing connector and approval policy. Studio returns the exit status (or timeout/unknown status) independently of output size. Never report missing output as an empty stream. Do not retry a command to recover its output.

## Capture and publication

Capture stdout and stderr independently while the SSH session runs, before the existing 32 KiB stream cut. Preserve the existing text and credential scrubbing contract, including matches split across writes. Never spool raw credentials or log output. Keep bounded memory. Drain both streams even when storage is full so saving a file cannot hang the remote command.

Stage scrubbed output privately on the add-on owner under host-generated identifiers. Deliver it through authenticated artifact transfer to the invoking Studio chat, not a local path on the owner pod. Bind read access to that chat and caller. Publish only verified files, clean up temporary files after failure or transfer, and delete retained output with the chat. Apply configurable storage quotas to simultaneous runs as well as individual writes.

## Tool and user contract

Inline the complete text when the serialized result fits the chat budget. Otherwise return a bounded preview, saved byte counts, status, and a readable workspace path for each nonempty stream. Reserve space for this metadata before sizing previews. The model uses `read_file` on those paths without another SSH call. The user can open the same output from the tool card. Treat all output as untrusted remote text.

Distinguish empty, complete, partial (with reason and retained byte count), and unavailable. A failed transfer must not expose a dangling path or suggest that the command failed to execute. Preserve the exit code even if publication fails. Do not promise unlimited storage or recovery of old runs.

## Acceptance checks

- Return a one-line answer inline; preserve nonzero exit with stderr and zero exit with no output.
- Return valid metadata rather than dropping the result when the old 512-byte receipt limit is crossed.
- Run a benign fixture once that emits 3 MiB with known first and last markers. Retrieve the saved text via the chat, verify length and contents, and assert exactly one execution. Cover output without newlines and concurrent stdout/stderr.
- Repeat across separate add-on owner and frontend processes. Deny a different chat access even if it knows the path.
- Exercise quota exhaustion, timeout, cancellation, and transfer failure; verify truthful state, cleanup and no rerun. Split a test credential across input chunks and verify neither the preview nor the file exposes it.
