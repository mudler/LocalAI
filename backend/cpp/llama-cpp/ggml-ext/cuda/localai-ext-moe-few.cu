// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: one kernel that reads the rows of an expert once for all the tokens of a short step that use it, with the
// conversion of the activations in it, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0 (its
// few-token expert path). An idea only, no code of it (THIRD_PARTY_NOTICES.md). Basalt uses 16-bit activations and
// tensor cores; this node keeps the Q8_1 activations and the integer dot products of the upstream mat-vec, so it has
// the bits of the upstream nodes.
//
// localai.moe.few on CUDA (see localai-ext-moe-few.h for what it computes). Three kernels:
//
//   prologue: converts the input of every token to Q8_1 (a warp per block of 32 values), and its block 0 lists the
//            distinct experts of the step and, for each, its slots (a CSR list in global memory). It also zeroes the
//            tickets of gate_up.
//   gate_up: grid (n_ff/8, T*k). The block (g, d) takes the distinct expert d (blocks past the last expert return at
//            once) and its hidden rows 8 g to 8 g + 7, a warp per row. Each lane decodes its NVFP4 weights once (the
//            table lookups and the scales of vec_dot_nvfp4_q8_1) and keeps them in registers, then computes the row
//            for every slot of the expert with only the integer dot products. The last of the 4 blocks of a group of
//            32 rows (an atomic ticket) converts the 32 hidden values of each slot to one Q8_1 block.
//   down:    grid (n_embd/8). A half warp takes one row of the result (the 512 values of a Qwen4 hidden row are 8
//            NVFP4 blocks, which 16 lanes read). For each distinct expert it decodes its weights once and computes the
//            products of the slots of that expert; then the products of a token are added in slot order with the
//            router weights.
//
// Exactness. Upstream, one token: quantize_q8_1 of the input, mul_mat_vec_q<NVFP4, 1> with the fused gate (one warp
// per row, patch 0149, which has the bits of the upstream geometry), quantize_q8_1 of the hidden values,
// mul_mat_vec_q<NVFP4, 1> of the down weights with the scale fused, moe_weighted_reduction. Two to eight tokens: the
// same with mul_mat_vec_q_moe, whose lanes have the same order. Here each value has the same expressions in the same
// order: the lane l of a row reads the NVFP4 block l/2 + 16 n with the quant index 4 (l % 2), adds the vec_dot_nvfp4_q8_1
// of each loop trip to a sum that starts at zero (the decoded weights are the values that vec_dot_nvfp4_q8_1 computes
// from the block, and localai_moe_few_dot does the rest of its arithmetic in its order), and the warp adds the 32 sums with the butterfly of warp_reduce_sum.
// A half warp of the down kernel holds what lanes 0 to 15 of the upstream warp hold; the upstream lanes 16 to 31 hold
// +0.0f, so the first step of the butterfly is x + 0.0f, and the other steps stay in the half warp. The epilogues are the
// ones of the mat-vec kernel (scale, then + bias with a zero bias, then SiLU of the gate) and of moe_weighted_reduction.
// The test LOCALAI_MOE_FEW_EXACT puts the node and the upstream nodes in one graph and compares the bits.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <climits>
#include <cstdio>
#include <cstring>

#ifdef LOCALAI_EXT_CUDA

#define LOCALAI_MOE_FEW_GU_WARPS  8                                    // warps of a gate_up block, one hidden row each
#define LOCALAI_MOE_FEW_GU_GROUP  (QK8_1/LOCALAI_MOE_FEW_GU_WARPS)       // gate_up blocks of one Q8_1 block of hidden rows
#define LOCALAI_MOE_FEW_DN_WARPS  4                                    // warps of a down block, two rows each (or one)
#define LOCALAI_MOE_FEW_MAX_SLOTS (LOCALAI_EXT_MOE_FEW_MAX_TOKENS*LOCALAI_EXT_MOE_FEW_MAX_K)
#define LOCALAI_MOE_FEW_MAX_TRIPS (LOCALAI_EXT_MOE_FEW_MAX_ROW/(QK_NVFP4*WARP_SIZE*VDR_NVFP4_Q8_1_MMVQ/QI_NVFP4)) // loop trips of a row

