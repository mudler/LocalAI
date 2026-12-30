// SPDX-License-Identifier: MIT

#pragma once

// Draft vocabulary trim (model option spec_vocab_trim).
//
// An MTP head or a draft head scores the whole vocabulary at every drafted
// token. With a vocabulary of 248K tokens the output matrix is the largest
// weight the drafter reads. The trim makes the drafter score only a shortlist
// of the most likely token ids (patches/0018 holds the reduced head, 0019 the
// switch). The target model still verifies every drafted token over the full
// vocabulary, so the output is exact: only the acceptance can change, and the
// shortlist is a speed choice, not a quality choice.
//
// This header holds the decisions, free of llama.cpp types so it can be tested
// on its own (draft_vocab_policy_test.cpp). prepare.sh copies it into
// llama.cpp/common/. Standard library only.
//
// - parse(): the option is `auto`, `off`, a size (`32768`) or the path of a
//   list of token ids.
// - auto_size(): whether a vocabulary is large enough for a trim to pay, and
//   the shortlist size.
// - shortlist(): the ids the drafter scores, from the token attributes of the
//   vocabulary, when no list is given (see the notes at the function).
// - controller: the guard of `auto`. It measures the speed of the server with
//   the shortlist and with the full head, in alternating windows of steps (or
//   in paired probes with the wide MTP drafts of patch 0311), and keeps the
//   faster one, so a text the shortlist does not cover (another language, say)
//   falls back to the full vocabulary.

#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <string>
#include <vector>

