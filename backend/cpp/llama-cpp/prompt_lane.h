// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>

#pragma once

// The prompt lane (patches/0361, prototype, off by default).
//
// The server loop runs one llama_decode at a time. A long prompt of a new
// request is read in chunks that are mixed into the steps of the slots that
// generate, so their tokens stall while the prompt is read. With the lane on
// (LLAMA_LOCALAI_PROMPT_LANE=1) the server keeps a second llama_context on the
// same model, with one sequence of the slot context, and a worker thread that
// owns every llama_decode on it. A long prompt with nothing to reuse is read
// there, beside the decode steps of the other slots, in the steps the normal
// prompt path would take, and the lane takes the context checkpoints the
// normal path would make. At a step boundary the server copies the sequence
// and the checkpoints into the slot of the serving context and reads the last
// tokens (the tail) itself, so the sampling is the one of the normal path.
//
// This file holds the decisions that need no server internals: the switch
// values, the admission rule, the steps and checkpoints of the normal path,
// the tail and the decode pacing. The hooks of
// patches/0361 call them from tools/server/server-context.cpp. Tested by
// prompt_lane_test.cpp. prepare.sh copies this file into llama.cpp/tools/server/.
// Standard library and serving_policy.h only.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <vector>

#include "serving_policy.h" // near_end_checkpoint: the near-end rule of the prompt loop

