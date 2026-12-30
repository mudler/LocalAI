// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The MUL_MAT_ID matmul of a short step over NVFP4 experts (mul_mat_q of mmq.cuh with ids and tiles of 8 columns) with
// persistent blocks that take only the tiles of the experts in use (LLAMA_LOCALAI_EXT_MOE_TILES, see
// core/localai-ext-moe-tiles.h). Included into mmq.cu by a hook line after mmq.cuh, so it is built with the device
// functions of that file.
//
// With few tokens each expert in use has its own tile, and the upstream launch has one block per possible tile: one
// tile slot per (token, expert) pair, times the row tiles of the matrix. A step of 16 tokens with 8 experts each has
// 128 slots, and about 45 to 70 of them hold an expert; the other blocks start, find an empty slot and return. Here a
// fixed number of blocks per streaming multiprocessor stays for the whole launch. Each block finds the slots in use
// (one bit per slot, one ballot per warp) and takes every n-th (expert tile, row tile) pair of that list.
//
// When the activations are FP4, the weights of a tile are copied as they are (36-byte NVFP4 blocks: 32 bytes of
// values, 4 bytes of scales). The upstream loader reads them with plain loads, and a warp waits for each load before
// it starts the next. Here the copies are asynchronous (cp.async, 4 bytes each, 32 consecutive words per warp
// instruction), so a warp starts all the copies of a step and then waits once. Each word goes to the same place of
// the tile as in ggml_cuda_mmq_load_tiles_nvfp4_nvfp4. With other activations the upstream loader runs.
//
// A block also gives the L2 cache a hint for the weights it reads next (the next step of K of its tile, or the first
// step of its next tile), so they arrive while the block multiplies the current step. A hint reads nothing into the
// kernel and changes no value.
//
// Exactness class: EXACT. A block computes a tile with the statements of mul_mat_q_process_tile: the same weight tile
// and the same activation tile in shared memory, the upstream vec_dot for each half of each step of K in the same
// order from a zero sum, and the upstream write-back (scales, GLU, cast). The tiles are those of the upstream tile
// list, so each output value has one writer and the same operands. Only which block computes a tile, and when,
// differs. check-hooks.sh names the upstream lines this file repeats.
//
// The ideas, persistent blocks over a list of the work in use and weights brought ahead of their use (copies that
// do not block the warp, cache hints), are also in the expert kernels of other engines. No code of them is used here.

#pragma once

// localai_ext_cuda_moe_tiles_on (cuda/localai-ext-moe-tiles.cu) and the switch (core/localai-ext-moe-tiles.h)
// come with localai-ext.h, which a hook line includes at the top of mmq.cu. The cp.async helpers come with mmq.cuh.

#if !defined(GGML_USE_HIP) && !defined(GGML_USE_MUSA)

// tile width in columns: with 9 to 32 tokens an expert has 1 to 3 columns on average, and the upstream host picks 8
static constexpr int LOCALAI_EXT_MOE_TILES_J = 8;
// one bit per tile slot in one word per warp: the kernel takes at most this many slots (32 tokens with 8 experts each)
static constexpr int LOCALAI_EXT_MOE_TILES_MAX_SLOTS = 256;
// words of shared memory after the upstream tiles: the bits of the slots in use
static constexpr int LOCALAI_EXT_MOE_TILES_MASK_WORDS = 8;

// blocks per streaming multiprocessor: what the registers and the shared memory of the kernel allow
static constexpr int LOCALAI_EXT_MOE_TILES_BLOCKS_PER_SM = 2;

// 4 bytes from global to shared memory; the addresses must be multiples of 4. The copy does not block the warp.
static __device__ __forceinline__ void localai_ext_moe_tiles_cp4(void * dst_shared, const void * src) {
#ifdef CP_ASYNC_AVAILABLE
    asm volatile("cp.async.ca.shared.global [%0], [%1], 4;" :: "r"(ggml_cuda_cvta_generic_to_shared(dst_shared)), "l"(src));
#else
    GGML_UNUSED_VARS(dst_shared, src);
    NO_DEVICE_CODE;
#endif // CP_ASYNC_AVAILABLE
}

