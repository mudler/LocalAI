+++
disableToc = true
title = "Talk"
description = "Have a spoken conversation with a model: your voice goes in, the answer is spoken back."
weight = 20
keywords = ["talk", "voice", "realtime", "add-on"]
+++

Talk starts a realtime voice session with a pipeline you pick (speech in, model, speech out) and plays the answer.

The circle stays still between sessions. During a session it responds to the
microphone and the spoken reply. If you prefer a still indicator, enable
reduced motion on your device. The status text and transcript still update.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | The page `/app/addons/talk/talk`. It can use the MCP servers that you added in the browser. LocalAI checks permissions on every call. |
| Needs | A realtime pipeline model to talk to. |
| Guide | [Realtime API]({{% relref "/api/openai-realtime" %}}) and [The Talk add-on in the contract reference]({{% relref "/addons/manage-addons#the-talk-add-on" %}}) |
