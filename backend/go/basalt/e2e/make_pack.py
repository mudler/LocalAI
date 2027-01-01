"""Write a tiny synthetic Basalt model file (no weights) for the backend tests.

The file holds what the backend's helper reads: the meta section (the
architecture, here Qwen 3.5's, so Basalt's Qwen dialect reads the replies) and
the tokenizer sections. The vocabulary is the 256 byte-level tokens, "hi" (the
only merge) and the Qwen control tokens, so almost every byte of a text is one
token. The chat template renders the tool list into the system turn, which lets
the stub engine see it.

Usage: python3 make_pack.py <basalt_root> <out.basalt>
"""
import json
import sys

TEMPLATE = """{%- if tools %}<|im_start|>system
# Tools
{{ tools | tojson }}<|im_end|>
{% endif -%}
{%- for m in messages %}<|im_start|>{{ m.role }}
{{ m.content }}<|im_end|>
{% endfor -%}
{%- if add_generation_prompt %}<|im_start|>assistant
{%- if enable_thinking is defined and enable_thinking is false %}
<think>

</think>

{% else %}
{% endif -%}
{% endif -%}"""

CONTROLS = ["<|im_start|>", "<|im_end|>", "<|endoftext|>", "<think>", "</think>", "<tool_call>", "</tool_call>"]


def byte_chars():
    # GPT-2 byte-to-unicode table: printable bytes map to themselves.
    keep = list(range(33, 127)) + list(range(161, 173)) + list(range(174, 256))
    table, extra = {}, 0
    for b in range(256):
        if b in keep:
            table[b] = chr(b)
        else:
            table[b] = chr(256 + extra)
            extra += 1
    return table


def main(root, out):
    sys.path.insert(0, root + "/tools")
    from model_file import ModelWriter

    table = byte_chars()
    tokens = [table[b] for b in range(256)] + ["hi"] + CONTROLS
    types = [1] * 257 + [3] * len(CONTROLS)
    meta = {"name": "basalt-e2e", "gguf_kv": {"general.architecture": "qwen35", "tokenizer.ggml.pre": "qwen35"}}
    w = ModelWriter(out)
    w.add_bytes("meta", json.dumps(meta).encode())
    w.add_bytes("tokenizer/vocab.json", json.dumps({t: i for i, t in enumerate(tokens)}).encode())
    w.add_bytes("tokenizer/merges.txt", b"h i")   # one merge: the loader refuses an empty list
    w.add_bytes("tokenizer/token_type.json", json.dumps(types).encode())
    w.add_bytes("tokenizer/tokenizer.json", json.dumps({"pre": "qwen35"}).encode())
    w.add_bytes("tokenizer/chat_template.jinja", TEMPLATE.encode())
    w.close()


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], sys.argv[2])
