// SPDX-License-Identifier: MIT

#pragma once

// Adaptive speculative draft length (model option spec_adaptive).
//
// llama.cpp's server drafts up to a fixed n_max tokens per step. This policy
// picks, for each decoding slot and each step, the draft length that gives the
// most expected tokens per unit of time, from what it measures on the running
// server:
//
// - the acceptance of each draft position, per slot, with exponential decay,
//   shrunk towards a server-wide estimate (a new request starts from it);
// - the wall time of a step as a function of the tokens in the batch, bucketed
//   by the number of decoding slots and the context length;
// - the wall time of the drafter as a function of the longest draft;
// - when the drafter reports its token probabilities, their calibration
//   against the observed acceptance.
//
// One step decodes, for every slot, the last sampled token and its draft, so
// the choice is joint: the lengths maximise
//
//     (n_slots + expected accepted tokens) / (draft time + step time)
//
// Drafting must beat plain decoding by `margin` (5%), otherwise no slot drafts.
// A slot that falls back to plain decoding drafts a short probe after 8, 16,
// ... up to 128 plain steps, so a change of the text is noticed.
//
// In automatic mode (spec_mode auto) a server-wide choice replaces the
// per-slot lengths. For each number of decoding streams `mode_controller`
// keeps one of three arms: plain decoding, drafts of the ceiling (spec_n_max)
// or drafts of half of it. It predicts the tokens per second of each arm as
// (streams + expected accepted tokens) / step time. The step time of an arm is
// measured (decode, drafter and catch-up), because it depends on the load and
// not on the text; the acceptance is measured per request, and while plain
// decoding runs one stream at a time drafts a short sample, as often as costs
// about 1.5% of the time, so a change of the text is seen within a few hundred
// steps. In plain decoding a drafter that reads tokens only (a draft model) is
// idle: it does not process the target batches, and the server catches it up
// in one batch before it drafts again. A fixed length per arm, not a length per
// slot: on GB10 a fixed length beat the per-slot lengths on code edits at 8
// streams by 20-33%.
//
// The hooks of patches/0017-spec-adaptive-draft.patch feed it timings and
// acceptance and ask it for the lengths. All the arithmetic lives here, free
// of llama.cpp types, so it can be tested on its own (draft_policy_test.cpp).
// prepare.sh copies this file into llama.cpp/tools/server/. Standard library
// only.

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdint>
#include <cstdlib>
#include <map>
#include <string>
#include <vector>

namespace draft_policy {

struct params {
    double  decay_slot   = 0.90; // weight of a slot's past verify steps, per verify step
    double  decay_global = 0.98; // weight of the server-wide past, per verify step
    double  decay_calib  = 0.995; // weight of the past of the probability calibration
    double  prior        = 0.60; // acceptance of the first position before any data
    double  prior_weight = 2.0;  // pseudo-observations of the parent estimate in each estimate
    double  calib_weight = 4.0;  // pseudo-observations of the drafter's own probability
    double  margin       = 1.05; // drafting must beat plain decoding by this factor
    int32_t probe_min    = 8;    // plain steps before the first probe after a fallback
    int32_t probe_max    = 128;  // longest wait between probes
    int32_t probe_len    = 4;    // tokens drafted by a probe
    double  cost_alpha   = 0.25; // weight of a new time sample
    double  cost_slope   = 0.15; // relative step time per extra token while only one batch size is measured
    int32_t max_tokens   = 512;  // largest batch the time tables keep
    double  min_gain     = 1e-3; // positions less likely than this to be accepted are not drafted
};

// Decayed counts of verified and accepted tokens per draft position.
struct accept_counts {
    std::vector<double> num; // accepted
    std::vector<double> den; // verified (accepted or the first rejected one)

    void decay(double f) {
        for (auto & x : num) { x *= f; }
        for (auto & x : den) { x *= f; }
    }

    // A verify step of n_draft tokens of which the first n_accepted matched:
    // positions 0..n_accepted-1 were accepted, position n_accepted (if
    // drafted) was rejected, the later ones tell nothing.
    void add(int32_t n_draft, int32_t n_accepted) {
        const int32_t n_seen = std::min(n_accepted + 1, n_draft);
        if ((int32_t) den.size() < n_seen) {
            num.resize(n_seen, 0.0);
            den.resize(n_seen, 0.0);
        }
        for (int32_t i = 0; i < n_seen; ++i) {
            den[i] += 1.0;
            num[i] += i < n_accepted ? 1.0 : 0.0;
        }
    }

    void clear() {
        num.clear();
        den.clear();
    }
};

// Probability that position i is accepted given that position i-1 was, for
// i in [0, n). Each position is shrunk towards `parent` at the same position
// when given, else towards the estimate of the previous position (the first
// towards `prior`), so a position never observed inherits its neighbour.
inline std::vector<double> conditional(const accept_counts & c, int32_t n, const std::vector<double> * parent,
                                       double prior, double weight) {
    std::vector<double> out(std::max<int32_t>(n, 0));
    double prev = prior;
    for (int32_t i = 0; i < n; ++i) {
        const double base = parent && i < (int32_t) parent->size() ? (*parent)[i] : prev;
        const double num  = i < (int32_t) c.num.size() ? c.num[i] : 0.0;
        const double den  = i < (int32_t) c.den.size() ? c.den[i] : 0.0;
        out[i] = std::clamp((num + weight * base) / (den + weight), 0.0, 1.0);
        prev   = out[i];
    }
    return out;
}

// Calibration of the drafter's probability of each drafted token against the
// observed acceptance, in ten bins. With no data a bin trusts the drafter.
struct calibration {
    double num[10] = {};
    double den[10] = {};

    static int bin(float p) {
        return std::clamp((int) (p * 10.0f), 0, 9);
    }

    void add(float p, bool accepted, double decay) {
        const int b = bin(p);
        num[b] = num[b] * decay + (accepted ? 1.0 : 0.0);
        den[b] = den[b] * decay + 1.0;
    }

    double at(float p, double weight) const {
        const int b = bin(p);
        const double q = std::clamp((double) p, 0.0, 1.0);
        return std::clamp((num[b] + weight * q) / (den[b] + weight), 0.0, 1.0);
    }
};

// Wall time by size (tokens of a batch, or the longest draft), an average with
// exponential decay per entry. Sizes never measured are estimated from the
// measured ones.
struct curve {
    std::vector<double>   v;
    std::vector<uint32_t> n;

    void add(int32_t x, double us, double alpha) {
        if (x <= 0) {
            return;
        }
        if ((int32_t) v.size() <= x) {
            v.resize(x + 1, 0.0);
            n.resize(x + 1, 0);
        }
        v[x] = n[x] == 0 ? us : v[x] + alpha * (us - v[x]);
        n[x]++;
    }

    bool known(int32_t x) const {
        return x > 0 && x < (int32_t) n.size() && n[x] > 0;
    }

    // Step time at x tokens: measured, interpolated between the nearest
    // measured sizes, or extrapolated from below with the slope of the two
    // largest measured sizes (with only one measured size, `slope` of its
    // time per extra token), or taken from above. -1 when nothing is measured.
    double step_at(int32_t x, double slope) const {
        if (known(x)) {
            return v[x];
        }
        int32_t lo = -1;
        int32_t hi = -1;
        for (int32_t i = std::min<int32_t>(x - 1, (int32_t) n.size() - 1); i > 0; --i) {
            if (n[i] > 0) { lo = i; break; }
        }
        for (int32_t i = std::max(x + 1, 1); i < (int32_t) n.size(); ++i) {
            if (n[i] > 0) { hi = i; break; }
        }
        if (lo > 0 && hi > 0) {
            return v[lo] + (v[hi] - v[lo]) * (double) (x - lo) / (double) (hi - lo);
        }
        if (lo > 0) {
            int32_t lo2 = -1;
            for (int32_t i = lo - 1; i > 0; --i) {
                if (n[i] > 0) { lo2 = i; break; }
            }
            if (lo2 > 0) {
                // measured cost of an extra token; a MoE model reads other experts for it, so it is far from free
                const double per_token = std::max(0.0, (v[lo] - v[lo2]) / (double) (lo - lo2));
                return v[lo] + per_token * (double) (x - lo);
            }
            return v[lo] * (1.0 + slope * (double) (x - lo));
        }
        if (hi > 0) {
            return v[hi];
        }
        return -1.0;
    }

    // Drafter time for a longest draft of x tokens: measured, or scaled in
    // proportion from the nearest measured length. 0 when nothing is measured.
    double draft_at(int32_t x) const {
        if (x <= 0) {
            return 0.0;
        }
        if (known(x)) {
            return v[x];
        }
        int32_t best = -1;
        for (int32_t i = 1; i < (int32_t) n.size(); ++i) {
            if (n[i] > 0 && (best < 0 || std::abs(i - x) < std::abs(best - x))) {
                best = i;
            }
        }
        return best > 0 ? v[best] * (double) x / (double) best : 0.0;
    }
};

// Bucket of the number of decoding slots: exact up to 8, then by powers of two.
inline int32_t slot_bucket(int32_t n_slots) {
    if (n_slots <= 8) {
        return std::max(n_slots, 0);
    }
    int32_t b = 8;
    for (int32_t n = n_slots / 8; n > 0; n /= 2) {
        b++;
    }
    return std::min(b, 15);
}

// Bucket of the mean context length of the decoding slots: below 1024, then
// by powers of two.
inline int32_t ctx_bucket(int64_t n_ctx_mean) {
    int32_t b = 0;
    for (int64_t n = n_ctx_mean / 1024; n > 0; n /= 2) {
        b++;
    }
    return std::min(b, 15);
}

// Joint choice of the draft lengths by greedy marginal gain.
//
// cum[s][j]  probability that position j of slot s is accepted (with all the
//            positions before it), non-increasing in j.
// fixed[s]   tokens of slot s that are drafted whatever the choice (a probe,
//            or a draft that cannot be shortened); the choice adds after them.
// n_base     tokens of the step without any draft.
// time(e, k) wall time of the step with e draft tokens in the batch and a
//            longest draft of k tokens.
//
// Returns the lengths (at least fixed[s]) of the best prefix of the greedy
// order, and the ratios of that choice and of the fixed tokens alone.
struct choice {
    std::vector<int32_t> len;
    double best = 0.0; // tokens per microsecond of the choice
    double base = 0.0; // tokens per microsecond with the fixed tokens only
};

template <typename F>
choice choose(const std::vector<std::vector<double>> & cum, const std::vector<int32_t> & fixed, int32_t n_base,
              int32_t max_extra, double min_gain, F time) {
    const size_t n = cum.size();
    choice r;
    r.len.assign(n, 0);

    double  tokens = n_base;
    int32_t extra  = 0;
    int32_t kmax   = 0;
    std::vector<int32_t> pos(n, 0);
    for (size_t s = 0; s < n; ++s) {
        pos[s] = std::min<int32_t>(fixed[s], (int32_t) cum[s].size());
        for (int32_t j = 0; j < pos[s]; ++j) {
            tokens += cum[s][j];
        }
        extra += pos[s];
        kmax   = std::max(kmax, pos[s]);
    }
    r.len = pos;

    const double t0 = time(extra, kmax);
    if (t0 <= 0.0) {
        return r;
    }
    r.base = tokens / t0;
    r.best = r.base;

    std::vector<int32_t> cur = pos;
    while (extra < max_extra) {
        int    s_best = -1;
        double g_best = min_gain;
        for (size_t s = 0; s < n; ++s) {
            if (cur[s] < (int32_t) cum[s].size() && cum[s][cur[s]] >= g_best) {
                s_best = (int) s;
                g_best = cum[s][cur[s]];
            }
        }
        if (s_best < 0) {
            break;
        }
        tokens += g_best;
        extra++;
        cur[s_best]++;
        kmax = std::max(kmax, cur[s_best]);
        const double t = time(extra, kmax);
        if (t > 0.0 && tokens / t > r.best) {
            r.best = tokens / t;
            r.len  = cur;
        }
    }
    return r;
}

// LLAMA_LOCALAI_SPEC_MULTI_FIXED=1 (set by the LocalAI server for its MTP default on the NVIDIA GB10 and Thor):
// from multi_streams streams the many-stream path drafts its fixed length at every step, with no verdicts and no
// probe steps. The arms of one stream are not touched. Read at each construction of mode_params.
inline bool multi_fixed_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_SPEC_MULTI_FIXED");
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

// LLAMA_LOCALAI_SPEC_MULTI_FEW_LEN=N (set by the LocalAI server for its MTP default on the NVIDIA GB10): with
// multi_fixed, up to multi_few_streams decoding streams (LLAMA_LOCALAI_SPEC_MULTI_FEW_STREAMS, 4 when unset)
// draft N tokens a step instead of multi_len. 0 or unset: one length at every number of streams.
inline int32_t env_int_or(const char * name, int32_t def) {
    const char * v = std::getenv(name);
    if (v == nullptr || v[0] == '\0') {
        return def;
    }
    char * end = nullptr;
    const long n = std::strtol(v, &end, 10);
    return (end != v && *end == '\0' && n >= 0 && n <= 64) ? (int32_t) n : def;
}

// LLAMA_LOCALAI_DFLASH_ONE_STREAM=1 (model option localai_dflash_one_stream): see mode_params::one_fixed_len.
inline bool dflash_one_stream_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_DFLASH_ONE_STREAM");
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

// LLAMA_LOCALAI_SPEC_ACCEPT_GATE=1 (model option localai_draft_accept_gate): where the many-stream path drafts a
// fixed length, it drafts a longer one while the measured acceptance of the first two draft positions is high
// (mode_params::accept_gate). Off when unset.
inline bool accept_gate_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_SPEC_ACCEPT_GATE");
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

// The confidence cut of the drafter (LLAMA_LOCALAI_SPEC_CONF_CUT=1) decides the length of a round at one decoding
// stream when it is on; the acceptance gate then stays out of that round.
inline bool accept_gate_yields_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_SPEC_CONF_CUT");
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

// The acceptance gate as a pure function. a1 and a2: the share of verified drafts accepted at the first position,
// and at the second given the first, over all slots (every verified draft counts once, so a slot weighs by the
// drafts it made). seen: verified drafts behind a1; seen2: behind a2 (0: only a1 is known). The gate opens at
// open_at and closes at close_at (close_at < open_at: between the two it keeps its state), and never opens on
// fewer than min_seen drafts.
inline bool accept_gate_next(bool open, double a1, double a2, double seen, double seen2,
                             double open_at, double close_at, double min_seen) {
    const double score = seen2 >= 1.0 ? 0.5 * (a1 + a2) : a1;
    if (open) {
        return score > close_at;
    }
    return seen >= min_seen && score >= open_at;
}

// The guard of the acceptance gate as a pure function. us_floor and us_long: measured time of a round of the
// floor length and of the long length; tok_long: measured tokens of a long round per slot; tok_floor: tokens of a
// floor round per slot predicted from the same acceptance. Returns 1 when the long round is more than max_stretch
// times the floor round (the gap between two messages of a stream grows with the round: a shorter long length is
// tried), 2 when it gives under min_gain of the floor's tokens per time (the long length pauses), else 0.
inline int accept_gate_stop(double us_floor, double us_long, double tok_floor, double tok_long,
                            double max_stretch, double min_gain) {
    if (us_floor <= 0.0 || us_long <= 0.0) {
        return 0;
    }
    if (us_long > max_stretch * us_floor) {
        return 1;
    }
    return tok_long / us_long < min_gain * (tok_floor / us_floor) ? 2 : 0;
}

// LLAMA_LOCALAI_SPEC_LEN_TUNE=1 (set by the LocalAI server for its MTP default on a discrete NVIDIA card): the
// many-stream path measures its draft length instead of using a fixed one (mode_params::len_tune).
inline bool len_tune_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_SPEC_LEN_TUNE");
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

// LLAMA_LOCALAI_SPEC_WINDOW_PRICE=1 (set by the LocalAI server for an MTP head inside the model file): the
// many-stream path prices the draft length of every round (mode_params::window_price).
inline bool window_price_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_SPEC_WINDOW_PRICE");
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

// LLAMA_LOCALAI_SPEC_PENDING_REST=1 restores the old reading of a step in which every slot still holds a draft
// to verify: it counted as a rest of the drafter (and cost a wake of 32 plain steps), although the drafter
// processes that batch. Read at each construction of mode_params.
inline bool pending_rest_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_SPEC_PENDING_REST");
    return v != nullptr && v[0] == '1' && v[1] == '\0';
}

