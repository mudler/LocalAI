// Unit tests for the shared message-reconstruction helpers (message_content.h).
//
// Build & run standalone (nlohmann/json single header on the include path):
//   g++ -std=c++17 -I<dir-with-nlohmann> message_content_test.cpp -o t && ./t
// or via CMake: -DLLAMA_GRPC_BUILD_TESTS=ON then ctest.
//
// Regression coverage for:
//   #10524 - a user/system prompt that is itself a JSON-array string must stay
//            plain text, never be reinterpreted as OpenAI structured parts.
//   #7324  - assistant/tool null content -> "" (templates slice content[:N]);
//            assistant+tool_calls+empty content -> " " (not "", which becomes null).
//   #7528  - tool message array content must reach the template as a string.
//   #13303 - assistant/tool content or tool_calls that trigger nlohmann
//            out_of_range (e.g. bare SHA digest "5907e98526..." or "1e400")
//            must not throw and must stay plain text.
//   multimodal - last user message text + media -> typed-part array, media kept.
//   reasoning_effort - merged as the top-level OpenAI field, not a template kwarg,
//            so upstream maps none/off to thinking off and checks other levels.

#include <cassert>
#include <iostream>
#include <string>

#include "message_content.h"

using nlohmann::ordered_json;
using llama_grpc::normalize_message_content;
using llama_grpc::normalize_template_message;
using llama_grpc::build_reconstructed_message;
using llama_grpc::ReconstructedMessageInput;
using llama_grpc::merge_chat_template_kwargs;

static int failures = 0;

static void check(bool ok, const std::string& name, const std::string& detail = "") {
    if (!ok) {
        std::cerr << "FAIL " << name << (detail.empty() ? "" : ": " + detail) << "\n";
        failures++;
    }
}

// ---- normalize_message_content -------------------------------------------

static void expect_norm_string(const char* name, const std::string& role,
                               const std::string& content, const std::string& want) {
    auto got = normalize_message_content(role, content);
    if (!got.is_string()) {
        check(false, name, "expected a JSON string, got " +
                               std::string(got.is_array() ? "array" : got.is_object() ? "object" : "other") +
                               " (" + got.dump() + ")");
        return;
    }
    check(got.get<std::string>() == want, name, "expected \"" + want + "\", got \"" + got.get<std::string>() + "\"");
}

static void test_normalize() {
    const std::string ingredients = R"(["1/4 cup brown sugar, packed","1 pound ground beef"])";

    // #10524 - JSON-array text must stay a string. Role-INDEPENDENT array defense.
    for (const char* role : {"user", "system", "developer", "function", "assistant", "tool"}) {
        expect_norm_string((std::string("json_array_stays_text:") + role).c_str(), role, ingredients, ingredients);
    }

    // #10524 - user/system/developer JSON-object text stays verbatim (NOT re-dumped).
    expect_norm_string("user_json_object_verbatim", "user", R"({"a":1})", R"({"a":1})");
    expect_norm_string("system_json_object_verbatim", "system", R"({"a":1})", R"({"a":1})");
    expect_norm_string("developer_json_object_verbatim", "developer", R"({"a":1})", R"({"a":1})");

    // Plain text unchanged for all roles.
    expect_norm_string("user_plain_text", "user", "hello world", "hello world");
    expect_norm_string("assistant_non_json_text_kept", "assistant", "hi [unclosed", "hi [unclosed");

    // #7324 boundary - user/system/developer literal "null" preserved (never parsed).
    expect_norm_string("user_literal_null_stays", "user", "null", "null");
    expect_norm_string("system_literal_null_stays", "system", "null", "null");
    expect_norm_string("developer_literal_null_stays", "developer", "null", "null");

    // #7324 - assistant/tool literal null collapses to empty string.
    expect_norm_string("assistant_null_to_empty", "assistant", "null", "");
    expect_norm_string("tool_null_to_empty", "tool", "null", "");

    // #7324/#7528 - assistant/tool object bookkeeping stringified (stays a string).
    check(normalize_message_content("assistant", R"({"tool":"x"})").is_string(), "assistant_object_stringified");
    check(normalize_message_content("tool", R"({"error":"boom"})").is_string(), "tool_object_stringified");

    // #10524-family - a bare scalar that parses as a JSON number stays the string.
    expect_norm_string("assistant_scalar_number_stays_string", "assistant", "42", "42");

    // #13303 - bare SHA digests and overflowing scientific-notation numbers
    // throw nlohmann::ordered_json::out_of_range (not parse_error); they must
    // fall back to the original plain string rather than escaping.
    const std::string bare_sha = "5907e98526b7c95d9967818a45c8a244b06a7a95";
    for (const char* role : {"assistant", "tool", "function"}) {
        expect_norm_string((std::string("bare_sha_stays_string:") + role).c_str(), role, bare_sha, bare_sha);
    }
    expect_norm_string("assistant_number_overflow_stays_string", "assistant", "1e400", "1e400");
    expect_norm_string("tool_neg_number_overflow_stays_string", "tool", "-1e400", "-1e400");
    expect_norm_string("tool_object_with_overflow_stays_string", "tool", R"({"sha": 1e400})", R"({"sha": 1e400})");

    // baseline - empty content stays empty.
    expect_norm_string("user_empty_stays_empty", "user", "", "");
}

