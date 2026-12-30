// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>

#pragma once

// The prompt chunk of the Maximum level of faster prompts (model option
// localai_prompt_chunk, variable LLAMA_LOCALAI_PROMPT_CHUNK).
//
// Unset, the chunk follows the localai.moe.fp4 node (variable
// LLAMA_LOCALAI_EXT_MOE_FP4): when the node is asked for on an NVIDIA GB10, the
// model has NVFP4 experts and the memory is free for the second copy of the
// experts that the node keeps, the chunk is on. The node reads every expert
// weight once per micro-batch, so a longer one reads them fewer times.
// Unset is also on for a load with one slot (parallel 1) whose GPUs are in the
// class of device_rules.h auto_prompt_chunk_one_slot and whose model has an
// architecture where the longer chunk was measured faster with one slot
// (prompt_chunk_arch_measured): the upstream expert path also reads the expert
// weights once per micro-batch. Elsewhere unset is off. With several slots (paged serving gives 8 to a model
// that does not set parallel) the rule needs localai_prompt_chunk_slots
// (variable LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS, on unless "0" or "false"): a
// step then holds the whole chunk only while no slot decodes, and the batch
// the load had before the chunk while one does (serving_policy.h,
// step_batch_limit), so the gap between the tokens of the decoding slots
// stays what it was. With the switch off the rule needs one slot.
//
// A prompt is read in micro-batches of n_ubatch tokens. Each micro-batch reads
// every weight of the model again, so on a mixture-of-experts model a longer
// micro-batch reads the experts less often. The switch raises the batch and the
// micro-batch of a model whose batch LocalAI chose (not the user) to one larger
// value. The output changes in the last bits, because the kernels sum in
// another order for another batch size, so the switch is off unless the Maximum
// level (or the model option) turns it on, or the rule below. Standard library only.

#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <string>

