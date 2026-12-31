#!/usr/bin/env python3
"""A stand-in for `basalt --serve` for the backend tests.

It speaks the engine's line protocol (see engine.go), solo (GEN) and in batch
slots (BGEN, with --max-running N above 1), and needs no model or GPU. It reads
the synthetic model file of make_pack.py, whose ids 0..255 are the bytes, so it
can decode the prompt and spell its answer:

  * a chat prompt (it ends with the assistant turn) -> a short thinking block first
  * the prompt lists the get_weather tool           -> a Qwen-style tool call
  * the prompt asks for the secret word             -> a sentence that repeats the word
  * anything else                                   -> a short plain answer

Each answer ends with <|im_end|>. Slot tokens go out two per BT line, as a
draft window would.

Usage: stub_engine.py --serve --model <file> [--max-context N] [--max-running N] [other flags are ignored]
"""
import sys
import threading
import time

IM_START, IM_END, THINK_END, CALL_START, CALL_END = 257, 258, 261, 262, 263
VOCAB = 264
TOOL_CALL = "\n<function=get_weather>\n<parameter=location>\nParis, France\n</parameter>\n</function>\n"
ANSWER = "Paris is the capital of France and its largest city."


def encode(text):
    return list(text.encode("utf-8"))


def reply_for(ids):
    prompt = bytes(i for i in ids if i < 256).decode("utf-8", "replace")
    chat = IM_START in ids and prompt.rstrip().endswith("assistant")
    out = (encode("Let me think.") + [THINK_END] + encode("\n\n")) if chat else []
    if "get_weather" in prompt:
        out += [CALL_START] + encode(TOOL_CALL) + [CALL_END]
    elif "secret word is" in prompt:
        out += encode(" PLATYPUS.")
    else:
        out += encode(ANSWER)
    return out + [IM_END]


def main():
    args = sys.argv[1:]
    ctx, slots = 4096, 1
    for i, a in enumerate(args):
        if a == "--max-context":
            ctx = int(args[i + 1])
        elif a == "--max-running":
            slots = int(args[i + 1])
    lock = threading.Lock()

    def say(line):
        with lock:
            sys.stdout.write(line + "\n")
            sys.stdout.flush()

    stop = threading.Event()
    bstop = [threading.Event() for _ in range(max(slots, 1))]
    busy = [False] * max(slots, 1)
    info = f"INFO engine=stub logit_bias={VOCAB} context={ctx}"
    if slots > 1:
        info += f" batch_slots={slots}"
    say(info)
    say(f"READY {ctx} stop")

    def parse(fields):
        max_new = int(fields[0])
        keys = dict(f.split("=", 1) for f in fields[1:-1] if "=" in f)
        ids = [int(x) for x in fields[-1].split(",") if x]
        return max_new, keys, ids

    def lp_lines(prefix, tok, k):
        alts = " ".join(f"{(tok + a) % VOCAB}:-{0.5 + a}" for a in range(k))
        return f"{prefix} {tok} -0.5 {alts}".strip()

    def slot_run(slot, rest, max_new, k):
        n, finish = 1, "length"
        i = 0
        while i < len(rest) and n < max_new:
            time.sleep(0.002)
            if bstop[slot].is_set():
                finish = "cancel"
                break
            window = rest[i:i + min(2, max_new - n)]
            i += len(window)
            for t in window:
                if k >= 0:
                    say(lp_lines(f"BP {slot}", t, k))
            say(f"BT {slot} " + " ".join(str(t) for t in window))
            n += len(window)
            if IM_END in window:
                finish = "stop"
                break
        say(f"BDONE {slot} {n} {finish} 1.0 0 0 1")
        busy[slot] = False

    for raw in sys.stdin:
        f = raw.split()
        if not f:
            continue
        cmd = f[0]
        if cmd == "QUIT":
            return 0
        if cmd == "STOP":
            stop.set()
            continue
        if cmd == "BSTOP":
            bstop[int(f[1])].set()
            continue
        if cmd not in ("GEN", "BGEN"):
            say(f"ERR unknown command {cmd}")
            continue
        slot = None
        if cmd == "BGEN":
            slot = int(f[1])
            if slots <= 1 or slot >= slots or busy[slot]:
                say(f"ERR BGEN: no such free slot {slot}")
                continue
            f = f[1:]
        max_new, keys, ids = parse(f[1:])
        if len(ids) + 1 > ctx:
            say(f"ERR context_overflow prompt={len(ids)} context={ctx}: the prompt does not fit")
            continue
        k = int(keys["logprobs"]) if "logprobs" in keys else -1
        out = reply_for(ids)
        stop.clear()
        say(f"PP {len(ids)} {len(ids)} 1.0 1000.0")
        if slot is None:
            n, finish = 0, "length"
            for t in out:
                if n >= max_new:
                    break
                if stop.is_set():
                    finish = "cancel"
                    break
                if k >= 0:
                    say(lp_lines("P", t, k))
                say(f"T {t}")
                n += 1
                if t == IM_END:
                    finish = "stop"
                    break
            say(f"DONE {n} {len(ids)} 1.0 1.0 {finish} 0 0 0")
            continue
        # a slot: the first token comes with the admission, the rest in the slot
        if k >= 0:
            say(lp_lines("P", out[0], k))
        say(f"T {out[0]}")
        say(f"DONE 1 {len(ids)} 1.0 0.0 length 0 0 0")
        if max_new <= 1 or out[0] == IM_END:
            say(f"BADM {slot} 0")
            continue
        busy[slot] = True
        bstop[slot].clear()
        say(f"BADM {slot} 1")
        threading.Thread(target=slot_run, args=(slot, out[1:], max_new, k), daemon=True).start()
    return 0


if __name__ == "__main__":
    sys.exit(main())