// The weight tile of FP4 activations, as ggml_cuda_mmq_load_tiles_nvfp4_nvfp4 writes it, with asynchronous copies.
// Row i of the tile has sram_stride words: the values of block b at 8*b, its scales at 64 + b. A row of the source
// has blocks_per_iter blocks of 9 words (scales first). A warp takes I/nwarps rows; each instruction copies 32
// consecutive source words.
template <int J, bool has_fusion>
static __device__ __forceinline__ void localai_ext_moe_tiles_load_async(
        const char * __restrict__ x, const char * __restrict__ x_gate, int * __restrict__ x_tile, const int kbx0, const int stride) {
    constexpr ggml_type type      = GGML_TYPE_NVFP4;
    constexpr int warp_size       = ggml_cuda_get_physical_warp_size();
    constexpr int nwarps          = ggml_cuda_mmq_get_nthreads(type, J, false, GGML_PREC_Q4) / warp_size;
    constexpr int I               = ggml_cuda_mmq_get_I(type, J, false, GGML_PREC_Q4);
    constexpr int iter_k          = ggml_cuda_mmq_get_K_vram(type, J, false, GGML_PREC_Q4);
    constexpr int sram_stride     = ggml_cuda_mmq_get_sram_stride(type, J, false, GGML_PREC_Q4);
    constexpr int blocks_per_iter = iter_k / QK_NVFP4;
    constexpr int block_words     = sizeof(block_nvfp4) / sizeof(uint32_t);
    constexpr int row_words       = blocks_per_iter * block_words;
    constexpr int rows_per_warp   = I / nwarps;
    static_assert(sizeof(block_nvfp4) == 36 && offsetof(block_nvfp4, qs) == 4, "block_nvfp4 changed: the copy must follow");
    static_assert(I % nwarps == 0 && (rows_per_warp * row_words) % warp_size == 0, "a warp must copy whole instructions");
    static_assert(blocks_per_iter == 8, "the tile row holds 8 blocks of values and 8 words of scales");

    uint32_t * x_u32 = (uint32_t *) x_tile;

    // not unrolled: the copies do not block, and 36 addresses at once would cost the kernel its second block per SM
#pragma unroll 1
    for (int f0 = 0; f0 < rows_per_warp * row_words; f0 += warp_size) {
        const int f = f0 + threadIdx.x;
        const int i = threadIdx.y * rows_per_warp + f / row_words;
        const int s = f % row_words;  // word of the source row
        const int b = s / block_words; // block
        const int w = s % block_words; // 0: the scales, 1 to 8: the values

        const uint32_t * src = (const uint32_t *) ggml_cuda_mmq_x_row<block_nvfp4, has_fusion>(x, x_gate, kbx0, i, stride) + s;
        uint32_t * dst = x_u32 + i*sram_stride + (w == 0 ? 64 + b : 8*b + w - 1);
        localai_ext_moe_tiles_cp4(dst, src);
    }
}

// L2 hints for the blocks_per_iter NVFP4 blocks at kbx0 of each of the I rows of a tile
template <int J, bool has_fusion, ggml_prec prec_src1>
static __device__ __forceinline__ void localai_ext_moe_tiles_hint(
        const char * __restrict__ x, const char * __restrict__ x_gate, const int kbx0, const int stride) {
#if defined(__CUDA_ARCH__)
    constexpr ggml_type type      = GGML_TYPE_NVFP4;
    constexpr int warp_size       = ggml_cuda_get_physical_warp_size();
    constexpr int nthreads        = ggml_cuda_mmq_get_nthreads(type, J, false, prec_src1);
    constexpr int I               = ggml_cuda_mmq_get_I(type, J, false, prec_src1);
    constexpr int iter_k          = ggml_cuda_mmq_get_K_vram(type, J, false, prec_src1);
    constexpr int row_bytes       = iter_k / QK_NVFP4 * sizeof(block_nvfp4);
    constexpr int line            = 64;
    constexpr int per_row         = (row_bytes + line - 1) / line;
    for (int l = threadIdx.y*warp_size + threadIdx.x; l < I*per_row; l += nthreads) {
        const char * p = (const char *) ggml_cuda_mmq_x_row<block_nvfp4, has_fusion>(x, x_gate, kbx0, l / per_row, stride) + (l % per_row)*line;
        asm volatile("prefetch.global.L2 [%0];" :: "l"(__cvta_generic_to_global(p)));
    }
#else
    GGML_UNUSED_VARS(x, x_gate, kbx0, stride);
#endif
}

