// Host-side stage counters of the server loop (patch 0230).
//
// Off by default: every hook is one branch on a static flag. LLAMA_LOCALAI_HOSTPROF=1 turns it on. The counters
// split the time between two decode steps (the time the GPU waits for the host) into stages, per number of rows
// in the step, and print one line per bucket of HOSTPROF_STEPS steps to stderr. Single thread: the loop that runs
// update_slots() is the only caller.
#pragma once

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>

#include "ggml.h"

namespace hostprof {

enum stage : int {
    ST_PRE,    // pre_decode(): context shift, batch building, drafts
    ST_LAUNCH, // decode call until the graph is queued (llama_process or the greedy-rows call)
    ST_WAIT,   // llama_synchronize: the GPU work of the step
    ST_POST,   // post_decode(): everything that follows a step (sampling, text, results)
    ST_SAMPLE, // inside POST: common_sampler_sample
    ST_ACCEPT, // inside POST: common_sampler_accept and the token text
    ST_TOKEN,  // inside POST: process_token (stop strings, limits, the partial result below)
    ST_SEND,   // inside TOKEN: send_partial_response (result object and queue)
    ST_COUNT
};

static inline bool on() {
    static const bool v = [] {
        const char * e = std::getenv("LLAMA_LOCALAI_HOSTPROF");
        return e && *e && std::strcmp(e, "0") != 0;
    }();
    return v;
}

constexpr int HOSTPROF_ROWS  = 10;  // buckets 1..8, 9 = 9 to 16, 10 = more

// steps per printed line: 128, or LLAMA_LOCALAI_HOSTPROF_STEPS
static inline int64_t steps_per_line() {
    static const int64_t v = [] {
        const char * e = std::getenv("LLAMA_LOCALAI_HOSTPROF_STEPS");
        const long   n = e && *e ? std::atol(e) : 0;
        return (int64_t) (n > 0 ? n : 128);
    }();
    return v;
}

struct bucket {
    int64_t n = 0, gap = 0, idle_gap = 0;
    int64_t t[ST_COUNT] = {};
    int64_t ids = 0, bsamp = 0; // steps taken with device token ids, steps with backend sampling
};

struct state {
    bucket  b[HOSTPROF_ROWS];
    int64_t acc[ST_COUNT]  = {}; // stage time since the end of the last wait
    int64_t t_wait_end     = 0;
    int     rows_prev      = 0;
    int     rows_now       = 0;
    int64_t t_launch_start = 0;
    bool    ids_now        = false;
    bool    bs_now         = false;
    int64_t reject[8]      = {};
};

static inline state & st() {
    static state s;
    return s;
}

static inline int idx(int rows) {
    return rows <= 8 ? std::max(rows, 1) - 1 : (rows <= 16 ? 8 : 9);
}

static inline void flush(state & s, int i) {
    bucket & b = s.b[i];
    const double n = (double) std::max<int64_t>(b.n, 1);
    std::fprintf(stderr,
        "hostprof rows=%d steps=%lld gap=%.0f pre=%.0f post=%.0f sample=%.0f accept=%.0f token=%.0f send=%.0f other=%.0f "
        "launch=%.0f wait=%.0f ids=%lld bs=%lld rej=%lld,%lld,%lld,%lld,%lld,%lld,%lld us/step\n",
        i + 1, (long long) b.n, b.gap / n, b.t[ST_PRE] / n, b.t[ST_POST] / n, b.t[ST_SAMPLE] / n, b.t[ST_ACCEPT] / n,
        b.t[ST_TOKEN] / n, b.t[ST_SEND] / n,
        (b.gap - b.t[ST_PRE] - b.t[ST_POST]) / n, b.t[ST_LAUNCH] / n, b.t[ST_WAIT] / n, (long long) b.ids,
        (long long) b.bsamp, (long long) s.reject[1], (long long) s.reject[2], (long long) s.reject[3],
        (long long) s.reject[4], (long long) s.reject[5], (long long) s.reject[6], (long long) s.reject[7]);
    std::fflush(stderr);
    b = bucket();
}

// a step starts: rows in the batch, and whether the device takes the token IDs or the backend samples
static inline void launch_begin(int rows, bool ids, bool bsamp) {
    state & s = st();
    s.t_launch_start = ggml_time_us();
    s.rows_now = rows;
    s.ids_now  = ids;
    s.bs_now   = bsamp;
    if (s.t_wait_end > 0 && s.rows_prev > 0) {
        const int64_t gap = s.t_launch_start - s.t_wait_end;
        bucket & b = s.b[idx(s.rows_prev)];
        if (gap < 20000) { // a longer gap is a pause between requests
            b.n++;
            b.gap += gap;
            for (int k = 0; k < ST_COUNT; ++k) {
                if (k != ST_LAUNCH && k != ST_WAIT) {
                    b.t[k] += s.acc[k];
                }
            }
            if (b.n >= steps_per_line()) {
                flush(s, idx(s.rows_prev));
            }
        }
    }
    for (int k = 0; k < ST_COUNT; ++k) {
        s.acc[k] = 0;
    }
}

static inline void launch_end() {
    state & s = st();
    const int64_t t = ggml_time_us() - s.t_launch_start;
    s.b[idx(s.rows_now)].t[ST_LAUNCH] += t;
}

static inline void wait_end(int64_t t_begin) {
    state & s = st();
    const int64_t now = ggml_time_us();
    bucket & b = s.b[idx(s.rows_now)];
    b.t[ST_WAIT] += now - t_begin;
    b.ids   += s.ids_now;
    b.bsamp += s.bs_now;
    s.t_wait_end = now;
    s.rows_prev  = s.rows_now;
}

// why the device did not take the token IDs of a plain step: 1 drafting active, 2 rows out of range, 3 embeddings,
// 4 slot state or request kind, 5 sampler chain cannot take an ID, 6 backend sampling on, 7 other
static inline void reject(int why) {
    st().reject[why & 7]++;
}

// add the time since t0 (taken with now() when on) to a stage
static inline int64_t now() {
    return on() ? ggml_time_us() : 0;
}

static inline void add(int k, int64_t t0) {
    if (t0) {
        st().acc[k] += ggml_time_us() - t0;
    }
}

struct scope {
    int     k;
    int64_t t0;
    explicit scope(int k_) : k(k_), t0(on() ? ggml_time_us() : 0) {}
    ~scope() {
        if (t0) {
            st().acc[k] += ggml_time_us() - t0;
        }
    }
};

} // namespace hostprof