// ---- normalize_template_message (BEFORE TEMPLATE sanitizer) ---------------

static void test_template_sanitizer() {
    // #7528 - a tool message with an ACTUAL array becomes a string.
    {
        ordered_json msg = {{"role", "tool"}, {"content", ordered_json::array({{{"type", "text"}, {"text", "r"}}})}};
        normalize_template_message(msg);
        check(msg["content"].is_string(), "before_template_tool_array_to_string", "got " + msg["content"].dump());
    }
    // #7324 - null content -> "" for any role.
    {
        ordered_json msg = {{"role", "assistant"}, {"content", nullptr}};
        normalize_template_message(msg);
        check(msg["content"].is_string() && msg["content"] == "", "before_template_null_to_empty");
    }
    // object content -> dumped string (would otherwise throw at the template).
    {
        ordered_json msg = {{"role", "assistant"}, {"content", {{"x", 1}}}};
        normalize_template_message(msg);
        check(msg["content"].is_string(), "before_template_object_to_string", "got " + msg["content"].dump());
    }
    // missing content field -> "".
    {
        ordered_json msg = {{"role", "user"}};
        normalize_template_message(msg);
        check(msg.contains("content") && msg["content"] == "", "before_template_missing_to_empty");
    }
    // multimodal: a well-typed user array must be left UNTOUCHED (role!=tool).
    {
        ordered_json parts = ordered_json::array();
        parts.push_back({{"type", "text"}, {"text", "x"}});
        ordered_json img; img["type"] = "image_url"; img["image_url"] = {{"url", "data:..."}};
        parts.push_back(img);
        ordered_json msg = {{"role", "user"}, {"content", parts}};
        normalize_template_message(msg);
        check(msg["content"].is_array() && msg["content"].size() == 2, "before_template_user_typed_array_preserved",
              "got " + msg["content"].dump());
    }
    // a plain string is left untouched.
    {
        ordered_json msg = {{"role", "user"}, {"content", "hello"}};
        normalize_template_message(msg);
        check(msg["content"] == "hello", "before_template_string_untouched");
    }
}

// ---- build_reconstructed_message ----------------------------------------

