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
// The switch of the pipelined gate kernel of localai.hc.pre (cuda/localai-ext-hc-gate-tile.cu): LLAMA_LOCALAI_EXT_HC_GATE_TILE, unset Automatic, on for Jetson Thor and GB10 (option localai_ext_hc_gate_tile).
static inline int hc_gate_tile_mode() { static const int mode = switch_mode("LLAMA_LOCALAI_EXT_HC_GATE_TILE"); return mode; }
// The switch of localai.hc.post, the stream update of a hyper-connection layer as one node with F32 rows (the bits of
// the upstream op): LLAMA_LOCALAI_EXT_HC_POST, 0 the upstream nodes, 1 on for every NVIDIA GPU, unset Automatic, on for
// Jetson Thor (the model option localai_ext_hc_post writes it). Returns -1 for unset, 0 or 1. Read once.
static inline int hc_post_mode() {
    static const int mode = switch_mode("LLAMA_LOCALAI_EXT_HC_POST");
    return mode;
}
// The switch of the 16-bit rows (the residual streams between the extension ops of a prompt batch):
// LLAMA_LOCALAI_EXT_ROWS16, 0 off (F32 rows, the bits of the upstream graph), unset or 1 on for the devices where the
// change of the output is measured (the rule auto_ext_rows16 of device_rules.h: Jetson Thor and GB10; see PATCHES.md
// for the numbers that allow the default), 2 on for every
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
// The switch of localai.moe.fp4: LLAMA_LOCALAI_EXT_MOE_FP4 (the model option localai_ext_moe_fp4 writes 0 or 1). The node
// changes the output, so it is off when the variable is unset. 1 turns it on where it was measured (DGX Spark, GB10)
// and where its copy of the expert weights needs at most half of the free memory. 2, for measurement only, turns it on
// for every GPU that has the FP4 tensor-core instruction (sm_120a, sm_121a) and where the copy fits. Returns 0, 1 or 2.
// Read once.
static inline int moe_fp4_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_FP4");
        const int x = v != nullptr ? std::atoi(v) : 0;
        return x >= 2 ? 2 : x == 1 ? 1 : 0;
    }();
    return mode;
}
// The switch of localai.moe.fp4 for MXFP4 expert weights with no gate (NemoChonk Nano): LLAMA_LOCALAI_EXT_MOE_MXFP4 (the
// model option localai_ext_moe_mxfp4 writes 0 or 1). It changes the output (measured at the accepted level) and keeps a
// copy of the expert weights about as large as the expert weights. It acts only on GPUs that have the FP4 tensor-core
// instruction (sm_120a, sm_121a). The memory rule: the copy of every MXFP4 layer is taken when, after the load, the free
// memory of the device holds the copy of all the layers and EXT_MOE_MXFP4_MARGIN; otherwise no layer takes it, a log
// line says why and the report row says off with the detail "memory". Unset (-1), Automatic: the memory rule on the
// devices of localai_dev::auto_ext_moe_mxfp4 (device_rules.h). 1: the memory rule on every GPU with the instruction.
// 2, for measurement only: layer by layer, each copy while 8 GiB stay free. Returns -1, 0, 1 or 2. Read once.
static inline int moe_mxfp4_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_MXFP4");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        const int x = std::atoi(v);
        return x >= 2 ? 2 : x != 0 ? 1 : 0;
    }();
    return mode;
}
// Measurement knob of the MXFP4 form, not a model option: LLAMA_LOCALAI_EXT_MOE_MXFP4_DOWN=n picks the tile of its down
// kernel (the NVFP4 form keeps its own tiles). All tiles give the same bits: each term is rounded to the quantum of its
// token before the add. 0: the rows tile of the NVFP4 form (256 values of a step, 64 rows, the tasks go over the jobs
// first). 1: the jobs tile of the NVFP4 form (128 values, 64 rows, the row tiles of a job first, two blocks per SM).
// 2: 256 values, 64 rows, the row tiles of a job first. 3: 128 values, 128 rows, the row tiles of a job first, 16 warps,
// 3 stages. 4: as 3 with 8 warps. Unset: LOCALAI_EXT_MOE_MXFP4_DOWN_DEFAULT, tile 2: on GB10 with NemoChonk Nano at 2048
// tokens the down product took 6.50 (0), 4.19 (1), 3.87 (2), 4.04 (3) and 4.11 ms (4) per layer. Read once.
#ifndef LOCALAI_EXT_MOE_MXFP4_DOWN_DEFAULT
#define LOCALAI_EXT_MOE_MXFP4_DOWN_DEFAULT 2
#endif
static inline int moe_mxfp4_down() {
    static const int n = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_MXFP4_DOWN");
        const int x = v != nullptr ? std::atoi(v) : LOCALAI_EXT_MOE_MXFP4_DOWN_DEFAULT;
        return x >= 0 && x <= 4 ? x : LOCALAI_EXT_MOE_MXFP4_DOWN_DEFAULT;
    }();
    return n;
}
// Measurement knob of the MXFP4 form, not a model option: LLAMA_LOCALAI_EXT_MOE_MXFP4_UP=n picks the tile of its up
// product (the up tiles in localai-ext-moe-fp4.cu, 0 to 9; 0 128 assignments x 128 rows, K step 128, 3 stages). Every tile
// gives the same bits: only the time changes. Unset (-1 here): tile 1 (K step 256, 2 stages) up to 8,192 tokens a call and
// tile 9 (64 assignments, K step 256, 2 stages) above. On GB10 with the expert shape of NemoChonk Nano and routes over all
// 512 experts, the up product took 8.13 / 15.8 / 33.3 ms at 4,096 / 8,192 / 16,384 tokens with tile 0, 18% / 22% / 18%
// less with tile 1 and 12% / 11% / 33% less with tile 9. Read once.
static inline int moe_mxfp4_up() {
    static const int n = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_MXFP4_UP");
        const int x = v != nullptr && *v ? std::atoi(v) : -1;
        return x >= 0 && x <= 9 ? x : -1;
    }();
    return n;
}
static inline int moe_mxfp4_up_tile(int n_tokens) {
    const int n = moe_mxfp4_up();
    return n >= 0 ? n : n_tokens > 8192 ? 9 : 1;
}
// Development selector of the NVFP4 form of localai.moe.fp4, not a model option: LLAMA_LOCALAI_EXT_MOE_FP4_GATE_TILE=n picks
// the tile of its gate+up product (the gate tiles in localai-ext-moe-fp4.cu, 0 to 6; 0 128 assignments x 128 rows a branch,
// K step 128, 3 stages; 2 64 assignments x 128 rows, K step 256, 2 stages). Every tile gives the same bits: only the time
// changes. Unset (-1 here): tile 2. Read once.
static inline int moe_fp4_gate() {
    static const int n = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_FP4_GATE_TILE");
        const int x = v != nullptr && *v ? std::atoi(v) : -1;
        return x >= 0 && x <= 6 ? x : -1;
    }();
    return n;
}
static inline int moe_fp4_gate_tile(int n_tokens) {
    (void) n_tokens;
    const int n = moe_fp4_gate();
    return n >= 0 ? n : 2;
}
// Measurement knob of localai.moe.fp4: LLAMA_LOCALAI_EXT_MOE_FP4_MIN_T, the smallest batch in tokens that the model
// builder gives to the node. Unset: LOCALAI_EXT_MOE_FP4_MIN_TOKENS. Not a model option. Read once.
#define LOCALAI_EXT_MOE_FP4_MIN_TOKENS 256
static inline int moe_fp4_min_tokens() {
    static const int n = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_FP4_MIN_T");
        const int x = v != nullptr ? std::atoi(v) : 0;
        return x > 0 ? x : LOCALAI_EXT_MOE_FP4_MIN_TOKENS;
    }();
    return n;
}
// Two more measurement knobs of localai.moe.fp4, read once, not model options:
//   LLAMA_LOCALAI_EXT_MOE_FP4_ROWS=0       the down kernel keeps its first tile (128 values of a step, the tasks go
//                                          over the weight rows of a job first). Unset: when the feed-forward size
//                                          is a multiple of 512 it takes the second tile (256 values of a step, the
//                                          tasks go over the jobs first), which gives the same bits and is faster
//   LLAMA_LOCALAI_EXT_MOE_FP4_STEP_BITS=n  the terms of the down product are rounded to the bound of the token times
//                                          2^-n, n from 8 to 22 (unset: 22). A smaller n is a coarser sum: it shows how
//                                          much a change in the last digits of one operation moves the output of a model.
static inline int moe_fp4_rows() {
    static const int n = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_FP4_ROWS");
        return v != nullptr ? std::atoi(v) : 1;
    }();
    return n;
}
//   LLAMA_LOCALAI_EXT_MOE_FP4_FUSE=0       the gate kernel writes the hidden columns as FP32 and a pass of its own
//                                          quantises them with the scale of the stock path (largest value of the
//                                          column / (6*448)). Unset: the gate kernel quantises them itself, with a power
//                                          of two as the scale of the column.
static inline int moe_fp4_fuse() {
    static const int n = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_FP4_FUSE");
        return v != nullptr ? std::atoi(v) : 1;
    }();
    return n;
}
static inline int moe_fp4_step_bits() {
    static const int n = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_FP4_STEP_BITS");
        const int x = v != nullptr ? std::atoi(v) : 22;
        return x < 8 ? 8 : x > 22 ? 22 : x;
    }();
    return n;
}
// LLAMA_LOCALAI_EXT_TRACE: 0 or unset no trace, 1 one line per run, 2 also waits for the GPU between the steps of
// localai.moe.fp4 and prints their times (measurements only: the waits cost time). Read once.
static inline int trace_level() {
    static const int level = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_TRACE");
        return v != nullptr ? std::atoi(v) : 0;
    }();
    return level;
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
