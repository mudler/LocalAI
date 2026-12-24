#include "chat_request.h"

#include <cstdio>
#include <string>

static int failures = 0;

static void check(bool ok, const char * what) {
    if (!ok) {
        std::fprintf(stderr, "FAIL: %s\n", what);
        failures++;
    }
}

int main() {
    using ik_grpc::chat_message_input;
    using ik_grpc::build_chat_message;

    // Boolean options: a bare `use_jinja` arrives as "true".
    check(ik_grpc::parse_bool_option("true") == true, "true");
    check(ik_grpc::parse_bool_option("ON") == true, "ON");
    check(ik_grpc::parse_bool_option("1") == true, "1");
    check(ik_grpc::parse_bool_option("off") == false, "off");
    check(ik_grpc::parse_bool_option("disabled") == false, "disabled");
    check(!ik_grpc::parse_bool_option("maybe").has_value(), "unknown value keeps the default");
    check(!ik_grpc::parse_bool_option("").has_value(), "empty value keeps the default");

    // A plain user message keeps its text and gets no extra fields.
    {
        chat_message_input in;
        in.role = "user";
        in.content = "[\"1/4 cup sugar\"]";
        auto m = build_chat_message(in);
        check(m["role"] == "user", "user role");
        check(m["content"].is_string() && m["content"] == "[\"1/4 cup sugar\"]",
              "content that looks like JSON stays a string");
        check(!m.contains("tool_calls") && !m.contains("name") && !m.contains("tool_call_id"),
              "no optional fields on a plain message");
    }

    // An assistant tool call with empty content: content must be "" (never null).
    {
        chat_message_input in;
        in.role = "assistant";
        in.tool_calls = R"([{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}])";
        auto m = build_chat_message(in);
        check(m["content"].is_string() && m["content"] == "", "empty content is a string");
        check(m.contains("tool_calls") && m["tool_calls"].size() == 1, "tool_calls attached");
        check(m["tool_calls"][0]["function"]["name"] == "get_weather", "tool call name kept");
    }

    // Malformed or empty tool_calls are dropped instead of failing the request.
    {
        chat_message_input in;
        in.role = "assistant";
        in.content = "hi";
        in.tool_calls = "not json";
        check(!build_chat_message(in).contains("tool_calls"), "malformed tool_calls dropped");
        in.tool_calls = "[]";
        check(!build_chat_message(in).contains("tool_calls"), "empty tool_calls dropped");
        in.tool_calls = "{}";
        check(!build_chat_message(in).contains("tool_calls"), "non-array tool_calls dropped");
    }

    // Tool result messages carry name and tool_call_id.
    {
        chat_message_input in;
        in.role = "tool";
        in.content = "18C";
        in.name = "get_weather";
        in.tool_call_id = "call_1";
        in.reasoning_content = "";
        auto m = build_chat_message(in);
        check(m["name"] == "get_weather" && m["tool_call_id"] == "call_1", "tool message fields");
        check(!m.contains("reasoning_content"), "empty reasoning_content omitted");
    }

    // Tools.
    check(ik_grpc::parse_tools("").empty(), "no tools");
    check(ik_grpc::parse_tools("garbage").empty(), "bad tools JSON");
    check(ik_grpc::parse_tools("{\"type\":\"function\"}").empty(), "tools must be an array");
    check(ik_grpc::parse_tools(R"([{"type":"function","function":{"name":"f","parameters":{}}}])").size() == 1,
          "one tool");

    // Tool choice.
    check(ik_grpc::tool_choice_name("") == "auto", "default tool choice");
    check(ik_grpc::tool_choice_name("none") == "none", "bare none");
    check(ik_grpc::tool_choice_name("\"required\"") == "required", "JSON string required");
    check(ik_grpc::tool_choice_name(R"({"type":"function","function":{"name":"f"}})") == "required",
          "object choice means required");
    check(ik_grpc::tool_choice_name("whatever") == "auto", "unknown choice falls back to auto");

    // enable_thinking metadata.
    std::string off = "false";
    std::string junk = "perhaps";
    check(ik_grpc::enable_thinking_from_metadata(nullptr), "thinking defaults on");
    check(!ik_grpc::enable_thinking_from_metadata(&off), "thinking off");
    check(ik_grpc::enable_thinking_from_metadata(&junk), "unknown value keeps thinking on");

    if (failures == 0) {
        std::printf("chat_request_test: all checks passed\n");
    }
    return failures == 0 ? 0 : 1;
}