namespace draft_vocab_policy {

enum class mode { unset, off, automatic, size, file };

struct option {
    mode        m    = mode::unset;
    int32_t     size = 0;  // mode::size
    std::string path;      // mode::file
};

// "auto", "off" (also "false", "none", "0"), a number of ids, or a path (any
// other text). Returns false for an empty string or a negative number.
inline bool parse(const std::string & text, option & out) {
    if (text.empty()) {
        return false;
    }
    std::string t;
    for (const char c : text) {
        t += (char) std::tolower((unsigned char) c);
    }
    if (t == "auto" || t == "true" || t == "on") {
        out = { mode::automatic, 0, {} };
        return true;
    }
    if (t == "off" || t == "false" || t == "none" || t == "0") {
        out = { mode::off, 0, {} };
        return true;
    }
    if (t.find_first_not_of("0123456789") == std::string::npos) {
        // a size of one id or less is not a shortlist
        if (t.size() > 9) {
            return false;
        }
        const long v = std::stol(t);
        out = v > 1 ? option{ mode::size, (int32_t) v, {} } : option{ mode::off, 0, {} };
        return true;
    }
    if (t[0] == '-') {
        return false;
    }
    out = { mode::file, 0, text };
    return true;
}

// What the model option means when it is not set: `automatic`. The numbers in
// PATCHES.md ("Rules for 0018 and 0019") show a gain of 10% to 20% at one
// request on both targets, and the guard returns to the full head when the
// shortlist loses.
constexpr mode default_mode = mode::automatic;

// Vocabularies below this size gain too little: the head is a small part of a
// drafter's step.
constexpr int32_t min_vocab = 100000;

// The shortlist size `auto` picks for a vocabulary of n_vocab ids, 0 for no
// trim. About an eighth of the vocabulary, a multiple of 1024, at least 16384.
inline int32_t auto_size(int32_t n_vocab, int32_t share = 8) {
    if (n_vocab < min_vocab) {
        return 0;
    }
    const int32_t n = (n_vocab / std::max(share, 1) / 1024) * 1024;
    return std::max(n, 16384);
}

// The ids of the shortlist when no list is given: the ids that must always be
// scoreable (`keep`: control and user-defined tokens, which hold the chat
// markers and the end of generation), then the lowest ids until `size` are
// chosen. The ids of a byte-level BPE vocabulary are numbered by merge order,
// so the low ids are the common pieces. `keep[i]` says id i is always kept.
inline std::vector<int32_t> shortlist(int32_t n_vocab, int32_t size, const std::vector<bool> & keep) {
    std::vector<bool> take(n_vocab, false);
    int32_t n = 0;
    for (int32_t i = 0; i < n_vocab && i < (int32_t) keep.size(); ++i) {
        if (keep[i]) {
            take[i] = true;
            ++n;
        }
    }
    for (int32_t i = 0; i < n_vocab && n < size; ++i) {
        if (!take[i]) {
            take[i] = true;
            ++n;
        }
    }
    std::vector<int32_t> ids;
    ids.reserve(n);
    for (int32_t i = 0; i < n_vocab; ++i) {
        if (take[i]) {
            ids.push_back(i);
        }
    }
    return ids;
}

// Chooses between the shortlist and the full head from the speed of the
// server with each. The caller reports, after every verify step, the tokens the
// step produced (all slots) and its wall time (draft and decode); the
// controller returns which head the next step uses.
//
// It runs the shortlist in windows of `window` steps. After `period` steps on
// the preferred head it tries the other one for one window, so a change of the
// text is noticed. A head wins when its tokens per second beat the other's by
// `margin`; a tie keeps the shortlist, which reads less memory. Rates are
// smoothed with `alpha`, so one slow window does not decide.
//
// Paired probes (`pair` > 0, the wide MTP drafts of patch 0311). A window of 48
// steps holds 1 to 3 replies when the drafts are long, and the tokens per step
// of two replies can differ by a factor of 5, so the two heads were compared on
// different text. On NVIDIA Thor (Qwen4-35B-A3B NVFP4, one stream) the guard kept the
// full head on most replies, although the shortlist was faster on every kind of
// text (6% to 47%): the drafter took 2.8 ms a drafted token with the full head
// against 1.1 ms with the shortlist. Its first window, in the first reply, also
// fell into the timing windows of the drafting arms (draft_policy.h), which
// include plain decoding. A paired probe changes the head every `pair` steps for
// `segments` segments, in the order shortlist, full, full, shortlist, so both
// heads see the same replies, and decides on the sums of that probe alone. The
// server starts on the shortlist and makes its first probe after `first_period`
// steps. A probe costs 32 steps on the losing head: on Thor one probe in a
// table reply cut that reply by 12%. So a probe that keeps the head doubles the
// wait for the next one, up to `period` * `max_backoff` steps; a probe that
// changes the head sets the wait back to `period`.
//
// A probe is short: 32 steps on each head, about one reply, and the tokens per
// step of a head move by 30% to 50% along one reply. On a GB10 about 4 boots in
// 22 had a first probe in which the shortlist fell on the poorer part of the
// text, the full head "won" by 15% to 25%, and the server then ran 13% to 15%
// slower per round on the full head for the whole of the docs cells (the full
// head costs about 1.5 ms more for each drafted token and gives 3% to 5% more
// tokens per round). Three rules keep such a probe from deciding:
// - cost: the full head wins a probe only if the tokens per step rise by more
//   than the drafter time it adds, measured in the probe (`full_pays()`). A
//   stall that only slowed the shortlist steps cannot make the full head win.
// - vote: the full head replaces the shortlist only when two probes in a row
//   say so, the second `confirm_wait` steps after the first, on other text. The
//   shortlist is kept in between. A probe that keeps the shortlist clears the
//   vote. Going back to the shortlist needs one probe, as before.
// - load: a probe in which the number of decoding slots changes is dropped, as
//   the steps of the two heads then do not carry the same work; after
//   `max_discards` dropped probes in a row the next one is used anyway.
struct controller {
    int32_t window = 48;
    int32_t period = 512;
    double  margin = 1.02;
    double  alpha  = 0.5;
    int32_t pair   = -1;  // steps per segment of a paired probe; 0: windows; -1: paired_from_env() at the first step
    int32_t segments      = 16;
    double  paired_margin = 1.10; // the full head wins a paired probe only by this much
    int32_t first_period  = 128;  // paired: steps before the first probe
    int32_t max_backoff   = 4;    // paired: the longest wait between probes is period * max_backoff
    int32_t confirm_wait  = 64;   // paired: steps between a probe that favours the full head and the probe that must confirm it
    int32_t max_discards  = 2;    // paired: probes dropped in a row for a change of the slot count, then the next one counts

