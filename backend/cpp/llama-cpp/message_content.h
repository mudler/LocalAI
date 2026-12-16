#pragma once

#include <string>
#include <utility>
#include <vector>

#include <nlohmann/json.hpp>

namespace llama_grpc {

// Normalizes a proto message's content string into the JSON value used when
// reconstructing OpenAI-format messages for the tokenizer (jinja) template.
//
// Shared by the streaming (PredictStream) and non-streaming (Predict) message
// reconstruction paths so the two cannot drift.
//
// LocalAI's Go layer (schema.Messages.ToProto) always sends content as a plain
// text string; multimodal media travels in separate proto fields, never inside
// content. So user/system/developer content is *only ever* opaque text and must
// NOT be JSON-sniffed: a prompt that merely looks like JSON (e.g. an ingredient
// list ["1/4 cup sugar", ...]) would otherwise be reinterpreted as structured
// content parts and rejected by oaicompat_chat_params_parse with
// "unsupported content[].type" (https://github.com/mudler/LocalAI/issues/10524).
// (developer is OpenAI's modern system alias - same "human-authored text" nature.)
//
// For assistant/tool messages we still collapse a literal JSON null/object
// (tool-call bookkeeping) to a string, but we never turn a plain string into an
// array/scalar. The array defense is therefore role-independent (arrays/scalars
// fall through for every role); the role gate only governs the null/object case.
inline nlohmann::ordered_json normalize_message_content(const std::string& role,
                                                        const std::string& content) {
    nlohmann::ordered_json content_val = content;
    if (role != "user" && role != "system" && role != "developer") {
        try {
            nlohmann::ordered_json parsed = nlohmann::ordered_json::parse(content);
            if (parsed.is_null()) {
                content_val = "";
            } else if (parsed.is_object()) {
                content_val = parsed.dump();
            }
            // arrays / scalars: keep the original plain-text string as-is
        } catch (const nlohmann::ordered_json::exception&) {
            // Not valid JSON (or e.g. out_of_range on overflowing numeric prefixes like bare SHA digests): keep the plain string
        }
    }
    return content_val;
}

template <typename Json>
inline bool has_image_part(const Json& parts) {
    for (const auto& part : parts) {
        if (part.is_object() && part.contains("type") && part["type"] == "image_url") return true;
    }
    return false;
}

// Final safety pass applied to each reconstructed OpenAI message right before it
// is handed to oaicompat_chat_params_parse (jinja templating). Jinja templates
// assume content is a string: a literal null breaks slicing such as
// message.content[:N] (#7324), and a tool message with array content is rejected
// (#7528). A multimodal message (the user's, or a tool result with an image)
// legitimately carries a typed-part array ({type:text}, {type:image_url}, ...),
// which must be left intact. Shared by the streaming and non-streaming paths so
// this invariant cannot drift between them.
template <typename Json>
inline void normalize_template_message(Json& msg) {
    if (!msg.contains("content")) {
        msg["content"] = ""; // templates expect the field to exist
        return;
    }
    auto& content = msg["content"];
    const std::string role = (msg.contains("role") && msg["role"].is_string())
                                 ? msg["role"].template get<std::string>()
                                 : std::string();
    if (content.is_null()) {
        content = ""; // #7324: null would crash content[:N] slicing
    } else if (role == "tool" && content.is_array() && !has_image_part(content)) {
        content = content.dump(); // #7528: tool messages must have string content
    } else if (!content.is_string() && !content.is_array()) {
        if (content.is_object()) {
            content = content.dump(); // tool-call bookkeeping object -> string
        } else {
            content = ""; // other scalar (number/bool) -> empty
        }
    }
    // string, or a multimodal typed-part array: leave untouched
}

// One proto message's data, flattened to plain types so the reconstruction logic
// can be shared and unit-tested without protobuf. The streaming and non-streaming
// predict paths both populate this from proto::Message + the request's media.
struct ReconstructedMessageInput {
    std::string role;
    std::string content;            // proto.Message.content (always a plain string)
    std::string name;
    std::string tool_call_id;
    std::string reasoning_content;
    std::string tool_calls;         // tool_calls as a JSON string, or empty
    bool is_last_user_msg = false;  // attach request media to this message
    std::vector<std::string> images; // base64 (jpeg)
    std::vector<std::string> audios; // base64 (wav)
    std::vector<std::string> videos; // base64
    // When set, each occurrence in content is the place of one of inline_images.
    std::string media_marker;
    std::vector<std::string> inline_images;
};

// How many times marker occurs in content.
inline size_t count_media_markers(const std::string& content, const std::string& marker) {
    size_t count = 0;
    if (marker.empty()) return count;
    for (size_t pos = content.find(marker); pos != std::string::npos; pos = content.find(marker, pos + marker.size())) {
        count++;
    }
    return count;
}

// The images of a request, split between the message each belongs to and the rest.
struct PlacedImages {
    std::vector<std::vector<std::string>> by_message;
    std::vector<std::string> unplaced;
};

// Gives the request's images, in order, to the markers in the contents of its
// messages. Without markers every image stays unplaced, and the caller attaches
// those to the last user message. Takes the proto fields, or any lists alike.
template <typename Messages, typename Images>
inline PlacedImages place_images(const Messages& messages, const Images& images, const std::string& marker) {
    PlacedImages placed;
    auto next = images.begin();
    for (const auto& msg : messages) {
        std::vector<std::string> own;
        for (size_t n = count_media_markers(msg.content(), marker); n > 0 && next != images.end(); n--) {
            own.push_back(*next++);
        }
        placed.by_message.push_back(std::move(own));
    }
    placed.unplaced.assign(next, images.end());
    return placed;
}

// Appends the request's media as OpenAI typed content parts. Imperative (not
// brace-init) to avoid nlohmann's object-vs-array initializer-list ambiguity.
inline void append_media_parts(nlohmann::ordered_json& content_array,
                               const std::vector<std::string>& images,
                               const std::vector<std::string>& audios,
                               const std::vector<std::string>& videos) {
    for (const auto& img : images) {
        nlohmann::ordered_json image_chunk;
        image_chunk["type"] = "image_url";
        nlohmann::ordered_json image_url;
        if (img.rfind("data:", 0) == 0) {
            image_url["url"] = img;
        } else {
            image_url["url"] = "data:image/jpeg;base64," + img;
        }
        image_chunk["image_url"] = image_url;
        content_array.push_back(image_chunk);
    }
    for (const auto& aud : audios) {
        nlohmann::ordered_json audio_chunk;
        audio_chunk["type"] = "input_audio";
        nlohmann::ordered_json input_audio;
        input_audio["data"] = aud;
        input_audio["format"] = "wav"; // default; could be made configurable
        audio_chunk["input_audio"] = input_audio;
        content_array.push_back(audio_chunk);
    }
    for (const auto& vid : videos) {
        nlohmann::ordered_json video_chunk;
        video_chunk["type"] = "input_video";
        nlohmann::ordered_json input_video;
        input_video["data"] = vid;
        video_chunk["input_video"] = input_video;
        content_array.push_back(video_chunk);
    }
}

// Splits content at each marker into typed text parts, with one image in the
// place of each marker. Markers left without an image are dropped.
inline nlohmann::ordered_json split_inline_media(const std::string& content,
                                                 const std::string& marker,
                                                 const std::vector<std::string>& images) {
    nlohmann::ordered_json parts = nlohmann::ordered_json::array();
    const auto add_text = [&parts](const std::string& text) {
        if (text.empty()) return;
        nlohmann::ordered_json part;
        part["type"] = "text";
        part["text"] = text;
        parts.push_back(part);
    };
    size_t start = 0, next = 0;
    for (size_t pos = content.find(marker); pos != std::string::npos; pos = content.find(marker, start)) {
        add_text(content.substr(start, pos - start));
        if (next < images.size()) append_media_parts(parts, {images[next++]}, {}, {});
        start = pos + marker.size();
    }
    add_text(content.substr(start));
    return parts;
}

// Reconstructs a single OpenAI-format message (the object fed to
// oaicompat_chat_params_parse) from a proto message. Shared by PredictStream and
// Predict so the content/multimodal/tool_calls handling cannot drift between the
// two stream modes (it previously lived as two ~150-line copies with a redundant
// Predict-only tool_calls->" " branch). Guarantees content is always a string or
// a typed-part array, never null/missing.
inline nlohmann::ordered_json build_reconstructed_message(const ReconstructedMessageInput& in) {
    nlohmann::ordered_json msg_json;
    msg_json["role"] = in.role;
    const bool has_media = !in.images.empty() || !in.audios.empty() || !in.videos.empty();

    if (count_media_markers(in.content, in.media_marker) > 0) {
        // Media in the message it belongs to, whatever its role.
        nlohmann::ordered_json parts = split_inline_media(in.content, in.media_marker, in.inline_images);
        if (in.is_last_user_msg) append_media_parts(parts, in.images, in.audios, in.videos);
        msg_json["content"] = parts;
    } else if (!in.content.empty()) {
        nlohmann::ordered_json content_val = normalize_message_content(in.role, in.content);
        if (content_val.is_string() && in.is_last_user_msg && has_media) {
            // Last user message + media: build a typed-part array (text first).
            nlohmann::ordered_json content_array = nlohmann::ordered_json::array();
            nlohmann::ordered_json text_part;
            text_part["type"] = "text";
            text_part["text"] = content_val.get<std::string>();
            content_array.push_back(text_part);
            append_media_parts(content_array, in.images, in.audios, in.videos);
            msg_json["content"] = content_array;
        } else if (content_val.is_null()) {
            msg_json["content"] = "";
        } else {
            msg_json["content"] = content_val;
        }
    } else if (in.is_last_user_msg && has_media) {
        // No text but media on the last user message: media-only typed array.
        nlohmann::ordered_json content_array = nlohmann::ordered_json::array();
        append_media_parts(content_array, in.images, in.audios, in.videos);
        msg_json["content"] = content_array;
    } else {
        // Empty content (any role, incl. tool/assistant): templates need a string.
        msg_json["content"] = "";
    }

    if (!in.name.empty()) {
        msg_json["name"] = in.name;
    }
    if (!in.tool_call_id.empty()) {
        msg_json["tool_call_id"] = in.tool_call_id;
    }
    if (!in.reasoning_content.empty()) {
        msg_json["reasoning_content"] = in.reasoning_content;
    }
    if (!in.tool_calls.empty()) {
        try {
            nlohmann::ordered_json tool_calls = nlohmann::ordered_json::parse(in.tool_calls);
            msg_json["tool_calls"] = tool_calls;
            // tool_calls + empty/blank content: use " " not "", because llama.cpp's
            // common_chat_msgs_to_json_oaicompat turns "" into null, which breaks
            // templates that slice message.content[:tool_start_length] (#7324).
            if (!msg_json.contains("content") ||
                (msg_json["content"].is_string() && msg_json["content"].get<std::string>().empty())) {
                msg_json["content"] = " ";
            }
        } catch (const nlohmann::ordered_json::exception&) {
            // Malformed or out-of-range tool_calls JSON: leave content as-is (prior behavior).
        }
    }

    return msg_json;
}

// Merges the chat_template_kwargs the Go layer resolved (model config
// chat_template_kwargs + per-request metadata: enable_thinking, reasoning_effort,
// preserve_thinking, ...) into the OpenAI body handed to
// oaicompat_chat_params_parse. One generic merge: new template levers need no
// C++ change.
//
// reasoning_effort is the one key that is not a plain template variable: it goes
// to the body's top-level "reasoning_effort", the OpenAI field that
// oaicompat_chat_params_parse reads. There upstream turns thinking off for
// "none" and "off" and checks every other level against the levels it probed
// from the chat template at load (an unsupported one is answered with an error
// naming the supported levels), so no level name is known here. Merged into the
// template kwargs instead, the raw value reached the template unchecked, and a
// template with its own vocabulary raised on it (Qwen4-35B-A3B accepts only
// xhigh, high, low and off, so every request with "none" failed).
//
// A reasoning_effort the request body already carries is kept. Shared by the
// streaming (PredictStream) and non-streaming (Predict) paths so the two cannot
// drift.
template <typename Json>
inline void merge_chat_template_kwargs(Json& body, const Json& ctk) {
    if (!ctk.is_object()) {
        return;
    }
    for (const auto& el : ctk.items()) {
        if (el.key() == "reasoning_effort" && el.value().is_string()) {
            if (!body.contains("reasoning_effort")) {
                body["reasoning_effort"] = el.value();
            }
            continue;
        }
        if (!body.contains("chat_template_kwargs")) {
            body["chat_template_kwargs"] = Json::object();
        }
        body["chat_template_kwargs"][el.key()] = el.value();
    }
}

}  // namespace llama_grpc
