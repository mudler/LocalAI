// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The pipelined gate kernel of localai.hc.pre (LLAMA_LOCALAI_EXT_HC_GATE_TILE), used by localai-ext-hc.cu. See
// localai-ext-hc-gate-tile.cu.

#pragma once

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#ifdef LOCALAI_EXT_CUDA

// The switch is localai_ext::hc_gate_tile_mode() (LLAMA_LOCALAI_EXT_HC_GATE_TILE, ../localai-ext/localai-ext-switches.h): 0 the
// kernels of LLAMA_LOCALAI_EXT_HC_GATE_MMA, 1 the pipelined kernel on every NVIDIA GPU that has int8 tensor cores, unset
// Automatic (Jetson Thor and GB10, batches of 256 tokens or more). The kernels give the same bits, so it changes the speed only.

// does the gate of a batch of n_tokens run in the pipelined kernel on this device (rows16: the streams are 16-bit rows)
bool localai_ext_hc_gate_tile_use(int device, int64_t n_tokens, bool rows16);

// the gate and the mix: the arguments of localai_ext_hc_gate_pre_mma (localai-ext-hc.cu); gq is the q8_1 image of the
// low-rank rows, the hc_up weight is Q8_0 with 256 columns, 4 streams
void localai_ext_hc_gate_tile(const float * x, const float * w, const float * scales, const char * wq, int64_t wq_nb1,
        const void * gq, float * dst, int n_embd, int64_t T, float scale, cudaStream_t stream);
void localai_ext_hc_gate_tile(const half * x, const float * w, const float * scales, const char * wq, int64_t wq_nb1,
        const void * gq, float * dst, int n_embd, int64_t T, float scale, cudaStream_t stream);

#endif // LOCALAI_EXT_CUDA

// "on", "off" or "not_used": the state of the switch on this device, for the patch report
const char * localai_ext_cuda_hc_gate_tile_switch_state(int device);