// The same counters inside the context: where a decode call spends its host time before the GPU has work. The
// library keeps its own copy of the state (a shared library hides it from the server), so it prints its own lines.
namespace ctxprof {

enum stage : int {
    CT_PREP,    // decode(): batch allocation, memory init_batch, start of the first ubatch
    CT_APPLY,   // process_ubatch: memory context apply (KV cache cells of the ubatch)
    CT_GRAPH,   // process_ubatch: the check for the previous graph, or the build of a new one
    CT_INPUTS,  // process_ubatch: set_inputs, the small copies to the device
    CT_COMPUTE, // process_ubatch: graph_compute, up to the return of the (asynchronous) launch
    CT_TAIL,    // decode(): after process_ubatch, output extraction and the rest
    CT_COUNT
};

// Finer marks inside the stages above (lap): where the fixed host time of a decode call goes. The memory modules
// call them too, so the state is one object for the whole library (inline, not static).
enum sub : int {
    SB_CHECKS,     // decode(): argument checks before the batch is read
    SB_BATCH,      // decode(): the batch allocator reads the batch
    SB_MISC,       // decode(): output buffers of the last call, counters
    SB_RESERVE,    // decode(): sched_reserve
    SB_MEM_UPDATE, // decode(): pending shifts and copies of the memory
    SB_MEM_INIT,   // decode(): memory init_batch, the part the next three do not cover
    SB_SPLIT,      // hybrid memory: the split of the batch into ubatches
    SB_RECR_PREP,  // hybrid memory: recurrent state prepare
    SB_ATTN_PREP,  // hybrid memory: attention cache prepare
    SB_OUT_RESERVE,// decode(): output buffer reserve
    SB_PRE_UBATCH, // decode(): sampler begin, device buffer order, output count
    SB_KV_APPLY,   // attention cache: cells of the ubatch
    SB_KV_SIZE,    // attention cache: padded cell count and row count
    SB_RECR_APPLY, // recurrent state: find_slot
    SB_IDX_APPLY,  // indexed hybrid memory: cells of the indexer cache
    SB_KPOOL_LAYOUT, // indexed hybrid memory: pool layout update
    SB_KPOOL_STATE,  // indexed hybrid memory: pools the ubatch must pool again
    SB_ARENA,      // process_ubatch: graph arena and graph parameters
    SB_REUSE,      // process_ubatch: the reuse check, in a call that reused the graph
    SB_REBUILD,    // process_ubatch: build and allocation, in a call that rebuilt the graph
    SB_COMPUTE_REBUILD, // process_ubatch: the launch call of a call that rebuilt the graph
    SB_COUNT
};

constexpr int ROWS  = 10;

struct bucket {
    int64_t n = 0, rebuilt = 0, t[CT_COUNT] = {}, sub[SB_COUNT] = {};
};

struct state {
    bucket  b[ROWS];
    int64_t t0 = 0, t_last = 0, t_sub = 0;
    int     rows = 0;
    bool    rebuilt = false;
};

inline state & st() {
    static state s;
    return s;
}

static inline int64_t steps_per_line() {
    static const int64_t v = [] {
        const char * e = std::getenv("LLAMA_LOCALAI_HOSTPROF_STEPS");
        const long   n = e && *e ? std::atol(e) : 0;
        return (int64_t) (n > 0 ? n : 128);
    }();
    return v;
}

static inline bool on() {
    static const bool v = [] {
        const char * e = std::getenv("LLAMA_LOCALAI_HOSTPROF");
        return e && *e && std::strcmp(e, "0") != 0;
    }();
    return v;
}

static inline int idx(int rows) {
    return rows <= 8 ? std::max(rows, 1) - 1 : (rows <= 16 ? 8 : 9);
}

static inline void flush(state & s, int i) {
    bucket & b = s.b[i];
    const double n = (double) std::max<int64_t>(b.n, 1);
    std::fprintf(stderr,
        "ctxprof rows=%d calls=%lld rebuilt=%lld prep=%.0f apply=%.0f graph=%.0f inputs=%.0f compute=%.0f tail=%.0f us/call\n",
        i + 1, (long long) b.n, (long long) b.rebuilt, b.t[CT_PREP] / n, b.t[CT_APPLY] / n, b.t[CT_GRAPH] / n,
        b.t[CT_INPUTS] / n, b.t[CT_COMPUTE] / n, b.t[CT_TAIL] / n);
    std::fprintf(stderr,
        "ctxsub rows=%d calls=%lld checks=%.1f batch=%.1f misc=%.1f reserve=%.1f mem_update=%.1f mem_init=%.1f split=%.1f "
        "recr_prep=%.1f attn_prep=%.1f out_reserve=%.1f pre_ubatch=%.1f kv_apply=%.1f kv_size=%.1f recr_apply=%.1f idx_apply=%.1f "
        "kpool_layout=%.1f kpool_state=%.1f arena=%.1f reuse=%.1f rebuild=%.1f compute_rebuild=%.1f us/call\n",
        i + 1, (long long) b.n, b.sub[SB_CHECKS] / n, b.sub[SB_BATCH] / n, b.sub[SB_MISC] / n, b.sub[SB_RESERVE] / n,
        b.sub[SB_MEM_UPDATE] / n, b.sub[SB_MEM_INIT] / n, b.sub[SB_SPLIT] / n, b.sub[SB_RECR_PREP] / n,
        b.sub[SB_ATTN_PREP] / n, b.sub[SB_OUT_RESERVE] / n, b.sub[SB_PRE_UBATCH] / n, b.sub[SB_KV_APPLY] / n,
        b.sub[SB_KV_SIZE] / n, b.sub[SB_RECR_APPLY] / n, b.sub[SB_IDX_APPLY] / n, b.sub[SB_KPOOL_LAYOUT] / n,
        b.sub[SB_KPOOL_STATE] / n, b.sub[SB_ARENA] / n, b.sub[SB_REUSE] / n, b.sub[SB_REBUILD] / n,
        b.sub[SB_COMPUTE_REBUILD] / n);
    std::fflush(stderr);
    b = bucket();
}

// lap(-1) starts a lap; lap(k) adds the time since the last lap to mark k. A branch on the flag when off.
static inline void lap(int k) {
    if (!on()) {
        return;
    }
    state & s = st();
    const int64_t now = ggml_time_us();
    if (k >= 0) {
        s.b[idx(s.rows)].sub[k] += now - s.t_sub;
    }
    s.t_sub = now;
}

static inline bool is_rebuilt() {
    return st().rebuilt;
}

// decode() starts
static inline void begin() {
    state & s = st();
    s.t_last  = ggml_time_us();
    s.rebuilt = false;
}

// close the stage that ran since the last mark
static inline void mark(int k) {
    state & s = st();
    const int64_t now = ggml_time_us();
    s.b[idx(s.rows)].t[k] += now - s.t_last;
    s.t_last = now;
}

static inline void set_rows(int rows) {
    st().rows = rows;
}

static inline void rebuilt() {
    st().rebuilt = true;
}

// decode() ends
static inline void end() {
    state & s = st();
    bucket & b = s.b[idx(s.rows)];
    b.n++;
    b.rebuilt += s.rebuilt;
    if (b.n >= steps_per_line()) {
        flush(s, idx(s.rows));
    }
}

} // namespace ctxprof
