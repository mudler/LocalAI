// SPDX-License-Identifier: MIT
//
// Check of patches/0011-gemma4-thinking-off-after-tool.patch against the Gemma 4
// chat template of the llama.cpp tree (models/templates/google-gemma-4-31B-it.jinja).
//
// With thinking off, the template closes an empty thought channel only when it
// opens a new model turn. After a tool result it adds no generation prompt, so
// the model opened the channel and its answer arrived as reasoning (LocalAI
// issue #13613). The patch closes the channel there too. This check renders a
// conversation that ends with a tool result, then parses an answer through the
// chat session of the server path, streamed piece by piece and in one piece.
//
// It links the llama.cpp common library and takes the template path as its
// first argument, so it runs under ctest (-DLLAMA_GRPC_BUILD_TESTS=ON) and in
// llg-template-check.sh, not in backend/cpp/run-unit-tests.sh.
#include "chat.h"

#include <cstdio>
#include <fstream>
#include <sstream>
#include <string>
#include <vector>

namespace {

int failures = 0;

void check(bool ok, const std::string & what) {
    if (!ok) {
        std::fprintf(stderr, "FAIL: %s\n", what.c_str());
        ++failures;
    }
}

bool ends_with(const std::string & s, const std::string & suffix) {
    return s.size() >= suffix.size() && s.compare(s.size() - suffix.size(), suffix.size(), suffix) == 0;
}

const char * kTools = R"([{"type":"function","function":{"name":"get_weather","description":"Get the weather",
    "parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}])";

const std::string kEmptyThought = "<|channel>thought\n<channel|>";

common_chat_msg user_msg(const std::string & content) {
    common_chat_msg m;
    m.role    = "user";
    m.content = content;
    return m;
}

// the assistant turn that called the tool, with or without text before the call
common_chat_msg call_msg(const std::string & content) {
    common_chat_msg m;
    m.role    = "assistant";
    m.content = content;
    m.tool_calls.push_back({"get_weather", R"({"city":"Rome"})", "call_0"});
    return m;
}

common_chat_msg tool_msg() {
    common_chat_msg m;
    m.role         = "tool";
    m.tool_name    = "get_weather";
    m.tool_call_id = "call_0";
    m.content      = R"({"weather":"sunny"})";
    return m;
}

common_chat_templates_inputs inputs(std::vector<common_chat_msg> messages, bool thinking) {
    common_chat_templates_inputs in;
    in.use_jinja             = true;
    in.add_generation_prompt = true;
    in.enable_thinking       = thinking;
    in.reasoning_format      = COMMON_REASONING_FORMAT_AUTO; // as the server does
    in.tools                 = common_chat_tools_parse_oaicompat(common_json::parse(kTools));
    in.messages              = std::move(messages);
    return in;
}

} // namespace

int main(int argc, char ** argv) {
    if (argc < 2) {
        std::fprintf(stderr, "usage: %s <google-gemma-4-31B-it.jinja>\n", argv[0]);
        return 2;
    }
    std::ifstream f(argv[1]);
    if (!f) {
        std::fprintf(stderr, "cannot open %s\n", argv[1]);
        return 2;
    }
    std::stringstream ss;
    ss << f.rdbuf();
    common_chat_templates_ptr tmpls(common_chat_templates_init(nullptr, ss.str()));

    const auto after_tool      = std::vector<common_chat_msg>{user_msg("Weather in Rome?"), call_msg(""), tool_msg()};
    const auto after_tool_text = std::vector<common_chat_msg>{user_msg("Weather in Rome?"), call_msg("Let me check."), tool_msg()};
    const auto plain           = std::vector<common_chat_msg>{user_msg("Hello")};

    // thinking off: the turn after a tool result starts with a closed, empty thought channel
    {
        auto p = common_chat_templates_apply(tmpls.get(), inputs(after_tool, false));
        check(ends_with(p.prompt.str(), "<tool_response|>" + kEmptyThought), "thinking off, call without text: channel closed after the tool result");
        check(ends_with(p.generation_prompt, kEmptyThought), "thinking off, call without text: the generation prompt has the closed channel");
    }
    {
        auto p = common_chat_templates_apply(tmpls.get(), inputs(after_tool_text, false));
        check(ends_with(p.prompt.str(), "<|turn>model\n" + kEmptyThought), "thinking off, call with text: channel closed in the new model turn");
    }
    // thinking off, no tool result: the template closes the channel, the patch adds nothing
    {
        auto p = common_chat_templates_apply(tmpls.get(), inputs(plain, false));
        check(ends_with(p.prompt.str(), "<|turn>model\n" + kEmptyThought), "thinking off, user turn: one closed channel");
        check(!ends_with(p.prompt.str(), kEmptyThought + kEmptyThought), "thinking off, user turn: the channel is not closed twice");
    }
    // thinking on: unchanged, the model opens the channel itself
    for (const auto & msgs : {after_tool, after_tool_text, plain}) {
        auto p = common_chat_templates_apply(tmpls.get(), inputs(msgs, true));
        check(!ends_with(p.prompt.str(), "<channel|>"), "thinking on: no closed channel in the generation prompt");
    }

    // the answer after a tool result is content, streamed and in one piece
    const std::string answer = "It is sunny in Rome.";
    for (const auto & msgs : {after_tool, after_tool_text}) {
        for (const size_t step : {size_t(1), size_t(3), answer.size()}) {
            const std::string label = "step " + std::to_string(step) + ": ";
            common_chat_session session(tmpls.get(), nullptr, inputs(msgs, false));
            bool reasoning_seen = false;
            for (size_t i = 0; i + step < answer.size(); i += step) {
                const auto & partial = session.feed(common_chat_input(answer.substr(i, step)));
                reasoning_seen |= !partial.reasoning_content.empty();
                check(partial.content.find("<|channel>") == std::string::npos && partial.content.find("<channel|>") == std::string::npos,
                      label + "no channel markers in streamed content");
            }
            const size_t last = ((answer.size() - 1) / step) * step;
            const auto & msg  = session.finish(common_chat_input(answer.substr(last)));
            check(!reasoning_seen, label + "no reasoning while streaming");
            check(msg.reasoning_content.empty(), label + "no reasoning in the final message");
            check(msg.content == answer, label + "the answer is content, got '" + msg.content + "'");
            check(msg.tool_calls.empty(), label + "no tool call");
        }
    }

    if (failures) {
        std::fprintf(stderr, "%d check(s) failed\n", failures);
        return 1;
    }
    std::puts("gemma4_thinking_check: all checks passed");
    return 0;
}
