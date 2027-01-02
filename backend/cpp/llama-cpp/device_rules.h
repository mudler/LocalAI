// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>

#pragma once

// The automatic defaults of LocalAI's llama.cpp speed switches, as rules over the properties of a device.
//
// A switch that is unset (no model option, no variable) runs its patch only where the patch was measured faster
// and, when it changes the output, where the change was measured at the accepted level. That decision is written
// here once, as a rule over what a device is (vendor, compute capability, memory shared with the CPU, SM count, L2
// size, warp size, the tensor-core instructions of the build) and not as a list of card names. The CUDA and HIP
// patches ask the rule through device_props_cuda.cuh, which fills these properties from ggml-cuda; grpc-server.cpp
// asks the rules of a whole load with the ggml device types.
//
// device_rules_test.cpp holds the table of device classes (GB10, Jetson Thor, Jetson Orin, A100, H100, RTX 4090,
// RTX 5090, RTX PRO 6000, Strix Halo, CPU, Apple) with the state of each rule before and after a change. Every
// difference needs a reason in that table, or the test fails. Change a rule only with a measurement in PATCHES.md
// on the device class it admits.
//
// Header only, standard library only, no CUDA: the unit test builds without a GPU.

#include <cstddef>
#include <cstdio>
#include <cstring>
#include <vector>

