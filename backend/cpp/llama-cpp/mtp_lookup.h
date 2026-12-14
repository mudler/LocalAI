// SPDX-License-Identifier: MIT
#pragma once

#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <vector>

namespace mtp_lookup {

inline bool enabled(const char * value) {
    return !value || std::strcmp(value, "0") != 0;
}

using tokens = std::vector<int32_t>;

// Require a sustained copy from the original prompt before replacing a
// neural draft. Generated text cannot reinforce its own guesses. All matching
// source spans with a complete continuation must agree on every proposed ID.
inline bool match(const tokens & history, int prompt, int32_t last, int count, tokens & out) {
    constexpr int key = 64;
    const int n = (int) history.size();
    const int from = n - key + 1;
    if (count < 1 || prompt < key + count || from < prompt) {
        return false;
    }
    int first = -1;
    for (int i = prompt - key - count; i >= std::max(0, n - 8192); --i) {
        if (history[i + key - 1] != last ||
                !std::equal(history.begin() + from, history.end(), history.begin() + i)) {
            continue;
        }
        const int next = i + key;
        if (first < 0) {
            first = next;
        } else if (!std::equal(history.begin() + next, history.begin() + next + count, history.begin() + first)) {
            return false;
        }
    }
    if (first < 0) {
        return false;
    }
    out.assign(history.begin() + first, history.begin() + first + count);
    return true;
}

// Measure the full draft and verification step, including rounds where MTP
// stops at its confidence threshold. No history carries across requests.
class policy {
public:
    const tokens * begin(int64_t task, int64_t now, const tokens & history, int prompt, int32_t last, int cap) {
        if (task != request) {
            *this = policy{};
            request = task;
        }
        start = now;
        accepted = 0;
        verified = false;
        proposal.clear();
        // Keep the MTP reference current, even on entirely repetitive text.
        if (samples < 2 || consecutive >= 16) {
            consecutive = 0;
            return nullptr;
        }
        if (pause > 0) {
            --pause;
            return nullptr;
        }
        if (cap < 1 || !match(history, prompt, last, std::min(cap, window), proposal)) {
            return nullptr;
        }
        ++consecutive;
        return &proposal;
    }

    // Count the first verification, before any checkpoint replay. The target
    // correction is not a successful proposal, even on the last row.
    void verify(int n, int kept) {
        if (start < 0 || verified) {
            return;
        }
        if (!proposal.empty() && n != (int) proposal.size()) {
            start = -1;
            return;
        }
        verified = true;
        accepted = kept;
    }

    void finish(int64_t now, bool clean) {
        if (start < 0) {
            return;
        }
        const int64_t us = now - start;
        start = -1;
        if (!clean || us <= 0) {
            return;
        }
        if (proposal.empty()) {
            const double rate = (1.0 + accepted) / us;
            reference = samples == 0 ? rate : (3 * reference + rate) / 4;
            ++samples;
            return;
        }
        if (!verified) {
            return;
        }
        window = accepted == (int) proposal.size() ? std::min(6, 2 * accepted) : 3;
        // Count actual emitted tokens, including the target token. Compare
        // against MTP for the same elapsed time. Require a three percent gain.
        emitted += 1 + accepted;
        expected += us * reference;
        if (++rounds >= 3 || accepted == 0) {
            if (emitted < 1.03 * expected || accepted == 0) {
                pause = delay;
                delay = std::min(64, 2 * delay);
                window = 3;
            } else {
                delay = 8;
            }
            rounds = emitted = 0;
            expected = 0;
        }
    }

private:
    int64_t request = -1;
    int64_t start = -1;
    tokens  proposal;
    bool    verified = false;
    int     accepted = 0;
    int     window = 3;
    int     samples = 0;
    double  reference = 0;
    int     consecutive = 0;
    int     rounds = 0;
    int     emitted = 0;
    double  expected = 0;
    int     pause = 0;
    int     delay = 8;
};

} // namespace mtp_lookup
