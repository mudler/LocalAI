// SPDX-License-Identifier: MIT

#pragma once

// Self-off rule for n-gram drafting (patches/0093-spec-ngram-auto.patch).
//
// An n-gram drafter costs nothing to run and nothing to ask: it copies the
// tokens that followed the last occurrence of the current text. What costs is
// the verify batch, which carries the draft next to the sampled token, and a
// rejected draft. The verify batch holds every decoding stream back, not only
// the ones that drafted. How much depends on the model and the engine, not on the
// text: a dense model on GB10 reads its weights once whatever the batch, a
// recurrent model replays the accepted tokens after a rejection, and the MoE
// expert cache of the streaming engine serves batches of up to 32 tokens only.
//
// So the rule measures instead of assuming. It keeps the wall time of decode
// steps by the number of decoding streams and by the number of draft tokens in
// the batch, and from them the extra cost of a verify, rho, in units of a plain
// step. A step that carries n streams and a draft of d slots, and costs 1 + rho
// plain steps, makes (sum of accepted) - n * rho more tokens than n plain steps
// would; a drafting slot is charged its share, n * rho / d. Per slot a score
// sums the gains of its verifies (accepted - charge) with decay; when it falls below a threshold the slot
// stops drafting (plain decoding), waits 8 steps (then 16, 32, 64 after each
// failed probe) and asks again with a short draft. A probe that is accepted
// brings the slot back at once, so a text that starts to repeat is picked up
// within a few steps. A slot starts with short drafts (8 tokens) and a draft
// that was accepted by half or more lets the next one be four times longer, so
// a cost that nobody measured yet (a long verify on an engine that serves only
// short batches fast) is paid with a short draft first. A draft that was never made (the drafter found no
// match) costs nothing and is not a probe result: the slot asks again at the
// next step.
//
// The cost model cannot see everything a verify costs (state checkpoints and
// replays of recurrent models, an engine that is slow above some batch size,
// the other streams that wait). So the whole mode is also tested by what it
// delivers: blocks of steps with drafting allowed and with drafting forbidden
// run one after the other, and the tokens each block made per second decide
// which mode the next, longer stretch runs in (with two streams or more; one
// stream is left to the cost model and the slot rule). Drafting stays on unless the
// plain blocks were faster by a margin. Each time the verdict repeats the
// stretch gets longer, so a model that loses by drafting pays for the test
// rarely.
//
// All the arithmetic lives here, free of llama.cpp types, so it can be tested
// on its own (ngram_gate_test.cpp). prepare.sh copies this file into
// llama.cpp/tools/server/. Standard library only.

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <map>
#include <utility>
#include <vector>

namespace ngram_gate {

// LLAMA_LOCALAI_NGRAM_AUTO, read once (by the server): unset or 1 on; 0 off (upstream
// behaviour); "yield" or "gate" turn on one half only (for measurements).
struct mode {
    bool on     = true;
    bool direct = true; // run a CPU-only drafter without handing the step to the queue worker
    bool gate   = true; // the self-off rule
};

// The server passes getenv("LLAMA_LOCALAI_NGRAM_AUTO") once, before the model loads.
inline mode mode_of(const char * e) {
    mode m;
    if (e) {
        if (!std::strcmp(e, "0") || !std::strcmp(e, "false") || !std::strcmp(e, "off")) {
            m = { false, false, false };
        } else if (!std::strcmp(e, "yield")) {
            m = { true, true, false };
        } else if (!std::strcmp(e, "gate")) {
            m = { true, false, true };
        }
    }
    return m;
}

inline mode & mode_ref() {
    static mode m;
    return m;
}

inline void init_mode(const char * e) {
    mode_ref() = mode_of(e);
}

inline const mode & current_mode() {
    return mode_ref();
}

struct params {
    int32_t probe_len     = 4;     // tokens of a probe
    int32_t wait_min      = 8;     // plain steps after the first fall back
    int32_t wait_max      = 64;    // ... after repeated failed probes
    double  decay         = 0.7;   // score decay per verify
    double  off_below     = -1.0;  // the slot stops drafting when its score is below this
    double  rollback_cost = 1.0;   // tokens a slot loses when a partly accepted draft is undone by a checkpoint restore (it gets its tokens one step later)
    double  prior_per_tok = 0.01;  // rho per draft token before it was measured
    int32_t min_samples   = 3;     // timed plain steps before a draft step is compared with them
    int32_t start_len     = 8;     // the first draft of a slot, and the first after a probe came back
    int32_t grow          = 4;     // a draft accepted by half or more allows one this many times longer
    double  alpha         = 0.2;   // weight of a new step in a class time
    int32_t test_steps    = 12;    // steps of each test block
    int32_t stretch_min   = 128;   // steps run in the winning mode after a test
    int32_t stretch_max   = 2048;
    double  clear_win     = 1.15;  // drafting that makes this many times the tokens per second of the plain steps timed before needs no plain block
    double  off_margin    = 1.03;  // drafting is turned off when plain steps made this many times more tokens per second
};

// Class of the number of tokens in a batch: 1, 2, 3-4, 5-8, 9-16, 17-32,
// 33-64, 65-128, more. The classes follow the sizes at which engines change
// path (the MoE expert cache serves batches of up to 32 tokens), so a class
// holds batches of one cost.
inline int32_t batch_class(int32_t n) {
    int32_t c = 1;
    for (int32_t k = 1; k < n && c < 12; k *= 2) {
        c++;
    }
    return c;
}

// Cell of a step with n_streams decoding streams and n_extra draft tokens: 0
// for a plain step.
inline int32_t extra_class(int32_t n_streams, int32_t n_extra) {
    return n_extra <= 0 ? 0 : batch_class(n_streams + n_extra);
}

inline int32_t stream_bucket(int32_t n) {
    return std::clamp(n, 0, 16);
}

class gate {
public:
    explicit gate(params p = params()) : par(p) {
        for (auto & a : ab) {
            a.stretch_len = par.stretch_min;
        }
    }

