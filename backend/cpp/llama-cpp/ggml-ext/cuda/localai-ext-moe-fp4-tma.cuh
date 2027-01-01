// SPDX-License-Identifier: Apache-2.0
//
// The tensor-core kernel of localai.moe.fp4 and the kernels that sort the routes of a batch by expert.
//
// Derived from NInfer, https://github.com/Neroued/ninfer, commit 06013e643f84b02ed73b3b01a21ff26dfb3aa224,
// Apache License 2.0 (the licence text is in localai-ext-moe-fp4.LICENSE; the NInfer repository has no NOTICE file and
// its source files name no copyright holder):
//   src/ops/moe/kernels/cuda/block_scaled/nvfp4/tma.cuh              the persistent TMA kernel, its tile and its launch
//   src/ops/moe/kernels/cuda/block_scaled/grouping.cuh               inclusive_expert_scan, count_routes, pack_routes
//   src/ops/moe/kernels/cuda/block_scaled/nvfp4/dgx_spark/h2048_i512_e256_k8.cu   publish, scan_routes, the three shapes
//   src/ops/common/cuda/{mma,pipeline,memory}.cuh                    the PTX wrappers
//
// Changed by Ettore Di Giacinto <mudler@localai.io>, 2026-12:
//   - one file, C++17 (no requires-expressions, no template lambdas), ggml names and error handling
//   - the hidden size, the feed-forward size, the number of experts and top-k are arguments of the kernels, not
//     template parameters; only the tile (columns, rows, stages, warps, step) is a template parameter
//   - the kernel is always persistent; the non-persistent path, the expert subsets, the shared (broadcast) input, the
//     second route (`selected`) and the FP8 and A16 variants are removed
//   - the gate kernel computes silu(gate) * up with the exact expf, one factor per token and one scale per expert and
//     branch. It writes NVFP4 columns for the down kernel as the original does, but with another quantiser: the search
//     of 5 scale codes of the upstream matmul, and a power-of-two scale of the column that a later pass makes common to
//     the column (emit_hidden_fp4). The NVFP4 product code with a calibrated divisor and a scale from the maximum is
//     removed. It can also write FP32 columns for a quantiser pass of the caller (emit_hidden)
//   - the down kernel multiplies by one coefficient per assignment and rounds each term to a multiple of a power of two
//     that the caller chose per token, so that the atomic adds of the terms of a token are exact in any order: the output
//     has the same bits in every run
//   - the routes take no atomic cursor: scan_routes turns the histograms into the first slot of each expert per tile of
//     256 assignments and pack_routes counts the earlier assignments of the expert in its tile, so the packed order is
//     the order of the assignments in every run (ids may repeat in a token). Negative ids are skipped, the ids have a
//     row stride, the number of experts is the block size (a multiple of 32, at most 1024)
//   - the kernel has no static shared variable: the columns of the running job live behind the tile in the dynamic
//     shared memory, so the tile starts at offset 0, which the software swizzle addresses of the K256 tile need
//   - device code only for sm_120a and sm_121a (BLACKWELL_MMA_AVAILABLE); other targets get an empty kernel that the
//     host never launches
//
// Changed by Ettore Di Giacinto <mudler@localai.io>, 2027-01:
//   - build_jobs writes a second job list of another column count from the counts of scan_routes, for up tiles of 64
//     or 256 assignments

#pragma once

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-moe-layout.h"

#include <cstdint>
#include <numeric>

// the op needs the driver API for the tensor maps (not linked with GGML_CUDA_NO_VMM) and the FP4 conversions of CUDA 12.8
#if defined(LOCALAI_EXT_CUDA) && !defined(GGML_CUDA_NO_VMM) && CUDART_VERSION >= 12080
#define LOCALAI_EXT_MOE_FP4 1
#endif

#ifdef LOCALAI_EXT_MOE_FP4

namespace localai_ext_moe {

struct alignas(128) maps_t {
    CUtensorMap codes, weights, input_scales, weight_scales;
};

// the tile of a kernel. Gate: the input is read by token (gather), two weight branches (gate rows, then up rows of the
// same expert) for Act 0, one branch (the up rows) for Act 1. Down: the input is one row per packed assignment.
// RowMajorDown is the task order of the second down tile of NInfer (over the jobs first, then over the row tiles).
// Act (gate kernel): 0 h = silu(gate) * up, 1 h = r*r with r = max(up, 0) or max(tanh(up*act_scale)*act_cap, 0).
template <bool Gate, int Columns, int Features, int Stages, int RowWarps, int TokenWarps, int Step, bool RowMajorDown, int MinBlocks, int Act = 0>
struct shape {
    static constexpr bool gate             = Gate;
    static constexpr int  act              = Act;
    static constexpr bool gather_input     = Gate;
    static constexpr int  min_blocks       = MinBlocks;
    static constexpr int  epilogue_columns = MinBlocks > 1 ? 8 : 16;
    static constexpr bool row_major_down   = !Gate && RowMajorDown;

    static constexpr int columns = Columns, features = Features, stages = Stages;
    static constexpr int step_k = Step, code_bytes = Step/2;
    static constexpr int scale_step = Step/64, scale_box_rows = scale_step*32;
    static constexpr int scale_box_bytes  = 16*scale_box_rows;
    static constexpr int scale_pack_steps = 256/Step;
    static constexpr int branches = Gate && Act == 0 ? 2 : 1, row_warps = RowWarps;
    static constexpr int  warps                  = RowWarps*TokenWarps;
    static constexpr bool redistribute_registers = warps == 16;
    static constexpr int  producer_warps         = redistribute_registers ? 4 : 1;
    static constexpr int  threads                = (warps + producer_warps)*32;
    static constexpr int warp_columns = Columns/TokenWarps, warp_features = Features/RowWarps;
    static constexpr int mmas_tokens = warp_columns/16, mmas_rows = warp_features/8;
    // a feature tile can start partway through a 128-row block of weight scales
    static constexpr int scale_tiles = (Features + 127 - std::gcd(Features, 128) + 128)/128;

