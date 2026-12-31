# llama.cpp-omni patches

The backend builds `llama-omni-server` from the
[llama.cpp-omni fork](https://github.com/tc-mb/llama.cpp-omni) at the commit
that `LLAMA_OMNI_VERSION` in `Makefile` pins. `make engine-source` checks out
that commit and applies every `patches/*.patch` in filename order with
`git apply`. If a patch does not apply, the target fails and the build stops.

`make check-patches` checks that the series applies, in order, to the pinned
commit. It reads the commit from the index of the clone, so it changes no
file. Run it after you change a patch or bump the pin.

The checkout records the pin and a hash of the series in
`sources/llama.cpp-omni/.localai-patches`. When the series changes,
`make engine-source` resets the checkout to the pin and applies the series
again.

## Patch headers

Every patch starts with an `Author:` line, a blank line and a description:
what was wrong, what the patch changes, and when to drop it. `git apply`
ignores the text before the first `diff --git` line.

## The patches

| Patch | What it does |
|---|---|
| `0001-omni-prefill-handshake-per-turn.patch` | Resets the prefill handshake (`prefill_done`) of a turn-based turn under the queue lock before decoding. Without it, the first chat requests after a load or a mode switch could start to decode before the user message was read, and the model answered an empty turn. |
| `0002-server-speech-prompt-keeps-system.patch` | Keeps the caller's system text in the speech prompt of a turn-based turn (`use_tts_template`). Without it, a chat request with audio output lost its system prompt and its tool definitions. |
| `0003-omni-no-tts-for-tool-call-markup.patch` | Keeps the tool-call markup of a turn-based reply out of the speech model. The text still carries the markup, so the backend parses the call. Without it, the audio of a reply that calls a tool read the markup aloud. |

## Bumping the pin

1. Change `LLAMA_OMNI_VERSION` in `Makefile`.
2. Run `make check-patches`.
3. For each patch that fails, check whether the new pin fixes the problem
   that its header describes. If it does, delete the patch and its row
   above. If it does not, rebase the patch on the new pin.
