// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: what the hook lines in the upstream files use. See README.md.
// The hooks include this file and nothing else of the extension.

#pragma once

#include "localai-ext-ops.h"

struct ggml_tensor;
struct ggml_backend_cuda_context;

// ---- CUDA (cuda/localai-ext-hc.cu), used by ggml-cuda/internal-ops.cu, ggml-cuda.cu and localai-patch-report.cu

// the answer of the scheduler: the device is the one of the CUDA buffer that holds the weights of the node, not the
// current device of the thread (defined in ggml-cuda.cu by a hook, -1 when the tensor is not in a CUDA buffer)
int  localai_ext_cuda_buffer_device(const ggml_tensor * t);
bool localai_ext_cuda_hc_pre_supported(const ggml_tensor * op);
void localai_ext_cuda_hc_pre(ggml_backend_cuda_context & ctx, ggml_tensor * dst);

// the entries of the table of internal ops of the CUDA backend (id, supported, forward)
#define LOCALAI_EXT_CUDA_OP_ENTRIES \
    { LOCALAI_EXT_OP_HC_PRE, localai_ext_cuda_hc_pre_supported, localai_ext_cuda_hc_pre },

// may the model builder emit this op on this device: the structure the kernels take, and the switch
// (Automatic or forced) for the device. Reached through the proc address "ggml_backend_localai_ext_allowed".
bool localai_ext_cuda_allowed(int device, const ggml_tensor * op);

// "on", "off" or "not_used": what the switch of the op does on this device, for the patch report
const char * localai_ext_cuda_switch_state(int device);

// the same for the switch of the tensor-core gate product of localai.hc.pre (LLAMA_LOCALAI_EXT_HC_GATE_MMA)
const char * localai_ext_cuda_gate_mma_switch_state(int device);
