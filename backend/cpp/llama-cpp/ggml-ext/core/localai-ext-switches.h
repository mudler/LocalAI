// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: how a switch is read. Plain getenv, the same on every platform.
// The backend sets the variable from the model option before the model loads (patch_switches.h);
// each part reads it once per process.

#pragma once

#include <cstdlib>

namespace localai_ext {

// the value of a switch variable: -1 unset (Automatic), 0 off, 1 on
static inline int switch_mode(const char * name) {
    const char * v = std::getenv(name);
    if (v == nullptr || *v == '\0') {
        return -1;
    }
    return std::atoi(v) != 0 ? 1 : 0;
}

// Development selector LLAMA_LOCALAI_EXT_IMPL, a comma separated list of "<op>:old" or "<op>:new", for example
// "hc.pre:new". "new" runs the extension op where an older patch of the series also exists; "old" keeps the upstream
// graph, which the older patches then fuse. Returns -1 when the op is not listed, 0 for old, 1 for new.
static inline int impl_of(const char * op) {
    const char * s = std::getenv("LLAMA_LOCALAI_EXT_IMPL");
    if (s == nullptr) {
        return -1;
    }
    int n = 0;
    while (op[n] != '\0') {
        n++;
    }
    while (*s != '\0') {
        int i = 0;
        while (i < n && s[i] == op[i]) {
            i++;
        }
        if (i == n && s[n] == ':') {
            const char * v = s + n + 1;
            if (v[0] == 'n' && v[1] == 'e' && v[2] == 'w') {
                return 1;
            }
            if (v[0] == 'o' && v[1] == 'l' && v[2] == 'd') {
                return 0;
            }
        }
        while (*s != '\0' && *s != ',') {
            s++;
        }
        if (*s == ',') {
            s++;
        }
    }
    return -1;
}


// The switch of localai.hc.pre: LLAMA_LOCALAI_EXT_HC_PRE, 0 off, 1 on for every device, unset Automatic (the model
// option localai_ext_hc_pre writes it). Returns -1 for unset, 0 or 1. Read once.
static inline int hc_pre_mode() {
    static const int mode = switch_mode("LLAMA_LOCALAI_EXT_HC_PRE");
    return mode;
}
// The switch of the tensor-core gate product of localai.hc.pre: LLAMA_LOCALAI_EXT_HC_GATE_MMA, 0 the dp4a kernel, 1 the
// MMA kernel on every NVIDIA GPU that has int8 tensor cores, unset Automatic, on for Jetson Thor (the model option localai_ext_hc_gate_mma
// writes it). Returns -1 for unset, 0 or 1. Read once.
static inline int hc_gate_mma_mode() {
    static const int mode = switch_mode("LLAMA_LOCALAI_EXT_HC_GATE_MMA");
    return mode;
}
// The switch of localai.hc.post, the stream update of a hyper-connection layer as one node with F32 rows (the bits of
// the upstream op): LLAMA_LOCALAI_EXT_HC_POST, 0 the upstream nodes, 1 on for every NVIDIA GPU, unset Automatic, on for
// Jetson Thor (the model option localai_ext_hc_post writes it). Returns -1 for unset, 0 or 1. Read once.
static inline int hc_post_mode() {
    static const int mode = switch_mode("LLAMA_LOCALAI_EXT_HC_POST");
    return mode;
}
// The switch of the 16-bit rows (the residual streams between the extension ops of a prompt batch):
// LLAMA_LOCALAI_EXT_ROWS16, 0 off (F32 rows, the bits of the upstream graph), unset or 1 on for the devices where the
// change of the output is measured (Jetson Thor; see PATCHES.md for the numbers that allow the default), 2 on for every
// NVIDIA GPU (for a measurement on another GPU; no model option writes 2). The model option localai_ext_rows16 writes
// 0 or 1. For qwen4exp the rows are written by localai.hc.post, so the switch does nothing there when
// LLAMA_LOCALAI_EXT_HC_POST is 0. Returns 0, 1 or 2. Read once.
static inline int rows16_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_ROWS16");
        if (v == nullptr || *v == '\0') {
            return 1;
        }
        const int n = std::atoi(v);
        return n <= 0 ? 0 : (n >= 2 ? 2 : 1);
    }();
    return mode;
}
// Development selector LLAMA_LOCALAI_EXT_ROWS16_F32=1, read only when the switch above is on: the same nodes with F32
// rows. It separates what the nodes gain from what the 16-bit rows gain in a measurement. Read once.
static inline bool rows16_keep_f32() {
    static const bool on = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_ROWS16_F32");
        return v != nullptr && std::atoi(v) != 0;
    }();
    return on;
}
// LLAMA_LOCALAI_EXT_TRACE=1: one log line per run of an extension op and per refused layer. For tests and debugging. Read once.
static inline bool trace() {
    static const bool on = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_TRACE");
        return v != nullptr && std::atoi(v) != 0;
    }();
    return on;
}
} // namespace localai_ext