// the experts of the step, written by the prologue: the distinct experts in the order of their first slot, and the
// slots of each, in slot order (CSR)
struct localai_moe_few_route {
    int n_distinct;
    int expert[LOCALAI_MOE_FEW_MAX_SLOTS];
    int start[LOCALAI_MOE_FEW_MAX_SLOTS + 1];
    int slot[LOCALAI_MOE_FEW_MAX_SLOTS];
};

// The values that vec_dot_nvfp4_q8_1 (vecdotq.cuh) reads from the weight block for the quant index kqs, decoded once,
// and the rest of its arithmetic with one Q8_1 block of activations, the same expressions in the same order. A lane
// decodes the weights of its block once and reuses them for every token of the step.
struct localai_moe_few_w {
    int2  v[VDR_NVFP4_Q8_1_MMVQ];
    float d[VDR_NVFP4_Q8_1_MMVQ/2];
};

static __device__ __forceinline__ void localai_moe_few_decode(const block_nvfp4 * bq4, const int kqs, localai_moe_few_w & w) {
#pragma unroll
    for (int i = 0; i < VDR_NVFP4_Q8_1_MMVQ/2; i++) {
        const int32_t iqs0 = kqs + 2*i;
        const int32_t iqs1 = iqs0 + 1;
        w.v[2*i + 0] = get_int_from_table_16(get_int_b4(bq4->qs, iqs0), kvalues_mxfp4);
        w.v[2*i + 1] = get_int_from_table_16(get_int_b4(bq4->qs, iqs1), kvalues_mxfp4);
        w.d[i] = ggml_cuda_ue4m3_to_fp32(bq4->d[iqs0 >> 1]);
    }
}

static __device__ __forceinline__ float localai_moe_few_dot(const localai_moe_few_w & w, const block_q8_1 * bq8_1, const int kqs) {
    float sum = 0.0f;
#pragma unroll
    for (int i = 0; i < VDR_NVFP4_Q8_1_MMVQ/2; i++) {
        const int32_t is = (kqs + 2*i) >> 1;
        const block_q8_1 * bq8 = bq8_1 + (is >> 1);
        const int32_t i8 = ((is & 1) << 2);

        int sumi = ggml_cuda_dp4a(w.v[2*i + 0].x, get_int_b4(bq8->qs, i8 + 0), 0);
        sumi = ggml_cuda_dp4a(w.v[2*i + 0].y, get_int_b4(bq8->qs, i8 + 2), sumi);
        sumi = ggml_cuda_dp4a(w.v[2*i + 1].x, get_int_b4(bq8->qs, i8 + 1), sumi);
        sumi = ggml_cuda_dp4a(w.v[2*i + 1].y, get_int_b4(bq8->qs, i8 + 3), sumi);

        const float d = w.d[i] * __low2float(bq8->ds);
        sum += d * float(sumi);
    }
    return sum;
}

// the Q8_1 block of 32 values that the lanes of a warp hold as xi, with the expressions of quantize_q8_1 (quantize.cu)
static __device__ __forceinline__ void localai_moe_few_q8_1(const float xi, block_q8_1 * y, const int lane) {
    float amax = fabsf(xi);
    amax = warp_reduce_max<QK8_1>(amax);

    const float  d = amax / 127.0f;
    const int8_t q = amax == 0.0f ? 0 : roundf(xi / d);

    const int sum = warp_reduce_sum<QK8_1, true>((int) q);

    y->qs[lane] = q;
    if (lane == 0) {
        y->ds = make_half2(d, d * sum);
    }
}