static void test_reconstruction() {
    const std::string ingredients = R"(["1/4 cup brown sugar","1 pound ground beef"])";

    // #10524 end-state - user JSON-array text, no media -> string content.
    {
        ReconstructedMessageInput in;
        in.role = "user"; in.content = ingredients;
        auto m = build_reconstructed_message(in);
        check(m["content"].is_string() && m["content"] == ingredients, "recon_user_json_array_string",
              "got " + m["content"].dump());
    }
    // multimodal - user text + one image on last user msg -> typed array, image kept.
    {
        ReconstructedMessageInput in;
        in.role = "user"; in.content = ingredients; in.is_last_user_msg = true;
        in.images.push_back("BASE64IMG");
        auto m = build_reconstructed_message(in);
        check(m["content"].is_array() && m["content"].size() == 2, "recon_multimodal_text_plus_image",
              "got " + m["content"].dump());
        check(m["content"][0]["type"] == "text" && m["content"][0]["text"] == ingredients, "recon_multimodal_text_first");
        check(m["content"][1]["type"] == "image_url", "recon_multimodal_image_kept");
    }
    // multimodal media-only - empty text + image on last user msg.
    {
        ReconstructedMessageInput in;
        in.role = "user"; in.content = ""; in.is_last_user_msg = true;
        in.images.push_back("BASE64IMG");
        auto m = build_reconstructed_message(in);
        check(m["content"].is_array() && m["content"].size() == 1 && m["content"][0]["type"] == "image_url",
              "recon_media_only", "got " + m["content"].dump());
    }
    // #7528 - tool array-string content stays a string.
    {
        ReconstructedMessageInput in;
        in.role = "tool"; in.content = R"(["a","b"])"; in.tool_call_id = "call_1";
        auto m = build_reconstructed_message(in);
        check(m["content"].is_string() && m["content"] == R"(["a","b"])", "recon_tool_array_string",
              "got " + m["content"].dump());
        check(m["tool_call_id"] == "call_1", "recon_tool_call_id_set");
    }
    // tool empty content -> "".
    {
        ReconstructedMessageInput in;
        in.role = "tool"; in.content = "";
        auto m = build_reconstructed_message(in);
        check(m["content"].is_string() && m["content"] == "", "recon_tool_empty_to_string");
    }
    // #7324 - assistant + tool_calls + empty content -> " " (single space, not "").
    {
        ReconstructedMessageInput in;
        in.role = "assistant"; in.content = "";
        in.tool_calls = R"([{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}])";
        auto m = build_reconstructed_message(in);
        check(m["content"].is_string() && m["content"] == " ", "recon_toolcalls_empty_content_space",
              "got " + m["content"].dump());
        check(m["tool_calls"].is_array() && m["tool_calls"].size() == 1, "recon_toolcalls_parsed");
    }
    // assistant + tool_calls + real content keeps the content.
    {
        ReconstructedMessageInput in;
        in.role = "assistant"; in.content = "I'll call f";
        in.tool_calls = R"([{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}])";
        auto m = build_reconstructed_message(in);
        check(m["content"] == "I'll call f", "recon_toolcalls_with_content_kept");
    }
    // assistant null content -> "".
    {
        ReconstructedMessageInput in;
        in.role = "assistant"; in.content = "null";
        auto m = build_reconstructed_message(in);
        check(m["content"] == "", "recon_assistant_null_to_empty");
    }
    // malformed tool_calls JSON must not throw; content preserved.
    {
        ReconstructedMessageInput in;
        in.role = "assistant"; in.content = "hi"; in.tool_calls = "{not json";
        auto m = build_reconstructed_message(in);
        check(m["content"] == "hi" && !m.contains("tool_calls"), "recon_malformed_toolcalls_safe");
    }
    // #13303 - bare SHA digest in assistant and tool messages must not throw.
    {
        const std::string bare_sha = "5907e98526b7c95d9967818a45c8a244b06a7a95";
        ReconstructedMessageInput in;
        in.role = "assistant"; in.content = bare_sha;
        auto m = build_reconstructed_message(in);
        check(m["content"].is_string() && m["content"] == bare_sha, "recon_assistant_bare_sha",
              "got " + m["content"].dump());
    }
    {
        const std::string bare_sha = "5907e98526b7c95d9967818a45c8a244b06a7a95";
        ReconstructedMessageInput in;
        in.role = "tool"; in.content = bare_sha; in.tool_call_id = "call_sha";
        auto m = build_reconstructed_message(in);
        check(m["content"].is_string() && m["content"] == bare_sha, "recon_tool_bare_sha",
              "got " + m["content"].dump());
        check(m["tool_call_id"] == "call_sha", "recon_tool_bare_sha_call_id");
    }
    // #13303 - overflowing number in tool_calls must not throw; content preserved.
    {
        ReconstructedMessageInput in;
        in.role = "assistant"; in.content = "hi"; in.tool_calls = R"([{"id":"c1","val":1e400}])";
        auto m = build_reconstructed_message(in);
        check(m["content"] == "hi" && !m.contains("tool_calls"), "recon_overflow_toolcalls_safe");
    }
    // optional fields: name + reasoning carried through.
    {
        ReconstructedMessageInput in;
        in.role = "tool"; in.content = "result"; in.name = "get_weather"; in.reasoning_content = "thinking";
        auto m = build_reconstructed_message(in);
        check(m["name"] == "get_weather" && m["reasoning_content"] == "thinking", "recon_optional_fields");
    }
}

// ---- merge_chat_template_kwargs -----------------------------------------

