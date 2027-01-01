// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the convolution, the norm of q and k and the prepare packets of a delta net layer in one kernel, with no F32 rows
// between them, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code of it).
//
// localai.gdp on CUDA: the prompt chain of a GDP layer of NemoChonk (localai-ext-gdp.h). The upstream graph for it, with
// the patch series, runs per layer and token (24 heads, 3 steps, 64 live value columns of 128)
//
//   conv_kernel (0322)                 the convolution, the SiLU and the store:          r 66 KB, w 66 KB (F32)
//   rms_norm_f32 x 2 (with the scale)  the l2 norm of q and of k:                        r 48 KB, w 48 KB
//   pad_f32 x 3                        q to 3 steps, g, v from 64 to 128 columns:        r 30 KB, w 74 KB
//   prepare_kernel (0128, 0320)        the BF16 q/k packets, the gates and solves:       r 74 KB, w 54 KB
//   chunk_recurrence_kernel            the recurrence:                                   r 54 KB + v 37 KB, w 37 KB
//   cpy                                the live columns of the last step:                r 6 KB, w 6 KB
//
// The full form (LOCALAI_EXT_GDP_CONV) runs two kernels of localai-gdn-ninfer.cu (0395): gdp_prepare_kernel reads the raw
// projections once and writes the packets and the value rows as BF16, then the recurrence reads the BF16 value rows of
// the 64 live columns and writes the live output columns of the last step only. The other two forms start after the
// convolution of the model graph (steps of the plan, measured one by one; LLAMA_LOCALAI_EXT_GDP_FORM).
//
// Each value has the expressions of the kernel it replaces, in the same order, so the output and both states have the
// bits of the upstream nodes where they run the kernels of 0322, 0128 and 0320 (test LOCALAI_GDP_EXACT). Exactness
// class: EXACT.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>
#include <cstdlib>

#ifdef LOCALAI_EXT_CUDA

static constexpr int64_t kGdpD = LOCALAI_EXT_GDP_D;
static constexpr int64_t kGdpR = LOCALAI_EXT_GDP_STEPS;
static constexpr int64_t kGdpV = LOCALAI_EXT_GDP_V;

static bool localai_ext_gdp_f32(const ggml_tensor * t) {
    return t != nullptr && t->type == GGML_TYPE_F32 && t->nb[0] == sizeof(float);
}

// the sources of the form of the node: g, beta, state, state cell. The full form has one tensor of gates [(1 + R) H, T, S]
// (g, then beta: a node has at most 9 sources), so there g and beta are the same tensor and beta starts at column H.
struct localai_ext_gdp_src {
    const ggml_tensor * g, * beta, * state, * scell;
    int64_t H, T, S, beta_off;
};

static localai_ext_gdp_src localai_ext_gdp_sources(const ggml_tensor * op) {
    if ((localai_ext_get_params(op).flags & LOCALAI_EXT_GDP_CONV) != 0) {
        const ggml_tensor * gb = op->src[6];
        const int64_t H = gb->ne[0] / (1 + kGdpR);
        return { gb, gb, op->src[7], op->src[8], H, gb->ne[1], gb->ne[2], H };
    }
    const ggml_tensor * g = op->src[1];
    return { g, op->src[2], op->src[3], op->src[4], g->ne[0], g->ne[1], g->ne[2], 0 };
}