// The floor draft of automatic mode (LLAMA_LOCALAI_SPEC_FLOOR): 1 to 3 is its length, anything else,
// or no value, turns it off. Read at each construction of mode_params.
inline int32_t floor_len_from_env() {
    const char * v = std::getenv("LLAMA_LOCALAI_SPEC_FLOOR");
    return v != nullptr && v[0] >= '1' && v[0] <= '3' && v[1] == '\0' ? v[0] - '0' : 0;
}

// Automatic mode (spec_mode auto): the arms and how they are measured.
struct mode_params {
    int32_t window       = 16;    // decode steps of one timing window
    int32_t warmup       = 2;     // timing windows of each arm before the first choice
    int32_t refresh      = 256;   // windows of the chosen arm before an arm's step time is measured again
    int32_t sample_min   = 8;     // in plain decoding, one stream drafts a sample at most every this many steps,
    int32_t sample_max   = 256;   // at least every this many,
    double  sample_cost  = 0.015; // and as often as costs this share of the time
    int32_t sample_len   = 4;     // tokens of a sample
    double  hysteresis   = 1.03;  // another arm takes over only when it is predicted this much faster,
    double  start_margin = 1.10;  // and drafting takes over from plain decoding only when this much
                                  // (its prediction rests on short samples and the server-wide estimate)
    double  alpha        = 0.5;   // weight of a new window in the step time of an arm
    double  surprise_below = 0.6; // a sample accepted whole when less than this share was expected
                                  // brings the next samples closer (the text may have changed)
    int32_t seed_delay   = 8;     // windows of the chosen arm before an untimed arm of a new number
                                  // of streams (started from its neighbour's choice) is timed
    int32_t wake         = 0;     // steps a resting drafter processes the batch before it drafts again;
                                  // 0: the drafter catches up by itself (a draft model, n-gram)
    int32_t trial        = 8;     // one stream, a drafter that cannot catch up (wake > 0): steps at the ceiling
                                  // with which a new request starts, so that the arm is chosen from its own
                                  // acceptance (0: it keeps the last choice)
    // One stream, a drafter that cannot catch up (wake > 0), a ceiling of 4 or more: a fourth arm, the
    // floor, drafts floor_len tokens without the drafter's confidence cut. On text that accepts little
    // the other arms left only plain decoding, which rests the drafter and costs a wake of 32 plain
    // steps before the next draft. Qwen4-35B-A3B on NVIDIA Thor, prose: a fixed draft of 1 ran at 63.7
    // tokens per second, the three arms at 54.7, plain decoding at 49.5. A second draft row there costs
    // 4 ms of verify and 3 ms of drafter against 20 ms for a plain step. 0: no floor arm.
    int32_t floor_len    = floor_len_from_env();
    // Many streams, for a drafter that cannot catch up (wake > 0: MTP, EAGLE3, the DFlash family). The arms
    // above cost 16 steps of timing each and a wake of 32 steps after every rest, which at several streams
    // is most of a short request. From multi_streams streams one fixed short length is drafted instead and
    // only its break-even is measured: drafts pay when the tokens a slot gains per step, (1 + accepted per
    // slot) , exceed the ratio of the step time with drafts to the step time without them. A verify batch
    // of streams x (1 + length) rows costs the experts of every stream, so on GB10 a draft of 2 or 3
    // tokens won where one of 7 or 16 lost.
    // LLAMA_LOCALAI_SPEC_MULTI_STREAMS=N (set to 1 by the LocalAI server for its MTP default on the NVIDIA
    // GB10 and on an AMD GPU that shares the memory of the CPU): the path starts at N streams, so 1 also gives one stream the fixed drafts and no rests.
    int32_t multi_streams = env_int_or("LLAMA_LOCALAI_SPEC_MULTI_STREAMS", 2); // 0 turns this off (the arms above at every number of streams)
    int32_t multi_len     = 3;    // the fixed draft length (at most the ceiling); a length the user set wins
    bool    multi_fixed   = multi_fixed_from_env(); // draft multi_len at every step from multi_streams streams:
                                  // no probes and no verdicts (the stream count is the number of slots that may
                                  // draft in the step). Measured on the GB10 and Thor with length 2.
    int32_t multi_few_len = env_int_or("LLAMA_LOCALAI_SPEC_MULTI_FEW_LEN", 0);      // multi_fixed, few streams: this length (0 = multi_len)
    int32_t multi_few_streams = env_int_or("LLAMA_LOCALAI_SPEC_MULTI_FEW_STREAMS", 4); // "few" is up to this many streams
    // LLAMA_LOCALAI_DFLASH_ONE_STREAM=1 (localai_dflash_one_stream; the LocalAI server sets it, and multi_streams 1, for
    // a DFlash-family drafter by its device rule): with the path started at one stream, one decoding stream drafts
    // one_fixed_len tokens at every step, with no verdicts and no probe steps, as multi_fixed does, and the acceptance
    // gate below drafts one_gate_len tokens instead while the first two draft positions are accepted at gate_open or
    // more (structured text). Two and more streams keep their own rule (multi_fixed or the verdicts). It wins over
    // multi_few_len at one stream. GB10, Qwen4-35B-A3B NVFP4, DFlash2, one stream: a fixed 3 was the fastest length
    // on documents and conversation, a fixed 7 on structured text (5 lost 1% on documents).
    // LLAMA_LOCALAI_SPEC_ONE_FIXED_LEN=N and LLAMA_LOCALAI_SPEC_ONE_GATE_LEN=N (0: no gate) set the lengths (tests and
    // measurements). 0: off.
    int32_t one_fixed_len = env_int_or("LLAMA_LOCALAI_SPEC_ONE_FIXED_LEN", dflash_one_stream_from_env() ? 3 : 0);
    int32_t one_gate_len  = env_int_or("LLAMA_LOCALAI_SPEC_ONE_GATE_LEN", 7);
    // Measured draft length of the many-stream path (LLAMA_LOCALAI_SPEC_LEN_TUNE=1). The path starts at
    // multi_len and, every tune_every windows, drafts one window at the next longer and one at the next
    // shorter length. The step time of each length is a running average of its own steps (it depends on the
    // hardware, not on the text); the acceptance of each draft position comes from the counts of all the
    // verified drafts. The length with the most predicted tokens per second takes over when it predicts
    // tune_margin more than the current one. No length is ever drafted beyond tune_max or the longest
    // allowed draft.
    bool    len_tune      = len_tune_from_env();
    int32_t tune_every    = 24;   // steady windows between two probes of the neighbouring lengths
    int32_t tune_max      = 8;
    int32_t tune_fresh    = 192;  // windows for which the step time of a neighbouring length is kept without a probe
    double  tune_margin   = 1.03;
    double  tune_decay    = 0.99; // weight of the past verified drafts in the acceptance counts, per verified draft
    int32_t multi_window  = 16;   // steps with drafts measured before the verdict
    int32_t multi_probe   = 8;    // steps without drafts measured for the plain step time
    int32_t multi_backoff_min = 32;   // plain steps after a lost verdict, doubled each time
    int32_t multi_backoff_max = 512;  // up to this many
    int32_t multi_refresh = 1024; // drafting steps after which the plain step time is measured again
    double  multi_margin  = 1.03; // drafts must beat plain decoding by this much
    // A lost verdict doubles the plain hold only when drafting lost clearly (a ratio under 1/multi_margin).
    // Between 1/multi_margin and multi_margin the two are level within the error of a 16-step window (the
    // accepted drafts of 8 streams over 16 steps move the ratio by about 4%), and the hold stays at
    // multi_backoff_min. The hold also belongs to the requests that were measured: when half of the streams
    // of this number of streams are new requests since the verdict, a hold over multi_backoff_min ends at
    // multi_backoff_min. On Jetson Thor (Qwen4-35B-A3B, DFlash2, 8 streams) documents were level (0.95x to
    // 1.07x) and the doubled hold of 512 plain steps went on into the next structured requests, where drafting
    // was 1.2x: 41% of their steps were plain. LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX=0 restores the old hold.
    bool    multi_hold_fix = env_int_or("LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX", 1) != 0;
    // Acceptance gate (LLAMA_LOCALAI_SPEC_ACCEPT_GATE=1): where the many-stream path drafts a fixed length
    // (multi_fixed), it drafts gate_len tokens instead while the acceptance of the first two draft positions,
    // measured on the verified drafts of all slots with a short memory, is at or above gate_open, and goes back
    // to the fixed length at or below gate_close. On text that the drafter predicts well (structured output:
    // about 0.85 to 0.9 at every position) a longer draft pays; on prose and conversation (0.6 to 0.8, falling
    // with the position) it costs more verify rows than it wins. The acceptance is counted over hundreds of
    // drafts, so it does not carry the error of the step times that moves the window price. One length for every
    // slot of a round (see window_price for why). The guard (accept_gate_stop) compares measured rounds of both
    // lengths: a long round over gate_stretch times the floor round shortens the long length by one token for
    // this number of streams (the gap between two messages of a stream grows with the round), and a long length
    // that gives under gate_gain of the floor's tokens per time pauses for gate_off_min rounds, doubled each time.
    // The window price replaces it when both are on. With the confidence cut of the drafter on, one stream is
    // the cut's and the gate acts from two streams. A length the user set turns it off (the server does not set
    // the variable then).
    bool    accept_gate   = accept_gate_from_env();
    bool    gate_yields   = accept_gate_yields_from_env();
    int32_t gate_len      = env_int_or("LLAMA_LOCALAI_SPEC_ACCEPT_GATE_LEN", 5);
    double  gate_open     = env_int_or("LLAMA_LOCALAI_SPEC_ACCEPT_GATE_OPEN", 84) / 100.0;
    double  gate_close    = env_int_or("LLAMA_LOCALAI_SPEC_ACCEPT_GATE_CLOSE", 79) / 100.0;
    double  gate_decay    = 0.993; // weight of the past verified drafts in the gate's acceptance, per verified draft
    double  gate_min_seen = 48.0; // verified drafts (decayed) before the gate may open
    int32_t gate_warm     = 2;    // first rounds of a length that are not timed (a new batch shape builds its graph)
    // The gate's memory belongs to the text of the requests it measured (gate_decay keeps about 140 verified drafts,
    // more than a whole request at one stream). When half of the decoding streams are new requests and the gate is
    // open, the drafts of the new requests are also counted apart. After gate_fresh of them, if their score is under
    // gate_close, the gate closes and keeps only them as its memory; else nothing changes. NVIDIA GB10 (Qwen4-35B-A3B,
    // DFlash2, one stream): after structured requests the gate stayed open at 7 drafts for about 136 verified drafts
    // of the next documents, which accept less (documents 13% slower). The first drafts of a new reply accept less
    // than the rest on all text, so the check waits for gate_fresh drafts (a short memory closed the gate on the
    // next structured request). LLAMA_LOCALAI_SPEC_GATE_FORGET=0 keeps one memory for all requests.
    bool    gate_forget      = env_int_or("LLAMA_LOCALAI_SPEC_GATE_FORGET", 1) != 0;
    int32_t gate_fresh       = 48;
    // A closed gate opens only after gate_min_seen verified drafts over its long memory, so after earlier text that
    // accepted less it opened about 120 drafts into structured requests, often after the request was over (NVIDIA
    // GB10, Qwen4-35B-A3B, DFlash2, one stream: struct1 112 or 126 tokens/s by when the gate opened). With
    // gate_fresh_open, the drafts of a new request are also counted apart while the gate is closed. After
    // gate_fresh_open_n of them, and once more after twice as many, a score of gate_fresh_open_at or more opens the
    // gate, with those drafts as its memory. The fresh-evidence close check above then applies as before.
    // LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN=0 opens on the long memory only.
    bool    gate_fresh_open    = env_int_or("LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN", 1) != 0;
    int32_t gate_fresh_open_n  = 24;
    double  gate_fresh_open_at = 0.84;
    int32_t gate_check    = 32;   // timed rounds of the floor length before the long one runs,
    int32_t gate_check_long = 64; // and of the long length before the guard compares them
    double  gate_stretch  = 1.5;  // the long round may take this many times the floor round
    // and must give this share of the floor's tokens per time. Low on purpose: both sides of the comparison
    // carry an error of about 10% (the long rounds are timed over fewer steps, the floor's tokens are predicted),
    // and a mark of 0.9 paused a length that measured 5% faster. The acceptance closes the gate on text that does
    // not take long drafts; this mark only stops a clear loss.
    double  gate_gain     = 0.75;
    int32_t gate_off_min  = 512;  // rounds at the floor length after the guard stopped the long one,
    int32_t gate_off_max  = 8192; // doubled each time up to this
    // Window price (LLAMA_LOCALAI_SPEC_WINDOW_PRICE=1): the many-stream path picks the draft length of each round,
    // the same for every slot of the round, as the length with the most expected tokens per measured microsecond:
    //     (1 + sum over the positions j < k of the chance that positions 0..j are all accepted) / step time of k.
    // The chance of each position comes from the verified drafts of all slots, with a short memory (wp_decay),
    // so the length follows the text from round to round; the step time of each length is measured on the
    // machine (drafter and verify, a running average per number of streams). A length is only chosen once it
    // was timed: a neighbour of the best length is probed for wp_probe rounds now and then. One length for all
    // the slots of a round: llama.cpp cuts the batch of a recurrent or hybrid model into ubatches of equal
    // length per sequence, so slots of different lengths cost extra passes (GB10, Qwen4-35B-A3B, 4 streams:
    // rounds of 13 to 15 rows took 109 to 115 ms against 53 ms for 16 rows of equal length).
    // It replaces the fixed length (multi_fixed, multi_few_len) and the measured length (len_tune), and keeps
    // that length as its floor: every wp_check_every priced rounds, wp_check_len rounds draft the length the
    // path would have drafted without it; when those rounds are faster by wp_check_margin twice in a row, the
    // number of streams goes back to that length for wp_off_min rounds (doubled each time).
    bool    window_price  = window_price_from_env();
    double  wp_decay      = 0.98; // weight of the past verified drafts in the chance of each position, per verified draft
    int32_t wp_explore    = 32;   // rounds between two looks at the neighbouring lengths
    int32_t wp_probe      = 4;    // rounds of a probe of a neighbouring length
    int32_t wp_warm       = 2;    // first rounds of a length that are not timed (a new batch shape builds its graph)
    int32_t wp_stale      = 512;  // rounds after which the step time of a neighbouring length is measured again
    double  wp_reach      = 0.95; // a longer neighbour never timed is probed when its estimate is within this of the best
    int32_t wp_check_every = 384; // priced rounds between two checks against the floor length
    int32_t wp_check_len  = 16;   // rounds of a check
    double  wp_check_margin = 1.03; // a check is lost when the floor length was this much faster
    double  wp_recent     = 0.97; // weight of the past priced rounds in the speed a check is compared with, per round
    int32_t wp_off_min    = 2048; // rounds at the floor length after two lost checks,
    int32_t wp_off_max    = 32768; // doubled each time up to this
    bool    pending_rest  = pending_rest_from_env(); // the old reading of a step of pending drafts (a rest)
};

