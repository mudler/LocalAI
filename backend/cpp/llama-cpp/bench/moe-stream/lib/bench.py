#!/usr/bin/env python3
"""One measurement of the MoE streaming benchmark against an OpenAI-compatible server.

Standard library only, Python 3.8 or newer. Prints one JSON object.

Cases (the decode cases follow the protocol the parity numbers use):
  short      a short question, then N generated tokens
  story      a story request, then N generated tokens
  doc6k      a document of about 6K tokens and a question, then N generated tokens
  prefill4k  a prompt of about 4K tokens and one generated token (prompt speed, TTFT)
  warmup     a short request of 8 tokens, not reported

Each request is greedy (temperature 0, seed 1). The client asks the server to
ignore end-of-sequence tokens, so a server that honours it generates exactly N
tokens; the token count in the result is what the server reports.
"""

import argparse
import hashlib
import json
import random
import sys
import time
import urllib.error
import urllib.request

WORDS = (
    "system cache layer expert router token memory budget read write disk page "
    "batch thread queue latency bandwidth model weight table index block file "
    "request reply client server node device kernel buffer slot policy entry "
    "result report window prefix context sample value range limit count error"
).split()
VERBS = "reads writes keeps moves checks drops fills loads sends counts selects routes".split()
ADJ = "small large cold warm stale hot fixed shared local remote first last".split()


def document(n_words, seed):
    """A deterministic technical text of about n_words words."""
    rng = random.Random(seed)
    out, words = [], 0
    section = 1
    while words < n_words:
        out.append("Section %d. The %s %s." % (section, rng.choice(ADJ), rng.choice(WORDS)))
        for _ in range(rng.randint(5, 9)):
            s = "The %s %s %s the %s %s when the %s %s is %s." % (
                rng.choice(ADJ), rng.choice(WORDS), rng.choice(VERBS), rng.choice(ADJ),
                rng.choice(WORDS), rng.choice(WORDS), rng.choice(WORDS), rng.choice(ADJ))
            out.append(s)
            words += len(s.split())
        out.append("\n")
        section += 1
    return " ".join(out)


def prompt_for(case, words_per_token):
    if case == "warmup":
        return "Say hello.", 8
    if case == "short":
        return "What is the capital of France? Explain the history of the city in detail.", None
    if case == "story":
        return "Write a long story about a lighthouse keeper who finds a message in a bottle.", None
    if case == "doc6k":
        doc = document(int(6000 * words_per_token), seed=6)
        return doc + "\n\nSummarize the document above in detail, section by section.", None
    if case == "prefill4k":
        doc = document(int(4000 * words_per_token), seed=4)
        return doc + "\n\nWhat is the first section about?", 1
    raise SystemExit("unknown case " + case)


def run(args):
    text, n_fixed = prompt_for(args.case, args.words_per_token)
    n_predict = n_fixed if n_fixed is not None else args.n_predict
    body = {
        "model": args.model,
        "max_tokens": n_predict,
        "temperature": 0,
        "seed": 1,
        "stream": True,
        "stream_options": {"include_usage": True},
    }
    if args.ignore_eos:
        body["ignore_eos"] = True
    if args.no_cache_prompt:
        body["cache_prompt"] = False
    if args.endpoint == "chat":
        url = args.url.rstrip("/") + "/v1/chat/completions"
        body["messages"] = [{"role": "user", "content": text}]
        if args.no_think:
            body["chat_template_kwargs"] = {"enable_thinking": False}
    else:
        url = args.url.rstrip("/") + "/v1/completions"
        body["prompt"] = text
    for kv in args.extra or []:
        k, v = kv.split("=", 1)
        body[k] = json.loads(v)

    req = urllib.request.Request(url, data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    res = {"case": args.case, "n_predict": n_predict, "endpoint": args.endpoint, "ok": False}
    t0 = time.monotonic()
    t_first = None
    t_last = None
    n_chunks = 0
    pieces = []
    usage = None
    timings = None
    stream_error = None
    try:
        with urllib.request.urlopen(req, timeout=args.timeout) as r:
            for raw in r:
                line = raw.decode("utf-8", "replace").strip()
                if not line.startswith("data:"):
                    continue
                data = line[5:].strip()
                if data == "[DONE]":
                    break
                try:
                    ev = json.loads(data)
                except ValueError:
                    continue
                now = time.monotonic()
                if ev.get("error"):
                    stream_error = ev["error"]
                if ev.get("usage"):
                    usage = ev["usage"]
                if ev.get("timings"):
                    timings = ev["timings"]
                for ch in ev.get("choices") or []:
                    piece = ""
                    if "delta" in ch:
                        d = ch["delta"] or {}
                        # content, reasoning_content or reasoning, whichever the server uses
                        piece = "".join(v for k, v in d.items() if k != "role" and isinstance(v, str))
                    else:
                        piece = ch.get("text") or ""
                    if piece:
                        if t_first is None:
                            t_first = now
                        t_last = now
                        n_chunks += 1
                        pieces.append(piece)
        t_end = time.monotonic()
    except (urllib.error.URLError, OSError) as e:
        res["error"] = str(e)
        res["wall_s"] = time.monotonic() - t0
        return res

    out = "".join(pieces)
    res["ok"] = stream_error is None and n_chunks > 0
    if stream_error is not None:
        res["error"] = stream_error if isinstance(stream_error, str) else json.dumps(stream_error)
    elif n_chunks == 0:
        res["error"] = "no tokens in the stream"
    res["wall_s"] = t_end - t0
    res["ttft_s"] = (t_first if t_first is not None else t_end) - t0
    res["chunks"] = n_chunks
    res["output_sha256"] = hashlib.sha256(out.encode()).hexdigest()
    res["output_head"] = out[:120]
    if usage:
        res["prompt_tokens"] = usage.get("prompt_tokens")
        res["completion_tokens"] = usage.get("completion_tokens")
    n_gen = res.get("completion_tokens") or n_chunks
    if t_first is not None and t_last is not None and n_gen > 1 and t_last > t_first:
        # tokens after the first one, over the time between the first and the last chunk
        res["decode_tps"] = (n_gen - 1) / (t_last - t_first)
    if res.get("prompt_tokens") and res["ttft_s"] > 0:
        res["prefill_tps"] = res["prompt_tokens"] / res["ttft_s"]
    if timings:
        res["server_prompt_tps"] = timings.get("prompt_per_second")
        res["server_decode_tps"] = timings.get("predicted_per_second")
        res["server_prompt_n"] = timings.get("prompt_n")
        res["server_predicted_n"] = timings.get("predicted_n")
    return res


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--url", required=True, help="server base URL, for example http://127.0.0.1:8080")
    ap.add_argument("--case", required=True, choices=["warmup", "short", "story", "doc6k", "prefill4k"])
    ap.add_argument("--model", default="model")
    ap.add_argument("--endpoint", choices=["chat", "completions"], default="chat")
    ap.add_argument("--n-predict", type=int, default=200)
    ap.add_argument("--words-per-token", type=float, default=0.83,
                    help="words per token of the model's tokenizer, to size the documents")
    ap.add_argument("--ignore-eos", action="store_true")
    ap.add_argument("--no-cache-prompt", action="store_true")
    ap.add_argument("--no-think", action="store_true", help="send chat_template_kwargs enable_thinking=false")
    ap.add_argument("--extra", action="append", help="extra body field, key=json")
    ap.add_argument("--timeout", type=float, default=3600)
    args = ap.parse_args()
    json.dump(run(args), sys.stdout)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
