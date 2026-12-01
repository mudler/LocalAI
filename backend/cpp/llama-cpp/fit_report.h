// SPDX-License-Identifier: MIT

#pragma once

// How the llama.cpp backend reads n_gpu_layers from a load request, so that
// llama.cpp's memory fit (--fit, common/fit.cpp) can place layers and MoE
// experts when the model config leaves gpu_layers unset.

#include <cstdint>

namespace llama_grpc {

// LocalAI sends this n_gpu_layers when the model config does not set
// gpu_layers (core/config/defaults.go, DefaultNGPULayers). Keep both in sync.
constexpr int32_t kUnsetGPULayers = 99999999;

// gpu_layers_from_request maps the n_gpu_layers of a load request to
// common_params::n_gpu_layers. "Not set" becomes -1, llama.cpp's auto value:
// the memory fit only places layers and MoE experts when n_gpu_layers is -1,
// and gives up on any other value ("n_gpu_layers already set by user").
// An explicit value, 999 included, is kept.
inline int32_t gpu_layers_from_request(int32_t requested) {
    return requested == kUnsetGPULayers ? -1 : requested;
}

} // namespace llama_grpc
