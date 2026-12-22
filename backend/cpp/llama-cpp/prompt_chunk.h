// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>

#pragma once

// The prompt chunk of the Maximum level of faster prompts (model option
// localai_prompt_chunk, variable LLAMA_LOCALAI_PROMPT_CHUNK).
//
// A prompt is read in micro-batches of n_ubatch tokens. Each micro-batch reads
// every weight of the model again, so on a mixture-of-experts model a longer
// micro-batch reads the experts less often. The switch raises the batch and the
// micro-batch of a model whose batch LocalAI chose (not the user) to one larger
// value. The output changes in the last bits, because the kernels sum in
// another order for another batch size, so the switch is off unless the Maximum
// level (or the model option) turns it on. Standard library only.

#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <string>

namespace llama_grpc {

// The chunk size of "1" or "true".
constexpr int32_t prompt_chunk_default = 8192;

// A value of the variable below this is the default; a larger one is taken as it is (tests).
constexpr int32_t prompt_chunk_min_explicit = 256;

// The variable of the switch, read once per call; the model option writes it before the model loads.
inline const char * prompt_chunk_env() { return std::getenv("LLAMA_LOCALAI_PROMPT_CHUNK"); }

struct prompt_chunk_in {
    const char * env           = nullptr; // LLAMA_LOCALAI_PROMPT_CHUNK
    bool         batch_managed = false;   // LocalAI chose the batch, the user did not
    int32_t      n_batch       = 0;       // the batch size the request carries
    int32_t      n_ubatch      = 0;       // the micro-batch size after the model options
    int32_t      n_ctx         = 0;       // the context size, 0 when it is chosen later
    bool         gpu           = false;   // the model runs on a GPU
    bool         embedding     = false;   // an embedding or a rerank model
};

// prompt_chunk_target returns the size to give to the batch and the micro-batch,
// or 0 when they stay as they are.
inline int32_t prompt_chunk_target(const prompt_chunk_in & in) {
    if (in.env == nullptr || *in.env == '\0' || std::string(in.env) == "0" || std::string(in.env) == "false") {
        return 0;
    }
    // Only a size that LocalAI chose is raised: an explicit batch or micro-batch is the user's.
    if (!in.batch_managed || in.n_ubatch != in.n_batch || !in.gpu || in.embedding) {
        return 0;
    }
    int32_t chunk = prompt_chunk_default;
    char * end = nullptr;
    const long v = std::strtol(in.env, &end, 10);
    if (end != in.env && *end == '\0' && v >= prompt_chunk_min_explicit) {
        chunk = (int32_t) std::min<long>(v, 1 << 20);
    }
    // A prompt cannot be longer than the context, so a bigger chunk is wasted memory.
    if (in.n_ctx > 0) {
        chunk = std::min(chunk, in.n_ctx);
    }
    return chunk > in.n_batch ? chunk : 0;
}

} // namespace llama_grpc