// the prologue: the inputs of the step to Q8_1 (a warp per block of 32 values), and in block 0 the experts of the step
// and the zero tickets of the gate_up kernel
static __global__ void __launch_bounds__(256)
localai_moe_few_prologue(const float * __restrict__ x, block_q8_1 * __restrict__ xq, const int n_embd,
        const int32_t * __restrict__ ids, const int ids_stride, const int k, const int T,
        const int n_expert, localai_moe_few_route * __restrict__ route, int * __restrict__ tickets, const int n_tickets) {
    // programmatic dependent launch: gate_up may start now, it waits for this grid before it reads anything
    ggml_cuda_pdl_lc();
    ggml_cuda_pdl_sync();
    const int lane = threadIdx.x % WARP_SIZE;
    const int warp = threadIdx.x / WARP_SIZE;
    const int t    = blockIdx.y;
    const int b    = blockIdx.x*(256/WARP_SIZE) + warp;
    if (b < n_embd/QK8_1) {
        localai_moe_few_q8_1(x[(int64_t) t*n_embd + b*QK8_1 + lane], xq + (int64_t) t*(n_embd/QK8_1) + b, lane);
    }
    if (blockIdx.x != 0 || blockIdx.y != 0) {
        return;
    }
    for (int i = threadIdx.x; i < n_tickets; i += blockDim.x) {
        tickets[i] = 0;
    }
    // The order of the distinct experts and of the slots of an expert does not change a value: every product of a slot
    // is computed alone, and the down kernel adds the products of a token in slot order. So shared-memory atomics do.
    __shared__ int first[LOCALAI_EXT_MOE_FEW_MAX_EXPERTS]; // the first slot of an expert, then its distinct index
    __shared__ int count[LOCALAI_MOE_FEW_MAX_SLOTS + 1];
    __shared__ int n_distinct;
    const int n_slots = T*k;
    for (int i = threadIdx.x; i < n_expert; i += blockDim.x) {
        first[i] = INT_MAX;
    }
    for (int i = threadIdx.x; i <= LOCALAI_MOE_FEW_MAX_SLOTS; i += blockDim.x) {
        count[i] = 0;
    }
    if (threadIdx.x == 0) {
        n_distinct = 0;
    }
    __syncthreads();
    int e_of[LOCALAI_MOE_FEW_MAX_SLOTS/256 + 1];
#pragma unroll
    for (int q = 0; q < LOCALAI_MOE_FEW_MAX_SLOTS/256 + 1; q++) {
        const int s = threadIdx.x + q*256;
        const int v = s < n_slots ? ids[(s / k)*ids_stride + s % k] : -1;
        e_of[q] = v >= 0 && v < n_expert ? v : -1; // a negative id skips the slot
        if (e_of[q] >= 0) {
            atomicMin(&first[e_of[q]], s);
        }
    }
    __syncthreads();
    int di_of[LOCALAI_MOE_FEW_MAX_SLOTS/256 + 1];
#pragma unroll
    for (int q = 0; q < LOCALAI_MOE_FEW_MAX_SLOTS/256 + 1; q++) {
        const int s = threadIdx.x + q*256;
        di_of[q] = e_of[q] >= 0 && first[e_of[q]] == s ? atomicAdd(&n_distinct, 1) : -1;
    }
    __syncthreads();
#pragma unroll
    for (int q = 0; q < LOCALAI_MOE_FEW_MAX_SLOTS/256 + 1; q++) {
        if (di_of[q] >= 0) {
            first[e_of[q]] = di_of[q];
            route->expert[di_of[q]] = e_of[q];
        }
    }
    __syncthreads();
#pragma unroll
    for (int q = 0; q < LOCALAI_MOE_FEW_MAX_SLOTS/256 + 1; q++) {
        if (e_of[q] >= 0) {
            di_of[q] = first[e_of[q]];
            atomicAdd(&count[di_of[q] + 1], 1);
        }
    }
    __syncthreads();
    if (threadIdx.x == 0) {
        for (int q = 0; q < n_distinct; q++) {
            count[q + 1] += count[q];
            route->start[q] = count[q];
        }
        route->start[n_distinct] = count[n_distinct];
        route->n_distinct = n_distinct;
    }
    __syncthreads();
#pragma unroll
    for (int q = 0; q < LOCALAI_MOE_FEW_MAX_SLOTS/256 + 1; q++) {
        if (e_of[q] >= 0) {
            route->slot[atomicAdd(&count[di_of[q]], 1)] = threadIdx.x + q*256;
        }
    }
}

