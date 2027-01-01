"""Basalt's own prompt and reply code, for the LocalAI basalt backend.

The backend runs this file with Basalt's Python modules on the path and talks
to it in JSON lines over stdin and stdout. It renders a chat request with the
model's template and tokenizer, works out the engine's sampling keys, and
turns the generated ids back into reasoning, content and tool calls, all with
the code of Basalt's own server (serve/), so every model family Basalt's
server reads is read the same way here.

Usage: python3 basalt_helper.py <basalt_root> <model.basalt>

Requests (one JSON object per line, answered by one line):
  {"op": "start", "info": {...}, "slots": N}   the engine's INFO facts, once it runs
  {"op": "encode", "text": "...", "special": bool}
  {"op": "prompt", "request": {...}, "raw": bool}
        an OpenAI chat request (raw: request.prompt is a finished prompt).
        Answers ids, thinking, max_new, keys (the engine's k=v words) and a
        session id with the events of the text the prompt ends with.
  {"op": "feed", "sid": N, "ids": [...]}        events, and "stop" when a stop
        token or stop string ended the reply
  {"op": "finish", "sid": N, "reason": "stop"|"length"|"cancel"|...}
  {"op": "drop", "sid": N}

Every answer has "ok"; a refused request has "error" and "bad_request".
"""
from __future__ import annotations

import base64
import json
import sys
import traceback


def main() -> int:
    root, model = sys.argv[1], sys.argv[2]
    sys.path.insert(0, root)
    sys.path.insert(0, root + "/tools")
    out = sys.stdout
    sys.stdout = sys.stderr                     # Basalt's prints go to the log, not to the protocol

    def say(obj):
        out.write(json.dumps(obj, ensure_ascii=False) + "\n")
        out.flush()

    try:
        h = Helper(model)
    except Exception as e:                       # noqa: BLE001 - reported to the backend
        say({"ok": False, "error": f"{type(e).__name__}: {e}"})
        return 1
    say({"ok": True, **h.hello()})
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
            say({"ok": True, **getattr(h, "op_" + req["op"])(req)})
        except (ValueError, TypeError, KeyError) as e:
            ans = {"ok": False, "bad_request": True, "error": str(e) or type(e).__name__}
            if hasattr(e, "prompt") and hasattr(e, "context"):     # serve.prompt.ContextOverflow
                ans["context_overflow"] = {"prompt": e.prompt, "context": e.context}
            say(ans)
        except Exception as e:                   # noqa: BLE001
            traceback.print_exc()
            say({"ok": False, "error": f"{type(e).__name__}: {e}"})
    return 0


class StubEngine:
    """What the Service reads of its engine before a generation: the context, the INFO facts and the slot count. The
    backend drives the real engine itself."""

    takes_text = False                           # the helper tokenizes, so the backend can count and check the prompt
    starting = False

    def __init__(self):
        self.max_context = 0
        self.known_ctx = 0
        self.info = {}
        self.batch = 0


class Session:
    def __init__(self, parser, detok, stops, capped_finish):
        self.parser, self.detok, self.stops, self.capped_finish = parser, detok, stops, capped_finish
        self.ended = False


