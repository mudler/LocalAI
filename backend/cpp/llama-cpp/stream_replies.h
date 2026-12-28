// SPDX-License-Identifier: MIT
#pragma once

#include <cstdint>

namespace llama_grpc {

// The OpenAI chat serializer puts the token counts of a stream only in a
// last chunk that the request must ask for. Without it the final Reply has
// zero tokens and zero prompt_tokens, and the caller reports no usage.
template <typename Json>
void request_stream_usage(Json & data) {
    if (!data.contains("stream_options") || !data["stream_options"].is_object()) {
        data["stream_options"] = Json::object();
    }
    data["stream_options"]["include_usage"] = true;
}

// OpenAI chat can turn one decode step into zero or several chunks. Pass
// the same cumulative count on each. A null chunk means progress only.
template <typename Json, typename Write>
void write_stream_replies(const Json & result, int32_t progress, Write write) {
    if (result.is_null()) {
        return; // HTTP begin marker
    }
    if (!result.is_array()) {
        write(&result, progress, true);
        return;
    }
    if (result.empty() && progress > 0) {
        write(nullptr, progress, false);
        return;
    }
    for (const auto & chunk : result) {
        // The role and first content chunk share the same parser diffs.
        const bool role = chunk.contains("choices") && !chunk["choices"].empty() &&
                          chunk["choices"][0].value("delta", Json::object()).contains("role");
        if (!write(&chunk, progress, !role)) {
            break;
        }
    }
}

} // namespace llama_grpc
