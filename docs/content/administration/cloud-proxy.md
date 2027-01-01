+++
title = "Cloud passthrough proxy"
toc = true
description = "Forward requests to OpenAI, Anthropic, OrcaRouter, or any compatible provider"
tags = ["Proxy", "Cloud", "Routing", "Advanced"]
categories = ["Features"]
weight = 110
aliases = ["/features/cloud-proxy/"]
+++

{{< diagram "cloud-proxy-sequence" "Cloud proxy: a local API call is proxied to a hosted model while PII is redacted out and back" >}}

LocalAI can forward chat-completion and Anthropic Messages requests to an
external provider through the `cloud-proxy` gRPC backend. With API-key
passthrough, the backend sends the client body to `proxy.upstream_url`
after request-side filtering and optional model substitution. For ChatGPT
plan access, see [OpenAI authorization](#openai-authorization-with-chatgpt).

## When to use this

- Mix local and cloud models in the same LocalAI instance - clients hit one
  endpoint, LocalAI dispatches per model.
- Apply LocalAI's auth, usage tracking, and PII redaction to cloud traffic
  before the body leaves the network.
- Use the intelligent router to send small or simple prompts to a local model
  and complex ones to Claude or GPT-4o.

To create these models from the web interface, with the key stored once and
one model entry for each model of the other server, use a
[remote]({{% relref "/administration/remotes" %}}).

To fall back to a local model when the upstream is down, list the proxy model
in a [failover chain]({{%relref "/models/model-failover" %}}).

## How it works

1. Request hits LocalAI on `/v1/chat/completions` (OpenAI-shaped) or
   `/v1/messages` (Anthropic-shaped).
2. The standard auth and routing middleware runs.
3. Per-model PII redaction runs request-side as it would for any model.
4. The handler detects the `cloud-proxy` backend in passthrough or OAuth mode and
   loads the cloud-proxy gRPC backend, which owns the outbound HTTP.
5. For API-key passthrough the backend POSTs to `proxy.upstream_url` with provider-aware
   authentication, then streams the SSE response back to core.
6. The streaming PII filter rewrites per-token text in flight; the upstream's
   event names and metadata pass through unchanged.

API-key passthrough is **wire-format-faithful** - it does not translate request
shapes between providers. A client posting an OpenAI-shaped body to an
Anthropic upstream will get a confused upstream. Use the matching wire format,
or switch to translate mode (below).

## Configuration

Without OAuth, choose a provider and one of the following modes. With
`proxy.oauth` set, omit `proxy.mode`. The OAuth provider determines how
the backend converts requests and replies.

| `proxy.mode` | What it does | When to use |
|---|---|---|
| `passthrough` (default) | Forwards the request body verbatim to `upstream_url`. Client must speak the upstream's wire format. | Same wire format on both ends. |
| `translate` | Backend converts internal proto to the upstream's wire format. Client can speak OpenAI-shaped requests to an Anthropic upstream, etc. | Cross-format adaptation. |

`proxy.provider` selects the auth scheme and (in translate mode) the wire
format. Supported values: `openai`, `anthropic`.

If the upstream requires an API key, configure one of `api_key`, `api_key_env`
(an environment variable name), or `api_key_file` (a file path). If the upstream
requires no API key, omit all three fields.

`api_key` is a plaintext administrator-managed credential, supported by both
`cloud-proxy` and `localai-proxy`:

```yaml
proxy:
  api_key: your-upstream-key
```

The model editor masks this input but preserves its actual value on unrelated
saves. Masking is not encryption or vault storage: model YAML/JSON, admin
configuration responses, exports, and backups can contain the plaintext key,
just as they can contain model `env` values. Restrict access and protect files
and backups. Use `api_key_env` or `api_key_file` for external secret management.

Direct keys require updated core and proxy backend binaries. In distributed
installations, update workers and their proxy backends before frontends; older
binaries can ignore this additive field and send unauthenticated requests.
This does not add distributed model-environment propagation.

### OpenAI authorization with ChatGPT

An administrator can connect a ChatGPT account to one cloud model. **Anyone
who can use the model can spend the connected plan's allowance.** Restrict
model access before connecting. Use this only for workloads your account and
workspace permit. For a service offered to other users, check your provider's
terms and use a project API key when appropriate.

```yaml
name: my-chatgpt
backend: cloud-proxy
known_usecases: [chat]
proxy:
  provider: openai
  oauth: openai
  upstream_model: replace-with-a-model-available-on-your-plan
```

Use the model slug available to the account. In the full editor, search for **Proxy OAuth** and add the field. If present, remove
`api_key`, `api_key_env`, `api_key_file` and `remote` before selecting
**Proxy OAuth → OpenAI**. The editor removes **Proxy Mode** when you select
OpenAI OAuth. In YAML, delete `proxy.mode` even if it says `passthrough`.
Both explicit modes are rejected. Clients can use `/v1/chat/completions` or
`/v1/responses`.

Omit `upstream_url`. LocalAI accepts the official OpenAI chat completions or
Responses URL from an existing configuration, and always sends this flow to
`https://api.openai.com/v1/responses`. An OpenAI-compatible wire format
alone never enables OAuth.

1. Open **Models → your model → Authorization** as an administrator. This
   replaces **Fit and memory** for installed cloud proxy models.
2. Choose **Continue with ChatGPT** and complete sign-in in the new tab. If your
   browser blocks the tab, follow the sign-in link that appears in LocalAI.
3. After approval, the browser redirects to
   `http://127.0.0.1:1455/auth/callback`. A connection error is expected
   because no local listener is running. Copy the **entire address** including
   the query string from the address bar. Return to the original LocalAI tab,
   paste it into **Redirect URL** and choose **Finish sign-in** within ten
   minutes. Keep the address private and clear your clipboard afterwards.
   Use HTTPS for a remote LocalAI server. This manual flow requires a browser
   that preserves the redirect URL on connection failure.
   LocalAI checks the administrator, model, state, PKCE exchange and ID token
   before saving the connection. The browser never receives the access or
   refresh token.
4. Use Chat, `POST /v1/chat/completions` or `POST /v1/responses`. A foreground
   request with missing or rejected authorization returns HTTP 428 with
   code `cloud_authorization`.
   Administrators can open **Authorization** from the failed turn. Retry
   the message after connecting. LocalAI does not replay it automatically.

Update the `cloud-proxy` backend on each worker before enabling OAuth.
The frontend handles sign-in and refresh. It sends only the current access
token alongside the chat request via the Forward RPC. Use trusted workers
and protect the connection to them. The backend requires the internal
`openai-oauth` mode that LocalAI selects from `proxy.oauth`. Older binaries
reject this mode when loading the model.

For Chat Completions, the backend converts messages, images, function calls
and their results to [OpenAI's streamed Responses format](https://developers.openai.com/siwc/token-sharing-open-source/models-and-inference)
and converts the result back to a chat completion.

For Responses, send a native request, for example:

```json
{"model":"my-chatgpt","input":"Explain the last change.","stream":false,"store":false}
```

The backend keeps Responses items and events in their native format.
LocalAI returns the final response object for a buffered request or streams
events for `stream: true`. The Responses WebSocket uses the same upstream
HTTP stream. Existing WebSocket restrictions on models with PII filtering
still apply.

OpenAI always receives `stream: true` and `store: false`. LocalAI handles
storage, background jobs and `previous_response_id` locally. When you continue
a response, LocalAI sends the earlier input and output to OpenAI as context.
Use `store: false` to avoid keeping the response for later HTTP retrieval.
WebSockets keep such turns only for the lifetime of that connection.

The adapter converts system instructions to developer messages and places
function definitions in an `additional_tools` item. Sampling controls and
output limits are omitted upstream. Anthropic Messages, audio, hosted MCP
and file search are unsupported. See the
[provider's preview limitations](https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations).

The login uses the Chats credential store's sealing key, so keep Chats enabled.
With an auth database, the `cloud_model_authorizations` table and refresh
leases are shared by frontends. Without one, a single instance saves sealed
records in `cloud-authorizations/` under the data directory. Protect the
store, key and backups together. Disconnect before renaming, removing or
reusing a model name. **Disconnect** clears the local tokens and attempts
revocation. Review [ChatGPT usage and access](https://chatgpt.com/settings/usage)
if revocation cannot be confirmed.

The administrator UI reads `GET /api/models/authorization/{name}` and sends
`POST` to the same path with action `start`, `complete` or `disconnect`.
The callback code and state belong only in the interactive login.

### OpenAI passthrough

```yaml
name: gpt-4o-proxy
backend: cloud-proxy

# When set, replaces the client's "model" field before forwarding.
# Useful when the LocalAI alias differs from the upstream's canonical name.
proxy:
  mode: passthrough
  provider: openai
  upstream_url: https://api.openai.com/v1/chat/completions
  api_key_env: OPENAI_API_KEY
  upstream_model: gpt-4o
  request_timeout_seconds: 120

# PII filtering defaults to ON for cloud-proxy backends. Override by setting
# pii.enabled: false explicitly. Per-pattern action overrides go in
# pii.patterns; see the Middleware admin page or the Middleware feature doc.
pii:
  enabled: true
```

Then start LocalAI with the API key in the environment:

```bash
export OPENAI_API_KEY=sk-...
local-ai run
```

Clients hit `http://localhost:8080/v1/chat/completions` with `"model": "gpt-4o-proxy"`
and the request lands on OpenAI's API.

### Anthropic passthrough

```yaml
name: claude-sonnet-proxy
backend: cloud-proxy

proxy:
  mode: passthrough
  provider: anthropic
  upstream_url: https://api.anthropic.com/v1/messages
  api_key_env: ANTHROPIC_API_KEY
  upstream_model: claude-3-5-sonnet-20241022
  request_timeout_seconds: 300

pii:
  enabled: true
  # Block - not just mask - leaked credentials before they reach the upstream.
  patterns:
    - id: api_key_prefix
      action: block
```

Anthropic clients hit `http://localhost:8080/v1/messages` with
`"model": "claude-sonnet-proxy"`.

### OrcaRouter passthrough

[OrcaRouter](https://www.orcarouter.ai) is a hosted OpenAI-compatible gateway
that routes to many upstream models under a single key. It speaks the OpenAI
chat-completions wire format, so point a cloud-proxy model at it with
`provider: openai`:

```yaml
name: orcarouter-auto
backend: cloud-proxy

proxy:
  mode: passthrough
  provider: openai
  upstream_url: https://api.orcarouter.ai/v1/chat/completions
  api_key_env: ORCAROUTER_API_KEY
  upstream_model: orcarouter/auto
  request_timeout_seconds: 300

pii:
  enabled: true
```

Then start LocalAI with the key in the environment:

```bash
export ORCAROUTER_API_KEY=sk-orca-...
local-ai run
```

Clients hit `http://localhost:8080/v1/chat/completions` with `"model":
"orcarouter-auto"` and LocalAI forwards the request to OrcaRouter.

`orcarouter/auto` lets OrcaRouter pick the best model for each prompt. To pin
a specific model, set `upstream_model` to its id from the OrcaRouter catalog
(in `provider/model-name` form). Leave
`upstream_model` empty to pass the client's `model` field through unchanged.

### Other OpenAI-compatible providers

Most third-party providers (Together, Groq, DeepInfra, OpenRouter, …) speak
the OpenAI chat-completions wire format. Use `provider: openai` with the
provider's URL and, if required, its API key:

```yaml
name: llama-3-70b-via-together
backend: cloud-proxy

proxy:
  mode: passthrough
  provider: openai
  upstream_url: https://api.together.xyz/v1/chat/completions
  api_key_env: TOGETHER_API_KEY
  upstream_model: meta-llama/Llama-3-70b-chat-hf
```

### Images

LocalAI cannot ask an upstream which inputs its model accepts. A cloud-proxy
model is text only until its configuration says that it can look at images:

```yaml
name: gpt-4o-proxy
backend: cloud-proxy
known_usecases: [chat, vision]
proxy:
  mode: passthrough
  provider: openai
  upstream_url: https://api.openai.com/v1/chat/completions
  api_key_env: OPENAI_API_KEY
  upstream_model: gpt-4o
```

In the model editor, the Cloud Proxy section has the switch **This model can
look at images**, which adds `vision` to `known_usecases` or removes it.
Declare it only when the upstream model accepts images: LocalAI does not
check.

With the declaration, `/v1/models/capabilities` lists the model with the
`vision` capability and `image` input, and the [chats]({{% relref "/features/chats-and-agents/chats-api#images-and-vision" %}})
send an attached image to the model inside the message, as an `image_url`
part with a `data:` URL. Passthrough mode forwards the part as it is. Without
it, the chats give the model the file path and the `describe_image` tool.
When no other model can look at images, `describe_image` tries the cloud model
anyway, since the upstream may accept them. If the upstream refuses, the tool
tells the user to turn on the switch above, choose another model, or ask an
administrator to set a Chat image model.

Translate mode sends the upstream the text of the messages only, so a
translate-mode model never takes images, whatever it declares, and the editor
does not show the switch for it.

### Upstreams without an API key

For an OpenAI-compatible upstream that accepts requests without authentication,
omit `api_key`, `api_key_env`, and `api_key_file`:

```yaml
name: internal-chat-proxy
backend: cloud-proxy

proxy:
  mode: passthrough
  provider: openai
  upstream_url: http://inference.internal:8000/v1/chat/completions
  upstream_model: my-model
```

Replace the example URL and model name with your upstream's values. LocalAI
loads this configuration without resolving a key and adds no upstream
`Authorization` header. This also applies to OpenAI-compatible upstreams in
translate mode.

Omitting both fields differs from setting `api_key_env` to an empty or unset
environment variable: the latter causes a backend load error.

LocalAI's client authentication is separate. Clients must still authenticate
to LocalAI when its authentication is enabled. LocalAI does not forward their
`Authorization` header to the upstream.

An upstream without API keys can still require another authentication or
payment protocol. Omitting these fields does not implement that protocol.

### Translate mode

In translate mode the cloud-proxy backend converts LocalAI's internal proto
to the provider's wire format. This lets a client speak one shape (e.g.
OpenAI Chat Completions) against an upstream that expects another (e.g.
Anthropic Messages).

```yaml
name: claude-via-openai-clients
backend: cloud-proxy

proxy:
  mode: translate
  provider: anthropic
  upstream_url: https://api.anthropic.com/v1/messages
  api_key_env: ANTHROPIC_API_KEY
  upstream_model: claude-3-5-sonnet-20241022
```

Translate mode currently routes only pure-text completions - tool calls,
image blocks, and per-request usage tokens are dropped through the
internal `Predict()` signature. Use passthrough mode when your clients need
the upstream's full feature set.

In translate mode, an Anthropic response with `stop_reason: "refusal"` is returned to the client as an error instead of an empty successful reply, for both non-streaming and streaming requests. A streamed response may already have delivered partial content when the refusal arrives. Responses that end normally (`end_turn`) are unaffected, even when their content is empty.

For OpenAI-compatible upstreams, translate mode rewrites nullable type unions in tool schemas (`"type": ["null", "array"]`) to the plain type (`"type": "array"`) before sending. LocalAI's built-in tools mark every list and pointer parameter as nullable, and some providers validate tool schemas against a narrower dialect: Mistral, for example, rejects the whole request with `Invalid tool schema: None is not of type 'array'` (code 3260). Optional parameters stay optional through `required`. Unions with more than one non-null type keep those types. A `required` or `enum` that is `null` (an empty Go list, as on the built-in `list_files` tool) is left out for the same reason.

With `provider: openai`, the response content may be a string (OpenAI) or an
array of typed parts, as sent by Mistral's reasoning models and other
OpenAI-compatible APIs. Text parts become the answer and `thinking` parts
become the reasoning (the `reasoning` field of the chat response), in
both non-streaming and streaming responses. Parts of other types are ignored.

```yaml
name: mistral-large
backend: cloud-proxy

proxy:
  mode: translate
  provider: openai
  upstream_url: https://api.mistral.ai/v1/chat/completions
  api_key_env: MISTRAL_API_KEY
  upstream_model: mistral-large-latest
```

#### Anthropic prompt caching

`proxy.cache_prompt: true` makes the translator add Anthropic
[prompt-cache](https://docs.anthropic.com/en/docs/build-with-claude/prompt-caching)
breakpoints (`cache_control: {type: ephemeral}`) to the stable prefix of every
request: the system block, the last tool, and the final message block (at most
three of Anthropic's four allowed breakpoints). Anthropic then serves that
repeated prefix at the cache-read rate (~0.1x input) on subsequent calls, which
sharply cuts cost on agentic or multi-turn workloads that re-send a large,
unchanging system-plus-tools prefix each turn.

The flag only applies with `mode: translate` and `provider: anthropic`; it has
no effect in passthrough mode, for other providers, or when unset (the system
field is then still emitted as a bare string).

```yaml
name: claude-cached
backend: cloud-proxy

proxy:
  mode: translate
  provider: anthropic
  upstream_url: https://api.anthropic.com/v1/messages
  api_key_env: ANTHROPIC_API_KEY
  upstream_model: claude-3-5-sonnet-20241022
  cache_prompt: true
```

## Loading secrets from a file

`api_key_file` is an alternative to `api_key_env` when your secret manager
mounts keys as files (e.g. Kubernetes secrets, Docker secrets, Vault Agent):

```yaml
proxy:
  api_key_file: /run/secrets/openai_api_key
```

The file is read at backend load time and trimmed of surrounding whitespace.
`api_key`, `api_key_env`, and `api_key_file` are mutually exclusive.

## The `proxy.remote` field

`proxy.remote` is the id of a
[remote]({{% relref "/administration/remotes" %}}). The remotes
feature sets it on the models that it creates. Do not write it by
hand. When it is set, LocalAI reads the upstream key from the remote when
it sends a load of the model. The key is bound to the address of the remote:
if `upstream_url` is not below that address, the model fails to load and gets
no key. You cannot combine it with `api_key`, `api_key_env` or
`api_key_file`: LocalAI refuses a config that sets both.

## Context window

LocalAI does not know the context window of a model that runs on another
server. This applies to `cloud-proxy` and `localai-proxy` models. Set
`context_size` to the window of the upstream model:

```yaml
name: claude-proxy
backend: cloud-proxy
context_size: 200000
```

When `context_size` is set, chats and clients use it as the window. When it is
not set, the window is unknown:

- Chats do not check the minimum window or the share of the window that tool
  definitions take, and the context meter shows no limit. The upstream server
  rejects a request that is too large.
- `/v1/models/capabilities` reports no `context_size`.
- [Context compression]({{% relref "/features/chats-and-agents/context-compression" %}})
  does not run.

The `--context-size` flag (`LOCALAI_CONTEXT_SIZE`) also sets `context_size`
for proxy models that have none.

## Combining with the intelligent router

A router model can spread traffic across local and cloud candidates. The
score classifier reads the policy descriptions and routes per request:

```yaml
name: smart-router
router:
  classifier: score
  classifier_model: arch-router-1.5b
  fallback: qwen-3-7b-local
  activation_threshold: 0.40
  policies:
    - label: casual
      description: small talk, greetings, short answers
    - label: code
      description: writing or debugging code in any programming language
    - label: heavy-reasoning
      description: long-form analysis, complex math, multi-step reasoning
  candidates:
    - model: qwen-3-7b-local
      labels: [casual]
    - model: gpt-4o-proxy
      labels: [casual, code]
    - model: claude-sonnet-proxy
      labels: [casual, code, heavy-reasoning]
```

The router rewrites `input.Model` to the chosen candidate; per-model PII,
ACLs, and the cloud-proxy fork all run against the resolved target.

See [Middleware: PII filtering and intelligent routing]({{% relref "/administration/middleware" %}})
for the full router and PII-filter reference.

## Proxying to another LocalAI (`localai-proxy`)

`cloud-proxy` supports chat, Messages and, with OpenAI OAuth, Responses. To serve a model from
another LocalAI instance for every API it has, use `backend: localai-proxy`.
The backend receives the request from the local pipeline like any other
backend and sends it to the REST API of the upstream LocalAI. Because it is a
normal backend, a `localai-proxy` model can be a stage of a realtime pipeline
or a target of a [failover chain]({{% relref "/models/model-failover" %}}).

```yaml
name: remote-llm
backend: localai-proxy
known_usecases: [chat]
proxy:
  # Base URL of the upstream LocalAI. Do not add /v1 or an endpoint path:
  # the backend adds the path for each API.
  upstream_url: https://argus.lan:8080
  # The model name on the upstream. When empty, the name of this config.
  upstream_model: gemma-3-12b
  # Optional. The upstream API key, from an environment variable
  # (or api_key_file). Sent as "Authorization: Bearer <key>".
  api_key_env: ARGUS_API_KEY
  # Optional. Time limit for each non-streaming request. Streams have no limit.
  request_timeout_seconds: 120
```

A model that does live transcription in a realtime pipeline also names a
realtime pipeline on the upstream. The backend opens a transcription session
on the upstream `/v1/realtime` endpoint with that pipeline:

```yaml
name: remote-stt
backend: localai-proxy
known_usecases: [transcript]
options:
  - realtime_pipeline:asr-pipeline
proxy:
  upstream_url: https://argus.lan:8080
  upstream_model: parakeet
```

Set `known_usecases` on every `localai-proxy` model. Failover uses it to match
targets, and LocalAI cannot guess the usecases of a remote model. For a chat
model, `known_usecases: [chat]` has one more effect: LocalAI sends the chat
messages to the upstream `/v1/chat/completions` endpoint, and the upstream
applies its own chat template, tool parsing and reasoning parsing. Without
`chat`, or when the config has its own templates, LocalAI renders the prompt
locally and sends it to `/v1/completions`. `proxy.mode` and `proxy.provider`
have no effect on this backend.

Supported APIs:

- Text: chat and completions (also streamed), embeddings, rerank, tokenize,
  detokenize, score.
- Audio: TTS (also streamed), sound generation, transcription (also streamed),
  live transcription (with `realtime_pipeline`), diarization, VAD, sound
  classification, audio transformations.
- Image, video and 3D: image generation, upscaling, video generation, 3D
  generation and animation. The backend downloads the files that the upstream
  generates.
- Vision: object detection, depth, face verification and analysis, voice
  verification, analysis and embeddings.
- Stores: set, get, delete, find.

Methods that have no REST API on the upstream return the gRPC error
`Unimplemented` ("localai-proxy: <method> has no upstream counterpart"). The
upstream returning `501 Not Implemented` maps to the same code. Both mean a
capability gap, not a broken target: audio encoding and decoding,
audio-to-audio streams, token classification (PII NER), model metadata,
fine-tuning, quantization and model export fall in this bucket. A failover
chain skips a target that returns `Unimplemented` and tries the next target,
but does not mark the target down. This applies to every API, also to the APIs
that report `Unimplemented` to the client as HTTP `501` (images, video, 3D,
detection, depth, face and voice).

Errors from the upstream: a 5xx response (other than 501) or a connection
failure becomes `Unavailable`, and a failover chain marks the target down. A
4xx response becomes `InvalidArgument`, and LocalAI returns it to the client
without a retry or a trip, except `429 Too Many Requests`, which becomes
`ResourceExhausted`: the request itself is fine, the upstream is just out of
capacity, so a failover chain retries it on the next target and trips the
rate-limited one, moving traffic off it until it recovers.

Known limits:

- Voice-profile paths pass through unresolved. When LocalAI resolves a TTS
  voice to a local file (for example a voice clone reference), the backend
  sends that path to the upstream, where it does not exist. Use voices that
  the upstream knows by name.
- Depth exports are not supported. The upstream writes them to its own disk,
  so a depth request with exports or a destination file returns
  `Unimplemented`. Depth maps and points without exports work.
- The REST transcription API has no end-of-utterance (`eou`) flag, so
  transcriptions through the proxy never set it. Live transcription through
  `realtime_pipeline` sets `eou` at the end of each utterance.
- Sound generation from a source audio file is not supported.
- Chat and completions do not forward grammars, so JSON mode and other
  grammar-constrained output are not enforced by the upstream. Images, audio
  and video attached to messages are not forwarded either. The backend logs a
  warning for each request that loses one of these fields.
- Streamed TTS cannot detect an upstream synthesis failure that ends the
  stream cleanly. The client receives the audio produced so far as a complete
  response, and a failover chain does not retry it. A stream that is cut off
  is reported as an error.
- `upstream_url` is the root of the upstream server. If it has a `/v1` path,
  the backend removes `/v1` and everything after it, and logs a warning.

## Limitations

- **Passthrough does no wire-shape translation.** Use `mode: translate` (with
  the constraints documented above) or send requests that match the upstream's
  format.
- **No output-side PII for non-streaming responses.** Streaming responses are
  filtered in flight; buffered responses pass through verbatim. Request-side
  PII covers both.
- **No retry or backoff.** Transient upstream failures bubble up to the client
  as `502 Bad Gateway`.
- **No request shape validation.** If the upstream rejects the body, its
  error envelope is forwarded to the client unchanged.
- **No capability detection.** LocalAI cannot tell whether the upstream model
  accepts images. Declare `vision` in `known_usecases` when it does (see
  [Images](#images)).

## Operational notes

- Cloud-proxy backends load like any other gRPC backend - they consume one
  process per loaded model and appear in the backend management view, but
  they hold no GPU memory.
- Usage stats and the trace log capture cloud-proxy requests like any other
  request. Token counts come from the upstream's `usage` field when present.
- Set `request_timeout_seconds` defensively - a hung upstream otherwise ties
  up an HTTP handler until the client disconnects.