class Helper:
    def __init__(self, model):
        from model_file import ModelFile
        from serve.engine import modelfile
        from serve.models import chat_protocol, dialect_for
        from serve.server import tokenizer_of
        from serve.service import Service
        from serve.util.lazy import Lazy

        mf = ModelFile(model)
        meta = json.loads(mf.read("meta"))
        kv = meta.get("gguf_kv") or {}
        files = modelfile.tokenizer_files(mf)
        self.arch = kv.get("general.architecture")
        self.tok = tokenizer_of(files)
        if "chat_template.jinja" in files:
            template = files["chat_template.jinja"].decode("utf-8")
        else:
            import pathlib
            template = (pathlib.Path(root_of(modelfile)) / "serve/chat_template.jinja").read_text(encoding="utf-8")
        self.dialect = dialect_for(self.arch, template, chat_protocol(kv))
        self.engine = StubEngine()
        dialect = self.dialect
        self.svc = Service(self.engine, self.tok, Lazy(lambda: dialect.template(template)),
                           model_name=meta.get("name") or "basalt",
                           sampling_defaults=modelfile.sampling_defaults(meta),
                           fit_max_tokens=True, grammar=False, grammar_engine=False, dialect=self.dialect)
        self.sessions: dict[int, Session] = {}
        self.next_sid = 0

    def hello(self) -> dict:
        vocab = []
        for i in range(len(self.tok.tokens)):
            try:
                b = self.tok.token_bytes(i)
            except Exception:                    # noqa: BLE001 - an id with no text
                b = b""
            vocab.append(base64.b64encode(b).decode("ascii"))
        return {"arch": self.arch, "dialect": self.dialect.name, "vocab": vocab,
                "stop_ids": sorted(self.svc.stop_ids)}

    def op_start(self, req) -> dict:
        info = {k: _number(v) for k, v in (req.get("info") or {}).items()}
        ctx = int(req.get("context") or 0)
        info["context"] = ctx
        self.engine.info, self.engine.max_context, self.engine.known_ctx = info, ctx, ctx
        self.engine.batch = int(req.get("slots") or 0)
        # with an engine started with --grammar, tool and JSON requests get Basalt's grammar, as its server does
        self.svc.grammar = self.svc.grammar_engine = bool(req.get("grammar"))
        return {}

    def op_encode(self, req) -> dict:
        return {"ids": self.tok.encode(req["text"], parse_special=bool(req.get("special")))}

    def op_prompt(self, req) -> dict:
        from serve.api.grammar import REQUEST_KEY as GRAMMAR_KEY
        from serve.api.logit_bias import REQUEST_KEY as BIAS_KEY, checked as checked_bias
        from serve.api.logprobs import REQUEST_KEY as LOGPROBS_KEY, checked as checked_logprobs
        from serve.config import checked_sampling
        from serve.engine.process import ProcessEngine
        from serve.util.text import StopMatcher, stop_strings

        svc, dialect = self.svc, self.dialect
        r = dict(req["request"])
        checked_sampling(r)
        stops = stop_strings(r)
        max_new = r.get("max_tokens") or None
        if req.get("raw"):
            # a finished prompt (LocalAI's own template): no tools, no thinking unless the prompt opens it
            ids = self.tok.encode(r.get("prompt") or "", parse_special=True)
            ids, thinking, max_new = svc._fit(ids, {}, max_new)
            thinking, tools, force = False, None, None
        else:
            messages, tools, kw = dialect.openai_to_messages(r)
            prompt_tools, tools, force = svc.chat_tools(r.get("tool_choice"), tools, r.get("tools"))
            kw.update(dialect.format_kwargs(r.get("response_format")))
            r[GRAMMAR_KEY] = svc.grammar_for(tools, r.get("tool_choice"), r.get("tools"), r.get("response_format"),
                                             r.get("parallel_tool_calls") is not False)
            ids, thinking, max_new = svc.prepare(messages, prompt_tools, kw, max_new, force=force)
        r[LOGPROBS_KEY] = checked_logprobs(r)
        r[BIAS_KEY] = checked_bias(r, self.engine)
        sampling = self._sampling(r, thinking, tools, force)
        keys = ProcessEngine.sampling_keys(sampling)

        spec = sampling.get(GRAMMAR_KEY)
        parser = dialect.parser_for_prompt(ids, self.tok, thinking, tools, stream_tools=True, grammar=spec)
        if force and hasattr(parser, "set_forced_opening"):
            parser.set_forced_opening(force)
        parallel = r.get("parallel_tool_calls") is not False
        dialect.configure_tool_calls(parser, force, parallel=parallel)
        from serve.frontend import OutputParser
        from serve.util.text import Detokenizer
        capped = isinstance(parser, OutputParser) or dialect.capped_finish
        s = Session(parser, Detokenizer(self.tok, svc.marks), StopMatcher(stops) if stops else None, capped)
        opening = []
        if force and not thinking:
            # the prompt ends with the forced call's opening: the parser reads it as if the model wrote it
            opening = self._cut(s, parser.feed(svc.as_written(dialect.nothink_lead + force)))
        self.next_sid += 1
        self.sessions[self.next_sid] = s
        return {"sid": self.next_sid, "ids": list(ids), "thinking": bool(thinking), "max_new": int(max_new),
                "keys": keys.strip(), "events": opening}

    def _sampling(self, r, thinking, tools, force) -> dict:
        """The sampling Service.run sends: the grammar guard that holds a reply out of thinking, the model's
        defaults, and the tag that ends thinking when it runs at a temperature of its own."""
        from serve.api.grammar import REQUEST_KEY as GRAMMAR_KEY
        svc, dialect = self.svc, self.dialect
        spec = r.get(GRAMMAR_KEY)
        if not thinking and svc.grammar_engine and (dialect.thinks_in_blocks or (
                (dialect.grammar_bans_thinking or (force and dialect.closes_message_for_call))
                and isinstance(spec, dict))):
            r = {**r, GRAMMAR_KEY: dict(spec if isinstance(spec, dict) else {"kind": "text", "calls": bool(tools)},
                                        think=False)}
        sampling = dict(svc.with_defaults(r))
        if thinking and sampling.get("thinking_temperature") is not None:
            if sampling.get("think_close") is None:
                sampling["think_close"] = svc.think_close_id()
            if sampling.get("think_close_seq") is None:
                seq = svc.think_close_seq()
                if 1 < len(seq) <= 4:
                    sampling["think_close_seq"] = ",".join(str(i) for i in seq)
        return sampling

    def _cut(self, s: Session, evs) -> list:
        """The events as JSON, the answer text cut at a stop string."""
        from serve.tool_calls import Event
        if s.stops is not None:
            kept = []
            for ev in evs:
                if s.stops.hit is not None:
                    break
                if ev.kind == "content":
                    text = s.stops.push(ev.text or "")
                    if text:
                        kept.append(Event("content", text))
                    continue
                held = s.stops.flush()
                if held:
                    kept.append(Event("content", held))
                kept.append(ev)
            evs = kept
        return [_event(ev) for ev in evs]

    def op_feed(self, req) -> dict:
        s = self.sessions[req["sid"]]
        stop_ids = self.svc.stop_ids
        evs = []
        for t in req["ids"]:
            if s.ended:
                break
            if t in stop_ids:
                s.ended = True
                return {"events": evs, "stop": True}
            text = s.detok.push(t)
            if text:
                evs += self._cut(s, s.parser.feed(text))
            if s.stops is not None and s.stops.hit is not None:
                s.ended = True
                return {"events": evs, "stop": True}
        return {"events": evs, "stop": False}

    def op_finish(self, req) -> dict:
        s = self.sessions.pop(req["sid"])
        evs = []
        if not s.ended:
            tail = s.detok.inc.decode(b"", final=True) if s.detok.inc is not None else ""
            if tail:
                evs += self._cut(s, s.parser.feed(tail))
        reason = req.get("reason") or "stop"
        if (reason == "length" and s.capped_finish) or (reason == "cancel" and self.dialect.cancel_capped_finish):
            last = s.parser.finish(capped=True)
        else:
            last = s.parser.finish()
        evs += self._cut(s, last)
        if s.stops is not None and s.stops.hit is None:
            held = s.stops.flush()
            if held:
                evs.append({"kind": "content", "text": held})
        return {"events": evs}

    def op_drop(self, req) -> dict:
        self.sessions.pop(req["sid"], None)
        return {}


def _event(ev) -> dict:
    d = {"kind": ev.kind, "text": ev.text or ""}
    call = getattr(ev, "call", None)
    if call is not None:
        d["call"] = {"id": call.id, "name": call.name, "arguments": call.arguments}
    return d


def _number(v):
    if isinstance(v, (int, float)):
        return v
    try:
        return int(v)
    except (TypeError, ValueError):
        try:
            return float(v)
        except (TypeError, ValueError):
            return v


def root_of(module) -> str:
    import pathlib
    return str(pathlib.Path(module.__file__).resolve().parents[2])


if __name__ == "__main__":
    sys.exit(main())
