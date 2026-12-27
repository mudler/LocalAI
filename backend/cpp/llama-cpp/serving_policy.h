// SPDX-License-Identifier: MIT

#pragma once

// Scheduling decisions of the paged serving mode (model options paged_kv,
// prefill_budget, kv_output_reserve, paged_preempt).
//
// The hooks in patches/0002-paged-serving.patch call these functions from the
// llama.cpp server loop. All the arithmetic lives here, free of llama.cpp
// types, so it can be tested on its own (serving_policy_test.cpp) and so a
// llama.cpp bump only has to re-anchor the hooks, not re-derive the policy.
// See backend/cpp/llama-cpp/PATCHES.md.
//
// prepare.sh copies this file into llama.cpp/tools/server/ before the patch
// is compiled. Standard library only.

#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <optional>
#include <string>
#include <vector>

namespace serving_policy {

// Number of prompt tokens the server may add to the batch in this step.
//
// budget   the prefill_budget option (0 = off).
// n_decode decode tokens already in the batch (they are added first).
// n_batch  the logical batch size, the hard limit of one step.
//
// With the budget off, the result is n_batch: the stock limit, so the fill
// loop does not change. With the budget on, decode gets its tokens first and
// prefill gets what is left of the budget, but never less than a quarter of
// it, so a long prompt still advances when many streams decode.
inline int32_t prefill_tokens_this_step(int32_t budget, int32_t n_decode, int32_t n_batch) {
    if (budget <= 0) {
        return n_batch;
    }
    const int32_t n = std::max(budget - n_decode, budget / 4);
    return std::clamp(n, (int32_t) 1, std::max((int32_t) 1, n_batch));
}

// Whether the prefill budget holds back a prompt of n_prompt tokens. Only
// prompts longer than long_min are held back (all of them when long_min is 0
// or less): short prompts that arrive together are read whole, as without a
// budget, while a long prompt is still read in budget-sized chunks so the
// streams that decode next to it keep a short gap. Spreading a burst of short
// prompts over budget-sized steps cost 4-5% of throughput and doubled ITL p99
// in bursts of 16 and 32 requests, with nothing to protect.
inline bool budget_applies(int64_t n_prompt, int32_t long_min) {
    return long_min <= 0 || n_prompt > long_min;
}

// Default of prefill_long with paged serving.
constexpr int32_t default_prefill_long = 1024;

// prefill_budget value that asks for the adaptive budget below.
constexpr int32_t prefill_budget_adaptive = -1;

// Adaptive prefill budget: how many tokens one step may spend, given how many
// streams are decoding. With no stream or one stream decoding a long prompt
// may use the whole batch; as more streams decode, each step spends fewer
// tokens on prompts, so every stream keeps a short gap between its tokens.
// Non-increasing in n_decoding: n_batch for 0 and 1, then 2048 / n_decoding,
// never below 128 and never above n_batch.
inline int32_t adaptive_prefill_budget(int32_t n_decoding, int32_t n_batch) {
    const int32_t hi = std::max((int32_t) 1, n_batch);
    if (n_decoding <= 1) {
        return hi;
    }
    return std::min(hi, std::max((int32_t) 128, (int32_t) (2048 / n_decoding)));
}

// Decoding streams the adaptive budget protects in this step: the streams that
// were already decoding when the oldest prompt the budget holds back arrived.
//
// t_decode       when each decoding stream started to decode (0 when unknown:
//                such a stream counts as protected).
// t_prompt_first arrival of the oldest prompt the budget holds back, < 0 when
//                no such prompt waits (then every decoding stream counts).
//
// A stream that started to decode after that prompt arrived was not waiting
// for its tokens when the prompt came in. Mostly it is one of the same burst
// that finished its own prompt first. Counting it shrank every step of the
// burst: 32 equal 4K-token prompts were read in chunks of 100-400 tokens, and
// each chunk paid the full fixed cost of a prompt step.
inline int32_t protected_streams(const std::vector<int64_t> & t_decode, int64_t t_prompt_first) {
    if (t_prompt_first < 0) {
        return (int32_t) t_decode.size();
    }
    int32_t n = 0;
    for (const int64_t t : t_decode) {
        n += t < t_prompt_first;
    }
    return n;
}

// The budget of this step for a prefill_budget option: a fixed value (> 0),
// off (0), or adaptive (< 0). For the adaptive budget, n_decoding is the
// count of protected_streams.
inline int32_t step_prefill_budget(int32_t option, int32_t n_decoding, int32_t n_batch) {
    if (option < 0) {
        return adaptive_prefill_budget(n_decoding, n_batch);
    }
    return option;
}

// The most tokens one step may hold. A longer prompt chunk (prompt_chunk.h)
// raises n_batch at load, also when the server has several slots. A step then
// reads a long prompt in whole chunks only while no slot decodes: when one or
// more slots decode, the step holds at most cap tokens, the batch size the
// load had before the chunk, so the gap between the tokens of those slots
// stays what it was. The prefill budget then works inside that limit.
//
// n_batch      the logical batch size of the context (the chunk).
// n_generating slots that add a decode token to this step.
// cap          common_params::prefill_step_cap, 0 = no limit.
inline int32_t step_batch_limit(int32_t n_batch, int32_t n_generating, int32_t cap) {
    if (cap <= 0 || n_generating <= 0) {
        return n_batch;
    }
    return std::max((int32_t) 1, std::min(cap, n_batch));
}

// Whether a prompt step near the end of the prompt makes a context checkpoint.
//
// Upstream makes one at the start of every step that ends within n_ubatch
// tokens of the prompt end, and splits the prompt so that one step starts
// min(n_batch, 4 + n_ubatch) tokens and one 4 tokens before the end (both
// capped at n_batch). With whole-batch steps
// that gives two checkpoints. When the prefill budget or prefill_cap reads the
// prompt in small steps, every step in that window made one: 12 per 4K-token
// prompt with 175-token steps, each a copy of the recurrent state with the GPU
// idle. Keep the first one in the window and the one 4 tokens before the end,
// which the next turn of the conversation restores.
//
// n_prompt   tokens of the prompt.
// n_start    prompt tokens before this step.
// n_ckpt     position of the last checkpoint this request made, -1 if none.
inline bool near_end_checkpoint(int64_t n_prompt, int64_t n_start, int64_t n_ckpt, int32_t n_ubatch, int32_t n_batch) {
    const int64_t n_last   = std::min<int64_t>(n_batch, 4);
    const int64_t n_window = std::min<int64_t>(n_batch, 4 + (int64_t) n_ubatch);
    if (n_prompt - n_start <= n_last) {
        return true;
    }
    return n_ckpt < n_prompt - n_window;
}

// Free cells a request must find beyond its prompt before it starts.
// n_predict is the request's output limit, -1 when it has none: a request
// that asks for fewer tokens than the reserve only needs room for those.
inline int64_t effective_reserve(int64_t reserve, int64_t n_predict) {
    if (reserve <= 0) {
        return 0;
    }
    if (n_predict >= 0) {
        return std::min(reserve, n_predict);
    }
    return reserve;
}

enum class admit_result {
    ADMIT,      // start (or resume) the prompt now
    PURGE_IDLE, // drop the cached cells of one idle or waiting slot, then ask again
    WAIT,       // try again in a later step
};

// What the server knows about the KV pool when it asks for admission.
struct pool_view {
    int64_t n_pool        = 0;     // cells in the unified KV cache
    int64_t n_used        = 0;     // cells held by every other slot (estimate, may count shared cells twice)
    int64_t n_pending     = 0;     // cells the other running slots still claim, see slot_claim()
    int32_t n_active      = 0;     // other slots that are admitted and still running
    bool    idle_cells    = false; // an idle or waiting slot still holds cached cells it can drop
    bool    older_waiting = false; // an older request waits for admission (first come, first served)
};

// Decides if a request that needs n_need cells (prompt plus reserve) can start.
// A request alone on the server is always admitted: when it does not fit, the
// existing context-size checks reject it with their own error.
inline admit_result admit(const pool_view & v, int64_t n_need) {
    if (v.n_active == 0 && !v.older_waiting) {
        return v.idle_cells && v.n_pool - v.n_used < n_need ? admit_result::PURGE_IDLE : admit_result::ADMIT;
    }
    if (v.older_waiting) {
        return admit_result::WAIT;
    }
    if (v.n_pool - v.n_used - v.n_pending >= n_need) {
        return admit_result::ADMIT;
    }
    return v.idle_cells ? admit_result::PURGE_IDLE : admit_result::WAIT;
}

// Cells a running slot still claims for admission purposes: the rest of its
// prompt plus the part of its output reserve it has not generated yet. Holding
// the reserve of running slots is what lets every admitted request finish
// without preemption when the reserve covers its output.
inline int64_t slot_claim(int64_t n_prompt_left, int64_t n_reserve, int64_t n_generated) {
    return std::max((int64_t) 0, n_prompt_left) + std::max((int64_t) 0, n_reserve - n_generated);
}

// Cells a preempted request needs to be admitted again: its tokens plus a
// reserve of at least twice kv_output_reserve and at least 256 cells. The
// extra room keeps a resumed stream from being preempted again right away.
inline int64_t resume_need(int64_t n_tokens, int64_t reserve) {
    return n_tokens + std::max<int64_t>(2 * std::max<int64_t>(reserve, 0), 256);
}

// Whether the RAM stash of preempted slots that cannot be recomputed (multimodal
// prompts, aLoRA) can take need more bytes on top of held. The cap is cache_ram
// in MiB, as for the prompt cache: -1 has no limit, 0 turns the stash off.
inline bool stash_fits(uint64_t held, uint64_t need, int64_t cap_mib) {
    if (cap_mib < 0) {
        return true;
    }
    return cap_mib > 0 && held + need <= (uint64_t) cap_mib * 1024 * 1024;
}

// Cells one slot needs in the next step.
// generating: one cell for the sampled token plus one per draft token.
// prefilling: the rest of its prompt (or of its resume buffer).
inline int64_t slot_demand(bool generating, int64_t n_draft_max, int64_t n_prompt_left) {
    if (generating) {
        return 1 + std::max((int64_t) 0, n_draft_max);
    }
    return std::max((int64_t) 0, n_prompt_left);
}

// True when the running slots need more cells than the pool has.
inline bool pool_short(int64_t n_pool, int64_t n_used, int64_t n_demand) {
    return n_used + n_demand > n_pool;
}

// How many times one request may be preempted while another slot can be
// preempted instead. Without a cap the youngest request can be preempted
// again each time it resumes, and never finish while the pool stays full.
constexpr int paged_max_preemptions = 2;

struct victim_candidate {
    int     id_slot     = -1;
    int64_t age         = 0;     // larger is younger (the task id, given on arrival)
    bool    resumable   = false; // can be rebuilt by recomputing its tokens
    int     n_preempted = 0;     // times this request was preempted already
    int64_t n_cells     = 0;     // cells the slot holds: what a recompute costs
};

// Picks the slot to preempt when the pool is short.
//
// Returns an index into c, or -1 when nothing may be preempted. In order:
//   1. a resumable slot preempted fewer than paged_max_preemptions times,
//   2. a resumable slot (the cap gives way only to avoid failing a request),
//   3. a slot that cannot be resumed (a draft model, a multimodal prompt, a score
//      fork, recurrent or hybrid memory): it fails with a retryable error.
// Within a group, the slot holding the fewest cells goes, as it costs the
// least to recompute; the youngest breaks a tie.
// The only running slot is never preempted, so one request always makes progress.
inline int pick_victim(const std::vector<victim_candidate> & c) {
    if (c.size() < 2) {
        return -1;
    }
    int best = -1;
    for (int pass = 0; pass < 3 && best < 0; pass++) {
        for (int i = 0; i < (int) c.size(); i++) {
            const bool ok = pass == 0 ? c[i].resumable && c[i].n_preempted < paged_max_preemptions
                          : pass == 1 ? c[i].resumable
                                      : !c[i].resumable;
            if (ok && (best < 0 || c[i].n_cells < c[best].n_cells ||
                       (c[i].n_cells == c[best].n_cells && c[i].age > c[best].age))) {
                best = i;
            }
        }
    }
    return best;
}

// Cells of one slot for the pool count, and where they came from: a slot that
// copied another slot's prompt (parallel completions, a shared prompt prefix)
// shares its first `shared` cells with slot `src` instead of owning them.
struct slot_cells {
    int64_t cells  = 0;
    int     src    = -1; // index of the slot it copied from, -1 if none
    int64_t shared = 0;  // cells copied from src
};

// Cells in use, each counted once. A shared cell is counted for the source
// slot only, and only while both slots still hold it.
inline int64_t unique_cells(const std::vector<slot_cells> & s) {
    int64_t n = 0;
    for (const auto & x : s) {
        n += std::max((int64_t) 0, x.cells);
    }
    for (int i = 0; i < (int) s.size(); i++) {
        const int src = s[i].src;
        if (src < 0 || src >= (int) s.size() || src == i) {
            continue;
        }
        n -= std::max((int64_t) 0, std::min({ s[i].shared, s[i].cells, s[src].cells }));
    }
    return n;
}

// Slot count when paged serving is on and neither the model options nor the
// environment set parallel: with one slot the pool has a single user and the
// mode does nothing.
constexpr int paged_default_parallel = 8;

// Default of prefill_budget with paged serving, when the model does not set
// it. Adaptive: one long prompt with no stream or one stream decoding gets the
// whole n_batch per step, and the budget shrinks as more streams decode (see
// adaptive_prefill_budget). A fixed budget threw away a larger n_batch: on a
// GB10 with one 64K-token prompt and n_batch 2048, a budget of 256 gave 39%
// less prefill throughput than the adaptive budget. To go back to a fixed
// budget, set a positive value here.
constexpr int32_t default_prefill_budget_paged = prefill_budget_adaptive;

// The prefill budget a model runs with. An explicit prefill_budget option
// always wins. Without one, the budget is off when paged serving is off, so
// prompts are read in n_batch steps as in upstream llama.cpp; with paged
// serving it is default_prefill_budget_paged.
inline int32_t resolve_prefill_budget(const std::optional<int> & option, bool paged_on) {
    if (option) {
        return *option;
    }
    return paged_on ? default_prefill_budget_paged : 0;
}

// Whether paged serving runs for a model, and what to tell the user.
struct paged_choice {
    bool        on = false;
    std::string info;  // set when paged serving is turned off on its own: log it once
    std::string error; // set when the model asks for paged_kv:true with an option it cannot run with
};

// Paged serving is on unless the model sets paged_kv:false. It needs the
// unified KV cache and continuous batching, and cannot run with context shift.
// When one of those is set the other way, paged serving turns itself off with
// an info line, unless the model asked for paged_kv:true explicitly: then the
// load fails, so the user sees the conflict.
//
// paged_kv: the model option, unset when the model does not set it.
inline paged_choice resolve_paged(const std::optional<bool> & paged_kv, bool kv_unified, bool ctx_shift, bool cont_batching) {
    paged_choice c;
    if (paged_kv && !*paged_kv) {
        return c;
    }
    std::string why;
    if (!kv_unified) {
        why = "kv_unified:false";
    } else if (ctx_shift) {
        why = "context_shift";
    } else if (!cont_batching) {
        why = "cont_batching:false";
    }
    if (why.empty()) {
        c.on = true;
    } else if (paged_kv) {
        c.error = "paged_kv cannot be used with " + why + "; remove " + why + " or paged_kv";
    } else {
        c.info = "paged serving is off because the model sets " + why;
    }
    return c;
}

// Shortest prefix worth attaching to: below it the prompt is cheap to read again.
constexpr int32_t paged_min_attach = 256;

// Whether a slot should start from another slot's cells: they cover at least
// paged_min_attach prompt tokens and more than the slot's own cache does.
inline bool should_attach(int32_t n_own, int32_t n_other) {
    return n_other >= paged_min_attach && n_other > n_own;
}

// Whether speculative drafting is paused, with hysteresis: it pauses when more
// than n_max streams decode and resumes only when at most n_max - n_max/4 do
// (at least one fewer, except for n_max 1, which resumes at one stream: a
// count of one is the limit itself and idle-only would never resume under
// load), so a count that hovers at the limit does not flip it every step.
// n_max <= 0 never pauses.
inline bool spec_paused(bool paused, int32_t n_streams, int32_t n_max) {
    if (n_max <= 0) {
        return false;
    }
    if (!paused) {
        return n_streams > n_max;
    }
    return n_streams > n_max - (n_max >= 2 ? std::max((int32_t) 1, n_max / 4) : 0);
}

// Default of spec_max_streams: drafting pauses above this many decoding streams.
constexpr int default_spec_max_streams = 4;

// The drafters of a model, as the default of spec_adaptive sees them.
enum class drafter_kind {
    draft_model, // a separate draft model: draft-simple, eagle3
    ngram,       // the n-gram family: no draft model
    other,       // MTP (mixed on GB10), DFlash, DSpark and the rest (not measured)
    mtp,         // the model's own MTP head (for resolve_spec_adaptive: as other)
    block,       // DFlash, DFlash2, DSpark, LiliCorr: a block per step (as other)
};

// Whether the adaptive draft length (spec_adaptive, patches/0017) is on. The
// model option wins, then a --spec-adaptive / --no-spec-adaptive passthrough
// flag. Without either it is on for a draft model, where it measured faster
// than a fixed draft length, and off for the n-gram family, where it did not.
// Drafters not measured yet keep it off, also when chained with a draft model.
inline bool resolve_spec_adaptive(std::optional<bool> option,
                                  std::optional<bool> flag,
                                  const std::vector<drafter_kind> & drafters) {
    if (option) {
        return *option;
    }
    if (flag) {
        return *flag;
    }
    bool draft_model = false;
    for (const drafter_kind k : drafters) {
        if (k == drafter_kind::other || k == drafter_kind::mtp || k == drafter_kind::block) {
            return false;
        }
        draft_model = draft_model || k == drafter_kind::draft_model;
    }
    return draft_model;
}

// How the draft length is chosen (spec_mode, patches/0017).
//   automatic: llama.cpp measures drafting and plain decoding as it serves and
//              keeps the faster one for the current load; when it drafts, the
//              length is adaptive up to spec_n_max. The drafter stays idle
//              while plain decoding is chosen.
//   adaptive:  always draft; adaptive length up to spec_n_max.
//   fixed:     always draft spec_n_max tokens (upstream behaviour).
//   off:       no drafting; the drafter types are cleared.
enum class spec_mode { automatic, adaptive, fixed, off };

inline std::optional<spec_mode> parse_spec_mode(const std::string & s) {
    if (s == "auto" || s == "automatic") {
        return spec_mode::automatic;
    }
    if (s == "adaptive") {
        return spec_mode::adaptive;
    }
    if (s == "fixed") {
        return spec_mode::fixed;
    }
    if (s == "off" || s == "none") {
        return spec_mode::off;
    }
    return std::nullopt;
}

inline const char * spec_mode_name(spec_mode m) {
    switch (m) {
        case spec_mode::automatic: return "auto";
        case spec_mode::adaptive:  return "adaptive";
        case spec_mode::fixed:     return "fixed";
        case spec_mode::off:       return "off";
    }
    return "auto";
}

// The draft ceiling of automatic mode when neither the model nor a flag sets
// spec_n_max (and spec_p_min): the longest draft the mode may choose. The
// mode measures, so the ceiling only bounds a probe; 0 keeps llama.cpp's
// value. A block drafter (DFlash family) clamps it to its block size - 1.
struct draft_ceiling {
    int   n_max = 0;
    float p_min = -1.0f; // < 0: keep llama.cpp's value
    int   max_streams = 0; // spec_max_streams of automatic mode (0: never pause)
};

// MTP with a p_min the model set above 0 keeps the one-stream pause (spec_max_streams 1) unless the model
// sets that too. Many streams draft with p_min 0; with the usual 0.75 a verify step cost up to four plain
// ones (Qwen4-35B-A3B on Thor, 8 streams), and a short request paid that for every trial of the guard.
inline bool auto_keeps_mtp_pause(const std::vector<drafter_kind> & drafters, bool p_min_set, float p_min) {
    return p_min_set && p_min > 0.0f &&
           std::find(drafters.begin(), drafters.end(), drafter_kind::mtp) != drafters.end();
}

// Streams above which automatic mode pauses the MTP head by default on this device, 0 for never.
// `strix_vulkan` is the device test of the caller (every GPU of the load is an AMD Strix Halo, gfx1151,
// on the Vulkan backend). There drafting pays with 1 and 2 streams (Qwen4-35B-A3B: +10% to +58% with one
// stream, -1% to +22% with two), but a verify step of 4 or 8 streams costs more than the tokens it gains:
// automatic mode ran 4% to 15% below plain decoding with 4 streams and 8% below to 5% above with 8. The pause
// runs plain decoding near its own speed (1% to 4% below it), where the automatic guard still pays for
// the drafter and its trial windows. The model option spec_max_streams wins.
constexpr int strix_vulkan_mtp_max_streams = 2;

inline int auto_mtp_pause_streams(const std::vector<drafter_kind> & drafters, bool strix_vulkan) {
    const bool mtp = std::find(drafters.begin(), drafters.end(), drafter_kind::mtp) != drafters.end();
    return strix_vulkan && mtp ? strix_vulkan_mtp_max_streams : 0;
}

// The MTP ceiling of automatic mode: 6, or 16 with LLAMA_LOCALAI_MTP_WIDE=1 (localai_mtp_wide), which also
// gives the mode its floor arm of two tokens (draft_policy.h, patches/0311). Qwen4-35B-A3B NVFP4, greedy,
// one stream, 3 alternated rounds, wide against 6 on NVIDIA Thor: all prompts +12.8%, lists +18.5%, code
// +17.7%, series +16.5%, JSON +13.8%, tables +2.2% (all in every round), prose +2.1%. On lists and series
// a draft of 6 is accepted in full, so 6 binds there. Without the floor arm a ceiling of 16 lost up to 6.5%
// on prose; with a floor of one token prose was 2.1% slower in every round. GB10: a ceiling of 16 was equal
// overall (lists +14%, code -10%, tables -8%) and 8 was 4% slower in every round, so wide is on by default
// on Thor only. A discrete GPU is not measured. 32 was slower than 16 on Thor. NemoChonk Nano with its
// separate MTP draft file on Thor: 16 with a floor of one token -8.5% and a ceiling of 16 alone -2.5%, every
// round, so the default leaves such a load at 6 (grpc-server.cpp).
constexpr int mtp_ceiling      = 6;
constexpr int mtp_ceiling_wide = 16;
constexpr int mtp_ceiling_max  = 32;

// The value of LLAMA_LOCALAI_MTP_CEILING: a whole number from 1 to mtp_ceiling_max is the MTP ceiling of
// automatic mode on any device, with or without LLAMA_LOCALAI_MTP_WIDE; anything else, or no value, leaves
// the ceiling to mtp_auto_ceiling. spec_n_max still wins.
inline std::optional<int> parse_mtp_ceiling_env(const char * v) {
    if (v == nullptr || *v == '\0') {
        return std::nullopt;
    }
    char * end = nullptr;
    const long n = std::strtol(v, &end, 10);
    if (*end != '\0' || n < 1 || n > mtp_ceiling_max) {
        return std::nullopt;
    }
    return (int) n;
}

// LLAMA_LOCALAI_MTP_WIDE: only 1 turns it on (the value the option localai_mtp_wide and the Thor default write).
inline bool parse_mtp_wide_env(const char * v) {
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

inline int mtp_auto_ceiling(std::optional<int> ceiling_env, bool wide) {
    return ceiling_env ? *ceiling_env : wide ? mtp_ceiling_wide : mtp_ceiling;
}

inline draft_ceiling auto_draft_ceiling(const std::vector<drafter_kind> & drafters, int mtp_n_max = mtp_ceiling) {
    draft_ceiling c;
    for (const drafter_kind k : drafters) {
        switch (k) {
            case drafter_kind::draft_model:
                c.n_max = std::max(c.n_max, 16);
                break;
            case drafter_kind::mtp:
                // No pause: with several streams the policy drafts a short fixed length
                // while it pays (draft_policy.h, mode_params::multi_streams)
                c.n_max = std::max(c.n_max, mtp_n_max);
                c.p_min = 0.75f;
                c.max_streams = 0;
                break;
            case drafter_kind::block:
                c.n_max = std::max(c.n_max, 16);
                break;
            case drafter_kind::ngram:
            case drafter_kind::other:
                break;
        }
    }
    return c;
}

// Whether a device keeps fixed drafting as the default for these drafters.
// On NVIDIA Thor (Qwen3-8B with a Qwen3-0.6B draft model, greedy, code and
// prose) automatic mode was 14% to 27% slower than fixed drafts of
// llama.cpp's default length (3) at 1, 2 and 4 streams. Its draft lengths
// go up to 16, and a ceiling of 4 was still 6% to 13% slower at 4 streams.
// MTP keeps automatic mode on Thor: fixed drafting lost 6% to 7% on prose at
// 1 and 2 streams there. `thor`
// is the device test of the caller (NVIDIA Thor runs the model);
// `draft_simple_only` says every drafter is a plain draft model (not EAGLE3,
// which was not measured).
inline bool device_fixed_draft(bool thor, bool draft_simple_only, const std::vector<drafter_kind> & drafters) {
    if (!thor || !draft_simple_only || drafters.empty()) {
        return false;
    }
    for (const drafter_kind k : drafters) {
        if (k != drafter_kind::draft_model) {
            return false;
        }
    }
    return true;
}

// Draft length of MTP when the default is a fixed one (mtp_draft_default).
constexpr int mtp_fixed_n_max = 2;

// The value of LLAMA_LOCALAI_MTP_FIXED: 1, on or true force fixed drafting of mtp_fixed_n_max tokens at every
// number of streams on any device; 0, off or false keep automatic mode everywhere; anything else, or no
// value, leaves the device to decide.
inline std::optional<bool> parse_mtp_fixed_env(const char * v) {
    if (v == nullptr) {
        return std::nullopt;
    }
    const std::string s = v;
    if (s == "1" || s == "on" || s == "true") {
        return true;
    }
    if (s == "0" || s == "off" || s == "false") {
        return false;
    }
    return std::nullopt;
}

enum class mtp_draft { controller, fixed, fixed_many };

// The default draft policy of these drafters. `controller`: automatic mode as before. `fixed`: fixed mode, n_max
// mtp_fixed_n_max, p_min 0, at every number of streams (only LLAMA_LOCALAI_MTP_FIXED=1 asks for it).
// `fixed_many`: automatic mode, so one stream keeps the controller, and from two streams a fixed draft of
// mtp_fixed_n_max tokens at every step, with no probe steps and no verdicts (draft_policy.h, multi_fixed).
// Only for a load whose every drafter is the model's own MTP head; DFlash2, the other block drafters, draft
// models and n-gram keep their defaults. `device` is true on the NVIDIA GB10 and Thor, where it measured
// (Qwen4-35B-A3B, greedy, the real server, unified KV, 3 rounds, fixed 2 against the controller): with two
// streams +7% to +11% on the GB10 and +7.5% to +9.3% on Thor (round means), with four streams -0.4% to +5.0%
// on the GB10 and +4.9% to +9.2% on Thor. With one stream fixed 2 lost on some prompts (-3% to -13% on the GB10,
// -5% to -7% on Thor), which is why one stream keeps the controller. `env` is LLAMA_LOCALAI_MTP_FIXED
// (parse_mtp_fixed_env): it decides when it is set.
inline mtp_draft mtp_draft_default(std::optional<bool> env, bool device, const std::vector<drafter_kind> & drafters) {
    if (drafters.empty()) {
        return mtp_draft::controller;
    }
    for (const drafter_kind k : drafters) {
        if (k != drafter_kind::mtp) {
            return mtp_draft::controller;
        }
    }
    if (env) {
        return *env ? mtp_draft::fixed : mtp_draft::controller;
    }
    return device ? mtp_draft::fixed_many : mtp_draft::controller;
}

// The draft mode. The spec_mode model option wins, then the older
// spec_adaptive option (true: adaptive, false: fixed), then a passthrough flag
// (--spec-auto, --spec-adaptive and their --no- forms, already folded into
// `flag` by the caller). Without any of them the mode is automatic for every
// drafter when the build has it (`have_auto`), else the spec_adaptive default.
// `device_fixed` (device_fixed_draft) makes the default fixed instead.
inline spec_mode resolve_spec_mode(std::optional<spec_mode> option,
                                   std::optional<bool> adaptive_option,
                                   std::optional<spec_mode> flag,
                                   bool have_auto,
                                   const std::vector<drafter_kind> & drafters,
                                   bool device_fixed = false) {
    spec_mode m;
    if (option) {
        m = *option;
    } else if (adaptive_option) {
        m = *adaptive_option ? spec_mode::adaptive : spec_mode::fixed;
    } else if (flag) {
        m = *flag;
    } else if (device_fixed) {
        m = spec_mode::fixed;
    } else if (have_auto) {
        m = spec_mode::automatic;
    } else {
        m = resolve_spec_adaptive(std::nullopt, std::nullopt, drafters) ? spec_mode::adaptive : spec_mode::fixed;
    }
    if (m == spec_mode::automatic && !have_auto) {
        m = spec_mode::adaptive;
    }
    return m;
}

// Order of waiting requests (the deferred queue, the pool admission wait and
// the prompt fill of each step). Classes come from the request priority
// (-1 batch, 0 default, 1 interactive, as upstream's server_task::priority).
struct order_params {
    bool    by_cache     = true;          // within a class, fewest uncached prompt tokens first
    int64_t aging_us     = 20 * 1000000;  // a waiting request gains one class per aging_us (0: no aging)
    int32_t max_overtake = 8;             // after this many younger requests went first, go by arrival
    int64_t max_wait_us  = 30 * 1000000;  // after this long waiting, go by arrival (0: no limit)
};

struct wait_key {
    int32_t klass       = 0; // request priority
    int64_t id          = 0; // task id: arrival order
    int64_t t_wait_us   = 0; // time spent waiting so far
    int64_t n_uncached  = 0; // prompt tokens no cache covers (estimate)
    int32_t n_overtaken = 0; // younger requests that went first
    bool    preempted   = false;
};

constexpr int32_t class_batch       = -1;
constexpr int32_t class_interactive = 1;

// The class a waiting request competes in: its own, raised by one per aging_us waited.
inline int32_t effective_class(const wait_key & k, const order_params & p) {
    int64_t c = k.klass;
    if (p.aging_us > 0) {
        c += k.t_wait_us / p.aging_us;
    }
    return (int32_t) std::min<int64_t>(std::max<int64_t>(c, class_batch), class_interactive);
}

// A starved request is served by arrival, ahead of the size order: it was
// preempted, overtaken too often, or waited too long.
inline bool starved(const wait_key & k, const order_params & p) {
    return k.preempted || k.n_overtaken >= p.max_overtake || (p.max_wait_us > 0 && k.t_wait_us >= p.max_wait_us);
}

// True when a goes before b. Higher class first; within a class starved
// requests first, by arrival; then fewest uncached tokens; then arrival.
inline bool goes_before(const wait_key & a, const wait_key & b, const order_params & p) {
    const int32_t ca = effective_class(a, p);
    const int32_t cb = effective_class(b, p);
    if (ca != cb) {
        return ca > cb;
    }
    const bool sa = starved(a, p);
    const bool sb = starved(b, p);
    if (sa != sb) {
        return sa;
    }
    if (!sa && p.by_cache && a.n_uncached != b.n_uncached) {
        return a.n_uncached < b.n_uncached;
    }
    return a.id < b.id;
}

// Default of prefill_cap with paged serving.
constexpr int default_prefill_cap = 512;

// Per-request prefill cap: the most prompt tokens one request may add in a
// step while other requests also read prompts. Alone, a request gets the step.
inline int32_t request_prefill_cap(int32_t cap, int32_t n_prefilling, int32_t n_fill) {
    if (cap <= 0 || n_prefilling <= 1) {
        return n_fill;
    }
    return std::min(cap, n_fill);
}

// Fewest cells trimmed from an idle slot at once, so a pool that stays short
// by one cell per step does not trim (and log) one cell per step.
constexpr int64_t paged_min_trim = 256;

// How many tail cells to trim from an idle slot to free n_short cells: at
// least paged_min_trim, and all of them when the memory cannot drop a
// partial sequence.
inline int64_t idle_trim(int64_t n_cells, int64_t n_short, bool partial_ok) {
    if (n_cells <= 0 || n_short <= 0) {
        return 0;
    }
    return partial_ok ? std::min(n_cells, std::max(n_short, paged_min_trim)) : n_cells;
}

} // namespace serving_policy