// One tile: mul_mat_q_process_tile of mmq.cuh without the fixup, the second activation tile and the direct pack, and
// with the choice of the weight loader (copies: asynchronous copies, FP4 activations only).
template <int J, ggml_prec prec_src1, bool has_fusion, bool copies>
static __device__ __forceinline__ void localai_ext_moe_tiles_process(
        const char * __restrict__ x, const char * __restrict__ x_gate, const int offset_x, const int * __restrict__ y,
        const int * __restrict__ ids_dst, void * __restrict__ dst, const int64_t offset_dst,
        const float * __restrict__ y_scale, const ggml_glu_op glu_op, const float glu_limit,
        const float * __restrict__ x_scale, const float * __restrict__ gate_scale,
        const int stride_row_x, const int ncols_y, const int stride_col_dst,
        const int tile_x_i_max, const int tile_y_j_sup, const int kb0_stop, const ggml_type type_dst,
        const int offset_x_next) {
    constexpr ggml_type type      = GGML_TYPE_NVFP4;
    constexpr bool      fallback  = false;
    constexpr int       warp_size = ggml_cuda_get_physical_warp_size();
    constexpr int       nwarps    = ggml_cuda_mmq_get_nthreads(type, J, fallback, prec_src1) / warp_size;
    constexpr int       qk        = ggml_cuda_type_traits<type>::qk;
    constexpr int       I         = ggml_cuda_mmq_get_I(type, J, fallback, prec_src1);
    constexpr ggml_cuda_mmq_load_tiles_t load_tiles = ggml_cuda_mmq_get_load_tiles<type, J, fallback, prec_src1, has_fusion>();
    constexpr ggml_cuda_mmq_vec_dot_t    vec_dot    = ggml_cuda_mmq_get_vec_dot<type, J, fallback, prec_src1>();
    static_assert(!LOCALAI_MMQ_ASYNC_Y(type), "NVFP4 has one activation tile");

    extern __shared__ int data_mul_mat_q[];
    int * tile_y = data_mul_mat_q + J;
    constexpr int tile_y_stride = GGML_PAD(J*MMQ_TILE_Y_K, nwarps*warp_size);
    int * tile_x = tile_y + tile_y_stride;

#if defined(BLACKWELL_MMA_AVAILABLE)
    constexpr int  ne_block = prec_src1 == GGML_PREC_Q4 ? QK_FP4_MMQ : QK8_1_MMQ;
    constexpr bool raw_copy = prec_src1 == GGML_PREC_Q4; // the weight tile is a copy of the NVFP4 blocks
#else
    constexpr int  ne_block = QK8_1_MMQ;
    constexpr bool raw_copy = false;
#endif // defined(BLACKWELL_MMA_AVAILABLE)

    constexpr int ITER_K          = ggml_cuda_mmq_get_K_vram(type, J, fallback, prec_src1);
    constexpr int blocks_per_iter = ITER_K / qk;

    float sum[J*I / (nwarps*warp_size)] = {0.0f};

    constexpr int sz = sizeof(block_q8_1_mmq) / sizeof(int);

    for (int kb0 = 0; kb0 < kb0_stop; kb0 += blocks_per_iter) {
        if constexpr (copies && raw_copy) {
            localai_ext_moe_tiles_load_async<J, has_fusion>(x, x_gate, tile_x, offset_x + kb0, stride_row_x);
        } else {
            load_tiles(x, x_gate, tile_x, offset_x + kb0, tile_x_i_max, stride_row_x);
        }
        {
            const int * by0 = y + ncols_y * (kb0 * qk / ne_block) * sz;
#pragma unroll
            for (int l0 = 0; l0 < J * MMQ_TILE_Y_K; l0 += nwarps * warp_size) {
                int l = l0 + threadIdx.y*warp_size + threadIdx.x;

                tile_y[l] = by0[l];
            }
        }
        // while this step is multiplied, the L2 cache brings the weights of the next one: the next step of K of this
        // tile, or the first step of the next tile of the block
        if (kb0 + blocks_per_iter < kb0_stop) {
            localai_ext_moe_tiles_hint<J, has_fusion, prec_src1>(x, x_gate, offset_x + kb0 + blocks_per_iter, stride_row_x);
        } else if (offset_x_next >= 0) {
            localai_ext_moe_tiles_hint<J, has_fusion, prec_src1>(x, x_gate, offset_x_next, stride_row_x);
        }
        if constexpr (copies && raw_copy) {
            cp_async_wait_all();
        }

        __syncthreads();

        vec_dot(tile_x, tile_y, sum, 0);

        __syncthreads();

        {
            const int * by0 = y + ncols_y * ((kb0 * qk / ne_block) * sz + sz);
#pragma unroll
            for (int l0 = 0; l0 < J * MMQ_TILE_Y_K; l0 += nwarps * warp_size) {
                int l = l0 + threadIdx.y*warp_size + threadIdx.x;

                tile_y[l] = by0[l];
            }
        }

        __syncthreads();

        vec_dot(tile_x, tile_y, sum, MMQ_TILE_NE_K);

        __syncthreads();
    }

    switch (type_dst) {
        case GGML_TYPE_F32:
            ggml_cuda_mmq_write_back<type, J, fallback, prec_src1, has_fusion, GGML_TYPE_F32>(
                sum, ids_dst, (float *) dst + offset_dst, y_scale, stride_col_dst, tile_x_i_max, tile_y_j_sup,
                glu_op, glu_limit, x_scale, gate_scale);
            break;
        case GGML_TYPE_BF16:
            ggml_cuda_mmq_write_back<type, J, fallback, prec_src1, has_fusion, GGML_TYPE_BF16>(
                sum, ids_dst, (nv_bfloat16 *) dst + offset_dst, y_scale, stride_col_dst, tile_x_i_max, tile_y_j_sup,
                glu_op, glu_limit, x_scale, gate_scale);
            break;
        default:
            __trap(); // the host code allows F32 and BF16 results only
    }
}