namespace localai_dev {

enum class vendor { none, nvidia, amd, moore_threads, other };

// What the rules may ask about one device.
struct props {
    vendor v = vendor::none;
    // NVIDIA: 100 * major + 10 * minor, as ggml-cuda writes it (12.1 = 1210, 11.0 = 1100, 8.7 = 870).
    // AMD: the gfx number (gfx1151 = 0x1151). 0 when unknown.
    int cc = 0;
    // The GPU uses the memory of the CPU: ggml device type IGPU (cudaDeviceProp::integrated). Jetson boards, GB10,
    // AMD APUs. A discrete card with its own memory behind PCIe is false.
    bool shares_cpu_memory = false;
    int    sm_count   = 0; // streaming multiprocessors (NVIDIA) or compute units (AMD)
    size_t l2_bytes   = 0; // 0 when unknown
    int    warp_size  = 0; // 32 on NVIDIA and RDNA, 64 on CDNA and GCN
    size_t total_vram = 0;
    // the build has device code with the int8 tensor-core instruction (mma m16n8k32, NVIDIA Ampere and newer)
    bool int8_mma = false;
    // the build has device code with the FP4 tensor-core instruction (NVIDIA Blackwell 12.x)
    bool fp4_mma = false;
};

// ---- the property tests the rules are written with

inline bool is_nvidia(const props & d) {
    return d.v == vendor::nvidia;
}

// An NVIDIA GPU that shares the memory of the CPU, at or above a compute-capability floor.
inline bool nvidia_unified_at_least(const props & d, const int cc_floor) {
    return is_nvidia(d) && d.shares_cpu_memory && d.cc >= cc_floor;
}

// AMD RDNA3.5 (gfx1150 to gfx116f: the Ryzen AI and Strix Halo APUs).
inline bool amd_rdna3_5(const props & d) {
    return d.v == vendor::amd && d.cc >= 0x1150 && d.cc < 0x1170;
}

// ---- the measured floors

// The integrated NVIDIA devices with measurements of the unified-memory defaults: Jetson Thor (11.0) and GB10 (12.1).
// Below the floor (Jetson AGX Orin, 8.7) nothing is measured end to end; a rule that admits it must say so in the
// table of device_rules_test.cpp and in PATCHES.md.
constexpr int nvidia_unified_measured_cc = 1100;

// ---- the rules of the switches (the Automatic state of each one on a device)
//
// Each rule answers only "is this device one where the unset switch turns the patch on". The patch keeps its own
// tests of what the kernel needs (shapes, shared memory, warp size, the other switches it depends on).

// The rule of the unified-memory defaults: an NVIDIA GPU that shares the memory of the CPU, at or above the measured
// floor. It admits Jetson Thor and GB10, the devices of the measurements, and a later integrated NVIDIA GPU at or
// above 11.0; it does not admit a discrete card or Jetson AGX Orin.
inline bool nvidia_unified_measured(const props & d) {
    return nvidia_unified_at_least(d, nvidia_unified_measured_cc);
}

// The floor of the bit-identical switches whose op tests (test-backend-ops, the switch forced on and off) pass on
// Jetson AGX Orin (8.7): an NVIDIA GPU that shares the memory of the CPU at compute capability 8.0 or newer. Orin has
// no end-to-end speed measurement; the output is the same, so the risk is speed only.
constexpr int nvidia_unified_op_tested_cc = 800;

inline bool nvidia_unified_op_tested(const props & d) {
    return nvidia_unified_at_least(d, nvidia_unified_op_tested_cc);
}

// 0096 localai_li_small_tile (changes the output: keys in half precision for 2 to 7 tokens)
inline bool auto_li_small_tile(const props & d) {
    return nvidia_unified_measured(d);
}
// 0097 and 0124 localai_hc_norm (bit-identical); AMD RDNA3.5 measured on Strix Halo
inline bool auto_hc_norm(const props & d) {
    return nvidia_unified_measured(d) || amd_rdna3_5(d);
}
// 0320 localai_gdn_heads (changes the output: BF16 tensor-core tiles); acts only where localai_gdn_ninfer runs
inline bool auto_gdn_heads(const props & d) {
    return nvidia_unified_measured(d);
}
// 0322 localai_qkv_conv (bit-identical)
inline bool auto_qkv_conv(const props & d) {
    return nvidia_unified_op_tested(d); // Orin: op tests only
}
// 0327 localai_gdn_close_split (bit-identical); acts only where localai_glue runs
inline bool auto_gdn_close_split(const props & d) {
    return nvidia_unified_measured(d);
}
// 0134 localai_prefill_fusion (the exact fusions marked for Automatic)
inline bool auto_prefill_fusion(const props & d) {
    return nvidia_unified_op_tested(d); // Orin: op tests only
}
// An NVIDIA GPU of compute capability 11.0 that shares the memory of the CPU: Jetson Thor (the test that the patches
// 0026 and 0121 write as `cc == 1100 && integrated`). The Thor-only Automatic rules below use it.
inline bool nvidia_unified_thor(const props & d) {
    return is_nvidia(d) && d.shares_cpu_memory && d.cc == 1100;
}
// 0397 localai_top_k_chunk (bit-identical: the radix Top-K runs on chunks of rows whose scores fit in two thirds of the L2,
// each row keeps its selection). Automatic runs it on NVIDIA GPUs that share the memory of the CPU at compute capability
// 12.0 or newer (GB10). On GB10 the NemoChonk 16K prompt at the 4096-token chunk came 1.4% sooner; on Jetson Thor the
// chunked op was slower at most shapes (PATCHES.md), so Thor keeps the upstream chunk. Discrete cards were not measured.
inline bool auto_top_k_chunk(const props & d) {
    return nvidia_unified_at_least(d, 1200);
}
// 0366 localai_attn_glue (bit-identical: the output gate in the quantiser of wo, the q pad in the rope). Automatic runs
// it on the unified-memory class measured end to end: Jetson Thor and GB10. On GB10 (new pin, 8 boots) the 4K prompt was
// 1.4% faster, every round faster, and the 16K prompt 1.0% faster by the mean (3 of 4 rounds faster, the fourth 0.09%
// slower, inside the boot spread). Discrete cards were not measured.
inline bool auto_attn_glue(const props & d) {
    return nvidia_unified_measured(d);
}
// 0392 localai_int8_dense_tma (bit-identical: the int8 GEMM of 0122 with TMA loads). Automatic runs it on the unified-memory class (Jetson Thor and GB10, 11.0 or newer), measured on both (GB10 with Qwen4 and NemoChonk end to end; Jetson Thor with Qwen4, first token 2.4% shorter at 4K and 2.1% at 16K, nothing slower); discrete cards were not measured.
inline bool auto_int8_dense_tma(const props & d) { return nvidia_unified_measured(d); }
// 0367 localai_verify_ids (bit-identical: the greedy token of each verify row of speculative decoding is picked on the device
// by the reduction of 0108, a tie, NaN or infinity leaving the row to the host sampler). Automatic runs it on the unified-memory
// class measured end to end: Jetson Thor and GB10. On Thor the host argmax over the 248,320 logits of a row costs 0.2 ms per
// row and the GPU idles meanwhile: 8 streams 5.5% to 5.7% faster. On GB10 (2 boots per arm, ABBA) every group of 8 streams
// was faster (struct 3.7%, docs 2.3% by the mean), 1 stream 1.4% to 1.5% faster, no cell slower, and the row check compared
// 18,000 rows with no difference. A discrete card has its own memory and was not measured. The value 1 turns it on anywhere.
inline bool auto_verify_ids(const props & d) {
    return nvidia_unified_measured(d);
}
// 0377 localai_moe_reduce_order (bit-identical: the weighted sum of the routed experts with the blocks of one token
// together). Automatic runs it on an AMD RDNA3.5 GPU that shares the memory of the CPU (the Ryzen AI and Strix Halo
// APUs), where the upstream grid read a quarter of the memory bandwidth. A discrete AMD card was not measured and an
// NVIDIA GPU keeps the upstream grid; the value 1 turns it on anywhere.
inline bool auto_moe_reduce_order(const props & d) {
    return amd_rdna3_5(d) && d.shares_cpu_memory;
}
// 0390 localai_verify_ids_taps (bit-identical: the device pick of 0367 also in the verify steps that hand layer inputs to a
// block drafter of the DFlash family). The same class as 0367: Jetson Thor and GB10, where the host argmax of a row costs
// 0.2 ms and 0.08 ms and the GPU idles meanwhile. A discrete card has its own memory and was not measured.
inline bool auto_verify_ids_taps(const props & d) {
    return nvidia_unified_measured(d);
}
// 0154 localai_softcap_relu_sqr (bit-identical)
inline bool auto_softcap_relu_sqr(const props & d) {
    return nvidia_unified_op_tested(d); // Orin: op tests only
}
// extension localai_ext_hc_pre (bit-identical)
inline bool auto_ext_hc_pre(const props & d) {
    return nvidia_unified_op_tested(d); // Orin: op tests only
}
// extension localai_ext_hc_gate_tile (bit-identical; the kernel also needs int8 MMA, its shared memory and 256 tokens)
inline bool auto_ext_hc_gate_tile(const props & d) {
    return nvidia_unified_op_tested(d); // Orin: op tests only
}
// extension localai_ext_ffn_post (bit-identical)
inline bool auto_ext_ffn_post(const props & d) {
    return nvidia_unified_op_tested(d); // Orin: op tests only
}
// extension localai_ext_hc_few (bit-identical; the kernels also need a warp of 32)
inline bool auto_ext_hc_few(const props & d) {
    return nvidia_unified_op_tested(d); // Orin: op tests only
}
// extension localai_ext_q8_few (bit-identical: one q8_1 image of an input for the matmuls of a short step that read it)
inline bool auto_ext_q8_few(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_hc_few_pair (bit-identical: the down and inject rows of localai.hc.few in one few-row MMQ launch,
// patch 0341); measured on GB10 and, with localai_ext_hc_few_tr on, on Jetson Thor
inline bool auto_ext_hc_few_pair(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_hc_few_tr (bit-identical: the warp sums of the gate kernel of localai.hc.few reduced together)
inline bool auto_ext_hc_few_tr(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_moe_half (bit-identical: half a warp per short row in the MUL_MAT_ID mat-vec of 2 to 8 tokens)
inline bool auto_ext_moe_half(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_moe_tiles (bit-identical: persistent blocks over the expert tiles in use in the MUL_MAT_ID
// matmul of 9 to 32 tokens over NVFP4 experts). Measured faster on GB10, where the activations of these steps are FP4
// (12.0 and newer). Not measured on Jetson Thor (11.0, 8-bit activations). On a discrete card (RTX 5090) it measured
// 0.5% to 2.4% slower, so a discrete card is outside the rule.
constexpr int nvidia_unified_moe_tiles_cc = 1200;

inline bool auto_ext_moe_tiles(const props & d) {
    return nvidia_unified_at_least(d, nvidia_unified_moe_tiles_cc);
}
// extension localai_ext_gdn (bit-identical while 0109 and 0128 run; the node also needs both of them on)
inline bool auto_ext_gdn(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_gdp (bit-identical while 0128, 0320 and 0322 run; the node also needs them on)
inline bool auto_ext_gdp(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_hc_link (bit-identical; acts only where localai.hc.post or localai.ffn.post runs)
inline bool auto_ext_hc_link(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_qsa_pick (bit-identical: localai.qsa.pick and localai.qsa.mask, the block selection of a prompt)
inline bool auto_ext_qsa_pick(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_qsa_score (bit-identical: localai.qsa.score, the block scores of a prompt)
inline bool auto_ext_qsa_score(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_qsa_kv_max (bit-identical; acts only where localai_ext_qsa_pick runs)
inline bool auto_ext_qsa_kv_max(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_moe_down (bit-identical; the activation of a squared-ReLU MoE block in the quantise of the
// down product, prompt batches that take MMQ)
inline bool auto_ext_moe_down(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_head_screen (the greedy token is the same: the largest logit of each column keeps its bits; the
// other values of a greedy step are not read). The node needs the device greedy pick (Ampere and newer) and memory for
// its planes. Measured on Jetson Thor; a discrete card is outside the rule (it reads fewer bytes there too, but the
// planes take memory of the card and the kernel was not measured there).
inline bool auto_ext_head_screen(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_head_screen_rows (the greedy tokens are the same, as for localai_ext_head_screen): the screen for
// steps of 2 to 8 rows and for the verify rows of speculative decoding, and greedy requests take the device greedy pick
// so that the screen runs. The same rule as localai_ext_head_screen: NVIDIA with shared memory, compute capability 11.0 or
// newer; a discrete card is outside the rule (the planes take memory of the card).
inline bool auto_ext_head_screen_rows(const props & d) {
    return nvidia_unified_measured(d);
}
// 0365 localai_state_arena (same output): the host buffers of state saves in one pinned arena that is registered once.
// Measured on Jetson Thor and GB10. A discrete card is outside the rule: there the arena is host memory that the kernel cannot
// page out, and the copy over PCIe was not measured.
inline bool auto_state_arena(const props & d) {
    return nvidia_unified_measured(d);
}
// extension localai_ext_moe_mxfp4 (changes the output, measured at the accepted level on GB10): the MXFP4 form of
// localai.moe.fp4 needs the FP4 tensor-core instruction (cc 12.x) and keeps a copy of the expert weights, about as
// large as the experts. Automatic on an NVIDIA GPU that shares the CPU memory, cc 12.0 or newer, with the FP4
// instruction in the build; the memory rule of the node then decides at load time (the copy of all the layers and a
// margin must fit in the free memory). A discrete card is outside the rule: the node was not measured there, and for
// the model it was measured with the weights and the copy do not fit in the memory of one card.
inline bool auto_ext_moe_mxfp4(const props & d) {
    return nvidia_unified_at_least(d, 1200) && d.fp4_mma;
}
// extension localai_ext_rows16 (changes the output: 16-bit residual streams; its value 1 is this rule)
inline bool auto_ext_rows16(const props & d) {
    return nvidia_unified_measured(d);
}

// 0026 localai_mmvq_geom and 0121 localai_moe_groups (change the output in the last bits): Automatic runs them on
// Jetson Thor only, an NVIDIA GPU of compute capability 11.0 that shares the memory of the CPU (the test the two
// patches write as `cc == 1100 && integrated`). On GB10 mmvq_geom measured 2% to 4% slower in plain decode and
// moe_groups measured within noise, so neither is a default there. The Maximum rows of both switches use these
// two rules (max_rules()), so Maximum never admits a device that Automatic leaves out.
inline bool auto_mmvq_geom(const props & d) {
    return nvidia_unified_thor(d);
}
inline bool auto_moe_groups(const props & d) {
    return nvidia_unified_thor(d);
}

// ---- rules over all the devices of a load (grpc-server.cpp)

// Every GPU of the load shares the memory of the CPU, and there is at least one. gpus holds the GPU devices only
// (ggml device type GPU or IGPU). Discrete and mixed loads are false, a CPU load is false.
inline bool load_shares_cpu_memory(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!d.shares_cpu_memory) {
            return false;
        }
    }
    return true;
}

// 0350 localai_mtp_prompt_lite (same output): on for a load whose GPUs share the memory of the CPU and are either NVIDIA GPUs
// of compute capability 11.0 or newer or GPUs of another vendor that a compute backend named (AMD). Measured faster on
// the NVIDIA parts, and a little faster on a Strix Halo (first token 1% to 2% shorter, same decode speed, 2 rounds).
// On a discrete card the MTP block of a prompt costs little and the 512-token cell was a little slower, so it stays
// off there.
inline bool auto_mtp_prompt_lite(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!nvidia_unified_at_least(d, 1100) && !(d.v == vendor::amd && d.shares_cpu_memory)) {
            return false;
        }
    }
    return true;
}

// localai_prompt_chunk, the rule of the device class (prompt_chunk.h; changes the output as any change of the batch
// size): the 4096 chunk with the variable unset, for a load whose model has a measured architecture
// (prompt_chunk_arch_measured), with one slot or with the step limit of localai_prompt_chunk_slots (several slots: the
// chunk is held only in steps where no slot decodes). On for a load whose GPUs are NVIDIA GPUs that share the memory of the CPU, compute
// capability 11.0 or newer, where it was measured faster. A discrete card keeps 2048: there the micro-batch of 2048
// already fills the GPU and it was not measured.
inline bool auto_prompt_chunk_one_slot(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!nvidia_unified_measured(d)) {
            return false;
        }
    }
    return true;
}

// 0251 localai_yield_park (same output): on for a load whose GPUs share the memory of the CPU
inline bool auto_yield_park(const std::vector<props> & gpus) {
    return load_shares_cpu_memory(gpus);
}
// 0356 localai_fast_logprobs (the probabilities of log-probabilities differ in the last digits, the tokens do not):
// on for a load whose GPUs share the memory of the CPU, where it was measured. A discrete card and a CPU load keep the
// exact path until they are measured.
inline bool auto_fast_logprobs(const std::vector<props> & gpus) {
    return load_shares_cpu_memory(gpus);
}

// 0361 localai_prompt_lane (a long prompt read in a second context beside the decoding slots): off for every load.
// It costs a second context (memory for the context of one slot and a host buffer) and makes the prompt a few
// percent slower where the GPU shares the memory of the CPU, for a decode rate that holds better while the prompt is
// read. It is a prototype and stays a choice on every load; the CPU is not measured.
constexpr bool prompt_lane_on_shared_memory = false;
constexpr bool prompt_lane_on_own_memory    = false;
inline bool auto_prompt_lane(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    return load_shares_cpu_memory(gpus) ? prompt_lane_on_shared_memory : prompt_lane_on_own_memory;
}

// localai_gpu_sample_temp (backend_sampling.h; the seeded token can differ): the same load rule, and no drafting,
// which backend_sampling.h tests
inline bool auto_gpu_sample_temp(const std::vector<props> & gpus) {
    return load_shares_cpu_memory(gpus);
}

// localai_gpu_sample_penalty (backend_sampling.h; a near tie can break the other way with a repeat penalty): the same
// load rule as the temperature chain, and no drafting
inline bool auto_gpu_sample_penalty(const std::vector<props> & gpus) {
    return load_shares_cpu_memory(gpus);
}

// localai_draft_quant (draft_quant.h; the target checks every draft token): the BF16 and F16 matrices of a drafter
// are quantized once to Q8_0 next to it (quantized and F32 tensors keep their type) and that copy is loaded. On for a load whose GPUs are NVIDIA GPUs that share the memory of
// the CPU, compute capability 11.0 or newer, where the drafter's weight reads are a measured part of the round. A
// discrete card loads the drafter as it is until it is measured.
inline bool auto_draft_quant(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!nvidia_unified_at_least(d, 1100)) {
            return false;
        }
    }
    return true;
}

// localai_dflash_one_stream (draft_policy.h, mode_params::one_fixed_len; drafting only changes how many tokens the model
// checks at once): a DFlash-family drafter at one decoding stream drafts a fixed block at every step instead of the
// arms of automatic mode, which rest the drafter between drafts. On for a load whose GPUs are NVIDIA GPUs that share
// the memory of the CPU, compute capability 11.0 or newer, where it was measured faster. A discrete card keeps the
// arms until it is measured.
inline bool auto_dflash_one_stream(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!nvidia_unified_at_least(d, 1100)) {
            return false;
        }
    }
    return true;
}

// localai_mtp_len_tune (draft_policy.h, same output: drafting only changes how many tokens the model checks at once):
// the draft length of an MTP head is measured on the machine instead of fixed. On for a load whose every GPU is an
// NVIDIA card with its own memory (measured on an RTX 5090). A GPU with its own memory of another vendor keeps the
// controller of automatic mode: it was not measured. The GPUs that share the memory of the CPU keep fixed lengths
// (Jetson Thor and GB10, and auto_mtp_shared_fixed below).
inline bool auto_mtp_len_tune(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!is_nvidia(d) || d.shares_cpu_memory) {
            return false;
        }
    }
    return true;
}

// localai_mtp_vocab_paired for an MTP head in a separate draft file (draft_vocab_policy.h; same output: the shortlist only
// changes which tokens the drafter scores, the model verifies every draft token over the full vocabulary). The guard of
// the draft vocabulary compares the shortlist and the full head in paired probes, with a cost rule and a vote of two
// probes, in place of the windows that flip on noise. On for a load whose GPUs are NVIDIA GPUs that share the memory of
// the CPU, compute capability 11.0 or newer: there the 262K-token head of the draft file reads 1.6 GB at every drafted
// token and costs about 6 ms of a 12 ms draft. The windows of the earlier rule already held the shortlist for most of a run
// on Jetson Thor (NemoChonk), so the paired probes change the speed little there; they remove the flips to the full head. A discrete card keeps the windows until it is measured (a head inside the model file has its own
// rule, see grpc-server.cpp).
inline bool auto_mtp_file_vocab_paired(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!nvidia_unified_at_least(d, 1100)) {
            return false;
        }
    }
    return true;
}

// localai_mtp_one_stream and localai_mtp_vocab_paired on a GPU that shares the memory of the CPU and is not NVIDIA
// (an AMD APU), a model with its MTP head inside the file (draft_policy.h, same output). The drafter drafts a fixed
// length of 3 tokens at every step of one stream, the draft vocabulary guard compares its two heads on the same replies,
// and from two streams the fixed drafts of the GB10 policy apply. The NVIDIA parts that share memory keep their own
// rules: GB10 and Jetson Thor in grpc-server.cpp.
// Measured on a Strix Halo (Qwen4-35B-A3B IQ2_XS): automatic mode, which drafts up to 6 tokens and flips between
// lengths, decoded below stock llama.cpp at depth 2 on two of three documents, and a fixed length did not.
inline bool auto_mtp_shared_fixed(const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (d.v == vendor::none || d.v == vendor::other || is_nvidia(d) || !d.shares_cpu_memory) {
            return false;
        }
    }
    return true;
}

// ---- the Maximum level of a speed row
//
// The model editor's Maximum level writes one option per row (localai_maximum_prompts, localai_maximum_replies)
// and leaves the switches of the row unset. grpc-server.cpp then turns on each switch of that row whose class
// admits every GPU of the load, unless the model or the environment set the switch. A switch gets nothing from
// Maximum on a class where its Maximum effect was not measured. Add a class here only with a measurement, and
// give its source.

enum class speed_row { prompts, replies };

struct max_rule {
    const char * option;               // the switch (patch_switches.h)
    speed_row    row;
    bool (*admits)(const props &);     // the device class where Maximum turns it on
    const char * measured;             // where that class was measured
};

// 0391 localai_gdn_z_bf16: Maximum runs it on NVIDIA GPUs that share the memory of the CPU at compute capability 12.0 or
// newer (GB10). On Jetson Thor (11.0) the prompts were 0.3% to 0.9% shorter, but speculative decoding with MTP on the
// structured prompts was 5.3% slower (4 boots, both boots with the switch under both boots without), so Thor keeps it off.
inline bool max_gdn_z_bf16(const props & d) {
    return nvidia_unified_at_least(d, 1200);
}

// 0396 localai_int8_dense_early: Maximum runs it on NVIDIA GPUs that share the memory of the CPU at compute capability 12.0 or
// newer (GB10). On Jetson Thor (11.0) the prompts were 1.8% to 3.4% shorter, but speculative decoding with MTP on the
// structured prompts was 5% to 11% slower on the same prompts (2 boots per arm, outside the spread of the repeated rounds), so
// Thor keeps it off.
inline bool max_int8_dense_early(const props & d) {
    return nvidia_unified_at_least(d, 1200);
}

// localai_ext_head_sketch: the GPUs of the measurements (NVIDIA that shares the memory of the CPU, 11.0 or newer) and an
// AMD RDNA3.5 GPU that shares it (the Ryzen AI and Strix Halo APUs, wave size 32).
inline bool max_head_sketch(const props & d) {
    return nvidia_unified_measured(d) || (amd_rdna3_5(d) && d.shares_cpu_memory);
}

inline const std::vector<max_rule> & max_rules() {
    // The Maximum rows were measured on Jetson Thor and GB10 (PATCHES.md, the speed rows and the rules of each
    // patch). Nothing else is admitted yet. mmvq_geom and moe_groups follow their Automatic rules (Thor only): on GB10
    // mmvq_geom loses 2% to 4% of plain decode and moe_groups is within noise, so Maximum leaves both off there.
    // On the RTX 5090 (cc 12.0, 3 alternated rounds): mmvq_geom loses 3% decode
    // alone and 14% with int8_dense_wide under MTP, so both stay out; int8_dense and gdn_ninfer move the output past
    // the accepted KL; li_small_tile, moe_groups, prompt_chunk and gdn_heads have one round only; ext_moe_fp4 and
    // ext_rows16 do not run on 12.0. Admit a discrete class here only with a measurement of more than one round.
    static const std::vector<max_rule> rules = {
        { "localai_int8_dense",      speed_row::prompts, nvidia_unified_measured, "0122 rules, Thor and GB10" },
        { "localai_gdn_ninfer",      speed_row::prompts, nvidia_unified_measured, "0128 rules, Thor and GB10" },
        { "localai_gdn_heads",       speed_row::prompts, nvidia_unified_measured, "0320 rules, Thor and GB10" },
        { "localai_ext_moe_fp4",     speed_row::prompts, nvidia_unified_measured, "localai.moe.fp4 rules, GB10; the node declines without FP4" },
        { "localai_int8_dense_wide", speed_row::prompts, nvidia_unified_measured, "0146 rules, Thor and GB10" },
        { "localai_ext_rows16",      speed_row::prompts, nvidia_unified_measured, "rows16 rules, Thor and GB10" },
        { "localai_gdn_qkv_bf16",    speed_row::prompts, nvidia_unified_measured, "0376 rules, Thor and GB10" },
        { "localai_gdn_z_bf16",      speed_row::prompts, max_gdn_z_bf16,          "0391 rules, GB10; Thor MTP struct1 5.3% slower" },
        { "localai_int8_dense_early", speed_row::prompts, max_int8_dense_early,    "0396 rules, GB10; Thor MTP struct1 5% to 11% slower" },
        { "localai_prompt_chunk",    speed_row::prompts, nvidia_unified_measured, "prompt chunk rules, GB10 and Thor" },
        { "localai_mmvq_geom",       speed_row::replies, auto_mmvq_geom,          "0026 rules, Thor only (the Automatic rule); GB10 plain decode 2% to 4% slower" },
        { "localai_li_small_tile",   speed_row::replies, nvidia_unified_measured, "0096 rules, Thor and GB10" },
        { "localai_moe_groups",      speed_row::replies, auto_moe_groups,         "0121 rules, Thor only (the Automatic rule); GB10 within noise" },
        { "localai_ext_head_sketch", speed_row::replies, max_head_sketch,          "head sketch, Thor and GB10 (op microbench), Strix Halo (op microbench and 1-stream served decode)" },
    };
    return rules;
}

// Whether Maximum turns the switch on for this load: at least one GPU, and the class admits every one.
inline bool max_admits(const max_rule & r, const std::vector<props> & gpus) {
    if (gpus.empty()) {
        return false;
    }
    for (const props & d : gpus) {
        if (!r.admits(d)) {
            return false;
        }
    }
    return true;
}

// Turns on the Maximum steps of one row for a load. gpus_fn returns the GPU devices of the load; skip(rule) says
// that the step is not Maximum's to turn on (the model or the environment set it, or this build has no such
// switch); turn_on(rule) writes the variable of the step. Returns the number of steps turned on.
//
// The order matters and the test holds it: the devices are asked once, before the first turn_on, and only when a
// step is a candidate. gpus_fn must not run any switch reader or build the patch report, because the patches read
// each variable once, the first time their code runs, and the report fixes its text at its first call: a variable
// written after that is not seen by the readers that already ran, and the report shows the step as off.
template <class GpusFn, class SkipFn, class OnFn>
inline int apply_maximum(speed_row row, GpusFn && gpus_fn, SkipFn && skip, OnFn && turn_on) {
    const std::vector<props> * gpus = nullptr;
    int turned = 0;
    for (const max_rule & m : max_rules()) {
        if (m.row != row || skip(m)) {
            continue;
        }
        if (gpus == nullptr) {
            gpus = &gpus_fn();
        }
        if (!max_admits(m, *gpus)) {
            continue;
        }
        turn_on(m);
        turned++;
    }
    return turned;
}

// ---- the memory a device can take now

// A GPU that shares the memory of the CPU can also take the pages that the kernel gives back on demand (the file
// cache). The free memory that the driver reports leaves these pages out, so after a large file was read it is far
// below what an allocation can get. `meminfo` is the text of /proc/meminfo. Returns the MemAvailable line in bytes.
// Returns 0 when the line is missing, and when huge pages are reserved: the estimate of the kernel does not describe
// that pool.
inline size_t meminfo_available_bytes(const char * meminfo) {
    if (meminfo == nullptr) {
        return 0;
    }
    unsigned long long available_kb = 0;
    unsigned long long huge_pages   = 0;
    bool have_available = false;
    for (const char * line = meminfo; *line != '\0';) {
        unsigned long long v = 0;
        if (std::sscanf(line, "MemAvailable: %llu kB", &v) == 1) {
            available_kb   = v;
            have_available = true;
        } else if (std::sscanf(line, "HugePages_Total: %llu", &v) == 1) {
            huge_pages = v;
        }
        const char * next = std::strchr(line, '\n');
        if (next == nullptr) {
            break;
        }
        line = next + 1;
    }
    if (!have_available || huge_pages != 0) {
        return 0;
    }
    return (size_t) available_kb * 1024;
}

// The free memory a rule may count on for a new allocation: the value of the driver, or the estimate of the kernel
// when the device shares the memory of the CPU and that estimate is larger.
inline size_t free_memory_for_allocation(const props & d, const size_t driver_free, const size_t kernel_available) {
    return d.shares_cpu_memory && kernel_available > driver_free ? kernel_available : driver_free;
}

} // namespace localai_dev
