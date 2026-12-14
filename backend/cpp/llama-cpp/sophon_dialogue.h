// SPDX-License-Identifier: MIT
#pragma once

#include <algorithm>
#include <atomic>
#include <chrono>
#include <deque>
#include <functional>
#include <future>
#include <mutex>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include <nlohmann/json.hpp>

// DuplexJev's cowork template uses two independent continuations of the
// same conversation. Only the anchor (slot 0) produces text for the voice.
namespace sophon {

struct Prompt {
    std::string text;
    std::vector<std::vector<float>> audio;
};

struct Request {
    Prompt prompt;
    int slot;
    int max_tokens;
    std::vector<std::string> stops;
    bool ignore_eos = false;
};

struct Completion {
    std::string text;
    bool eos = false;
};

struct ToolCall {
    std::string id, name, arguments;
};

using Token = std::function<bool(const std::string &)>;
using Generate = std::function<Completion(const Request &, Token)>;
using Speak = std::function<bool(const std::string &)>;
using EmitTool = std::function<void(const ToolCall &)>;
using Cancelled = std::function<bool()>;

class Dialogue {
    using json = nlohmann::json;
    struct Turn {
        Prompt user;
        std::string exchanges;
        std::string answer;
        int calls = 0;
        size_t samples = 0;
        bool started = false;
    };

    std::deque<Turn> history;
    Turn current;
    std::string pending_id;
    unsigned next_id = 0;

    static std::string trim(const std::string & s) {
        auto first = s.find_first_not_of(" \t\r\n");
        return first == s.npos ? "" : s.substr(first, s.find_last_not_of(" \t\r\n") - first + 1);
    }

    static std::string literal(std::string text) {
        // Only recorded audio windows may introduce a media marker.
        for (size_t pos = 0; (pos = text.find("<|", pos)) != text.npos; pos += 2) {
            text.insert(pos + 1, " ");
        }
        return trim(text);
    }

    static std::string assistant(const std::string & text) {
        return "<|im_start|>assistant\n<think>\n\n</think>\n\n" + text + "<|im_end|>\n";
    }

    Prompt render(const std::string & system) const {
        Prompt p;
        p.text = "<|im_start|>system\n" + system + "<|im_end|>\n";
        auto append = [&](const Turn & t) {
            p.text += "<|im_start|>user\n" + t.user.text + "<|im_end|>\n" + t.exchanges;
            p.audio.insert(p.audio.end(), t.user.audio.begin(), t.user.audio.end());
        };
        for (const auto & t : history) {
            append(t);
            p.text += assistant(trim(t.answer));
        }
        append(current);
        p.text += "<|im_start|>assistant\n<think>\n";
        return p;
    }

    static json functions(const std::string & tools) {
        json result = json::object();
        if (tools.empty()) {
            return result;
        }
        auto definitions = json::parse(tools);
        if (!definitions.is_array()) {
            throw std::invalid_argument("Sophon tools must be an array");
        }
        for (auto item : definitions) {
            auto f = item.contains("function") ? item.at("function") : item;
            f.erase("type");
            result[f.at("name").get<std::string>()] = f;
        }
        return result;
    }

    static std::string tool_system(const json & funcs) {
        std::string text = "# Tools\n\nYou have access to the following functions:\n\n<tools>";
        for (const auto & f : funcs) {
            text += "\n" + literal(json{{"type", "function"}, {"function", f}}.dump());
        }
        return text + R"(
</tools>

Call one function at a time. Use only declared functions, include all required
arguments and wait for the result. Never invent results. To call a function,
reply in this format with no suffix:

<tool_call>
<function=example_function_name>
<parameter=example_parameter_1>
value_1
</parameter>
</function>
</tool_call>

)";
    }

    static bool valid(const json & value, const json & schema) {
        if (schema.contains("enum")) {
            const auto & choices = schema.at("enum");
            if (std::find(choices.begin(), choices.end(), value) == choices.end()) {
                return false;
            }
        }
        auto type = schema.value("type", json());
        if (type.is_array()) {
            return std::any_of(type.begin(), type.end(), [&](const json & option) {
                return valid(value, json{{"type", option}});
            });
        }
        return type.is_null() || (type == "string" && value.is_string()) ||
            (type == "integer" && value.is_number_integer()) || (type == "number" && value.is_number()) ||
            (type == "boolean" && value.is_boolean()) || (type == "array" && value.is_array()) ||
            (type == "object" && value.is_object()) || (type == "null" && value.is_null());
    }

