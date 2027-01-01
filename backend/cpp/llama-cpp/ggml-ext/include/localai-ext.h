// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: what the hook lines in the upstream files use. See README.md.
// The hooks include this file and nothing else of the extension.

#pragma once

#include "localai-ext-ops.h"

#include <cstddef>

struct ggml_tensor;
struct ggml_backend_cuda_context;

// ---- CUDA (cuda/localai-ext-hc.cu), used by ggml-cuda/internal-ops.cu, ggml-cuda.cu and localai-patch-report.cu

// the answer of the scheduler: the device is the one of the CUDA buffer that holds the weights of the node, not the
// current device of the thread (defined in ggml-cuda.cu by a hook, -1 when the tensor is not in a CUDA buffer)
int  localai_ext_cuda_buffer_device(const ggml_tensor * t);
bool localai_ext_cuda_hc_pre_supported(const ggml_tensor * op);
void localai_ext_cuda_hc_pre(ggml_backend_cuda_context & ctx, ggml_tensor * dst);

// ---- CUDA (cuda/localai-ext-rows16.cu): the ops that write and read 16-bit rows
bool localai_ext_cuda_hc_post_supported(const ggml_tensor * op);
void localai_ext_cuda_hc_post(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_sm_read_supported(const ggml_tensor * op);
void localai_ext_cuda_sm_read(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_sm_write_supported(const ggml_tensor * op);
void localai_ext_cuda_sm_write(ggml_backend_cuda_context & ctx, ggml_tensor * dst);

// ---- CUDA (cuda/localai-ext-moe-fp4.cu): localai.moe.fp4, and the answer to the model builder for every op
bool localai_ext_cuda_moe_fp4_supported(const ggml_tensor * op);
void localai_ext_cuda_moe_fp4(ggml_backend_cuda_context & ctx, ggml_tensor * dst);

// ---- CUDA (cuda/localai-ext-ffn-post.cu): localai.moe.sum and localai.ffn.post
bool localai_ext_cuda_moe_sum_supported(const ggml_tensor * op);
void localai_ext_cuda_moe_sum(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_ffn_post_supported(const ggml_tensor * op);
void localai_ext_cuda_ffn_post(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_ffn_post_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_ffn_post_switch_state(int device);

// ---- CUDA (cuda/localai-ext-moe-few.cu): localai.moe.few, the routed experts of a step of 1 to 16 tokens
bool localai_ext_cuda_moe_few_supported(const ggml_tensor * op);
void localai_ext_cuda_moe_few(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_moe_few_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_moe_few_switch_state(int device);

// ---- CUDA (cuda/localai-ext-hc-few.cu): localai.hc.few, the mix of the hyper-connection streams of a step of 1 to 16 tokens
bool localai_ext_cuda_hc_few_supported(const ggml_tensor * op);
void localai_ext_cuda_hc_few(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_hc_few_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_hc_few_switch_state(int device);
const char * localai_ext_cuda_hc_few_pair_switch_state(int device); // the pair of localai.hc.few (patch 0341)
const char * localai_ext_cuda_hc_few_tr_switch_state(int device);   // the gate kernel of localai.hc.few, its warp sums reduced together

// ---- CUDA (cuda/localai-ext-gdn.cu): localai.gdn, the prompt chain of a gated delta net layer
bool localai_ext_cuda_gdn_supported(const ggml_tensor * op);
void localai_ext_cuda_gdn(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_gdn_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_gdn_switch_state(int device);
// ---- CUDA (cuda/localai-ext-gdp.cu): localai.gdp, the prompt chain of a GDP layer (NemoChonk)
bool localai_ext_cuda_gdp_supported(const ggml_tensor * op);
void localai_ext_cuda_gdp(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_gdp_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_gdp_switch_state(int device);
// ---- CUDA (cuda/localai-ext-qsa.cu): localai.qsa.pick and localai.qsa.mask, the block selection of the sparse attention
bool localai_ext_cuda_qsa_pick_supported(const ggml_tensor * op);
void localai_ext_cuda_qsa_pick(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_qsa_mask_supported(const ggml_tensor * op);
void localai_ext_cuda_qsa_mask(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_qsa_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_qsa_pick_switch_state(int device);
const char * localai_ext_cuda_qsa_kv_max_switch_state(int device);
// localai_ext_cuda_qsa_kv_max and localai_ext_cuda_qsa_kv_max_fill: hook H15 in fattn-common.cuh declares them (they
// take a CUDA stream, which this header does not know)
// ---- CUDA (cuda/localai-ext-qsa-score.cu): localai.qsa.score, the block scores of the sparse attention
bool localai_ext_cuda_qsa_score_supported(const ggml_tensor * op);
void localai_ext_cuda_qsa_score(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_qsa_score_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_qsa_score_switch_state(int device);

// ---- CUDA (cuda/localai-ext-hc-link.cu): the linked form of localai.hc.post and localai.ffn.post (localai-ext-hc-link.h)
bool localai_ext_link_check(const ggml_tensor * op);  // true for a plain node; for a linked one, what the kernel needs
bool localai_ext_link_device_ok(int device);           // the switch LLAMA_LOCALAI_EXT_HC_LINK for this device
void localai_ext_cuda_link_run(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
const char * localai_ext_cuda_hc_link_switch_state(int device);
// ---- CUDA (cuda/localai-ext-q8-few.cu): one q8_1 image of an input for the matmuls of a short step that read it. Called
// by hook lines where mmvq.cu and mmq-few.cu quantise src1: the slot with the image (written now, or by an earlier matmul
// of this graph), or nullptr for the upstream path. layout is the mmq_q8_1_ds_layout of the few-row image.
const void * localai_ext_q8_few_mmvq(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, int64_t ne10_padded);
const void * localai_ext_q8_few_mmq(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, int layout, size_t nbytes);
void localai_ext_q8_few_graph_begin(ggml_backend_cuda_context * ctx); // forget the images of the last graph
void localai_ext_q8_few_free(ggml_backend_cuda_context * ctx);        // the context goes
const char * localai_ext_cuda_q8_few_switch_state(int device);
// ---- CUDA (cuda/localai-ext-moe-half.cu): the switch of the half-warp rows of the MUL_MAT_ID mat-vec; the kernel
// (cuda/localai-ext-moe-half.cuh) is included into mmvq.cu by a hook line and asks it per launch
bool localai_ext_cuda_moe_half_on(int device);
const char * localai_ext_cuda_moe_half_switch_state(int device);
// ---- CUDA (cuda/localai-ext-moe-tiles.cu): the switch of the persistent blocks of the MUL_MAT_ID matmul of a short step;
// the kernel (cuda/localai-ext-moe-tiles.cuh) is included into mmq.cu by a hook line and asks it per launch
bool localai_ext_cuda_moe_tiles_on(int device);
const char * localai_ext_cuda_moe_tiles_switch_state(int device);

// ---- CUDA (cuda/localai-ext-moe-down.cu): localai.moe.down, the activation and the down product of the routed experts
bool localai_ext_cuda_moe_down_supported(const ggml_tensor * op);
void localai_ext_cuda_moe_down(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_moe_down_allowed(int device, const ggml_tensor * op);
const char * localai_ext_cuda_moe_down_switch_state(int device);
// Called by the hook line where MUL_MAT_ID in mmq.cu quantises its gathered src1 (ids_src1): when src1 is the input of a
// running localai.moe.down, writes the tiles of the activated values into dst and returns true; else false (the upstream
// quantise runs). ds_layout is the mmq_q8_1_ds_layout of the q8_1 tiles; native_fp4 asks for the FP4 tiles instead.
bool localai_ext_moe_down_quantize(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const int32_t * ids_src1, bool scatter,
        bool native_fp4, int ds_layout, ggml_type type_src0, void * dst, int64_t ne10, int64_t ne10_padded, int64_t ne11_flat);

// ---- CUDA (cuda/localai-ext-head-screen.cu): localai.head.screen, the output head of a greedy step of 1 to 8 rows
bool localai_ext_cuda_head_screen_supported(const ggml_tensor * op);
void localai_ext_cuda_head_screen(ggml_backend_cuda_context & ctx, ggml_tensor * dst);
bool localai_ext_cuda_head_screen_allowed(int device, const ggml_tensor * op);
void localai_ext_cuda_head_screen_forget(const void * base, size_t size); // called by localai_ext_cuda_forget
const char * localai_ext_cuda_head_screen_switch_state(int device);
const char * localai_ext_cuda_head_screen_rows_switch_state(int device);
const char * localai_ext_cuda_head_sketch_switch_state(int device);

// the entries of the table of internal ops of the CUDA backend (id, supported, forward)
#define LOCALAI_EXT_CUDA_OP_ENTRIES \
    { LOCALAI_EXT_OP_HC_PRE,   localai_ext_cuda_hc_pre_supported,   localai_ext_cuda_hc_pre   }, \
    { LOCALAI_EXT_OP_HC_POST,  localai_ext_cuda_hc_post_supported,  localai_ext_cuda_hc_post  }, \
    { LOCALAI_EXT_OP_SM_READ,  localai_ext_cuda_sm_read_supported,  localai_ext_cuda_sm_read  }, \
    { LOCALAI_EXT_OP_SM_WRITE, localai_ext_cuda_sm_write_supported, localai_ext_cuda_sm_write }, \
    { LOCALAI_EXT_OP_MOE_FP4,  localai_ext_cuda_moe_fp4_supported,  localai_ext_cuda_moe_fp4  }, \
    { LOCALAI_EXT_OP_MOE_SUM,  localai_ext_cuda_moe_sum_supported,  localai_ext_cuda_moe_sum  }, \
    { LOCALAI_EXT_OP_FFN_POST, localai_ext_cuda_ffn_post_supported, localai_ext_cuda_ffn_post }, \
    { LOCALAI_EXT_OP_MOE_FEW,  localai_ext_cuda_moe_few_supported,  localai_ext_cuda_moe_few  }, \
    { LOCALAI_EXT_OP_HC_FEW,   localai_ext_cuda_hc_few_supported,   localai_ext_cuda_hc_few   }, \
    { LOCALAI_EXT_OP_GDN,      localai_ext_cuda_gdn_supported,      localai_ext_cuda_gdn      }, \
    { LOCALAI_EXT_OP_GDP,      localai_ext_cuda_gdp_supported,      localai_ext_cuda_gdp      }, \
    { LOCALAI_EXT_OP_QSA_PICK, localai_ext_cuda_qsa_pick_supported, localai_ext_cuda_qsa_pick }, \
    { LOCALAI_EXT_OP_QSA_MASK, localai_ext_cuda_qsa_mask_supported, localai_ext_cuda_qsa_mask }, \
    { LOCALAI_EXT_OP_QSA_SCORE, localai_ext_cuda_qsa_score_supported, localai_ext_cuda_qsa_score }, \
    { LOCALAI_EXT_OP_MOE_DOWN, localai_ext_cuda_moe_down_supported, localai_ext_cuda_moe_down }, \
    { LOCALAI_EXT_OP_HEAD_SCREEN, localai_ext_cuda_head_screen_supported, localai_ext_cuda_head_screen },

// may the model builder emit this op on this device: the structure the kernels take, and the switch
// (Automatic or forced) for the device. Reached through the proc address "ggml_backend_localai_ext_allowed", which
// asks the function of the op of the node.
bool localai_ext_cuda_allowed(int device, const ggml_tensor * op);
bool localai_ext_cuda_hc_pre_allowed(int device, const ggml_tensor * op); // also the ops of the 16-bit rows
bool localai_ext_cuda_moe_fp4_allowed(int device, const ggml_tensor * op);

// a CUDA buffer is freed: the extension drops what it derived from the weights in it (the planes of localai.moe.fp4)
void localai_ext_cuda_forget(const void * base, size_t size);

// "on", "off" or "not_used": what the switch of the op does on this device, for the patch report
const char * localai_ext_cuda_switch_state(int device);

// the same for the switch of the tensor-core gate product of localai.hc.pre (LLAMA_LOCALAI_EXT_HC_GATE_MMA)
const char * localai_ext_cuda_gate_mma_switch_state(int device);

// the same for the switch of the pipelined gate kernel of localai.hc.pre (LLAMA_LOCALAI_EXT_HC_GATE_TILE)
const char * localai_ext_cuda_hc_gate_tile_switch_state(int device);

// the same for the switch of the 16-bit rows (LLAMA_LOCALAI_EXT_ROWS16)
const char * localai_ext_cuda_rows16_switch_state(int device);
const char * localai_ext_cuda_hc_post_switch_state(int device);
// the same for the switch of localai.moe.fp4 (LLAMA_LOCALAI_EXT_MOE_FP4)
const char * localai_ext_cuda_moe_fp4_switch_state(int device);
// the same for the switch of the MXFP4 form of localai.moe.fp4 (LLAMA_LOCALAI_EXT_MOE_MXFP4)
const char * localai_ext_cuda_moe_mxfp4_switch_state(int device);
// "memory" when the memory rule of localai_ext_moe_mxfp4 turned it off for this load on the device, else empty
const char * localai_ext_cuda_moe_mxfp4_switch_detail(int device);