    // One decode-only step: n_streams decoding slots, n_extra draft tokens in
    // the batch, wall time us (decode and verify).
    void observe_step(int32_t n_streams, int32_t n_extra, int64_t us) {
        if (us <= 0 || n_streams <= 0) {
            return;
        }
        cell & c = cells[stream_bucket(n_streams) * 16 + extra_class(n_streams, n_extra)];
        c.t = c.n == 0 ? (double) us : c.t + par.alpha * ((double) us - c.t);
        c.n++;
    }

    // Extra cost, in plain steps, of a step with n_extra draft tokens at n_streams.
    double rho(int32_t n_streams, int32_t n_extra) const {
        if (n_extra <= 0) {
            return 0.0;
        }
        const int32_t b = stream_bucket(n_streams) * 16;
        const auto    p = cells.find(b);
        if (p == cells.end() || p->second.n < par.min_samples || p->second.t <= 0.0) {
            return par.prior_per_tok * (double) n_extra;
        }
        const int32_t c = extra_class(n_streams, n_extra);
        const auto    d = cells.find(b + c);
        if (d != cells.end()) {
            return std::max(0.0, d->second.t / p->second.t - 1.0);
        }
        // a class nobody has timed: at least the cost of the largest smaller class that was timed, and the prior
        double lower = 0.0;
        for (int32_t k = c - 1; k >= 1; --k) {
            const auto e = cells.find(b + k);
            if (e != cells.end()) {
                lower = std::max(0.0, e->second.t / p->second.t - 1.0);
                break;
            }
        }
        return std::max(lower, par.prior_per_tok * (double) n_extra);
    }

    // The step about to run: its streams, draft tokens and drafting slots.
    void begin_step(int32_t n_streams, int32_t n_extra, int32_t n_drafting) {
        step_streams  = n_streams;
        step_extra    = n_extra;
        step_drafting = std::max(n_drafting, 1);
    }

    // May any slot draft now? False in the plain blocks of the test and while
    // the test has found that drafting loses. Each number of decoding streams
    // has its own test, kept for the life of the server.
    bool allow() const {
        if (plan_streams < 2) {
            return true; // one stream: the cost model and the slot rule decide, a block of plain steps would hide a text that starts to repeat
        }
        const ab_state & a = ab[stream_bucket(plan_streams)];
        switch (a.phase) {
            case phase_on_test:  return true;
            case phase_off_test: return false;
            default:             return a.stretch_on;
        }
    }

    // A verdict of a test, for the log.
    struct verdict {
        int32_t streams;
        double  rate_on;  // tokens per second with drafting allowed
        double  rate_off; // ... and without
        bool    keep;     // drafting stays on
        int32_t stretch;  // steps to the next test
    };

    std::vector<verdict> take_verdicts() {
        std::vector<verdict> v;
        v.swap(verdicts);
        return v;
    }