// The arms of automatic mode: 0 plain decoding, 1 drafts of the ceiling
// (spec_n_max), 2 drafts of half the ceiling (for a ceiling of 4 or more),
// 3 the floor (mode_params::floor_len, a short draft without the confidence cut).
// The step time of an arm (decode, drafter and catch-up) depends on the load,
// not on the text, so it is measured per number of decoding streams and only
// refreshed now and then. What depends on the text, the acceptance, comes from
// the requests themselves: while plain decoding runs, one stream at a time
// drafts a sample now and then. The predicted rate of an arm is
//     (streams + expected accepted tokens at its length) / its step time.
class mode_controller {
public:
    static constexpr int max_arms  = 4;
    static constexpr int floor_arm = 3;

    explicit mode_controller(mode_params p = mode_params()) : par(p) {}

    static int32_t arm_len(int arm_index, int32_t ceiling, int32_t floor_len = 0) {
        if (arm_index <= 0 || ceiling <= 0) {
            return 0;
        }
        if (arm_index == floor_arm) {
            return std::min(floor_len, ceiling);
        }
        return arm_index == 1 ? ceiling : std::max(1, ceiling / 2);
    }

    // The arm of this step for n decoding streams and a ceiling, given the
    // expected accepted tokens of all streams at each arm's length
    // (expected[0] unused). Returns the arm; sample() says whether a plain
    // step drafts a sample.
    int choose(int32_t n_streams, int32_t ceiling, const double * expected) {
        cur_bucket = slot_bucket(n_streams);
        bucket & b = buckets[cur_bucket];
        cur_wake = cur_rest = false;
        if (wake_left > 0) {
            // a resting drafter processes a few batches before it drafts: plain steps, not timed
            wake_left--;
            cur_wake = true;
            cur_arm  = 0;
            cur_sample = false;
            return 0;
        }
        b.arms    = std::max(b.arms, ceiling >= 4 ? (has_floor(ceiling) ? 4 : 3) : 2);
        b.ceiling = ceiling;
        cur_sample = false;
        if (!b.settled && !b.seen) {
            // a new number of streams starts from the choice of the nearest one already settled (the
            // tail of a wave of requests passes through many counts, each for a few steps); its other
            // arms are timed after a few windows of the chosen one
            b.seen = true;
            const bucket * nb = nullptr;
            int32_t dist = 0;
            for (const auto & [key, o] : buckets) {
                if (&o != &b && o.settled && (!nb || std::abs(key - cur_bucket) < dist)) {
                    nb   = &o;
                    dist = std::abs(key - cur_bucket);
                }
            }
            if (nb) {
                b.settled = true;
                b.chosen  = std::min(nb->chosen, b.arms - 1);
            }
        }
        if (!b.settled) {
            trial_left = 0; // the arms are timed now, which shows the request's acceptance too
            // the ceiling first (a drafter was asked for), then plain, then half; one window each in turn
            static const int order[max_arms] = { 1, 0, 2, 3 };
            int best = -1;
            for (int k = 0; k < max_arms; ++k) {
                const int x = order[k];
                if (x < b.arms && b.a[x].n < warmup_windows(x, ceiling) && (best < 0 || b.a[x].n < b.a[best].n)) {
                    best = x;
                }
            }
            if (best >= 0) {
                cur_arm = b.timing = best;
                return rest_or_wake(b);
            }
            b.settled = true;
            b.chosen  = pick(b, n_streams, expected, -1);
            note(b, n_streams, expected, "chose");
        }
        if (trial_left > 0) {
            trial_left--;
            cur_arm = 1;
            return rest_or_wake(b);
        }
        if (b.timing < 0) {
            // an arm whose step time is old gets one window, else the predicted best arm; an arm far
            // behind is refreshed much less often, since one window of it costs much more
            const double rc = predicted(b, b.chosen, n_streams, expected);
            for (int x = 0; x < b.arms; ++x) {
                const bool close = predicted(b, x, n_streams, expected) >= 0.7 * rc;
                const int32_t due = b.a[x].n == 0 ? par.seed_delay : close ? par.refresh : 16 * par.refresh;
                if (x != b.chosen && b.a[b.chosen].n > 0 && b.age[x] >= due) {
                    b.timing = x;
                    b.age[x] = 0;
                    break;
                }
            }
        }
        if (b.timing >= 0) {
            cur_arm = b.timing;
            return rest_or_wake(b);
        }
        const int best = pick(b, n_streams, expected, b.chosen);
        if (best != b.chosen) {
            b.chosen = best;
            n_switches++;
            note(b, n_streams, expected, "switched to");
        }
        cur_arm = b.chosen;
        if (cur_arm == 0 && (b.sample_due || ++b.since_sample >= (b.surprise > 0 ? par.sample_min : sample_interval(b)))) {
            b.surprise = std::max(b.surprise - 1, 0);
            b.since_sample = 0;
            b.sample_due = false;
            cur_sample = true;
        }
        return rest_or_wake(b);
    }

    // Timing windows of an arm before the first choice. With the floor arm, plain decoding gets one: a
    // window of it rests the drafter, which costs the window and a wake (16 + 32 plain steps), and the
    // time of a plain step does not depend on the text. On NVIDIA Thor the second window fell into the
    // second request of a new server and made that reply 10% slower than without the floor arm. Without
    // the floor arm the windows are as before.
    int32_t warmup_windows(int arm_index, int32_t ceiling) const {
        return arm_index == 0 && has_floor(ceiling) ? std::min(par.warmup, 1) : par.warmup;
    }

    // Whether the floor arm exists at this ceiling: a drafter that cannot catch up, and a floor shorter
    // than half the ceiling (otherwise the half arm covers it).
    bool has_floor(int32_t ceiling) const {
        return par.floor_len > 0 && par.wake > 0 && ceiling >= 4 && par.floor_len < ceiling / 2;
    }
    int32_t floor_len() const { return par.floor_len; }

    // A new request at one stream, for a drafter that cannot catch up. It can have rested through the
    // whole request before and would stay plain, or wait for a wake: when the drafter processed the new
    // prompt (drafter_read) it needs no wake, so the request starts with drafts of the ceiling and the arm
    // is chosen from what they show. Without that it keeps the last choice, as a trial would cost a wake.
    // A drafter that catches up by itself keeps the last choice too: with a draft model the trial lost 16%
    // on short prose that its drafts did not fit.
    void new_request(bool drafter_read) {
        trial_left = 0;
        if (par.wake <= 0 || !drafter_read) {
            return;
        }
        rested     = false;
        wake_left  = 0;
        trial_left = par.trial;
    }

    // The last choose() was a plain step that drafts a sample.
    bool sample() const { return cur_sample; }
    // The last choose() was a plain step in which the drafter need not process the batch.
    bool resting() const { return cur_rest; }

    // The drafter skipped batches since it last processed one (a rest), and the step that starts the
    // wake: the many-stream path calls it before it drafts again.
    bool rested_now() const { return rested; }
    void woken() { rested = false; wake_left = 0; }

    // A step in which no stream may draft (drafting paused): the drafter rests, and a drafter that
    // cannot catch up wakes before it drafts again. Not a step of any number of streams.
    void rest_paused() {
        cur_rest   = true;
        cur_wake   = false;
        cur_sample = false;
        rested_before = rested;
        wake_before   = wake_left;
        if (par.wake > 0) {
            rested    = true;
            wake_left = 0;
        }
    }

    // The step of the last rest_paused() was not a rest: the drafter processed its batch (every slot still
    // held a draft to verify, so the server ran the drafter). The state before that step comes back.
    void undo_rest() {
        cur_rest  = false;
        rested    = rested_before;
        wake_left = wake_before;
    }

