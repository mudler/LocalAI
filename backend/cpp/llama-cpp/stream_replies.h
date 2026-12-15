// SPDX-License-Identifier: MIT
#pragma once

#include <cstdint>

namespace llama_grpc {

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
