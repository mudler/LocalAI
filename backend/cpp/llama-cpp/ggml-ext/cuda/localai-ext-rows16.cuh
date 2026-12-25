// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the 16-bit row format on CUDA. A tensor of rows that one extension op writes and another
// reads (a residual stream, an activation) is F32 or half precision (LOCALAI_EXT_ROW16_TYPE). A kernel is a template
// on the element type of its rows and uses the loads and the stores below, so one source serves both types: with float
// the load is the plain load (the bits of the F32 kernel do not change), with half it is the hardware conversion.
//
//   get, get4   the load of one value or of four values in a row
//   put, put4   the epilogue of a producer: round to nearest and saturate at the largest half, then store
//
// Nothing here knows a model: a new op of any model family that reads or writes rows includes this file.

#pragma once

#include "localai-ext-adapter.cuh"

#ifdef LOCALAI_EXT_CUDA

namespace localai_ext_rows {

static __device__ __forceinline__ float get(const float * p, const int64_t i) {
    return p[i];
}

static __device__ __forceinline__ float get(const half * p, const int64_t i) {
    return __half2float(p[i]);
}

// the values 4*i to 4*i + 3 of a row that starts on a 16 byte (float) or an 8 byte (half) boundary
static __device__ __forceinline__ float4 get4(const float * p, const int64_t i) {
    return ((const float4 *) p)[i];
}

static __device__ __forceinline__ float4 get4(const half * p, const int64_t i) {
    const __half2 * h = (const __half2 *) p;
    const float2 a = __half22float2(h[2*i]);
    const float2 b = __half22float2(h[2*i + 1]);
    return make_float4(a.x, a.y, b.x, b.y);
}

// a half holds up to 65504; a larger value saturates there and does not become an infinity
static __device__ __forceinline__ float saturate(const float v) {
    return fminf(fmaxf(v, -LOCALAI_EXT_ROW16_MAX), LOCALAI_EXT_ROW16_MAX);
}

static __device__ __forceinline__ void put(float * p, const int64_t i, const float v) {
    p[i] = v;
}

static __device__ __forceinline__ void put(half * p, const int64_t i, const float v) {
    p[i] = __float2half(saturate(v));
}

static __device__ __forceinline__ void put4(float * p, const int64_t i, const float4 v) {
    ((float4 *) p)[i] = v;
}

static __device__ __forceinline__ void put4(half * p, const int64_t i, const float4 v) {
    __half2 * h = (__half2 *) p;
    h[2*i]     = __floats2half2_rn(saturate(v.x), saturate(v.y));
    h[2*i + 1] = __floats2half2_rn(saturate(v.z), saturate(v.w));
}

} // namespace localai_ext_rows

#endif // LOCALAI_EXT_CUDA

// ---- the ops of localai-ext-rows16.cu, for the other files of the extension (defined for HIP and MUSA too)

// is the switch of the 16-bit rows on for this device (LLAMA_LOCALAI_EXT_ROWS16: 1 on Jetson Thor and NVIDIA GB10, 2 on every NVIDIA GPU)
bool localai_ext_rows16_device_ok(int device);

// may the model builder emit this op (localai.hc.post, localai.sm.read, localai.sm.write) on this device
bool localai_ext_rows_allowed(int device, const ggml_tensor * op);