    // The result of the sample of the last step: a sample that was accepted whole may mean the text
    // changed, so the next few come at the shortest interval.
    void sample_result(bool all_accepted) {
        if (all_accepted) {
            buckets[cur_bucket].surprise = 4;
        }
    }

    // Wall time (drafter and decode) of the step of the last choose(). A
    // sample step and a step that also read prompt tokens are not timed.
    // Share of the allowed draft tokens the drafter made while `arm` drafted
    // at this number of streams (1 until measured).
    double length_ratio(int32_t n_streams, int arm) const {
        const auto it = buckets.find(slot_bucket(n_streams));
        if (it == buckets.end() || arm <= 0 || arm >= max_arms || it->second.a[arm].n == 0) {
            return 1.0;
        }
        return it->second.a[arm].k;
    }

    // `drafted` and `planned`: draft tokens the drafter made and the ones the
    // arm allowed in the step. A drafter that stops early (MTP with
    // spec_p_min) drafts fewer tokens than the arm allows; the ratio gives the
    // arm's effective length (length_ratio).
    void observe(double us, bool clean, double drafted = 0.0, double planned = 0.0) {
        bucket & b = buckets[cur_bucket];
        if (!clean || us <= 0.0) {
            return;
        }
        if (cur_wake) {
            b.wake_us = b.wake_us <= 0.0 ? us : b.wake_us + 0.2 * (us - b.wake_us);
            return;
        }
        if (cur_sample) {
            b.sample_us = b.sample_us <= 0.0 ? us : b.sample_us + 0.2 * (us - b.sample_us);
            return;
        }
        arm & a = b.a[cur_arm];
        a.us += us;
        a.acc += drafted;
        a.exp += planned;
        if (++a.steps < par.window) {
            return;
        }
        const double t = a.us / a.steps;
        a.step_us = a.n == 0 ? t : a.step_us + par.alpha * (t - a.step_us);
        if (cur_arm != 0 && a.exp > 0.0) {
            const double k = std::clamp(a.acc / a.exp, 0.0, 1.0);
            a.k = a.n == 0 ? k : a.k + par.alpha * (k - a.k);
        }
        a.n++;
        a.us = 0.0;
        a.acc = a.exp = 0.0;
        a.steps = 0;
        if (b.timing == cur_arm) {
            b.timing = -1;
        }
        if (b.settled && cur_arm == b.chosen) {
            for (int x = 0; x < b.arms; ++x) {
                b.age[x] += x != b.chosen ? 1 : 0;
            }
        }
    }

    int chosen_arm(int32_t n_streams) const {
        const auto it = buckets.find(slot_bucket(n_streams));
        return it == buckets.end() ? 1 : it->second.chosen;
    }
    bool chosen_on(int32_t n_streams) const {
        return chosen_arm(n_streams) != 0;
    }
    bool settled(int32_t n_streams) const {
        const auto it = buckets.find(slot_bucket(n_streams));
        return it != buckets.end() && it->second.settled;
    }
    double step_us(int32_t n_streams, int arm_index) const {
        const auto it = buckets.find(slot_bucket(n_streams));
        return it == buckets.end() || arm_index < 0 || arm_index >= max_arms ? 0.0 : it->second.a[arm_index].step_us;
    }
    uint64_t switches() const { return n_switches; }

    // A line for the log when a choice was made or changed since the last call, else empty.
    std::string take_event() {
        std::string e;
        e.swap(event);
        return e;
    }

private:
    struct arm {
        double  step_us = 0.0; // mean step time
        double  k       = 1.0; // drafted tokens over the allowed ones while the arm drafted
        int32_t n       = 0;   // windows measured
        double  us      = 0.0; // the current window
        double  acc     = 0.0;
        double  exp     = 0.0;
        int32_t steps   = 0;
    };
    struct bucket {
        arm     a[max_arms];
        int32_t age[max_arms] = {}; // windows of the chosen arm since the arm's step time was measured
        int     arms     = 2;
        int32_t ceiling  = 0;
        int     chosen   = 1;
        int     timing   = -1;   // an arm measured for its step time now
        bool    settled  = false;
        bool    seen     = false;
        int32_t since_sample = 0;
        double  sample_us    = 0.0; // step time of a sample step
        int32_t surprise     = 0;   // samples left at the shortest interval after a fully accepted one
        bool    sample_due   = false; // a sample waits for the drafter to wake
        double  wake_us      = 0.0;   // step time of a plain step in which a waking drafter processes
    };

    // Plain steps rest the drafter. With par.wake, a drafter that rested
    // processes par.wake batches before it drafts again (it cannot catch up
    // with the tokens it skipped); plain steps between the samples of a
    // surprise keep it awake.
    int rest_or_wake(bucket & b) {
        const bool active = cur_arm != 0 || cur_sample;
        if (par.wake <= 0) {
            cur_rest = !active;
            return cur_arm;
        }
        if (active && rested) {
            if (cur_sample) {
                b.sample_due = true;
            }
            rested     = false;
            wake_left  = par.wake - 1;
            cur_wake   = true;
            cur_arm    = 0;
            cur_sample = false;
            return 0;
        }
        // A window that times plain decoding has to be timed: left untimed it would never end.
        if (!active && b.timing < 0 && b.surprise > 0) {
            cur_wake = true; // awake for the next sample, not timed
            return cur_arm;
        }
        cur_rest = !active;
        rested   = rested || cur_rest;
        return cur_arm;
    }

    // Plain steps between two samples: a sample step costs what it takes over a plain step.
    int32_t sample_interval(const bucket & b) const {
        const double t0 = b.a[0].step_us;
        if (t0 <= 0.0 || b.sample_us <= 0.0) {
            return par.sample_min;
        }
        double extra = std::max(0.0, b.sample_us / t0 - 1.0);
        if (par.wake > 0) {
            extra += par.wake * std::max(0.0, (b.wake_us > 0.0 ? b.wake_us : b.sample_us) / t0 - 1.0);
        }
        const double n = std::ceil(extra / par.sample_cost);
        return (int32_t) std::clamp(n, (double) par.sample_min, (double) par.sample_max);
    }

    static double predicted(const bucket & b, int x, int32_t n, const double * expected) {
        const double t = b.a[x].step_us;
        if (t <= 0.0) {
            return 0.0;
        }
        return ((double) n + (x == 0 ? 0.0 : expected[x])) / t;
    }

    int pick(const bucket & b, int32_t n, const double * expected, int current) const {
        if (current < 0) {
            int best = 0;
            for (int x = 1; x < b.arms; ++x) {
                if (predicted(b, x, n, expected) > predicted(b, best, n, expected)) {
                    best = x;
                }
            }
            return best;
        }
        // the arm to beat: the current one, by the hysteresis, or by the start margin when it is plain decoding
        int best = current;
        double bar = predicted(b, current, n, expected) * (current == 0 ? par.start_margin : par.hysteresis);
        for (int x = 0; x < b.arms; ++x) {
            const double r = predicted(b, x, n, expected);
            if (x != current && r > bar) {
                best = x;
                bar  = r;
            }
        }
        return best;
    }

    void note(const bucket & b, int32_t n, const double * expected, const char * what) {
        char mode[48];
        if (b.chosen == 0) {
            std::snprintf(mode, sizeof(mode), "plain decoding");
        } else {
            std::snprintf(mode, sizeof(mode), "drafting up to %d tokens", arm_len(b.chosen, b.ceiling, par.floor_len));
        }
        char buf[260];
        std::snprintf(buf, sizeof(buf), "spec_auto: %s %s at %d%s decoding streams (predicted tokens/s: plain %.1f, drafting %d: %.1f",
                      what, mode, cur_bucket <= 8 ? cur_bucket : 8 << (cur_bucket - 9), cur_bucket <= 8 ? "" : " or more",
                      predicted(b, 0, n, expected) * 1e6, arm_len(1, b.ceiling), predicted(b, 1, n, expected) * 1e6);
        event += buf;
        if (b.arms > 2) {
            std::snprintf(buf, sizeof(buf), ", drafting %d: %.1f", arm_len(2, b.ceiling), predicted(b, 2, n, expected) * 1e6);
            event += buf;
        }
        if (b.arms > floor_arm) {
            std::snprintf(buf, sizeof(buf), ", floor %d: %.1f", arm_len(floor_arm, b.ceiling, par.floor_len), predicted(b, floor_arm, n, expected) * 1e6);
            event += buf;
        }
        event += ")\n";
    }

    mode_params par;
    std::string event;
    std::map<int32_t, bucket> buckets;
    int32_t  cur_bucket = 0;
    int      cur_arm    = 1;
    bool     cur_sample = false;
    bool     cur_rest   = false;
    bool     cur_wake   = false;
    bool     rested     = false; // the drafter skipped batches since it last processed one
    bool     rested_before = false; // rested and wake_left before the last rest_paused()
    int32_t  wake_before   = 0;
    int32_t  wake_left  = 0;
    int32_t  trial_left = 0;
    uint64_t n_switches = 0;
};

// One decoding slot at plan time.
struct slot_in {
    int32_t id;    // slot index
    int64_t task;  // task id: a new task resets the slot's estimate
    int32_t cap;   // longest draft allowed in this step (0: the slot does not draft now)
    int64_t n_ctx; // tokens in the slot's context
};

// At eight synchronized streams a few extra draft tokens leave the other
// streams verifying a succession of smaller batches. Pause this short burst
// together. Never inherit a pause across slot reuse or a long residual.
class short_mtp_group {
public:
    struct request {
        int32_t limit;
        int32_t remaining;
        bool eligible;
    };

    template<class GetRequest>
    bool pause(const std::vector<slot_in> & in, GetRequest get) {
        bool same = active;
        const bool draining = active && !in.empty() && in.size() < 8;
        active = false;
        if (!draining && in.size() != 8) {
            return false;
        }
        unsigned seen = 0;
        int32_t limit = 0, progress = 0;
        for (const auto & s : in) {
            if (s.id < 0 || s.id >= 8 || (seen & (1u << s.id))) {
                return false;
            }
            seen |= 1u << s.id;
            const auto r = get(s.id);
            if (!r.eligible || r.limit <= 0 || r.limit > 256 || r.remaining <= 0 ||
                    (limit && r.limit != limit)) {
                return false;
            }
            limit = r.limit;
            same = same && tasks[s.id] == s.task;
            progress = std::max(progress, r.limit - r.remaining);
            if (draining && r.remaining > 8) {
                return false;
            }
        }
        if (!same && (draining || progress > 8)) {
            return false; // do not join an existing decode midway
        }
        for (const auto & s : in) {
            tasks[s.id] = s.task;
        }
        active = true;
        return true;
    }

private:
    bool active = false;
    int64_t tasks[8] = {-1, -1, -1, -1, -1, -1, -1, -1};
};

// One fresh draft at trim time.
struct draft_in {
    int32_t       id;    // slot index
    int32_t       n;     // drafted tokens
    const float * p;     // drafter probability of each drafted token, or nullptr
};

class policy {
public:
    explicit policy(params p = params(), bool automatic = false, mode_params mp = mode_params())
        : par(p), automatic(automatic), mode_par(mp), modes(mp) {}

