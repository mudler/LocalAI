// SPDX-License-Identifier: MIT
#include "sophon_dialogue.h"

#include <atomic>
#include <iostream>

using namespace sophon;

static void check(bool ok, const char * message) {
    if (!ok) {
        throw std::runtime_error(message);
    }
}

int main() {
    Dialogue d;
    d.instructions = "Use short sentences.";
    std::string spoken;
    auto speak = [&](const std::string & text) { spoken += text; return true; };
    auto no_tool = [](const ToolCall &) { throw std::runtime_error("unexpected tool"); };
    auto active = [] { return false; };
    std::vector<float> audio(128001, 0.5f);
    d.hear(audio);
    int clauses = 0;
    std::promise<void> closed;
    auto ready = closed.get_future();
    auto brain = [&](const Request & r, auto token) -> Completion {
        auto & p = r.prompt;
        check(p.audio.size() == 2 && p.audio[0].size() == 128000 && p.audio[1].size() == 2560 &&
              p.audio[1][0] == 0.5f && p.audio[1][1] == 0, "window padding");
        check(p.text.find("<|audio|><|audio|><|im_end|>") != std::string::npos, "media order");
        if (r.slot == 1) {
            check(p.text.find("Use short") == std::string::npos, "no voice prompt in thinker");
            check(token("private") && !token("</think>"), "stop thinker on close");
            closed.set_value();
            return {"private</think>", false};
        }
        check(ready.wait_for(std::chrono::seconds(2)) == std::future_status::ready, "thinker started");
        check(p.text.find("Use short") != std::string::npos, "voice prompt");
        check(r.max_tokens <= 60 && !r.stops.empty(), "clause bounds");
        if (clauses++ == 0) {
            return {"Hello,", false};
        }
        check(spoken == "Hello,", "first clause streams before the next");
        check(p.text.find("</think>\n\nHello,") != std::string::npos, "prefill");
        return {" world!", true};
    };
    check(d.reply(brain, speak, no_tool, active) && spoken == "Hello, world!", "spoken reply");
    d.type("lookup <|audio|>");
    d.tools = R"([{"type":"function","name":"lookup","parameters":{"required":["zip"],"properties":{"zip":{"type":"string"},"n":{"type":"integer"}}}}])";
    ToolCall call;
    auto tools = [&](const Request & r, auto) -> Completion {
        check(r.slot == 1 && r.prompt.text.find("<tools>") != std::string::npos, "tools on thinker");
        check(r.prompt.text.find("Hello, world!") != std::string::npos && r.prompt.audio.size() == 2, "audio history");
        check(r.prompt.text.find("private") == std::string::npos, "no thought history");
        return {"private</think>\n<tool_call>\n<function=lookup>\n<parameter=zip>\n12345\n</parameter>\n"
                "<parameter=n>3</parameter>\n</function>\n</tool_call>", true};
    };
    check(d.reply(tools, speak, [&](const ToolCall & t) { call = t; }, active), "call");
    check(call.name == "lookup" && !call.id.empty() && call.arguments == R"({"n":3,"zip":"12345"})", "typed arguments");
    check(spoken == "Hello, world!", "no tool speech");
    check(!d.tool_result("", "wrong") && !d.tool_result("wrong", "wrong"), "require matching call ID");
    check(d.tool_result(call.id, "Sunny") && !d.tool_result(call.id, "Sunny"), "one result");
    auto result = [](const Request & r, auto) -> Completion {
        check(r.prompt.text.find("<tool_response>\nSunny\n</tool_response>") != std::string::npos, "tool result");
        if (r.slot == 1) {
            return {"thought</think>Clear skies.", true};
        }
        check(r.prompt.text.find("Clear skies.") != std::string::npos, "thinker conclusion");
        return {"Sunny.", true};
    };
    check(d.reply(result, speak, no_tool, active) && spoken == "Hello, world!Sunny.", "resume");
    for (const std::string body : {
            R"({"name":"lookup","arguments":{"zip":"123","undeclared":1}})",
            R"({"name":"lookup","arguments":{"n":1}})",
            R"({"name":"lookup","arguments":{"zip":"123","n":"x"}})",
            R"({"name":"unknown","arguments":{}})",
            "<function=lookup><parameter=zip>12</function>",
            "{malformed"}) {
        d.type("test");
        bool rejected = false;
        try {
            d.reply([&](const Request &, auto) -> Completion {
                return {"</think><tool_call>" + body + "</tool_call>", true};
            }, speak, no_tool, active);
        } catch (const std::runtime_error & e) {
            rejected = std::string(e.what()) == "Invalid Sophon tool call";
        }
        check(rejected, "reject malformed or undeclared arguments");
    }
    d.type("test");
    auto json_call = [](const Request &, auto) -> Completion {
        return {R"(</think><tool_call>{"name":"lookup","arguments":{"zip":"123"}}</tool_call>)", true};
    };
    auto old_id = call.id;
    check(d.reply(json_call, speak, [&](const ToolCall & t) { call = t; }, active), "JSON call");
    check(!d.tool_result(old_id, "stale") && call.id != old_id, "previous call cannot satisfy next");
    d.reset();
    check(!d.tool_result(call.id, "stale"), "reset invalidates call");
    d.tools.clear();
    d.type("test");
    bool blocked = false;
    try {
        d.reply([](const Request & r, auto) -> Completion {
            return {r.slot ? "thought</think>" : "<thi", true};
        }, speak, no_tool, active);
    } catch (const std::runtime_error &) {
        blocked = true;
    }
    check(blocked, "partial reasoning tag must stay private");
    d.type("again");
    std::atomic<bool> cancel{false};
    auto interrupted = [&](const Request & r, auto token) -> Completion {
        check(r.prompt.audio.empty() && r.prompt.text.find("Sunny") == std::string::npos, "reset");
        if (!r.slot) {
            cancel = true;
        }
        token("partial");
        return {"partial", true};
    };
    check(!d.reply(interrupted, speak, no_tool, [&] { return cancel.load(); }), "interrupted");
    check(spoken == "Hello, world!Sunny.", "cancelled speech");
    d.reset();
    d.type("one");
    d.type("two");
    d.hear({0.25f});
    d.hear({0.75f});
    auto batch = [](const Request & r, auto) -> Completion {
        auto & p = r.prompt;
        check(p.text.find("<|im_start|>user\none<|im_end|>\n<|im_start|>user\ntwo<|im_end|>\n"
                          "<|im_start|>user\n<|audio|><|im_end|>\n<|im_start|>user\n<|audio|>") != p.text.npos,
              "consecutive inputs retain order");
        check(p.audio.size() == 2 && p.audio[0][0] == 0.25f && p.audio[1][0] == 0.75f, "ordered inputs");
        return {r.slot ? "thought</think>" : "batch", true};
    };
    check(!d.reply(batch, speak, no_tool, active, [] { return false; }), "voice delivery failed");
    d.type("after");
    check(d.reply([](const Request & r, auto) -> Completion {
        check(r.prompt.audio.empty() && r.prompt.text.find("batch") == std::string::npos, "failed delivery omitted");
        return {r.slot ? "thought</think>" : "ok", true};
    }, speak, no_tool, active), "subsequent response");
    bool bounded = false;
    try {
        for (int i = 0; i < 256; ++i) {
            d.type(std::string(4096, 'z'));
        }
    } catch (const std::invalid_argument &) {
        bounded = true;
    }
    check(bounded, "pending input bound");
    d.discard_pending();
    check(!d.reply(batch, speak, no_tool, active), "discard pending input");
    d.type("new");
    check(d.reply([](const Request & r, auto) -> Completion {
        check(r.prompt.text.find("after") != std::string::npos && r.prompt.text.find("zzzz") == std::string::npos,
              "discard preserves completed turns");
        return {r.slot ? "thought</think>" : "ok", true};
    }, speak, no_tool, active), "recovery after rejected batch");
    std::cout << "Sophon dialogue tests passed\n";
}