// The slot of the rank-th tile in use (rank is below the number of bits set in slot_bits).
static __device__ __forceinline__ int localai_ext_moe_tiles_slot(const uint32_t * slot_bits, int rank) {
    int w = 0;
    uint32_t rest = slot_bits[0];
    while (rank >= __popc(rest)) {
        rank -= __popc(rest);
        rest = slot_bits[++w];
    }
    while (rank > 0) {
        rest &= rest - 1;
        --rank;
    }
    return w*32 + __ffs(rest) - 1;
}

// ntj tile slots (tile_spec, one per column: empty or the tile of an expert), nrows_x / I_dst row tiles each.
// mask_offset: the words of shared memory in front of the bits of the slots in use.
template <ggml_prec prec_src1, bool has_fusion, bool copies>
__launch_bounds__(ggml_cuda_mmq_get_nthreads(GGML_TYPE_NVFP4, LOCALAI_EXT_MOE_TILES_J, false, prec_src1), 2)
static __global__ void localai_ext_moe_tiles(
        const char * __restrict__ x, const char * __restrict__ x_gate, const int * __restrict__ y, const int32_t * __restrict__ ids_dst,
        const ggml_cuda_mm_id_tile_spec * __restrict__ tile_spec, void * __restrict__ dst,
        const float * __restrict__ y_scale, const ggml_glu_op glu_op, const float glu_limit,
        const float * __restrict__ x_scale, const float * __restrict__ gate_scale,
        const int nrows_x, const int stride_row_x, const int ncols_y, const int stride_col_dst, const int stride_channel_x,
        const int ntj, const int blocks_per_ne00, const ggml_type type_dst, const int mask_offset) {
    constexpr ggml_type type = GGML_TYPE_NVFP4;
    constexpr int       J    = LOCALAI_EXT_MOE_TILES_J;

#ifdef TURING_MMA_AVAILABLE
    constexpr bool fusion_available = true;
#else
    constexpr bool fusion_available = false;
#endif // TURING_MMA_AVAILABLE
#ifdef BLACKWELL_MMA_AVAILABLE
    constexpr bool native_fp4_available = true;
#else
    constexpr bool native_fp4_available = false;
#endif // BLACKWELL_MMA_AVAILABLE

    // as mul_mat_q: no device code for the configurations the host never launches on this architecture
    if (ggml_cuda_mmq_get_config(type, J, false, prec_src1).type == GGML_TYPE_COUNT || (copies && !native_fp4_available) ||
            (has_fusion && (!fusion_available || (prec_src1 == GGML_PREC_Q4 && !native_fp4_available)))) {
        NO_DEVICE_CODE;
        return;
    }

    constexpr int warp_size = ggml_cuda_get_physical_warp_size();
    constexpr int nwarps    = ggml_cuda_mmq_get_nthreads(type, J, false, prec_src1) / warp_size;
    constexpr int I         = ggml_cuda_mmq_get_I(type, J, false, prec_src1);
    constexpr int I_dst     = has_fusion ? I/2 : I; // the fused kernel writes the GLU of I/2 up rows and I/2 gate rows
    static_assert(nwarps <= LOCALAI_EXT_MOE_TILES_MASK_WORDS, "one word of slot bits per warp");
    static_assert(J <= warp_size, "the ids of a tile are written by one warp");

    extern __shared__ int ids_dst_shared[]; // at the beginning of shared memory, as in mul_mat_q
    uint32_t * slot_bits = (uint32_t *) ids_dst_shared + mask_offset;

    // the slots in use: one bit per slot, the word of a warp from one ballot
    const int tid = threadIdx.y*warp_size + threadIdx.x;
    bool used = false;
    if (tid < ntj) {
        const ggml_cuda_mm_id_tile_spec ts = tile_spec[tid];
        used = ts.col_high > ts.col_low;
    }
    const uint32_t word = __ballot_sync(0xffffffffu, used);
    if (threadIdx.x == 0) {
        slot_bits[threadIdx.y] = word;
    }
    __syncthreads();

    // the words stay in shared memory behind the tiles; no tile writes there
    int n_tiles = 0;
#pragma unroll
    for (int w = 0; w < nwarps; ++w) {
        n_tiles += __popc(slot_bits[w]);
    }

    const int nti     = nrows_x / I_dst; // row tiles
    const int n_items = n_tiles * nti;

    for (int item = blockIdx.x; item < n_items; item += gridDim.x) {
        // the slot of the (item / nti)-th tile in use
        const int it = item % nti;
        const int jt = localai_ext_moe_tiles_slot(slot_bits, item / nti);

        const ggml_cuda_mm_id_tile_spec tsj = tile_spec[jt];
        const int zt       = tsj.expert;
        const int col_low  = tsj.col_low;
        const int col_high = tsj.col_high;

        __syncthreads(); // the last tile of this block has read its ids
        if (tid < J) {
            ids_dst_shared[tid] = ids_dst[col_low + tid];
        }
        __syncthreads();

        const int     offset_y   = col_low * (sizeof(block_q8_1_mmq) / sizeof(int));
        const int64_t offset_dst = it*I_dst;

        const float * y_scale_tile    = y_scale    ? y_scale    + col_low : nullptr;
        const float * x_scale_tile    = x_scale    ? x_scale    + zt      : nullptr; // one scale per expert
        const float * gate_scale_tile = gate_scale ? gate_scale + zt      : nullptr;

        const int tile_x_i_max = nrows_x - it*I_dst - 1;
        const int offset_x     = zt*stride_channel_x + it*I_dst*stride_row_x;

        // the weights of the next tile of this block, for a hint (the last tile of a block: none)
        int offset_x_next = -1;
        if (item + (int) gridDim.x < n_items) {
            const int item_next = item + gridDim.x;
            const int zt_next   = tile_spec[localai_ext_moe_tiles_slot(slot_bits, item_next / nti)].expert;
            offset_x_next = zt_next*stride_channel_x + (item_next % nti)*I_dst*stride_row_x;
        }

        localai_ext_moe_tiles_process<J, prec_src1, has_fusion, copies>(
            x, x_gate, offset_x, y + offset_y, ids_dst_shared, dst, offset_dst, y_scale_tile,
            glu_op, glu_limit, x_scale_tile, gate_scale_tile, stride_row_x, ncols_y, stride_col_dst,
            tile_x_i_max, col_high - col_low, blocks_per_ne00, type_dst, offset_x_next);
    }
}

