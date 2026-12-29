// SPDX-License-Identifier: MIT

#pragma once

// MTP prompt tail (model option localai_mtp_prompt_tail, patches/0359).
//
// A model with an MTP head drafts with a second context on the same weights.
// While the target reads a prompt, that context decodes the same tokens once
// more (the catch-up) only to leave the K/V and indexer cells of the MTP block
// behind for the later draft steps. With the tail on, the drafter reads only
// the last `window` tokens of a long prompt: the catch-up skips the earlier
// prompt tokens, and the draft context restarts its sequence at the first
// token it reads, as it does after an idle stretch of the drafter.
//
// The target reads every prompt token and checks every drafted token, so the
// output of the model is the same. Only the drafts can change: the MTP block
// attends to the cells it holds, and the cells of the early prompt are gone.
//
// This header holds the decisions, free of llama.cpp types, so it can be tested
// on its own (mtp_prompt_tail_test.cpp). prepare.sh copies it into
// llama.cpp/common/. Standard library only.

#include <cstdint>
#include <cstdlib>
#include <string>

namespace mtp_prompt_tail {

// The window when the variable is unset or "auto".
constexpr int32_t kAutoWindow = 4096;

// A shorter window is raised to this size: the drafter needs some context.
constexpr int32_t kMinWindow = 256;

// The value of LLAMA_LOCALAI_MTP_PROMPT_TAIL: unset, empty or "auto" gives
// `auto_window` (0 keeps every prompt token), "0", "off" or "false" gives 0,
// "1", "on" or "true" gives kAutoWindow, a larger number is the window in
// tokens (at least kMinWindow). Any other text gives 0.
inline int32_t parse_window(const char * value, int32_t auto_window) {
    if (value == nullptr || value[0] == '\0') {
        return auto_window;
    }
    std::string t;
    for (const char * p = value; *p; ++p) {
        t += (char) ((*p >= 'A' && *p <= 'Z') ? *p - 'A' + 'a' : *p);
    }
    if (t == "auto") {
        return auto_window;
    }
    if (t == "off" || t == "false" || t == "0") {
        return 0;
    }
    if (t == "on" || t == "true" || t == "1") {
        return kAutoWindow;
    }
    char * end = nullptr;
    const long n = std::strtol(t.c_str(), &end, 10);
    if (end == t.c_str() || *end != '\0' || n <= 0) {
        return 0;
    }
    if (n > (1L << 30)) {
        return 1 << 30;
    }
    return n < kMinWindow ? kMinWindow : (int32_t) n;
}

// The first position of a prompt that the drafter reads. `n_prompt` is the
// position after the last prompt token, or a negative number when the
// positions are not token counts (a prompt with images): then every token is
// read (0). With no window every token is read.
inline int32_t first_read(int32_t n_prompt, int32_t window) {
    if (window <= 0 || n_prompt <= window) {
        return 0;
    }
    return n_prompt - window;
}

// Whether the catch-up skips the token at `pos` of a sequence whose prompt is
// read from `from` on.
inline bool skip(int32_t pos, int32_t from) {
    return pos >= 0 && pos < from;
}

// Whether the last target row of a batch whose last token of the sequence is
// at `pos_last` must still be kept for the next batch: its first token pairs
// with that row when it is read.
inline bool keep_last_row(int32_t pos_last, int32_t from) {
    return pos_last + 1 >= from;
}

} // namespace mtp_prompt_tail