// gate, up and SiLU: grid (n_ff/8, T*k), the block (g, d) computes the hidden rows 8 g .. 8 g + 7 of the distinct
// expert d (blocks past the distinct experts return) for every slot of that expert. Lane l of row r reads the block
// l/2 + 16 n with the quant index 4 (l % 2), as the one-warp mat-vec. The hidden values go to h (F32); the last of the 4
// blocks of a group of 32 rows converts the group of every slot to one Q8_1 block.
static __global__ void __launch_bounds__(LOCALAI_MOE_FEW_GU_WARPS*WARP_SIZE)
localai_moe_few_gate_up(
        const block_q8_1 * __restrict__ xq, const localai_moe_few_route * __restrict__ route, const int k,
        const block_nvfp4 * __restrict__ w_gate, const block_nvfp4 * __restrict__ w_up, const int64_t stride_row, const int64_t stride_expert,
        const float * __restrict__ s_gate, const float * __restrict__ s_up,
        float * __restrict__ h, block_q8_1 * __restrict__ hq, int * __restrict__ tickets, const int n_embd, const int n_ff) {
    // the route comes from the prologue. The trigger comes after the wait, so when down starts the prologue is complete
    // and down can read the route before its own wait.
    ggml_cuda_pdl_sync();
    ggml_cuda_pdl_lc();
    const int di = blockIdx.y;
    if (di >= route->n_distinct) {
        return;
    }
    const int lane = threadIdx.x;
    const int warp = threadIdx.y;
    const int e    = route->expert[di];
    const int s0   = route->start[di];
    const int s1   = route->start[di + 1];
    const int row  = blockIdx.x*LOCALAI_MOE_FEW_GU_WARPS + warp;
    const int nb_x = n_embd / QK8_1;

    const int kqs = VDR_NVFP4_Q8_1_MMVQ * (lane % (QI_NVFP4/VDR_NVFP4_Q8_1_MMVQ));
    const int blocks_per_row = n_embd / QK_NVFP4;
    constexpr int blocks_per_iter = VDR_NVFP4_Q8_1_MMVQ * WARP_SIZE / QI_NVFP4;
    const block_nvfp4 * wu = w_up   + e*stride_expert + row*stride_row;
    const block_nvfp4 * wg = w_gate + e*stride_expert + row*stride_row;

    // the weights of the row, decoded once for all the slots
    localai_moe_few_w du[LOCALAI_MOE_FEW_MAX_TRIPS], dg[LOCALAI_MOE_FEW_MAX_TRIPS];
#pragma unroll
    for (int n = 0; n < LOCALAI_MOE_FEW_MAX_TRIPS; n++) {
        const int kbx = lane / (QI_NVFP4/VDR_NVFP4_Q8_1_MMVQ) + n*blocks_per_iter;
        if (kbx < blocks_per_row) {
            localai_moe_few_decode(wu + kbx, kqs, du[n]);
            localai_moe_few_decode(wg + kbx, kqs, dg[n]);
        }
    }
    const float scale_up   = s_up   != nullptr ? s_up[e]   : 1.0f;
    const float scale_gate = s_gate != nullptr ? s_gate[e] : 1.0f;

    for (int i = s0; i < s1; i++) {
        const int slot = route->slot[i];
        const block_q8_1 * y = xq + (int64_t) (slot / k)*nb_x;
        float tmp = 0.0f, tmp_gate = 0.0f;
#pragma unroll
        for (int n = 0; n < LOCALAI_MOE_FEW_MAX_TRIPS; n++) {
            const int kbx = lane / (QI_NVFP4/VDR_NVFP4_Q8_1_MMVQ) + n*blocks_per_iter;
            if (kbx < blocks_per_row) {
                const int kby = kbx * (QK_NVFP4/QK8_1);
                tmp      += localai_moe_few_dot(du[n], &y[kby], kqs);
                tmp_gate += localai_moe_few_dot(dg[n], &y[kby], kqs);
            }
        }
        tmp      = warp_reduce_sum<WARP_SIZE, true>(tmp);
        tmp_gate = warp_reduce_sum<WARP_SIZE, true>(tmp_gate);
        if (lane == 0) {
            // the epilogue of mul_mat_vec_q with the fused gate: scale, bias (none: zero), SiLU of the gate
            float result = tmp;
            result *= scale_up;
            result += 0.0f;
            float gate_value = tmp_gate;
            gate_value *= scale_gate;
            gate_value += 0.0f;
            result *= ggml_cuda_op_silu_single(gate_value);
            h[(int64_t) slot*n_ff + row] = result;
        }
    }

    // the last block of the group of 32 rows converts it
    __shared__ int last;
    __threadfence();
    __syncthreads();
    const int group = blockIdx.x / LOCALAI_MOE_FEW_GU_GROUP;
    if (threadIdx.x == 0 && threadIdx.y == 0) {
        last = atomicAdd(&tickets[di*(n_ff/QK8_1) + group], 1) == LOCALAI_MOE_FEW_GU_GROUP - 1;
    }
    __syncthreads();
    if (!last) {
        return;
    }
    __threadfence();
    for (int i = s0 + warp; i < s1; i += LOCALAI_MOE_FEW_GU_WARPS) {
        const int slot = route->slot[i];
        const float v = __ldcg(&h[(int64_t) slot*n_ff + group*QK8_1 + lane]);
        localai_moe_few_q8_1(v, hq + (int64_t) slot*(n_ff/QK8_1) + group, lane);
    }
}