template <ggml_prec prec_src1, bool has_fusion, bool copies>
static void localai_ext_moe_tiles_launch(const mmq_args & args, const ggml_cuda_mmq_config & config, const int cc, const int nsm, const int warp_size, cudaStream_t stream) {
    const size_t nbytes_tiles = mmq_get_nbytes_shared(config, cc);
    const size_t nbytes       = nbytes_tiles + LOCALAI_EXT_MOE_TILES_MASK_WORDS*sizeof(uint32_t);

    CUDA_SET_SHARED_MEMORY_LIMIT((localai_ext_moe_tiles<prec_src1, has_fusion, copies>), nbytes);

    const int I_dst = has_fusion ? config.I/2 : config.I;
    const int nti   = args.nrows_x / I_dst;

    const int64_t slots  = args.ntj * nti; // at most this many (expert tile, row tile) pairs
    const int     blocks = (int) std::min<int64_t>(slots, (int64_t) nsm * LOCALAI_EXT_MOE_TILES_BLOCKS_PER_SM);

    localai_ext_moe_tiles<prec_src1, has_fusion, copies><<<blocks, dim3(warp_size, config.nthreads / warp_size, 1), nbytes, stream>>>(
        args.x, (const char *) args.fusion.gate, args.y, args.ids_dst, args.tile_spec, args.dst,
        args.y_scale, args.fusion.glu_op, args.fusion.glu_limit, (const float *) args.fusion.x_scale, (const float *) args.fusion.gate_scale,
        (int) args.nrows_x, (int) args.stride_row_x, (int) args.ncols_y, (int) args.nrows_dst, (int) args.stride_channel_x,
        (int) args.ntj, (int) (args.ncols_x / ggml_cuda_type_traits<GGML_TYPE_NVFP4>::qk), args.type_dst, (int) (nbytes_tiles / sizeof(int)));
    CUDA_CHECK(cudaGetLastError());
}

