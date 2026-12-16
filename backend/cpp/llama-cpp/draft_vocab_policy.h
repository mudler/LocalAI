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
//   the shortlist and with the full head, in alternating windows of steps,
//   and keeps the faster one, so a text the shortlist does not cover (another
//   language, say) falls back to the full vocabulary.

#include <algorithm>
#include <cstdint>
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
struct controller {
    int32_t window = 48;
    int32_t period = 512;
    double  margin = 1.02;
    double  alpha  = 0.5;

    bool    use_trim = true; // the head the next step uses
    int32_t n_in_win = 0;
    int32_t n_since  = 0;    // steps since the last probe started
    double  tokens   = 0.0;
    double  us       = 0.0;
    double  rate[2]  = { 0.0, 0.0 }; // [0] full head, [1] shortlist: tokens per second, 0 = not measured

    bool head() const { return use_trim; }

    double rate_of(bool trim) const { return rate[trim ? 1 : 0]; }

    // The head a step should use once both rates are known.
    bool best() const { return !(rate[0] > rate[1] * margin); }

    // Returns true when the head changes for the next step.
    bool observe(int32_t n_tokens, double step_us) {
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
};

} // namespace draft_vocab_policy
