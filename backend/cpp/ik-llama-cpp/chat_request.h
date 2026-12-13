#pragma once

// Pure helpers for applying the model's chat template inside the ik_llama.cpp
// gRPC backend when the model config sets `use_tokenizer_template: true`.
//
// In that mode LocalAI's Go layer does not render a prompt: it sends the chat
// as PredictOptions.Messages (plus Tools / ToolChoice / Metadata) and expects
// the backend to render it with the GGUF's own template, as the llama-cpp
// backend does. These helpers only shape the request; the template itself is
// applied with ik_llama.cpp's common_chat_templates_apply in grpc-server.cpp.
//
// They depend on nothing but the standard library and nlohmann/json, so
// chat_request_test.cpp runs under backend/cpp/run-unit-tests.sh.

#include <cctype>
#include <optional>
#include <string>

#include <nlohmann/json.hpp>

namespace ik_grpc {

// Parses the value of a boolean model option (`use_jinja`, `jinja`). A bare
// option name arrives as "true". Unknown values return nullopt so the caller
// keeps its default.
inline std::optional<bool> parse_bool_option(const std::string & value) {
    std::string v;
    v.reserve(value.size());
    for (char c : value) {
        v.push_back(static_cast<char>(std::tolower(static_cast<unsigned char>(c))));
    }
    if (v == "true" || v == "1" || v == "yes" || v == "on" || v == "enabled") {
        return true;
    }
    if (v == "false" || v == "0" || v == "no" || v == "off" || v == "disabled") {
        return false;
    }
    return std::nullopt;
}

// The fields of a backend.Message, copied out of the proto so this header
// does not depend on the generated gRPC code.
struct chat_message_input {
    std::string role;
    std::string content;
    std::string name;
    std::string tool_call_id;
    std::string reasoning_content;
    std::string tool_calls; // JSON array, as sent by the Go layer
};

// Builds one OpenAI-format message for common_chat_msgs_parse_oaicompat.
//
// content is always a string: the Go layer sends text only, and jinja
// templates fail on a null content. tool_calls is only attached when it is a
// non-empty JSON array; anything else is dropped rather than failing the
// whole request.
inline nlohmann::ordered_json build_chat_message(const chat_message_input & in) {
    nlohmann::ordered_json msg;
    msg["role"] = in.role;
    msg["content"] = in.content;
    if (!in.name.empty()) {
        msg["name"] = in.name;
    }
    if (!in.tool_call_id.empty()) {
        msg["tool_call_id"] = in.tool_call_id;
    }
    if (!in.reasoning_content.empty()) {
        msg["reasoning_content"] = in.reasoning_content;
    }
    if (!in.tool_calls.empty()) {
        auto calls = nlohmann::ordered_json::parse(in.tool_calls, nullptr, false);
        if (!calls.is_discarded() && calls.is_array() && !calls.empty()) {
            msg["tool_calls"] = calls;
        }
    }
    return msg;
}

// Parses PredictOptions.Tools. Returns an empty array when no tools are set
// or the value is not a JSON array.
inline nlohmann::ordered_json parse_tools(const std::string & tools) {
    if (tools.empty()) {
        return nlohmann::ordered_json::array();
    }
    auto parsed = nlohmann::ordered_json::parse(tools, nullptr, false);
    if (parsed.is_discarded() || !parsed.is_array()) {
        return nlohmann::ordered_json::array();
    }
    return parsed;
}

// Maps PredictOptions.ToolChoice to the name common_chat_tool_choice_parse_oaicompat
// accepts ("auto", "none" or "required"). The Go layer sends either a bare
// string, a JSON string, or an object naming one function; the template layer
// has no per-function choice, so an object means "required".
inline std::string tool_choice_name(const std::string & tool_choice) {
    if (tool_choice.empty()) {
        return "auto";
    }
    auto parsed = nlohmann::ordered_json::parse(tool_choice, nullptr, false);
    std::string name = tool_choice;
    if (!parsed.is_discarded()) {
        if (parsed.is_string()) {
            name = parsed.get<std::string>();
        } else if (parsed.is_object()) {
            return "required";
        }
    }
    if (name == "none" || name == "required" || name == "auto") {
        return name;
    }
    return "auto";
}

// Reads `enable_thinking` from the request metadata. Unset or unknown values
// leave the template default (thinking on).
inline bool enable_thinking_from_metadata(const std::string * value) {
    if (value == nullptr) {
        return true;
    }
    auto parsed = parse_bool_option(*value);
    return parsed.value_or(true);
}

} // namespace ik_grpc