    bool    use_trim = true; // the head the next step uses
    int32_t n_in_win = 0;
    int32_t n_since  = 0;    // steps since the last probe started (paired: since the last probe ended)
    double  tokens   = 0.0;
    double  us       = 0.0;
    double  rate[2]  = { 0.0, 0.0 }; // [0] full head, [1] shortlist: tokens per second, 0 = not measured
    bool    probing  = false; // paired: a probe runs
    int32_t seg      = 0;     // paired: the segment of the probe
    double  p_tokens[2] = { 0.0, 0.0 }; // paired: tokens and time of each head in the probe
    double  p_us[2]     = { 0.0, 0.0 };
    double  p_draft[2]  = { 0.0, 0.0 }; // paired: drafter time of each head in the probe, over the steps that reported it
    int32_t p_steps[2]  = { 0, 0 };     // paired: steps of each head in the probe
    int32_t p_drafted[2] = { 0, 0 };    // paired: steps of each head that reported the drafter time
    int32_t p_slots  = 0;     // paired: decoding slots at the start of the probe (0 = not reported)
    int32_t backoff  = 0;     // paired: the wait is period * backoff steps; 0 before the first probe
    bool    held     = true;  // paired: the head before the probe
    int32_t votes    = 0;     // paired: probes in a row that favoured the full head while the shortlist was held
    int32_t discards = 0;     // paired: probes dropped in a row for a change of the slot count
    bool    retry    = false; // paired: the next probe follows after `confirm_wait` steps
    int32_t probes   = 0;     // paired: probes that ended with a verdict
    int32_t dropped  = 0;     // paired: probes dropped for a change of the slot count

    // Paired: the steps between the end of a probe and the start of the next.
    int32_t wait() const { return retry ? confirm_wait : backoff == 0 ? first_period : period * backoff; }

    bool head() const { return use_trim; }

    double rate_of(bool trim) const { return rate[trim ? 1 : 0]; }

    // The head a step should use once both rates are known.
    bool best() const { return !(rate[0] > rate[1] * (pair > 0 ? paired_margin : margin)); }

    // Paired: does the full head pay in the probe that just ended? It must win by the margin, and its tokens per
    // step must rise by more than the drafter time it adds, as a share of a step with the shortlist. The drafter
    // time is the one the caller reported for each head; when it was not reported, the whole difference of the
    // step times counts as the cost. The step time of the shortlist is taken as the smaller of the measured one
    // and the full head's time less the extra drafter time, so a stall in the shortlist steps does not lower the bar.
    bool full_pays() const {
        if (!(rate[0] > rate[1] * paired_margin)) {
            return false;
        }
        if (p_steps[0] <= 0 || p_steps[1] <= 0 || p_us[0] <= 0.0 || p_us[1] <= 0.0) {
            return true;
        }
        const double y0 = p_tokens[0] / p_steps[0], y1 = p_tokens[1] / p_steps[1]; // tokens per step: full, shortlist
        const double t0 = p_us[0] / p_steps[0],     t1 = p_us[1] / p_steps[1];     // time per step
        const double extra = p_drafted[0] > 0 && p_drafted[1] > 0
                                 ? std::max(0.0, p_draft[0] / p_drafted[0] - p_draft[1] / p_drafted[1])
                                 : std::max(0.0, t0 - t1);
        if (extra <= 0.0) {
            return true; // the full head adds no time: the rate rule above decides
        }
        const double base = t0 - extra > 0.0 ? std::min(t1, t0 - extra) : t1;
        return y0 > y1 * (1.0 + extra / base);
    }

    // Paired probes follow the wide MTP drafts: LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=1 turns them on, 0 off; without
    // it they are on when LLAMA_LOCALAI_MTP_WIDE is 1 (localai_mtp_wide, the Thor default). Read at the first
    // step, after the backend has set its defaults.
    static int32_t paired_from_env() {
        const auto is = [](const char * v, char c) { return v != nullptr && v[0] == c && v[1] == '\0'; };
        const char * v = std::getenv("LLAMA_LOCALAI_SPEC_VOCAB_PAIRED");
        if (is(v, '0') || is(v, '1')) {
            return is(v, '1') ? 4 : 0;
        }
        return is(std::getenv("LLAMA_LOCALAI_MTP_WIDE"), '1') ? 4 : 0;
    }

