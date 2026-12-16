+++
disableToc = false
title = "Image understanding"
weight = 10
aliases = ["/features/gpt-vision/"]
+++

LocalAI supports understanding images by using [LLaVA](https://llava.hliu.cc/), and implements the [GPT Vision API](https://platform.openai.com/docs/guides/vision) from OpenAI.

## Usage

OpenAI docs: https://platform.openai.com/docs/guides/vision

First install a vision-capable model from the gallery (the examples below use `moondream2-20250414`, a small vision model):

```bash
local-ai run moondream2-20250414
```

To let LocalAI understand and reply with what sees in the image, use the `/v1/chat/completions` endpoint, for example with curl:

```bash
curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{
     "model": "moondream2-20250414",
     "messages": [{"role": "user", "content": [{"type":"text", "text": "What is in the image?"}, {"type": "image_url", "image_url": {"url": "https://upload.wikimedia.org/wikipedia/commons/thumb/d/dd/Gfp-wisconsin-madison-the-nature-boardwalk.jpg/2560px-Gfp-wisconsin-madison-the-nature-boardwalk.jpg" }}], "temperature": 0.9}]}'
```

Grammars and function tools can be used as well in conjunction with vision APIs:

```bash
 curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{
     "model": "moondream2-20250414", "grammar": "root ::= (\"yes\" | \"no\")",
     "messages": [{"role": "user", "content": [{"type":"text", "text": "Is there some grass in the image?"}, {"type": "image_url", "image_url": {"url": "https://upload.wikimedia.org/wikipedia/commons/thumb/d/dd/Gfp-wisconsin-madison-the-nature-boardwalk.jpg/2560px-Gfp-wisconsin-madison-the-nature-boardwalk.jpg" }}], "temperature": 0.9}]}'
```

An image can also be a data URI (`data:image/png;base64,<data>`). A chat completion with an image, a video or an audio clip whose data is not valid base64 is refused with a 400. The Responses and realtime APIs skip such an item and log it.

### Several images in a conversation

By default the llama.cpp backend gets all the images of a conversation together, at the end of the last user message. A model can then mix up which image belongs to which message or tool call.

With `inline_media:true` each image goes in the message it belongs to, including the result of a tool:

```yaml
name: my-vision-model
backend: llama-cpp
parameters:
  model: model.gguf
mmproj: mmproj.gguf
template:
  use_tokenizer_template: true
options:
  - inline_media:true
```

The option is off by default because the chat template of the model must accept images in those messages; for images in tool results, also in messages with the `tool` role. It needs `use_tokenizer_template: true` and a `llama-cpp` backend of the same LocalAI version or newer.

### Setup

Install a vision-capable model from the gallery, either from the **Models** page in the web UI or from the CLI:

```bash
local-ai run moondream2-20250414
```

Other vision models are available in the gallery (for example `smolvlm-instruct` and `smolvlm2-2.2b-instruct`). Browse them on the **Models** page or see the {{% relref "/models" %}}.