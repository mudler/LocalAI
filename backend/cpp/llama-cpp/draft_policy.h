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
// The hooks of patches/0017-spec-adaptive-draft.patch feed it timings and
// acceptance and ask it for the lengths. All the arithmetic lives here, free
// of llama.cpp types, so it can be tested on its own (draft_policy_test.cpp).
// prepare.sh copies this file into llama.cpp/tools/server/. Standard library
// only.

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdint>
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
    double  cost_slope   = 0.01; // relative step time per extra token where nothing is measured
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
    // measured sizes, or extrapolated from below with `slope` of the measured
    // time per extra token (optimistic, so a new size gets tried and
    // measured), or taken from above. -1 when nothing is measured.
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

// One decoding slot at plan time.
struct slot_in {
    int32_t id;    // slot index
    int64_t task;  // task id: a new task resets the slot's estimate
    int32_t cap;   // longest draft allowed in this step (0: the slot does not draft now)
    int64_t n_ctx; // tokens in the slot's context
};

// One fresh draft at trim time.
struct draft_in {
    int32_t       id;    // slot index
    int32_t       n;     // drafted tokens
    const float * p;     // drafter probability of each drafted token, or nullptr
};

class policy {
public:
    explicit policy(params p = params()) : par(p) {}

    // Draft length of each slot for this step, in the order of `in`.
    std::vector<int32_t> plan(const std::vector<slot_in> & in) {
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

    // Wall time of the drafter for the last plan.
    void observe_draft(int64_t us) {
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
        if (!clean || n_tokens <= 0 || n_tokens > par.max_tokens || us <= 0) {
            return;
        }
        step_cost[last.key].add(n_tokens, (double) us, par.cost_alpha);
    }

    // A verified draft of slot `id`: n_draft tokens, the first n_accepted
    // accepted. p holds the drafter's probability of each drafted token, or
    // is nullptr.
    void observe_accept(int32_t id, int32_t n_draft, int32_t n_accepted, const float * p) {
        if (id < 0 || n_draft <= 0) {
            return;
        }
        n_accepted = std::clamp(n_accepted, 0, n_draft);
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
        if (!any_p || !last.valid) {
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
        if (stats.plans < every) {
            return std::string();
        }
        char buf[256];
        std::snprintf(buf, sizeof(buf),
                      "spec_adaptive: %llu steps, %.2f draft tokens per drafting slot, %llu steps without drafting by the margin, %llu fallbacks, %llu probes\n",
                      (unsigned long long) stats.plans, stats.slots ? (double) stats.tokens / (double) stats.slots : 0.0,
                      (unsigned long long) stats.margin_off, (unsigned long long) stats.fallbacks,
                      (unsigned long long) stats.probes);
        stats = {};
        return buf;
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
        bool    valid    = false;
        int32_t key      = 0;
        int32_t n_base   = 0;
        int32_t kmax     = 0;
        double  draft_us = 0.0;
    };

    params par;
    std::vector<slot_state> slots;
    accept_counts global;
    calibration calib;
    std::map<int32_t, curve> step_cost;  // by slot bucket and context bucket
    std::map<int32_t, curve> draft_cost; // by slot bucket
    step_plan last;
    struct {
        uint64_t plans = 0, slots = 0, tokens = 0, margin_off = 0, fallbacks = 0, probes = 0;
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

    std::vector<double> global_conditional(int32_t n) const {
        return conditional(global, n, nullptr, par.prior, par.prior_weight);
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