    // One decode-only step that took `us` and made `tokens` tokens in all streams.
    void observe_iteration(int32_t n_streams, int64_t tokens, int64_t us) {
        if (us <= 0 || tokens < 0 || n_streams < 2) {
            return;
        }
        ab_state & a = ab[stream_bucket(n_streams)];
        a.count++;
        if (a.phase == phase_on_test) {
            a.tok_on += (double) tokens;
            a.us_on  += (double) us;
            if (a.count >= par.test_steps) {
                a.count = 0;
                // plain steps were timed before: when drafting is clearly faster than they were, no plain block is needed
                const auto plain = cells.find(stream_bucket(n_streams) * 16);
                const double rate_on = a.us_on > 0.0 ? 1e6 * a.tok_on / a.us_on : 0.0;
                if (plain != cells.end() && plain->second.n >= par.min_samples && plain->second.t > 0.0 &&
                    rate_on >= par.clear_win * 1e6 * (double) n_streams / plain->second.t) {
                    a.stretch_len = a.stretch_on ? std::min(a.stretch_len * 2, par.stretch_max) : par.stretch_min;
                    a.stretch_on  = true;
                    a.phase       = phase_stretch;
                    if (verdicts.size() < 64) {
                        verdicts.push_back({ stream_bucket(n_streams), rate_on, 1e6 * (double) n_streams / plain->second.t, true, a.stretch_len });
                    }
                } else {
                    a.phase = phase_off_test;
                }
            }
        } else if (a.phase == phase_off_test) {
            a.tok_off += (double) tokens;
            a.us_off  += (double) us;
            if (a.count >= par.test_steps) {
                const double rate_on  = a.us_on  > 0.0 ? 1e6 * a.tok_on  / a.us_on  : 0.0;
                const double rate_off = a.us_off > 0.0 ? 1e6 * a.tok_off / a.us_off : 0.0;
                const bool   on       = rate_on * par.off_margin >= rate_off;
                a.stretch_len = on == a.stretch_on ? std::min(a.stretch_len * 2, par.stretch_max) : par.stretch_min;
                a.stretch_on  = on;
                a.phase       = phase_stretch;
                a.count       = 0;
                if (!on) {
                    tests_lost++;
                }
                if (verdicts.size() < 64) {
                    verdicts.push_back({ stream_bucket(n_streams), rate_on, rate_off, on, a.stretch_len });
                }
            }
        } else if (a.count >= a.stretch_len) {
            a.phase   = phase_on_test;
            a.count   = 0;
            a.tok_on  = a.us_on = a.tok_off = a.us_off = 0.0;
        }
    }

    bool     ckpt_seen  = false; // a draft was undone by a checkpoint restore: drafts that are not accepted whole cost a step
    uint64_t tests_lost = 0; // tests that turned drafting off

    // The slots (id, task) that decode in the step about to be planned.
    void begin_plan(const std::vector<std::pair<int32_t, int64_t>> & generating) {
        plan_seq++;
        plan_streams = std::max<int32_t>((int32_t) generating.size(), 1);
        plan_active  = 0;
        for (const auto & g : generating) {
            plan_active += slot(g.first, g.second).off ? 0 : 1;
        }
        plan_active = std::max(plan_active, 1);
    }

    // The longest draft slot `id` of task `task` may make now: 0 while it waits
    // (or when no length pays), probe_len for a probe, else the longest of its
    // limit, halved down to 1, whose verify (with the same length in every slot
    // that is on) is expected to gain more than it holds the streams back.
    // Probes take turns, so that one slot probes at a time.
    int32_t cap(int32_t id, int64_t task, int32_t n_max) {
        if (!allow()) {
            return 0;
        }
        slot_state & s = slot(id, task);
        if (!s.off) {
            s.limit = std::min(s.limit, std::max(n_max, par.start_len));
            for (int32_t len = std::min(n_max, s.limit); len >= 1; len /= 2) {
                const double charge = rho(plan_streams, len * plan_active) * (double) plan_streams / (double) plan_active;
                // with checkpoints, a draft that is not accepted whole also costs the step of the replay
                const double r    = std::clamp(s.rate, ckpt_seen ? 0.0 : 0.25, 0.99);
                const double miss = ckpt_seen ? (1.0 - std::pow(r, (double) len)) * par.rollback_cost : 0.0;
                if (r * (double) len - charge - miss > 0.0) {
                    return len;
                }
            }
            if (ckpt_seen) { // no length pays at this acceptance: wait and probe like a slot that fell back
                s.off     = true;
                s.wait    = s.backoff;
                s.backoff = std::min(s.backoff * 2, par.wait_max);
                s.score   = 0.0;
                fell_back++;
            }
            return 0;
        }
        if (s.wait > 0) {
            s.wait--;
            return 0;
        }
        if ((uint64_t) (id < 0 ? 0 : id) % (uint64_t) plan_streams != plan_seq % (uint64_t) plan_streams) {
            return 0; // another slot's turn
        }
        s.probing = true;
        return std::min(n_max, par.probe_len);
    }

