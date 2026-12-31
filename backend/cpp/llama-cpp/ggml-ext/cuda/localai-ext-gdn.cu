// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the convolution, the norm of q and k and the prepare packets of a gated delta net layer in one kernel, with no
// F32 rows between them, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code of it).
//
// localai.gdn on CUDA: the prompt chain of a gated delta net layer (localai-ext-gdn.h). The upstream graph for it, with the
// patch series, runs per layer
//
//   localai_ssm_conv::prefill (0109)  the convolution, the SiLU and the store:        r 32 KB, w 32 KB per token (F32)
//   rms_norm_f32 x 2 (with the scale)  the l2 norm of q and of k:                    r 16 KB, w 16 KB
//   prepare_kernel (0128)              the BF16 q/k packets, the gates and solves:    r 16 KB, w 12.6 KB
//   chunk_recurrence_kernel (0128)     the recurrence:                                r 12.6 KB + v 16 KB, w 16 KB
//
// This op runs two kernels of localai-gdn-ninfer.cu (0128): chain_prepare_kernel reads the raw qkv rows once and writes the
// packets and the value rows as BF16 (r 32 KB, w 20.6 KB per token), then the recurrence reads the BF16 value rows
// (8 KB in place of 16). The F32 output of the convolution and of the norms is never written.
//
// Each value has the expressions of the kernel it replaces, in the same order, so the output and both states have the
// bits of the upstream nodes where they run the kernels of 0109 and 0128 (test LOCALAI_GDN_EXACT). Exactness class: EXACT.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>
#include <cstdlib>

#ifdef LOCALAI_EXT_CUDA

static bool localai_ext_gdn_f32(const ggml_tensor * t) {
    return t != nullptr && t->type == GGML_TYPE_F32 && t->nb[0] == sizeof(float);
}

// The qkv rows (src[0]): F32, or BF16 while LLAMA_LOCALAI_GDN_QKV_BF16 is on (0376)
static bool localai_ext_gdn_x_ok(const ggml_tensor * t) {
    return localai_ext_gdn_f32(t) ||
           (t != nullptr && t->type == GGML_TYPE_BF16 && t->nb[0] == sizeof(ggml_bf16_t) && localai_gdn_qkv_bf16_enabled());
}

// BF16 qkv rows that the int8 matmul writes itself (0376): a reshape or view of a cast to BF16 of a matmul whose weight
// the int8 path takes. With other BF16 rows the cast would run as a node of its own, and the F32 rows would be written too.
static bool localai_ext_gdn_x_from_int8(const int device, const ggml_tensor * x) {
    const ggml_tensor * t = x;
    while (t != nullptr && (t->op == GGML_OP_RESHAPE || t->op == GGML_OP_VIEW) && t->view_offs == 0) {
        t = t->src[0];
    }
    if (t == nullptr || t->op != GGML_OP_CPY || t->src[1] != t || t->type != GGML_TYPE_BF16) {
        return false;
    }
    const ggml_tensor * mm = t->src[0];
    return mm != nullptr && mm->op == GGML_OP_MUL_MAT && localai_int8_dense_takes_on(device, mm->src[0], mm->src[1]->ne[1]);
}

// the head counts of the chain (16 q/k heads and 32 value heads of 128), from the shapes of the sources
static bool localai_ext_gdn_heads(const ggml_tensor * op, int64_t & H, int64_t & H_k) {
    const int64_t C = op->src[0]->ne[0];
    H   = op->src[4]->ne[1];
    H_k = (C - H*128)/256;
    return H_k == 16 && H == 2*H_k && C == 2*H_k*128 + H*128;
}

