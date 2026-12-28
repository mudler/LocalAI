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

    // A request that carries only a prompt must ask for the usage chunk too.
    json plain = json::parse(R"({"prompt":"a","stream":true})");
    llama_grpc::request_stream_usage(plain);
    json kept = json::parse(R"({"stream_options":{"other":1,"include_usage":false}})");
    llama_grpc::request_stream_usage(kept);
    json broken = json::parse(R"({"stream_options":null})");
    llama_grpc::request_stream_usage(broken);
    if (plain["stream_options"]["include_usage"] != true ||
        kept["stream_options"]["include_usage"] != true || kept["stream_options"]["other"] != 1 ||
        broken["stream_options"]["include_usage"] != true) {
        std::fprintf(stderr, "The stream request does not ask for usage\n");
        return 1;
    }

    // The usage chunk has no choices. It must still reach the writer.
    frames.clear();
    const json usage = json::parse(R"({"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}})");
    llama_grpc::write_stream_replies(json::array({content, usage}), 1, write);
    if (frames != std::vector<Frame>{{true, 1, true}, {true, 1, true}}) {
        std::fprintf(stderr, "The usage chunk was not written\n");
        return 1;
    }
}