    // The v2 gateway accepts either a Qwen XML function or a JSON object.
    // Parse only the final answer, never calls quoted in private reasoning.
    static ToolCall parse_call(const std::string & answer, const json & funcs) {
        auto start = answer.find("<tool_call>");
        if (start == answer.npos) {
            return {};
        }
        const std::runtime_error invalid("Invalid Sophon tool call");
        std::string body = trim(answer.substr(start + 11));
        auto take = [&](const std::string & delimiter) {
            auto pos = body.find(delimiter);
            if (pos == body.npos) {
                throw invalid;
            }
            auto value = trim(body.substr(0, pos));
            body = trim(body.substr(pos + delimiter.size()));
            return value;
        };
        auto expect = [&](const std::string & tag) {
            if (body.find(tag) != 0) {
                throw invalid;
            }
            body = trim(body.substr(tag.size()));
        };
        std::string name;
        json args = json::object();
        try {
            if (body.find("<function=") == 0) {
                expect("<function=");
                name = take(">");
                auto props = funcs.at(name).value("parameters", json::object()).value("properties", json::object());
                while (body.find("<parameter=") == 0) {
                    expect("<parameter=");
                    auto key = take(">");
                    if (args.contains(key) || !props.contains(key)) {
                        throw invalid;
                    }
                    auto value = take("</parameter>");
                    auto parsed = json::parse(value, nullptr, false);
                    bool string_arg = props.at(key).value("type", json()) == "string";
                    args[key] = parsed.is_discarded() || string_arg ? json(value) : parsed;
                }
                expect("</function>");
                expect("</tool_call>");
            } else {
                auto obj = json::parse(take("</tool_call>"));
                name = obj.at("name").get<std::string>();
                args = obj.value("arguments", json::object());
                if (args.is_string()) {
                    args = json::parse(args.get<std::string>());
                }
            }
            if (!body.empty() || name.empty() || !funcs.contains(name) || !args.is_object()) {
                throw invalid;
            }
            auto schema = funcs.at(name).value("parameters", json::object());
            for (const auto & key : schema.value("required", json::array())) {
                if (!args.contains(key.get<std::string>())) {
                    throw invalid;
                }
            }
            for (auto it = args.begin(); it != args.end(); ++it) {
                if (!valid(it.value(), schema.at("properties").at(it.key()))) {
                    throw invalid;
                }
            }
            return {"", name, args.dump()};
        } catch (const json::exception &) {
            // Parser errors can contain fragments of a private generation.
            throw invalid;
        }
    }

    // Realtime can queue several messages before response.create. Keep
    // their boundaries, including adjacent recordings, in the same turn.
    void append_user(const std::string & text, size_t samples = 0) {
        if (current.started) {
            discard_pending();
        }
        const std::string separator = current.user.text.empty() ? "" : "<|im_end|>\n<|im_start|>user\n";
        if (current.user.text.size() + separator.size() + text.size() > 128 * 1024 ||
            current.samples + samples > 120 * 16000) {
            throw std::invalid_argument("Sophon pending input exceeds 128 KiB of text or 120 seconds of audio");
        }
        current.user.text += separator + text;
        current.samples += samples;
    }

public:
    std::string instructions, tools;
    int max_tokens = 1024;

    void discard_pending() {
        current = {};
        pending_id.clear();
    }

    void reset() {
        history.clear();
        discard_pending();
    }

    void hear(std::vector<float> audio) {
        if (audio.empty()) {
            return;
        }
        // The audio projector encodes independent eight-second windows.
        // Align each window to a whole number of 160 ms encoder steps.
        constexpr size_t window = 8 * 16000, step = 2560;
        std::string markers;
        for (size_t i = 0; i < audio.size(); i += window) {
            markers += "<|audio|>";
        }
        append_user(markers, (audio.size() + step - 1) / step * step);
        for (size_t i = 0; i < audio.size(); i += window) {
            auto n = std::min(window, audio.size() - i);
            current.user.audio.emplace_back(audio.begin() + i, audio.begin() + i + n);
            current.user.audio.back().resize((n + step - 1) / step * step);
        }
    }

    void type(std::string text) {
        text = literal(std::move(text));
        if (!text.empty()) {
            append_user(text);
        }
    }

    bool tool_result(const std::string & id, const std::string & output) {
        if (id.empty() || pending_id != id) {
            return false;
        }
        current.exchanges += "<|im_start|>user\n<tool_response>\n" + literal(output) +
                             "\n</tool_response><|im_end|>\n";
        pending_id.clear();
        return true;
    }