static bool localai_ext_gdn_check(const ggml_tensor * op, const int device) {
    if (op == nullptr || op->type != GGML_TYPE_F32 || !ggml_is_contiguous(op)) {
        return false;
    }
    if (!localai_ext_gdn_x_ok(op->src[0])) {
        return false;
    }
    for (int i = 1; i < 8; i++) {
        if (!localai_ext_gdn_f32(op->src[i])) {
            return false;
        }
    }
    const ggml_tensor * x      = op->src[0];
    const ggml_tensor * window = op->src[1];
    const ggml_tensor * cell   = op->src[2];
    const ggml_tensor * w      = op->src[3];
    const ggml_tensor * g      = op->src[4];
    const ggml_tensor * beta   = op->src[5];
    const ggml_tensor * state  = op->src[6];
    const ggml_tensor * scell  = op->src[7];

    int64_t H = 0, H_k = 0;
    if (!localai_ext_gdn_heads(op, H, H_k)) {
        return false;
    }
    const int64_t C = x->ne[0];
    const int64_t T = x->ne[1];
    const int64_t S = x->ne[2];
    if (T < 64 || T > (1 << 24) || S < 1 || S > LOCALAI_EXT_GDN_MAX_SEQS || x->ne[3] != 1 || x->nb[1] % 16 != 0 || x->nb[2] % 16 != 0) {
        return false;
    }
    if (op->ne[0] != 128 || op->ne[1] != H || op->ne[2] != T || op->ne[3] != S) {
        return false;
    }
    for (const ggml_tensor * t : { window, cell }) {
        if (t->ne[0] != 3*C || t->ne[1] != S || t->ne[2] != 1 || t->ne[3] != 1) {
            return false;
        }
    }
    if (w->ne[0] != 4 || w->ne[1] != C || !ggml_is_contiguous(w) || (uintptr_t) w->data % 16 != 0) {
        return false;
    }
    for (const ggml_tensor * t : { g, beta }) {
        if (t->ne[0] != 1 || t->ne[1] != H || t->ne[2] != T || t->ne[3] != S) {
            return false;
        }
    }
    if (g->nb[1] != beta->nb[1] || g->nb[2] != beta->nb[2] || g->nb[3] != beta->nb[3]) {
        return false; // the kernels address both with the strides of beta
    }
    if (state->ne[0] != 128 || state->ne[1] != 128 || state->ne[2] != H || state->ne[3] != S || !ggml_is_contiguous(state)) {
        return false;
    }
    if (scell->ne[0] != 128*128*H || scell->ne[1] != S || scell->nb[1] != (size_t) scell->ne[0]*sizeof(float)) {
        return false;
    }
    if (device >= 0) {
        const int cc = ggml_cuda_info().devices[device].cc;
        // the recurrence kernel is empty below sm_90: the device must run code built for sm_90 or newer
        if (!localai_gdn_ninfer_hw_ok(device) || ggml_cuda_highest_compiled_arch(cc) < GGML_CUDA_CC_HOPPER) {
            return false;
        }
    }
    return true;
}

// The batches for which the upstream graph runs the convolution kernel of 0109 (localai_ssm_conv::eligible in
// localai-ssm-conv-prefill.cuh, the CUDA branch; check-hooks.sh keeps its lines): the bits of the node are its bits there.
// That header defines kernels, so it is not included here.
static bool localai_ext_gdn_conv_eligible(const int device, const ggml_tensor * x, const ggml_tensor * w, const ggml_tensor * store) {
    const int64_t tokens = x->ne[1];
    const int64_t seqs   = x->ne[2];
    const size_t  ts     = x->nb[0]; // LocalAI 0376: F32 or BF16 rows
    return tokens >= 512 && tokens <= 16384 && seqs >= 1 && seqs <= 4 && x->ne[0] == 8192 && x->ne[3] == 1 &&
           (x->nb[1] == 8192*ts || x->nb[1] == 12288*ts) &&
           (seqs == 1 || x->nb[2] == x->nb[1]*tokens) && store->nb[1] == 3*8192*sizeof(float) &&
           ggml_is_contiguous(w) && w->ne[2] == 1 && w->ne[3] == 1 && (uintptr_t) w->data % 16 == 0 &&
           localai_ssm_conv::enabled(device);
}

static localai_gdn_chain_args localai_ext_gdn_args(const ggml_tensor * op) {
    const ggml_tensor * x      = op->src[0];
    const ggml_tensor * window = op->src[1];
    const ggml_tensor * cell   = op->src[2];
    const ggml_tensor * beta   = op->src[5];
    const localai_ext_params p = localai_ext_get_params(op);
    int64_t H = 0, H_k = 0;
    localai_ext_gdn_heads(op, H, H_k);

    localai_gdn_chain_args a = {};
    a.x          = x->data;
    a.x_st       = (int64_t) (x->nb[1]/x->nb[0]);
    a.x_ss       = (int64_t) (x->nb[2]/x->nb[0]);
    a.x_bf16     = x->type == GGML_TYPE_BF16;
    a.conv_state = (const float *) window->data;
    a.cs_ss      = (int64_t) (window->nb[1]/sizeof(float));
    a.conv_store = (float *) cell->data;
    a.st_ss      = (int64_t) (cell->nb[1]/sizeof(float));
    a.conv_w     = (const float *) op->src[3]->data;
    a.g          = (const float *) op->src[4]->data;
    a.beta       = (const float *) beta->data;
    a.sb1        = (int64_t) (beta->nb[1]/sizeof(float));
    a.sb2        = (int64_t) (beta->nb[2]/sizeof(float));
    a.sb3        = (int64_t) (beta->nb[3]/sizeof(float));
    a.state      = (const float *) op->src[6]->data;
    a.state_out  = (float *) op->src[7]->data;
    a.out        = (float *) op->data;
    a.H          = (int) H;
    a.H_k        = (int) H_k;
    a.n_tokens   = (int) x->ne[1];
    a.n_seqs     = (int) x->ne[2];
    a.eps        = p.eps;
    a.qk_scale   = p.scale;
    a.scale      = 1.0f / sqrtf((float) 128); // the factor of the GATED_DELTA_NET op, 1/sqrt(S_v)
    return a;
}