namespace llama_grpc {

// The chunk size of "1" or "true".
constexpr int32_t prompt_chunk_default = 4096;

// A value of the variable below this is the default; a larger one is taken as it is (tests).
constexpr int32_t prompt_chunk_min_explicit = 256;

// The variable of the switch, read once per call; the model option writes it before the model loads.
inline const char * prompt_chunk_env() { return std::getenv("LLAMA_LOCALAI_PROMPT_CHUNK"); }

// The variable of localai_prompt_chunk_slots.
inline const char * prompt_chunk_slots_env() { return std::getenv("LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS"); }

// localai_prompt_chunk_slots is on unless its variable is "0" or "false".
inline bool prompt_chunk_slots_on(const char * env) {
    return env == nullptr || (std::string(env) != "0" && std::string(env) != "false");
}

struct prompt_chunk_in {
    const char * env           = nullptr; // LLAMA_LOCALAI_PROMPT_CHUNK
    bool         batch_managed = false;   // LocalAI chose the batch, the user did not
    int32_t      n_batch       = 0;       // the batch size the request carries
    int32_t      n_ubatch      = 0;       // the micro-batch size after the model options
    bool         ubatch_option = false;   // the model options carry ubatch (n_ubatch): the user chose the micro-batch,
                                          // also when it is the same number as the batch
    int32_t      n_ctx         = 0;       // the context size, 0 when it is chosen later
    bool         gpu           = false;   // the model runs on a GPU
    bool         embedding     = false;   // an embedding or a rerank model
    int32_t      n_parallel    = 1;       // the slots of the server, as the load configured them
    bool         moe_fp4       = false;   // prompt_chunk_moe_fp4_expected: the node will run (the rule when unset)
    bool         step_cap      = false;   // the server can hold a step to n_batch while a slot decodes, and
                                          // localai_prompt_chunk_slots is on
    bool         one_slot_rule = false;   // the rule for one slot (the rule when unset): the device class and the
                                          // architecture of the model admit it (prompt_chunk_arch_measured)
};

// The architectures (general.architecture of the GGUF) where the 4096 chunk was measured faster than 2048 with one slot
// on the devices of auto_prompt_chunk_one_slot, with the output change inside the accepted budget (PATCHES.md, the rules
// of the prompt chunk). Add an architecture only with such a measurement.
inline bool prompt_chunk_arch_measured(const std::string & arch) {
    return arch == "qwen4exp" || arch == "nemochonk";
}

// The rule for one slot raises only the batch of 2048 that LocalAI picks for these devices. A smaller batch that
// LocalAI picked (512 when the compute buffer of a large context would not fit) stays: the rule must not undo that.
constexpr int32_t prompt_chunk_one_slot_min_batch = 2048;

// The inputs of the rule when the variable is unset. Sizes in bytes.
struct prompt_chunk_moe_fp4_in {
    const char * env          = nullptr; // LLAMA_LOCALAI_EXT_MOE_FP4
    bool         gb10         = false;   // every GPU of the load is an NVIDIA GB10
    uint64_t     expert_bytes = 0;       // the NVFP4 expert tensors of the model file
    uint64_t     model_bytes  = 0;       // all the tensors of the model file
    uint64_t     free_bytes   = 0;       // the free memory of the GPU before the load
};

// The margin above the model and the two copies of the experts, for the
// KV cache and the compute buffer (bytes).
constexpr uint64_t prompt_chunk_moe_fp4_margin = 4ull << 30;

// prompt_chunk_moe_fp4_expected says whether the localai.moe.fp4 node will
// take the experts of this load: the variable asks for it ("1", "true", or "2",
// the measurement value), every GPU is a GB10 (the node runs on compute
// capability 12.0 and 12.1, and only GB10 was measured; a discrete card keeps
// the stock micro-batch), the experts are NVFP4, and the free memory holds the
// model, the second copy of the experts at most half of what is left (the
// rule of the node), and a margin.
inline bool prompt_chunk_moe_fp4_expected(const prompt_chunk_moe_fp4_in & in) {
    if (in.env == nullptr) {
        return false;
    }
    const std::string v(in.env);
    if (v != "1" && v != "true" && v != "2") {
        return false;
    }
    if (!in.gb10 || in.expert_bytes == 0 || in.free_bytes == 0) {
        return false;
    }
    return in.free_bytes >= in.model_bytes + 2 * in.expert_bytes + prompt_chunk_moe_fp4_margin;
}

// Whether the micro-batch is the one LocalAI chose: the user did not set ubatch, and it is the batch. A user-set
// micro-batch that is as large as the batch is the user's all the same, so the option decides, not the sizes. Every
// rule that raises the chunk asks this (the explicit chunk, the rule of the localai.moe.fp4 node, and any later
// Automatic rule), so they leave the same loads alone.
inline bool prompt_chunk_ubatch_is_default(const prompt_chunk_in & in) {
    return !in.ubatch_option && in.n_ubatch == in.n_batch;
}

// prompt_chunk_target returns the size to give to the batch and the micro-batch,
// or 0 when they stay as they are.
inline int32_t prompt_chunk_target(const prompt_chunk_in & in) {
    const bool unset = in.env == nullptr || *in.env == '\0';
    // Unset: the node rule needs one slot, or the step limit. The wider chunk lengthens the gap between
    // the tokens of other requests, so with several slots it runs only in steps where no slot
    // decodes (prompt_chunk_step_cap). The rule for one slot needs one slot. An explicit value works
    // for any slot count.
    // The rule for one slot needs exactly one slot: a wide chunk measured slower with several.
    const bool unset_on = (in.moe_fp4 && (in.n_parallel == 1 || in.step_cap)) || (in.one_slot_rule && in.n_parallel == 1 && in.n_batch >= prompt_chunk_one_slot_min_batch);
    if (unset ? !unset_on : (std::string(in.env) == "0" || std::string(in.env) == "false")) {
        return 0;
    }
    // Only a size that LocalAI chose is raised: an explicit batch or micro-batch is the user's.
    if (!in.batch_managed || !prompt_chunk_ubatch_is_default(in) || !in.gpu || in.embedding) {
        return 0;
    }
    int32_t chunk = prompt_chunk_default;
    char * end = nullptr;
    const long v = unset ? 0 : std::strtol(in.env, &end, 10);
    if (!unset && end != in.env && *end == '\0' && v >= prompt_chunk_min_explicit) {
        chunk = (int32_t) std::min<long>(v, 1 << 20);
    }
    // A prompt cannot be longer than the context, so a bigger chunk is wasted memory.
    if (in.n_ctx > 0) {
        chunk = std::min(chunk, in.n_ctx);
    }
    return chunk > in.n_batch ? chunk : 0;
}

// prompt_chunk_step_cap returns the most tokens of a step while a slot decodes, for a load whose
// chunk is chunk (prompt_chunk_target): the batch before the chunk on a server with several slots
// and the step limit, else 0 (no limit: one slot, or the switch off, as before).
inline int32_t prompt_chunk_step_cap(const prompt_chunk_in & in, int32_t chunk) {
    if (chunk <= 0 || in.n_parallel <= 1 || !in.step_cap) {
        return 0;
    }
    return in.n_batch;
}

} // namespace llama_grpc