// the down product and the weighted sum: a half warp per row of the result (rows of up to 8 NVFP4 blocks, HALF) or a
// warp. For each distinct expert the lanes decode their weights once, then compute the product of every slot of the
// expert; the products of a token are then added in slot order with the router weights.
template <bool HALF>
static __global__ void __launch_bounds__(LOCALAI_MOE_FEW_DN_WARPS*WARP_SIZE)
localai_moe_few_down(
        const block_q8_1 * __restrict__ hq, const localai_moe_few_route * __restrict__ route, const int k, const int T,
        const block_nvfp4 * __restrict__ w_down, const int64_t stride_row, const int64_t stride_expert,
        const float * __restrict__ s_down, const float * __restrict__ weights,
        float * __restrict__ dst, const int n_embd, const int n_ff) {
    constexpr int rows_per_warp  = HALF ? 2 : 1;
    constexpr int rows_per_block = LOCALAI_MOE_FEW_DN_WARPS*rows_per_warp;
    __shared__ float prod[LOCALAI_MOE_FEW_MAX_SLOTS][rows_per_block];

    const int lane  = HALF ? threadIdx.x % 16 : threadIdx.x;
    const int r_loc = threadIdx.y*rows_per_warp + (HALF ? threadIdx.x / 16 : 0);
    const int row   = blockIdx.x*rows_per_block + r_loc;
    const bool live = row < n_embd; // n_embd is a multiple of 64: both halves of a warp agree
    const int nb_h  = n_ff / QK8_1;
    const int blocks_per_row = n_ff / QK_NVFP4;
    const int kqs = VDR_NVFP4_Q8_1_MMVQ * (lane % (QI_NVFP4/VDR_NVFP4_Q8_1_MMVQ));
    constexpr int blocks_per_iter = VDR_NVFP4_Q8_1_MMVQ * WARP_SIZE / QI_NVFP4;
    // The route was written by the prologue, which is complete when this grid starts (gate_up triggers the launch of this
    // grid after its own wait), so it is read before the wait, and the weight rows of the experts of the step go to L2
    // while gate_up ends.
    const int n_distinct = route->n_distinct;
    if (live) {
        const int row_bytes = blocks_per_row*(int) sizeof(block_nvfp4);
        for (int di = 0; di < n_distinct; di++) {
            const char * w = (const char *) (w_down + route->expert[di]*stride_expert + row*stride_row);
            for (int off = lane*128; off < row_bytes; off += (HALF ? 16 : 32)*128) {
                asm volatile("prefetch.global.L2 [%0];" :: "l"(w + off));
            }
        }
    }
    ggml_cuda_pdl_sync();
    ggml_cuda_pdl_lc();

    // a skipped slot keeps zero: the upstream mat-vec writes zero for a negative id
    for (int s = threadIdx.y*WARP_SIZE + threadIdx.x; s < T*k; s += blockDim.x*blockDim.y) {
        for (int r = 0; r < rows_per_block; r++) {
            prod[s][r] = 0.0f;
        }
    }
    __syncthreads();

    if (live) {
        for (int di = 0; di < n_distinct; di++) {
            const int e = route->expert[di];
            const block_nvfp4 * w = w_down + e*stride_expert + row*stride_row;
            localai_moe_few_w dw[LOCALAI_MOE_FEW_MAX_TRIPS];
#pragma unroll
            for (int n = 0; n < LOCALAI_MOE_FEW_MAX_TRIPS; n++) {
                const int kbx = lane / (QI_NVFP4/VDR_NVFP4_Q8_1_MMVQ) + n*(HALF ? 0 : blocks_per_iter);
                if ((HALF ? n == 0 : true) && kbx < blocks_per_row) {
                    localai_moe_few_decode(w + kbx, kqs, dw[n]);
                }
            }
            const float sd = s_down != nullptr ? s_down[e] : 1.0f;
            for (int i = route->start[di]; i < route->start[di + 1]; i++) {
                const int slot = route->slot[i];
                const block_q8_1 * y = hq + (int64_t) slot*nb_h;
                float tmp = 0.0f;
#pragma unroll
                for (int n = 0; n < LOCALAI_MOE_FEW_MAX_TRIPS; n++) {
                    const int kbx = lane / (QI_NVFP4/VDR_NVFP4_Q8_1_MMVQ) + n*(HALF ? 0 : blocks_per_iter);
                    if ((HALF ? n == 0 : true) && kbx < blocks_per_row) {
                        tmp += localai_moe_few_dot(dw[n], &y[kbx * (QK_NVFP4/QK8_1)], kqs);
                    }
                }
                if constexpr (HALF) {
                    // the upstream lanes 16 to 31 hold +0.0f: the first butterfly step is x + 0.0f, the others stay in the half
                    tmp += 0.0f;
#pragma unroll
                    for (int offset = 8; offset > 0; offset >>= 1) {
                        tmp += __shfl_xor_sync(0xFFFFFFFF, tmp, offset, WARP_SIZE);
                    }
                } else {
                    tmp = warp_reduce_sum<WARP_SIZE, true>(tmp);
                }
                if (lane == 0) {
                    // the epilogue of mul_mat_vec_q: with a scale the fused path (scale, then a zero bias), without one the plain result
                    float result = tmp;
                    if (s_down != nullptr) {
                        result *= sd;
                        result += 0.0f;
                    }
                    prod[slot][r_loc] = result;
                }
            }
        }
    }
    __syncthreads();

    // moe_weighted_reduction<float> with no expert scale: a thread per (token, row)
    for (int q = threadIdx.y*WARP_SIZE + threadIdx.x; q < T*rows_per_block; q += blockDim.x*blockDim.y) {
        const int t = q / rows_per_block, r = q % rows_per_block;
        if (blockIdx.x*rows_per_block + r >= n_embd) {
            continue;
        }
        const float * wt = weights + (int64_t) t*k;
        const float first_scale = 1.0f;
        float sum = (prod[t*k][r] * first_scale) * wt[0];
        for (int j = 1; j < k; j++) {
            const float scale = 1.0f;
            sum += (prod[t*k + j][r] * scale) * wt[j];
        }
        dst[(int64_t) t*n_embd + blockIdx.x*rows_per_block + r] = sum;
    }
}