namespace prompt_lane {

// Default of LLAMA_LOCALAI_PROMPT_LANE_MIN: the smallest prompt part (tokens) that goes to the lane.
constexpr int32_t default_min_tokens = 4096;

// Default of LLAMA_LOCALAI_PROMPT_LANE_SHARE: the share of its own rate that decode keeps while the lane reads.
constexpr double default_share = 0.45;

// Step times kept for the pacing median.
constexpr size_t pace_window = 32;

struct config {
    bool    on         = false;
    int32_t min_tokens = default_min_tokens;
    double  share      = default_share;
};

// The switch: on only for exactly "1". Unset, empty, "0" or anything else is off.
inline bool parse_on(const char * v) {
    return v != nullptr && std::strcmp(v, "1") == 0;
}

// LLAMA_LOCALAI_PROMPT_LANE_MIN: a positive count of tokens, otherwise the default.
inline int32_t parse_min(const char * v) {
    if (v == nullptr || *v == '\0') {
        return default_min_tokens;
    }
    char * end = nullptr;
    const long n = std::strtol(v, &end, 10);
    if (end == v || *end != '\0' || n < 1 || n > INT32_MAX) {
        return default_min_tokens;
    }
    return (int32_t) n;
}

// LLAMA_LOCALAI_PROMPT_LANE_SHARE: a positive number, otherwise the default. 1 or more means no pacing.
inline double parse_share(const char * v) {
    if (v == nullptr || *v == '\0') {
        return default_share;
    }
    char * end = nullptr;
    const double s = std::strtod(v, &end);
    if (end == v || *end != '\0' || !(s > 0.0)) {
        return default_share;
    }
    return s;
}

inline config read_config(const char * on, const char * min, const char * share) {
    config c;
    c.on         = parse_on(on);
    c.min_tokens = parse_min(min);
    c.share      = parse_share(share);
    return c;
}

// What the server knows about a slot that starts to read a prompt.
struct request {
    bool    lane_ready      = false; // the lane exists for this model
    bool    lane_idle       = false; // no other read is in the lane
    int32_t n_generating    = 0;     // OTHER slots that generate now
    int32_t n_prompt        = 0;     // tokens of the prompt
    int32_t n_past          = 0;     // tokens reused from the cache (after the prefix and checkpoint logic)
    int32_t n_tail          = 1;     // tokens the serving context reads itself (see tail_tokens)
    bool    text_only       = true;  // no image or audio chunk in the prompt
    bool    plain_task      = true;  // a completion: not a child or parent, no shared prefix, no split point
    bool    no_lora         = true;  // no LoRA adapter on the request, none applied to the context
    bool    fits            = true;  // the prompt fits in the slot context (no context shift)
};

enum class verdict {
    LANE,       // read the prompt in the lane
    OFF,        // no lane for this model
    SHORT,      // the part to read is shorter than min_tokens: the normal path
    BUSY,       // the lane reads another prompt
    ALONE,      // no other slot generates, nothing to protect
    CACHED,     // a prefix is reused
    MEDIA,      // the prompt has image or audio chunks
    TASK,       // not a plain completion
    LORA,       // a LoRA adapter is involved
    NO_FIT,     // the prompt needs a context shift
    PLAN,       // the checkpoints of the normal path cannot be made in the lane (lane_part::ok false)
};

// Whether a verdict other than LANE deserves a warning: the prompt was long enough
// for the lane and something else kept it on the normal path.
inline bool is_fallback(verdict v) {
    return v != verdict::LANE && v != verdict::OFF && v != verdict::SHORT;
}

inline const char * reason(verdict v) {
    switch (v) {
        case verdict::LANE:   return "read in the lane";
        case verdict::OFF:    return "no lane for this model";
        case verdict::SHORT:  return "prompt shorter than the lane minimum";
        case verdict::BUSY:   return "the lane reads another prompt";
        case verdict::ALONE:  return "no other slot generates";
        case verdict::CACHED: return "a cached prefix is reused";
        case verdict::MEDIA:  return "the prompt has media chunks";
        case verdict::TASK:   return "not a plain completion";
        case verdict::LORA:   return "a LoRA adapter is in use";
        case verdict::NO_FIT: return "the prompt does not fit in the slot context";
        case verdict::PLAN:   return "the lane cannot end its read at the last checkpoint of the normal path";
    }
    return "unknown";
}

// Tokens the lane reads for a prompt of n_prompt tokens: [0, n_prompt - n_tail). 0: nothing to read.
inline int32_t read_count(int32_t n_prompt, int32_t n_tail) {
    const int32_t n = n_prompt - std::max(n_tail, (int32_t) 1);
    return n > 0 ? n : 0;
}

// The admission rule. The order of the checks only decides which reason is reported.
inline verdict admit(const config & c, const request & r) {
    if (!c.on || !r.lane_ready) {
        return verdict::OFF;
    }
    if (r.n_prompt - r.n_past < c.min_tokens) {
        return verdict::SHORT;
    }
    if (!r.text_only) {
        return verdict::MEDIA;
    }
    if (!r.plain_task) {
        return verdict::TASK;
    }
    if (!r.no_lora) {
        return verdict::LORA;
    }
    if (!r.fits) {
        return verdict::NO_FIT;
    }
    if (r.n_past > 0) {
        return verdict::CACHED;
    }
    if (r.n_generating <= 0) {
        return verdict::ALONE;
    }
    if (!r.lane_idle) {
        return verdict::BUSY;
    }
    if (read_count(r.n_prompt, r.n_tail) <= 0) {
        return verdict::SHORT;
    }
    return verdict::LANE;
}

// Tokens at the end of the prompt that the serving context reads itself.
//
// Without context checkpoints the tail is the last token, whose logits the
// sampler reads. When the memory of the model cannot be rolled back partially
// (checkpoints true), the normal prompt path stops a read
// min(n_batch, n_batch_param, 4) tokens before the end of the prompt and makes
// its last checkpoint there. The lane reads up to that point and takes that
// checkpoint itself (see plan_read), so the tail is those last tokens.
inline int32_t tail_tokens(bool checkpoints, int32_t n_batch, int32_t n_batch_param) {
    if (!checkpoints) {
        return 1;
    }
    return std::max(std::min({ n_batch, n_batch_param, (int32_t) 4 }), (int32_t) 1);
}

// What the normal prompt path needs to know to place the context checkpoints of
// one prompt read from position 0 (update_slots in tools/server/server-context.cpp).
struct checkpoint_inputs {
    bool    on            = false; // checkpoints apply: n_ctx_checkpoints > 0, a completion, FULL or RS memory or SWA
    int32_t n_prompt      = 0;     // tokens of the prompt
    int32_t n_batch       = 0;     // tokens of one step (the local n_batch of update_slots)
    int32_t n_batch_param = 0;     // the n_batch option (params_base.n_batch)
    int32_t n_ubatch      = 0;
    int32_t min_step      = 0;     // checkpoint_min_step
    bool    near_end_once = false; // paged serving or a prefill budget: serving_policy::near_end_checkpoint applies
    int32_t think_tail    = -1;    // the think-tail position of the task, -1 or 0: none
    int64_t last_ckpt     = -1;    // n_tokens of the newest checkpoint the slot holds already, -1: none
    std::vector<int32_t> user_starts; // positions where a user message starts
    int32_t last_user     = -1;    // position of the last user message, -1: none
};

// How the normal path reads such a prompt alone in the server, in steps of
// n_batch tokens: the start of every step (cuts, ascending, the first is 0)
// and the starts of the steps before which it makes a checkpoint (checkpoints,
// ascending, a subset of cuts). The whole prompt is covered, the tail too.
struct read_plan {
    std::vector<int32_t> cuts;
    std::vector<int32_t> checkpoints;
};

// The rule of the prompt loop of update_slots, for one slot that reads alone
// and has nothing in its memory, step by step:
//  - a step adds tokens until it holds n_batch of them or the prompt ends. It
//    stops early after a token when the next position is the think tail, or a
//    user message start that is the last user message, or that comes when the
//    slot has no checkpoint, or more than min_step past the newest one, or when
//    min(n_batch, n_batch_param, offset) tokens are left, for the offsets
//    4 + n_ubatch and 4;
//  - before the step that starts at s and ends at e it makes a checkpoint when
//    s > 0 (pos_min >= 0), and s is a user message start, the think tail, or
//    the step is near the end (n_prompt < e + n_ubatch, then, with near_end_once,
//    serving_policy::near_end_checkpoint with the newest checkpoint of this
//    task), or e is the end of the prompt; and also the slot has no checkpoint,
//    s is the last user message, the step is near the end, s is the think tail,
//    or s is more than min_step past the newest checkpoint.
// The newest checkpoint is always the one made last: create_checkpoint never
// evicts the newest. Without checkpoints the steps are plain n_batch steps.
inline read_plan plan_read(const checkpoint_inputs & in) {
    read_plan p;
    const int32_t n = in.n_prompt;
    if (n <= 0 || in.n_batch <= 0) {
        return p;
    }
    std::vector<int32_t> users = in.user_starts;
    std::sort(users.begin(), users.end());
    const auto is_user = [&](int32_t pos) { return std::binary_search(users.begin(), users.end(), pos); };
    const int32_t offsets[] = { 4 + in.n_ubatch, 4 };

    int64_t last = in.last_ckpt; // the newest checkpoint of the slot
    int64_t own  = -1;           // the newest checkpoint of this task
    int32_t pos  = 0;
    while (pos < n) {
        const int32_t s = pos;
        while (pos < n && pos - s < in.n_batch) {
            pos++;
            if (!in.on) {
                continue;
            }
            if (in.think_tail > 0 && pos == in.think_tail) {
                break;
            }
            if (is_user(pos) && (pos == in.last_user || last < 0 || pos > last + in.min_step)) {
                break;
            }
            bool stop = false;
            for (const int32_t off : offsets) {
                const int32_t n_last = std::min({ in.n_batch, in.n_batch_param, off });
                if (n == pos + n_last) {
                    stop = true;
                    break;
                }
            }
            if (stop) {
                break;
            }
        }
        const int32_t e = pos;
        p.cuts.push_back(s);
        if (!in.on) {
            continue;
        }
        bool near_end = n < e + in.n_ubatch;
        if (near_end && in.near_end_once) {
            near_end = serving_policy::near_end_checkpoint(n, s, own, in.n_ubatch, in.n_batch);
        }
        const bool think = in.think_tail > 0 && s == in.think_tail;
        const bool user  = is_user(s);
        bool ckpt = true;
        if (e != n && !user && !near_end && !think) {
            ckpt = false;
        }
        ckpt = ckpt && s > 0;
        ckpt = ckpt && (last < 0 || s == in.last_user || near_end || think || s > last + in.min_step);
        if (ckpt) {
            p.checkpoints.push_back(s);
            last = s;
            own  = s;
        }
    }
    return p;
}

// The part of a plan that the lane reads, [0, n_read): the starts of its
// chunks (each chunk ends at the next start or at n_read) and the checkpoints
// it takes, at chunk starts and at n_read, before the tokens from there are
// read. ok is false when checkpoints apply and n_read is not the start of a
// step of the normal path: then the lane cannot end its read where the normal
// path makes its last checkpoint, and the prompt keeps the normal path.
struct lane_part {
    bool ok = false;
    std::vector<int32_t> chunks;
    std::vector<int32_t> checkpoints;
};

inline lane_part lane_part_of(const read_plan & p, int32_t n_read, bool checkpoints) {
    lane_part l;
    if (n_read <= 0) {
        return l;
    }
    bool at_cut = false;
    for (const int32_t c : p.cuts) {
        if (c < n_read) {
            l.chunks.push_back(c);
        }
        at_cut = at_cut || c == n_read;
    }
    for (const int32_t c : p.checkpoints) {
        if (c <= n_read) {
            l.checkpoints.push_back(c);
        }
    }
    l.ok = !l.chunks.empty() && l.chunks.front() == 0 && (!checkpoints || at_cut);
    return l;
}

// Bytes of host memory to reserve at load for the sequence state of a hand-over.
//
// The state of a full lane context is about the size of the lane's memory, so a
// quarter more than that holds any prompt. The reserve is capped, because the
// memory stays allocated (pinned on a GPU backend) while the model is loaded:
// LLAMA_LOCALAI_PROMPT_LANE_BUF_MIB, default 1024 MiB, 0 for no reserve. A
// longer prompt grows the buffer once, on the lane thread.
constexpr size_t default_state_cap_mib = 1024;

inline size_t state_reserve_bytes(size_t mem_ctx_bytes, const char * cap_mib_env) {
    size_t cap_mib = default_state_cap_mib;
    if (cap_mib_env != nullptr && cap_mib_env[0] != '\0') {
        char * end = nullptr;
        const long long v = std::strtoll(cap_mib_env, &end, 10);
        if (end != cap_mib_env && *end == '\0' && v >= 0) {
            cap_mib = (size_t) v;
        }
    }
    const size_t want = mem_ctx_bytes + mem_ctx_bytes / 4;
    return std::min(want, cap_mib * 1024 * 1024);
}

// Median of the step times (microseconds). 0 for no samples.
inline int64_t median_us(std::vector<int64_t> v) {
    if (v.empty()) {
        return 0;
    }
    const size_t m = v.size() / 2;
    std::nth_element(v.begin(), v.begin() + m, v.end());
    if (v.size() % 2 == 1) {
        return v[m];
    }
    const int64_t hi = v[m];
    const int64_t lo = *std::max_element(v.begin(), v.begin() + m);
    return (lo + hi) / 2;
}

// Minimum period between two pure-decode steps while the lane reads: the median
// of the recent step times measured with the lane idle, divided by the share.
// 0 (no pacing) when the share is 1 or more, or when no step time is known.
inline int64_t pace_period_us(const std::vector<int64_t> & recent_us, double share) {
    if (!(share > 0.0) || share >= 1.0) {
        return 0;
    }
    const int64_t med = median_us(recent_us);
    if (med <= 0) {
        return 0;
    }
    return (int64_t) ((double) med / share);
}

// Time to sleep before the next step that starts since_us after the start of the previous one.
inline int64_t pace_sleep_us(int64_t period_us, int64_t since_us) {
    if (period_us <= 0 || since_us < 0) {
        return 0;
    }
    return since_us >= period_us ? 0 : period_us - since_us;
}

// Keep the last pace_window step times.
inline void pace_record(std::vector<int64_t> & recent_us, int64_t t_us) {
    if (t_us <= 0) {
        return;
    }
    recent_us.push_back(t_us);
    if (recent_us.size() > pace_window) {
        recent_us.erase(recent_us.begin(), recent_us.begin() + (recent_us.size() - pace_window));
    }
}

} // namespace prompt_lane