// Called by a hook line of ggml_cuda_mul_mat_q in front of the upstream launch of a MUL_MAT_ID matmul. True when the
// kernel of this file ran it. args, fallback and prec_src1 are those of the upstream launch.
static bool localai_ext_moe_tiles_run(ggml_backend_cuda_context & ctx, const mmq_args & args, const bool fallback, const ggml_prec prec_src1, cudaStream_t stream) {
    if (!localai_ext_cuda_moe_tiles_on(ctx.device)) {
        return false;
    }
    constexpr int J = LOCALAI_EXT_MOE_TILES_J;
    const auto & dev = ggml_cuda_info().devices[ctx.device];
    if (args.type_x != GGML_TYPE_NVFP4 || fallback || args.J_best != J || args.ids_dst == nullptr || args.tile_spec == nullptr ||
            dev.warp_size != 32) {
        return false;
    }
    if (prec_src1 != GGML_PREC_Q4 && prec_src1 != GGML_PREC_Q8) {
        return false;
    }
    // one tile slot per column (ggml_cuda_mm_ids_tiles_by_col), and one bit per slot
    if (args.ntj != args.ncols_dst || args.ntj > LOCALAI_EXT_MOE_TILES_MAX_SLOTS) {
        return false;
    }
    if (args.type_dst != GGML_TYPE_F32 && args.type_dst != GGML_TYPE_BF16) {
        return false;
    }
    const ggml_cuda_mmq_config config = ggml_cuda_mmq_get_config(GGML_TYPE_NVFP4, J, false, dev.cc, prec_src1);
    const bool has_fusion = args.fusion.gate != nullptr;
    if (config.type == GGML_TYPE_COUNT || config.nthreads % dev.warp_size != 0 || config.nthreads < args.ntj ||
            config.nthreads / dev.warp_size > LOCALAI_EXT_MOE_TILES_MASK_WORDS || config.K_vram <= 0 || args.ncols_x % config.K_vram != 0) {
        return false;
    }
    const int I_dst = has_fusion ? config.I/2 : config.I;
    if (I_dst <= 0 || args.nrows_x % I_dst != 0 || args.nsamples_x != 1 || args.nsamples_y != 1) {
        return false;
    }
    if (mmq_get_nbytes_shared(config, dev.cc) + LOCALAI_EXT_MOE_TILES_MASK_WORDS*sizeof(uint32_t) > dev.smpbo) {
        return false;
    }
    // the kernel takes these as int, as mul_mat_q does
    if (args.nchannels_x * args.stride_channel_x > INT_MAX || args.ncols_y * (args.ncols_x / 32) > INT_MAX) {
        return false;
    }

    if (prec_src1 == GGML_PREC_Q4) {
        // the copies need 4-byte addresses in the weights; the tensors of a model file are aligned to more
        const bool copies = (uintptr_t) args.x % 4 == 0 && (uintptr_t) args.fusion.gate % 4 == 0;
        if (has_fusion && copies) {
            localai_ext_moe_tiles_launch<GGML_PREC_Q4, true, true>(args, config, dev.cc, dev.nsm, dev.warp_size, stream);
        } else if (has_fusion) {
            localai_ext_moe_tiles_launch<GGML_PREC_Q4, true, false>(args, config, dev.cc, dev.nsm, dev.warp_size, stream);
        } else if (copies) {
            localai_ext_moe_tiles_launch<GGML_PREC_Q4, false, true>(args, config, dev.cc, dev.nsm, dev.warp_size, stream);
        } else {
            localai_ext_moe_tiles_launch<GGML_PREC_Q4, false, false>(args, config, dev.cc, dev.nsm, dev.warp_size, stream);
        }
    } else if (has_fusion) {
        localai_ext_moe_tiles_launch<GGML_PREC_Q8, true, false>(args, config, dev.cc, dev.nsm, dev.warp_size, stream);
    } else {
        localai_ext_moe_tiles_launch<GGML_PREC_Q8, false, false>(args, config, dev.cc, dev.nsm, dev.warp_size, stream);
    }
    return true;
}

#else // HIP and MUSA: the upstream launch

static bool localai_ext_moe_tiles_run(ggml_backend_cuda_context & ctx, const mmq_args & args, const bool fallback, const ggml_prec prec_src1, cudaStream_t stream) {
    GGML_UNUSED_VARS(ctx, args, fallback, prec_src1, stream);
    return false;
}

#endif // !defined(GGML_USE_HIP) && !defined(GGML_USE_MUSA)
