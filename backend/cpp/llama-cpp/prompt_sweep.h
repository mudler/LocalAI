// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>

#pragma once

// The prompt sweep (model option localai_prompt_sweep, variable
// LLAMA_LOCALAI_PROMPT_SWEEP): how many prompt tokens one llama_decode call
// takes on a model that skips its last layers for most of a prompt.
//
// DeepSeek V4.1 reads its compressed K/V from source layers. The layers after
// the last source are needed only for the attention window before the last
// token of a llama_decode call, and llama.cpp skips them for every other
// micro-batch of the call. The server gives one micro-batch per call, so the
// skip never saves a whole pass: every micro-batch runs all the layers. With
// experts that stream from disk each of these passes reads experts for a few
// rows. A longer call, cut into the same micro-batches, runs these layers once
// per call.
//
// patches/0344 calls this after the memory fit. The micro-batch, and with it
// the compute buffer, stays as it is. Standard library only.

#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <string>

namespace localai_prompt_sweep {

// Tokens per call when the switch is on without a size.
constexpr uint32_t default_tokens = 16384;

struct input {
    const char * env        = nullptr; // LLAMA_LOCALAI_PROMPT_SWEEP
    std::string  arch;                 // general.architecture of the model
    bool         moe_cache  = false;   // the experts are read through the MoE cache
    bool         embeddings = false;   // every token is an output
    bool         drafter    = false;   // a draft or MTP context follows the calls of the target
    uint32_t     n_ctx      = 0;       // 0 when it is not known
    uint32_t     n_batch    = 0;
    uint32_t     n_ubatch   = 0;
};

// The logical batch of the context: a multiple of the micro-batch, or n_batch
// when the sweep is off or does not apply.
inline uint32_t batch_size(const input & in) {
    uint32_t want = default_tokens;
    if (in.env != nullptr && *in.env != '\0') {
        const std::string v(in.env);
        if (v == "0" || v == "false") {
            return in.n_batch;
        }
        char * end = nullptr;
        const long n = std::strtol(in.env, &end, 10);
        if (*end == '\0' && n > 1) {
            want = (uint32_t) std::min<long>(n, 1 << 20);
        }
    }
    if (in.arch != "deepseek41" || !in.moe_cache || in.embeddings || in.drafter || in.n_ubatch == 0) {
        return in.n_batch;
    }
    if (in.n_ctx > 0) {
        want = std::min(want, in.n_ctx);
    }
    want -= want % in.n_ubatch;
    return std::max(want, in.n_batch);
}

// The prompt tokens one server step may take. The long call holds back every
// other request until it ends, so only a request that is alone gets it.
inline int32_t step_batch(int32_t n_batch_ctx, int32_t n_batch_base, int32_t n_processing) {
    return n_batch_ctx > n_batch_base && n_processing > 1 ? n_batch_base : n_batch_ctx;
}

} // namespace localai_prompt_sweep
