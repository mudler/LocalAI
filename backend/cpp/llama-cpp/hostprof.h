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
constexpr int HOSTPROF_STEPS = 128; // steps per printed line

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
            if (b.n >= HOSTPROF_STEPS) {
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

constexpr int ROWS  = 10;
constexpr int STEPS = 128;

struct bucket {
    int64_t n = 0, rebuilt = 0, t[CT_COUNT] = {};
};

struct state {
    bucket  b[ROWS];
    int64_t t0 = 0, t_last = 0;
    int     rows = 0;
    bool    rebuilt = false;
};

static inline state & st() {
    static state s;
    return s;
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
    std::fflush(stderr);
    b = bucket();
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
    if (b.n >= STEPS) {
        flush(s, idx(s.rows));
    }
}

} // namespace ctxprof
