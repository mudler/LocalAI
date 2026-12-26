// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>

#pragma once

// The properties of a ggml-cuda device (CUDA, HIP or MUSA) for the rules of device_rules.h. prepare.sh copies this
// file and device_rules.h into ggml/src/ggml-cuda/ as localai-device-props.cuh and localai-device-rules.h; the
// automatic tests of the LocalAI CUDA patches and of the ggml extension include it. Read once per device, the
// first time a rule asks (the model load).

#include "common.cuh"
#include "common-arch.cuh"
#include "common-context.cuh"

#include "localai-device-rules.h"

#include <array>

static inline const localai_dev::props & localai_dev_props(const int device) {
    static const std::array<localai_dev::props, GGML_CUDA_MAX_DEVICES> all = [] {
        std::array<localai_dev::props, GGML_CUDA_MAX_DEVICES> a{};
        const ggml_cuda_device_info & info = ggml_cuda_info();
        for (int i = 0; i < info.device_count && i < GGML_CUDA_MAX_DEVICES; i++) {
            const auto & d = info.devices[i];
            localai_dev::props & p = a[i];
            if (GGML_CUDA_CC_IS_NVIDIA(d.cc)) {
                p.v  = localai_dev::vendor::nvidia;
                p.cc = d.cc;
            } else if (GGML_CUDA_CC_IS_AMD(d.cc)) {
                p.v  = localai_dev::vendor::amd;
                p.cc = d.cc - GGML_CUDA_CC_OFFSET_AMD;
            } else {
                p.v  = localai_dev::vendor::moore_threads;
                p.cc = d.cc - GGML_CUDA_CC_OFFSET_MTHREADS;
            }
            // devices[].integrated is forced to false upstream; the device type keeps cudaDeviceProp::integrated
            p.shares_cpu_memory = d.type == GGML_BACKEND_DEVICE_TYPE_IGPU;
            p.sm_count          = d.nsm;
            p.warp_size         = d.warp_size;
            p.total_vram        = d.total_vram;
#if defined(GGML_USE_HIP)
            int l2 = 0;
            if (hipDeviceGetAttribute(&l2, hipDeviceAttributeL2CacheSize, d.physical_device) == hipSuccess && l2 > 0) {
                p.l2_bytes = (size_t) l2;
            } else {
                (void) hipGetLastError();
            }
#elif !defined(GGML_USE_MUSA)
            int l2 = 0;
            if (cudaDeviceGetAttribute(&l2, cudaDevAttrL2CacheSize, d.physical_device) == cudaSuccess && l2 > 0) {
                p.l2_bytes = (size_t) l2;
            } else {
                (void) cudaGetLastError();
            }
#endif
#if !defined(GGML_USE_HIP) && !defined(GGML_USE_MUSA)
            if (p.v == localai_dev::vendor::nvidia) {
                p.int8_mma = ggml_cuda_highest_compiled_arch(d.cc) >= GGML_CUDA_CC_AMPERE;
                p.fp4_mma  = d.cc >= GGML_CUDA_CC_BLACKWELL && d.cc < GGML_CUDA_CC_RUBIN &&
                             ggml_cuda_highest_compiled_arch(d.cc) >= GGML_CUDA_CC_BLACKWELL;
            }
#endif
        }
        return a;
    }();
    static const localai_dev::props none{};
    return device >= 0 && device < GGML_CUDA_MAX_DEVICES ? all[device] : none;
}

// The free memory of a device now (cudaMemGetInfo), for a rule that runs at load. 0 when it cannot be read.
static inline size_t localai_dev_free_vram(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count) {
        return 0;
    }
    int prev = -1;
    if (cudaGetDevice(&prev) != cudaSuccess) {
        (void) cudaGetLastError();
        return 0;
    }
    size_t free_b = 0, total_b = 0;
    const bool ok = cudaSetDevice(ggml_cuda_info().devices[device].physical_device) == cudaSuccess &&
                    cudaMemGetInfo(&free_b, &total_b) == cudaSuccess;
    if (!ok) {
        (void) cudaGetLastError();
    }
    (void) cudaSetDevice(prev);
    return ok ? free_b : 0;
}
