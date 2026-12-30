// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The switch of the persistent blocks of the MUL_MAT_ID matmul of a short step (core/localai-ext-moe-tiles.h). The
// kernel is cuda/localai-ext-moe-tiles.cuh, which a hook line includes into mmq.cu; it asks this file whether the
// device runs it.
//
// Exactness class: EXACT (see the kernel).

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#ifdef LOCALAI_EXT_CUDA

bool localai_ext_cuda_moe_tiles_on(const int device) {
    static const int mode = localai_ext::moe_tiles_mode();
    if (mode == 0 || device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    return mode == 1 || localai_dev::auto_ext_moe_tiles(localai_dev_props(device));
}

const char * localai_ext_cuda_moe_tiles_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_cuda_moe_tiles_on(device) ? "on" : "off";
}

#else // HIP and MUSA: the upstream launch

bool localai_ext_cuda_moe_tiles_on(const int device) {
    GGML_UNUSED(device);
    return false;
}

const char * localai_ext_cuda_moe_tiles_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