    // Draft length of each slot for this step, in the order of `in`.
    std::vector<int32_t> plan(const std::vector<slot_in> & in) {
        mp.acc = last.accepted; // accepted draft tokens of the previous step, before its record is cleared
        last = {};
        last.valid  = true;
        last.n_base = (int32_t) in.size();
        int64_t ctx_sum = 0;
        for (const auto & s : in) {
            ctx_sum += s.n_ctx;
        }
        last.key = key(slot_bucket((int32_t) in.size()), ctx_bucket(in.empty() ? 0 : ctx_sum / (int64_t) in.size()));

        std::vector<int32_t> out(in.size(), 0);
        if (in.empty()) {
            return out;
        }
        stats.plans++;

        if (automatic) {
            // only streams that may draft now count: a paused or replaying step is plain anyway
            if (max_cap(in) <= 0) {
                // no stream may draft (spec_max_streams paused drafting): the drafter rests, and
                // wakes like after a plain step before it drafts again
                mp.kind        = 0;
                last.mode_free = true;
                last.idle      = true;
                last.paused    = true;
                stats.idle++;
                modes.rest_paused();
                return out;
            }
            if (in.size() == 1 && new_task(in[0])) {
                modes.new_request(!prompt_missed);
                prompt_missed = false;
            }
            if (mode_par.wake > 0 && mode_par.multi_streams > 0 && (int32_t) in.size() >= mode_par.multi_streams) {
                return plan_multi(in, out);
            }
            multi_fold();
            last.mode_step = true;
            for (const auto & s : in) {
                slot(s.id, s.task); // a new task starts from the server-wide estimate
            }
            // the arms keep their lengths when the caps of a step are shorter (a request near its
            // end, a context near full): their step times stay comparable
            ceiling_seen = std::max(ceiling_seen, max_cap(in));
            const int32_t ceiling = ceiling_seen;
            double expected[mode_controller::max_arms] = {};
            for (int x = 1; x < mode_controller::max_arms; ++x) {
                // the effective length: a drafter may stop before the arm's length
                const int32_t len = mode_controller::arm_len(x, ceiling, modes.floor_len());
                if (len <= 0) {
                    continue; // no floor arm
                }
                const double  r   = modes.length_ratio((int32_t) in.size(), x);
                expected[x] = expected_accepted(in, std::max<int32_t>(1, (int32_t) std::lround(r * len)));
            }
            const int arm = modes.choose((int32_t) in.size(), ceiling, expected);
            if (arm == 0) {
                if (modes.sample()) {
                    // one stream drafts a sample, so the acceptance of the current text stays known
                    const size_t k = (size_t) (sample_next++ % in.size());
                    for (size_t d = 0; d < in.size(); ++d) {
                        const size_t i = (k + d) % in.size();
                        if (in[i].cap > 0) {
                            out[i] = std::min(in[i].cap, mode_par.sample_len);
                            last.kmax = out[i];
                            last.sample = true;
                            last.sample_expect = expected_accepted({ in[i] }, out[i]) / out[i];
                            stats.probes++;
                            break;
                        }
                    }
                    return out;
                }
                if (modes.resting()) {
                    last.idle = true;
                    stats.idle++;
                }
                return out;
            }
            const int32_t len = mode_controller::arm_len(arm, ceiling, modes.floor_len());
            last.floor = arm == mode_controller::floor_arm;
            // the chosen length for every stream that may draft
            for (size_t i = 0; i < in.size(); ++i) {
                out[i] = std::min(in[i].cap, len);
                stats.slots += in[i].cap > 0 ? 1 : 0;
                stats.tokens += std::max(out[i], 0);
                last.kmax = std::max(last.kmax, out[i]);
                last.planned += std::max(out[i], 0);
            }
            return out;
        }

        for (const auto & s : in) {
            slot(s.id, s.task); // a new task starts from the server-wide estimate
        }

        const curve & steps = step_cost[last.key];
        // the time of plain decoding at this shape is the reference: measure it first
        if (steps.step_at(last.n_base, par.cost_slope) <= 0.0) {
            return out;
        }

        const std::vector<double> g = global_conditional(max_cap(in));

        std::vector<std::vector<double>> cum(in.size());
        std::vector<int32_t> fixed(in.size(), 0);
        std::vector<bool> chooses(in.size(), false);
        for (size_t i = 0; i < in.size(); ++i) {
            const auto & s = in[i];
            if (s.cap <= 0) {
                continue;
            }
            slot_state & st = slot(s.id, s.task);
            if (st.wait > 0) {
                st.wait--;
                continue;
            }
            const std::vector<double> c = conditional(st.counts, s.cap, &g, par.prior, par.prior_weight);
            cum[i] = cumulative(c);
            if (st.off) {
                // a probe: a short draft whatever the estimate, to measure again. A probe that
                // was never verified (an n-gram drafter found no match) costs nothing and is
                // asked for again at the next step, so the slot catches the next match.
                if (!st.probe_pending) {
                    st.counts.decay(0.5);
                    st.probe_pending = true;
                }
                fixed[i] = std::min(s.cap, par.probe_len);
            } else {
                chooses[i] = true;
            }
        }

        const curve & drafts = draft_cost[slot_bucket((int32_t) in.size())];
        auto time = [&](int32_t extra, int32_t kmax) {
            const double t = steps.step_at(last.n_base + extra, par.cost_slope);
            return t <= 0.0 ? -1.0 : t + drafts.draft_at(kmax);
        };
        const choice ch = choose(cum, fixed, last.n_base, par.max_tokens - last.n_base, par.min_gain, time);
        const bool drafting = ch.best >= par.margin * ch.base;
        stats.margin_off += drafting ? 0 : 1;

        for (size_t i = 0; i < in.size(); ++i) {
            out[i] = drafting ? ch.len[i] : fixed[i];
            stats.slots += in[i].cap > 0 ? 1 : 0;
            stats.tokens += out[i];
            stats.probes += fixed[i] > 0 ? 1 : 0;
            last.kmax = std::max(last.kmax, out[i]);
            if (!chooses[i]) {
                continue;
            }
            slot_state & st = slots[in[i].id];
            if (out[i] > 0) {
                st.off     = false;
                st.backoff = par.probe_min;
            } else {
                // fall back to plain decoding, probe again later, less often each time
                stats.fallbacks++;
                st.off     = true;
                st.wait    = st.backoff - 1; // this step is the first plain one
                st.backoff = std::min(st.backoff * 2, par.probe_max);
            }
        }
        return out;
    }

    // The many-stream path: per number of streams, the measured step times with and without drafts and the
    // accepted tokens per slot and step, from which drafting is kept or dropped.
    struct multi_state {
        bool    drafting  = true;
        int32_t hold      = 0;     // plain steps left after a lost verdict
        int32_t backoff   = 0;
        int32_t probe_left = 0;    // plain steps still to measure before the verdict
        bool    probing   = false; // the plain steps are a probe that ends in a verdict
        int32_t n = 0;             // the drafting window
        double  us = 0.0, acc = 0.0, slotsteps = 0.0;
        int32_t pn = 0;            // the plain window
        double  pus = 0.0;
        double  td = 0.0, tp = 0.0, a = 0.0;
        bool    have_td = false, have_tp = false, have_a = false;
        int64_t since_probe = 0;
        bool    fixed_noted = false; // multi_fixed: the first fixed plan was logged
        double  ratio = 0.0;       // last verdict: tokens per second with drafts over without
        int32_t new_since = 0;     // new requests among these streams since the last verdict (multi_hold_fix)
        // measured draft length (mode_params::len_tune)
        int32_t len   = 0;         // the length of the steady windows (0: not started)
        int32_t run   = 0;         // the length of a probe window now (0: a steady window)
        int32_t stage = 0;         // 0 steady, 1 the longer probe is next or running, 2 the shorter one
        int32_t since = 0;         // steady windows since the last probe
        bool    probe_up = false, probe_down = false; // the probes this round needs
        std::vector<int32_t> age;  // windows since the step time of each length was measured
        curve   t;                 // step time (drafter and decode) by draft length
        // window price (mode_params::window_price)
        int32_t wp_floor   = 0;    // the length drafted without the window price (0: not started)
        int32_t wp_best    = 0;    // the priced length of the last round
        int64_t wp_round   = 0;    // rounds of this number of streams
        int64_t wp_at[33]  = {};   // round at which each length last ran (0: never)
        uint8_t wp_seen[33] = {};  // rounds of each length seen; the first wp_warm are not timed
        int32_t wp_since   = 0;    // rounds since the last look at the neighbours
        bool    wp_up      = true; // the next look goes to the longer neighbour first
        int32_t wp_probe_left = 0, wp_probe_len = 0;
        int32_t wp_since_check = 0;
        int32_t wp_check_left  = 0;
        double  wp_ptok = 0.0, wp_pus = 0.0; // priced rounds, recent (decayed) tokens and microseconds
        double  wp_ctok = 0.0, wp_cus = 0.0; // the rounds of the current check
        int32_t wp_lost    = 0;    // checks lost in a row
        int32_t wp_off_left = 0;   // rounds left at the floor length after lost checks
        int32_t wp_off_next = 0;   // the next such pause
        int     wp_phase   = 0;    // the current round: 1 priced, 2 a check, 3 off
        // acceptance gate (mode_params::accept_gate)
        int32_t g_floor    = 0;    // the fixed length of this number of streams
        int32_t g_long     = 0;    // the long length last drafted
        int32_t g_cap      = 0;    // the longest length the guard allows here (0: gate_len)
        int32_t g_n[2]     = {};   // rounds seen of the floor and of the long length
        double  g_us[2]    = {};   // their measured time, a running average
        double  g_tok      = 0.0;  // tokens of a long round per slot, a running average
        int32_t g_off_left = 0;    // rounds left at the floor length after the guard stopped the long one
        int32_t g_off_next = 0;    // the next such pause
    };
    // Many-stream path of automatic mode (see mode_params::multi_streams): a fixed short draft for every
    // slot that may draft, kept while its measured break-even holds. The drafter keeps processing the
    // batches in the plain steps (it never rests), so a switch back to drafting needs no wake.
    std::vector<int32_t> plan_multi(const std::vector<slot_in> & in, std::vector<int32_t> & out) {
        multi_fold();
        // Every stream is a new request and the drafter read their prompts (no prompt went by while it
        // rested): it holds everything these streams decode, so a rest at the end of the earlier requests
        // (their last plain steps) needs no wake. On the GB10 (Qwen4-35B-A3B, 4 streams) that wake made a
        // quarter of the rounds plain. One stream already does this (mode_controller::new_request).
        const int32_t n_in = (int32_t) in.size();
        bool all_new = rest_fix(n_in);
        for (const auto & s : in) {
            all_new = all_new && new_task(s);
        }
        if (all_new) {
            if (modes.rested_now() && !prompt_missed) {
                modes.woken();
                stats.pending++;
            }
            prompt_missed = false;
        }
        int32_t n_new = 0;
        for (const auto & s : in) {
            n_new += new_task(s) ? 1 : 0;
            slot(s.id, s.task);
        }
        ceiling_seen = std::max(ceiling_seen, max_cap(in));
        if (modes.rested_now()) {
            // the drafter skipped batches (a rest at one stream, or a pause): wake it before it drafts
            modes.woken();
            multi_wake_left = mode_par.wake;
            if (fixed_at(n_in) && multi_events < 16) {
                char nb[160];
                multi_events++;
                std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams, the drafter rested: %d plain steps before it drafts again\n", (int) in.size(), (int) multi_wake_left);
                multi_event += nb;
            }
        }
        const int32_t key_b = slot_bucket((int32_t) in.size());
        multi_state & m = multi_[key_b];
        last.multi_key = key_b;
        if (mode_par.gate_forget && gate_counting()) {
            gate_new += n_new;
            if (n_new > 0 && 2 * gate_new >= n_in) {
                gate_new = 0;
                gate_fresh_on = gate_open || mode_par.gate_fresh_open; // a closed gate keeps its memory unless gate_fresh_open
                gate_fresh_counts.clear();
            }
        }
        if (mode_par.multi_hold_fix) {
            m.new_since += n_new;
            if (!m.drafting && m.hold > mode_par.multi_backoff_min && 2 * m.new_since >= n_in) {
                m.hold    = mode_par.multi_backoff_min;
                m.backoff = mode_par.multi_backoff_min;
            }
        }
        if (multi_wake_left > 0) {
            multi_wake_left--;
            last.multi_kind = -1;
            return out;
        }
        const bool fixed = fixed_at(n_in);
        if (!fixed && !m.drafting) {
            if (m.probe_left > 0 || m.hold > 0) {
                if (m.probe_left == 0) {
                    m.hold--;
                }
                last.multi_kind = 2;
                if (m.hold == 0 && m.probe_left == 0) {
                    m.drafting = true;
                    m.n = 0; m.us = m.acc = m.slotsteps = 0.0;
                }
                return out;
            }
            m.drafting = true;
        }
        if (!fixed && m.probe_left > 0) {
            last.multi_kind = 2; // the plain step time is measured before the first verdict
            return out;
        }
        int32_t want = mode_par.multi_fixed && mode_par.multi_few_len > 0 && n_in <= mode_par.multi_few_streams
                           ? mode_par.multi_few_len : mode_par.multi_len;
        if (one_fixed(n_in)) {
            want = mode_par.one_fixed_len;
        }
        if (gate_on((int32_t) in.size())) {
            want = gate_plan(m, want, (int32_t) in.size());
        }
        const bool wp = wp_on((int32_t) in.size());
        if (wp) {
            want = wp_len(m, want, (int32_t) in.size());
        } else if (mode_par.len_tune && !fixed) {
            if (m.len <= 0) {
                m.len   = std::max<int32_t>(1, std::min(want, tune_cap()));
                m.since = std::max<int32_t>(0, mode_par.tune_every - 2); // the first probes come early
            }
            want = m.run > 0 ? m.run : m.len;
        }
        const int32_t len = std::max<int32_t>(1, std::min(want, ceiling_seen));
        last.multi_len = len;
        if ((fixed || wp) && !m.fixed_noted && multi_events < 16) {
            char nb[160];
            m.fixed_noted = true;
            multi_events++;
            if (wp) {
                std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: window price, floor drafts of %d\n", (int) in.size(), (int) m.wp_floor);
            } else {
                std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: fixed drafts of %d, no probes, no verdicts\n", (int) in.size(), (int) len);
            }
            multi_event += nb;
        }
        for (size_t i = 0; i < in.size(); ++i) {
            out[i] = std::min(in[i].cap, len);
            stats.slots += in[i].cap > 0 ? 1 : 0;
            stats.tokens += std::max(out[i], 0);
            last.kmax = std::max(last.kmax, out[i]);
            last.planned += std::max(out[i], 0);
        }
        last.multi_kind = 1;
        return out;
    }