static bool localai_ext_moe_few_check(const ggml_tensor * op) {
    const localai_ext_params p = localai_ext_get_params(op);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != 0 || p.n_lo != LOCALAI_EXT_MOE_FEW_ACT_SWIGLU) {
        return false;
    }
    const bool scales = (p.flags & LOCALAI_EXT_MOE_FEW_SCALES) != 0;
    const int  n_src  = scales ? 9 : 6;
    for (int i = 0; i < GGML_MAX_SRC; ++i) {
        if ((op->src[i] != nullptr) != (i < n_src)) {
            return false;
        }
    }
    const ggml_tensor * x = op->src[0], * ids = op->src[1], * weights = op->src[2];
    const ggml_tensor * wg = op->src[3], * wu = op->src[4], * wd = op->src[5];
    const int64_t n_embd = wd->ne[1], n_ff = wd->ne[0], n_expert = wd->ne[2], k = ids->ne[0], T = ids->ne[1];
    if (wg->type != GGML_TYPE_NVFP4 || wu->type != GGML_TYPE_NVFP4 || wd->type != GGML_TYPE_NVFP4) {
        return false;
    }
    if (n_embd % QK_NVFP4 != 0 || n_ff % QK_NVFP4 != 0 || n_embd > LOCALAI_EXT_MOE_FEW_MAX_ROW || n_ff > LOCALAI_EXT_MOE_FEW_MAX_ROW ||
            n_embd < QK_NVFP4 || n_ff < QK_NVFP4) {
        return false;
    }
    if (T < 1 || T > LOCALAI_EXT_MOE_FEW_MAX_TOKENS || k < 1 || k > LOCALAI_EXT_MOE_FEW_MAX_K || k > n_expert || n_expert > LOCALAI_EXT_MOE_FEW_MAX_EXPERTS) {
        return false;
    }
    for (const ggml_tensor * w : { wg, wu }) {
        if (w->ne[0] != n_embd || w->ne[1] != n_ff || w->ne[2] != n_expert || w->ne[3] != 1 || w->nb[0] != sizeof(block_nvfp4)) {
            return false;
        }
    }
    if (wd->ne[3] != 1 || wd->nb[0] != sizeof(block_nvfp4) || !ggml_are_same_stride(wg, wu)) {
        return false;
    }
    for (const ggml_tensor * w : { wg, wd }) {
        if (w->nb[1] % sizeof(block_nvfp4) != 0 || w->nb[2] % sizeof(block_nvfp4) != 0) {
            return false;
        }
    }
    if (x->type != GGML_TYPE_F32 || !ggml_is_contiguous(x) || x->ne[0] != n_embd || ggml_nrows(x) != T) {
        return false;
    }
    if (ids->type != GGML_TYPE_I32 || ids->nb[0] != sizeof(int32_t) || ids->nb[1] % sizeof(int32_t) != 0 || ids->ne[2] != 1 || ids->ne[3] != 1) {
        return false;
    }
    if (weights->type != GGML_TYPE_F32 || !ggml_is_contiguous(weights) || weights->ne[0] != 1 || weights->ne[1] != k || weights->ne[2] != T) {
        return false;
    }
    if (scales) {
        for (int i = 6; i < 9; i++) {
            const ggml_tensor * s = op->src[i];
            if (s->type != GGML_TYPE_F32 || !ggml_is_contiguous(s) || ggml_nelements(s) != n_expert) {
                return false;
            }
        }
    }
    return op->type == GGML_TYPE_F32 && ggml_is_contiguous(op) && op->ne[0] == n_embd && op->ne[1] == T && op->ne[2] == 1 && op->ne[3] == 1;
}

