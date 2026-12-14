// SPDX-License-Identifier: MIT

#include "stream_replies.h"
#include <nlohmann/json.hpp>
#include <cstdio>
#include <tuple>
#include <vector>

using json = nlohmann::ordered_json;

int main() {
    using Frame = std::tuple<bool, int32_t, bool>;
    std::vector<Frame> frames;
    auto write = [&](const json * chunk, int32_t progress, bool attach) {
        frames.emplace_back(chunk != nullptr, progress, attach);
        return true;
    };
    const json role = json::parse(R"({"choices":[{"delta":{"role":"assistant"}}]})");
    const json content = json::parse(R"({"choices":[{"delta":{"content":"hi"}}]})");

    llama_grpc::write_stream_replies(json(nullptr), 0, write);
    llama_grpc::write_stream_replies(json::array(), 0, write);
    llama_grpc::write_stream_replies(json::array({role, content}), 1, write);
    llama_grpc::write_stream_replies(json::array(), 5, write);
    llama_grpc::write_stream_replies(content, 8, write);
    llama_grpc::write_stream_replies(json::array({content}), 0, write);
    if (frames != std::vector<Frame>{{true, 1, false}, {true, 1, true}, {false, 5, false},
                                     {true, 8, true}, {true, 0, true}}) {
        std::fprintf(stderr, "Unexpected progress, content or chat deltas\n");
        return 1;
    }

    int writes = 0;
    llama_grpc::write_stream_replies(json::array({role, content}), 1, [&](const json *, int32_t, bool) {
        ++writes;
        return false;
    });
    if (writes != 1) {
        std::fprintf(stderr, "Continued writing after disconnect\n");
        return 1;
    }
}