    static_assert(Step == 128 || Step == 256, "the K step of a tile is 128 or 256 values");
    static_assert(Stages >= 2, "a pipeline needs two stages");
    static_assert(warp_columns % 16 == 0 && warp_features % (Gate ? 16 : 8) == 0, "whole MMAs per warp");
    static_assert(128 % Features == 0, "a feature tile must not cross a 128-row block of weight scales");
};

template <class S>
struct alignas(128) tile_t {
    alignas(128) uint8_t input[S::stages][S::columns*S::code_bytes];
    alignas(128) uint8_t weights[S::stages][S::branches][S::features*S::code_bytes];
    alignas(128) unsigned input_scales[S::gather_input ? 1 : S::stages][S::gather_input ? 1 : S::columns][4];
    alignas(128) unsigned weight_scales[S::stages][S::branches][S::scale_tiles][S::scale_box_bytes/4];
    uint64_t full[S::stages], empty[S::stages];
    int gather_tokens[S::gather_input ? S::columns : 1];
};

// per column of the running job. Gate: a = the input scale of the token. Down: the token, a = coefficient / quantum,
// b = quantum.
template <class S>
struct dest_t {
    int   tokens[S::gate ? 1 : S::columns];
    float a[S::columns];
    float b[S::gate ? 1 : S::columns];
};

// the routes of a batch, grouped by expert (see localai_ext_moe_route_ref in localai-ext-moe-layout.h)
struct groups_t {
    int * counts;      // [n_expert]
    int * offsets;     // [n_expert + 1]
    int * cursors;     // [n_expert]
    int * job_experts; // [jobs cap]
    int * job_columns; // [jobs cap]
    int * jobs;        // [1] the number of jobs
    int * assignments; // [tokens*top_k] packed -> token*top_k + slot
};

struct args_t {
    groups_t g;
    int k;               // values of one input column: n_embd for the gate, n_ff for the down kernel
    int rows;            // rows of one weight branch: n_ff for the gate, n_embd for the down kernel
    int steps;           // k / step_k
    int top_k;
    int in_scale_stride; // bytes of one row of the scale plane of the input: k/16
    int bank_rows;       // rows of one expert in the weight planes (all branches)
    int out_stride;      // values of one column of `out`
    const uint8_t * token_scales; // gate: the scale plane of the input, read directly
    const float * col_a;   // gate: [tokens] input scale of the token; down: [assignments] coefficient of the packed column
    const float * col_b;   // down: [2*tokens] quantum of the token and its reciprocal
    const float * scale_a; // per expert, null for 1: gate rows (gate kernel), unused (down kernel: folded into col_a)
    const float * scale_b; // per expert, null for 1: up rows
    int scale_a_n, scale_b_n; // number of values of the scales: 1 or n_expert
    float * out;         // gate: [assignments, out_stride] hidden columns; down: [tokens, out_stride], zero before the launch
    // gate, when the kernel quantises the hidden columns itself (h_codes != null, `out` is then unused): the planes the
    // down kernel reads, and per column one exponent for every warp_features rows (see emit_hidden_fp4)
    uint8_t * h_codes;   // [assignments][rows/2]
    uint8_t * h_scales;  // [assignments][rows/16]
    int8_t  * h_exp;     // [assignments][rows/warp_features]
    // gate kernel with Act 1: the soft cap of the squared ReLU (act_softcap 0: none)
    float act_scale, act_cap;
    int   act_softcap;
};

struct job_t {
    int expert, relative, packed, columns, row_begin;
};

// ---- routing: histogram, scan and pack (derived from NInfer grouping.cuh and h2048_i512_e256_k8.cu) ----

#define LOCALAI_EXT_MOE_HIST_ASSIGNMENTS 256
#define LOCALAI_EXT_MOE_MAX_EXPERTS      1024

static __device__ __forceinline__ int route_id(const int * ids, const int ids_stride, const int top_k, const int a) {
    return ids[(int64_t) (a/top_k)*ids_stride + a % top_k];
}

// one block of n_expert threads: the inclusive scan of `value` over the threads
static __device__ int inclusive_expert_scan(int value, int * totals) {
    const int lane = threadIdx.x & 31, warp = threadIdx.x/32;
#pragma unroll
    for (int delta = 1; delta < 32; delta *= 2) {
        const int carry = __shfl_up_sync(0xffffffff, value, delta);
        if (lane >= delta) {
            value += carry;
        }
    }
    if (lane == 31) {
        totals[warp] = value;
    }
    __syncthreads();
    for (int w = 0; w < warp; ++w) {
        value += totals[w];
    }
    __syncthreads();
    return value;
}

// grid: one block per LOCALAI_EXT_MOE_HIST_ASSIGNMENTS assignments, n_expert threads
static __global__ void count_routes(const int * ids, const int ids_stride, const int top_k, int * histograms, const int assignments) {
    __shared__ int counts[LOCALAI_EXT_MOE_MAX_EXPERTS];
    const int n_expert = blockDim.x;
    const int tid = threadIdx.x, begin = blockIdx.x*LOCALAI_EXT_MOE_HIST_ASSIGNMENTS;
    counts[tid] = 0;
    __syncthreads();
    for (int a = begin + tid; a < min(begin + LOCALAI_EXT_MOE_HIST_ASSIGNMENTS, assignments); a += n_expert) {
        const int e = route_id(ids, ids_stride, top_k, a);
        if (e >= 0 && e < n_expert) {
            atomicAdd(counts + e, 1);
        }
    }
    __syncthreads();
    histograms[blockIdx.x*n_expert + tid] = counts[tid];
}

// one block of n_expert threads: the counts, the offsets and the job list
// histograms[i][expert] becomes the number of assignments of the expert in the tiles before tile i
static __global__ void scan_routes(const groups_t g, int * histograms, const int tiles, const int columns) {
    __shared__ int scan[LOCALAI_EXT_MOE_MAX_EXPERTS/32];
    const int n_expert = blockDim.x;
    const int expert   = threadIdx.x;
    int count = 0;
    for (int i = 0; i < tiles; ++i) {
        const int c = histograms[i*n_expert + expert];
        histograms[i*n_expert + expert] = count;
        count += c;
    }
    g.counts[expert] = count;
    const int end = inclusive_expert_scan(count, scan);
    g.offsets[expert] = g.cursors[expert] = end - count;
    if (expert == n_expert - 1) {
        g.offsets[n_expert] = end;
    }
    const int jobs    = (count + columns - 1)/columns;
    const int end_job = inclusive_expert_scan(jobs, scan);
    for (int j = 0; j < jobs; ++j) {
        g.job_experts[end_job - jobs + j] = expert;
        g.job_columns[end_job - jobs + j] = j*columns;
    }
    if (expert == n_expert - 1) {
        *g.jobs = end_job;
    }
}

// one block of n_expert threads: a second job list of `columns` assignments a job, from the counts of scan_routes (an
// up tile whose column count is not the one of the first list writes its own list into the job arrays of g)
static __global__ void build_jobs(const groups_t g, const int columns) {
    __shared__ int scan[LOCALAI_EXT_MOE_MAX_EXPERTS/32];
    const int n_expert = blockDim.x;
    const int expert   = threadIdx.x;
    const int count    = g.counts[expert];
    const int jobs     = (count + columns - 1)/columns;
    const int end_job  = inclusive_expert_scan(jobs, scan);
    for (int j = 0; j < jobs; ++j) {
        g.job_experts[end_job - jobs + j] = expert;
        g.job_columns[end_job - jobs + j] = j*columns;
    }
    if (expert == n_expert - 1) {
        *g.jobs = end_job;
    }
}

// One thread per assignment. The assignments of an expert keep their order: the place of an assignment is the number of
// assignments of its expert in the tiles before (histograms, after scan_routes) plus the ones before it in its tile.
// No atomic: the packed list is the same in every run.
static __global__ void pack_routes(const int * ids, const int ids_stride, const int top_k, const int n_expert, const groups_t g,
        const int * histograms, const int assignments) {
    const int a = blockIdx.x*blockDim.x + threadIdx.x;
    if (a >= assignments) {
        return;
    }
    const int e = route_id(ids, ids_stride, top_k, a);
    if (e >= 0 && e < n_expert) {
        const int tile = a/LOCALAI_EXT_MOE_HIST_ASSIGNMENTS;
        int rank = histograms[tile*n_expert + e];
        for (int b = tile*LOCALAI_EXT_MOE_HIST_ASSIGNMENTS; b < a; ++b) {
            rank += route_id(ids, ids_stride, top_k, b) == e;
        }
        g.assignments[g.offsets[e] + rank] = a;
    }
}

// ---- the tensor-core kernel (derived from NInfer tma.cuh) ----

#if defined(BLACKWELL_MMA_AVAILABLE)

static __device__ __forceinline__ unsigned smem_addr(const void * ptr) {
    return static_cast<unsigned>(__cvta_generic_to_shared(ptr));
}

static __device__ __forceinline__ void ldmatrix_x2(unsigned & r0, unsigned & r1, unsigned addr) {
    asm volatile("ldmatrix.sync.aligned.m8n8.x2.shared.b16 {%0,%1}, [%2];\n" : "=r"(r0), "=r"(r1) : "r"(addr));
}

static __device__ __forceinline__ void ldmatrix_x4(unsigned & r0, unsigned & r1, unsigned & r2, unsigned & r3, unsigned addr) {
    asm volatile("ldmatrix.sync.aligned.m8n8.x4.shared.b16 {%0,%1,%2,%3}, [%4];\n"
                 : "=r"(r0), "=r"(r1), "=r"(r2), "=r"(r3)
                 : "r"(addr));
}

static __device__ __forceinline__ void mma_nvfp4_e4m3(float & c0, float & c1, float & c2, float & c3,
        unsigned a0, unsigned a1, unsigned a2, unsigned a3, unsigned b0, unsigned b1, unsigned sfa, unsigned sfb) {
    constexpr unsigned short scale_block_id  = 0;
    constexpr unsigned short scale_thread_id = 0;
    asm volatile("mma.sync.aligned.kind::mxf4nvf4.block_scale.scale_vec::4X."
                 "m16n8k64.row.col.f32.e2m1.e2m1.f32.ue4m3 "
                 "{%0,%1,%2,%3}, "
                 "{%4,%5,%6,%7}, "
                 "{%8,%9}, "
                 "{%0,%1,%2,%3}, "
                 "{%10}, "
                 "{%11,%12}, "
                 "{%13}, "
                 "{%14,%15};\n"
                 : "+f"(c0), "+f"(c1), "+f"(c2), "+f"(c3)
                 : "r"(a0), "r"(a1), "r"(a2), "r"(a3), "r"(b0), "r"(b1), "r"(sfa),
                   "h"(scale_block_id), "h"(scale_thread_id), "r"(sfb), "h"(scale_block_id),
                   "h"(scale_thread_id));
}

static __device__ __forceinline__ void cta_mbarrier_init(uint64_t * barrier, uint32_t arrivals) {
    asm volatile("mbarrier.init.shared::cta.b64 [%0], %1;" : : "r"(smem_addr(barrier)), "r"(arrivals) : "memory");
}

static __device__ __forceinline__ void cta_mbarrier_wait(uint64_t * barrier, uint32_t phase) {
    constexpr uint32_t suspend_ticks = 0x989680;
    asm volatile("{\n"
                 ".reg .pred done;\n"
                 "wait_loop_%=: \n"
                 "mbarrier.try_wait.parity.shared::cta.b64 done, [%0], %1, %2;\n"
                 "@done bra wait_done_%=;\n"
                 "bra wait_loop_%=;\n"
                 "wait_done_%=: \n"
                 "}\n"
                 :
                 : "r"(smem_addr(barrier)), "r"(phase), "r"(suspend_ticks)
                 : "memory");
}

static __device__ __forceinline__ void cta_mbarrier_arrive(uint64_t * barrier) {
    asm volatile("mbarrier.arrive.shared::cta.b64 _, [%0];" : : "r"(smem_addr(barrier)) : "memory");
}

static __device__ __forceinline__ void cta_mbarrier_arrive_expect_tx(uint64_t * barrier, uint32_t bytes) {
    asm volatile("mbarrier.arrive.expect_tx.shared::cta.b64 _, [%0], %1;" : : "r"(smem_addr(barrier)), "r"(bytes) : "memory");
}

static __device__ __forceinline__ void cta_mbarrier_fence_init() {
    asm volatile("fence.mbarrier_init.release.cluster;" : : : "memory");
}

// the caller owns the geometry of the tensor map, the shared layout and the byte count of the barrier
static __device__ __forceinline__ void tma_load_2d(void * destination, const CUtensorMap * map, int c0, int c1, uint64_t * barrier) {
    asm volatile("cp.async.bulk.tensor.2d.shared::cta.global.tile.mbarrier::complete_tx::bytes "
                 "[%0], [%1, {%2, %3}], [%4];"
                 :
                 : "r"(smem_addr(destination)), "l"(map), "r"(c0), "r"(c1), "r"(smem_addr(barrier))
                 : "memory");
}

static __device__ __forceinline__ void tma_load_2d_gather4(void * destination, const CUtensorMap * map, int column,
        int row0, int row1, int row2, int row3, uint64_t * barrier) {
    asm volatile("cp.async.bulk.tensor.2d.shared::cta.global.tile::gather4."
                 "mbarrier::complete_tx::bytes [%0], [%1, {%2, %3, %4, %5, %6}], [%7];"
                 :
                 : "r"(smem_addr(destination)), "l"(map), "r"(column), "r"(row0), "r"(row1), "r"(row2), "r"(row3),
                   "r"(smem_addr(barrier))
                 : "memory");
}

static __device__ __forceinline__ void add_output(float * destination, float x, float y, float z, float w) {
    asm volatile("red.global.add.v4.f32 [%0], {%1,%2,%3,%4};" : : "l"(destination), "f"(x), "f"(y), "f"(z), "f"(w) : "memory");
}

// the address of byte `column` (a multiple of 16) of row `row` of a code tile that the TMA wrote with its swizzle
template <class S>
static __device__ __forceinline__ int swizzle(int row, int column) {
    if constexpr (S::step_k == 128) {
        return row*64 + (((column/16) ^ ((row/2) & 3))*16);
    } else {
        return row*128 + (((column/16) ^ (row & 7))*16);
    }
}

template <class S>
static __device__ void produce(tile_t<S> & tile, const maps_t & maps, const args_t & A, const job_t & job, int epoch) {
    constexpr int bytes = (S::columns + S::branches*S::features)*S::code_bytes + S::branches*S::scale_tiles*S::scale_box_bytes;
    const int code_row  = job.expert*A.bank_rows;
    const int scale_row = job.expert*(A.bank_rows*(A.k/64)/4); // lines of 16 bytes of one expert: bank_rows*k/256
    if constexpr (S::gather_input) {
        for (int c = 0; c < S::columns; ++c) {
            tile.gather_tokens[c] = c < job.columns ? A.g.assignments[job.packed + c]/A.top_k : -1;
        }
    }
#pragma unroll 1
    for (int kt = 0; kt < A.steps; ++kt) {
        const int step       = epoch*A.steps + kt;
        const int stage      = step % S::stages;
        const int scale_slot = (step/S::scale_pack_steps) % S::stages;
        const int phase      = 1 ^ ((step/S::stages) & 1);
        cta_mbarrier_wait(&tile.empty[stage], phase);
        const bool read_scales = !S::gather_input && (kt % S::scale_pack_steps == 0);
        uint64_t * full        = &tile.full[stage];
        cta_mbarrier_arrive_expect_tx(full, bytes + (read_scales ? S::columns*16 : 0));
        if constexpr (S::gather_input) {
#pragma unroll 4
            for (int c = 0; c < S::columns; c += 4) {
                tma_load_2d_gather4(tile.input[stage] + c*S::code_bytes, &maps.codes, kt*S::code_bytes,
                        tile.gather_tokens[c], tile.gather_tokens[c + 1], tile.gather_tokens[c + 2], tile.gather_tokens[c + 3], full);
            }
        } else {
            tma_load_2d(tile.input[stage], &maps.codes, kt*S::code_bytes, job.packed, full);
        }
#pragma unroll
        for (int b = 0; b < S::branches; ++b) {
            const int row = job.row_begin + b*A.rows;
            tma_load_2d(tile.weights[stage][b], &maps.weights, kt*S::code_bytes, code_row + row, full);
#pragma unroll
            for (int m = 0; m < S::scale_tiles; ++m) {
                const int scale = ((row/128 + m)*(A.k/64) + kt*S::scale_step)*32;
                tma_load_2d(tile.weight_scales[stage][b][m], &maps.weight_scales, 0, scale_row + scale, full);
            }
        }
        // each input scale load represents 256 values. For the K128 schedule, its next write is two stage cycles
        // later and cannot overtake the odd reader.
        if (read_scales) {
            tma_load_2d(tile.input_scales[scale_slot], &maps.input_scales, (kt/S::scale_pack_steps)*16, job.packed, full);
        }
    }
}

template <class S>
static __device__ void consume(tile_t<S> & tile, const args_t & A, const job_t & job, int lane, int warp,
        float (&acc)[S::mmas_tokens][S::branches][S::mmas_rows][4], int epoch) {
    const int warp_m = warp/S::row_warps, warp_n = warp % S::row_warps;
    const int a_row  = (lane & 7) + (((lane >> 3) & 1)*8);
    const int a_byte = (lane >> 4)*16;
    const int b_row = lane & 7, b_byte = ((lane >> 3) & 1)*16;
    const int a_scale_row  = ((lane & 1)*8) + (lane >> 2);
    const int b_scale_row  = lane >> 2;
    const int column_begin = warp_m*S::warp_columns;
    const int columns      = job.columns;
    const int row_begin    = job.row_begin;
    int my_tok[S::gather_input ? S::mmas_tokens : 1];
    if constexpr (S::gather_input) {
        if (column_begin < columns) {
#pragma unroll
            for (int m = 0; m < S::mmas_tokens; ++m) {
                const int col = column_begin + m*16 + a_scale_row;
                my_tok[m]     = col < columns ? A.g.assignments[job.packed + col]/A.top_k : -1;
            }
        }
    }
    // gather: the 16 scale bytes of 256 values of a token, read from the plane (in_scale_stride is a multiple of 16)
    uint4 ax_pack[S::gather_input ? S::mmas_tokens : 1]{};
#pragma unroll 1
    for (int kt = 0; kt < A.steps; ++kt) {
        const int step       = epoch*A.steps + kt;
        const int stage      = step % S::stages;
        const int scale_slot = (step/S::scale_pack_steps) % S::stages;
        if constexpr (S::gather_input) {
            if (column_begin < columns && (kt % S::scale_pack_steps == 0)) {
#pragma unroll
                for (int m = 0; m < S::mmas_tokens; ++m) {
                    const int tok = my_tok[m];
                    ax_pack[m]    = tok >= 0 ?
                        *reinterpret_cast<const uint4 *>(A.token_scales + (int64_t) tok*A.in_scale_stride + (kt/S::scale_pack_steps)*16) :
                        make_uint4(0, 0, 0, 0);
                }
            }
        }
        cta_mbarrier_wait(&tile.full[stage], (step/S::stages) & 1);
        if (column_begin >= columns) {
            if (!lane) {
                cta_mbarrier_arrive(&tile.empty[stage]);
            }
            continue;
        }
#pragma unroll
        for (int half = 0; half < S::scale_step; ++half) {
            unsigned a[S::mmas_tokens][4], ax[S::mmas_tokens];
#pragma unroll
            for (int m = 0; m < S::mmas_tokens; ++m) {
                const int base = column_begin + m*16;
                if (base >= columns) {
                    continue;
                }
                const uint8_t * ptr = tile.input[stage] + swizzle<S>(base + a_row, half*32 + a_byte);
                ldmatrix_x4(a[m][0], a[m][1], a[m][2], a[m][3], smem_addr(ptr));
                if constexpr (S::gather_input) {
                    const int slot = (kt % S::scale_pack_steps)*S::scale_step + half;
                    ax[m]          = slot == 0 ? ax_pack[m].x : slot == 1 ? ax_pack[m].y : slot == 2 ? ax_pack[m].z : ax_pack[m].w;
                } else {
                    ax[m] = tile.input_scales[scale_slot][base + a_scale_row][(kt % S::scale_pack_steps)*S::scale_step + half];
                }
            }
#pragma unroll
            for (int b = 0; b < S::branches; ++b) {
                const auto load_weight = [&](int n) {
                    uint3 fragment;
                    const int base = warp_n*S::warp_features + n*8;
                    const uint8_t * ptr = tile.weights[stage][b] + swizzle<S>(base + b_row, half*32 + b_byte);
                    ldmatrix_x2(fragment.x, fragment.y, smem_addr(ptr));
                    const int row   = (row_begin & 127) + base + b_scale_row;
                    const int index = (half*32 + (row & 31))*4 + ((row & 127)/32);
                    fragment.z      = tile.weight_scales[stage][b][row/128][index];
                    return fragment;
                };
                uint3 weight = load_weight(0);
#pragma unroll
                for (int n = 0; n < S::mmas_rows; ++n) {
                    const uint3 current = weight;
                    if (n + 1 < S::mmas_rows) {
                        weight = load_weight(n + 1);
                    }
#pragma unroll
                    for (int m = 0; m < S::mmas_tokens; ++m) {
                        if (column_begin + m*16 >= columns) {
                            continue;
                        }
                        float (&d)[4] = acc[m][b][n];
                        mma_nvfp4_e4m3(d[0], d[1], d[2], d[3], a[m][0], a[m][1], a[m][2], a[m][3], current.x, current.y, ax[m], current.z);
                    }
                }
            }
        }
        __syncwarp();
        if (!lane) {
            cta_mbarrier_arrive(&tile.empty[stage]);
        }
    }
}

template <class S>
static __device__ __forceinline__ job_t get_job(const args_t & A, int task) {
    const int row_tiles = A.rows/S::features;
    const int n_jobs    = *A.g.jobs;
    const int j = S::row_major_down ? task % n_jobs : task/row_tiles;
    const int e = A.g.job_experts[j], count = A.g.counts[e];
    int relative = A.g.job_columns[j], row = S::row_major_down ? task/n_jobs : task % row_tiles;
    if constexpr (!S::row_major_down) {
        // within an expert, let adjacent work share a weight row tile
        const int grouped_tiles = (count + S::columns - 1)/S::columns;
        const int index         = (relative/S::columns)*row_tiles + row;
        row                     = index/grouped_tiles;
        relative                = index % grouped_tiles*S::columns;
    }
    return { e, relative, A.g.offsets[e] + relative, min(S::columns, count - relative), row*S::features };
}

static __device__ __forceinline__ float expert_scale(const float * scale, const int n, const int expert) {
    return scale == nullptr ? 1.0f : scale[n == 1 ? 0 : expert];
}

// value i of the fragment n of tile m of the hidden column: Act 0 silu(gate) * up with the expression of the upstream SiLU
// (unary.cuh) and the product of the split SwiGLU; Act 1 the squared ReLU, with the expressions of the upstream nodes
// (scale, tanh, scale, relu, sqr), as localai.moe.down has them
template <class S>
static __device__ __forceinline__ float hidden_value(const float (&acc)[S::mmas_tokens][S::branches][S::mmas_rows][4], const int m, const int n,
        const int i, const float fg, const float fu, const args_t & A) {
    if constexpr (S::act == 0) {
        const float g = acc[m][0][n][i]*fg, u = acc[m][S::branches - 1][n][i]*fu;
        return g/(1.0f + expf(-g))*u;
    } else {
        GGML_UNUSED(fg);
        const float u = acc[m][0][n][i]*fu;
        const float r = fmaxf(A.act_softcap ? tanhf(A.act_scale*u)*A.act_cap : u, 0.0f);
        return r*r;
    }
}

// the gate kernel: h = silu(gate) * up, as FP32 columns [packed assignment][n_ff]
template <class S>
static __device__ __forceinline__ void emit_hidden(const job_t job, const args_t & A, const dest_t<S> & dest, int lane, int warp,
        const float (&acc)[S::mmas_tokens][S::branches][S::mmas_rows][4]) {
    const int warp_column = (warp/S::row_warps)*S::warp_columns + lane/4;
    const int warp_row    = job.row_begin + (warp % S::row_warps)*S::warp_features;
    if ((warp/S::row_warps)*S::warp_columns >= job.columns) {
        return;
    }
    const float scale_gate = expert_scale(A.scale_a, A.scale_a_n, job.expert);
    const float scale_up   = expert_scale(A.scale_b, A.scale_b_n, job.expert);
#pragma unroll
    for (int m = 0; m < S::mmas_tokens; ++m) {
#pragma unroll
        for (int p = 0; p < 2; ++p) {
            const int   column = warp_column + m*16 + p*8;
            const bool  live   = column < job.columns;
            const float in     = live ? dest.a[column] : 0.0f;
            const float fg     = in*scale_gate;
            const float fu     = in*scale_up;
            float * col        = A.out + (int64_t) (job.packed + column)*A.out_stride;
#pragma unroll
            for (int n = 0; n < S::mmas_rows; ++n) {
                const float x = hidden_value<S>(acc, m, n, 2*p, fg, fu, A);
                const float y = hidden_value<S>(acc, m, n, 2*p + 1, fg, fu, A);
                const int row = warp_row + n*8 + (lane & 3)*2;
                const float z = __shfl_xor_sync(0xffffffff, x, 1);
                const float w = __shfl_xor_sync(0xffffffff, y, 1);
                if (live && !(lane & 1)) {
                    *reinterpret_cast<float4 *>(col + row) = make_float4(x, y, z, w);
                }
            }
        }
    }
}

#define LOCALAI_EXT_MOE_NO_EXP (-128) // h_exp of a piece of a column with no value to store

// The gate kernel when it also quantises h = silu(gate) * up to NVFP4, in place of a pass over FP32 columns. A warp holds
// warp_features rows of 32 columns, and the four lanes of a column hold whole groups of 16 rows, so a group needs no other
// warp. What a warp cannot know is the largest value of the whole column, which the scale of a column comes from. It takes
// a power of two from the largest value of its own piece of the column and stores the exponent; a pass over the scale
// bytes then moves every piece to the largest exponent of its column (finish_hidden in the node), which is exact for a
// power of two. The search of the E4M3 scale of a group is the one of the quantiser of the inputs (5 codes around the
// code of the largest value, least squared error), done by the four lanes together.
template <class S>
static __device__ __forceinline__ void emit_hidden_fp4(const job_t job, const args_t & A, const dest_t<S> & dest, int lane, int warp,
        const float (&acc)[S::mmas_tokens][S::branches][S::mmas_rows][4]) {
    static_assert(S::mmas_rows % 2 == 0, "whole groups of 16 rows per warp");
    const int warp_column = (warp/S::row_warps)*S::warp_columns + lane/4;
    const int warp_row    = job.row_begin + (warp % S::row_warps)*S::warp_features;
    if ((warp/S::row_warps)*S::warp_columns >= job.columns) {
        return;
    }
    const float scale_gate = expert_scale(A.scale_a, A.scale_a_n, job.expert);
    const float scale_up   = expert_scale(A.scale_b, A.scale_b_n, job.expert);
    const int   quad       = lane & 3;
    static constexpr int test_offsets[5] = { 0, -1, 1, -2, 2 };
#pragma unroll
    for (int m = 0; m < S::mmas_tokens; ++m) {
#pragma unroll
        for (int p = 0; p < 2; ++p) {
            const int   column = warp_column + m*16 + p*8;
            const bool  live   = column < job.columns;
            const float in     = live ? dest.a[column] : 0.0f;
            const float fg     = in*scale_gate;
            const float fu     = in*scale_up;
            // this lane: the rows n*8 + quad*2 and the next one
            float h[S::mmas_rows][2];
            float amax = 0.0f;
#pragma unroll
            for (int n = 0; n < S::mmas_rows; ++n) {
                h[n][0] = hidden_value<S>(acc, m, n, 2*p, fg, fu, A);
                h[n][1] = hidden_value<S>(acc, m, n, 2*p + 1, fg, fu, A);
                amax    = fmaxf(amax, fmaxf(fabsf(h[n][0]), fabsf(h[n][1])));
            }
            amax = fmaxf(amax, __shfl_xor_sync(0xffffffff, amax, 1));
            amax = fmaxf(amax, __shfl_xor_sync(0xffffffff, amax, 2));
            // 2^e is the smallest power of two that is at least amax / (6*448): the largest group of the piece gets a
            // scale in the top binade of E4M3
            const bool some = amax > 1e-30f && amax < 1e30f;
            int e = 0;
            if (some) {
                (void) frexpf(amax/(6.0f*448.0f), &e);
            }
            const float inv_piece = some ? ldexpf(1.0f, -e) : 0.0f;
            const int64_t col     = job.packed + column;
#pragma unroll
            for (int j = 0; j < S::mmas_rows/2; ++j) {
                // the values 2*quad, 2*quad + 1, 8 + 2*quad and 9 + 2*quad of the group
                const float v0 = h[2*j][0]*inv_piece,     v1 = h[2*j][1]*inv_piece;
                const float v2 = h[2*j + 1][0]*inv_piece, v3 = h[2*j + 1][1]*inv_piece;
                float amax_sub = fmaxf(fmaxf(fabsf(v0), fabsf(v1)), fmaxf(fabsf(v2), fabsf(v3)));
                amax_sub = fmaxf(amax_sub, __shfl_xor_sync(0xffffffff, amax_sub, 1));
                amax_sub = fmaxf(amax_sub, __shfl_xor_sync(0xffffffff, amax_sub, 2));
                const int first_fp8_code = (int) ggml_cuda_fp32_to_ue4m3(amax_sub/6.0f);
                uint8_t fp8_code       = (uint8_t) first_fp8_code;
                float   subblock_scale = ggml_cuda_ue4m3_to_fp32(fp8_code);
                bool  valid[5];
                float test_scale[5];
                float err[5];
#pragma unroll
                for (int c = 0; c < 5; ++c) {
                    const int test_code = first_fp8_code + test_offsets[c];
                    valid[c]      = c == 0 || (test_code >= 0 && test_code <= 0x7e);
                    test_scale[c] = ggml_cuda_ue4m3_to_fp32((uint8_t) (valid[c] ? test_code : first_fp8_code));
                    const float test_inv_scale = test_scale[c] > 0.0f ? 0.5f/test_scale[c] : 0.0f;
                    const float scale_dequant  = 2.0f*test_scale[c];
                    const __nv_fp4x4_e2m1 q(make_float4(v0*test_inv_scale, v1*test_inv_scale, v2*test_inv_scale, v3*test_inv_scale));
                    const __nv_fp4x4_storage_t q_storage = q.__x;
                    const __nv_fp4x2_storage_t q_lo = static_cast<__nv_fp4x2_storage_t>(q_storage);
                    const __nv_fp4x2_storage_t q_hi = static_cast<__nv_fp4x2_storage_t>(q_storage >> 8U);
                    const float2 dq_lo = __half22float2(static_cast<__half2>(__nv_cvt_fp4x2_to_halfraw2(q_lo, __NV_E2M1)));
                    const float2 dq_hi = __half22float2(static_cast<__half2>(__nv_cvt_fp4x2_to_halfraw2(q_hi, __NV_E2M1)));
                    const float err0 = fabsf(v0) - fabsf(dq_lo.x)*scale_dequant;
                    const float err1 = fabsf(v1) - fabsf(dq_lo.y)*scale_dequant;
                    const float err2 = fabsf(v2) - fabsf(dq_hi.x)*scale_dequant;
                    const float err3 = fabsf(v3) - fabsf(dq_hi.y)*scale_dequant;
                    float sum = err0*err0;
                    sum = fmaf(err1, err1, sum);
                    sum = fmaf(err2, err2, sum);
                    sum = fmaf(err3, err3, sum);
                    // the same value in the four lanes: (a + b) + (c + d) whatever the lane
                    sum += __shfl_xor_sync(0xffffffff, sum, 1);
                    sum += __shfl_xor_sync(0xffffffff, sum, 2);
                    err[c] = sum;
                }
                float best_err = err[0];
#pragma unroll
                for (int c = 1; c < 5; ++c) {
                    if (valid[c] && err[c] < best_err) {
                        best_err       = err[c];
                        fp8_code       = (uint8_t) (first_fp8_code + test_offsets[c]);
                        subblock_scale = test_scale[c];
                    }
                }
                const float inv_scale = subblock_scale > 0.0f ? 0.5f/subblock_scale : 0.0f;
                const __nv_fp4x4_e2m1 q(make_float4(v0*inv_scale, v1*inv_scale, v2*inv_scale, v3*inv_scale));
                const uint32_t two = (uint32_t) (uint16_t) q.__x;
                // byte p of a group holds its values 2p and 2p + 1
                uint32_t lo = (two & 0xffu) << (8*quad), hi = (two >> 8) << (8*quad);
                lo |= __shfl_xor_sync(0xffffffff, lo, 1);
                lo |= __shfl_xor_sync(0xffffffff, lo, 2);
                hi |= __shfl_xor_sync(0xffffffff, hi, 1);
                hi |= __shfl_xor_sync(0xffffffff, hi, 2);
                if (live && quad == 0) {
                    const int group = warp_row/16 + j;
                    *reinterpret_cast<uint2 *>(A.h_codes + col*(A.rows/2) + group*8) = make_uint2(lo, hi);
                    A.h_scales[col*(A.rows/16) + group] = fp8_code;
                }
            }
            if (live && quad == 0) {
                A.h_exp[col*(A.rows/S::warp_features) + warp_row/S::warp_features] = (int8_t) (some ? e : LOCALAI_EXT_MOE_NO_EXP);
            }
        }
    }
}

// The down kernel: out[token] += round(acc * coefficient) with the round to a multiple of the quantum of the token.
// One warp stages an 8- or 16-token fragment at a time in the shared memory behind the tile.
template <class S>
static __device__ __forceinline__ void emit_coalesced(const job_t job, const args_t & A, const dest_t<S> & dest, float * scratch,
        int lane, int warp, const float (&acc)[S::mmas_tokens][1][S::mmas_rows][4]) {
    constexpr int rows    = S::warp_features;
    constexpr int stride  = rows + 4;
    constexpr int entries = S::epilogue_columns*stride;
    const int first_col = (warp/S::row_warps)*S::warp_columns;
    const int first_row = job.row_begin + (warp % S::row_warps)*rows;
    if (first_col >= job.columns) {
        return;
    }
    float * tile = scratch + warp*entries;
    if constexpr (S::epilogue_columns == 8) {
#pragma unroll
        for (int m = 0; m < S::mmas_tokens; ++m) {
            const int base = first_col + m*16;
#pragma unroll
            for (int p = 0; p < 2; ++p) {
                const int   fragment_col = lane/4;
                const int   col          = base + p*8 + fragment_col;
                const bool  live         = col < job.columns;
                const float wq           = live ? dest.a[col] : 0.0f;
                const float q            = live ? dest.b[col] : 0.0f;
#pragma unroll
                for (int n = 0; n < S::mmas_rows; ++n) {
                    const float x = acc[m][0][n][p*2], y = acc[m][0][n][p*2 + 1];
                    *reinterpret_cast<float2 *>(tile + fragment_col*stride + n*8 + (lane & 3)*2) =
                        make_float2((float) __float2int_rn(x*wq)*q, (float) __float2int_rn(y*wq)*q);
                }
                __syncwarp();
#pragma unroll
                for (int index = lane; index < 8*(rows/4); index += 32) {
                    const int local_col = index/(rows/4), row = (index % (rows/4))*4;
                    const int out_col   = base + p*8 + local_col;
                    if (out_col < job.columns) {
                        const float4 value = *reinterpret_cast<const float4 *>(tile + local_col*stride + row);
                        const int    token = dest.tokens[out_col];
                        add_output(A.out + (int64_t) token*A.out_stride + first_row + row, value.x, value.y, value.z, value.w);
                    }
                }
                __syncwarp();
            }
        }
    } else {
#pragma unroll
        for (int m = 0; m < S::mmas_tokens; ++m) {
            const int base = first_col + m*16;
#pragma unroll
            for (int p = 0; p < 2; ++p) {
                const int   fragment_col = lane/4 + p*8;
                const int   col          = base + fragment_col;
                const bool  live         = col < job.columns;
                const float wq           = live ? dest.a[col] : 0.0f;
                const float q            = live ? dest.b[col] : 0.0f;
#pragma unroll
                for (int n = 0; n < S::mmas_rows; ++n) {
                    const float x = acc[m][0][n][p*2], y = acc[m][0][n][p*2 + 1];
                    *reinterpret_cast<float2 *>(tile + fragment_col*stride + n*8 + (lane & 3)*2) =
                        make_float2((float) __float2int_rn(x*wq)*q, (float) __float2int_rn(y*wq)*q);
                }
            }
            __syncwarp();
#pragma unroll
            for (int index = lane; index < 16*(rows/4); index += 32) {
                const int local_col = index/(rows/4), row = (index % (rows/4))*4;
                const int col       = base + local_col;
                if (col < job.columns) {
                    const float4 value = *reinterpret_cast<const float4 *>(tile + local_col*stride + row);
                    const int    token = dest.tokens[col];
                    add_output(A.out + (int64_t) token*A.out_stride + first_row + row, value.x, value.y, value.z, value.w);
                }
            }
            __syncwarp();
        }
    }
}

#endif // defined(BLACKWELL_MMA_AVAILABLE)

// bytes of shared memory behind the tile that the epilogue of the down kernel uses
template <class S>
struct epilogue_t {
    static constexpr int bytes = S::gate ? 0 : S::epilogue_columns*(S::warp_features + 4)*S::warps*(int) sizeof(float);
};

// A block takes the tasks blockIdx.x*2, +1, then the same 2 after a full round of the grid, until the list ends.
// A task is one job (at most `columns` assignments of one expert) times one tile of weight rows.
template <class S>
__launch_bounds__(S::threads, S::redistribute_registers ? 1 : S::min_blocks)
static __global__ void kernel(const __grid_constant__ maps_t maps, const __grid_constant__ args_t A) {
#if defined(BLACKWELL_MMA_AVAILABLE)
    const int row_tiles = A.rows/S::features;
    const int tasks     = *A.g.jobs*row_tiles;
    constexpr int chunk = 2;
    const auto task_at  = [=](int item) {
        return (blockIdx.x + item/chunk*gridDim.x)*chunk + item % chunk;
    };
    if (task_at(0) >= tasks) {
        return;
    }
    // the software fragment addresses require a zero-phase TMA swizzle base
    extern __shared__ __align__(S::code_bytes == 64 ? 512 : 1024) uint8_t buffer[];
    tile_t<S> & tile = *reinterpret_cast<tile_t<S> *>(buffer);
    // The kernel has no static shared variable: the buffer then starts at offset 0 of the shared memory, which is a
    // zero phase for any swizzle. With a static variable in front, the base depends on its size and on how much of the
    // alignment request the compiler keeps. The columns of the job live behind the tile and the epilogue.
    constexpr int dest_offset = (int) sizeof(tile_t<S>) + epilogue_t<S>::bytes;
    dest_t<S> & dest = *reinterpret_cast<dest_t<S> *>(buffer + dest_offset);
    if (threadIdx.x == 0) {
#pragma unroll
        for (int stage = 0; stage < S::stages; ++stage) {
            cta_mbarrier_init(&tile.full[stage], 1);
            cta_mbarrier_init(&tile.empty[stage], S::warps);
        }
        cta_mbarrier_fence_init();
    }
    __syncthreads();
    if (threadIdx.x < S::producer_warps*32) {
        if constexpr (S::redistribute_registers) {
            if constexpr (S::gather_input) {
                asm volatile("setmaxnreg.dec.sync.aligned.u32 32;" : : : "memory");
            } else {
                asm volatile("setmaxnreg.dec.sync.aligned.u32 24;" : : : "memory");
            }
        }
        if (threadIdx.x != 0) {
            return;
        }
        int epoch = 0;
        // keep the stage phase across jobs so this warp can fill the next tile as soon as a consumer finishes a
        // stage, including during the epilogue
        for (int i = 0, task; (task = task_at(i)) < tasks; ++i) {
            const job_t job = get_job<S>(A, task);
            produce<S>(tile, maps, A, job, epoch++);
        }
        return;
    }
    if constexpr (S::redistribute_registers) {
        asm volatile("setmaxnreg.inc.sync.aligned.u32 112;" : : : "memory");
    }
    constexpr int consumers = S::warps*32;
    const int lane = threadIdx.x & 31, warp = threadIdx.x/32 - S::producer_warps;
    const int tid  = threadIdx.x - S::producer_warps*32;
    int epoch = 0;
    for (int i = 0, task; (task = task_at(i)) < tasks; ++i) {
        const job_t job = get_job<S>(A, task);
        float acc[S::mmas_tokens][S::branches][S::mmas_rows][4]{};
        for (int col = tid; col < job.columns; col += consumers) {
            const int a     = A.g.assignments[job.packed + col];
            const int token = a/A.top_k;
            if constexpr (S::gate) {
                dest.a[col] = A.col_a[token];
            } else {
                const float2 quantum = reinterpret_cast<const float2 *>(A.col_b)[token];
                dest.tokens[col] = token;
                dest.a[col]      = A.col_a[job.packed + col]*quantum.y;
                dest.b[col]      = quantum.x;
            }
        }
        asm volatile("bar.sync 1, %0;" : : "r"(consumers) : "memory");
        consume<S>(tile, A, job, lane, warp, acc, epoch++);
        if constexpr (S::gate) {
            if (A.h_codes != nullptr) {
                emit_hidden_fp4<S>(job, A, dest, lane, warp, acc);
            } else {
                emit_hidden<S>(job, A, dest, lane, warp, acc);
            }
        } else {
            emit_coalesced<S>(job, A, dest, reinterpret_cast<float *>(buffer + sizeof(tile_t<S>)), lane, warp, acc);
        }
        asm volatile("bar.sync 1, %0;" : : "r"(consumers) : "memory");
    }
#else
    GGML_UNUSED(maps);
    GGML_UNUSED(A);
    NO_DEVICE_CODE;
#endif // defined(BLACKWELL_MMA_AVAILABLE)
}

// a tensor map over a plane of `rows` rows of `columns` bytes, read in boxes of box_columns x box_rows
static inline bool make_map(CUtensorMap & map, const void * storage, uint64_t columns, uint64_t rows, uint32_t box_columns, uint32_t box_rows,
        CUtensorMapSwizzle swizzle_mode, CUtensorMapL2promotion promotion = CU_TENSOR_MAP_L2_PROMOTION_NONE) {
    const uint64_t dimensions[] = { columns, rows };
    const uint64_t strides[]    = { columns };
    const uint32_t box[]        = { box_columns, box_rows };
    const uint32_t steps[]      = { 1, 1 };
    return cuTensorMapEncodeTiled(&map, CU_TENSOR_MAP_DATA_TYPE_UINT8, 2, const_cast<void *>(storage), dimensions, strides, box, steps,
            CU_TENSOR_MAP_INTERLEAVE_NONE, swizzle_mode, promotion, CU_TENSOR_MAP_FLOAT_OOB_FILL_NONE) == CUDA_SUCCESS;
}

// The planes a kernel reads. input: `input_rows` rows of k values (tokens for the gate kernel, packed assignments for the
// down kernel). weights: n_expert*bank_rows rows of k values.
struct planes_t {
    const uint8_t * input_codes;
    const uint8_t * input_scales;
    int64_t         input_rows;
    const uint8_t * weight_codes;
    const uint8_t * weight_scales;
    int64_t         weight_rows;
};

template <class S>
static bool make_maps(maps_t & maps, const planes_t & p, const int k, const CUtensorMapL2promotion promotion) {
    const CUtensorMapSwizzle code_swizzle = S::step_k == 128 ? CU_TENSOR_MAP_SWIZZLE_64B : CU_TENSOR_MAP_SWIZZLE_128B;
    const uint32_t input_box_rows = S::gather_input ? 1u : (uint32_t) S::columns;
    return make_map(maps.codes, p.input_codes, k/2, p.input_rows, S::code_bytes, input_box_rows, code_swizzle) &&
        make_map(maps.weights, p.weight_codes, k/2, p.weight_rows, S::code_bytes, S::features, code_swizzle, promotion) &&
        make_map(maps.input_scales, p.input_scales, k/16, p.input_rows, 16, input_box_rows, CU_TENSOR_MAP_SWIZZLE_NONE) &&
        make_map(maps.weight_scales, p.weight_scales, 16, p.weight_rows*(k/64)/4, 16, S::scale_box_rows, CU_TENSOR_MAP_SWIZZLE_NONE, promotion);
}

template <class S>
static void launch(const maps_t & maps, const args_t & A, const int jobs_cap, const int n_sm, const int blocks_per_sm, cudaStream_t stream) {
    const int shared = (int) sizeof(tile_t<S>) + epilogue_t<S>::bytes + (int) sizeof(dest_t<S>);
    {
        static bool raised[GGML_CUDA_MAX_DEVICES] = { false };
        const int id = ggml_cuda_get_device();
        if (!raised[id]) {
            CUDA_CHECK(cudaFuncSetAttribute(kernel<S>, cudaFuncAttributeMaxDynamicSharedMemorySize, shared));
            raised[id] = true;
        }
    }
    const int tasks  = jobs_cap*(A.rows/S::features);
    const int blocks = std::max(1, std::min((tasks + 1)/2, blocks_per_sm*n_sm));
    kernel<S><<<blocks, S::threads, shared, stream>>>(maps, A);
    CUDA_CHECK(cudaGetLastError());
}

} // namespace localai_ext_moe

#endif // LOCALAI_EXT_MOE_FP4
