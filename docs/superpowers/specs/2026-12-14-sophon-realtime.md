# Sophon Realtime v2 in llama.cpp

Use the existing Realtime UI, OpenAI transport and AudioToAudioStream RPC.
LocalAI owns turn boundaries. Both server VAD and manual commits send the
same control message. A second turn judge could reject a manual commit.

Load DuplexJev and its audio projector in the usual server context. Two
explicit model options select a local Sophon talker and its projector.
Give the talker a separate server loop in the same process so speech can
stream while the brain works. Only enable this path on the patched pin.

Keep dialogue state per stream. Reserve two brain slots for private
reasoning and spoken replies. Pass PCM windows to mtmd and send only
the reply text to the talker. Expose tool calls as structured events.
LocalAI or the client runs each function and returns its output.
Keep reading frames and cancellation controls during generation. Cancel
both task readers before acknowledging an interruption.

Check prompt formatting, tool round trips, cancellation and PCM conversion
without weights. Check the backend against the patched pin. A live test
needs all four GGUF files and a client that can interrupt speech.