static bool localai_ext_gdp_check(const ggml_tensor * op, const int device) {
    if (op == nullptr || op->type != GGML_TYPE_F32 || !ggml_is_contiguous(op)) {
        return false;
    }
    const int  flags = localai_ext_get_params(op).flags;
    const bool conv  = (flags & LOCALAI_EXT_GDP_CONV) != 0;
    const bool vpad  = (flags & LOCALAI_EXT_GDP_VPAD) != 0;
    if (conv && vpad) {
        return false;
    }
    const int n_src = conv ? 9 : vpad ? 6 : 5;
    for (int i = 0; i < n_src; i++) {
        if (!localai_ext_gdp_f32(op->src[i])) {
            return false;
        }
    }
    if (n_src < GGML_MAX_SRC && op->src[n_src] != nullptr) {
        return false;
    }
    const localai_ext_gdp_src s = localai_ext_gdp_sources(op);
    const int64_t H = s.H, T = s.T, S = s.S;
    const int64_t C = H * (kGdpD * (1 + kGdpR) + kGdpR * kGdpV);
    if (H < 1 || H > 256 || T < 64 || T > (1 << 22) || S < 1 || S > LOCALAI_EXT_GDP_MAX_SEQS || s.g->ne[3] != 1) {
        return false;
    }
    if (op->ne[0] != kGdpV || op->ne[1] != H || op->ne[2] != T || op->ne[3] != S) {
        return false;
    }
    if (s.beta->ne[0] != (conv ? 1 + kGdpR : kGdpR) * H || s.beta->ne[1] != T || s.beta->ne[2] != S || s.beta->ne[3] != 1) {
        return false;
    }
    if (s.state->ne[0] != kGdpD || s.state->ne[1] != kGdpD || s.state->ne[2] != H || s.state->ne[3] != S ||
            !ggml_is_contiguous(s.state)) {
        return false;
    }
    if (s.scell->ne[0] != kGdpD * kGdpD * H || s.scell->ne[1] != S || s.scell->nb[1] != (size_t) s.scell->ne[0] * sizeof(float)) {
        return false;
    }
    if (conv) {
        const int64_t widths[3] = { kGdpD * H, kGdpD * kGdpR * H, kGdpV * kGdpR * H };
        for (int p = 0; p < 3; p++) {
            const ggml_tensor * x = op->src[p];
            if (x->ne[0] != widths[p] || x->ne[1] != T * S || x->ne[2] != 1 || x->ne[3] != 1 || x->nb[1] % 16 != 0 ||
                    (uintptr_t) x->data % 16 != 0) {
                return false;
            }
        }
        const ggml_tensor * window = op->src[3];
        const ggml_tensor * cell   = op->src[4];
        const ggml_tensor * w      = op->src[5];
        for (const ggml_tensor * t : { window, cell }) {
            if (t->ne[0] != 3 * C || t->ne[1] != S || t->ne[2] != 1 || t->ne[3] != 1) {
                return false;
            }
        }
        if (w->ne[0] != 4 || w->ne[1] != C || !ggml_is_contiguous(w) || (uintptr_t) w->data % 16 != 0) {
            return false;
        }
    } else {
        const ggml_tensor * mixed = op->src[0];
        if (mixed->ne[0] != C || mixed->ne[1] != T || mixed->ne[2] != S || mixed->ne[3] != 1 || mixed->nb[1] % 16 != 0 ||
                mixed->nb[2] % 16 != 0 || (uintptr_t) mixed->data % 16 != 0) {
            return false;
        }
        if (vpad) {
            const ggml_tensor * v = op->src[5];
            if (v->ne[0] != kGdpD || v->ne[1] != H || v->ne[2] != kGdpR || v->ne[3] != T * S || !ggml_is_contiguous(v) ||
                    (uintptr_t) v->data % 16 != 0) {
                return false;
            }
        }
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

static localai_gdp_args localai_ext_gdp_args(const ggml_tensor * op) {
    const localai_ext_params p = localai_ext_get_params(op);
    const bool conv = (p.flags & LOCALAI_EXT_GDP_CONV) != 0;
    const bool vpad = (p.flags & LOCALAI_EXT_GDP_VPAD) != 0;
    const localai_ext_gdp_src s = localai_ext_gdp_sources(op);
    const int64_t H = s.H, T = s.T;

    localai_gdp_args a = {};
    a.conv = conv;
    if (conv) {
        int64_t c0 = 0;
        for (int i = 0; i < 3; i++) {
            const ggml_tensor * x = op->src[i];
            a.x[i]    = (const float *) x->data;
            a.x_st[i] = (int64_t) (x->nb[1] / sizeof(float));
            a.x_ss[i] = a.x_st[i] * T;
            a.x_c0[i] = (int) c0;
            c0 += x->ne[0];
        }
        a.conv_state = (const float *) op->src[3]->data;
        a.cs_ss      = (int64_t) (op->src[3]->nb[1] / sizeof(float));
        a.conv_store = (float *) op->src[4]->data;
        a.st_ss      = (int64_t) (op->src[4]->nb[1] / sizeof(float));
        a.conv_w     = (const float *) op->src[5]->data;
    } else {
        const ggml_tensor * mixed = op->src[0];
        for (int i = 0; i < 3; i++) {
            a.x[i]    = (const float *) mixed->data;
            a.x_st[i] = (int64_t) (mixed->nb[1] / sizeof(float));
            a.x_ss[i] = (int64_t) (mixed->nb[2] / sizeof(float));
            a.x_c0[i] = 0;
        }
        if (vpad) { // [128, H, R, T S]
            const ggml_tensor * v = op->src[5];
            a.v       = (const float *) v->data;
            a.sv1     = kGdpD;
            a.sv_step = kGdpD * H;
            a.sv2     = kGdpD * H * kGdpR;
            a.sv3     = a.sv2 * T;
            a.v_live  = (int) kGdpD;
        } else { // the value columns of mixed: (t, j, h) at H 128 (1 + R) + j H V + h V
            a.v       = (const float *) mixed->data + H * kGdpD * (1 + kGdpR);
            a.sv1     = kGdpV;
            a.sv_step = kGdpV * H;
            a.sv2     = a.x_st[0];
            a.sv3     = a.x_ss[0];
            a.v_live  = (int) kGdpV;
        }
    }
    a.g     = (const float *) s.g->data;
    a.sg1   = (int64_t) (s.g->nb[0] / sizeof(float));
    a.sg2   = (int64_t) (s.g->nb[1] / sizeof(float));
    a.sg3   = (int64_t) (s.g->nb[2] / sizeof(float));
    a.beta  = (const float *) s.beta->data + s.beta_off;
    a.sb1   = (int64_t) (s.beta->nb[0] / sizeof(float));
    a.sb2   = (int64_t) (s.beta->nb[1] / sizeof(float));
    a.sb3   = (int64_t) (s.beta->nb[2] / sizeof(float));
    a.state     = (const float *) s.state->data;
    a.state_out = (float *) s.scell->data;
    a.out       = (float *) op->data;
    a.H         = (int) H;
    a.V         = (int) kGdpV;
    a.steps     = (int) kGdpR;
    a.n_tokens  = (int) T;
    a.n_seqs    = (int) s.S;
    a.eps       = p.eps;
    a.qk_scale  = p.scale;
    a.scale     = 1.0f / sqrtf((float) kGdpD); // the factor of the GATED_DELTA_NET op, 1/sqrt(S_v)
    return a;
}

static int localai_ext_gdp_device(const ggml_tensor * op) {
    // the device of the node is the one of its state cell (a tensor of the cache); one in no buffer yet (test-backend-ops
    // asks before it allocates) has no device but the current one
    const ggml_tensor * t = localai_ext_gdp_sources(op).scell;
    return t == nullptr ? -1 : t->buffer == nullptr ? ggml_cuda_get_device() : localai_ext_cuda_buffer_device(t);
}

bool localai_ext_cuda_gdp_supported(const ggml_tensor * op) {
    const int device = localai_ext_gdp_device(op);
    return device >= 0 && localai_ext_gdp_check(op, device);
}

static std::atomic<int64_t> localai_ext_gdp_fired{0};

void localai_ext_cuda_gdp(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_ASSERT(localai_ext_gdp_check(dst, ctx.device));
    const localai_gdp_args a = localai_ext_gdp_args(dst);
    GGML_ASSERT(localai_gdn_ninfer_gdp_shape_ok(a));
    if (!localai_gdn_ninfer_gdp_launch(ctx.device, a, ctx.stream())) {
        GGML_ABORT("localai.gdp: the workspace of the GDN kernels could not be allocated");
    }
    if (localai_ext::trace()) {
        const int64_t n = ++localai_ext_gdp_fired;
        if (n == 1 || n % 256 == 0) {
            fprintf(stderr, "localai ext: localai.gdp %lld (form %s, %d tokens, %d seqs)\n", (long long) n,
                    a.conv ? "conv" : a.v_live == (int) kGdpD ? "vpad" : "mixed", a.n_tokens, a.n_seqs);
        }
    }
}

// The devices where the switch, unset, turns the node on: the rule auto_ext_gdp of device_rules.h, and there only while the
// kernels it stands for are the ones the upstream nodes run (0128 and 0320 for the recurrence, 0322 for the convolution of
// the full form), so the bits are the same. Elsewhere the node runs only with LLAMA_LOCALAI_EXT_GDP=1.
static bool localai_ext_gdp_auto_device(const int device, const bool conv) {
    static const bool fusion = getenv("GGML_CUDA_DISABLE_FUSION") == nullptr; // 0322 and the norm with its scale are fusions
    if (!fusion) {
        return false;
    }
    const int mma = localai_gdn_mma_mode();
    return localai_dev::auto_ext_gdp(localai_dev_props(device)) && localai_gdn_heads_enabled(device) && mma != 0 && mma != 2 &&
           (!conv || localai_qkv_conv::enabled(device));
}

static bool localai_ext_gdp_device_ok(const int device, const bool force, const bool conv) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE || !localai_gdn_ninfer_hw_ok(device)) {
        return false;
    }
    const int mode = localai_ext::gdp_mode();
    return force || mode == 1 || (mode == -1 && localai_ext_gdp_auto_device(device, conv));
}

bool localai_ext_cuda_gdp_allowed(const int device, const ggml_tensor * op) {
    const int  flags = localai_ext_get_params(op).flags;
    const bool force = (flags & LOCALAI_EXT_GDP_FORCE) != 0;
    return localai_ext_gdp_device_ok(device, force, (flags & LOCALAI_EXT_GDP_CONV) != 0) && localai_ext_gdp_check(op, device);
}

const char * localai_ext_cuda_gdp_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            !localai_gdn_ninfer_hw_ok(device)) {
        return "not_used";
    }
    return localai_ext_gdp_device_ok(device, false, true) ? "on" : "off";
}

#else // HIP and MUSA: the op is not available, the model builder emits the upstream graph

bool localai_ext_cuda_gdp_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_gdp(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.gdp is not available on this backend");
}

bool localai_ext_cuda_gdp_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_gdp_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