static int localai_ext_gdn_device(const ggml_tensor * op) {
    // the device of the node is the one of its conv weight; one in no buffer yet (test-backend-ops asks before it
    // allocates) has no device but the current one
    const ggml_tensor * w = op->src[3];
    return w == nullptr ? -1 : w->buffer == nullptr ? ggml_cuda_get_device() : localai_ext_cuda_buffer_device(w);
}

bool localai_ext_cuda_gdn_supported(const ggml_tensor * op) {
    const int device = localai_ext_gdn_device(op);
    return device >= 0 && localai_ext_gdn_check(op, device);
}

static std::atomic<int64_t> localai_ext_gdn_fired{0};

void localai_ext_cuda_gdn(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_ASSERT(localai_ext_gdn_check(dst, ctx.device));
    const localai_gdn_chain_args a = localai_ext_gdn_args(dst);
    GGML_ASSERT(localai_gdn_ninfer_chain_shape_ok(a));
    if (!localai_gdn_ninfer_chain_launch(ctx.device, a, ctx.stream())) {
        GGML_ABORT("localai.gdn: the workspace of the GDN kernels could not be allocated");
    }
    if (localai_ext::trace()) {
        const int64_t n = ++localai_ext_gdn_fired;
        if (n == 1 || n % 256 == 0) {
            fprintf(stderr, "localai ext: localai.gdn %lld (%d tokens, %d seqs)\n", (long long) n, a.n_tokens, a.n_seqs);
        }
    }
}

// The devices where the switch, unset, turns the node on: the rule auto_ext_gdn of device_rules.h (measured faster there,
// PATCHES.md), and there only while the kernels it stands for are the ones the upstream nodes run (0109 and 0128 on), so
// the bits are the same. Elsewhere the node runs only with LLAMA_LOCALAI_EXT_GDN=1.
static bool localai_ext_gdn_auto_device(const int device) {
    static const bool fusion = getenv("GGML_CUDA_DISABLE_FUSION") == nullptr; // the convolution of 0109 is a fusion
    if (!fusion) {
        return false;
    }
    const int mma = localai_gdn_mma_mode();
    return localai_dev::auto_ext_gdn(localai_dev_props(device)) && localai_gdn_ninfer_enabled(device) && mma != 0 && mma != 2 &&
           localai_ssm_conv::enabled(device);
}

static bool localai_ext_gdn_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE || !localai_gdn_ninfer_hw_ok(device)) {
        return false;
    }
    const int mode = localai_ext::gdn_mode();
    return force || mode == 1 || (mode == -1 && localai_ext_gdn_auto_device(device));
}

bool localai_ext_cuda_gdn_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_get_params(op).flags & LOCALAI_EXT_GDN_FORCE) != 0;
    if (!localai_ext_gdn_device_ok(device, force) || !localai_ext_gdn_check(op, device)) {
        return false;
    }
    if (op->src[0]->type == GGML_TYPE_BF16 && !localai_ext_gdn_x_from_int8(device, op->src[0])) {
        return false;
    }
    // Automatic: only for the batches where the upstream graph runs the convolution kernel of 0109 (the bits are its bits)
    return force || localai_ext_gdn_conv_eligible(device, op->src[0], op->src[3], op->src[2]);
}

const char * localai_ext_cuda_gdn_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            !localai_gdn_ninfer_hw_ok(device)) {
        return "not_used";
    }
    return localai_ext_gdn_device_ok(device, false) ? "on" : "off";
}

#else // HIP and MUSA: the op is not available, the model builder emits the upstream graph

bool localai_ext_cuda_gdn_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_gdn(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.gdn is not available on this backend");
}

bool localai_ext_cuda_gdn_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_gdn_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