    // The head of segment k of a paired probe.
    static bool segment_trim(int32_t k) { return k % 4 == 0 || k % 4 == 3; }

    // Returns true when the head changes for the next step. `draft_us` is the part of `step_us` the drafter took
    // (negative: not reported), `n_slots` the slots that decoded in the step (0: not reported).
    bool observe(int32_t n_tokens, double step_us, double draft_us = -1.0, int32_t n_slots = 0) {
        if (pair < 0) {
            pair = paired_from_env();
        }
        if (pair > 0) {
            return observe_paired(n_tokens, step_us, draft_us, n_slots);
        }
        tokens += n_tokens;
        us     += step_us;
        ++n_in_win;
        ++n_since;
        if (n_in_win < window) {
            return false;
        }
        double & r = rate[use_trim ? 1 : 0];
        const double w = us > 0.0 ? tokens / us * 1e6 : 0.0;
        r = r == 0.0 ? w : r + alpha * (w - r);
        tokens   = 0.0;
        us       = 0.0;
        n_in_win = 0;

        const bool before = use_trim;
        if (rate[0] == 0.0 || rate[1] == 0.0) {
            // the other head was never measured: look at it for one window
            use_trim = !use_trim;
            n_since  = 0;
        } else if (use_trim != best()) {
            use_trim = best(); // a probe ended and the other head lost, or the preferred one lost
        } else if (n_since >= period) {
            use_trim = !use_trim; // probe the other head for one window
            n_since  = 0;
        }
        return use_trim != before;
    }

    bool observe_paired(int32_t n_tokens, double step_us, double draft_us = -1.0, int32_t n_slots = 0) {
        const bool before = use_trim;
        if (!probing) {
            if (++n_since < wait()) {
                return false;
            }
            held    = use_trim;
            probing = true;
            seg     = 0;
            n_in_win = 0;
            p_slots = n_slots;
            p_tokens[0] = p_tokens[1] = p_us[0] = p_us[1] = p_draft[0] = p_draft[1] = 0.0;
            p_steps[0] = p_steps[1] = p_drafted[0] = p_drafted[1] = 0;
            use_trim = segment_trim(0);
            return use_trim != before;
        }
        if (n_slots > 0 && p_slots > 0 && n_slots != p_slots && discards < max_discards) {
            // the two heads no longer carry the same work: drop the probe and look again soon
            ++discards;
            ++dropped;
            probing  = false;
            retry    = true;
            n_since  = 0;
            use_trim = held;
            return use_trim != before;
        }
        const int h = use_trim ? 1 : 0;
        p_tokens[h] += n_tokens;
        p_us[h]     += step_us;
        ++p_steps[h];
        if (draft_us >= 0.0) {
            p_draft[h] += draft_us;
            ++p_drafted[h];
        }
        if (++n_in_win < pair) {
            return false;
        }
        n_in_win = 0;
        if (++seg < segments) {
            use_trim = segment_trim(seg);
            return use_trim != before;
        }
        for (int k = 0; k < 2; ++k) {
            rate[k] = p_us[k] > 0.0 ? p_tokens[k] / p_us[k] * 1e6 : 0.0;
        }
        discards = 0;
        ++probes;
        const bool pays = full_pays();
        use_trim = !pays;
        retry    = false;
        if (pays && held) {
            // the full head pays, and the shortlist is held: it must pay in the next probe too
            if (++votes < 2) {
                use_trim = true;
                retry    = true;
            }
        } else {
            votes = 0;
        }
        if (!retry) {
            backoff = use_trim == held ? std::min(std::max(backoff, 1) * 2, max_backoff) : 1;
            votes   = 0;
        }
        probing  = false;
        n_since  = 0;
        return use_trim != before;
    }
};

} // namespace draft_vocab_policy
