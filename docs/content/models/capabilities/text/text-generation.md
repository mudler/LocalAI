+++
disableToc = false
title = "Text generation"
weight = 10
description = "Generate text with LocalAI through the OpenAI-compatible API, with llama.cpp and other backends."
keywords = ["text generation","completions","chat completions","llm"]
aliases = ["/features/text-generation/"]
+++

LocalAI generates text with the `llama-cpp` backend and with other backends, such as `vllm` and `transformers`. See also the [Model compatibility]({{%relref "/models/compatibility-table" %}}) for an up-to-date list of the supported model families.

Note:

- You can also specify the model name as part of the OpenAI token.
- If only one model is available, the API will use it for all the requests.

## API Reference

### Chat completions

https://platform.openai.com/docs/api-reference/chat

For example, to generate a chat completion, you can send a POST request to the `/v1/chat/completions` endpoint with the instruction as the request body:

```bash
curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "messages": [{"role": "user", "content": "Say this is a test!"}],
  "temperature": 0.7
}'
```

Available additional parameters: `top_p`, `top_k`, `max_tokens`, `service_tier` (see [Request priority](#request-priority))

When a request omits `max_tokens`, the vLLM and SGLang backends do not cap generation at 200 tokens. Generation is bounded only by the context window of the model.

Reasoning models return their thinking in the `reasoning` field. When a model reasons and calls a tool in the same turn, see [Interleaved Thinking with Tool Calls]({{%relref "/models/capabilities/text/interleaved-thinking" %}}).

When `stream: true` is set and the llama.cpp backend fails before the first chunk, for example because the prompt exceeds the context size, the request fails with an HTTP error. The error message is not streamed as assistant content. An error after streaming has started is reported inside the stream.

### Edit completions

https://platform.openai.com/docs/api-reference/edits

To generate an edit completion you can send a POST request to the `/v1/edits` endpoint with the instruction as the request body:

```bash
curl http://localhost:8080/v1/edits -H "Content-Type: application/json" -d '{
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "instruction": "rephrase",
  "input": "Black cat jumped out of the window",
  "temperature": 0.7
}'
```

Available additional parameters: `top_p`, `top_k`, `max_tokens`.

### Completions

https://platform.openai.com/docs/api-reference/completions

To generate a completion, you can send a POST request to the `/v1/completions` endpoint with the instruction as per the request body:

```bash
curl http://localhost:8080/v1/completions -H "Content-Type: application/json" -d '{
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "prompt": "A long time ago in a galaxy far, far away",
  "temperature": 0.7
}'
```

Available additional parameters: `top_p`, `top_k`, `max_tokens`, `service_tier` (see [Request priority](#request-priority))

### Request priority

`/v1/chat/completions`, `/v1/completions` and `/v1/responses` accept the OpenAI `service_tier` field. It sets the priority class of the request. When requests wait for a free slot, a backend that queues requests (llama.cpp) serves a higher class first. Requests of one class are served in the order they arrive.

The `vllm` backend uses the class only when the vLLM engine runs the priority scheduling policy. Set it in the model configuration:

```yaml
engine_args:
  scheduling_policy: priority
```

With the default vLLM policy (`fcfs`), `service_tier` does not change the order of requests.

| `service_tier` | Class | Use it for |
|----------------|-------|------------|
| `flex` | batch (-1) | Work that nobody waits on, such as bulk jobs |
| `auto`, `default` or not set | default (0) | Normal requests |
| `priority` | interactive (1) | Requests that a person waits on |

Any caller can lower the priority of its own requests with `flex`. Only an administrator can use `priority`. For other callers, LocalAI changes `priority` to `default`. On a server without authentication (no user accounts and no API keys), every caller can use `priority`. An unknown value returns HTTP 400.

The response includes the tier that LocalAI used in `service_tier`, in every chunk of a streamed chat or text completion too.

LocalAI also sets the class of its own requests. A chat in the web UI and a chat from a connector are interactive. Sub-agents, jobs, triggers, pages and the indexing of collections are batch.

```bash
curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{
  "model": "my-model",
  "service_tier": "flex",
  "messages": [{"role": "user", "content": "Summarize this report."}]
}'
```

### List models

You can list all the models available with:

```bash
curl http://localhost:8080/v1/models
```

### Anthropic Messages API

LocalAI supports the Anthropic Messages API, which is compatible with Claude clients. This endpoint provides a structured way to send messages and receive responses, with support for tools, streaming, and multimodal content.

**Endpoint:** `POST /v1/messages` or `POST /messages`

**Reference:** https://docs.anthropic.com/claude/reference/messages_post

#### Basic Usage

```bash
curl http://localhost:8080/v1/messages \
  -H "Content-Type: application/json" \
  -H "anthropic-version: 2023-06-01" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "max_tokens": 1024,
    "messages": [
      {"role": "user", "content": "Say this is a test!"}
    ]
  }'
```

#### Request Parameters

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `model` | string | Yes | The model identifier |
| `messages` | array | Yes | Array of message objects with `role` and `content` |
| `max_tokens` | integer | Yes | Maximum number of tokens to generate (must be > 0) |
| `system` | string | No | System message to set the assistant's behavior |
| `temperature` | float | No | Sampling temperature (0.0 to 1.0) |
| `top_p` | float | No | Nucleus sampling parameter |
| `top_k` | integer | No | Top-k sampling parameter |
| `stop_sequences` | array | No | Array of strings that will stop generation |
| `stream` | boolean | No | Enable streaming responses |
| `tools` | array | No | Array of tool definitions for function calling |
| `tool_choice` | object | No | Tool choice strategy: `{"type": "auto"}`, `{"type": "any"}`, `{"type": "none"}`, or `{"type": "tool", "name": "..."}`. The bare strings "auto", "any" and "none" are accepted too |
| `metadata` | object | No | Per-request metadata passed to the backend (e.g., `{"enable_thinking": "true"}`) |

#### Message Format

Messages can contain text or structured content blocks:

```bash
curl http://localhost:8080/v1/messages \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "max_tokens": 1024,
    "messages": [
      {
        "role": "user",
        "content": [
          {
            "type": "text",
            "text": "What is in this image?"
          },
          {
            "type": "image",
            "source": {
              "type": "base64",
              "media_type": "image/jpeg",
              "data": "base64_encoded_image_data"
            }
          }
        ]
      }
    ]
  }'
```

#### Tool Calling

The Anthropic API supports function calling through tools:

```bash
curl http://localhost:8080/v1/messages \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "max_tokens": 1024,
    "tools": [
      {
        "name": "get_weather",
        "description": "Get the current weather",
        "input_schema": {
          "type": "object",
          "properties": {
            "location": {
              "type": "string",
              "description": "The city and state"
            }
          },
          "required": ["location"]
        }
      }
    ],
    "tool_choice": {"type": "auto"},
    "messages": [
      {"role": "user", "content": "What is the weather in San Francisco?"}
    ]
  }'
```

#### Streaming

Enable streaming responses by setting `stream: true`:

```bash
curl http://localhost:8080/v1/messages \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "max_tokens": 1024,
    "stream": true,
    "messages": [
      {"role": "user", "content": "Tell me a story"}
    ]
  }'
```

Streaming responses use Server-Sent Events (SSE) format with event types: `message_start`, `content_block_start`, `content_block_delta`, `content_block_stop`, `message_delta`, and `message_stop`.

#### Response Format

```json
{
  "id": "msg_abc123",
  "type": "message",
  "role": "assistant",
  "content": [
    {
      "type": "text",
      "text": "This is a test!"
    }
  ],
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "stop_reason": "end_turn",
  "usage": {
    "input_tokens": 10,
    "output_tokens": 5
  }
}
```

`stop_reason` is `end_turn`, `tool_use`, or `max_tokens` when the reply used up `max_tokens`.

### Open Responses API

LocalAI supports the Open Responses API specification, which provides a standardized interface for AI model interactions with support for background processing, streaming, tool calling, and advanced features like reasoning.

**Endpoint:** `POST /v1/responses` or `POST /responses`

**Reference:** https://www.openresponses.org/specification

#### Basic Usage

```bash
curl http://localhost:8080/v1/responses \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "input": "Say this is a test!",
    "max_output_tokens": 1024
  }'
```

#### Reuse assistant messages

When you manage conversation history in your client, append assistant messages from a response's `output` array to the next request's `input`.
Keep their content type as `output_text`. Use `input_text` for new user messages.
Include earlier conversation items that the model still needs.

For example, submit this body to `POST /v1/responses`:

```json
{
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "input": [
    {
      "type": "message",
      "role": "user",
      "content": [{"type": "input_text", "text": "What is the capital of France?"}]
    },
    {
      "type": "message",
      "role": "assistant",
      "content": [{"type": "output_text", "text": "Paris is the capital of France."}]
    },
    {
      "type": "message",
      "role": "user",
      "content": [{"type": "input_text", "text": "Which river flows through it?"}]
    }
  ]
}
```

#### WebSocket Responses

Connect to `ws://localhost:8080/v1/responses` (or `wss://` when TLS is
enabled) and send `response.create` messages over the WebSocket. Only one
response may be in progress on a connection. Wait for `response.completed` or
`response.failed` for the active response before sending the next
`response.create`. An `error` that rejects an invalid or additional
`response.create` applies only to that rejected message; it does not terminate
a response that is already in progress.

Set the WebSocket-only `generate` field to `false` to prepare a request without
running inference:

```json
{
  "type": "response.create",
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "generate": false,
  "store": false,
  "input": "Say this is a test!"
}
```

LocalAI emits `response.created` followed by `response.completed` with no
generated output. The completed response still has an ID that can continue the
prepared request:

```json
{
  "type": "response.create",
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "store": false,
  "previous_response_id": "resp_abc123",
  "input": []
}
```

Response IDs created with `store: false` are available only on the WebSocket
connection that created them and are removed when that connection closes. A
`previous_response_id` chain can contain multiple responses; LocalAI replays the
complete conversation from the oldest response through the referenced response
before appending the new input. The replay includes server-side MCP tool calls
and their results, which are stored as `function_call` and
`function_call_output` output items. Keep `store: false` for every descendant of a
connection-local response. LocalAI rejects a `store: true` response that depends
on connection-local history because the resulting stored chain would be broken
after the WebSocket closes.

After delivery, LocalAI discards buffered stream events for `store: false`
responses but retains their request and final response for continuation. A
connection admits at most 128 local responses and accepts a new local request
only while its current serialized history plus that request is at most 64 MiB.
When either admission threshold is reached, LocalAI returns
`connection_store_limit_reached`; reconnect to start a new local history. With
authentication enabled, globally stored response IDs can be continued only by
the identity that created them.

#### Request Parameters

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `model` | string | Yes | The model identifier |
| `input` | string/array | Yes | Input text or array of input items |
| `max_output_tokens` | integer | No | Maximum number of tokens to generate |
| `temperature` | float | No | Sampling temperature |
| `top_p` | float | No | Nucleus sampling parameter |
| `instructions` | string | No | System instructions |
| `tools` | array | No | Array of tool definitions: `function` tools, and `namespace` entries such as the ones Codex sends for MCP servers. The model sees a namespace member as `ns_{namespace}___{name}`; the `function_call` items returned carry the `namespace` and `name` again |
| `tool_choice` | string/object | No | Tool choice: "auto", "required", "none", or specific tool. To force a namespace member, name it with `namespace` and `name` |
| `stream` | boolean | No | Enable streaming responses |
| `background` | boolean | No | Run request in background (returns immediately) |
| `store` | boolean | No | Whether to store the response |
| `reasoning` | object | No | Reasoning configuration with `effort` and `summary` |
| `parallel_tool_calls` | boolean | No | Allow parallel tool calls |
| `max_tool_calls` | integer | No | Maximum number of tool calls |
| `presence_penalty` | float | No | Presence penalty (-2.0 to 2.0) |
| `frequency_penalty` | float | No | Frequency penalty (-2.0 to 2.0) |
| `top_logprobs` | integer | No | Number of top logprobs to return |
| `truncation` | string | No | Truncation mode: "auto" or "disabled" |
| `text_format` | object | No | Text format configuration |
| `metadata` | object | No | Custom metadata |
| `service_tier` | string | No | Priority class: `flex`, `default` or `priority`. See [Request priority](#request-priority) |

#### Input Format

Input can be a simple string or an array of structured items:

```bash
curl http://localhost:8080/v1/responses \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "input": [
      {
        "type": "message",
        "role": "user",
        "content": "What is the weather?"
      }
    ],
    "max_output_tokens": 1024
  }'
```

A string `input` is a user chat message, not a raw text-completion prefix.

For models configured with `template.use_tokenizer_template: true`, LocalAI
sends the input messages, instructions, history and tools to the backend as
structured messages, and the backend applies the model's native chat template.
This applies to buffered and streaming responses. The same routing applies to
`/v1/chat/completions`, `/v1/messages` and the Ollama `/api/chat` endpoint.
Some backends (vLLM, SGLang, transformers and MLX) apply the chat template only
when the prompt is empty. If LocalAI sent them a flattened prompt, they would
continue the input text instead of answering it.

#### Streaming responses

Set `"stream": true` to receive Server-Sent Events. Each `response.output_item.added` event assigns an `output_index` to an item.
Use that index and the item ID to associate later deltas and completion events with the same item.

If a request without explicit tools produces reasoning, the stream uses separate items for reasoning and answer text.
Each item keeps its original index throughout the stream.
The `response.completed` event includes both items in the same index order, followed by any automatically parsed tool calls.

#### Background Processing

Run requests in the background for long-running tasks:

```bash
curl http://localhost:8080/v1/responses \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "input": "Generate a long story",
    "max_output_tokens": 4096,
    "background": true
  }'
```

The response will include a response ID that can be used to poll for completion:

```json
{
  "id": "resp_abc123",
  "object": "response",
  "status": "in_progress",
  "created_at": 1234567890
}
```

#### Retrieving Background Responses

Use the GET endpoint to retrieve background responses:

```bash
# Get response by ID
curl http://localhost:8080/v1/responses/resp_abc123

# Resume streaming with query parameters
curl "http://localhost:8080/v1/responses/resp_abc123?stream=true&starting_after=10"
```

#### Canceling Background Responses

Cancel a background response that's still in progress:

```bash
curl -X POST http://localhost:8080/v1/responses/resp_abc123/cancel
```

#### Multiple Replicas (Distributed Mode)

In distributed mode LocalAI replicates response metadata across frontend
replicas, so retrieval, `previous_response_id` chaining and cancellation work
regardless of which replica the load balancer picks:

- `GET /v1/responses/{id}` returns the response from any replica.
- `POST /v1/responses/{id}/cancel` is delegated over NATS to the replica that is
  actually generating, so generation really stops. If that replica is gone, the
  response is reported as `cancelled` without blocking.
- **Streaming resume (`?stream=true&starting_after=N`) works on any replica**,
  because the event buffer is read from the database (see Durable Storage
  below). Without a database (it always exists in distributed mode, so this only
  concerns a build that cannot reach it) the buffer is in the memory of the
  replica that generates, and a resume that reaches another replica returns
  HTTP 409 naming the owning replica.

State mode (see the distributed-state rules): the response metadata is
**shared** state, a `SyncedMap` with a database `Store`. The table is the source
of truth, a replica that starts later loads the newest rows (up to 10000), and
changes reach the other replicas as deltas over NATS. The events are not sent
over NATS: every replica reads them from the table. The generation itself, and
its cancel function, live on one replica, the owner of the response; a cancel
reaches it over NATS and through the `cancel_requested` flag.

#### Durable Storage

When LocalAI has a database (authentication enabled, or distributed mode),
stored responses and the events of a background run are kept in two tables,
`open_responses` and `open_response_events`. Without a database the store stays
in memory, as before, and ends with the process.

With the tables:

- A response and its event buffer outlive a restart. `GET /v1/responses/{id}`,
  `previous_response_id` chaining and `?stream=true&starting_after=N` read the
  tables, so any replica serves them and they work after a restart.
- The owner writes events in batches: at once for any event that is not a
  `.delta` event, and for deltas every 250 ms or 64 events. If the process dies,
  the deltas of the last 250 ms are lost.
- The buffer keeps the same caps as the memory store (8192 events and 64 MiB per
  response, oldest first). A resume below the oldest kept event returns HTTP 409
  (`ErrOffsetLost`).
- Every read still checks the owner of the response: a caller who did not create
  it gets 404. An `item_reference` finds only an item of a response the caller
  created; the item of another user's response is "not found".
- Rows expire after `OPEN_RESPONSES_STORE_TTL`. With the TTL at 0 a database
  store applies a default of 7 days, because a table does not end with the
  process.

A running background response holds a lease in its row, which its owner renews
every 15 seconds (the lease lasts 45 seconds). When the owner dies, for example
because the pod is replaced, the lease runs out and the response is ended as
`failed` with the error code `server_restarted`. A final `response.failed` event
is added, so a client that resumes the stream gets every kept event and then
the end. LocalAI does not run the request again: a generation cannot continue
from a cut point, and tools may have had effects. Send the request again, with
`previous_response_id` to keep the context. A standalone server ends the runs a
previous process left when it starts. In distributed mode one frontend at a time
runs the sweep.

`POST /v1/responses/{id}/cancel` sets a `cancel_requested` flag in the row. The
owner checks it on every lease renewal, so a cancel works even if the bus message
is lost. If the owner died before it could stop, the response ends as `cancelled`.

#### Tool Calling

Open Responses API supports function calling with tools:

```bash
curl http://localhost:8080/v1/responses \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "input": "What is the weather in San Francisco?",
    "tools": [
      {
        "type": "function",
        "name": "get_weather",
        "description": "Get the current weather",
        "parameters": {
          "type": "object",
          "properties": {
            "location": {
              "type": "string",
              "description": "The city and state"
            }
          },
          "required": ["location"]
        }
      }
    ],
    "tool_choice": "auto",
    "max_output_tokens": 1024
  }'
```

For streaming requests with JSON tool output, LocalAI waits for the complete JSON
object before emitting a completed `function_call` item. Arguments can span
multiple tokens. Read the arguments from the `response.output_item.done` event
before executing the tool.

#### Reasoning Configuration

Configure reasoning effort and summary style:

```bash
curl http://localhost:8080/v1/responses \
  -H "Content-Type: application/json" \
  -d '{
    "model": "ggml-koala-7b-model-q4_0-r2.bin",
    "input": "Solve this complex problem step by step",
    "reasoning": {
      "effort": "high",
      "summary": "detailed"
    },
    "max_output_tokens": 2048
  }'
```

#### Response Format

```json
{
  "id": "resp_abc123",
  "object": "response",
  "created_at": 1234567890,
  "completed_at": 1234567895,
  "status": "completed",
  "model": "ggml-koala-7b-model-q4_0-r2.bin",
  "output": [
    {
      "type": "message",
      "id": "msg_001",
      "role": "assistant",
      "content": [
        {
          "type": "output_text",
          "text": "This is a test!",
          "annotations": [],
          "logprobs": []
        }
      ],
      "status": "completed"
    }
  ],
  "error": null,
  "incomplete_details": null,
  "temperature": 0.7,
  "top_p": 1.0,
  "presence_penalty": 0.0,
  "frequency_penalty": 0.0,
  "usage": {
    "input_tokens": 10,
    "output_tokens": 5,
    "total_tokens": 15,
    "input_tokens_details": {
      "cached_tokens": 0
    },
    "output_tokens_details": {
      "reasoning_tokens": 0
    }
  }
}
```

## Backends

### RWKV

RWKV support is available through llama.cpp (see below)

### llama.cpp

[llama.cpp](https://github.com/ggerganov/llama.cpp) is a popular port of Facebook's LLaMA model in C/C++.

{{% callout style="note" %}}

The `ggml` file format has been deprecated. If you are using `ggml` models and you are configuring your model with a YAML file, specify, use a LocalAI version older than v2.25.0. For `gguf` models, use the `llama` backend. The go backend is deprecated as well but still available as `go-llama`.

 {{% /callout %}}

#### Features

For the `llama-server` options you can set on a model, and for pasting a `llama-server` command into the model editor, see [Engine runtime settings]({{%relref "/models/engine-settings#llamacpp" %}}).

The `llama.cpp` model supports the following features:
- [📖 Text generation (GPT)]({{%relref "/models/capabilities/text/text-generation" %}})
- [🧠 Embeddings]({{%relref "/models/capabilities/text/embeddings" %}})
- [🔥 OpenAI functions]({{%relref "/api/openai-functions" %}})
- [✍️ Constrained grammars]({{%relref "/models/capabilities/text/constrained_grammars" %}})

#### Setup

LocalAI supports `llama.cpp` models out of the box. You can use the `llama.cpp` model in the same way as any other model. 

##### Manual setup

It is sufficient to copy the `ggml` or `gguf` model files in the `models` folder. You can refer to the model in the `model` parameter in the API calls.

[You can optionally create an associated YAML]({{%relref "/models/advanced-usage" %}}) model config file to tune the model's parameters or apply a template to the prompt.

Prompt templates are useful for models that are fine-tuned towards a specific prompt.

With the llama.cpp backend, streaming and non-streaming chat requests preserve
the template's grammar, stop strings, and message boundaries.

##### Automatic setup

LocalAI supports model galleries which are indexes of models. For instance, the huggingface gallery contains a large curated index of models from the huggingface model hub for `ggml` or `gguf` models.

For instance, if you have the galleries enabled and LocalAI already running, you can just start chatting with models in huggingface by running:

```bash
curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{
     "model": "TheBloke/WizardLM-13B-V1.2-GGML/wizardlm-13b-v1.2.ggmlv3.q2_K.bin",
     "messages": [{"role": "user", "content": "Say this is a test!"}],
     "temperature": 0.1
   }'
```

LocalAI will automatically download and configure the model in the `model` directory.

Models can be also preloaded or downloaded on demand. To learn about model galleries, check out the [model gallery documentation]({{%relref "/models" %}}).

#### YAML configuration

To use the `llama.cpp` backend, specify `llama-cpp` as the backend in the YAML file:

```yaml
name: llama
backend: llama-cpp
parameters:
  # Relative to the models path
  model: file.gguf
```

#### Backend Options

The `llama.cpp` backend supports additional configuration options that can be specified in the `options` field of your model YAML configuration. These options allow fine-tuning of the backend behavior:

| Option | Type | Description | Example |
|--------|------|-------------|---------|
| `use_jinja` or `jinja` | boolean | Enable Jinja2 template processing for chat templates. When enabled, the backend uses Jinja2-based chat templates from the model for formatting messages. | `use_jinja:true` |
| `context_shift` | boolean | Enable context shifting, which allows the model to dynamically adjust context window usage. | `context_shift:true` |
| `cache_ram` | integer | Size budget in MiB for the **server-side prompt cache** (a host-RAM store of idle slot KV states that's reloaded on a prompt-prefix hit, see [upstream PR #16391](https://github.com/ggml-org/llama.cpp/pull/16391)). Default: sized by the backend from the free host memory after the load, at most `8192` MiB (see [Server-side prompt cache](#server-side-prompt-cache-repeated-system-prompts)). `-1` removes the limit. `0` disables the prompt cache entirely. Together with `kv_unified` and `cache_idle_slots` this is what makes a repeated system prompt skip prefill on subsequent calls. | `cache_ram:4096` |
| `slot_save_path` | string | Directory where the slot save and restore API writes and reads prompt-cache files. Save and restore are off unless this is set. LocalAI creates the directory with mode `0700` if it is missing. See [Saving and restoring a prompt cache](#saving-and-restoring-a-prompt-cache). | `slot_save_path:/var/lib/localai/slots` |
| `parallel` or `n_parallel` | integer | Enable parallel request processing. When set to a value greater than 1, enables continuous batching for handling multiple requests concurrently. | `parallel:4` |
| `grpc_servers` or `rpc_servers` | string | Comma-separated list of gRPC server addresses for distributed inference. Allows distributing workload across multiple llama.cpp workers. Wins over `LLAMACPP_GRPC_SERVERS`; `none` loads the model with no RPC server at all, for example a small model on a [split server]({{%relref "/administration/p2p-model-split" %}}). | `grpc_servers:localhost:50051,localhost:50052` |
| `fit_params` or `fit` | boolean | Enable auto-adjustment of model/context parameters to fit available device memory. Default: `true`. | `fit_params:true` |
| `fit_params_target` or `fit_target` | integer | Target margin per device in MiB when using fit_params. Default: `1024` (1GB). | `fit_target:2048` |
| `fit_stream` | string | What to do when the weights that stay in system memory do not fit in the available RAM: `auto` (default) loads them from the mapped model file as needed (slow, reads the disk, but runs), `on` always does, `off` refuses the load ("model does not fit in memory and disk streaming is disabled") instead of paging from disk. With `auto` or `on` the backend also reserves a MoE expert cache and fits again when experts stay in system memory and `moe_cache_mib` is not set. When it streams a MoE model with a GPU, the routed experts stay in the model file: a small host tier of the MoE cache (`moe_cache_host_mib`) and the GPU cache hold the experts in use, and prompts are read in ubatches of up to 4096 tokens (switch `localai_moe_stream`, see [MoE streaming]({{%relref "/models/moe-streaming" %}})). The default of the instance is the environment variable `LOCALAI_FIT_STREAM`; this option wins over it. Streaming only reads the model file and never writes to the disk. The model editor has it as **Disk streaming** in the Memory group. See [GPU auto-fit]({{%relref "/models/model-configuration#gpu-auto-fit-mode" %}}). | `fit_stream:off` |
| `fit_params_min_ctx` or `fit_ctx` | integer | Minimum context size that can be set by fit_params. Default: `4096`. | `fit_ctx:2048` |
| `n_cpu_ffn` | integer | Keep the dense FFN weights of the first N layers on the CPU (upstream `--n-cpu-ffn`), the counterpart of `n_cpu_moe` for dense models. Default: `0`. | `n_cpu_ffn:12` |
| `yarn_orig_ctx` | integer | Original context size of the model for YaRN scaling (upstream `--yarn-orig-ctx`). `0` uses the model's training context size. | `yarn_orig_ctx:32768` |
| `moe_cache_mib` | integer | Size in MiB of a GPU cache for MoE expert weights that stay in host memory (upstream `--moe-cache-mib`). Unset, it is off, except that `fit_stream` reserves one when `gpu_layers` is on auto and experts stay in host memory (a quarter of the host weights, at most 4 GiB). `0` does not stop that: set `fit_stream:off`. It helps only when experts are in host memory, with `cpu_moe`, `n_cpu_moe` or a `fit_params` spill. The cache uses GPU memory, so lower `gpu_layers` or the fit result may change. Experimental upstream. A cache that is too small can thrash, because every token evicts its own experts. A rough starting point is about 10% of the total expert size. | `moe_cache_mib:4096` |
| `moe_cache_host_mib` | integer | Host tier of the MoE cache in MiB (upstream `--moe-cache-host-mib`, LocalAI patch 0080): the routed expert weights are not loaded, they stay in the model file and are read into this much pinned RAM when the router selects them, then uploaded to the GPU cache. Needs `moe_cache_mib` (or the cache `fit_stream` reserves); the backend ignores it when there is no GPU cache and the fit is off. Unset by default. `fit_stream` turns it on and sizes it by itself when it streams a MoE model with a GPU, so set it only to force a size. It only reads the model file. | `moe_cache_host_mib:2048` |
| `no_host` | boolean | Keep the weights in pageable memory instead of the pinned host buffer of the GPU (upstream `--no-host`). Default: `false`. `fit_stream` sets it by itself when it streams the experts from the file. | `no_host:true` |
| `moe_cache_cpu_share` | float | Share of the MoE cache misses that the CPU computes from the host experts instead of uploading them to the GPU once the cache is full, from `0` to `1` (upstream `--moe-cache-cpu-share`). Default `0`: every miss is uploaded. It applies only when the cache is on (`moe_cache_mib` > 0). Values outside 0 to 1 are ignored with a warning. The best value depends on the hardware. In the upstream tests a small cache did best with a high share and a large cache with a low one. Upstream ships `scripts/moe-cache-tune.py`, which wraps a plain `llama-server` command, to find both values. | `moe_cache_cpu_share:0.5` |
| `n_cache_reuse` or `cache_reuse` | integer | Minimum chunk size to attempt reusing from the cache via KV shifting. Default: `0` (disabled). | `cache_reuse:256` |
| `slot_prompt_similarity` or `sps` | float | How much the prompt of a request must match the prompt of a slot to use that slot. Default: `0.1`. Set to `0` to disable. | `sps:0.5` |
| `swa_full` | boolean | Use full-size SWA (Sliding Window Attention) cache. Default: `false`. | `swa_full:true` |
| `act_type` | string | Data type of the activations: `f32` or `bf16` (upstream `--act-type`). `bf16` is used only where the model and the devices support it, else `f32`. Default: `f32`. | `act_type:bf16` |
| `cont_batching` or `continuous_batching` | boolean | Enable continuous batching for handling multiple sequences. Default: `true`. | `cont_batching:true` |
| `check_tensors` | boolean | Validate tensor data for invalid values during model loading. Default: `false`. | `check_tensors:true` |
| `warmup` | boolean | Enable warmup run after model loading. Default: `true`. | `warmup:false` |
| `no_op_offload` | boolean | Disable offloading host tensor operations to device. Default: `false`. | `no_op_offload:true` |
| `device` or `devices` | string | Select the llama.cpp backend devices to use. Repeat the option or pass a comma-separated list; unlisted devices are excluded. Use the names reported by `llama-server --list-devices` / `--list-devices`. | `devices:CUDA1,CUDA2,CUDA3` |
| `kv_unified` or `unified_kv` | boolean | Use a single unified KV buffer shared across all sequences. Default: `true` (LocalAI override; upstream defaults to `false` but auto-enables it when slot count is auto). **Required for `cache_idle_slots` and scoring**: without it the server force-disables idle-slot saving at init, and score-enabled models are rejected at load time. | `kv_unified:false` |
| `kv_unified_per_slot` | integer | Context limit per parallel slot (upstream `--kv-unified-per-slot`). When `context_size` is not set, the shared KV cache is sized to `parallel` times this value. Default: unset. | `kv_unified_per_slot:8192` |
| `paged_kv` or `paged_serving` | boolean | Paged serving: the slots share one KV pool, requests start only when the pool has room, and a request is preempted when it runs out. See [Paged serving](#paged-serving). Default: `true`; `paged_kv:false` turns it off. | `paged_kv:false` |
| `kv_pool_tokens` | integer | Total size of the shared KV pool in tokens. Sets the context size. Default: `context_size`. | `kv_pool_tokens:32768` |
| `prefill_budget` or `max_prefill_tokens` | integer or `auto` | Prompt tokens read per step while other requests generate, so a long prompt does not stall them. `auto` adapts it to the number of decoding streams. An explicit value works with or without `paged_kv`. `0` turns it off. Default: `auto` with paged serving, `0` (off, as in upstream llama.cpp) with `paged_kv:false`. | `prefill_budget:512` |
| `prefill_long` | integer | The prefill budget holds back only prompts longer than this many tokens; shorter prompts are read whole. `0` holds back every prompt. Default: `1024`. | `prefill_long:0` |
| `kv_output_reserve` | integer | Free cells a request needs beyond its prompt before it starts, capped at its max tokens. Only with `paged_kv`. Default: `256`. | `kv_output_reserve:512` |
| `paged_preempt` | boolean | With paged serving, preempt a request when the pool runs out, and resume it later. Default: `true`. Not recommended to turn off: with `paged_preempt:false` a pool that overflows fails every in-flight stream with HTTP 500 "Context size has been exceeded". | `paged_preempt:false` |
| `spec_max_streams` | integer | Speculative drafting pauses while more than this many streams decode, and resumes when the count drops by a quarter (at least one). `0` never pauses. Default: when `spec_mode` is `auto` (the default), `0` for every drafter, which Automatic already switches per number of streams (the text drafter that LocalAI adds on its own to a mixture-of-experts model also defaults to `1`); with `adaptive` or `fixed`, `4`. Set a number to pause drafting above it, or `spec_mode:off` to stop drafting. | `spec_max_streams:8` |
| `spec_mode` | string | Draft mode for a model with a drafter. `auto` (Automatic, the default): the server chooses among plain decoding, drafts of `spec_n_max` tokens and drafts of half of that, and keeps the fastest for the current load. It measures the step time of each choice and the acceptance of the current requests while it serves; in plain decoding one request at a time drafts a short sample now and then. The drafter rests in plain decoding: a draft model catches up on the last 256 tokens before it drafts again, and an MTP, EAGLE3 or DFlash drafter reads 32 batches first. For those drafters, a request that arrives alone starts with drafts, without that wait, so it is judged on its own text. `adaptive`: always draft, and pick each draft length from the measured acceptance and step time, up to `spec_n_max`. `fixed`: always draft `spec_n_max` tokens. `off`: do not draft. On NVIDIA Jetson Thor the default for a draft model (not EAGLE3) is `fixed`, which was faster there. A `spec_max_streams` set in the model still pauses drafting first. | `spec_mode:fixed` |
| `spec_adaptive` | boolean | Older form of `spec_mode`: `true` is `adaptive` and `false` is `fixed`. `spec_mode` wins when both are set. | `spec_adaptive:false` |
| `localai_mmq_stream_k_order` | boolean | Switch of LocalAI's llama.cpp patch 0010 (NVIDIA CUDA): MMQ matrix multiplications with more tiles than GPU blocks walk the column tiles outermost, 2% to 13% faster prompt processing at micro-batch 256 and 512 on GB10. Published runs on discrete cards show losses. Sets `LLAMA_LOCALAI_MMQ_STREAM_K_ORDER` before the model loads, unless it is already set. Unset, it runs only on GB10; `true` runs it on every NVIDIA GPU; `false` runs the upstream code everywhere. | `localai_mmq_stream_k_order:false` |
| `localai_fa_ncols2` | boolean | Switch of LocalAI's llama.cpp patch 0012 (NVIDIA CUDA): from 32 tokens up, flash attention picks the tile width that pads the attention head groups least, 11% to 13% faster prompt processing for Qwen3-14B on GB10. Its author reports slower cases on a discrete card. Sets `LLAMA_LOCALAI_FA_NCOLS2` before the model loads, unless it is already set. Unset, it runs only on GB10; `true` runs it on every NVIDIA GPU; `false` runs the upstream code everywhere. | `localai_fa_ncols2:false` |
| `localai_pdl_stage` | boolean | Switch of LocalAI's llama.cpp patch 0014 (NVIDIA CUDA, Hopper and newer): the quantized mat-vec kernel prefetches its weights into L2 before it waits for the previous kernel. Decode 3% to 14% faster on GB10 and about 6% on Thor. Sets `LLAMA_LOCALAI_PDL_STAGE` before the model loads, unless it is already set. Default: `true`. | `localai_pdl_stage:false` |
| `localai_mmq_few_start` | boolean | Switch of LocalAI's llama.cpp patch 0015 (NVIDIA GB10 and Thor): with 2 to 8 tokens in a step, quantized matmuls move from the mat-vec kernel to the few-row MMQ kernel at the column count that measured fastest on each GPU. On GB10 Qwen3-8B and Llama-3.1-8B Q4_K_M decoded 4% faster with 2 streams, on Thor 12% faster with 2 streams and 28% with 3. Sets `LLAMA_LOCALAI_MMQ_FEW_START` before the model loads, unless it is already set. Default: `true`. | `localai_mmq_few_start:false` |
| `localai_moe_group_small` | boolean | Switch of LocalAI's llama.cpp patch 0016 (NVIDIA CUDA): MoE models with 2 to 8 tokens in a step read each expert once for all the tokens routed to it. Sets `LLAMA_LOCALAI_MOE_GROUP_SMALL` before the model loads, unless it is already set. Unset, it runs only for MXFP4 and Q5_0 experts on GB10, where it measured 6.5% to 12.3% faster; `true` runs it for every supported type on every GPU, which was slower on Thor; `false` runs the upstream code everywhere. | `localai_moe_group_small:false` |
| `localai_drop_page_cache` | boolean | Switch of LocalAI's llama.cpp patch 0020 (Linux, GPU that shares memory with the CPU, such as NVIDIA GB10, Thor and Orin): the page cache copy of the model file is dropped while the model loads, so the weights take their memory once. Decode speed does not change; loading the same model again reads the file from disk. Sets `LLAMA_LOCALAI_DROP_PAGE_CACHE` before the model loads, unless it is already set. Default: `true`. | `localai_drop_page_cache:false` |
| `localai_fast_sample` | boolean | Switch of LocalAI's llama.cpp patch 0021 (every backend): sampling takes the largest logits straight from the output row instead of building and sorting a candidate list over the whole vocabulary, with the same sampled tokens. Decode 2.7% to 3.8% faster on GB10 with Qwen3-8B. Sets `LLAMA_LOCALAI_FAST_SAMPLE` before the model loads, unless it is already set. Default: `true`. | `localai_fast_sample:false` |
| `localai_graph_arenas` | boolean | Switch of LocalAI's llama.cpp patch 0022 (every backend), a backport of ggml-org/llama.cpp#31156: decode and speculative verify steps keep the graph of each batch shape (up to 16 to 64 shapes) instead of rebuilding it whenever the number of streams or drafted tokens changes. With a draft model, decode 5% to 8% faster on GB10 with Qwen3-8B. Sets `LLAMA_LOCALAI_GRAPH_ARENAS` before the model loads, unless it is already set. Default: `true`. | `localai_graph_arenas:false` |
| `localai_split_gate` | boolean | No effect: llama.cpp now always reads the gate weights of short rows in a separate loop, on every GPU that takes the short-row mat-vec kernel. The option stays so that model files that set it keep loading; Automatic, On and Off do the same. Sets `LLAMA_LOCALAI_SPLIT_GATE` before the model loads, unless it is already set. | `localai_split_gate:false` |
| `localai_small_k_inclusive` | boolean | Decode of models whose rows are exactly at the short-row limit (2048 values for Q4_K, for example): they also take the short-row mat-vec kernel. From an earlier revision of an open llama.cpp pull request, with identical results. Upstream llama.cpp does this on every GPU. Auto runs it only on Jetson Thor, where Qwen2.5-3B Q4_K_M decoded 18% faster and OLMoE 7% faster, or 22% and 18% together with the gate weight loop; other GPUs use the shorter limit. On runs it on every GPU that has this kernel, as upstream does: on GB10 it was 1% to 3% slower, on an RTX 5090 up to 2.5% faster. Off uses the shorter limit on every GPU. Sets `LLAMA_LOCALAI_SMALL_K_INCLUSIVE` before the model loads, unless it is already set. | `localai_small_k_inclusive:false` |
| `localai_mmvq_geom` | boolean | Launch geometry of the mat-vec kernel for single-token decode matmuls of mixture-of-experts models with Q5_K, Q6_K and Q8_0 weights: a block of 1 or 2 warps on 4 rows instead of 4 warps on one row, for one token of an expert matmul and for 1 to 3 columns of the other matmuls. Auto runs it only on Jetson Thor, where decode of a 35B-A3B model with 3B active parameters was 5% to 8% faster, a window of 2 or 3 tokens 7% to 9% faster in llama-bench, and decode with MTP up to 1% faster. On GB10 it was measured and is not on by default: forced on, plain decode is slower. On runs it on every NVIDIA GPU. Off (0) runs the upstream geometry. The sum of a row is added in another order, so plain decode can differ from the upstream result in the last bits; MTP output was identical. Sets `LLAMA_LOCALAI_MMVQ_GEOM` before the model loads, unless it is already set. | `localai_mmvq_geom:false` |
| `localai_li_small_tile` | boolean | Decode of several sequences and speculative verify of models with a 4-head block selection indexer (Qwen4): for 2 to 7 tokens the indexer reads the keys once for several tokens instead of once per token. From an open llama.cpp pull request. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; it was measured on DGX Spark (GB10) and Jetson Thor. On Thor, a 35B-A3B model with 3B active parameters decoding 4 or 6 sequences was 3% to 5% faster at a 32K context and 11% faster with 4 sequences at 100K; one stream with MTP gained up to 2%. On GB10, 6 sequences were 5% faster at 32K and 34% faster at 100K, and 4 sequences 18% faster at 100K. On runs it on every GPU. Off runs the upstream code. Prompt processing does not change. Sets `LLAMA_LOCALAI_LI_SMALL_TILE` before the model loads, unless it is already set. | `localai_li_small_tile:false` |
| `localai_hc_norm` | boolean | Prompt reading of models with hyper-connection residual streams (Qwen4): the norm in front of each mix does not write its normalised stream. The matmul quantises its input straight from the raw stream and the mix computes the norm again, so each mix moves less memory. The output is bit-identical to the upstream nodes. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, and on AMD RDNA3.5; it was measured on DGX Spark (GB10), Jetson Thor and AMD Strix Halo. With a 35B-A3B model, GB10 read prompts of 4K, 16K and 100K tokens 4% to 5% faster, Thor prompts of 4K and 16K tokens about 2% faster, and Strix Halo prompts of 16K tokens 5% faster and 8 streams of 512 and 4K tokens 4% to 6% faster (with the residual-update fusion that follows it). On runs it on every NVIDIA GPU and on RDNA3.5. Off runs the upstream code. Decode and prompts below 32 tokens do not change. Sets `LLAMA_LOCALAI_HC_NORM` before the model loads, unless it is already set. | `localai_hc_norm:false` |
| `localai_rdna35_q6k_mmq` | boolean | Switch of LocalAI's llama.cpp patch 0040 (AMD ROCm, RDNA3.5): Q6_K weights with 257 to 512 prompt tokens use the quantized matmul kernel instead of a dequantize and a hipBLAS matmul, for the weight shapes where it measured faster (rows of a multiple of 2048 values, 3072 or more rows). Prompt processing 8.7% to 10.1% faster for a Q6_K 8B model on Strix Halo. The output can differ slightly, in the last bits, so a greedy text can diverge after some tens of tokens. Off runs the upstream code. Sets `LLAMA_LOCALAI_RDNA35_Q6K_MMQ` before the model loads, unless it is already set. Default: `true`. | `localai_rdna35_q6k_mmq:false` |
| `localai_rdna35_fa_wmma_nogqa` | boolean | Switch of LocalAI's llama.cpp patch 0041 (AMD ROCm, RDNA3.5): models without grouped-query attention, such as OLMoE, run prompt attention on the WMMA flash attention kernel. Prompt processing 2% to 6% faster for OLMoE on Strix Halo. Sets `LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA` before the model loads, unless it is already set. Default: `true`. | `localai_rdna35_fa_wmma_nogqa:false` |
| `localai_moe_reduce_order` | boolean | Switch of LocalAI's llama.cpp patch 0377 (AMD ROCm and NVIDIA CUDA; Automatic: AMD RDNA3.5 with shared memory): prompt processing of mixture-of-experts models on AMD RDNA3.5 GPUs that share memory with the CPU. The kernel that adds the outputs of the routed experts of a token, each scaled by its router weight, runs the blocks of one token next to each other, so the blocks that run at the same time read whole expert rows. In the upstream order they read 1 KiB of many rows at power-of-two strides, and with Qwen4 the kernel used only a quarter of the memory bandwidth. Each output value has the same terms in the same order: the output is bit-identical. On Strix Halo (Radeon 8060S, Qwen4-35B-A3B UD-Q4_K_XL) the kernel took 0.7 ms per batch of 2048 tokens, not 2.7 ms; prompts of 4K tokens ran 5.2% faster and prompts of 512 tokens 3.7% faster, faster in every round. Replies did not change, and NemoChonk Nano (narrower rows) did not change. Auto runs it on AMD RDNA3.5 GPUs that share memory with the CPU. Discrete GPUs and NVIDIA GPUs keep the upstream order unless it is on, because none was measured. On runs it on every GPU. Off keeps the upstream order. Sets `LLAMA_LOCALAI_MOE_REDUCE_ORDER` before the model loads, unless it is already set. Default: Automatic. See [LocalAI speed patches]({{%relref "/models/engine-settings#localai-speed-patches" %}}). | `localai_moe_reduce_order:false` |
| `localai_metal_moe_fewrow` | boolean | Switch of LocalAI's llama.cpp patch 0070 (Apple Metal): tokens routed to the same Q8_0 expert share one read of its weights. Sets `LLAMA_LOCALAI_METAL_MOE_FEWROW` before the model loads, unless it is already set. Default: `true`. See [LocalAI speed patches]({{%relref "/models/engine-settings#localai-speed-patches" %}}). | `localai_metal_moe_fewrow:false` |
| `localai_metal_fa_gqa` | boolean | Switch of LocalAI's llama.cpp patch 0071 (Apple Metal): decode attention reads each K/V element once per GQA group from a KV of 4096 tokens. Sets `LLAMA_LOCALAI_METAL_FA_GQA` before the model loads, unless it is already set. Default: `true`. | `localai_metal_fa_gqa:false` |
| `localai_moe_stream` | boolean | Switch of LocalAI's llama.cpp patches 0082 and 0083 (MoE streaming engine): when `fit_stream` streams a MoE model with a GPU, the experts stay in the model file behind the tiers of the MoE cache, and prompts read each expert once per 4096-token ubatch with several threads. `false` streams the whole mapping as before. Sets `LLAMA_LOCALAI_MOE_STREAM` before the model loads, unless it is already set. Default: `true`. | `localai_moe_stream:false` |
| `localai_moe_prefetch` | boolean | Switch of LocalAI's llama.cpp patch 0084 (MoE streaming read-ahead): while one layer of a streamed MoE model reads a prompt, the experts of the next layer that it used most are read from the disk into 384 MiB of host memory that `fit_stream` takes from the device tier. Same output. Unset reads ahead when the disk can do it in the time the layer computes and the device tier has room; `true` reads ahead always; `false` reads each expert when the layer needs it. Sets `LLAMA_LOCALAI_MOE_PREFETCH` before the model loads, unless it is already set. Default: unset. | `localai_moe_prefetch:false` |
| `localai_moe_cache_preload` | boolean | Switch of LocalAI's llama.cpp patch 0091 (MoE cache fill at load): when the model has a MoE cache, one batch of 512 tokens at load counts the experts each layer uses and copies the most used ones into the cache on the device, so the first prompts do not read them from the model file. About 3 s more load time on a DGX Spark. Same output. `false` leaves the cache empty at load. Sets `LLAMA_LOCALAI_MOE_CACHE_PRELOAD` before the model loads, unless it is already set. Default: on. | `localai_moe_cache_preload:false` |
| `localai_prompt_sweep` | boolean | Switch of LocalAI's llama.cpp patch 0344 (prompt sweep): when DeepSeek V4.1 runs with a MoE cache, one call takes 16384 prompt tokens in the same micro-batches, so the layers that only the end of a call needs run once per call. Same output. A request that arrives while another one reads its prompt waits for the call to end. `false` reads one micro-batch per call. Sets `LLAMA_LOCALAI_PROMPT_SWEEP` before the model loads, unless it is already set. Default: on. | `localai_prompt_sweep:false` |
| `localai_mmq_fused_iq` | boolean | Switch of LocalAI's llama.cpp patch 0092 (fused gate/up/GLU MMQ for IQ2 and IQ3 experts, NVIDIA Turing and newer): the gate and up matmuls and the GLU of a mixture-of-experts layer run as one kernel for IQ2_XXS, IQ2_XS, IQ2_S, IQ3_XXS and IQ3_S experts, as upstream llama.cpp does for Q4_K, Q5_K, Q6_K, Q8_0, IQ4_XS and NVFP4. Prompts of Qwen3.8 Flash-Next IQ3_XXS read 2.5% to 4.8% faster on a DGX Spark (GB10), decode unchanged. Default: `true`; `false` runs the upstream path. | `localai_mmq_fused_iq:false` |
| `localai_fa_q4_0_rows` | boolean | Switch of LocalAI's llama.cpp patch 0094 (sparse flash attention decode for a q4_0 K/V cache, NVIDIA CUDA), a backport of ggml-org/llama.cpp#34075: decode of models that read only some cells of a long context (the sparse attention layers of Qwen4) with a q4_0 K/V cache: only the cells they need are converted to f16 and the sparse MMA kernel runs, where the dense kernel read every cell. Backport of an open llama.cpp pull request. On GB10, Qwen3.8 Flash-Next IQ3_XXS decoded 10% faster at a 32K context and 21% faster at 64K; short contexts did not change. It is a different kernel from the dense one, so a long greedy answer can diverge after a few dozen words. Off runs the upstream path. Sets `LLAMA_LOCALAI_FA_Q4_0_ROWS` before the model loads. Default: `true`. | `localai_fa_q4_0_rows:false` |
| `localai_ngram_auto` | boolean | Switch of LocalAI's llama.cpp patch 0093 (every backend): With no draft model and no MTP, the server drafts from the text itself: it copies what followed the last time the current words appeared, and the model checks every drafted token, so the text is the same as without drafting, apart from small numeric differences between batched and single-row steps, which can change a few tokens where two tokens are almost equally likely. It is exactly the same only with localai_exact_verify on, which makes decoding slower. It times what drafting costs and stops it where it does not pay, so models that run partly from disk lose nothing. On GB10 with Qwen3-8B at 1 stream, answers that repeat their input (code edits, quotes) ran 2.7x to 5.4x faster; other text ran within 1% of the speed without it. A mixture-of-experts model drafts only while one request generates (`spec_max_streams` changes that); one that streams its experts from disk gets this drafter only with a single slot. A model with `spec_type:none` never gets this drafter, also with this switch on. Off keeps upstream behaviour: no drafting without a draft model. Sets `LLAMA_LOCALAI_NGRAM_AUTO` before the model loads, unless it is already set. Default: `true`. | `localai_ngram_auto:false` |
| `localai_mtp_lookup` | boolean | With one slot and automatic MTP, try copying a continuation after 64 generated tokens match the prompt. The model verifies every proposal. Resume MTP if copying saves no time. A fixed draft length or confidence threshold disables lookup. |
| `localai_mmq_group` | boolean | Process the last rows of a prompt with smaller tiles for eligible experts. Auto selects supported shapes on SM80 or integrated NVIDIA GPUs with compute capability 11.0 or later. On also tries other compatible NVIDIA GPUs and shapes. |
| `localai_gdn_mma` | boolean | Auto also permits the tensor core kernel on SM80, Jetson AGX Orin and Thor. Off keeps the upstream choice: the kernel runs only where upstream runs it. Results can differ even with greedy decoding. |
| `localai_ssm_conv_prefill` | boolean | Read the prompt and convolution state in one pass for eligible state space models. This applies to batches of 512 to 2,048 tokens per sequence on SM80, SM120, SM121 and integrated SM110 GPUs. On AMD gfx1151, batches must contain 128 to 2,048 tokens per sequence. Off keeps the upstream implementation. |
| `localai_direct_pack` | boolean | Pack SwiGLU output directly into Q8_1 for the Q5_K down projection. Use one visible GB10 or a discrete SM120 GPU with 170 or 188 streaming multiprocessors, such as the RTX 5090 or RTX PRO 6000 Blackwell Server Edition. On SM120, leave GGML_CUDA_ENABLE_UNIFIED_MEMORY unset. This requires native NVFP4 gate and up projections, 8 of 256 experts and a microbatch of 2,044 or 2,048 tokens. Off runs the packing step separately. | `localai_direct_pack:false` |
| `localai_expert_pf` | boolean | Decode of mixture-of-experts models: once a mat-vec block knows its expert, it asks for all the weight rows of that expert into the L2 cache before it reads them, so the loop does not wait for each step. The output is bit-identical. Auto runs it only on DGX Spark (GB10), where a 35B-A3B model with 3B active parameters decoded one stream 2.3% faster and four and eight streams were unchanged; on Jetson Thor it was 0.8% to 2.5% slower. On runs it on every NVIDIA GPU. Off runs the upstream code. | `localai_expert_pf:false` |
| `localai_moe_groups` | boolean | Mixture-of-experts models with 25 to 128 tokens in one batch (many streams decoding or drafting at once, verify rounds of a draft model, short prompt chunks): the few-row quantized matmul takes up to 64 tokens instead of 24, and the full one uses a 16 column tile instead of 8. This changes the numerical output slightly, in the last bits, for batches of 25 to 64 tokens. Auto runs it only on Jetson Thor, where decode and drafting with 8 and 16 streams were 2% to 22% faster and prompts and one-stream decode were unchanged; on DGX Spark (GB10) it was within noise. On runs it on every NVIDIA GPU. Off runs the upstream choice and keeps the old output. | `localai_moe_groups:false` |
| `localai_int8_dense` | boolean | Prompt batches of 128 tokens or more: the attention, state space and output projections from layer 8 on run as an int8 matrix multiplication instead of the quantized one. The int8 rows are built from the weights when first used and take about 1 GiB of GPU memory. This changes the numerical output: on Qwen4-35B-A3B the mean KL divergence to the old output is 0.012, about the size of the change that the few-row MMQ start of patch 0015 makes, and the top token stays the same at 96 of 100 positions. Auto runs it on Jetson Thor and DGX Spark (GB10), where a prompt of 16,384 tokens was read 12% and 6% faster. Discrete GPUs of compute capability 12.0 (RTX 5090, RTX PRO 6000) keep MMQ unless it is on: on an RTX 5090 the output moved by a mean KL divergence of 0.062 (4K) and 0.058 (16K) against stock llama.cpp, past the accepted floor, and with localai_gdn_ninfer on it added no speed. On runs it on every NVIDIA GPU from Ampere on, which was not measured on other cards. Off keeps the quantized matmul and the old output. | `localai_int8_dense:false` |
| `localai_glue` | boolean | Prompt processing of Qwen4 (qwen4exp) models: the closing norm of a gated delta net layer, the output gate of a full attention layer and the q8_1 quantiser of the matmul after each of them run in one kernel, and the q8_1 image of a matmul input is kept for the next matmul that reads the same tensor. The result does not change: the output is bit-identical. Auto runs it on DGX Spark (GB10), Jetson Thor and discrete GPUs of compute capability 12.0 (measured on the RTX 5090; the RTX PRO 6000 has the same compute capability), where prompt processing was about 3% to 6% faster (a 16K prompt: GB10 +6.1%, Thor +3.6%, RTX 5090 +3.6%) and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the upstream nodes. | `localai_glue:false` |
| `localai_gdn_ninfer` | boolean | Prompt processing of models with gated delta net layers (16 query/key heads and 32 value heads, as in Qwen3.5 and Qwen4 35B-A3B): a chunked kernel adapted from NInfer keeps the state in registers and streams the chunks through a producer warp. It rounds q, k and the value tile to BF16 for the tensor cores, so the output changes slightly, in the last bits, and a greedy reply can differ. Auto runs it on DGX Spark (GB10) and Jetson Thor, where prompts of 4K and 16K tokens were 1.7% to 1.9% faster on GB10 and about 5% faster on Thor, and decode was unchanged. Discrete GPUs of compute capability 12.0 (RTX 5090, RTX PRO 6000) keep the upstream kernels unless it is on: on an RTX 5090 the first token came 15% (4K) and 7% (16K) sooner, but the output moved by a mean KL divergence of 0.068 and 0.060 against stock llama.cpp, past the accepted floor. On runs it on every NVIDIA GPU with compute capability 8.0 or higher. Off runs the upstream kernels and keeps the old output. | `localai_gdn_ninfer:false` |
| `localai_gdn_heads` | boolean | Prompt processing of models with gated delta net layers that do not have 16 query/key heads and 32 value heads, for example 24 and 24 (NemoChonk Nano): these ran the kernel that goes one token at a time, and the chunked kernels adapted from NInfer now run these layouts too. The padded value heads of NemoChonk Nano (64 live columns of 128) run through it too. The chunked kernels round q, k and the value tile to BF16 for the tensor cores, so the output changes slightly, in the last bits, and a greedy reply can differ. It acts only where the chunked kernels of the switch for Qwen3.5 and Qwen4 models run. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; on the measured devices prompts of 512, 4K and 16K tokens ran 9.2%, 12.7% and 12.4% faster on Jetson Thor and 7.7%, 8.4% and 7.5% faster on GB10 (NemoChonk Nano; the GB10 clocks were capped, so its absolute times are below a stock GB10). Discrete GPUs, the RTX 5090 included, keep the upstream path unless it is on, because none was measured. On runs it on every GPU where those kernels run. Off keeps the kernel that goes one token at a time for these layouts. Sets `LLAMA_LOCALAI_GDN_HEADS` before the model loads, unless it is already set. | `localai_gdn_heads:false` |
| `localai_qkv_conv` | boolean | Prompt processing, batches of 64 tokens or more, of models whose recurrent layers feed the short convolution with the concatenation of the query, key and value projections (NemoChonk Nano): the convolution reads each projection where it is instead of a concatenated copy, and one kernel also writes the convolution state. The arithmetic is the same: the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer; on the measured devices, on top of the switch for other head layouts, prompts of 512, 4K and 16K tokens ran 3.4%, 6.0% and 5.9% faster on Jetson Thor and 2.5%, 4.8% and 5.1% faster on GB10 (NemoChonk Nano; the GB10 clocks were capped, so its absolute times are below a stock GB10). Discrete GPUs, the RTX 5090 included, keep the upstream path unless it is on, because none was measured. On runs it on every NVIDIA GPU. Off copies the projections into one tensor first, as before. On Jetson Orin the output was checked with op tests; its speed was not measured. Sets `LLAMA_LOCALAI_QKV_CONV` before the model loads, unless it is already set. | `localai_qkv_conv:false` |
| `localai_qkv_conv_replay` | boolean | Prompt speed, with a drafter loaded (MTP, a draft model or n-gram drafting), of models whose recurrent layers feed the short convolution with the concatenation of the query, key and value projections (NemoChonk Nano). A context that can take back drafted tokens keeps the state of the convolution as a history, and localai_qkv_conv did not run on that graph, so every prompt copied the projections into one tensor first. Now a prompt batch of 64 tokens or more reads each projection where it is, takes the window of the convolution from the history and writes its new columns back there, in one kernel. The arithmetic is the same: the output is bit-identical. It acts only where localai_qkv_conv runs. Off copies the projections first in such a context, as before. Sets `LLAMA_LOCALAI_QKV_CONV_REPLAY` before the model loads, unless it is already set. | `localai_qkv_conv_replay:false` |
| `localai_gdn_close_split` | boolean | Prompt processing of Qwen4 (qwen4exp) models whose file keeps the gate projection of the gated delta net layers as a tensor of its own (attn_gate, as the public NVFP4 file of Qwen4-35B-A3B does): the closing norm and the output gate of each such layer run in one kernel with the quantizer of the next matrix multiplication, as localai_glue does for a file with one merged projection, also when that multiplication takes the int8 path of localai_int8_dense. The arithmetic is the same: the output is bit-identical. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file) prompts of 512, 4K and 16K tokens ran 1.1%, 1.3% and 1.1% faster, and 0.3%, 1.2% and 1.0% faster with localai_int8_dense_wide on; on DGX Spark (GB10) prompts of 4K and 16K tokens ran 2.2% and 3.2% faster. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. Discrete GPUs, the RTX 5090 included, keep the separate nodes unless it is on, because none was measured. On runs it on every NVIDIA GPU where localai_glue runs. Off keeps the separate nodes. No effect when localai_glue is off. Sets `LLAMA_LOCALAI_GDN_CLOSE_SPLIT` before the model loads, unless it is already set. | `localai_gdn_close_split:false` |
| `localai_attn_glue` | boolean | Prompt processing of models with a sigmoid output gate on the attention (Qwen4, qwen4exp). In each full attention layer the gate runs in the kernel that quantizes the input of the output projection (attn_output), also when that projection takes the int8 path of localai_int8_dense. With the selected attention of localai_ext_qsa_pick, the query norm and the rotary embedding also write the query straight into the padded buffer that the attention reads, so the copy of the query is gone. The arithmetic is the same: the output is bit-identical. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file, prompt chunk at 4096) prompts of 4K and 16K tokens ran 1.2% and 0.9% faster, faster in every round; prompts of 512 tokens did not change. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. Discrete GPUs, the RTX 5090 included, keep the separate nodes unless it is on, because none was measured. On runs it on every NVIDIA GPU. Off keeps the separate nodes. The variable also takes 2 (the gate only) and 3 (the query buffer only). Sets `LLAMA_LOCALAI_ATTN_GLUE` before the model loads, unless it is already set. | `localai_attn_glue:false` |
| `localai_prefill_fusion` | boolean | Prompt processing on NVIDIA GPUs: a framework in the CUDA backend lets one kernel do the work of several graph nodes and write the quantized input of the next matrix multiplication directly, so the separate quantize pass is skipped. This option covers only the fusions whose output is bit-identical to the unfused path; a fusion that changes the numbers gets its own option. Auto runs the exact fusions that are marked for it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer; they were measured on DGX Spark (GB10) and Jetson Thor. These are the shared-expert tail of mixture-of-experts models (sigmoid gate, multiply and add in one kernel), which was 0.2% to 0.8% faster on prompts of 4K and 16K tokens in every round on GB10 and Thor, and two fusions for models with 1-bit and ternary weights (the Bonsai models): the Hadamard rotation of Bonsai 2 and the SwiGLU of the models without a rotation. Prompts of 512 tokens ran 23% faster with Bonsai 2 27B on GB10 and 10% faster with Bonsai 2 9B on Thor. A self-test fusion (RMS norm and multiply writing the quantized input of the next matrix multiplication) runs only when the option is on. Off runs the upstream code. On Jetson Orin the output was checked with op tests; its speed was not measured. Sets `LLAMA_LOCALAI_PREFILL_FUSION` before the model loads, unless it is already set. | `localai_prefill_fusion:false` |
| `localai_ext_hc_pre` | boolean | Prompt reading of Qwen4 models whose hyper-connection mix stores its down and inject weights as two tensors (the layout of the public NVFP4 file): the norm, both matmuls, the gate and the stream mix run as one operation that the model graph builder emits, so the mix reads the stream once. The output is bit-identical to the upstream nodes. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices, DGX Spark (GB10) and Jetson Thor, prompts of 4K and 16K tokens were 19% and 5% faster and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the upstream nodes. Files that keep the down and inject weights in one tensor are not changed by this switch: they keep the fusion of the hc_norm switch. On Jetson Orin the output was checked with op tests; its speed was not measured. Sets `LLAMA_LOCALAI_EXT_HC_PRE` before the model loads, unless it is already set. | `localai_ext_hc_pre:false` |
| `localai_ext_hc_gate_mma` | boolean | Prompt reading of Qwen4 models, inside the mix operation of localai_ext_hc_pre: the integer dot products of the gate (a Q8_0 weight of 256 columns) run on the int8 tensor cores instead of dp4a instructions, and the kernel reads each group of weight rows once for up to 256 tokens. Both kernels add the same integer block sums in the same order, so the output is bit-identical. Auto runs it on Jetson Thor for prompt batches of 1024 tokens or more, where prompts of 4K and 16K tokens were read 2.7% faster; smaller batches keep the dp4a kernel. DGX Spark (GB10) keeps the dp4a kernel, which measured 1.7% to 1.9% faster there. On runs it for every batch on every NVIDIA GPU with int8 tensor cores (Ampere or newer) where the mix operation runs. Off keeps the dp4a kernel. No effect when localai_ext_hc_pre is off. | `localai_ext_hc_gate_mma:false` |
| `localai_ext_hc_gate_tile` | boolean | Prompt reading of Qwen4 models, inside the mix operation of localai_ext_hc_pre: the gate product and the stream mix run in one tensor-core kernel that keeps its weight rows in shared memory and copies the next 32 tokens (their low-rank input, the streams and their row scales) into shared memory while the tensor cores work on the current ones. It computes the same int32 block sums and the same float expressions in the same order as the kernel of localai_ext_hc_gate_mma, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer (measured on Jetson Thor and NVIDIA GB10) for prompt batches of 256 tokens or more, where it takes the place of the kernel that localai_ext_hc_gate_mma chooses. On Qwen4-35B-A3B prompts of 512, 4K and 16K tokens were read 3.1%, 1.1% and 1.1% faster on Jetson Thor and 1.2%, 2.3% and 2.4% faster on GB10. The other GPUs keep the kernel that localai_ext_hc_gate_mma chooses. On runs it for every batch on every NVIDIA GPU with int8 tensor cores (Ampere or newer) and enough shared memory, where the mix operation runs. Off keeps the kernel of localai_ext_hc_gate_mma. No effect when localai_ext_hc_pre is off. On Jetson Orin the output was checked with op tests; its speed was not measured. Sets `LLAMA_LOCALAI_EXT_HC_GATE_TILE` before the model loads, unless it is already set. | `localai_ext_hc_gate_tile:false` |
| `localai_ext_moe_fp4` | boolean | Prompt reading of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), for prompt batches of 256 tokens or more: one operation runs the gate, up and down products of the routed experts of a layer on the FP4 tensor cores, with a kernel that streams the weights into shared memory while the tensor cores work (adapted from NInfer, Apache-2.0), where three expert matrix multiplications ran before, each with its own sort and quantization. The activations are quantized by the same rule as before, but the sums are made in another order, so the output changes: on Qwen4-35B-A3B the mean KL divergence to the default output is 0.072 at a 4K and 0.061 at a 16K context, the same top token at 89.4% and 90.4% of positions. Against a reference with 8-bit activations it is as close as the default path: 0.05 at 4K and 0.05 at 16K for both. It keeps a second copy of the expert weights on the GPU, in the layout the kernel reads: 432 MiB per layer, 16.9 GiB for Qwen4-35B-A3B. A prompt of 4096 tokens was read in 14.3% less time and one of 16,384 tokens in 14.5% less time on DGX Spark (GB10), in every round. Off by default; On runs it on DGX Spark when that copy needs at most half of the free memory, and other GPUs keep the default path. |
| `localai_ext_moe_mxfp4` | boolean | Prompt reading of mixture-of-experts models whose routed experts are stored as MXFP4 and have no gate, with a squared ReLU (soft-capped or not), for example NemoChonk Nano, for prompt batches of 256 tokens or more: the routed experts of the batch run in the localai.moe.fp4 node on the FP4 tensor cores, in place of the upstream MUL_MAT_ID path. The node keeps a second copy of the expert weights in its own layout, about as large as the expert weights (about 50 GB for NemoChonk Nano). The weights are read exactly: each MXFP4 block becomes a power-of-two E4M3 scale and one factor per matrix. The activations are quantized to NVFP4 (blocks of 16 values), so the logits change slightly. Auto runs it on NVIDIA GPUs that share the memory of the CPU, compute capability 12.0 or newer with the FP4 tensor-core instruction (DGX Spark), when, after the load, the free memory holds the copy of all the expert layers and 12 GiB more; otherwise it stays off, with a log line and the report row off (memory). Discrete cards are outside the Automatic rule. On applies the same memory rule on every GPU that has the FP4 tensor-core instruction. Off runs the upstream path. With the copy the automatic RAM prompt cache is smaller (NemoChonk Nano on GB10: 1.4 GB in place of 5.5 GB). Measured on NemoChonk Nano on GB10 (two loads per setting): prompts of 512, 4K and 16K tokens were read 9%, 14% and 14% faster and decode speed did not change. Against an exact reference the KLD was 1.7% (4K) and 4.0% (16K) higher than the default on prose, and 4.6% lower (4K) and 0.8% higher (16K) on code. |
| `localai_ext_hc_post` | boolean | Prompt reading of Qwen4 models whose mix runs as the operation of localai_ext_hc_pre (the public NVFP4 file): the update of the residual streams after each block runs as one operation that the model graph builder emits, and its kernel handles four values per thread where the upstream kernel handles one. It computes the expression of the upstream kernel, so the output is bit-identical. Auto runs it on Jetson Thor, where prompts of 4K and 16K tokens were read 3.6% and 3.3% faster. On runs it on every NVIDIA GPU where localai_ext_hc_pre runs. Off runs the upstream nodes. | `localai_ext_hc_post:false` |
| `localai_ext_ffn_post` | boolean | Prompt reading of Qwen4 models where localai_ext_hc_post runs (the public NVFP4 file), batches of 32 tokens or more: the weighted sum of the routed experts, the gate of the shared expert and the update of the residual streams after the feed-forward block run as one operation, so the sum and the output of the block are no longer written to memory and read again. With localai_ext_moe_fp4 the expert operation makes the sum and this operation does the rest. It computes the expressions of the upstream kernels in the same order, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On Jetson Thor prompts of 4K and 16K tokens were read 0.9% and 1.0% faster, and on NVIDIA GB10 1.8% and 2.3% faster. On runs it on every NVIDIA GPU where localai_ext_hc_post runs. Off runs the upstream nodes. On Jetson Orin the output was checked with op tests; its speed was not measured. Sets `LLAMA_LOCALAI_EXT_FFN_POST` before the model loads, unless it is already set. | `localai_ext_ffn_post:false` |
| `localai_int8_dense_wide` | boolean | Prompt batches of 128 tokens or more: the attention input projections (attn_qkv, attn_gate, attn_k, attn_v and the indexer projections) and the shared expert from layer 8 on run as the int8 matrix multiplication of localai_int8_dense, where the quantized one ran before. A model whose file keeps attn_qkv and attn_gate as separate tensors, such as the public NVFP4 file of Qwen4-35B-A3B, gains the most. This changes the numerical output: on Qwen4-35B-A3B the mean KL divergence to the default output is 0.039 at a 4K and 0.053 at a 16K context, the same top token at 93.4% and 93.4% of positions, which is as much as a change of the batch size alone gives on the same text (0.040 and 0.053). A prompt of 4096 tokens was read 4.5% faster and one of 16,384 tokens 4.0% faster on DGX Spark (GB10). Auto runs it on Jetson Thor and DGX Spark (GB10), both with unified memory, where it was measured. Every other GPU, the RTX 5090 included, keeps the quantized matrix multiplication unless it is on, because none was measured. On runs it on every NVIDIA GPU from Ampere on. Off keeps the quantized matrix multiplication. Needs localai_int8_dense to be on or Auto for the GPU. Sets `LLAMA_LOCALAI_INT8_DENSE_WIDE` before the model loads, unless it is already set. | `localai_int8_dense_wide:false` |
| `localai_int8_dense_band` | boolean | Prompt batches wider than the default where the int8 matrix multiplication of localai_int8_dense runs: the tokens are taken in bands whose int8 image fits in a third of the L2 cache of the GPU, read from the device, so that each weight tile reads the activation from L2 and not from memory. Wider prompt batches (for example -ub 8192) no longer lose speed: on DGX Spark (GB10, Qwen4-35B-A3B, public NVFP4 file, one slot) a 16K-token prompt read with -ub 8192 took 3344.5 ms instead of 3559.5 ms (6.0% faster) and with -ub 16384 3507.7 ms instead of 4045.5 ms (13.3% faster). At the default batch of 2048 tokens the image fits in L2 and nothing changes. Every tile is computed with the same sums, so the output is bit-identical. Auto runs it on every NVIDIA GPU where the int8 path runs; Off keeps the upstream order of the tiles. Sets `LLAMA_LOCALAI_INT8_DENSE_BAND` before the model loads, unless it is already set. | `localai_int8_dense_band:false` |
| `localai_ext_rows16` | boolean | Prompt reading of Qwen4 models (the public NVFP4 file, where localai_ext_hc_pre and localai_ext_hc_post run) and of NemoChonk models, batches of 32 tokens or more: the residual streams between the layers are stored in half precision (16 bits) and no longer in 32 bits, so the operations that read and write them move half the bytes. Each value is rounded to the nearest half-precision number. This changes the numerical output: the mean KL divergence to the output with 32-bit streams is 0.020 at a 4K and 0.017 at a 16K context on Qwen4-35B-A3B, the same top token at 94.0% and 94.8% of positions, and 0.0022 and 0.0020, 98.0% and 98.1% on NemoChonk Nano. On Jetson Thor prompts of 4K and 16K tokens were read 2.8% and 2.9% faster on Qwen4 and 4.4% and 4.4% faster on NemoChonk Nano. On NVIDIA GB10 the same figures are 0.071 and 0.060, 89.2% and 90.5% on Qwen4-35B-A3B and 0.036 and 0.032, 92.4% and 93.3% on NemoChonk Nano, and prompts of 4K and 16K tokens were read 6.3% and 6.4% faster on Qwen4 and 9.0% and 9.3% faster on NemoChonk Nano. Auto and On run it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; on the measured devices, Jetson Thor and NVIDIA GB10, this change is at the level of the output changes already accepted. Other GPUs keep the 32-bit streams. Off keeps the 32-bit streams and the exact output. Sets `LLAMA_LOCALAI_EXT_ROWS16` before the model loads, unless it is already set. | `localai_ext_rows16:false` |
| `localai_nvfp4_mmvq_geom` | boolean | Reply speed of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), one token at a time: one warp reads one row of an expert matrix, where the upstream kernel lets two or four warps share a block of rows, so the weight reads come closer to the memory bandwidth. The sum of every row is added in the same order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on DGX Spark (GB10) and Jetson Thor, where decode with one stream was 3% to 4% faster on GB10 and 19% faster on Thor without a draft model, in every round, and 3% to 5% (GB10) and 2% to 8% (Thor) faster with MTP drafting. Rows longer than 2048 columns keep the upstream kernel. On runs it on every NVIDIA GPU. Off runs the upstream kernel. The RTX 5090 keeps the upstream kernel unless the option is on. |
| `localai_ext_moe_few` | boolean | Reply speed of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), for steps of 1 to 8 tokens (one token of a reply, or the check of up to 7 drafted tokens): the routed experts of a layer run as one operation of three kernels where the upstream graph runs five, and the weights of an expert are read and decoded once for all the tokens of the step that use it. Each value keeps the sums of the upstream kernels in their order, so the output is bit-identical (same logits and same greedy text on Jetson Thor and DGX Spark). Auto runs it on Jetson Thor, where a step was 7% faster with 1 token, 2% with 2, 5% with 4 and 15% with 8 tokens. Steps of 9 tokens or more keep the upstream kernels. On runs it on every NVIDIA GPU. Off runs the upstream kernels. DGX Spark and the RTX 5090 keep the upstream kernels unless the option is on. |
| `localai_ext_hc_few` | boolean | Reply speed of Qwen4 models whose hyper-connection mix stores its down and inject weights as two tensors (the layout of the public NVFP4 file), for steps of 1 to 16 tokens (one token of a reply, or the check of up to 15 drafted tokens): the norm, the down and inject matmuls, the gate and the stream mix run as one operation of four to six kernels where the upstream graph runs eleven, the normalised stream is quantised once for both matmuls, and up to 8 tokens the gate and the mix run in one kernel. Each value keeps the sums of the upstream kernels in their order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices a step was 3% faster with 1 token, 4% with 2, 3% with 4 and 2% with 8 tokens on DGX Spark, and 2% to 11% faster on Thor; steps of 9 to 16 tokens were as fast as before. On runs it on every NVIDIA GPU. Off runs the upstream kernels. Discrete GPUs, the RTX 5090 included, keep the upstream kernels unless the option is on. On Jetson Orin the output was checked with op tests; its speed was not measured. Sets `LLAMA_LOCALAI_EXT_HC_FEW` before the model loads, unless it is already set. | `localai_ext_hc_few:false` |
| `localai_ext_gdn` | boolean | Prompt speed of Qwen4 models in their linear attention layers, for batches of 512 to 16,384 tokens and up to 4 sequences: the convolution of the q, k and v channels, the SiLU, the norm of q and k and the preparation of the chunks of the delta rule run as one kernel, and the recurrence reads the values as BF16, the precision it already used, instead of F32. Each value keeps the expression and the order of the kernels it replaces, so the output is bit-identical (same logits and same greedy text on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, while the prefill convolution and the NInfer delta rule are on: on Jetson Thor the chain takes 343 ms instead of 482 ms of a 16K prompt at a microbatch of 4,096, and a prompt of 4K or 16K tokens is 1.8% faster. On runs it on every NVIDIA GPU from Hopper on. Off runs the separate kernels. Discrete GPUs keep the separate kernels unless the option is on, because none was measured. Sets `LLAMA_LOCALAI_EXT_GDN` before the model loads, unless it is already set. | `localai_ext_gdn:false` |
| `localai_ext_gdn_replay` | boolean | Prompt speed of Qwen4 models with a drafter loaded (MTP, a draft model or n-gram drafting). A context that can take back drafted tokens keeps the inputs of short batches so that it can replay them, and localai_ext_gdn did not run in such a context, so every prompt took the separate kernels. Now a prompt batch that replays no kept token, and is too long to be kept itself, runs localai.gdn as it does without a drafter: the window of the convolution is read from the history of the context and its new columns are written back there. The values are the same, so the output does not change. It acts only where localai_ext_gdn runs. Off runs the separate kernels in such a context, as before. |
| `localai_ext_gdp` | boolean | Prompt speed of NemoChonk models (Mistral 5 Nano) in their GDP layers (24 heads, three steps per token, 64 value columns), for batches of 512 to 16,384 tokens and up to 4 sequences: the convolution of the q, k and v projections with its window, the SiLU, the norm of q and k, the padding of q, of the gate and of the values to the square state, and the preparation of the chunks of the delta rule run as one kernel; the recurrence reads the 64 live value columns as BF16, the precision it already used, and writes only the live columns of the last step. Each value keeps the expression and the order of the kernels it replaces, so the output is bit-identical (the op test on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, while the in-place convolution, the NInfer delta rule and its head layouts are on: on Jetson Thor the chain of one layer takes 6.9 ms instead of 15.9 ms at a microbatch of 4,096, and a prompt of 4K tokens is 6.9% faster, one of 16K tokens 6.2% faster; on DGX Spark (GB10) a prompt of 4K tokens is 13.1% faster, one of 16K tokens 12.9% faster. On runs it on every NVIDIA GPU from Hopper on. Off runs the separate kernels. |
| `localai_gdn_qkv_bf16` | boolean | Prompt reading of Qwen4 models (qwen4exp) where localai_ext_gdn runs: the int8 matrix multiplication of localai_int8_dense_wide writes the q, k and v rows of each gated delta net layer as BF16 (16 bits) instead of F32, and the chain of localai_ext_gdn reads them, so these rows move half the bytes. Each value is rounded to the nearest BF16 number before the convolution. This changes the numerical output. Only layers whose qkv projection takes the int8 path use it (from block 8 on); the other layers keep F32 rows. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU, where it was measured. Discrete GPUs keep the F32 rows unless it is on, because none was measured. On runs it wherever localai_ext_gdn and the int8 path run. Off keeps the F32 rows. | `localai_gdn_qkv_bf16:true` |
| `localai_gdn_z_bf16` | boolean | Prompt reading of Qwen4 models (qwen4exp) where localai_gdn_close_split runs the closing norm of a gated delta net layer into the int8 matrix multiplication of localai_int8_dense: the int8 matrix multiplication of the gate z writes it as BF16 (16 bits) instead of F32, and the closing norm reads those values, so the gate moves half the bytes. Each gate value is rounded to the nearest BF16 number before the sigmoid. This changes the numerical output. Only gates whose closing norm and matrix multiplications take the int8 path use it; the other layers keep F32 gates. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU, where it was measured. Discrete GPUs keep the F32 gates unless it is on, because none was measured. On runs it wherever localai_gdn_close_split and the int8 path run. Off keeps the F32 gates. | `localai_gdn_z_bf16:true` |
| `localai_int8_dense_tma` | boolean | Prompt reading on NVIDIA GPUs of compute capability 9.0 or newer: the int8 matrix multiplication of localai_int8_dense and localai_int8_dense_wide loads its tiles with the Tensor Memory Accelerator (TMA) instead of 16-byte copies from each thread. One producer warp asks for a whole tile of 128 tokens and 128 or 256 weight rows into a ring of stages, 8 consumer warps run the int8 sums, and one block per SM walks the output tiles, so each byte copied feeds more sums. The int32 sums and the output expression are those of the kernel it replaces, so the output is bit-identical: an F32 result has the same bits and a BF16 result is the same round to nearest. It runs where the int8 path runs, when K and N are multiples of 128; the other matrix multiplications keep the old kernel. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (Jetson Thor, DGX Spark), where it was measured: on Jetson Thor a prompt of 4K tokens is 2.4% faster and one of 16K tokens 2.1% faster. Discrete GPUs, the RTX 5090 included, keep the cp.async kernel unless it is on, because none was measured. On runs it on every NVIDIA GPU of compute capability 9.0 or newer. Off keeps the cp.async kernel. | `localai_int8_dense_tma:true` |
| `localai_int8_dense_early` | boolean | Prompt reading on NVIDIA GPUs where localai_int8_dense or localai_int8_dense_wide runs: the int8 matrix multiplication also takes the dense projections of the first 8 blocks, which otherwise stay on MMQ. On Qwen4-35B-A3B this makes the first token of a 4K and of a 16K prompt about 3% sooner on GB10 and on Jetson Thor. This changes the numerical output: see the quality note. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU at compute capability 12.0 or newer (GB10), where it was measured. Jetson Thor keeps it off, because MTP speculative decoding was slower there with it. Discrete GPUs keep the first 8 blocks on MMQ unless it is on, because none was measured. | `localai_int8_dense_early:true` |
| `localai_top_k_chunk` | boolean | Prompt reading of models with a sparse-attention indexer that keeps the top 2,048 keys per token (NemoChonk Nano, DeepSeek V4.1): the radix Top-K of the indexer scores runs on groups of rows whose scores fit in two thirds of the L2 cache, at most 512 rows, so its four passes and the gather read the scores from the L2 instead of memory. Tables of fewer than 4,096 columns keep the upstream groups. Each row keeps the same selection and tie rule, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 12.0 or newer (DGX Spark, GB10): with the prompt chunk of 4,096 tokens, a NemoChonk prompt of 16K tokens is 1.4% faster there. Jetson Thor keeps the upstream groups, because the grouped op was slower there at most shapes. Discrete GPUs keep the upstream groups unless it is on, because none was measured. On runs it on every GPU. Off keeps the upstream groups. |
| `localai_ext_hc_link` | boolean | Prompt speed of Qwen4 models where localai_ext_hc_pre runs, for batches of 32 tokens or more: the step that writes the hyper-connection streams after a block (localai_ext_hc_post or localai_ext_ffn_post) also computes the norm and the 8-bit copy of the streams that the next mix reads, so the next mix does not read the streams again. The output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer: on Jetson Thor a prompt of 4K tokens is 2.6% faster and one of 16K tokens 1.8% faster. On runs it on every NVIDIA GPU. Off keeps the norm in the next mix. Discrete GPUs keep it off unless the option is on, because none was measured. Sets `LLAMA_LOCALAI_EXT_HC_LINK` before the model loads, unless it is already set. | `localai_ext_hc_link:false` |
| `localai_q1_mmvq` | boolean | Reply speed of models whose weights are stored as Q1_0, one bit per weight (the 1-bit Bonsai models), with up to 8 tokens in one step: the matrix-vector products run on the kernel of the packed ternary type PTQ1_0, which reads each block of activations once for several rows. The integer sums are the same, but the partial sums of a row are added in another order, so the last bits of the output differ. Auto runs it on NVIDIA GPUs with unified memory (Jetson, DGX Spark). On runs it on every NVIDIA GPU from Turing on. Off runs the upstream kernel. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured. |
| `localai_ext_hc_few_pair` | boolean | Reply speed of Qwen4 models with localai_ext_hc_few, for steps of 3 tokens or more (the check of drafted tokens, or several replies in one step): the down and inject matmuls of the hyper-connection mix run as one launch on the same quantised input, where they ran as two, so the small inject matmul runs on SMs the down matmul leaves idle. Each row keeps the sums of its own matmul kernel, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). On DGX Spark a step of 4, 8 and 16 tokens was 1.6%, 1.7% and 1.5% faster, in every prompt. On Jetson Thor, with localai_ext_hc_few_tr on, a step of 4 tokens was 2.3% to 2.8% faster and a step of 16 tokens 0.9% to 1.3% faster, and steps of 4 and 8 replies were 1.6% to 2.4% and 1.1% faster, in every prompt and every run. Steps of 1 and 2 tokens do not change. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU. Off keeps two launches. Discrete GPUs keep two launches unless the option is on, because none was measured. |
| `localai_ext_qsa_pick` | boolean | Prompt speed of Qwen4 models (the sparse attention over blocks of the cache): for each group of 8 prompt tokens one kernel finds the 512 best blocks of every token, lists them in block order and marks the tokens that see each block, where the upstream graph runs a top-k of six kernels over the whole score matrix and two list kernels. The selected blocks are the same, ties included, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 1.7% less time on DGX Spark and 0.8% less on Jetson Thor (microbatch 4,096). On runs it on every NVIDIA GPU. Off runs the upstream kernels. Discrete GPUs keep the upstream kernels unless the option is on, because none was measured. |
| `localai_ext_qsa_score` | boolean | Prompt speed of Qwen4 models: the scores of the blocks of the cache for a prompt batch (the lightning indexer, 4 heads) run on a kernel that computes 128 blocks against 32 tokens per CUDA block and skips the tiles that the causal mask hides, where the upstream kernel computes 64 blocks against 8 tokens and every tile. Each score keeps the float operations of the upstream kernel in their order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 1.0% less time on DGX Spark and 0.5% less on Jetson Thor than with localai_ext_qsa_pick alone (microbatch 4,096). On runs it on every NVIDIA GPU. Off runs the upstream kernel. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured. |
| `localai_ext_qsa_kv_max` | boolean | Prompt speed of Qwen4 models with localai_ext_qsa_pick: the attention over the selected blocks takes the end of each list from the selection, where it scanned the whole mask, most of which is padding, to find it, and the mask past that end is filled without reading the selection. The mask has the same values and the attention reads the same blocks, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 0.4% less time at a microbatch of 4,096 and 1.0% less at 8,192 on DGX Spark, and 0.2% less on Jetson Thor, than with localai_ext_qsa_pick and localai_ext_qsa_score. On runs it on every NVIDIA GPU that runs localai_ext_qsa_pick. Off scans the whole mask. Discrete GPUs scan the whole mask unless the option is on, because none was measured. |
| `localai_ext_q8_few` | boolean | Reply speed for steps of 1 to 16 tokens (one token of a reply, or the check of up to 15 drafted tokens): the matrix-vector and few-row matrix kernels quantise their input to 8 bits before each matmul, so an input that several matmuls read (the layer input of Qwen4 feeds up to eight projections) was quantised once per matmul. Now the first matmul keeps its quantised copy and the next matmuls of the same step read it. They read the bits that their own quantiser would write, so the output is bit-identical (same logits and same greedy text). On Jetson Thor, with localai_ext_hc_few_tr on, a step of 1 to 8 tokens was up to 0.8% faster and no step was slower in two rounds. Automatic runs it on NVIDIA GPUs that share memory with the CPU (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU. Off quantises the input for each matmul. Discrete GPUs keep the upstream path unless the option is on, because none was measured. |
| `localai_ext_hc_few_tr` | boolean | Reply speed of Qwen4 models with localai_ext_hc_few, for steps of 1 to 8 tokens: the gate kernel of the hyper-connection mix adds 4 dot products per token over the 32 lanes of a warp, and it added them one after the other with 5 shuffles each (80 shuffles for 4 tokens). Now it adds them together, each lane passing half of its values on at each step (16 shuffles for 4 tokens). Each sum is still made of the same additions in the same order, so the output is bit-identical (same logits and same greedy text). On Jetson Thor a step of 8 tokens was 4.4% to 4.9% faster and a step of 4 tokens 1.7% to 3.6% faster. With localai_ext_q8_few, 8 served streams on DGX Spark went from 182.4 to 185.4 tok/s in all (1.7% faster) and one stream from 61.8 to 62.0 tok/s. Automatic runs it on NVIDIA GPUs that share memory with the CPU (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU that runs localai_ext_hc_few. Off adds the sums one after the other. Discrete GPUs keep the older kernel unless the option is on, because none was measured. |
| `localai_ext_moe_down` | boolean | Prompt speed of mixture-of-experts models whose experts have no gate and a squared ReLU, soft-capped or not (NemoChonk Nano): the activation of the experts ran as its own pass over the hidden rows, and the down product then read them again to quantise them. Now the quantiser of the down product applies the activation as it reads the up product, so the hidden rows are read once and never written. The product is the upstream code with the same tiles, and the activation and the quantiser keep the float operations of the upstream kernels, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 7.0% less time on DGX Spark at a microbatch of 2,048 and 7.7% less at 4,096, and 4.0% less on Jetson Thor at 2,048. On runs it on every NVIDIA GPU. Off runs the activation as its own kernel. Discrete GPUs keep the upstream path unless the option is on, because none was measured. |
| `localai_ext_moe_half` | boolean | Reply speed of mixture-of-experts models for steps of 2 to 8 tokens (the check of drafted tokens, or a few replies at once): the expert matrix-vector kernel gives each row a warp of 32 lanes, and for a matrix with short rows (the down projection of the Qwen4 experts, 512 values a row) half of the lanes only added zeros. Now each half of a warp takes its own rows, 4 rows a block. Each result is the sum of the same products in the same order, so the output is bit-identical (same logits and same greedy text). On DGX Spark (SM clock 2,190 MHz), in two rounds, a step of 2 tokens was 1.0% to 1.6% faster, 4 tokens 1.8% to 2.2% faster, 8 tokens 4.1% to 4.6% faster, and 2 sequences of 4 tokens 2.1% to 2.5% faster; a step of 1 token or of more than 8 tokens runs other kernels and is unchanged. On Jetson Thor with localai_ext_moe_few off (the expert path of DGX Spark), a step of 2 tokens was 6.2% faster, 4 tokens 8.6% faster and 8 tokens 13% faster in two rounds, and 4 replies of one token each 9% faster. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; where localai_ext_moe_few takes the experts (Jetson Thor) it has nothing to do. On runs it on every NVIDIA GPU. Off gives each row a whole warp. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured. |
| `localai_ext_moe_tiles` | boolean | Reply speed of mixture-of-experts models with NVFP4 experts for steps of 9 to 32 tokens (the check of drafted tokens for several replies at once): the expert matmul started one block for each possible tile of each token and expert pair, and with few tokens most of these blocks found no expert and stopped. Now a fixed number of blocks stays on the GPU for the whole product and takes only the tiles of the experts in use; a block copies the weights of a tile without waiting for each load, and asks the cache for the weights it reads next. Each tile runs the same operations on the same values in the same order, so the output is bit-identical (same logits on DGX Spark and on an RTX 5090). On DGX Spark (SM clock 2,197 MHz), a step of 12 to 32 tokens was 4.6% to 8.3% faster in two rounds; with drafted tokens, in three rounds, 4 streams were 3.5% to 8.8% faster and 8 streams 4.1% to 7.5% faster, and one stream, which runs other kernels, was unchanged. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 12.0 or newer (measured on DGX Spark). On runs it on every NVIDIA GPU. Off keeps the upstream launch. Discrete GPUs keep the upstream launch unless the option is on: on an RTX 5090 it measured 0.5% to 2.4% slower. The first GB10 numbers were measured with the kernel parameters set at run time, before the final version with fixed constants. The landed code (`d43e23cac8`) was then checked on a GB10 with one job: 30 of 30 logit hashes equal with the switch on and off, and drafted decode 3.2% to 12.9% faster at 4 streams and 3.3% to 9.8% faster at 8 streams in every round. One stream was within noise (the docs prompt read 5.1% and 1.7% slower in two of three rounds and equal in the third). The final code also ran on an RTX 5090 (equal hashes, op tests pass). |
| `localai_ext_head_screen` | boolean | Reply speed of greedy replies on models whose output head is stored as Q8_0 (Qwen4), for steps of 1 to 3 tokens whose logits only feed the token pick of the GPU (no sampler reads them, no drafter loaded): the head reads a 5-bit copy of its weights made from the Q8_0 values at load, keeps only the rows that can hold the largest value, and computes those rows exactly; the other rows are minus infinity. The picked token does not change. The copy takes 350 MB of GPU memory for the head of Qwen4-35B-A3B. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on Jetson Thor). On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the full head. The full head also runs when memory is short and in every step that needs the logits. |
| `localai_ext_head_screen_rows` | boolean | The output head screen also for steps of 2 to 8 rows: several greedy requests decoding together and the verify rows of speculative decoding (MTP). A tensor-core screen bounds every logit and only the rows that can be the largest are computed in full, with the sums of the upstream kernel, so the greedy tokens are the same (bit-identical). Greedy requests then keep the device greedy pick instead of backend sampling. At load each step width is timed on the GPU: a width whose screen is not clearly faster than the full head keeps the full head. Needs localai_ext_head_screen. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (the same rule as localai_ext_head_screen). On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the full head for these steps. Discrete cards keep the upstream path unless the option is on. |
| `localai_ext_head_sketch` | boolean | Reply speed of greedy replies at steps of 1 token with the output head screen (localai_ext_head_screen): the screen reads a 2-bit sketch of the head in place of its 5-bit copy (each row rotated by a fixed random rotation, two bits per value: 129 MB for the head of Qwen4-35B-A3B, 203 MB for NemoChonk Nano), and only the rows that can hold the largest value are computed exactly. The bound of the sketch is a probabilistic bound, not a proof: it holds except with a probability of about 2^-45 per token, so in very rare steps the picked token can differ from the full head. On Jetson Thor the screen of one token took 0.65 ms in place of 1.55 ms for Qwen4-35B-A3B and 0.98 ms in place of 2.33 ms for NemoChonk Nano. Off by default. The Maximum level of the replies row turns it on for NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Needs localai_ext_head_screen. On an AMD GPU with 32-lane waves that shares memory with the CPU (Strix Halo) there is no 5-bit copy: the sketch takes the place of the mat-vec of the full head for a reply that runs alone, and localai_ext_head_screen only has to stay not off. On Strix Halo the head of one token took 0.87 ms in place of 2.32 ms for Qwen4-35B-A3B and 1.42 ms in place of 3.68 ms for NemoChonk Nano. The Maximum level of the replies row turns it on there too. The idea is from the head sketch of gufo (MIT); no code of it is used. | `localai_ext_head_sketch:true` |
| `localai_verify_ids` | boolean | Reply speed of greedy replies with speculative decoding (a drafter such as MTP, or n-gram drafting) on models with a vocabulary of 248,320 tokens (Qwen4). A verify step decodes the last token and the draft tokens of each reply (3 rows for a draft of 2), and the host then looks for the largest of the 248,320 logits of each row, one row after the other, while the GPU waits. With this switch on, the GPU picks the token of each row (up to 64 rows per step) and only the token numbers go back to the host. A row whose largest logit is tied, not a number or infinite goes back to the host sampler, so the accepted tokens are the same: the output is bit-identical. A reply with a grammar, token probabilities, a temperature, a penalty or a logit bias keeps the host pick, and so does a step that holds such a reply. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file, MTP, two boots per arm) 8 replies at once decoded 5.5% and 5.7% faster on two kinds of prompts (28.8 and 26.3 tok/s per reply, from 27.3 and 24.8), faster in every group; one reply decoded 1.5% faster on one kind and within the spread between boots on the other. On GB10 (same file and setup) 8 replies at once decoded 3.7% and 2.3% faster (41.7 and 37.8 tok/s per reply, from 40.2 and 37.0), faster in every group, and one reply decoded 1.5% and 1.4% faster. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (Jetson Thor, GB10). Discrete GPUs keep the host pick unless it is on, because none was measured. On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the host pick. Sets `LLAMA_LOCALAI_VERIFY_IDS` before the model loads, unless it is already set. | `localai_verify_ids:false` |
| `localai_verify_ids_taps` | boolean | Reply speed of greedy replies with a block drafter of the DFlash family (DFlash, DFlash2, DSpark) on models with a vocabulary of 248,320 tokens (Qwen4). Such a drafter reads the inputs of some target layers, and the token pick on the GPU of localai_verify_ids skipped those verify steps: the logits of every row went to the host (7.9 MB for 8 rows) and the host looked for the largest logit of each row while the GPU waited. With this switch the GPU picks the token of each verify row in those steps too. The output does not change: a row with a tie, a NaN or an infinity goes to the host sampler, as before. It needs localai_verify_ids on. Automatic: on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (Jetson Thor, GB10), off elsewhere; true turns it on wherever localai_verify_ids is on, false keeps the host pick in those steps. Sets `LLAMA_LOCALAI_VERIFY_IDS_TAPS` before the model loads, unless it is already set. | `localai_verify_ids_taps:false` |
| `localai_softcap_relu_sqr` | boolean | Prompt processing of Nemotron and NemoChonk models, whose expert layers use a clamped squared ReLU: the five graph nodes (scale, tanh, scale, relu, square) run as one kernel, so the activation is read and written once instead of twice. The same float operations run in the same order, so the output is bit-identical (the same greedy text and the same logits on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices, DGX Spark (GB10) and Jetson Thor, prompts of 512, 4,096 and 16,384 tokens of NemoChonk Nano 95B-A7B were 5.4% to 6.3% faster on GB10 and 2.5% to 3.4% faster on Thor, in every round, and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the two older fusions. On Jetson Orin the output was checked with op tests; its speed was not measured. Sets `LLAMA_LOCALAI_SOFTCAP_RELU_SQR` before the model loads, unless it is already set. | `localai_softcap_relu_sqr:false` |
| `localai_mxfp4_gb10` | boolean | Experimental MXFP4 decoding for NemoChonk Nano 95B-A7B on NVIDIA DGX Spark (GB10). Add `localai_mxfp4_gb10:true` to `options` and reload the model. Only unfused single-token projections with 10 of 512 experts and dimensions 768 → 4096 or 4096 → 768 qualify. The summation order can change the generated text. Off by default. If `LLAMA_LOCALAI_MXFP4_GB10` is set, it overrides the model option. Set it to 0 and restart the backend to disable it. | `localai_mxfp4_gb10:true` |
| `localai_result_batch` | boolean | Switch of LocalAI's llama.cpp patch 0250 (every backend). The tokens that one decode step makes for the running requests reach the response streams together: one lock and one wake-up per step, where upstream takes the lock and wakes every waiting stream once for each request. The tokens and their order are the same. Off sends each token at once, as upstream does. Default: on. | `localai_result_batch:false` |
| `localai_yield_park` | boolean | A decode step runs while a helper thread answers metrics and slot queries. When the step ends and the helper holds no task, the server starts the next step without waking the helper and waiting for its answer. The queries are answered as before and the output is the same. On by default when every GPU of the load shares its memory with the CPU. It was measured on DGX Spark and Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere, which keeps the upstream hand-over. Sets `LLAMA_LOCALAI_YIELD_PARK` before the model loads, unless it is already set. | `localai_yield_park:false` |
| `localai_kpool_reuse` | boolean | Switch of LocalAI's llama.cpp patch 0253 (every backend). Models with a pooled indexer (Qwen4): each decode step built its list of the pools to compute again in new vectors with one entry for every cell of the context, and cleared them. The server now keeps these vectors from one step to the next. The pools that a step computes are the same, so the output is the same. Off allocates and clears the vectors in every step, as before. Default: on. | `localai_kpool_reuse:false` |
| `localai_kv_pad` | boolean | Switch of LocalAI's llama.cpp patch 0310 (every backend). With several parallel requests, the window that each step attends over is rounded up to a multiple of 256 cells, and the pool list of a Qwen4 indexer to 64 pools. Eight requests cross one of these roundings every 32 steps, and the server then builds the step again and runs it once without its captured graph: a step of +40 ms on a 55 ms step. The roundings now grow with the number of parallel requests (up to 2048 cells), so this happens about every 128 steps. The padded cells are masked, so the output is the same. One request keeps the upstream rounding. On by default on a GPU that shares its memory with the CPU (DGX Spark, Jetson Thor), where it was measured; every other load keeps the upstream rounding until it is measured there. Off uses the upstream rounding. Default: on. | `localai_kv_pad:false` |
| `localai_mtp_prompt_lite` | boolean | Switch of LocalAI's llama.cpp patch 0350 (every backend). Models with a multi-token prediction (MTP) drafter: while the model reads a prompt, and after each check of drafted tokens, the drafter runs its block over the same tokens only to fill its own key, value and indexer cache, which its next drafts read. It ran the whole block, with the attention, the feed-forward network and its experts, and nothing read the result. Now it computes only what the cache needs, and it prepares this step while the model still reads the prompt. The cache holds the same values, so the drafts and the output are the same. Automatic turns it on when every GPU of the load is an NVIDIA GPU that shares its memory with the CPU, compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor), or an AMD GPU that shares its memory with the CPU (a Strix Halo: the first token 1% to 2% sooner, the same decode speed, 2 rounds). On a GPU with its own memory the block costs little and a short prompt was a little slower, so Automatic keeps it off there. Off runs the whole block, as before. |
| `localai_fast_logprobs` | boolean | Replies that return log-probabilities (logprobs, top_logprobs): for every token the server built a candidate list of the whole vocabulary, took the exponential of every logit and divided every entry, about 3.8 ms per request and step on the CPU of a Jetson Thor with a 248,000-token vocabulary while the GPU waited. Now it selects the requested top tokens in one scan of the row and adds the exponentials with a vector exponential. On a Jetson Thor with Qwen4-35B-A3B, greedy replies with log-probabilities were 18% faster with one request and 48% faster with eight at once. The tokens and their order are the same; the probabilities differ in the last digits (about 2e-3 of their value at most with Qwen4) because the sum is taken in another order. In the measured replies they were lower than the exact path's by up to about 0.002. A request without log-probabilities does not change. Without the switch the server uses the exact path, which computes the same values as upstream with less work. On by default when every GPU of the load shares its memory with the CPU, where it was measured; a GPU with its own memory and a CPU load keep the exact path until they are measured. Off uses the exact path. Sets `LLAMA_LOCALAI_FAST_LOGPROBS` before the model loads, unless it is already set. | `localai_fast_logprobs:false` |
| `localai_mtp_prompt_tail` | boolean | Switch of LocalAI's llama.cpp patch 0359 (every backend; off by default). Models with a multi-token prediction (MTP) drafter. While the model reads a long prompt, the drafter reads only the last 4096 tokens of it instead of every token, so a long prompt starts the reply sooner. The model still reads every token and checks every drafted token, so the text is the same as without this switch, apart from small numeric differences between batched and single-row steps, which can change a few tokens where two tokens are almost equally likely. It is exactly the same only with localai_exact_verify on, which makes decoding slower. Only the drafts can change: after a long prompt, drafted decoding can accept fewer tokens. A prompt with images is read whole. Off makes the drafter read every token, as before. |
| `localai_state_arena` | boolean | Prompt speed on NVIDIA GPUs: the state copies of a prompt (the context checkpoints inside a long prompt, the save of a finished prompt to the RAM prompt cache and the restore of a cached prompt) use one block of host memory that is registered with the GPU once, at load, instead of registering the buffer of every copy again while the GPU waits. On a Jetson Thor with Qwen4-35B-A3B and 8 slots, the wait of a request that comes right after a finished 16K-token prompt went from 58 ms to 20 ms (the save of that prompt from 58 ms to 11 ms), and each checkpoint takes about 6 ms less. On that Thor, requests that find the server idle do not change. On a DGX Spark (GB10) the same wait went from 159 ms to 18 ms, that 16K request answered 6% sooner, and requests of 512 and 4096 tokens answered 3% to 11% sooner. The copies move the same bytes, so the output does not change. The block is the size of the RAM prompt cache plus a quarter (at least 512 MiB), at most an eighth of the host memory and half of the memory that is free after the load, and the system cannot page it out (about 9 GB on that Thor, pinned at load in about half a second). A copy that does not fit uses the previous path. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on Jetson Thor and DGX Spark). On runs it on every NVIDIA GPU, also on a card with its own memory, where it was not measured. Off registers every copy, as upstream. |
| `localai_mtp_wide` | boolean | Switch of LocalAI's llama.cpp patch 0311 (every backend with native MTP). Models with a multi-token prediction (MTP) head in Automatic drafting, one request at a time: a draft has up to 16 tokens instead of 6, and text that accepts few draft tokens gets drafts of two tokens instead of a rest of the drafter. The model verifies every draft token. Qwen4-35B-A3B on Jetson Thor replied 16% to 24% faster over ten prompts in a server that had already answered them once, and 33% faster in the first pass. With this switch the draft vocabulary guard (`spec_vocab_trim:auto`) compares the shortlist and the full head on the same replies; `LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=0` turns that off. On a DGX Spark a draft limit of 16 was not faster, and a model with a separate MTP draft file (NemoChonk) was slower with wide drafts, so Automatic turns this on only on Jetson Thor for an MTP head inside the model file. A draft length the model sets wins. |
| `localai_mmq_few_dense` | boolean | Reply speed on Jetson Thor with 4 to 16 sequences or verify tokens in one step, for dense (not expert) weights stored as Q8_0 or Q6_K: the few-row matrix multiplication first prefetches the weight rows of its block into the cache in address order, which the upstream kernel does on DGX Spark (GB10) only. The sums and their order do not change, so the output is bit-identical. On Jetson Thor these matrix products ran 1% to 16% faster with 4 to 8 sequences. It runs for weights of 6 MiB or more: Q8_0 with up to 16 sequences, Q6_K with up to 8 sequences and rows of up to 4096 values; the other shapes measured slower or the same and keep the upstream code. Off runs the upstream kernel. Other GPUs, DGX Spark and the RTX 5090 included, are not changed. Sets `LLAMA_LOCALAI_MMQ_FEW_DENSE` before the model loads, unless it is already set. Default: `true`. | `localai_mmq_few_dense:false` |
| `localai_mmq_few_short` | boolean | Reply and prompt speed with several tokens in one step (decoding sequences, the verify batch of a draft, a small prompt chunk), for dense (not expert) weights stored as Q8_0 or Q6_K whose rows are shorter than 2048 values, such as the output projection of an attention block with a narrow inner width or the down projection of a shared expert: these rows run on the few-row matrix multiplication, where the mat-vec kernel (up to 8 tokens) and the batch kernel (9 to 24 tokens) ran before. Jetson Thor: from 4 tokens, where these matrix products ran 17% to 560% faster and models decoded up to 1.9% faster with 4 to 16 sequences; Automatic runs it there. DGX Spark (GB10): from 9 tokens, where these matrix products ran 39% to 135% faster but models ran the same within the noise, so it runs there only when the option is on. The kernels round differently, so the last bits of the output can differ. Off runs the upstream kernels. Other GPUs, the RTX 5090 included, are not changed. Not bit-identical: against the default kernels the largest relative difference of a matrix product was 2.9e-04 with 4 to 8 columns and 3.1e-07 with 9 to 24 columns; a greedy reply can differ. Sets `LLAMA_LOCALAI_MMQ_FEW_SHORT` before the model loads, unless it is already set. | `localai_mmq_few_short:false` |
| `localai_prompt_chunk` | boolean | Prompt reading of a model on a GPU, when the batch size is the one LocalAI picked (not one you set): the batch and the micro-batch grow from 2048 to 4096 tokens, so a prompt is read in fewer chunks and a mixture-of-experts model reads its expert weights fewer times. This changes the numerical output: the kernels sum in another order for another batch size, so the last bits differ, as for any change of the batch size. The compute buffer grows with the chunk, and the memory fit counts it. A model with a batch or micro-batch of your own, an embedding model and a model on the CPU keep their sizes. Automatic turns it on on DGX Spark (GB10) for a model with one parallel slot (parallel 1) when localai_ext_moe_fp4 is on, the experts are NVFP4 and the free memory holds the second copy of the experts that this operation keeps: it reads every expert weight once per micro-batch, and with it prompts of 4K and 16K tokens of Qwen4-35B-A3B were read 6.9% and 6.0% faster. Automatic also turns it on for a model with the batch of 2048 that LocalAI picks, on NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer, when the architecture of the model is one where it was measured (Qwen4 and NemoChonk): on DGX Spark (GB10) prompts of 4K and 16K tokens were read 6.5% and 5.1% faster on Qwen4-35B-A3B and 7.6% and 8.6% faster on NemoChonk Nano, and on Jetson Thor 11.7% and 11.3% faster on Qwen4-35B-A3B and 10.6% and 11.1% faster on NemoChonk Nano. T On sets the longer chunk on every GPU and for any number of slots, and with several slots it runs only in steps where no slot decodes while localai_prompt_chunk_slots is on. |
| `localai_prompt_chunk_slots` | boolean | Prompt chunk of a load with several parallel slots (paged serving gives 8 to a model that does not set parallel). The longer prompt chunk of localai_prompt_chunk runs only in steps where no slot decodes. While one or more slots decode, a step holds at most the batch the load had before the chunk (2048 tokens), so the gap between the tokens of the decoding slots stays as it is without the chunk. Automatic is on: the Automatic rule of localai_prompt_chunk (localai_ext_moe_fp4 on DGX Spark, NVFP4 experts, enough free memory) then also applies to loads with several slots, and an explicit chunk (localai_prompt_chunk on, or the Maximum level) is held back in steps with decoding slots. Off keeps the earlier behaviour: Automatic needs one slot, and an explicit chunk runs in every step. No effect when localai_prompt_chunk gives no longer chunk. |
| `localai_mtp_one_stream` | boolean | A model with a multi-token prediction (MTP) head inside its file, one request at a time: the drafter drafts a fixed 3 tokens at every step and does not rest, as it already does for several requests, where before it timed three drafting arms and rested between them. The model verifies every draft token. Qwen4-35B-A3B NVFP4 on a DGX Spark, one request: documents 22%, conversation 42%, structured text 11% and prose 8% faster, and the speed varies 0.5% from round to round instead of up to 25%. With 4 and 8 requests the speed is between 3% lower and 7% higher. Automatic turns it on on a GB10 and on an AMD GPU that shares memory with the CPU (a Strix Halo), for a model with its MTP head inside the file and no draft length set; discrete GPUs, Jetson Thor and block drafters keep their defaults. On a Strix Halo (AMD, shared memory) with Qwen4-35B-A3B IQ2_XS, one request, three 512-token prompts, 2 rounds: documents 92.1 tokens per second against 76.5 for the earlier Automatic mode (20% faster; stock llama.cpp MTP with 2 drafted tokens 84.9 and with 3 tokens 91.0, measured in another run), structured text 100.3 against 98.9 (1% faster; stock 87.3 and 87.5), 4 requests 8% faster in total. false goes back to the earlier behaviour (the variable is then 2). |
| `localai_mtp_vocab_paired` | boolean | The guard of the draft vocabulary of an MTP head decides between the short list of tokens (1.0 ms per drafted token) and the full head (2.7 ms). With paired probes it tries both heads on the same replies, in turns of 4 steps, so the choice no longer depends on which text came first; the full head must be 10% faster to win. The model verifies every draft token. With the one-stream drafts on a DGX Spark, one request, it is part of the gain of localai_mtp_one_stream (paired probes alone: +9% to +18% on three kinds of text). On a Strix Halo it is part of the gain of the same switch. Automatic turns it on on a GB10, on an AMD GPU that shares memory with the CPU and, with localai_mtp_wide, on Jetson Thor for a model with its MTP head inside the file, and for a model whose MTP head is a separate draft file (NemoChonk) on NVIDIA GPUs that share the memory of the CPU (compute capability 11.0 or newer). On Jetson Thor, NemoChonk with a separate MTP file, the earlier windows already held the short list for most of a run, so the change is small there (one stream, documents 4% faster, structured text level; four streams within the spread of the runs). A GPU with its own memory keeps the windows for a separate draft file. false keeps the windows that compare the heads one after the other. |
| `localai_mtp_len_tune` | boolean | A model with a multi-token prediction (MTP) head inside its file: the number of tokens the drafter proposes in a step is measured on your machine instead of fixed. The server times its steps at the current length and, now and then, at one token longer and one shorter, follows how many draft tokens the model accepts at each position, and moves to the length with the most predicted tokens per second. A single request also drafts the way several requests do, without resting the drafter, and the guard of the draft vocabulary compares its two heads on the same replies. The model verifies every draft token, so the output does not change. Qwen4-35B-A3B NVFP4 on an RTX 5090, one request, 3 rounds: decoding 18% faster than stock llama.cpp MTP with a 512-token prompt and 13% faster with a 4K prompt, where the earlier Automatic mode was 8% and 3% slower. With 4 and 8 requests it is equal to stock llama.cpp MTP or faster. Automatic turns it on when every GPU of the load is an NVIDIA card with its own memory, for a model with its MTP head inside the file and no draft length set; Jetson Thor and DGX Spark keep their fixed lengths and other GPUs keep automatic mode. false goes back to automatic mode. |
| `localai_draft_window_price` | boolean | A model with a multi-token prediction (MTP) head inside its file: the server picks the number of draft tokens of each decoding round instead of one fixed length. It times rounds of each length on your machine, follows how often the model accepts the draft token at each position, and drafts the length with the most expected tokens per second, the same length for every request of the round. The length the server drafts without this setting stays as a floor: now and then a few rounds draft it, and when they are faster the server goes back to it for a while. The model verifies every draft token. It acts from 2 requests at a time; one request keeps its length. It is off by default: on an RTX 5090 it decoded 3% to 13% slower than the measured length. true turns it on, and a draft length you set turns it off. |
| `localai_draft_accept_gate` | boolean | A model with a multi-token prediction (MTP) head inside its file drafts a fixed number of tokens per round on some devices. With this switch the drafter drafts a longer window (5 tokens) while the measured acceptance of the first two draft positions is high (about 0.84 or more, for example on structured output) and returns to the fixed length when it falls (about 0.79 or less). The model verifies every draft token, so each emitted token is the model's own choice. Off by default. A draft length that you set turns it off. The window price (`localai_draft_window_price`) replaces it when both are on. |
| `localai_dflash_one_stream` | boolean | A DFlash-family drafter (spec_type draft-dflash2 and the like), one request at a time: the drafter drafts 3 tokens at every step, 7 while the first two draft positions are accepted at about 0.84 or more (for example on structured text), and does not rest, where before automatic mode timed its drafting arms and rested the drafter between them (on structured text 40% of the steps were plain steps). The model verifies every draft token. Several requests keep their own rule. Automatic turns it on for a GPU that shares memory with the CPU (NVIDIA, compute capability 11.0 or newer) when no draft length is set; discrete cards keep the arms until they are measured. false keeps the arms. |
| `localai_draft_quant` | boolean | A drafter file with full-precision matrices (BF16 or F16, at least a quarter of its weight bytes), for example a DFlash-family drafter or an MTP draft model that you give as the draft model: the server quantizes those matrices once to Q8_0, keeps the tensors that are already quantized or F32 as they are, and loads that copy. The drafter reads its weights at every drafted round, so the smaller copy is faster: a DFlash2 drafter of Qwen4-35B-A3B goes from 754 MiB (BF16) to 401 MiB, and one request decoded 3.5% to 4.8% faster on Jetson Thor, with the same greedy reply in 24 of 24 prompts. A NemoChonk Nano MTP draft file, with BF16 attention, head and embedding and MXFP4 experts, gets Q8_0 copies of its BF16 matrices and keeps its experts. The model verifies every draft token, so each emitted token is the model's own choice. The copy is written to a folder named .localai-draft-cache next to the drafter file, with a hash of the source file and the type in its name. A second file next to it holds the hash of the copy, which the server checks at every load. It costs the disk of the copy, which is smaller than the drafter file, and some seconds at the first load. Any error loads the original file. A drafter that is mostly quantized is loaded as it is. Automatic turns it on for a GPU that shares memory with the CPU (NVIDIA, compute capability 11.0 or newer); other GPUs load the file as it is until they are measured. false loads the file as it is. |
| `localai_gpu_sample_temp` | boolean | Replies with a temperature above 0 and the usual filters (top-k, top-p, min-p): the GPU picks the token, so a step no longer copies the logits of the whole vocabulary to the CPU and samples there. On Jetson Thor that CPU work cost 0.7 ms per step for one request and 2.9 ms for four; the GPU does it in under 0.1 ms. Reply speed at temperature 1.0 was 3 percent faster with one request and 7 percent faster with four, the same as at temperature 0. A request with a penalty, a grammar, a logit bias, XTC, typical-p, Mirostat, DRY, top-n-sigma or token probabilities keeps the CPU path, as do more than 8 requests at once and a model that drafts (MTP or a draft model). The seeded token can differ from the CPU token in a few draws, because the GPU adds in another order; the distribution is the same. On by default when every GPU of the load shares its memory with the CPU. It was measured on DGX Spark and Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere. Sets `LLAMA_LOCALAI_GPU_SAMPLE_TEMP` before the model loads, unless it is already set. | `localai_gpu_sample_temp:false` |
| `localai_gpu_sample_penalty` | boolean | Replies with a repeat, frequency or presence penalty and a penalty window of 1 to 1024 tokens (several model families set a presence penalty by default): the GPU applies the penalty and picks the token, so a step no longer copies the logits of the whole vocabulary to the CPU and samples there. A request with DRY, XTC, typical-p, Mirostat, top-n-sigma, a logit bias, a grammar or token probabilities keeps the CPU path, as do a larger window, more than 8 requests at once and a model that drafts (MTP or a draft model). A presence or frequency penalty gives the same token as the CPU; with a repeat penalty the GPU multiplies by the inverse where the CPU divides, so in a rare near tie the other token can win. On by default when every GPU of the load shares its memory with the CPU. It was measured on NVIDIA GB10, Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere. Sets `LLAMA_LOCALAI_GPU_SAMPLE_PENALTY` before the model loads, unless it is already set. | `localai_gpu_sample_penalty:false` |
| `localai_prompt_lane` | boolean | Reply speed while a long prompt is read: a prompt of 4096 tokens or more, with nothing to reuse, that arrives while other requests write their replies is read in a second context on the same model, on a thread of its own, beside the decode steps of the other requests, and then moved into its slot. The replies slow down less during the read. On a GPU that shares memory with the CPU, with three replies and a 16K-token prompt (Qwen4-35B-A3B), they kept 44 percent of their speed instead of 12 percent at the default share of 0.45, and the prompt took about 3 percent longer. It costs a second context: memory for the context of one slot and its compute buffer, and a host buffer for the move (at most 1 GiB). The normal path stays for a prompt read alone, a shorter prompt, a prompt that reuses a cached prefix, a prompt with images or audio, a model with one slot, a draft model or an MTP head, LoRA adapters and the MoE cache. Context checkpoints are made at the same places as on the normal path. A prototype, off by default on every device; true turns it on. |
| `localai_exact_verify` | boolean | Exact verify: each row of a small batch (2 to 64 rows, such as the verify rows of speculative decoding) gets the same bits as the same token decoded alone, so with one reply at a time a greedy reply with a drafter (MTP, DFlash2) is the same as without one: 24 of 24 replies on Jetson Thor with Qwen4-35B-A3B. Several replies decoded at once can still differ. Off by default on every device, and Maximum does not turn it on. It costs decode speed: with MTP, one reply was 38% to 43% slower on Jetson Thor and 23% to 24% slower on NVIDIA GB10, eight replies at once 52% to 61% slower; without a drafter, 20% (Thor) and 11% (GB10) slower. |
| `localai_maximum_prompts` | boolean | The Maximum level of the Faster prompts row of the model editor. For each Maximum switch of the row (`localai_int8_dense`, `localai_int8_dense_wide`, `localai_gdn_ninfer`, `localai_gdn_heads`, `localai_ext_rows16`, `localai_prompt_chunk`, `localai_ext_moe_fp4`, `localai_gdn_qkv_bf16`, `localai_gdn_z_bf16`, `localai_int8_dense_early`) that the model and the environment leave unset, the backend turns the switch on when every GPU of the load is in the device class where the switch was measured. Today that is NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (Jetson Thor, DGX Spark). On other devices it does nothing. Default: off. | `localai_maximum_prompts:true` |
| `localai_maximum_replies` | boolean | The Maximum level of the Faster replies row: the same rule for `localai_mmvq_geom`, `localai_li_small_tile`, `localai_moe_groups` and `localai_ext_head_sketch`. Default: off. | `localai_maximum_replies:true` |
| `admission_order` | boolean | With paged serving, waiting requests go by priority class (with aging), then fewest prompt tokens not covered by a cache, then arrival, with an overtake cap; `false` keeps first come, first served. Default: `true`. | `admission_order:false` |
| `prefill_cap` | integer | With paged serving, the most prompt tokens one request reads per step while other requests read prompts too; a request alone gets the whole step. `0` turns it off. Default: `512`. | `prefill_cap:0` |
| `slot_attach` or `prefix_attach` | boolean | With paged serving, a request whose prompt starts with what another slot holds (busy or idle, at least 256 tokens) shares those KV cells instead of reading them again. Default: `true`. | `slot_attach:false` |
| `cache_idle_slots` or `idle_slots_cache` | boolean | On a new task, save the previous slot's KV state into the prompt cache (and clear the slot) so a later request with the same prefix can warm-load it. Default: `true`. Auto-disabled by the server if `kv_unified=false` or `cache_ram=0`. | `cache_idle_slots:false` |
| `n_ctx_checkpoints` or `ctx_checkpoints` | integer | Maximum number of context checkpoints per slot (used for partial-prefix recovery, e.g. SWA). Default: `32`. | `ctx_checkpoints:16` |
| `checkpoint_min_step` or `checkpoint_min_spacing` (aliases: `checkpoint_every_nt`, `checkpoint_every_n_tokens`) | integer | Minimum spacing in tokens between context checkpoints. `0` disables the minimum-spacing gate. Default: `256`. (Renamed upstream from `checkpoint_every_nt`; semantics shifted from a fixed cadence to a minimum spacing.) | `checkpoint_min_step:1024` |
| `split_mode` or `sm` | string | How to split the model across multiple GPUs: `none` (single GPU only), `layer` (default - split layers and KV across GPUs), `row` (deprecated upstream; use `tensor`), `tensor` (experimental tensor parallelism: each layer is split across all GPUs for lower token latency). `tensor` needs flash attention (`flash_attention: "on"`, or `"auto"`, which llama.cpp turns on in this mode), `fit_params:false` and a `context_size` you set yourself, and it is not implemented for every architecture. Quantized KV cache (`cache_type_k`/`cache_type_v`) works with it on the bundled llama.cpp ([#23792](https://github.com/ggml-org/llama.cpp/pull/23792)); `f16` is the safe choice. The NVIDIA CUDA backends ship NCCL for the GPU-to-GPU reductions. See the [tensor split configuration]({{%relref "/models/gpu-acceleration#llama-cpp-tensor-split" %}}). | `split_mode:tensor` |
| `backend_sampling` or `gpu_sampling` | string | Where tokens are sampled: no value (default: on a unified-memory GPU such as the GB10 or Thor, a greedy request is sampled on the GPU while few requests run, every other request on the CPU; on a discrete GPU, always on the CPU), `off` (always on the CPU), `on` (on the device that holds the output, such as the GPU) or `auto` (decided per request). `true`/`false` and `1`/`0` also work. See [Backend sampling](#backend-sampling) below. | `backend_sampling:auto` |
| `backend_sampling_min_slots` | integer | With `backend_sampling:auto`, the number of requests that must run at the same time before a request samples on the GPU. Default: `16`. | `backend_sampling_min_slots:8` |
| `backend_sampling_greedy_max_slots` | integer | With the default or `backend_sampling:auto`, the most requests that may run at the same time while a greedy request is sampled on the GPU. `0` turns this rule off. Default: `8`. | `backend_sampling_greedy_max_slots:2` |
| `grammar_engine` | string | Engine of the grammars that LocalAI builds from a JSON schema (`response_format` and tool calls): `auto` (default), `gbnf` or `llguidance`. See [Grammar engine](#grammar-engine) below. | `grammar_engine:gbnf` |
| `grammar_max_repetition` | integer | Limit of the GBNF repetition check. llama.cpp stops at 2000, which the grammar of a large tool set exceeds: the request then fails with "number of rules that are going to be repeated ... exceeds sane defaults". Default: `100000`. The `LLAMA_GRAMMAR_MAX_REPETITION` environment variable sets it for every model when the option is not set. | `grammar_max_repetition:20000` |
| `ban_scripts` | string | Unicode scripts (`han`, `hiragana`, `katakana`, `hangul`, `cyrillic`) and code point ranges (`U+0E00-U+0E7F`) that the model cannot write, in one comma-separated list. See [Banned scripts]({{%relref "/models/model-configuration#banned-scripts" %}}). | `ban_scripts:han,U+0E00-U+0E7F` |
| `logit_bias_file` | string | JSON file of token biases (`{"<token id>": bias}`, `false` bans the token) in the models directory, applied to every request. See [Bias file]({{%relref "/models/model-configuration#bias-file" %}}). | `logit_bias_file:my-model-ban.json` |

**Example configuration with options:**

```yaml
name: llama-model
backend: llama
parameters:
  model: model.gguf
options:
  - use_jinja:true
  - context_shift:true
  - cache_ram:4096
  - parallel:2
  - devices:CUDA1,CUDA2,CUDA3
  - fit_params:true
  - fit_target:1024
  - slot_prompt_similarity:0.5
```

**Note:** The `parallel` option can also be set via the `LLAMACPP_PARALLEL` environment variable, and `grpc_servers` can be set via the `LLAMACPP_GRPC_SERVERS` environment variable. Options specified in the YAML file take precedence over environment variables.

`fit_stream` can be set for the whole instance with the environment variable `LOCALAI_FIT_STREAM` (`off`, `auto` or `on`); the option of a model wins.

An explicit `parallel: 1` (or `n_parallel: 1`) in the model options takes precedence over `LLAMACPP_PARALLEL`, like any other value. The environment variable is only used when neither option is set; if it is missing or not a number, the backend uses 8 slots with [paged serving](#paged-serving) (the default) and one slot without it.

##### Backend sampling

By default llama.cpp copies the logits of every slot to the host after each decode step and samples the slots one after the other on the CPU. With backend sampling (upstream `--backend-sampling`, [ggml-org/llama.cpp#25532](https://github.com/ggml-org/llama.cpp/pull/25532)) the sampler chain runs on the device that holds the output, so the copy goes away and the slots are sampled in parallel. The gain grows with the number of slots that decode together: one stream gains little, many concurrent streams gain the most. The feature is experimental upstream. LocalAI uses it by default only for a greedy request (temperature 0, or top-k 1) with a plain sampler chain, while that request runs alone. The token is the same one the CPU picks (see the note on ties below), so the output does not change.

- With no `backend_sampling` entry, a request is sampled on the backend when it is greedy, has no logit bias (`ignore_eos` is one), no repeat, frequency or presence penalty, no DRY, XTC, typical-p, top-n-sigma, mirostat or adaptive-p sampler and no logprobs, it has no grammar and no reasoning budget, the model is offloaded to a unified-memory GPU (GB10, Thor), and few requests run. On a discrete GPU the default stays on the CPU until it is measured there; `backend_sampling:auto` or `on` turn it on. `backend_sampling_greedy_max_slots` raises the last limit.
- `backend_sampling:on` asks for backend sampling on every request.
- `backend_sampling:auto` decides per request. A request samples on the backend only when all of these hold: the model is offloaded to a GPU (a GPU device is present and `gpu_layers` is not `0`), `split_mode` is not `tensor`, the request has no grammar (no JSON schema, no `response_format` grammar, no tool-call grammar), no reasoning-budget sampler and no `logprobs`, and at least `backend_sampling_min_slots` requests (default `16`) are running, this one included. The decision is made when the request starts and holds for its whole generation.
- `backend_sampling:auto` also applies the greedy rule above.
- `backend_sampling:off` keeps every request on the CPU. A raw `--backend-sampling` flag in `options` still turns it on.

Measured on a GB10 (DGX Spark) with Qwen3-8B: `backend_sampling:on` was neutral at 1 and 8 decoding streams and gave 2.5% more throughput at 12, 6.5% at 16 and 10% at 32, with the inter-token latency p99 25 to 40 ms higher. `auto` with 16 slots behind LocalAI was slower than `off`: about 16 requests in flight gave 277 against 300 tok/s and an inter-token latency p99 of 363 against 110 ms, because one batch then mixes requests sampled on the GPU and on the CPU. Use `on` for a model that serves many concurrent requests. A greedy request that ties for first place between two token ids can get another id than on the CPU, which picks the lowest one; ties between float logits are rare.

llama.cpp turns backend sampling off for a request by itself when the request uses a grammar, a reasoning budget (thinking models with tool calls) or logprobs taken before sampling, and for text-to-speech; `auto` leaves those requests on the CPU from the start. Only a prefix of the sampler chain made of top-k, top-p, min-p, temperature, penalties, logit bias and the final draw runs on the device; other samplers (typical-p, XTC, mirostat, DRY) run on the CPU.

Known upstream issues at the time of writing: [#32141](https://github.com/ggml-org/llama.cpp/issues/32141) (`min_keep` and `min_p` handling), [#31840](https://github.com/ggml-org/llama.cpp/issues/31840) (pinned host buffers are allocated again each time a request ends) and [#32637](https://github.com/ggml-org/llama.cpp/issues/32637) (an invalid token on Metal with a small vocabulary). Test greedy output against `off` before you turn it on for a model.

##### Grammar engine

LocalAI constrains the output of the model with a grammar for JSON mode (`response_format` with a `json_schema`) and for tool calls when it builds the tool-call grammar itself. llama.cpp has two engines for these grammars:

- **GBNF**: the grammar sampler of llama.cpp. It works in every build. It can be slow on a large schema, such as a big tool set, and llama.cpp rejects a grammar whose repetitions expand too far.
- **[llguidance](https://github.com/guidance-ai/llguidance)**: a Rust engine that takes the JSON schema directly. It computes the allowed tokens faster on large schemas and supports more of JSON Schema. The llama.cpp backend images for Linux and macOS are built with it.

The `grammar_engine` option selects the engine:

| Value | Behavior |
|---|---|
| `auto` (default) | Use llguidance for the grammars LocalAI builds when the backend build has it, GBNF otherwise. The tool-call grammars of the chat template use GBNF. |
| `gbnf` | Always use GBNF, exactly as upstream llama.cpp. |
| `llguidance` | Use llguidance, also for the tool-call grammars of the chat template (see below). A build without it logs a warning and uses GBNF. |

```yaml
options:
  - grammar_engine:gbnf
```

These grammars always use GBNF:

- a grammar you write yourself (the `grammar` request field or the `grammar` key of the model config),
- `response_format` of type `json_object`,
- function calling with `mixed_mode: true` (free text or JSON) or `schema_type: llama3.1`.

###### Tool-call grammars of the chat template

When llama.cpp parses tool calls itself (`grammar.disable: true` with `use_tokenizer_template: true`), it builds a GBNF grammar from the chat template of the model. With `grammar_engine:llguidance`, the backend translates that grammar to llguidance when the request starts. It is the same grammar, for every template: no format has its own rules.

- **Speed.** On GBNF, the cost of the allowed-token mask grows with the tool set, to tens of milliseconds per token with 48 or 128 tools. On llguidance it stays below about 1 ms. The backend first checks the token the model picked and computes the full mask only when that token is rejected, so text outside a tool call costs almost nothing.
- **Large tool sets.** GBNF rejects some large schemas, for example an array with `maxItems: 2000` or hundreds of optional properties ("exceeds sane defaults", "chained more than 256 levels deep"). llguidance accepts them.
- **Fallback.** If the grammar does not translate or llguidance rejects it, the request uses GBNF and the backend logs one warning. If llguidance fails during generation, or rejects a token that GBNF accepts, the request goes on with GBNF from that point. The output is never left without a grammar because of llguidance.
- **Lazy grammars.** Most templates constrain the output only after a trigger such as `<tool_call>`. The trigger rules are the same as on GBNF.

Under `auto`, these grammars stay on GBNF for now. To go fully stock, set `grammar_engine:gbnf`: every grammar then uses llama.cpp's GBNF sampler, as upstream.

With llguidance (any grammar, also the JSON-schema grammars above), tokens that a model adds to its vocabulary, such as `<tool_call>` in Qwen, count as special tokens: the grammar matches them by token, not by text. As a result, such a token cannot appear inside a JSON string of the output as one token; the model can still write the same characters with ordinary tokens.

With llguidance, an object in the schema that has no `required` list requires all its properties, and an object without `additionalProperties` allows no other property, as with the GBNF grammar of LocalAI. A `required` list and `additionalProperties` that the schema sets are kept, and keywords such as `minLength`, `pattern` and `maxItems`, which the GBNF converter ignores, are enforced. Between two JSON tokens the model may write one space or none, as with the GBNF grammar.

Use `gbnf` when a model must behave exactly as before, for example when a prompt relies on whitespace that the GBNF grammar allows. Other backends ignore the option.

##### Hardware auto-tuning (and how to override it)

On a detected GPU, LocalAI fills a few performance-relevant defaults the model config leaves unset - a larger physical batch (2048) on NVIDIA GB10 (DGX Spark) and Jetson Thor, and a VRAM-scaled `parallel` slot count for concurrent serving. Both are gated on **per-device** VRAM at the model's context: when a large context already fills a single card (e.g. a 27B model with a 200k context across 2×16 GiB), the batch boost and the extra parallel slots are suppressed so they can't tip the tighter GPU into CUDA out-of-memory.

The larger batch needs a GPU that shares the system memory, as GB10 and Thor do: it was measured there. A Blackwell card with its own memory (RTX 50 series, RTX PRO) keeps the default batch of 512, because nobody measured the larger batch on one and its compute buffer comes out of the card's VRAM. Set `batch: 2048` in the model YAML to try it on such a card. In distributed mode the node's reported memory kind decides.

Anything you set explicitly in the model YAML always wins, so to pin a value just set it (e.g. `batch: 512` or `options: ["parallel:1"]`). The effective values are logged at `INFO` when a model loads (`effective runtime tuning …`). To turn the hardware auto-tuning off entirely and run llama.cpp's stock behavior, set:

```
LOCALAI_DISABLE_HARDWARE_DEFAULTS=true
```

##### 1-bit and ternary models

The backend loads GGUF files with 1-bit weights (`Q1_0`) and ternary weights (`Q2_0`, `PQ2_0` and `PTQ1_0`), such as the Bonsai models. These types hold ternary weights in different layouts. At load time the backend converts the weights to the layout that the hardware runs best. The conversion does not change the values.

To choose the layout, set the `LLAMA_LOCALAI_TERNARY_TYPE` environment variable of the backend to `ptq1_0`, `pq2_0` (CPU only) or `q2_0`. Set it to `file` to keep the layout of the file. The default is `auto`.

On Intel GPUs (SYCL), the support for these types is compiled but not tested on hardware. If a model fails there, use the Vulkan build.

The separate `bonsai` backend is removed. See [Removed backends]({{%relref "/models/backends#removed-backends" %}}).

##### Paged serving

With `parallel` above 1, the slots of a model share one KV cache (`kv_unified`, on by default). Without scheduling, when more requests arrive than that cache holds, the server runs out of cells mid-generation and fails every running request with "Context size has been exceeded". Paged serving, on by default, schedules the shared cache as a pool instead:

- **Admission.** A request starts reading its prompt only when the pool has room for the prompt and its output reserve (`kv_output_reserve`), after what the running requests still need. Otherwise it waits in its slot, first come, first served. A waiting request holds no KV cells: its prompt cache entry is loaded when it is admitted.
- **Preemption.** When the running requests outgrow the pool, one request is preempted: the one holding the fewest cells (the cheapest to recompute), the youngest on a tie. Its cells are freed, it waits ahead of newer requests, and when there is room for it plus some spare (twice `kv_output_reserve`, at least 256 cells) its tokens are computed again and it continues where it stopped. One request is preempted at most twice while another can be preempted instead. Keep preemption on: without it, a pool that overflows fails every in-flight stream with HTTP 500, and in a CPU benchmark with output lengths the clients did not declare, 25% to 67% of the requests failed; with it, all completed. The output does not change, apart from rare near ties in greedy decoding. Hybrid and recurrent models (Qwen3.5, LFM2, Granite-H) and speculative decoding with a draft model or MTP resume the same way: the recompute rebuilds the recurrent state and the draft's cache too. A request that cannot be recomputed (an image or audio prompt, aLoRA) is preempted only when nothing else can be: its state is saved to a RAM stash, capped by `cache_ram`, and restored when there is room. Score requests are never preempted. If the stash is full (or `cache_ram` is 0), such a request fails with the retryable error "KV pool full, preempted; retry the request".
- **Prefix sharing.** A request whose prompt starts with the prompt of another request (a shared system prompt, the earlier turns of a conversation) starts from that slot's KV cells, even while the other request is still generating: the shared part is neither copied nor computed again. It needs at least 256 shared tokens and is off for sliding-window, hybrid and recurrent models, multimodal prompts and draft models. `slot_attach:false` turns it off.
- **Drafting.** A model uses a drafter when it asks for one (a draft model, or `spec_type:ngram-mod` to draft from n-grams of the model's own context) or when its file has an MTP head, which LocalAI turns on by itself. A text model with neither can draft from the text by itself and stops where that does not pay; `spec_type:none` turns all drafting off. N-gram drafting speeds up repetitive output (code edits, lists, quoting the prompt) but on ordinary chat output it rarely finds a match: on a GB10 (DGX Spark) with Qwen3-8B it cost 3% on one stream and 6-7% at 32 streams. When drafting is on, it pauses while more than `spec_max_streams` streams decode, where batching pays more than drafting, and resumes when the count drops by a quarter. With `spec_mode:auto` (the default) MTP drafts for one stream at a time and pauses above it, and the other drafters do not pause: Automatic measures, for each number of streams, whether drafting is faster. The exception is the text drafter that LocalAI adds on its own to a mixture-of-experts model, which also pauses above one stream and resumes as soon as one is left. With `adaptive` or `fixed` every drafter pauses above 4 streams. Set `spec_max_streams` to change the limit, or `spec_mode:off` to stop drafting.
- **Order of waiting requests.** Requests that wait for a slot or for room in the pool go by priority class first (interactive chats before default API calls before batch work such as sub-agents, jobs and collection indexing; see `service_tier`), then by the prompt tokens no cache covers (cache hits and short prompts first), then by arrival. A request gains a class for every 20 s it waits, and goes by arrival once 8 later requests went first or it waited 30 s, so nothing starves. `admission_order:false` keeps first come, first served.
- **Idle slots.** When the pool needs cells held by idle slots, the least recently used idle slot is saved to the RAM prompt cache and trimmed from the tail, only as much as needed (at least 256 cells). With `lazy_idle_save:true`, idle slots also skip the save-and-clear that happens after each new request and keep their cells until the pool needs them; it is off by default because in the GPU A/B it served fewer repeated prompts from the cache.
- **Prefill budget.** `prefill_budget` limits how many prompt tokens a step reads while other requests generate. A long prompt then no longer stops the other streams for seconds. The default is `auto`: the budget follows the load, the whole batch (`batch`) while at most one stream decodes, then 2048 divided by the number of decoding streams, never below 128. `auto` counts only the streams that were already decoding when the oldest waiting long prompt arrived. So a long prompt that runs alone is read as fast as without a budget, and so is a burst of long prompts: the requests of the burst that finish their prompts first do not slow down the rest of the burst. Counting every decoding stream read a burst of 32 prompts of 4096 tokens in steps of 100 to 400 tokens, and each step paid the full fixed cost of a prompt step. A chat that arrives after the long prompt is not protected: it waits for the whole-batch steps of that prompt, as without a budget. The budget is a trade-off. On a GB10 (DGX Spark) with `batch:2048` and a 32K-token prompt among active chats, the worst gap between two tokens of a chat was about 246 ms with the budget, against 809 ms for stock llama.cpp, which has no budget. The cost is the long prompt: in an earlier run it got its first token after 26.4 s against 11.5 s without the budget. Turn it off (`prefill_budget:0`) for throughput when nobody chats while long prompts are read. A number sets a fixed budget, which also caps a prompt that runs alone: on a GB10 with one 64K-token prompt and `batch:2048`, `prefill_budget:256` gave 39% less prefill throughput than `auto`. Only prompts longer than `prefill_long` (default 1024 tokens) are held back: a burst of short prompts is read whole, as without a budget, because spreading it over budget-sized steps cost 4 to 5% of throughput and doubled the inter-token latency p99 in bursts of 16 and 32 requests, with no long prompt to protect the other streams from. `prefill_long:0` applies the budget to every prompt. When the budget reads a prompt in several small steps, the server makes the context checkpoint near the end of the prompt once, plus the one 4 tokens before the end, as for a prompt read in whole batches. Before, models that need checkpoints (hybrid and recurrent models, sliding-window attention) made one in every small step. In the model editor, the llama.cpp serving section shows it as **Keep other chats responsive while long prompts are read**, with three choices: Default, On (`auto`) and Off (`0`). The Default choice shows what it resolves to, as `Default (On)` or `Default (Off)`: what the loaded model reported, or else the default of this release, and always off while paged serving is off. While it is on, a tokens per step box for experts sets a fixed budget. With `paged_kv:false` the budget is off unless the model sets `prefill_budget`, so the server reads prompts like upstream llama.cpp.

To turn it off for one model:

```yaml
options:
  - paged_kv:false      # no admission control or preemption, and no prefill budget
```

A model that sets the pool and the slots explicitly:

```yaml
name: qwen3-8b
backend: llama-cpp
context_size: 32768   # the shared pool; or set kv_pool_tokens
parameters:
  model: Qwen3-8B-Q4_K_M.gguf
options:
  - parallel:16
  - prefill_budget:512
```

Notes:

- When `parallel` is not set in the options or in `LLAMACPP_PARALLEL`, paged serving uses 8 slots and logs it. The KV cache does not grow with the slots: they share `context_size`. On a GPU, LocalAI's hardware defaults set `parallel` from the VRAM, and set `parallel:1` on a GPU without room for more slots, so a tight fit keeps one slot.
- Each slot keeps a little state of its own: the sampler, and for hybrid and recurrent models (Qwen3.5, Granite-H, Nemotron-H, LFM2) a recurrent state and up to `n_ctx_checkpoints` copies of it (context checkpoints, in host memory). For such a model LocalAI reads the state size from the GGUF header and:
  - sets `n_ctx_checkpoints` so the checkpoints of all slots stay within the smaller of `cache_ram` and a quarter of the host memory. Without `cache_ram` in the model file the budget is 8 GiB, the most the automatic prompt cache size can be: the checkpoints are set before the load, so they do not follow the size the backend picks after it. The count is slots x state x checkpoints, between 4 and 32 per slot. For example 6 for Qwen3.8-27B or Granite-4.0-H-Small at 8 slots, 20 for Qwen3.5-9B, and the default 32 for small models;
  - on a GPU, counts one state per slot in the headroom check that picks the default `parallel`, so a tight fit gets fewer slots.
  An explicit `n_ctx_checkpoints` or `parallel` always wins.
- A model that sets `kv_unified:false`, `context_shift:true` or `cont_batching:false` runs without paged serving, with one info line in the log. Only `paged_kv:true` set explicitly together with one of those options fails the load, with an error that names the option.
- A purely recurrent model (Mamba, RWKV) has no KV pool to share, so paged serving turns itself off for it at load, with one info line. Hybrid models (attention plus recurrent layers) keep it.
- Embedding and rerank models run with paged serving too: their requests need no output reserve, and admission only waits when the pool is full.
- `parallel` is the limit of requests in flight, waiting or running. Each slot can use the whole pool unless `kv_unified_per_slot` caps it.
- The backend logs every admission wait (`waits = N`), every preemption (`preemptions = N`), how long a preempted request waited (`resuming after waiting`), and every last-resort abort (`aborts = N`).
- Builds of the forks that do not carry LocalAI's llama.cpp patches run without paged serving; they warn only when a model sets `paged_kv:true` or `prefill_budget`.

##### Server-side prompt cache (repeated system prompts)

Agents, coding assistants, and Anthropic/OpenAI-compatible CLIs typically resend the same large system prompt on every turn. The llama.cpp server can short-circuit prefill for the matching prefix by stashing idle slot KV states in host RAM and reloading them on a hit. Three settings interact:

| Setting | Default | Role |
|---|---|---|
| `cache_ram:N` | automatic, at most `8192` | Size of the host-side prompt cache in MiB. `0` disables it. |
| `kv_unified:true` | `true` | Single unified KV buffer (**prerequisite** for idle-slot saving). |
| `cache_idle_slots:true` | `true` | Persists the idle slot's KV into the prompt cache on task switch. |

All three are on by default since LocalAI v4.3, so the prompt cache works out of the box for the common single-slot setup. If you're on an older release, or you've explicitly disabled one of them, add the following to recover the behaviour:

```yaml
options:
  - cache_ram:4096       # or -1 for no limit
  - kv_unified:true
  - cache_idle_slots:true
```

Set `cache_ram:0` to opt out of the prompt cache entirely (saves host RAM at the cost of re-prefilling repeated prompts).

When the model file sets no `cache_ram`, the backend sizes the cache after the model is loaded: it takes the free host memory (with mmap, less the weights in host memory, which the kernel counts as free page cache, and within the memory limits of the cgroups the backend runs in), leaves 4 GiB or an eighth of the memory (the larger) alone, and gives a quarter of the rest (a third on a discrete GPU, where the model is not in host RAM) to the cache and its disk write queue together. The size is between 256 MiB and 8192 MiB, llama.cpp's own default. With paged serving the size is at least the KV cache of the model, up to 8192 MiB, because the same limit caps the RAM stash that holds preempted requests with images or audio. Without a reading of the free memory (macOS, Windows) it is 8192 MiB. The backend log says the size it chose, and `GET /system` reports it in `loaded_models[].engine_defaults.prompt_cache`. A `cache_ram` value in the model file always wins.

The disk tier writes the states that leave the RAM cache through a queue of half the RAM cache size (the whole cache up to 3 GiB, at least 256 MiB). A state larger than the queue is never written, so a larger RAM cache also lets longer chats reach the disk. The size of the disk tier itself is `prompt_cache_disk_max_size_mib`; it does not follow the RAM cache.

`cache_ram:-1` removes the limit. With idle-slot saving on, every distinct prompt then leaves its slot state in host RAM, so a workload with many different prompts (classification, ingestion) grows the backend by roughly the KV size of each prompt until the host runs out of memory.

##### Saving and restoring a prompt cache

The server-side prompt cache lives in RAM and is lost when the model unloads. To keep the prompt state of one slot on disk, set `slot_save_path` and use the slot API. A typical use is a voice assistant with a long system prompt: save the state once, then restore it when the wake word fires, so the first request does not wait for prefill.

```yaml
options:
  - slot_save_path:/var/lib/localai/slots
```

Both calls need an admin API key when authentication is on. Without `slot_save_path` they return `400`.

The server chooses the name of every saved file. A save returns an `id`, and a restore takes that `id`. A client cannot pick a file name or a path.

```bash
# Save slot 0 of the model. The reply contains the id.
curl http://localhost:8080/v1/slots/save \
  -H "Content-Type: application/json" \
  -d '{"model": "my-model", "slot": 0}'

# Load that state back into slot 0
curl http://localhost:8080/v1/slots/restore \
  -H "Content-Type: application/json" \
  -d '{"model": "my-model", "slot": 0, "id": "0123456789abcdef0123456789abcdef"}'
```

| Field | Description |
|---|---|
| `model` | Name of a `llama-cpp` model. |
| `slot` | Slot id. Default `0`. With `parallel:N` the ids are `0` to `N-1`. |
| `id` | Restore only. The `id` that a save returned for this model: 32 lowercase hex characters. Do not send it on save. |

The save reply gives the `id`, the slot, the number of tokens and bytes, and the time taken in `duration_ms`. The `message` field lists the IDs of any older saves that were deleted to make room. The restore reply has the same fields. Neither reply contains a path on the host.

Keep these points in mind:

- A client cannot choose names. The backend creates a directory for each model under `slot_save_path` (mode `0700`) and writes a `manifest.json` in it. A restore works only for an `id` in the manifest of that model. Any other `id` returns `404` with `no saved state with this id for this model`.
- The backend keeps at most 32 saves for each model. When a save would go over that, it deletes the oldest one and lists its `id` in `message`. A save larger than 8 GiB is deleted and fails.
- A restore also checks that the file is a plain file and has the size that was recorded at save time. A file that was replaced or cut short is refused.
- Keep `slot_save_path` private to the user that runs LocalAI. LocalAI creates it with mode `0700` when it is missing, and writes a warning to the log when an existing directory is open to other users. The checks above cannot stop a local user who can write to the directory.
- A saved state is only as fresh as its save. To change the cached prompt, save again and use the new `id`.
- A saved state holds the prompt state for the model and quantisation it came from. Do not restore it into a different model, quantisation or context size. The restore call fails if the state does not fit, but a state from another model is not always detected.
- A slot that is busy with a request is served after that request ends.
- The API is for `llama-cpp` only. Other backends return `501`.

##### Disk prompt cache

The RAM prompt cache is lost when the model unloads. The disk prompt cache keeps the state of long prompts (1,024 tokens or more, seen in at least two requests) on disk, per user, so a reload does not compute them again. It is on by default; `prompt_cache_disk:false` in `options:` turns it off for one model. See [Disk Prompt Cache]({{%relref "/models/disk-prompt-cache" %}}) for the options, the sizes and the retention.

#### Reference

- [llama](https://github.com/ggerganov/llama.cpp)


### ik_llama.cpp

[ik_llama.cpp](https://github.com/ikawrakow/ik_llama.cpp) is a hard fork of `llama.cpp` by Iwan Kawrakow that focuses on superior CPU and hybrid GPU/CPU performance. It ships additional quantization types (IQK quants), custom quantization mixes, Multi-head Latent Attention (MLA) for DeepSeek models, and fine-grained tensor offload controls - particularly useful for running very large models on commodity CPU hardware.

{{% callout style="note" %}}

The `ik-llama-cpp` backend requires a CPU with **AVX2** support. The IQK kernels are not compatible with older CPUs.

{{% /callout %}}

#### Features

The `ik-llama-cpp` backend supports the following features:
- [📖 Text generation (GPT)]({{%relref "/models/capabilities/text/text-generation" %}})
- [🧠 Embeddings]({{%relref "/models/capabilities/text/embeddings" %}})
- IQK quantization types for better CPU inference performance
- Multimodal models (via clip/llava)

#### Setup

The backend is distributed as a separate container image and can be installed from the LocalAI backend gallery, or specified directly in a model configuration. GGUF models loaded with this backend benefit from ik_llama.cpp's optimized CPU kernels - especially useful for MoE models and large quantized models that would otherwise be GPU-bound.

#### YAML configuration

To use the `ik-llama-cpp` backend, specify it as the backend in the YAML file:

```yaml
name: my-model
backend: ik-llama-cpp
parameters:
  # Relative to the models path
  model: file.gguf
```

The aliases `ik-llama` and `ik_llama` are also accepted.

To let the backend render the chat with the template stored in the GGUF, set `use_tokenizer_template: true`, as for `llama-cpp`. Add the `use_jinja` option to use ik_llama.cpp's Jinja engine, which also passes the request's tools to the template:

```yaml
name: my-model
backend: ik-llama-cpp
parameters:
  model: file.gguf
template:
  use_tokenizer_template: true
options:
  - use_jinja
```

Without `use_jinja`, the template is applied with llama.cpp's built-in (non-Jinja) formats, which do not support tools.

Flash attention is on by default, as in ik_llama.cpp itself. ik_llama.cpp has no automatic mode, so `flash_attention: auto` (the value LocalAI uses when the key is not set) and `on` turn it on, and `off` turns it off. A quantized V cache (`cache_type_v`) needs it on.

#### Reference

- [ik_llama.cpp](https://github.com/ikawrakow/ik_llama.cpp)


### vLLM

[vLLM](https://github.com/vllm-project/vllm) is a fast and easy-to-use library for LLM inference.

LocalAI has a built-in integration with vLLM, and it can be used to run models. You can check out `vllm` performance [here](https://github.com/vllm-project/vllm#performance).

#### Setup

Create a YAML file for the model you want to use with `vllm`.

To setup a model, you need to just specify the model name in the YAML config file:
```yaml
name: vllm
backend: vllm
parameters:
    model: "facebook/opt-125m"

```

The backend will automatically download the required files in order to run the model.


#### Usage

Use the `completions` endpoint by specifying the `vllm` backend:
```
curl http://localhost:8080/v1/completions -H "Content-Type: application/json" -d '{   
   "model": "vllm",
   "prompt": "Hello, my name is",
   "temperature": 0.1, "top_p": 0.1
 }'
```

#### Passing arbitrary vLLM options with `engine_args`

A subset of `AsyncEngineArgs` is exposed as typed YAML fields
(`tensor_parallel_size`, `gpu_memory_utilization`, `quantization`,
`max_model_len`, `dtype`, `trust_remote_code`, `enforce_eager`, …).
Anything else can be passed through the generic `engine_args:` map.
Keys are forwarded verbatim to vLLM's engine; unknown keys fail at load
time with the closest valid name as a hint. Nested maps materialise
into vLLM's nested config dataclasses (`SpeculativeConfig`,
`KVTransferConfig`, `CompilationConfig`, …).

Speculative decoding (DFlash, ngram, eagle, deepseek_mtp, …) is
configured this way:

```yaml
name: qwen3.5-4b-dflash
backend: vllm
parameters:
  model: Qwen/Qwen3.5-4B
context_size: 8192
max_model_len: 8192
trust_remote_code: true
quantization: fp8
template:
  use_tokenizer_template: true
engine_args:
  speculative_config:
    method: dflash
    model: z-lab/Qwen3.5-4B-DFlash
    num_speculative_tokens: 15
```

The shape of `speculative_config` follows vLLM's
[`SpeculativeConfig`](https://docs.vllm.ai/en/latest/api/vllm/config/speculative.html)
- `method` picks the algorithm, the remaining keys are method-specific.
Drafters from [z-lab](https://huggingface.co/z-lab) are paired with
specific target models; pick the one that matches your target. The
drafter loads in its native precision regardless of the target's
`quantization:` setting.

Another example - picking a non-default attention backend (e.g. on
hardware where the default cutlass kernels aren't supported):

```yaml
engine_args:
  attention_backend: TRITON_ATTN
```

#### CLI-style engine flags in `options`

Engine arguments can also be written in `options:` with vLLM's own CLI
spelling, which is handy when copying a command line out of vLLM's
documentation:

```yaml
options:
  - --quantization:gptq_marlin
  - --enable-prefix-caching
  - --kv-cache-dtype:fp8_e5m2
  - --reasoning-parser:qwen3
```

Rules:

- Only `--` prefixed entries are treated as engine flags; everything
  else in `options:` (`tool_parser:`, `reasoning_parser:`, …) keeps its
  existing meaning. Both `--flag:value` and `--flag=value` are accepted.
- Dashes become underscores (`--enable-prefix-caching` →
  `enable_prefix_caching`) and the value is coerced to the target
  field's type. A bare `--flag` sets a boolean field to `true`.
- Unknown or uncoercible flags are logged on the backend's stderr and
  skipped rather than failing the load. `engine_args:` stays strict and
  is applied last, so it wins on conflict.

`engine_args:` remains the form to use for anything structured (nested
configs, maps); `options:` is a convenience for flat flags.

#### Keeping special tokens in the output

vLLM drops special tokens from the generated text by default
(`skip_special_tokens=True`). Some models write their reasoning and
tool-call markers as special tokens, for example Qwen4 with `<think>`,
`</think>` and `<tool_call>`. Without these markers LocalAI's reasoning
extraction and XML tool-call parsing cannot tell where the reasoning ends
or a tool call starts: the reasoning stays in `content` and tool calls come
back without arguments.

Set `skip_special_tokens:false` in `options:` to keep them for every
request of the model:

```yaml
options:
  - skip_special_tokens:false
```

Rules:

- `false`, `0` or `no` keeps the special tokens; `true`, `1` or `yes` drops
  them explicitly. Without the option vLLM's default applies.
- A request that sets `skip_special_tokens: true` itself still wins.
  A request cannot set it to `false`: `false` is the default of the request
  field and is not passed on, which is why this is a model option.

#### Multi-node data parallelism

`engine_args.data_parallel_size > 1` combined with the
`local-ai worker vllm` follower lets a single model span multiple
GPU nodes. See [vLLM Multi-Node (Data-Parallel)]({{% relref
"/administration/distributed-mode#vllm-multi-node-data-parallel" %}})
for the head/follower configuration and a worked Kimi-K2.6 example.

### SGLang

[SGLang](https://github.com/sgl-project/sglang) is a fast serving
framework for LLMs and VLMs with a focus on prefix caching, speculative
decoding, and multi-modal generation. LocalAI ships a gRPC backend that
wraps SGLang's async `Engine`, including its native function-call and
reasoning parsers.

#### Setup

```yaml
name: sglang
backend: sglang
parameters:
  model: "Qwen/Qwen3-4B"
template:
  use_tokenizer_template: true
```

The backend will pull the model from HuggingFace on first load.

#### Passing arbitrary SGLang options with `engine_args`

The same `engine_args:` map that the vLLM backend accepts is also
honoured by the SGLang backend. Keys are validated against
[`ServerArgs`](https://github.com/sgl-project/sglang/blob/main/python/sglang/srt/server_args.py)
- SGLang's central configuration dataclass - and forwarded verbatim to
`Engine(**kwargs)`. Unknown keys fail at load time with the closest
valid name as a hint. Unlike vLLM, `ServerArgs` is flat: speculative
decoding fields are top-level (`speculative_algorithm`,
`speculative_draft_model_path`, etc.) rather than nested under a
`speculative_config:` dict.

The typed YAML fields shared with vLLM are mapped to their SGLang
equivalents (`gpu_memory_utilization` → `mem_fraction_static`,
`enforce_eager` → `disable_cuda_graph`, `tensor_parallel_size` →
`tp_size`, `max_model_len` → `context_length`). Anything else,
including all speculative-decoding flags, goes under `engine_args:`.

##### Speculative decoding: Gemma 4 with Multi-Token Prediction

Google publishes paired "assistant" drafters for every Gemma 4 size.
The drafters use Multi-Token Prediction (MTP) to propose several
candidate tokens per target step, which SGLang then verifies in
parallel. Flags below are transcribed verbatim from the
[SGLang Gemma 4 cookbook](https://docs.sglang.io/cookbook/autoregressive/Google/Gemma4#speculative-decoding-mtp-server-commands).

For consumer GPUs in the 16-24 GB range, use **E4B** (8 B total /
4 B effective parameters):

```yaml
name: gemma-4-e4b-mtp
backend: sglang
parameters:
  model: google/gemma-4-E4B-it
context_size: 4096
template:
  use_tokenizer_template: true
options:
  - tool_parser:gemma4
  - reasoning_parser:gemma4
engine_args:
  mem_fraction_static: 0.85
  speculative_algorithm: NEXTN
  speculative_draft_model_path: google/gemma-4-E4B-it-assistant
  speculative_num_steps: 5
  speculative_num_draft_tokens: 6
  speculative_eagle_topk: 1
```

For smaller cards (8-12 GB), drop to **E2B** (5 B total / 2 B effective)
by swapping the model paths to `google/gemma-4-E2B-it` and
`google/gemma-4-E2B-it-assistant`; the rest of the flags stay the same.

`NEXTN` is normalised to `EAGLE` inside `ServerArgs.__post_init__`, so
either value works - the cookbook uses `NEXTN`. `mem_fraction_static`
is the share of GPU memory SGLang reserves for the model + KV pool;
0.85 is the cookbook's default and adapts to whatever single GPU the
backend is running on.

The 31 B dense and 26 B-A4B MoE Gemma 4 variants exist in the same
cookbook but require `--tp-size 2`, so they're not in the gallery as
single-GPU recipes.

> **SGLang version requirement.** Gemma 4 support landed in SGLang via
> [PR #21952](https://github.com/sgl-project/sglang/pull/21952). The
> LocalAI sglang backend pins a release that includes it; if you've
> overridden the pin to an older version, this recipe will fail with a
> "model architecture not recognised" error at load time.

##### Other speculative algorithms

`speculative_algorithm:` also accepts `EAGLE`/`EAGLE3` (paired with an
EAGLE-style draft head), `DFLASH` (block-diffusion drafters from
[z-lab](https://huggingface.co/z-lab) for the Qwen3 family), `STANDALONE`
(a smaller draft LLM verifying a larger target), and `NGRAM` (no draft
model - pure prefix-history speculation). See SGLang's
[speculative-decoding docs](https://docs.sglang.io/advanced_features/speculative_decoding.html)
for the full algorithm matrix.

#### Tool calling and reasoning parsers

SGLang's native parsers stream `tool_calls` and `reasoning_content`
inside `ChatDelta` - the LocalAI Python backend wires them up
per-request rather than via `engine_args:`. Pick a parser by name:

```yaml
options:
  - tool_parser:hermes
  - reasoning_parser:deepseek_r1
```

The full list of registered parsers lives in `sglang.srt.function_call`
and `sglang.srt.parser.reasoning_parser`.

#### Reasoning defaults and token budgets

Set SGLang reasoning options in the model's `options:` list:

```yaml
options:
  - reasoning_parser:qwen3
  - thinking_budget:512
  - reasoning_default:on
engine_args:
  enable_strict_thinking: true
```

`thinking_budget` sets a positive integer token budget for reasoning on each request.
Invalid, zero, and negative values produce a warning and leave the budget unset.
SGLang requires `engine_args.enable_strict_thinking: true` to enforce the budget.
LocalAI warns if you configure a budget without that engine option.
Keep the budget well below the `max_tokens` of your requests: if `max_tokens` is reached first,
the budget never triggers and the whole reply can be spent on reasoning, leaving the answer empty.

`effort_budgets` maps the request's `reasoning_effort` to its own budget, so the levels differ in how long the model may think:

```yaml
options:
  - thinking_budget:256                                        # fallback: no effort, or a level not listed below
  - effort_budgets:low=256;medium=1024;high=4096;xhigh=16384;max=16384
```

Entries are separated by `;` and use the same parsing rules as `thinking_budget` (invalid entries are skipped with a warning).
A request whose effort is not listed falls back to `thinking_budget`; without either, no budget is sent.
A level listed here also turns reasoning on for that request, even when `reasoning_default:off` is set; an explicit `enable_thinking: "false"` in the request metadata (also sent when the model sets `reasoning.disable: true`) still wins.
The budget is an upper bound, not a target: the model may stop thinking earlier.

`reasoning_default:on` or `reasoning_default:off` sets the default for LocalAI's tokenizer chat template.
Request metadata `enable_thinking` set to `"true"` or `"false"` overrides this default.
An explicit prompt bypasses tokenizer template rendering.
When no default or request override is set, the template keeps its own behavior.

LocalAI signals required reasoning when the rendered prompt ends with the configured parser's opening reasoning token.
An explicit output grammar disables this detection.
Configure a reasoning parser that matches your model.

The backend reads these options when it loads the model.
`POST /models/reload` rereads model configuration files but does not update options in an already loaded backend.
Restarting only the backend does not reread configuration files.
Restart LocalAI after changing these options to reload both the configuration and the backend.


### vllm.cpp

[vllm.cpp](https://github.com/mudler/vllm.cpp) is the LocalAI team's C++ port of
vLLM: the same continuous-batching scheduler, paged KV cache and prefix caching,
with no Python at inference time. It consumes either a HuggingFace safetensors
model directory or a `.gguf` file, and applies the model's chat template,
tool-call parsing and reasoning split engine-side.

This section is the configuration reference. For installing the backend and the
ready-made models the gallery ships for it, see the
[vllm.cpp backend page]({{% relref "/models/engines/vllm-cpp" %}}).

#### Setup

```yaml
name: vllm-cpp
backend: vllm-cpp
parameters:
  model: "Qwen/Qwen3-4B"
context_size: 8192
template:
  use_tokenizer_template: true
```

#### Configuring the engine with `engine_args`

The same `engine_args:` map the vLLM and SGLang backends accept is honoured
here, with keys spelled exactly as vLLM's own CLI flags - so a `speculative_config`
or `kv_transfer_config` block written for vLLM works verbatim. Unknown keys are
ignored rather than fatal; the engine validates the documents it is handed and
reports a precise error at load.

```yaml
name: qwen35-a3b
backend: vllm-cpp
parameters:
  model: "Qwen/Qwen3.5-A3B"
context_size: 16384
template:
  use_tokenizer_template: true
engine_args:
  # KV cache sizing: num_blocks * block_size tokens of cache.
  block_size: 32
  num_blocks: 1024
  # Concurrency and the per-step chunked-prefill token budget.
  max_num_seqs: 32
  max_num_batched_tokens: 8192
  # Automatic prefix caching. Omit to keep the model's own default
  # (on for dense models, off for hybrid / attention-free ones).
  enable_prefix_caching: true
  # Scheduler admission order: fcfs (default), priority, or lpm
  # (cache-aware longest-prefix-match; needs prefix caching to have any effect).
  scheduling_policy: lpm
```

| Key | Meaning | Default |
|-----|---------|---------|
| `block_size` | KV-cache block size, in tokens per block | 32 |
| `num_blocks` | KV-cache blocks to allocate | 256 |
| `max_model_len` | Max sequence length; also settable as `context_size` / `max_model_len` | model config |
| `max_num_seqs` | Max concurrent sequences the scheduler admits | 8 |
| `max_num_batched_tokens` | Per-step chunked-prefill token budget | per-arch (2048 dense, 4096/8192 MoE) |
| `enable_prefix_caching` | Automatic prefix caching; `enable_radix_attention` is an accepted alias | model default |
| `enable_jump_forward` | Jump-forward decoding, which emits grammar-forced tokens without a model step. Only affects constrained requests (`grammar`, JSON schema) | off |
| `scheduling_policy` | `fcfs`, `priority`, or `lpm` | `fcfs` |
| `tool_parser` / `reasoning_parser` | Force a parser instead of chat-template auto-detection | auto |
| `tokenizer_config` | Override the `tokenizer_config.json` the chat template is read from | `<model_dir>/tokenizer_config.json` |
| `speculative_config` | Speculative decoding (see below) | disabled |
| `kv_transfer_config` | External KV connector / LMCache (see below) | none |
| `hf_overrides` | JSON object of `config.json` keys merged over the model directory's own, as vLLM's `--hf-overrides` (see the [vllm.cpp backend page]({{% relref "/models/engines/vllm-cpp" %}}#overriding-configjson-keys-hf_overrides)) | none |

Raising `max_num_batched_tokens` lets more prefill land in a single step, at the
cost of decode latency for requests queued behind it. The default deliberately
does not scale with `max_num_seqs`, which is what keeps a large concurrent
prefill from blowing up the per-step activation on the hybrid architectures.

`enable_prefix_caching` and `enable_jump_forward` are tri-state at the engine
boundary: omitting the key defers to a default (the model's own capability for
prefix caching, an environment variable for jump forward), while an explicit
`false` forces the feature off. Those are genuinely different - prefix caching
defaults *on* for dense models - so write the key only when you mean to override.

#### Speculative decoding

`speculative_config:` takes the same JSON object as vLLM's
`--speculative-config`. Three methods are supported.

> **Architecture limit.** At the current engine pin, `mtp` and `dflash` are
> **Qwen3.5 / Qwen3.6 only**. The engine builds a widened speculative KV cache
> directly for those families rather than through the model registry, so a
> speculative config on any other architecture (Llama, GLM, Gemma, Mistral, ...)
> will not work regardless of checkpoint format. `ngram` needs no draft weights
> and is not subject to this limit.

> **Format support.** `mtp` and `dflash` now work from a `.gguf` target as well
> as safetensors. An MTP head is read from the GGUF's `nextn.*` tensors when the
> file declares `<arch>.nextn_predict_layers`; a GGUF exported WITHOUT the head
> (converted with `--no-mtp`, or predating llama.cpp's Qwen3.5 MTP support) is
> refused at load naming that as the reason. A DFlash draft may itself be a
> `dflash`-arch GGUF, and the target may be a GGUF too. `ngram` needs no draft
> weights and works on any format.

**MTP** (Multi-Token Prediction) uses a draft head shipped inside the target
checkpoint's own `mtp.*` tensors, so there is no second model to download. It
requires a **safetensors** checkpoint - the `mtp.*` tensors do not survive GGUF
conversion, and an MTP config over a `.gguf` model is rejected at load.

```yaml
engine_args:
  speculative_config:
    method: mtp
    # Optional; defaults to the checkpoint's own head depth, which is
    # usually the right value. Must be a multiple of that depth.
    num_speculative_tokens: 1
```

**DFlash** uses a separate block-diffusion drafter that proposes a whole block
of tokens in one non-autoregressive forward pass. Unlike MTP, the draft is its
own checkpoint, so `model:` is **required**:

```yaml
engine_args:
  speculative_config:
    method: dflash
    model: z-lab/Qwen3.6-27B-DFlash
    num_speculative_tokens: 4
```

The draft shares the *target's* `embed_tokens` and `lm_head`, so both must come
from the same model family and the target must be safetensors.

**The engine does not download the draft.** `model:` is resolved, in order,
as a path as given, then as the last path segment under LocalAI's models
directory (`z-lab/Qwen3.6-27B-DFlash` → `<models>/Qwen3.6-27B-DFlash`, which is
what LocalAI's own downloader produces), then as the whole reference under the
models directory. Install the draft into LocalAI first, or give an absolute path
to a directory containing `config.json`. If none of those resolve, the load
fails immediately naming every location that was tried, rather than reporting a
missing checkpoint from inside the engine.

**N-gram** needs no draft model at all - it proposes from the prompt's own
suffix history. `num_speculative_tokens` is required:

```yaml
engine_args:
  speculative_config:
    method: ngram
    num_speculative_tokens: 4
    prompt_lookup_min: 5
    prompt_lookup_max: 5
```

> **Auto-configuration on import.** When you import a safetensors repository
> with `backend: vllm-cpp`, LocalAI reads the checkpoint's `config.json` and, if
> it declares an MTP head (`mtp_num_hidden_layers`), writes
> `speculative_config: {method: mtp}` into the generated `engine_args` for you.
> An explicit `speculative_config` in your own config is never overwritten.
> Importing a DFlash *draft* repository is refused with a warning: a drafter
> cannot serve on its own, so import the target model and point
> `speculative_config.model` at the draft.

#### External KV cache with LMCache

`kv_transfer_config:` takes vLLM's `--kv-transfer-config` JSON and selects an
external KV-cache connector. The `lm://` LMCache client lets prefill KV be
stored to and reloaded from a shared `lmcache.v1.server`, so a prefix computed
by one replica does not have to be recomputed by the next:

```yaml
engine_args:
  kv_transfer_config:
    kv_connector: LMCacheConnector
    kv_role: kv_both          # required whenever kv_connector is set
    kv_connector_extra_config:
      host: 127.0.0.1
      port: 65432
```

`kv_role` is one of `kv_producer` (store only), `kv_consumer` (load only), or
`kv_both`. An unregistered connector name, a missing role, or a malformed
document fails the load with an explicit error rather than silently running
without the cache.

#### Legacy `options:` list

Earlier versions configured this backend through the flat `options:` list, and
those configs keep working. Every key in the table above is still read from
there in `key:value` form, and `engine_args` wins on any key set in both:

```yaml
options:
  - max_num_seqs:32
  - enable_prefix_caching:true
```

New configs should prefer `engine_args:`, which is the only place the nested
`speculative_config` / `kv_transfer_config` documents can be written naturally
rather than as a single-line JSON string.

### Transformers

[Transformers](https://huggingface.co/docs/transformers/index) is a State-of-the-art Machine Learning library for PyTorch, TensorFlow, and JAX.

LocalAI has a built-in integration with Transformers, and it can be used to run models.

This is an extra backend - in the container images (the `extra` images already contains python dependencies for Transformers) is already available and there is nothing to do for the setup.

#### Setup

Create a YAML file for the model you want to use with `transformers`.

To setup a model, you need to just specify the model name in the YAML config file:
```yaml
name: transformers
backend: transformers
parameters:
    model: "facebook/opt-125m"
type: AutoModelForCausalLM
quantization: bnb_4bit # One of: bnb_8bit, bnb_4bit, xpu_4bit, xpu_8bit (optional)
```

The backend will automatically download the required files in order to run the model.

#### Parameters

##### Type

| Type | Description |
| --- | --- |
| `AutoModelForCausalLM` | `AutoModelForCausalLM` is a model that can be used to generate sequences. Use it for NVIDIA CUDA and Intel GPU with Intel Extensions for Pytorch acceleration |
| `OVModelForCausalLM` | for Intel CPU/GPU/NPU OpenVINO Text Generation models |
| `OVModelForFeatureExtraction` | for Intel CPU/GPU/NPU OpenVINO Embedding acceleration |
| N/A | Defaults to `AutoModel` |

- `OVModelForCausalLM` requires OpenVINO IR [Text Generation](https://huggingface.co/models?library=openvino&pipeline_tag=text-generation) models from Hugging face
- `OVModelForFeatureExtraction` works with any Safetensors Transformer [Feature Extraction](https://huggingface.co/models?pipeline_tag=feature-extraction&library=transformers,safetensors) model from Huggingface (Embedding Model)

Please note that streaming is currently not implemented in `AutoModelForCausalLM` for Intel GPU.
AMD GPU support is not implemented.
Although AMD CPU is not officially supported by OpenVINO there are reports that it works: YMMV.

##### Embeddings
Use `embeddings: true` if the model is an embedding model

##### Inference device selection
Transformer backend tries to automatically select the best device for inference, anyway you can override the decision manually overriding with the `main_gpu` parameter.

| Inference Engine | Applicable Values |
| --- | --- |
| CUDA | `cuda`, `cuda.X` where X is the GPU device like in `nvidia-smi -L` output |
| OpenVINO | Any applicable value from [Inference Modes](https://docs.openvino.ai/2024/openvino-workflow/running-inference/inference-devices-and-modes.html) like `AUTO`,`CPU`,`GPU`,`NPU`,`MULTI`,`HETERO` |

Example for CUDA:
`main_gpu: cuda.0`

Example for OpenVINO:
`main_gpu: AUTO:-CPU`

This parameter applies to both Text Generation and Feature Extraction (i.e. Embeddings) models.

##### Inference Precision
Transformer backend automatically select the fastest applicable inference precision according to the device support.
CUDA backend can manually enable *bfloat16* if your hardware support it with the following parameter:

`f16: true`

##### Quantization

| Quantization | Description |
| --- | --- |
| `bnb_8bit` | 8-bit quantization |
| `bnb_4bit` | 4-bit quantization |
| `xpu_8bit` | 8-bit quantization for Intel XPUs |
| `xpu_4bit` | 4-bit quantization for Intel XPUs |

##### Trust Remote Code
Some models like Microsoft Phi-3 requires external code than what is provided by the transformer library.
By default it is disabled for security.
It can be manually enabled with:
`trust_remote_code: true`

##### Maximum Context Size
Maximum context size in bytes can be specified with the parameter: `context_size`. Do not use values higher than what your model support.

Usage example:
`context_size: 8192`

##### Auto Prompt Template
Usually chat template is defined by the model author in the `tokenizer_config.json` file.
To enable it use the `use_tokenizer_template: true` parameter in the `template` section.

Usage example:
```
template:
  use_tokenizer_template: true
```

##### Custom Stop Words
Stopwords are usually defined in `tokenizer_config.json` file.
They can be overridden with the `stopwords` parameter in case of need like in llama3-Instruct model.

Usage example:
```
stopwords:
- "<|eot_id|>"
- "<|end_of_text|>"
```

#### Usage

Use the `completions` endpoint by specifying the `transformers` model:
```
curl http://localhost:8080/v1/completions -H "Content-Type: application/json" -d '{   
   "model": "transformers",
   "prompt": "Hello, my name is",
   "temperature": 0.1, "top_p": 0.1
 }'
```

#### Examples

##### OpenVINO

A model configuration file for openvion and starling model:

```yaml
name: starling-openvino
backend: transformers
parameters:
  model: fakezeta/Starling-LM-7B-beta-openvino-int8
context_size: 8192
threads: 6
f16: true
type: OVModelForCausalLM
stopwords:
- <|end_of_turn|>
- <|endoftext|>
prompt_cache_path: "cache"
prompt_cache_all: true
template:
  chat_message: |
    {{if eq .RoleName "system"}}{{.Content}}<|end_of_turn|>{{end}}{{if eq .RoleName "assistant"}}<|end_of_turn|>GPT4 Correct Assistant: {{.Content}}<|end_of_turn|>{{end}}{{if eq .RoleName "user"}}GPT4 Correct User: {{.Content}}{{end}}

  chat: |
    {{.Input}}<|end_of_turn|>GPT4 Correct Assistant:

  completion: |
    {{.Input}}
```