static std::atomic<int64_t> localai_ext_moe_few_fired{0};

bool localai_ext_cuda_moe_few_supported(const ggml_tensor * op) {
    return localai_ext_adapter::is_nvidia(ggml_cuda_get_device()) && localai_ext_adapter::warp_size_of(ggml_cuda_get_device()) == WARP_SIZE &&
        localai_ext_moe_few_check(op);
}

void localai_ext_cuda_moe_few(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    if (!localai_ext_moe_few_check(dst)) {
        GGML_ABORT("localai.moe.few: the node does not pass its check (the graph changed after the backend took it)");
    }
    const ggml_tensor * x = dst->src[0], * ids = dst->src[1], * weights = dst->src[2];
    const ggml_tensor * wg = dst->src[3], * wu = dst->src[4], * wd = dst->src[5];
    const bool scales = (localai_ext_get_params(dst).flags & LOCALAI_EXT_MOE_FEW_SCALES) != 0;
    const int n_embd = (int) wd->ne[1], n_ff = (int) wd->ne[0], k = (int) ids->ne[0], T = (int) ids->ne[1];
    const int ids_stride = (int) (ids->nb[1] / sizeof(int32_t));
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: moe.few fired T=%d n_embd=%d n_ff=%d k=%d\n", T, n_embd, n_ff, k);
    }
    localai_ext_moe_few_fired.fetch_add(1);

    cudaStream_t stream = ctx.stream();
    const int n_slots   = T*k;
    const int n_tickets = n_slots*(n_ff/QK8_1);
    // one pool buffer: the route, the tickets, the inputs and the hidden values as Q8_1, the hidden values as F32
    auto align = [](size_t n) { return (n + 255) & ~(size_t) 255; };
    const size_t o_tk = align(sizeof(localai_moe_few_route));
    const size_t o_xq = o_tk + align((size_t) n_tickets*sizeof(int));
    const size_t o_hq = o_xq + align((size_t) T*(n_embd/QK8_1)*sizeof(block_q8_1));
    const size_t o_h  = o_hq + align((size_t) n_slots*(n_ff/QK8_1)*sizeof(block_q8_1));
    const size_t size = o_h  + align((size_t) n_slots*n_ff*sizeof(float));
    ggml_cuda_pool_alloc<char> buf(ctx.pool(), size);
    localai_moe_few_route * route = (localai_moe_few_route *) buf.get();
    int        * tickets = (int *) (buf.get() + o_tk);
    block_q8_1 * xq = (block_q8_1 *) (buf.get() + o_xq);
    block_q8_1 * hq = (block_q8_1 *) (buf.get() + o_hq);
    float      * h  = (float *) (buf.get() + o_h);

    {
        const dim3 grid((n_embd/QK8_1 + 7)/8, T, 1);
        ggml_cuda_kernel_launch(localai_moe_few_prologue, ggml_cuda_kernel_launch_params(grid, dim3(256, 1, 1), 0, stream),
            (const float *) x->data, xq, n_embd, (const int32_t *) ids->data, ids_stride, k, T, (int) wd->ne[2], route, tickets, n_tickets);
    }
    {
        const dim3 grid(n_ff / LOCALAI_MOE_FEW_GU_WARPS, n_slots, 1);
        const dim3 block(WARP_SIZE, LOCALAI_MOE_FEW_GU_WARPS, 1);
        ggml_cuda_kernel_launch(localai_moe_few_gate_up, ggml_cuda_kernel_launch_params(grid, block, 0, stream), (const block_q8_1 *) xq,
            (const localai_moe_few_route *) route, k,
            (const block_nvfp4 *) wg->data, (const block_nvfp4 *) wu->data, (int64_t) (wg->nb[1]/sizeof(block_nvfp4)), (int64_t) (wg->nb[2]/sizeof(block_nvfp4)),
            scales ? (const float *) dst->src[6]->data : (const float *) nullptr, scales ? (const float *) dst->src[7]->data : (const float *) nullptr,
            h, hq, tickets, n_embd, n_ff);
    }
    {
        const bool half = n_ff / QK_NVFP4 <= 8;
        const int  rows_per_block = LOCALAI_MOE_FEW_DN_WARPS * (half ? 2 : 1);
        const dim3 grid((n_embd + rows_per_block - 1) / rows_per_block, 1, 1);
        const dim3 block(WARP_SIZE, LOCALAI_MOE_FEW_DN_WARPS, 1);
        const int64_t sr = (int64_t) (wd->nb[1]/sizeof(block_nvfp4)), se = (int64_t) (wd->nb[2]/sizeof(block_nvfp4));
        const float * sd = scales ? (const float *) dst->src[8]->data : nullptr;
        const ggml_cuda_kernel_launch_params lp(grid, block, 0, stream);
        if (half) {
            ggml_cuda_kernel_launch(localai_moe_few_down<true>, lp, (const block_q8_1 *) hq, (const localai_moe_few_route *) route, k, T,
                (const block_nvfp4 *) wd->data, sr, se, sd, (const float *) weights->data, (float *) dst->data, n_embd, n_ff);
        } else {
            ggml_cuda_kernel_launch(localai_moe_few_down<false>, lp, (const block_q8_1 *) hq, (const localai_moe_few_route *) route, k, T,
                (const block_nvfp4 *) wd->data, sr, se, sd, (const float *) weights->data, (float *) dst->data, n_embd, n_ff);
        }
    }
}

// The devices where the switch, unset, turns the node on: the ones where it was measured faster (PATCHES.md). Jetson
// Thor only: on NVIDIA GB10 the step was as fast as before with 1 to 4 tokens. A discrete GPU is not in the list:
// there the node runs only with LLAMA_LOCALAI_EXT_MOE_FEW=1.
static bool localai_ext_moe_few_auto_device(const int device) {
    return localai_ext_adapter::is_thor(device);
}

static bool localai_ext_moe_few_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE) {
        return false;
    }
    const int mode = localai_ext::moe_few_mode();
    return force || mode == 1 || (mode == -1 && localai_ext_moe_few_auto_device(device));
}

bool localai_ext_cuda_moe_few_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_get_params(op).flags & LOCALAI_EXT_MOE_FEW_FORCE) != 0;
    return localai_ext_moe_few_device_ok(device, force) && localai_ext_moe_few_check(op);
}

const char * localai_ext_cuda_moe_few_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_moe_few_device_ok(device, false) ? "on" : "off";
}

#else // HIP and MUSA: the op is not available, the model builder emits the upstream graph

bool localai_ext_cuda_moe_few_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_moe_few(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.moe.few is not available on this backend");
}

bool localai_ext_cuda_moe_few_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_moe_few_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