static void test_chat_template_kwargs() {
    using json = ordered_json;
    {
        json body = json::object();
        merge_chat_template_kwargs(body, json{{"enable_thinking", false}, {"reasoning_effort", "none"}});
        check(body["reasoning_effort"] == "none", "effort_top_level");
        check(!body["chat_template_kwargs"].contains("reasoning_effort"), "effort_not_a_kwarg");
        check(body["chat_template_kwargs"]["enable_thinking"] == false, "other_keys_stay_kwargs");
    }
    {
        // any level is passed through unchanged: the template's own vocabulary is upstream's to check
        for (const char* level : {"off", "low", "medium", "xhigh", "max", "no_think"}) {
            json body = json::object();
            merge_chat_template_kwargs(body, json{{"reasoning_effort", level}});
            check(body["reasoning_effort"] == level, std::string("level_passthrough_") + level);
            check(!body.contains("chat_template_kwargs"), std::string("no_empty_kwargs_") + level);
        }
    }
    {
        json body = {{"reasoning_effort", "high"}};
        merge_chat_template_kwargs(body, json{{"reasoning_effort", "none"}});
        check(body["reasoning_effort"] == "high", "body_effort_kept");
    }
    {
        json body = {{"chat_template_kwargs", {{"preserve_thinking", true}}}};
        merge_chat_template_kwargs(body, json{{"enable_thinking", true}});
        check(body["chat_template_kwargs"]["preserve_thinking"] == true &&
              body["chat_template_kwargs"]["enable_thinking"] == true, "merges_into_existing_kwargs");
    }
    {
        // a non-string reasoning_effort is not an OpenAI level: left to the template as before
        json body = json::object();
        merge_chat_template_kwargs(body, json{{"reasoning_effort", 2}});
        check(!body.contains("reasoning_effort") && body["chat_template_kwargs"]["reasoning_effort"] == 2,
              "non_string_effort_stays_kwarg");
    }
    {
        json body = json::object();
        merge_chat_template_kwargs(body, json::array());
        merge_chat_template_kwargs(body, json());
        check(body.empty(), "non_object_ignored");
    }
}

// Images placed by the media marker, in any role.
static void test_inline_media() {
    const std::string marker = "<__media_x__>";
    check(llama_grpc::count_media_markers("a" + marker + marker + "b", marker) == 2, "inline_count");
    check(llama_grpc::count_media_markers("abc", "") == 0, "inline_count_no_marker");

    struct Message {
        std::string text;
        const std::string& content() const { return text; }
    };
    using Images = std::vector<std::string>;
    const std::vector<Message> messages = {{marker + "a"}, {"b"}, {marker + marker}};
    auto placed = llama_grpc::place_images(messages, Images{"1", "2", "3", "4"}, marker);
    check(placed.by_message == std::vector<Images>{{"1"}, {}, {"2", "3"}} && placed.unplaced == Images{"4"}, "place_images");
    placed = llama_grpc::place_images(messages, Images{"1", "2"}, marker);
    check(placed.by_message == std::vector<Images>{{"1"}, {}, {"2"}} && placed.unplaced.empty(), "place_images_too_few");
    placed = llama_grpc::place_images(messages, Images{"1", "2"}, "");
    check(placed.by_message == std::vector<Images>{{}, {}, {}} && placed.unplaced == Images{"1", "2"}, "place_images_no_marker");

    ReconstructedMessageInput in;
    in.role = "tool"; in.tool_call_id = "c1"; in.media_marker = marker;
    in.content = "one" + marker + "two" + marker;
    in.inline_images = {"AAAA", "data:image/png;base64,BBBB"};
    auto m = build_reconstructed_message(in);
    check(m["content"].is_array() && m["content"].size() == 4, "inline_parts", m.dump());
    check(m["content"][0]["text"] == "one" && m["content"][2]["text"] == "two", "inline_text", m.dump());
    check(m["content"][1]["image_url"]["url"] == "data:image/jpeg;base64,AAAA" &&
              m["content"][3]["image_url"]["url"] == "data:image/png;base64,BBBB", "inline_images", m.dump());
    check(m["tool_call_id"] == "c1", "inline_tool_call_id");

    // The sanitizer before the template keeps a tool result with an image as parts.
    auto sanitized = m;
    llama_grpc::normalize_template_message(sanitized);
    check(sanitized["content"] == m["content"], "inline_tool_survives_sanitizer", sanitized.dump());

    // The last user message keeps its own place for the media without a marker.
    in.role = "user"; in.tool_call_id = ""; in.is_last_user_msg = true;
    in.content = marker + "look"; in.inline_images = {"AAAA"}; in.images = {"CCCC"};
    m = build_reconstructed_message(in);
    check(m["content"].size() == 3 && m["content"][0]["type"] == "image_url" && m["content"][1]["text"] == "look" &&
              m["content"][2]["image_url"]["url"] == "data:image/jpeg;base64,CCCC", "inline_and_attached", m.dump());

    // Without a marker in the content nothing changes.
    in.content = "look"; in.inline_images = {};
    m = build_reconstructed_message(in);
    check(m["content"].size() == 2 && m["content"][0]["text"] == "look", "inline_absent", m.dump());
}

int main() {
    test_normalize();
    test_template_sanitizer();
    test_reconstruction();
    test_inline_media();
    test_chat_template_kwargs();

    if (failures == 0) {
        std::cout << "OK: all message_content tests passed\n";
        return 0;
    }
    std::cerr << failures << " test(s) failed\n";
    return 1;
}