    bool reply(const Generate & generate, const Speak & speak, const EmitTool & tool, const Cancelled & cancelled,
               const std::function<bool()> & drain = {}) {
        if (cancelled() || !pending_id.empty() || current.user.text.empty()) {
            return false;
        }
        current.started = true;
        auto funcs = functions(tools);
        std::string system = instructions.empty()
            ? "You are Sophon, a voice assistant. Answer naturally in the user's language. "
              "Your reply will be spoken aloud. Use short sentences and no stage directions or emoji."
            : literal(instructions);
        std::string effort = "Reasoning effort is set to xhigh. Please think carefully through the task, "
            "validate key assumptions, consider plausible alternatives, and prioritize correctness, "
            "consistency, and clarity in the final answer.";
        if (!funcs.empty()) {
            effort += "\n\n" + tool_system(funcs) + literal(instructions);
        }
        Request thinker{render(effort), 1, funcs.empty() ? 1600 : 1200, {}};
        Request anchor{render(system), 0, 60, {"，", "。", "！", "？", "；", ",", ".", "!", "?", ";", "\n"}};
        const auto prefix = anchor.prompt.text + "[think-level: 1]";
        std::mutex mutex;
        std::string thought;
        std::atomic<bool> stop{false};
        auto plan = [&] {
            auto out = generate(thinker, [&](const std::string & delta) {
                if (stop || cancelled()) {
                    return false;
                }
                std::lock_guard<std::mutex> lock(mutex);
                thought += delta;
                return !funcs.empty() || thought.find("</think>") == thought.npos;
            });
            auto end = out.text.find("</think>");
            std::string answer = end == out.text.npos ? "" : trim(out.text.substr(end + 8));
            std::string summary = trim(out.text.substr(0, end));
            if (funcs.empty() && end == out.text.npos && !out.eos && !stop && !cancelled()) {
                thinker.prompt.text += out.text + "\n\nI have used up my reasoning budget, so I commit to "
                                       "the most likely answer now. The answer is:";
                thinker.max_tokens = 24;
                thinker.stops = {"\n", "</think>"};
                summary += "\nConclusion: " + generate(thinker, [&](const std::string &) {
                    return !stop && !cancelled();
                }).text;
            }
            if (!funcs.empty() && !answer.empty()) {
                auto call = parse_call(answer, funcs);
                if (!call.name.empty()) {
                    if (cancelled()) {
                        return false;
                    }
                    if (++current.calls > 6) {
                        throw std::runtime_error("Sophon tool round limit reached");
                    }
                    call.id = "call_" + std::to_string(++next_id);
                    current.exchanges += assistant(literal(answer.substr(answer.find("<tool_call>"))));
                    pending_id = call.id;
                    tool(call);
                    return true;
                }
                summary += "\nConclusion: " + answer;
            }
            std::lock_guard<std::mutex> lock(mutex);
            thought = std::move(summary);
            return false;
        };

        // A tool may change the answer. Wait for the decision before
        // speaking. Ordinary turns can start speaking while slot 1 runs.
        std::future<bool> worker;
        struct StopOnExit {
            std::atomic<bool> & flag;
            ~StopOnExit() { flag = true; }
        } guard{stop}; // signals the generator before future destruction joins it
        if (!funcs.empty()) {
            if (plan()) {
                return !cancelled();
            }
        } else {
            worker = std::async(std::launch::async, plan);
        }
        int remaining = max_tokens > 0 ? max_tokens : 1024;
        for (int i = 0; i < 80 && remaining > 0 && !cancelled(); ++i) {
            if (worker.valid() && worker.wait_for(std::chrono::seconds(0)) == std::future_status::ready) {
                worker.get();
            }
            std::string partial;
            {
                std::lock_guard<std::mutex> lock(mutex);
                partial = trim(thought.substr(0, thought.find("</think>")));
            }
            if (partial.find("<think>") == 0) {
                partial = trim(partial.substr(7));
            }
            anchor.prompt.text = prefix;
            if (!partial.empty()) {
                anchor.prompt.text += "\n" + literal(partial) + (worker.valid() ? " …" : "");
            }
            anchor.prompt.text += "\n</think>\n\n" + current.answer;
            anchor.max_tokens = std::min(remaining, 60);
            int tokens = 0;
            auto clause = generate(anchor, [&](const std::string &) { ++tokens; return !cancelled(); });
            if (cancelled()) {
                return false;
            }
            // Regenerate early verdicts once the thinker has finished.
            if (worker.valid() && (trim(clause.text).empty() || clause.text.find("answer is") != std::string::npos ||
                                   clause.text.find("答案是") != std::string::npos ||
                                   clause.text.find_first_of("0123456789") != std::string::npos)) {
                worker.get();
                continue;
            }
            remaining -= std::max(tokens, 1);
            if (trim(clause.text).empty()) {
                break;
            }
            // Reject partial markup too. A token limit can split a tag
            // across two clauses before a downstream transcript sees it.
            if (clause.text.find('<') != std::string::npos ||
                clause.text.find("[think-level") != std::string::npos) {
                throw std::runtime_error("Unexpected Sophon control tag in speech");
            }
            if (!speak(clause.text)) {
                return false;
            }
            current.answer += clause.text;
            if (clause.eos || current.answer.size() > 2500) {
                break;
            }
        }
        stop = true;
        if (worker.valid()) {
            worker.get();
        }
        if (drain && (cancelled() || !drain())) {
            return false;
        }
        if (cancelled()) {
            return false;
        }
        history.push_back(std::move(current));
        current = {};
        while (history.size() > 4) {
            history.pop_front();
        }
        return true;
    }
};

} // namespace sophon