    // Fold the step the many-stream path just ran (timed by observe_step, verified by observe_accept) into
    // its window, and decide when a window is full.
    void multi_fold() {
        const int kind = mp.kind;
        mp.kind = 0;
        const bool wp = wp_on((int32_t) mp.slots);
        if (wp && kind == 1 && mp.us > 0.0) {
            wp_fold(multi_[mp.key]);
        }
        if (gate_on((int32_t) mp.slots) && kind == 1 && mp.us > 0.0) {
            gate_fold(multi_[mp.key]);
        }
        if (fixed_at((int32_t) mp.slots) || kind == 0 || kind == -1 || mp.us <= 0.0) {
            return;
        }
        multi_state & m = multi_[mp.key];
        if (kind == 1) {
            m.n++;
            m.us += mp.us;
            m.acc += mp.acc;
            m.slotsteps += (double) mp.slots;
            m.since_probe++;
            if (mode_par.len_tune && !wp && mp.len > 0) {
                m.t.add(mp.len, mp.us, par.cost_alpha); // the step time of this length, from every step
            }
            if (m.n >= mode_par.multi_window && mode_par.len_tune && !wp && m.run > 0) {
                // a probe window of another length: it feeds the step time curve only, not the verdict
                m.n = 0; m.us = m.acc = m.slotsteps = 0.0;
                tune_probe_done(m);
            } else if (m.n >= mode_par.multi_window) {
                if (mode_par.len_tune && !wp) {
                    tune_steady_done(m);
                }
                const double t = m.us / m.n;
                const double a = m.slotsteps > 0.0 ? m.acc / m.slotsteps : 0.0;
                m.td = m.have_td ? m.td + 0.5 * (t - m.td) : t;
                m.a  = m.have_a ? m.a + 0.5 * (a - m.a) : a;
                m.have_td = m.have_a = true;
                m.n = 0; m.us = m.acc = m.slotsteps = 0.0;
                if (!m.have_tp || m.since_probe >= mode_par.multi_refresh) {
                    // the plain step time is old or unknown: measure it before the verdict
                    m.drafting = false;
                    m.probe_left = mode_par.multi_probe;
                    m.probing = true;
                    m.pn = 0; m.pus = 0.0;
                    m.hold = 0;
                    m.since_probe = 0;
                } else {
                    multi_verdict(m, mp.key, mp.slots);
                }
            }
        } else {
            m.pn++;
            m.pus += mp.us;
            if (m.probe_left > 0) {
                m.probe_left--;
            }
            if (m.pn >= mode_par.multi_probe) {
                const double t = m.pus / m.pn;
                m.tp = m.have_tp ? m.tp + 0.5 * (t - m.tp) : t;
                m.have_tp = true;
                m.pn = 0; m.pus = 0.0;
                if (m.probing && m.probe_left == 0 && m.have_td) {
                    m.probing = false;
                    multi_verdict(m, mp.key, mp.slots);
                }
            }
        }
    }

    // ---- acceptance gate (mode_params::accept_gate)

    bool gate_on(int32_t n_slots) const {
        if (one_gate(n_slots)) {
            return true;
        }
        return mode_par.accept_gate && mode_par.multi_fixed && !mode_par.window_price &&
               !(mode_par.gate_yields && n_slots <= 1);
    }

    // localai_dflash_one_stream: the acceptance gate of one stream (mode_params::one_gate_len), with the thresholds
    // and the guard of the gate.
    bool one_gate(int32_t n_slots) const {
        return one_fixed(n_slots) && mode_par.one_gate_len > mode_par.one_fixed_len && !mode_par.window_price;
    }

    bool gate_counting() const {
        return mode_par.accept_gate || (mode_par.one_fixed_len > 0 && mode_par.multi_streams == 1 && mode_par.one_gate_len > mode_par.one_fixed_len);
    }