    // A verified draft of slot `id`: n_draft tokens, n_accepted of them accepted.
    void observe(int32_t id, int64_t task, int32_t n_draft, int32_t n_accepted, bool rolled_back = false) {
        if (n_draft <= 0) {
            return;
        }
        slot_state & s = slot(id, task);
        n_accepted = std::clamp(n_accepted, 0, n_draft);
        s.rate = 0.7 * s.rate + 0.3 * (double) n_accepted / (double) n_draft;
        const double cost = rho(step_streams, step_extra) * (double) step_streams / (double) step_drafting;
        if (rolled_back) {
            ckpt_seen = true; // this model undoes a partly accepted draft with a checkpoint: a miss costs a step
        }
        const double net  = (double) n_accepted - cost - (rolled_back ? par.rollback_cost : 0.0);
        if (s.probing) {
            s.probing = false;
            if (n_accepted * 2 >= n_draft && net > 0.0) {
                s.off     = false;
                s.score   = 0.0;
                s.limit   = par.start_len;
                s.rate    = 0.5;
                s.backoff = par.wait_min;
                recovered++;
            } else {
                s.wait    = s.backoff;
                s.backoff = std::min(s.backoff * 2, par.wait_max);
            }
            return;
        }
        s.score = s.score * par.decay + net;
        if (n_accepted * 2 >= n_draft && n_draft >= s.limit && net > 0.0) {
            s.limit = (int32_t) std::min<int64_t>((int64_t) s.limit * par.grow, 1 << 20);
        } else if (net < 0.0) {
            s.limit = std::max(par.probe_len, s.limit / 2);
        }
        if (net >= 1.0) {
            s.backoff = par.wait_min;
        }
        if (s.score < par.off_below) {
            s.off     = true;
            s.wait    = s.backoff;
            s.backoff = std::min(s.backoff * 2, par.wait_max);
            s.score   = 0.0;
            fell_back++;
        }
    }

    bool is_off(int32_t id) const {
        return id >= 0 && id < (int32_t) slots.size() && slots[id].off;
    }

    uint64_t fell_back = 0;  // times a slot stopped drafting
    uint64_t recovered = 0;  // times a probe brought a slot back

private:
    struct cell {
        double  t = 0.0;
        int32_t n = 0;
    };
    struct slot_state {
        int64_t task    = -1;
        bool    off     = false;
        bool    probing = false;
        int32_t wait    = 0;
        int32_t backoff = 8;
        int32_t limit   = 8;
        double  rate    = 0.5;   // accepted share of the draft tokens, smoothed
        double  score   = 0.0;
    };

    slot_state & slot(int32_t id, int64_t task) {
        if (id >= (int32_t) slots.size()) {
            slots.resize(id + 1);
        }
        slot_state & s = slots[id];
        if (s.task != task) {
            s         = slot_state();
            s.task    = task;
            s.backoff = par.wait_min;
            s.limit   = par.start_len;
        }
        return s;
    }

    params par;
    std::map<int32_t, cell> cells; // stream_bucket * 16 + extra_class
    std::vector<slot_state> slots;
    enum phase_t { phase_on_test, phase_off_test, phase_stretch };
    struct ab_state {
        phase_t phase       = phase_on_test;
        int32_t count       = 0;
        bool    stretch_on  = true;
        int32_t stretch_len = 128;
        double  tok_on = 0.0, us_on = 0.0, tok_off = 0.0, us_off = 0.0;
    };
    ab_state ab[17];
    std::vector<verdict> verdicts;
    uint64_t plan_seq     = 0;
    int32_t plan_streams  = 1;
    int32_t plan_active   = 1;
    int32_t step_streams  = 1;
    int32_t step_extra    = 0;
    int32_t step_drafting = 1;
};

} // namespace ngram_gate