    // The draft length of this round for every slot: the fixed length, or the long one while the gate is open.
    int32_t gate_plan(multi_state & m, int32_t floor_len, int32_t n_slots) {
        m.g_floor = floor_len;
        const double seen  = gate_counts.den.size() > 0 ? gate_counts.den[0] : 0.0;
        const double seen2 = gate_counts.den.size() > 1 ? gate_counts.den[1] : 0.0;
        const double a1 = seen > 0.0 ? gate_counts.num[0] / seen : 0.0;
        const double a2 = seen2 > 0.0 ? gate_counts.num[1] / seen2 : 0.0;
        const bool open = gate_open_fresh ||
                          accept_gate_next(gate_open, a1, a2, seen, seen2, mode_par.gate_open, mode_par.gate_close,
                                           mode_par.gate_min_seen);
        gate_open_fresh = false;
        if (open != gate_open && gate_events < 16) {
            char nb[200];
            gate_events++;
            std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: acceptance gate %s (first two draft positions %.2f and %.2f over %.0f drafts)\n",
                          (int) n_slots, open ? "open" : "closed", a1, a2, seen);
            multi_event += nb;
        }
        gate_open = open;
        if (m.g_off_left > 0) {
            m.g_off_left--;
            return floor_len;
        }
        const int32_t g_len = one_gate(n_slots) ? mode_par.one_gate_len : mode_par.gate_len;
        const int32_t long_len = std::min(m.g_cap > 0 ? std::min(m.g_cap, g_len) : g_len, ceiling_seen);
        if (!open || long_len <= floor_len) {
            return floor_len;
        }
        if (m.g_n[0] < mode_par.gate_warm + mode_par.gate_check) {
            return floor_len; // the floor round of this number of streams is timed first: the guard needs it
        }
        stats.gate_long++;
        return long_len;
    }

    // A round of the fixed-length path was timed (mp): the guard compares the long rounds with the floor rounds.
    void gate_fold(multi_state & m) {
        if (mp.len <= 0 || m.g_floor <= 0 || mp.slots <= 0) {
            return;
        }
        const int i = mp.len > m.g_floor ? 1 : mp.len == m.g_floor ? 0 : -1;
        if (i < 0) {
            return; // a round cut short by the caps of the slots: neither length
        }
        if (i == 1 && mp.len != m.g_long) {
            m.g_long = mp.len;
            m.g_n[1] = 0;
            m.g_us[1] = m.g_tok = 0.0;
        }
        const int32_t n = m.g_n[i]++;
        if (n < mode_par.gate_warm) {
            return;
        }
        // a plain mean over the first 50 timed rounds, then a slow running average: one stream gives one draft
        // a round, and a fast average of so few moves by more than the differences the guard looks for
        const int32_t k = n - mode_par.gate_warm + 1;
        const double w = std::max(0.02, 1.0 / (double) k);
        const double us = k == 1 ? mp.us : std::min<double>(mp.us, 2.0 * m.g_us[i]);
        m.g_us[i] += w * (us - m.g_us[i]);
        if (i == 1) {
            const double tok = ((double) mp.slots + mp.acc) / (double) mp.slots;
            m.g_tok += w * (tok - m.g_tok);
        }
        if (i != 1 || m.g_n[1] < mode_par.gate_warm + mode_par.gate_check_long || m.g_n[0] < mode_par.gate_warm + mode_par.gate_check) {
            return;
        }
        // the floor round at the same acceptance: 1 + the chance that positions 0..j are all accepted, summed
        double tok_floor = 1.0, run = 1.0;
        for (int32_t j = 0; j < m.g_floor; ++j) {
            const double den = j < (int32_t) gate_counts.den.size() ? gate_counts.den[j] : 0.0;
            const double a = den > 0.0 ? gate_counts.num[j] / den : 0.0;
            run *= a;
            tok_floor += run;
        }
        const int stop = accept_gate_stop(m.g_us[0], m.g_us[1], tok_floor, m.g_tok, mode_par.gate_stretch, mode_par.gate_gain);
        if (stop == 0) {
            return;
        }
        char nb[240];
        if (stop == 1 && m.g_long - 1 > m.g_floor) {
            m.g_cap = m.g_long - 1; // the next long rounds are timed afresh (gate_fold sees a new long length)
            std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: acceptance gate drafts %d, not %d (a round of %.1f ms against %.1f ms for drafts of %d)\n",
                          (int) mp.slots, (int) m.g_cap, (int) m.g_long, m.g_us[1] / 1000.0, m.g_us[0] / 1000.0, (int) m.g_floor);
        } else {
            m.g_off_next = m.g_off_next <= 0 ? mode_par.gate_off_min : std::min(m.g_off_next * 2, mode_par.gate_off_max);
            m.g_off_left = m.g_off_next;
            std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: acceptance gate paused for %d rounds (drafts of %d: %.1f ms and %.2f tokens a slot, drafts of %d: %.1f ms and %.2f predicted)\n",
                          (int) mp.slots, (int) m.g_off_left, (int) m.g_long, m.g_us[1] / 1000.0, m.g_tok,
                          (int) m.g_floor, m.g_us[0] / 1000.0, tok_floor);
        }
        m.g_n[1] = 0;
        m.g_us[1] = m.g_tok = 0.0;
        if (gate_off_events < 16) {
            gate_off_events++;
            multi_event += nb;
        }
    }

    // ---- window price (mode_params::window_price)

    // Expected tokens per slot and microsecond of a round with drafts of `len`: (1 + expected accepted drafts)
    // over the measured step time of that length. 0 when the length was never timed at this number of streams.
    // The window price acts from 2 streams: at one stream the verify pass is most of the round and a priced
    // window was predicted under 1% faster than a fixed length (GB10 replay), so one stream keeps its length.
    // The two rest fixes (a step of pending drafts and new requests whose prompts the drafter read are not
    // rests) act where the many-stream path drafts a fixed length and wakes for 32 plain steps after a rest.
    // With the measured length (NVIDIA cards with their own memory) the same fixes measured 1% to 4% slower at
    // 4 and 8 streams on an RTX 5090, so that path keeps the old reading.
    bool rest_fix(int32_t n_slots) const {
        return fixed_at(n_slots) && !mode_par.pending_rest;
    }

    // One decoding stream with a fixed draft of one_fixed_len tokens (mode_params::one_fixed_len).
    bool one_fixed(int32_t n_slots) const {
        return mode_par.one_fixed_len > 0 && mode_par.multi_streams == 1 && n_slots == 1;
    }

    // The many-stream path drafts a fixed length at this number of streams: no verdicts, no probes.
    bool fixed_at(int32_t n_slots) const {
        return mode_par.multi_fixed || one_fixed(n_slots);
    }

    bool wp_on(int32_t n_slots) const {
        return mode_par.window_price && n_slots >= 2;
    }

    double wp_rate(const multi_state & m, int32_t len, const std::vector<double> & cum) const {
        if (len <= 0 || !m.t.known(len) || m.t.v[len] <= 0.0) {
            return 0.0;
        }
        double e = 0.0;
        for (int32_t j = 0; j < len && j < (int32_t) cum.size(); ++j) {
            e += cum[j];
        }
        return (1.0 + e) / m.t.v[len];
    }

    // The draft length of this round for every slot. `floor_len` is the length the path drafts without the
    // window price; it is the start, the length of the checks and the fallback.
    int32_t wp_len(multi_state & m, int32_t floor_len, int32_t n_slots) {
        const int32_t cap = std::min<int32_t>(tune_cap(), 32);
        floor_len = std::clamp<int32_t>(floor_len, 1, cap);
        if (m.wp_floor != floor_len) {
            if (m.wp_floor == 0) {
                m.wp_since = std::max<int32_t>(0, mode_par.wp_explore - 4); // the first look comes early
            }
            m.wp_floor = floor_len;
        }
        m.wp_round++;
        int32_t len = floor_len;
        if (m.wp_off_left > 0) {
            // two checks were lost: the floor length for a while, then the price again
            m.wp_off_left--;
            m.wp_phase = 3;
        } else if (m.wp_check_left > 0) {
            m.wp_check_left--;
            m.wp_phase = 2;
        } else if (m.wp_probe_left > 0) {
            m.wp_probe_left--;
            m.wp_phase = 1;
            len = m.wp_probe_len;
        } else {
            m.wp_phase = 1;
            const std::vector<double> cum = cumulative(conditional(wp_counts, cap + 1, nullptr, par.prior, par.prior_weight));
            int32_t best = floor_len;
            double  best_rate = wp_rate(m, floor_len, cum);
            for (int32_t l = 1; l <= cap; ++l) {
                const double r = wp_rate(m, l, cum);
                if (r > best_rate) {
                    best = l;
                    best_rate = r;
                }
            }
            len = best;
            if (++m.wp_since >= mode_par.wp_explore && best_rate > 0.0) {
                // a look at the neighbours: one never timed or timed long ago is probed for a few rounds. A
                // longer one never timed only when its estimate (the step time extrapolated from the measured
                // lengths) comes within wp_reach of the best: drafting it costs real time.
                m.wp_since = 0;
                for (int pass = 0; pass < 2; ++pass) {
                    const bool up = (pass == 0) == m.wp_up;
                    const int32_t c = up ? best + 1 : best - 1;
                    if (c < 1 || c > cap) {
                        continue;
                    }
                    const bool stale = m.wp_at[c] == 0 || m.wp_round - m.wp_at[c] > mode_par.wp_stale;
                    if (!stale) {
                        continue;
                    }
                    if (up && !m.t.known(c)) {
                        const double t = m.t.step_at(c, par.cost_slope);
                        double e = 0.0;
                        for (int32_t j = 0; j < c && j < (int32_t) cum.size(); ++j) {
                            e += cum[j];
                        }
                        if (t <= 0.0 || (1.0 + e) / t < mode_par.wp_reach * best_rate) {
                            continue;
                        }
                    }
                    m.wp_probe_len  = c;
                    m.wp_probe_left = std::max<int32_t>(0, mode_par.wp_probe - 1);
                    len = c;
                    break;
                }
                m.wp_up = !m.wp_up;
            }
            if (len != m.wp_best && m.wp_probe_left == 0 && len == best && wp_events < 32) {
                char nb[200];
                wp_events++;
                std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: window price drafts %d (predicted %.2f tokens a ms and slot, step %.1f ms)\n",
                              (int) n_slots, (int) best, best_rate * 1000.0, m.t.known(best) ? m.t.v[best] / 1000.0 : 0.0);
                multi_event += nb;
            }
            if (len == best) {
                m.wp_best = best;
            }
            if (++m.wp_since_check >= mode_par.wp_check_every && mode_par.wp_check_len > 0) {
                m.wp_since_check = 0;
                m.wp_check_left  = mode_par.wp_check_len;
                m.wp_ctok = m.wp_cus = 0.0;
            }
        }
        len = std::clamp<int32_t>(len, 1, cap);
        m.wp_at[len] = m.wp_round;
        last.wp_phase = m.wp_phase;
        stats.wp_len[std::min<int32_t>(len, 8)]++;
        return len;
    }

    // A round of the window price was timed (mp): its step time feeds the time of its length; priced rounds
    // and checks feed the comparison with the floor length.
    void wp_fold(multi_state & m) {
        if (mp.len > 0 && mp.len <= 32) {
            // The first rounds of a length build the graph of a new batch shape: a step of several times the
            // real one would price the length out until it is stale. They are not timed, and one slow round
            // later (a prompt of another slot, a stall) counts at most twice the time measured so far.
            if (m.wp_seen[mp.len] < mode_par.wp_warm) {
                m.wp_seen[mp.len]++;
            } else {
                const double us = m.t.known(mp.len) ? std::min<double>(mp.us, 2.0 * m.t.v[mp.len]) : mp.us;
                m.t.add(mp.len, us, par.cost_alpha);
            }
        }
        const double tok = (double) mp.slots + mp.acc;
        if (mp.wp == 1) {
            m.wp_ptok = m.wp_ptok * mode_par.wp_recent + tok;
            m.wp_pus  = m.wp_pus  * mode_par.wp_recent + mp.us;
        } else if (mp.wp == 2) {
            m.wp_ctok += tok;
            m.wp_cus  += mp.us;
            if (m.wp_check_left == 0 && m.wp_cus > 0.0 && m.wp_pus > 0.0) {
                const double floor_rate = m.wp_ctok / m.wp_cus;
                const double price_rate = m.wp_ptok / m.wp_pus;
                const bool lost = floor_rate > mode_par.wp_check_margin * price_rate;
                m.wp_lost = lost ? m.wp_lost + 1 : 0;
                if (m.wp_lost >= 2) {
                    m.wp_lost = 0;
                    m.wp_off_next = m.wp_off_next <= 0 ? mode_par.wp_off_min : std::min(m.wp_off_next * 2, mode_par.wp_off_max);
                    m.wp_off_left = m.wp_off_next;
                    m.wp_ptok = m.wp_pus = 0.0;
                    if (wp_off_events < 16) {
                        char nb[200];
                        wp_off_events++;
                        std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: window price off for %d rounds (drafts of %d: %.2f against %.2f tokens a ms)\n",
                                      (int) mp.slots, (int) m.wp_off_left, (int) m.wp_floor, floor_rate * 1000.0, price_rate * 1000.0);
                        multi_event += nb;
                    }
                }
            }
        }
    }

    // ---- measured draft length (mode_params::len_tune)

    int32_t tune_cap() const {
        return std::max<int32_t>(1, std::min(mode_par.tune_max, ceiling_seen > 0 ? ceiling_seen : mode_par.tune_max));
    }

    // Predicted tokens per slot and microsecond of drafts of `len` tokens: (1 + accepted tokens expected at
    // this length) over the measured step time of this length. 0 when the length was never measured.
    double tune_rate(const multi_state & m, int32_t len) const {
        if (len <= 0 || !m.t.known(len)) {
            return 0.0;
        }
        double e = 0.0;
        for (const double x : cumulative(conditional(tune_counts, len, nullptr, par.prior, par.prior_weight))) {
            e += x;
        }
        return (1.0 + e) / m.t.v[len];
    }

    // A steady window ended: after tune_every of them the neighbouring lengths are looked at. A neighbour whose
    // step time was measured lately costs no probe: the shorter one is judged from the counts and its step
    // time at once, the longer one is probed only when the counts, read with the acceptance of its extra
    // position as high as that of the last one, predict it faster (a probe also teaches that acceptance).
    void tune_steady_done(multi_state & m) {
        if (m.stage != 0) {
            return;
        }
        if (m.age.size() < 32) {
            m.age.assign(32, 1 << 20);
        }
        for (auto & a : m.age) {
            a = std::min<int32_t>(a + 1, 1 << 20);
        }
        if (m.len > 0 && m.len < (int32_t) m.age.size()) {
            m.age[m.len] = 0;
        }
        if (++m.since < mode_par.tune_every) {
            return;
        }
        m.since = 0;
        const int32_t cap  = tune_cap();
        const double  bar  = tune_rate(m, m.len) * mode_par.tune_margin;
        const auto fresh = [&](int32_t l) { return l >= 1 && l < (int32_t) m.age.size() && m.t.known(l) && m.age[l] < mode_par.tune_fresh; };
        m.probe_up   = m.len + 1 <= cap && (!fresh(m.len + 1) || tune_rate(m, m.len + 1) > bar);
        m.probe_down = false;
        if (m.len - 1 >= 1) {
            if (!fresh(m.len - 1)) {
                m.probe_down = true;
            } else if (tune_rate(m, m.len - 1) > bar) {
                tune_move(m, m.len - 1);
                return;
            }
        }
        if (m.probe_up || m.probe_down) {
            m.stage = 1;
            tune_next_probe(m);
        }
    }

    void tune_move(multi_state & m, int32_t best) {
        if (multi_events < 32) {
            char nb[200];
            multi_events++;
            std::snprintf(nb, sizeof(nb), "spec_auto: %d decoding streams: draft length %d -> %d (predicted %.2f -> %.2f tokens a ms and slot, step %.1f -> %.1f ms)\n",
                          (int) mp.slots, (int) m.len, (int) best, tune_rate(m, m.len) * 1000.0, tune_rate(m, best) * 1000.0,
                          m.t.v[m.len] / 1000.0, m.t.v[best] / 1000.0);
            multi_event += nb;
        }
        m.len = best;
        // the verdict measures the new length from its next window
        m.have_td = m.have_a = false;
        m.since = std::max<int32_t>(0, mode_par.tune_every - 2); // look again soon: it may go further
    }

    // The length of the next probe window, or the decision when the probes are done.
    void tune_next_probe(multi_state & m) {
        const int32_t cap = tune_cap();
        m.len = std::min(m.len, cap);
        while (m.stage == 1 || m.stage == 2) {
            const bool wanted = m.stage == 1 ? m.probe_up : m.probe_down;
            const int32_t cand = m.stage == 1 ? m.len + 1 : m.len - 1;
            if (wanted && cand >= 1 && cand <= cap) {
                m.run = cand;
                return;
            }
            m.stage++;
        }
        m.run = 0;
        m.stage = 0;
        m.probe_up = m.probe_down = false;
        // the best predicted length of the measured neighbours takes over
        int32_t best = m.len;
        double  best_rate = tune_rate(m, m.len);
        const double bar = best_rate * mode_par.tune_margin;
        for (int32_t cand : { m.len + 1, m.len - 1 }) {
            const double r = cand >= 1 && cand <= cap ? tune_rate(m, cand) : 0.0;
            if (r > bar && r > best_rate) {
                best = cand;
                best_rate = r;
            }
        }
        if (best != m.len) {
            tune_move(m, best);
        }
    }

    void tune_probe_done(multi_state & m) {
        if (m.run >= 1 && m.run < (int32_t) m.age.size()) {
            m.age[m.run] = 0;
        }
        m.run = 0;
        m.stage++;
        tune_next_probe(m);
    }

    void multi_verdict(multi_state & m, int32_t key_b, int32_t slots) {
        if (m.td <= 0.0 || m.tp <= 0.0) {
            return;
        }
        // tokens per step of the slots: 1 + accepted per slot with drafts, 1 without
        m.ratio = (1.0 + m.a) * m.tp / m.td;
        m.new_since = 0;
        const bool pays = m.ratio >= mode_par.multi_margin;
        char b[200];
        if (pays) {
            m.backoff = mode_par.multi_backoff_min;
            m.drafting = true;
            m.hold = 0;
        } else {
            const bool level = mode_par.multi_hold_fix && m.ratio * mode_par.multi_margin >= 1.0;
            m.backoff = (m.backoff <= 0 || level) ? mode_par.multi_backoff_min : std::min(m.backoff * 2, mode_par.multi_backoff_max);
            m.drafting = false;
            m.hold = m.backoff;
            m.probe_left = 0;
        }
        if (pays != multi_last_pays || multi_events < 16) {
            multi_events++;
            std::snprintf(b, sizeof(b), "spec_auto: %s at %d decoding streams (drafts of %d: %.2f accepted a slot, step %.1f ms with drafts, %.1f ms without: %.2fx)\n",
                          pays ? "drafting" : "plain decoding", (int) slots, (int) std::min(mode_par.multi_len, ceiling_seen),
                          m.a, m.td / 1000.0, m.tp / 1000.0, m.ratio);
            multi_event += b;
            multi_last_pays = pays;
        }
        (void) key_b;
    }

    // The last plan drafts without the drafter's confidence cut: several streams (the fixed short
    // length), or the floor arm at one stream. The server sets p_min 0 for the step.
    bool uncut_step() const { return last.multi_kind == 1 || last.floor; }

    // Wall time of the drafter for the last plan.
    void observe_draft(int64_t us) {
        if (us > 0) {
            last.mode_us += (double) us;
        }
        if (!last.valid || last.kmax <= 0 || us < 0) {
            return;
        }
        draft_cost[slot_bucket(last.n_base)].add(last.kmax, (double) us, par.cost_alpha);
        last.draft_us = (double) us;
    }

    // Wall time of the decode and sampling of the last plan's step. `clean`
    // is false when the batch held prompt tokens too: such a step is not a
    // decode step and is not recorded.
    void observe_step(int64_t us, int32_t n_tokens, bool clean) {
        if (!last.valid) {
            return;
        }
        last.valid = false;
        if (last.paused && clean && n_tokens > last.n_base && rest_fix(last.n_base)) {
            // no slot could draft because every slot still held a draft: the batch carried those drafts, so the
            // server ran the drafter on it (it rests only on a batch without drafts). Not a rest, no wake. On the
            // GB10 (Qwen4-35B-A3B, 4 streams) such steps after each new prompt cost 25% of the rounds in plain steps.
            modes.undo_rest();
            last.idle = false;
            stats.idle--;
            stats.pending++;
        }
        if (!clean && last.idle) {
            prompt_missed = true; // prompt tokens went by while the drafter rested
        }
        if (last.multi_kind != 0) {
            mp.kind = last.multi_kind;
            mp.us   = clean && us > 0 ? last.mode_us + (double) us : 0.0;
            mp.key  = last.multi_key;
            mp.slots = last.n_base;
            mp.len   = last.multi_len;
            mp.wp    = last.wp_phase;
        }
        if (last.mode_step) {
            modes.observe(last.mode_us + (double) us, clean, (double) last.drafted, (double) last.planned);
        }
        // the step cost table describes steps while the drafter runs; an idle step is cheaper
        if (!clean || last.idle || n_tokens <= 0 || n_tokens > par.max_tokens || us <= 0) {
            return;
        }
        step_cost[last.key].add(n_tokens, (double) us, par.cost_alpha);
    }

    // True when this step decodes without drafting in automatic mode: the
    // drafter need not process the batch.
    bool idle() const {
        return last.valid && last.idle;
    }

    // A verified draft of slot `id`: n_draft tokens, the first n_accepted
    // accepted. p holds the drafter's probability of each drafted token, or
    // is nullptr.
    void observe_accept(int32_t id, int32_t n_draft, int32_t n_accepted, const float * p) {
        if (id < 0 || n_draft <= 0) {
            return;
        }
        n_accepted = std::clamp(n_accepted, 0, n_draft);
        last.accepted += n_accepted;
        last.drafted  += n_draft;
        if (last.sample) {
            // a sample accepted whole is a surprise only when the estimate expected little of it
            modes.sample_result(n_accepted >= n_draft && last.sample_expect < mode_par.surprise_below);
        }
        if (id >= (int32_t) slots.size()) {
            slots.resize(id + 1);
        }
        slot_state & st = slots[id];
        if (st.probe_pending) {
            // the next plan decides on the probe's result; a new fallback waits the doubled time
            st.probe_pending = false;
            st.off           = false;
        }
        st.counts.decay(par.decay_slot);
        st.counts.add(n_draft, n_accepted);
        global.decay(par.decay_global);
        global.add(n_draft, n_accepted);
        if (gate_counting()) {
            gate_counts.decay(mode_par.gate_decay);
            gate_counts.add(n_draft, n_accepted);
            if (gate_fresh_on && !gate_open && mode_par.gate_fresh_open) {
                // a closed gate and a new request: the request's own drafts may open it (gate_fresh_open)
                gate_fresh_counts.add(n_draft, n_accepted);
                const accept_counts & f = gate_fresh_counts;
                const int32_t n = (int32_t) f.den[0];
                if (n == mode_par.gate_fresh_open_n || n == 2 * mode_par.gate_fresh_open_n) {
                    const double f2 = f.den.size() > 1 ? f.den[1] : 0.0;
                    const bool open = accept_gate_next(false, f.num[0] / f.den[0], f2 > 0.0 ? f.num[1] / f2 : 0.0, f.den[0], f2,
                                                       mode_par.gate_fresh_open_at, mode_par.gate_close, 0.0);
                    if (open) {
                        gate_counts = gate_fresh_counts; // the request's own drafts become the memory
                        gate_open_fresh = true;          // gate_plan opens on them
                        gate_fresh_on = false;
                    } else if (n == 2 * mode_par.gate_fresh_open_n) {
                        gate_fresh_on = false;
                    }
                }
            } else if (gate_fresh_on && !gate_open) {
                gate_fresh_on = false; // the gate closed on its own
            } else if (gate_fresh_on) {
                gate_fresh_counts.add(n_draft, n_accepted);
                const accept_counts & f = gate_fresh_counts;
                if (f.den[0] >= mode_par.gate_fresh) {
                    const double f2 = f.den.size() > 1 ? f.den[1] : 0.0;
                    const bool keep = accept_gate_next(true, f.num[0] / f.den[0], f2 > 0.0 ? f.num[1] / f2 : 0.0, f.den[0], f2,
                                                       mode_par.gate_open, mode_par.gate_close, mode_par.gate_min_seen);
                    if (!keep) {
                        gate_counts = gate_fresh_counts; // the gate closes at the next plan, on the new requests only
                    }
                    gate_fresh_on = false;
                }
            }
        }
        if (mode_par.len_tune) {
            tune_counts.decay(mode_par.tune_decay);
            tune_counts.add(n_draft, n_accepted);
        }
        if (mode_par.window_price) {
            wp_counts.decay(mode_par.wp_decay);
            wp_counts.add(n_draft, n_accepted);
        }
        if (p) {
            for (int32_t i = 0; i < std::min(n_accepted + 1, n_draft); ++i) {
                calib.add(p[i], i < n_accepted, par.decay_calib);
            }
        }
    }

    // Length to keep of each fresh draft of the last plan, in the order of
    // `in`. Drafts with the drafter's probabilities are cut where the next
    // token costs more verify time than its calibrated chance of acceptance
    // is worth; drafts without them are kept whole.
    std::vector<int32_t> trim(const std::vector<draft_in> & in) const {
        std::vector<int32_t> out(in.size());
        bool any_p = false;
        for (size_t i = 0; i < in.size(); ++i) {
            out[i] = in[i].n;
            any_p |= in[i].p != nullptr && in[i].n > 0;
        }
        if (!any_p || !last.valid || automatic) {
            return out;
        }
        const auto it = step_cost.find(last.key);
        if (it == step_cost.end()) {
            return out;
        }
        const curve & steps = it->second;

        std::vector<std::vector<double>> cum(in.size());
        std::vector<int32_t> fixed(in.size(), 0);
        for (size_t i = 0; i < in.size(); ++i) {
            if (in[i].p && in[i].n > 0) {
                std::vector<double> c(in[i].n);
                for (int32_t j = 0; j < in[i].n; ++j) {
                    c[j] = calib.at(in[i].p[j], par.calib_weight);
                }
                cum[i] = cumulative(c);
            } else {
                cum[i].assign(std::max(in[i].n, 0), 0.0); // kept whole, gains do not matter
                fixed[i] = in[i].n;
            }
        }
        const double t_draft = last.draft_us;
        auto time = [&](int32_t extra, int32_t) {
            const double t = steps.step_at(last.n_base + extra, par.cost_slope);
            return t <= 0.0 ? -1.0 : t + t_draft;
        };
        const choice ch = choose(cum, fixed, last.n_base, par.max_tokens - last.n_base, 0.0, time);
        if (ch.base <= 0.0) {
            return out;
        }
        for (size_t i = 0; i < in.size(); ++i) {
            out[i] = std::min(out[i], ch.len[i]);
        }
        return out;
    }

    // One log line every `every` plans, else empty: what the policy chose since the last one.
    std::string report(uint64_t every = 4096) {
        std::string ev = modes.take_event();
        ev += multi_event;
        multi_event.clear();
        if (stats.plans < every) {
            return ev;
        }
        char buf[320];
        std::snprintf(buf, sizeof(buf),
                      "spec_adaptive: %llu steps, %.2f draft tokens per drafting slot, %llu steps without drafting by the margin, %llu fallbacks, %llu probes, %llu steps with the drafter idle, %llu mode switches\n",
                      (unsigned long long) stats.plans, stats.slots ? (double) stats.tokens / (double) stats.slots : 0.0,
                      (unsigned long long) stats.margin_off, (unsigned long long) stats.fallbacks,
                      (unsigned long long) stats.probes, (unsigned long long) stats.idle,
                      (unsigned long long) modes.switches());
        std::string out = ev + buf;
        if (stats.pending > 0 || mode_par.window_price) {
            std::snprintf(buf, sizeof(buf), "spec_adaptive: %llu rests were not counted (pending drafts, or prompts the drafter read)", (unsigned long long) stats.pending);
            out += buf;
            if (mode_par.window_price) {
                out += "; window price rounds by draft length:";
                for (int l = 1; l <= 8; ++l) {
                    if (stats.wp_len[l] > 0) {
                        std::snprintf(buf, sizeof(buf), " %d%s:%llu", l, l == 8 ? "+" : "", (unsigned long long) stats.wp_len[l]);
                        out += buf;
                    }
                }
            }
            out += "\n";
        }
        stats = {};
        return out;
    }

    // Inspection, for tests and logs.
    double acceptance(int32_t id, int32_t pos) const {
        if (id < 0 || id >= (int32_t) slots.size()) {
            return -1.0;
        }
        const auto g = global_conditional(pos + 1);
        return conditional(slots[id].counts, pos + 1, &g, par.prior, par.prior_weight)[pos];
    }
    bool falling_back(int32_t id) const {
        return id >= 0 && id < (int32_t) slots.size() && (slots[id].off || slots[id].wait > 0);
    }
    bool probing(int32_t id) const {
        return id >= 0 && id < (int32_t) slots.size() && slots[id].probe_pending;
    }
    double calibrated(float p) const {
        return calib.at(p, par.calib_weight);
    }
    const mode_controller & mode() const {
        return modes;
    }

private:
    struct slot_state {
        int64_t       task    = -1;
        accept_counts counts;
        bool          off     = false; // fell back to plain decoding
        bool          probe_pending = false; // a probe was asked for and not verified yet
        int32_t       wait    = 0;     // plain steps left before the next probe
        int32_t       backoff = 8;     // wait after the next fallback
    };

    struct step_plan {
        bool    valid     = false;
        int32_t key       = 0;
        int32_t n_base    = 0;
        int32_t kmax      = 0;
        double  draft_us  = 0.0;
        bool    mode_step = false; // automatic mode measured this step
        bool    mode_free = false; // no stream could draft: plain whatever the mode
        bool    paused    = false; // automatic mode: no stream could draft, booked as a rest of the drafter
        bool    idle      = false; // automatic mode chose plain decoding with the drafter idle
        bool    sample    = false; // automatic mode: one stream drafts a sample in plain decoding
        bool    floor     = false; // automatic mode: the floor arm drafts in this step
        double  sample_expect = 0.0; // the share of the sample the estimate expected to be accepted
        int32_t accepted  = 0;     // draft tokens accepted in this step
        int32_t drafted   = 0;     // draft tokens verified in this step
        int32_t planned   = 0;     // draft tokens the chosen arm allowed (automatic mode)
        double  mode_us   = 0.0;   // drafter time of this step
        int     multi_kind = 0;    // many-stream path: 1 a step with drafts, 2 a step without, -1 a wake step
        int32_t multi_key = 0;
        int32_t multi_len = 0;     // many-stream path: the length of the draft of this step
        int     wp_phase  = 0;     // window price: 1 a priced round, 2 a check at the floor length, 3 off
    };

    struct {
        int     kind = 0;          // the last many-stream step: 1 with drafts, 2 without
        double  us = 0.0, acc = 0.0;
        int32_t key = 0, slots = 0, len = 0;
        int     wp = 0;            // the window price phase of that step (multi_state::wp_phase)
    } mp;
    std::map<int32_t, multi_state> multi_;
    int32_t multi_wake_left = 0;
    std::string multi_event;
    bool multi_last_pays = true;
    bool prompt_missed = false; // automatic mode: a prompt was read while the drafter rested
    int multi_events = 0;
    int wp_events = 0;     // window price: log lines of a new priced length
    int wp_off_events = 0; // window price: log lines of a fallback to the floor length

    params par;
    bool automatic = false;
    mode_params mode_par;
    mode_controller modes;
    uint64_t sample_next  = 0; // the stream that drafts the next sample in plain decoding
    int32_t  ceiling_seen = 0; // longest cap seen: the limit the arms are cut from
    std::vector<slot_state> slots;
    accept_counts global;
    accept_counts tune_counts; // verified drafts of the many-stream path with a measured length (slower decay)
    accept_counts wp_counts;   // verified drafts for the window price (short memory)
    accept_counts gate_counts; // verified drafts for the acceptance gate (short memory)
    bool gate_open = false;    // acceptance gate: the long length is drafted
    int32_t gate_new = 0;        // gate_forget: new requests since the last fresh start
    bool          gate_fresh_on = false; // gate_forget: the drafts of the new requests are counted apart
    accept_counts gate_fresh_counts;     // gate_forget: those drafts
    bool          gate_open_fresh = false; // gate_fresh_open: the next plan opens the gate
    int  gate_events = 0, gate_off_events = 0; // its log lines
    calibration calib;
    std::map<int32_t, curve> step_cost;  // by slot bucket and context bucket
    std::map<int32_t, curve> draft_cost; // by slot bucket
    step_plan last;
    struct {
        uint64_t plans = 0, slots = 0, tokens = 0, margin_off = 0, fallbacks = 0, probes = 0, idle = 0, pending = 0;
        uint64_t wp_len[9] = {};   // window price: rounds by draft length (the last entry: 8 or more)
        uint64_t gate_long = 0;    // acceptance gate: rounds planned at the long length
    } stats;

    static int32_t key(int32_t sb, int32_t cb) {
        return sb * 16 + cb;
    }

    static int32_t max_cap(const std::vector<slot_in> & in) {
        int32_t m = 0;
        for (const auto & s : in) {
            m = std::max(m, s.cap);
        }
        return m;
    }

    static std::vector<double> cumulative(const std::vector<double> & c) {
        std::vector<double> out(c.size());
        double acc = 1.0;
        for (size_t i = 0; i < c.size(); ++i) {
            acc   *= c[i];
            out[i] = acc;
        }
        return out;
    }

    // Expected accepted tokens of all the streams of `in` for drafts of `len` tokens (capped per stream).
    double expected_accepted(const std::vector<slot_in> & in, int32_t len) const {
        if (len <= 0) {
            return 0.0;
        }
        const std::vector<double> g = global_conditional(len);
        double e = 0.0;
        for (const auto & s : in) {
            const int32_t n = std::min(len, s.cap);
            if (n <= 0 || s.id < 0 || s.id >= (int32_t) slots.size()) {
                continue;
            }
            const std::vector<double> c = cumulative(conditional(slots[s.id].counts, n, &g, par.prior, par.prior_weight));
            for (const double x : c) {
                e += x;
            }
        }
        return e;
    }

    std::vector<double> global_conditional(int32_t n) const {
        return conditional(global, n, nullptr, par.prior, par.prior_weight);
    }

    bool new_task(const slot_in & s) const {
        return s.id >= (int32_t) slots.size() || slots[s.id].task != s.task;
    }

    slot_state & slot(int32_t id, int64_t task) {
        if (id >= (int32_t) slots.size()) {
            slots.resize(id + 1);
        }
        slot_state & st = slots[id];
        if (st.task != task) {
            st         = slot_state();
            st.task    = task;
            st.backoff = par.probe_min;
        }
        return st;
    }
};

} // namespace draft_policy
