#!/bin/bash

set -e


## Patches

## Apply the `*.patch` files of the `patches` directory, in name order. Runs
## under set -e so a rejected patch aborts the build here, loudly, instead of
## surfacing later as a confusing compile error. A missing or empty patches
## dir is a no-op. Other files in the directory are not applied. See PATCHES.md.
if [ -d "patches" ]; then
    for patch in patches/*.patch; do
        [ -e "$patch" ] || continue
        echo "Applying patch $patch"
        patch -d llama.cpp/ -p1 < "$patch"
    done
fi

## Prefill framework (patches/0134). Each fusion family is a file of its own,
## ggml-cuda/localai-pf-fam-<name>.cu, with a function localai_pf_family_<name>()
## that registers it. Nothing else references that file, so a static ggml-cuda
## library would drop it: list the families for the registry to call. Forks
## without the patches have no localai-pf.cuh and get nothing.
PF_DIR=llama.cpp/ggml/src/ggml-cuda
if [ -f "$PF_DIR/localai-pf.cuh" ]; then
    : > "$PF_DIR/localai-pf-families.inc"
    for fam in "$PF_DIR"/localai-pf-fam-*.cu; do
        [ -e "$fam" ] || continue
        name=$(basename "$fam" .cu)
        echo "LOCALAI_PF_FAMILY(${name#localai-pf-fam-})" >> "$PF_DIR/localai-pf-families.inc"
    done
    echo "Prefill framework families: $(tr '\n' ' ' < "$PF_DIR/localai-pf-families.inc")"
fi

## The LocalAI ggml extension (ggml-ext/): fused ops that the model builder
## emits, as our own source files plus a few hook lines in upstream files. Runs
## after the patches because its hooks sit next to lines the series adds.
## A build that carries the series (a patches directory with patches) gets the
## extension or stops here, loudly: a missing hook site or a moved anchor is an
## error, never a silent skip. A build without the series is a fork tree
## without the patches directory: it has none of the hook sites, and the skip is
## logged. See ggml-ext/README.md.
if [ -d "ggml-ext" ]; then
    if ls patches/*.patch > /dev/null 2>&1; then
        echo "Applying the LocalAI ggml extension"
        bash ggml-ext/hooks/apply-hooks.sh llama.cpp
        bash ggml-ext/hooks/check-hooks.sh llama.cpp
    else
        echo "Skipping the LocalAI ggml extension: this build has no patch series (a fork tree)"
    fi
fi

## Paged serving policy (serving_policy.h). patches/0002-paged-serving.patch
## includes it from tools/server/server-context.cpp, so it goes next to that
## file before the copy below. Forks that drop the patches still get the
## header: grpc-server.cpp includes it for the option checks.
cp -r serving_policy.h llama.cpp/tools/server/
## Disk prompt cache policy (prompt_cache_policy.h). patches/0007 includes it
## from tools/server/server-slot-sched.cpp; grpc-server.cpp includes it for the
## option checks.
cp -r prompt_cache_policy.h llama.cpp/tools/server/
## Adaptive draft length policy (draft_policy.h). patches/0017 includes it from
## tools/server/server-context.cpp.
cp -r draft_policy.h llama.cpp/tools/server/
## n-gram drafting by default and its self-off rule (ngram_gate.h). patches/0093 includes it
## from tools/server/server-context.cpp.
cp -r ngram_gate.h llama.cpp/tools/server/
cp -r mtp_lookup.h llama.cpp/tools/server/
## Prompt lane (prompt_lane.h). patches/0361 includes it from tools/server/server-context.cpp.
cp -r prompt_lane.h llama.cpp/tools/server/
## Host stage counters (hostprof.h). patches/0230 includes it from tools/server/server-context.cpp
## and from src/llama-context.cpp.
cp -r hostprof.h llama.cpp/tools/server/
cp -r hostprof.h llama.cpp/src/
## Draft vocabulary trim policy (draft_vocab_policy.h). patches/0019 includes it
## from common/speculative.cpp and tools/server/server-context.cpp (the server
## finds it through the include path of common); grpc-server.cpp parses the
## option with it.
cp -r draft_vocab_policy.h llama.cpp/common/
## MTP prompt tail (mtp_prompt_tail.h). patches/0359 includes it from
## common/speculative.cpp.
cp -r mtp_prompt_tail.h llama.cpp/common/
## Device rules of the automatic switch defaults (device_rules.h): the CUDA and HIP
## patches and the ggml extension include the rules and the device properties of
## ggml-cuda (device_props_cuda.cuh) from ggml/src/ggml-cuda/; grpc-server.cpp
## includes the rules for the load-wide defaults. The test is device_rules_test.
cp device_rules.h llama.cpp/ggml/src/ggml-cuda/localai-device-rules.h
cp device_props_cuda.cuh llama.cpp/ggml/src/ggml-cuda/localai-device-props.cuh
cp device_rules.h device_rules_test.cpp llama.cpp/tools/grpc-server/

## MoE streaming engine (patches/0082 and later). The read planning and the
## fit_stream policy are header-only and unit tested here (moe_stream_io_test.cpp,
## moe_stream_policy_test.cpp); the patches include them from src/ and common/.
cp -r moe_stream_io.h llama.cpp/src/
cp -r moe_stream_policy.h llama.cpp/common/
cp -r resident_expert_fit.h llama.cpp/common/
cp -r engram_fit.h llama.cpp/common/
## Logical batch of a model that skips its last layers (patches/0344).
cp -r prompt_sweep.h llama.cpp/common/
cp -r engram_metadata.h llama.cpp/common/
## Shard list of a split GGUF (patches/0325): the patches include it from common/.
cp -r gguf_shards.h llama.cpp/common/
cp -r engram_placement.h llama.cpp/common/
## GGUF files of the ds4 engine (patches/0348): the model loader and the header readers of common/ include it.
cp -r ds4_gguf.h ds4_chat_template.h ds4_engram_row.h llama.cpp/src/
cp -r ds4_gguf.h ds4_chat_template.h ds4_engram_row.h llama.cpp/common/

## Apple RDMA link fixup.

## ggml-rpc hands Apple's librdma to the linker with
## target_link_options(ggml-rpc PRIVATE "LINKER:-weak_library,..."). Link options are not
## a usage requirement of a static library, so in our BUILD_SHARED_LIBS=OFF build the flag
## dies with libggml-rpc.a and every ibv_* symbol transport-apple.cpp reaches for comes out
## undefined when grpc-server and ggml-rpc-server link. Re-declare the same weak link as
## INTERFACE so it travels to whoever links the static library.
##
## Guarded on the marker so a second prepare.sh over the same checkout is a no-op, and on
## GGML_RPC_RDMA_APPLE so forks that branched before the Apple RDMA transport are
## left alone.
RPC_CMAKE=llama.cpp/ggml/src/ggml-rpc/CMakeLists.txt
if [ -f "$RPC_CMAKE" ] && grep -q "GGML_RPC_RDMA_APPLE" "$RPC_CMAKE" && ! grep -q "LOCALAI_RDMA_IFACE" "$RPC_CMAKE"; then
    echo "==> ggml-rpc carries the Apple RDMA transport, re-declaring its weak librdma link as INTERFACE"
    cat >> "$RPC_CMAKE" <<'EOF'

# LOCALAI_RDMA_IFACE: added by backend/cpp/llama-cpp/prepare.sh
if (GGML_RPC_RDMA AND APPLE AND NOT BUILD_SHARED_LIBS)
    target_link_options(ggml-rpc INTERFACE "LINKER:-weak_library,${RDMA_LIB}")
endif()
EOF
fi

for file in $(ls llama.cpp/tools/server/); do
    cp -rfv llama.cpp/tools/server/$file llama.cpp/tools/grpc-server/
done

cp -r CMakeLists.txt llama.cpp/tools/grpc-server/
cp -r grpc-server.cpp llama.cpp/tools/grpc-server/
cp -r decision_compat.h llama.cpp/tools/grpc-server/
cp -r decision_images.h llama.cpp/tools/grpc-server/
# Model-load diagnostics (included by grpc-server.cpp) and their standalone
# regression test.
cp -r model_load_error.h llama.cpp/tools/grpc-server/
cp -r model_load_error_test.cpp llama.cpp/tools/grpc-server/
# Shared message-reconstruction helpers (included by grpc-server.cpp) and their
# unit test (compiled only when -DLLAMA_GRPC_BUILD_TESTS=ON).
cp -r message_content.h llama.cpp/tools/grpc-server/
cp -r message_content_test.cpp llama.cpp/tools/grpc-server/
# Generic passthrough parser staging and its standalone regression test.
cp -r passthrough_options.h llama.cpp/tools/grpc-server/
cp -r passthrough_options_test.cpp llama.cpp/tools/grpc-server/
# Prompt-cache hit count extraction (included by grpc-server.cpp) and its
# standalone regression test (issue #13006).
cp -r cached_tokens.h llama.cpp/tools/grpc-server/
cp -r cached_tokens_test.cpp llama.cpp/tools/grpc-server/
# TTS request validation (included by grpc-server.cpp) and its standalone
# regression test.
cp -r tts_request_options.h llama.cpp/tools/grpc-server/
cp -r tts_request_options_test.cpp llama.cpp/tools/grpc-server/
# Transcription prompt construction (included by grpc-server.cpp) and its
# standalone regression test.
cp -r transcription_prompt.h llama.cpp/tools/grpc-server/
cp -r transcription_prompt_test.cpp llama.cpp/tools/grpc-server/
# Thread-count default normalization and its standalone regression test.
cp -r thread_params.h llama.cpp/tools/grpc-server/
cp -r thread_params_test.cpp llama.cpp/tools/grpc-server/
# Slot-count resolution (option over LLAMACPP_PARALLEL) and its standalone
# regression test.
cp -r parallel_params.h llama.cpp/tools/grpc-server/
cp -r parallel_params_test.cpp llama.cpp/tools/grpc-server/
# backend_sampling option parsing and the auto decision, and their standalone
# regression test.
cp -r backend_sampling.h llama.cpp/tools/grpc-server/
cp -r backend_sampling_test.cpp llama.cpp/tools/grpc-server/
# grammar_engine option parsing and the grammar choice, and their standalone
# regression test.
cp -r grammar_engine.h llama.cpp/tools/grpc-server/
cp -r grammar_engine_test.cpp llama.cpp/tools/grpc-server/
# Check of patches/0008 against every chat template of the tree (ctest only, see CMakeLists.txt).
cp -r llg_template_grammars_check.cpp llama.cpp/tools/grpc-server/
# Check of patches/0011 against the Gemma 4 chat template (ctest only, see CMakeLists.txt).
cp -r gemma4_thinking_check.cpp llama.cpp/tools/grpc-server/
# moe_cache_mib option parsing and its standalone regression test.
cp -r moe_cache_option.h llama.cpp/tools/grpc-server/
# ban_scripts token test (included by grpc-server.cpp) and its standalone
# regression test.
cp -r ban_scripts.h llama.cpp/tools/grpc-server/
cp -r ban_scripts_test.cpp llama.cpp/tools/grpc-server/
# logit_bias_file and the order of the model biases (included by
# grpc-server.cpp), and their standalone regression test.
cp -r model_bias.h llama.cpp/tools/grpc-server/
cp -r model_bias_test.cpp llama.cpp/tools/grpc-server/
# Memory fit report and the gpu_layers mapping (included by grpc-server.cpp),
# and their standalone regression test.
cp -r fit_report.h llama.cpp/tools/grpc-server/
cp -r fit_report_test.cpp llama.cpp/tools/grpc-server/
cp engram_metadata_check.cpp llama.cpp/tools/grpc-server/
cp engram_loader_check.cpp llama.cpp/tools/grpc-server/
cp gguf_shards_check.cpp llama.cpp/tools/grpc-server/
cp ds4_gguf.h ds4_chat_template.h ds4_engram_row.h ds4_gguf_check.cpp ds4_engram_row_test.cpp llama.cpp/tools/grpc-server/
# Value parsers for the reasoning, n_cpu_ffn and speculative draft options, and their test.
cp -r option_parse.h llama.cpp/tools/grpc-server/
cp -r option_parse_test.cpp llama.cpp/tools/grpc-server/
# Unit tests of headers the patches carry into src/ and common/: the test
# targets in CMakeLists.txt build them from this directory, with the header
# next to them.
cp -r draft_vocab_policy.h draft_vocab_policy_test.cpp llama.cpp/tools/grpc-server/
cp -r draft_quant.h draft_quant_test.cpp llama.cpp/tools/grpc-server/
cp -r moe_stream_io.h moe_stream_io_test.cpp llama.cpp/tools/grpc-server/
cp -r moe_stream_policy.h moe_stream_policy_test.cpp llama.cpp/tools/grpc-server/
cp -r prompt_sweep.h prompt_sweep_test.cpp llama.cpp/tools/grpc-server/
cp -r mtp_prompt_tail.h mtp_prompt_tail_test.cpp llama.cpp/tools/grpc-server/
# Runtime switches of the LocalAI patches (option -> environment variable) and their test.
cp -r patch_switches.h llama.cpp/tools/grpc-server/
cp -r patch_switches_test.cpp llama.cpp/tools/grpc-server/
# What the hardware is and what each patch switch does on it (engine_defaults
# of the load result) and its standalone regression test.
cp -r patch_report.h llama.cpp/tools/grpc-server/
cp -r patch_report_test.cpp llama.cpp/tools/grpc-server/
# Prefill fusion recipes (included by grpc-server.cpp) and their standalone test.
cp -r prefill_recipes.h llama.cpp/tools/grpc-server/
cp -r prefill_recipes_test.cpp llama.cpp/tools/grpc-server/
cp -r moe_cache_option_test.cpp llama.cpp/tools/grpc-server/
# Parent-death watcher (included by grpc-server.cpp) and its standalone unit
# test (run via backend/cpp/run-unit-tests.sh; also buildable under ctest).
cp -r parent_watch.h llama.cpp/tools/grpc-server/
cp -r parent_watch_test.cpp llama.cpp/tools/grpc-server/
# Dead-stream tracker (included by grpc-server.cpp) and its standalone unit
# test (run via backend/cpp/run-unit-tests.sh; also buildable under ctest).
cp -r stream_replies.h stream_replies_test.cpp llama.cpp/tools/grpc-server/
cp -r stream_peer.h llama.cpp/tools/grpc-server/
cp -r stream_peer_test.cpp llama.cpp/tools/grpc-server/
# Conversation logic of AudioToAudioStream (included by grpc-server.cpp), its
# standalone unit test, and the check against the real LFM3 chat template
# (ctest only, see CMakeLists.txt).
cp -r realtime_session.h llama.cpp/tools/grpc-server/
cp sophon_session.h sophon_runtime.h sophon_dialogue.h sophon_session_test.cpp sophon_dialogue_test.cpp llama.cpp/tools/grpc-server/
cp -r realtime_session_test.cpp llama.cpp/tools/grpc-server/
cp -r realtime_chat_check.cpp llama.cpp/tools/grpc-server/
cp -r prompt_cache_disk_check.cpp llama.cpp/tools/grpc-server/
# Slot cache save/restore helpers (included by grpc-server.cpp) and their
# unit test (compiled only when -DLLAMA_GRPC_BUILD_TESTS=ON).
cp -r slot_cache.h llama.cpp/tools/grpc-server/
# Paged serving policy and its standalone unit test (run-unit-tests.sh).
cp -r serving_policy_test.cpp llama.cpp/tools/grpc-server/
# Disk prompt cache policy test (run-unit-tests.sh).
cp -r prompt_cache_policy_test.cpp llama.cpp/tools/grpc-server/
# Adaptive draft length policy test (run-unit-tests.sh).
cp -r draft_policy_test.cpp llama.cpp/tools/grpc-server/
cp -r ngram_gate.h ngram_gate_test.cpp llama.cpp/tools/grpc-server/
cp -r mtp_lookup.h mtp_lookup_test.cpp llama.cpp/tools/grpc-server/
cp -r draft_vocab_policy.h draft_vocab_policy_test.cpp llama.cpp/tools/grpc-server/
cp -r draft_quant.h draft_quant_test.cpp llama.cpp/tools/grpc-server/
cp -r slot_cache_test.cpp llama.cpp/tools/grpc-server/
# Load progress tracker of the LoadProgress RPC (included by grpc-server.cpp)
# and its standalone unit test.
cp -r load_progress.h llama.cpp/tools/grpc-server/
cp -r load_progress_test.cpp llama.cpp/tools/grpc-server/
# The prompt chunk of the Maximum level (included by grpc-server.cpp) and its unit test.
cp -r prompt_chunk.h prompt_chunk_test.cpp llama.cpp/tools/grpc-server/
# The prompt lane rules of patches/0361 and their unit test.
cp -r prompt_lane.h prompt_lane_test.cpp llama.cpp/tools/grpc-server/
cp -rfv llama.cpp/vendor/nlohmann/json.hpp llama.cpp/tools/grpc-server/
cp -rfv llama.cpp/vendor/cpp-httplib/httplib.h llama.cpp/tools/grpc-server/

## Fork-skew probe. Upstream folded common_params::use_mmap / use_mlock /
## use_direct_io into a single `load_mode` enum (ggml-org/llama.cpp#20834).
## A fork that branched before that change may compile the same grpc-server.cpp, so the field set is decided from the
## checkout in front of us rather than from a per-fork build flag: the flavor
## targets disagree on whether they forward CMAKE_ARGS or EXTRA_CMAKE_ARGS, and
## probing heals itself the moment a fork rebases past the refactor.
if grep -q "LLAMA_LOAD_MODE_MMAP" llama.cpp/include/llama.h; then
    echo "==> llama.cpp carries the load-mode enum, using common_params::load_mode"
    LEGACY_LOAD_MODE=0
else
    echo "==> llama.cpp predates the load-mode enum, using the legacy mmap/mlock/direct-io booleans"
    LEGACY_LOAD_MODE=1
fi
# Device-aware load mode (LLAMA_LOAD_MODE_AUTO, ggml-org/llama.cpp#26081).
# Forks that have the enum but branched before AUTO fall back to MMAP.
if grep -q "LLAMA_LOAD_MODE_AUTO" llama.cpp/include/llama.h; then
    HAS_LOAD_MODE_AUTO=1
else
    HAS_LOAD_MODE_AUTO=0
fi
if grep -q "server_metrics metrics;" llama.cpp/tools/server/server-task.h; then
    HAS_SERVER_METRICS=1
else
    HAS_SERVER_METRICS=0
fi
if grep -q "mtmd_helper_init_opt" llama.cpp/tools/mtmd/mtmd-helper.h; then
    HAS_MTMD_INIT_OPT=1
else
    HAS_MTMD_INIT_OPT=0
fi
if grep -q "llm_add_n_cpu_ffn_overrides" llama.cpp/common/common.h; then
    HAS_N_CPU_FFN_HELPER=1
else
    HAS_N_CPU_FFN_HELPER=0
fi
# Dense FFN spill (--n-cpu-ffn, LLM_FFN_DENSE_REGEX). Forks that branched earlier lack the regex.
if grep -q "LLM_FFN_DENSE_REGEX" llama.cpp/common/common.h; then
    HAS_N_CPU_FFN_DENSE=1
else
    HAS_N_CPU_FFN_DENSE=0
fi
# Per-slot context limit (--kv-unified-per-slot).
if grep -q "kv_unified_per_slot" llama.cpp/common/common.h; then
    HAS_KV_UNIFIED_PER_SLOT=1
else
    HAS_KV_UNIFIED_PER_SLOT=0
fi
# Draft context micro-batch (--spec-draft-n-ubatch), draft sampling mode
# (--spec-draft-sampling) and draft devices (--spec-draft-device).
if grep -q "speculative.draft.n_ubatch" llama.cpp/common/arg.cpp; then
    HAS_SPEC_DRAFT_N_UBATCH=1
else
    HAS_SPEC_DRAFT_N_UBATCH=0
fi
if grep -q "speculative.draft.probabilistic" llama.cpp/common/arg.cpp; then
    HAS_SPEC_DRAFT_SAMPLING=1
else
    HAS_SPEC_DRAFT_SAMPLING=0
fi
if grep -q '"--spec-draft-device"' llama.cpp/common/arg.cpp; then
    HAS_SPEC_DRAFT_DEVICE=1
else
    HAS_SPEC_DRAFT_DEVICE=0
fi
# Draft type auto-detection from the draft GGUF (common_speculative_types_from_gguf).
if grep -q "common_speculative_types_from_gguf" llama.cpp/common/speculative.h; then
    HAS_SPEC_TYPES_FROM_GGUF=1
else
    HAS_SPEC_TYPES_FROM_GGUF=0
fi
# MoE expert GPU cache (--moe-cache-mib). Forks that branched earlier lack the field.
if grep -q "moe_cache_size" llama.cpp/common/common.h; then
    HAS_MOE_CACHE=1
else
    HAS_MOE_CACHE=0
fi
# Share of MoE cache misses computed on the CPU (--moe-cache-cpu-share). Older forks lack the field.
if grep -q "moe_cache_cpu_share" llama.cpp/common/common.h; then
    HAS_MOE_CACHE_CPU_SHARE=1
else
    HAS_MOE_CACHE_CPU_SHARE=0
fi
# On-demand tensor reading (--lazy-mode). Forks that branched earlier lack the field.
if grep -q "llama_lazy_mode lazy_mode" llama.cpp/common/common.h; then
    HAS_LAZY_MODE=1
else
    HAS_LAZY_MODE=0
fi
# Realtime conversations (SERVER_TASK_TYPE_REALTIME, server-realtime.cpp).
# Forks that branched before the upstream realtime split lack the task type.
if grep -q "SERVER_TASK_TYPE_REALTIME" llama.cpp/tools/server/server-task.h; then
    HAS_REALTIME=1
else
    HAS_REALTIME=0
fi
# Per-session TTS voice (mtmd_helper_gen_audio_inp::set_voice). Older pins have
# no voice selection for gen-audio models.
if grep -q "set_voice" llama.cpp/tools/mtmd/mtmd-helper.h; then
    HAS_TTS_VOICE=1
else
    HAS_TTS_VOICE=0
fi
# Per-task ASR preset (common_chat_get_asr_prompt takes the requested language,
# ggml-org/llama.cpp#31257). Older pins have the one-argument form, or none.
if grep -qF "common_chat_get_asr_prompt(const common_chat_templates * chat_templates, const std::string & language" llama.cpp/common/chat.h; then
    HAS_ASR_PRESET=1
else
    HAS_ASR_PRESET=0
fi
# Newer servers return template state separately from the request JSON.
if grep -q "common_chat_session & out_session" llama.cpp/tools/server/server-common.h; then
    HAS_CHAT_SESSION=1
else
    HAS_CHAT_SESSION=0
fi
# Chat requests carry a media marker that is new for each request; only the
# session knows it, so the media must be split with the session. Upstream
# renamed process_mtmd_chat_prompt to tokenize_chat_prompt, which also takes
# the vocab and the chat_input_special flag.
HAS_TOKENIZE_CHAT_PROMPT=0
if grep -q "tokenize_chat_prompt" llama.cpp/tools/server/server-common.h; then
    HAS_TOKENIZE_CHAT_PROMPT=1
fi
if [ "$HAS_TOKENIZE_CHAT_PROMPT" = 1 ] || grep -q "process_mtmd_chat_prompt" llama.cpp/tools/server/server-common.h; then
    HAS_MTMD_CHAT_PROMPT=1
else
    HAS_MTMD_CHAT_PROMPT=0
fi
# Multimodal rerank (query_files/doc_files on format_prompt_rerank,
# ggml-org/llama.cpp#29625). Forks that branched earlier keep the old signature.
if grep -q "query_files" llama.cpp/tools/server/server-common.h; then
    HAS_RERANK_FILES=1
else
    HAS_RERANK_FILES=0
fi
# Decision questions take an audio-input flag (ggml-org/llama.cpp#32578).
# Older pins and forks take the body only, or have no decision server at all.
if grep -q "bool support_audio_input" llama.cpp/tools/server/server-decision.h 2>/dev/null; then
    HAS_DECISION_AUDIO_INPUT=1
else
    HAS_DECISION_AUDIO_INPUT=0
fi
# Backend (GPU) sampling that the server honours per task
# (ggml-org/llama.cpp#25532). Forks that branched earlier lack it. The grammar
# accessor and the on-demand reasoning budget came later than the plain fields;
# probe them so backend_sampling:auto mirrors the exclusions the fork has.
if grep -q "sampling.backend_sampling" llama.cpp/tools/server/server-context.cpp; then
    HAS_BACKEND_SAMPLING=1
else
    HAS_BACKEND_SAMPLING=0
fi
if grep -q "common_grammar_value" llama.cpp/common/common.h; then
    HAS_GRAMMAR_VALUE=1
else
    HAS_GRAMMAR_VALUE=0
fi
if grep -q "bool *reasoning_control" llama.cpp/common/common.h; then
    HAS_REASONING_CONTROL=1
else
    HAS_REASONING_CONTROL=0
fi
# Disk prompt cache (patches/0006 backports ggml-org/llama.cpp#32303, patches/0007
# adds the LocalAI hooks: cache namespaces, retention, the writer thread).
if grep -q "cache_disk_ns_quota_mib" llama.cpp/common/common.h; then
    HAS_PROMPT_CACHE_DISK=1
else
    HAS_PROMPT_CACHE_DISK=0
fi
# The policy numbers of the disk tier as parameters (0007): the reuse count,
# checkpoints per file and the load overhead.
if grep -q "cache_disk_min_reuse" llama.cpp/common/common.h; then
    HAS_PROMPT_CACHE_POLICY_ENV=1
else
    HAS_PROMPT_CACHE_POLICY_ENV=0
fi
# The RAM prompt cache can be resized after the load (patches/0340): the
# automatic size of a model file without cache_ram (prompt_cache_policy.h).
if grep -q "set_prompt_cache_limit" llama.cpp/tools/server/server-context.cpp; then
    HAS_PROMPT_CACHE_RESIZE=1
else
    HAS_PROMPT_CACHE_RESIZE=0
fi
# The pinned state arena (patches/0365): grpc-server.cpp reserves it after the
# load and hands it to the allocator of the state buffers in common.
if grep -q "common_state_arena_attach" llama.cpp/common/common.h; then
    HAS_STATE_ARENA=1
else
    HAS_STATE_ARENA=0
fi
# The disk prompt cache directory changes with the llama.cpp commit and the
# patches, whose state format can change: a new build starts cold.
LLAMA_PIN=$( (git -C llama.cpp rev-parse HEAD 2>/dev/null || echo unknown; cat patches/*.patch prompt_cache_policy.h 2>/dev/null) | sha256sum | cut -c1-16)
# Paged serving hooks (patches/0002-paged-serving.patch adds
# common_params::paged_serving). Forks that drop the patches build without
# them and only warn when a model asks for paged_kv or prefill_budget.
if grep -q "paged_serving" llama.cpp/common/common.h; then
    HAS_SERVING_POLICY=1
else
    HAS_SERVING_POLICY=0
fi
# Request priority (patches/0003, upstream #32219) and admission ordering (patches/0004).
if grep -q "int priority" llama.cpp/tools/server/server-task.h; then
    HAS_TASK_PRIORITY=1
else
    HAS_TASK_PRIORITY=0
fi
if grep -q "paged_order" llama.cpp/common/common.h; then
    HAS_ADMISSION_ORDER=1
else
    HAS_ADMISSION_ORDER=0
fi
# Template tool grammars on llguidance (patches/0008 adds
# common_params_sampling::grammar_llguidance). Forks that drop the patches
# keep those grammars on GBNF.
if grep -q "grammar_llguidance" llama.cpp/common/common.h; then
    HAS_LLG_TEMPLATE_GRAMMARS=1
else
    HAS_LLG_TEMPLATE_GRAMMARS=0
fi
# Adaptive draft length (patches/0017 adds common_params::spec_adaptive).
if grep -q "spec_adaptive" llama.cpp/common/common.h; then
    HAS_SPEC_ADAPTIVE=1
else
    HAS_SPEC_ADAPTIVE=0
fi
# Automatic drafting (patches/0017 adds common_params::spec_auto).
if grep -q "spec_auto" llama.cpp/common/common.h; then
    HAS_SPEC_AUTO=1
else
    HAS_SPEC_AUTO=0
fi
# Draft vocabulary trim (patches/0019 adds common_params_speculative_draft::vocab_auto).
if grep -q "vocab_auto" llama.cpp/common/common.h; then
    HAS_SPEC_VOCAB_TRIM=1
else
    HAS_SPEC_VOCAB_TRIM=0
fi
# Record of the memory fit's decisions (patches/0060 adds
# common_params::localai_fit). Forks that drop the patches report less.
if grep -q "localai_fit_report localai_fit" llama.cpp/common/common.h; then
    HAS_FIT_REPORT=1
else
    HAS_FIT_REPORT=0
fi
# Host-memory part of the memory fit (patches/0061 adds
# common_params::localai_fit_stream).
if grep -q "localai_fit_stream" llama.cpp/common/common.h; then
    HAS_FIT_STREAM=1
else
    HAS_FIT_STREAM=0
fi
# MoE streaming tiers (patches/0083 adds localai_fit_report::moe_cache_host_mib).
if grep -q "moe_cache_host_mib" llama.cpp/common/localai-fit-report.h 2>/dev/null; then
    HAS_MOE_STREAM=1
else
    HAS_MOE_STREAM=0
fi
# Disk-backed host tier of the MoE cache (patches/0080 adds
# common_params::moe_cache_host_size).
if grep -q "moe_cache_host_size" llama.cpp/common/common.h; then
    HAS_MOE_CACHE_HOST=1
else
    HAS_MOE_CACHE_HOST=0
fi
# The no_host switch of common_params (keeps weights out of the pinned host
# buffer). Forks that branched before it lack the field.
if grep -Eq "bool[[:space:]]+no_host[[:space:]]*(=|;)" llama.cpp/common/common.h; then
    HAS_NO_HOST=1
else
    HAS_NO_HOST=0
fi
# Devices a loaded model uses (src/llama-ext.h: llama_model_n_devices and
# llama_model_get_device). Forks that branched earlier report no devices.
if grep -q "llama_model_n_devices" llama.cpp/src/llama-ext.h 2>/dev/null; then
    HAS_MODEL_DEVICES=1
else
    HAS_MODEL_DEVICES=0
fi
# The memory each buffer type of a context holds (src/llama-ext.h:
# llama_get_memory_breakdown): the automatic prompt cache size takes the
# mapped weights and the KV cache of paged serving from it.
if grep -q "llama_get_memory_breakdown" llama.cpp/src/llama-ext.h 2>/dev/null; then
    HAS_MEMORY_BREAKDOWN=1
else
    HAS_MEMORY_BREAKDOWN=0
fi
HAS_SHORT_MTP=0
if grep -q "bool    short_mtp " llama.cpp/common/common.h; then HAS_SHORT_MTP=1; fi
HAS_MTP_FIT=0
if grep -q "enum class localai_mtp_fit" llama.cpp/common/common.h; then HAS_MTP_FIT=1; fi
HAS_RESIDENT_EXPERTS=0
if grep -q "bool localai_placement_explicit" llama.cpp/common/common.h; then HAS_RESIDENT_EXPERTS=1; fi
HAS_ENGRAM_FIT=0
if grep -q "bool localai_lazy_explicit" llama.cpp/common/common.h; then HAS_ENGRAM_FIT=1; fi
# patches/0394 (llama_greedy_rows_vocab): the vocabulary sizes of the device greedy pick, for the screen of the output head
HAS_GREEDY_ROWS_VOCAB=0
if grep -q "inline bool llama_greedy_rows_vocab" llama.cpp/src/llama-ext.h 2>/dev/null; then HAS_GREEDY_ROWS_VOCAB=1; fi
cat > llama.cpp/tools/grpc-server/llama_compat.h <<EOF
// Generated by backend/cpp/llama-cpp/prepare.sh. Do not edit.
#pragma once
#define LOCALAI_LEGACY_LOAD_MODE ${LEGACY_LOAD_MODE}
#define LOCALAI_HAS_LOAD_MODE_AUTO ${HAS_LOAD_MODE_AUTO}
#define LOCALAI_HAS_CHAT_SESSION ${HAS_CHAT_SESSION}
#define LOCALAI_HAS_MTMD_CHAT_PROMPT ${HAS_MTMD_CHAT_PROMPT}
#define LOCALAI_HAS_TOKENIZE_CHAT_PROMPT ${HAS_TOKENIZE_CHAT_PROMPT}
#define LOCALAI_HAS_SERVER_METRICS ${HAS_SERVER_METRICS}
#define LOCALAI_HAS_MTMD_INIT_OPT ${HAS_MTMD_INIT_OPT}
#define LOCALAI_HAS_N_CPU_FFN_HELPER ${HAS_N_CPU_FFN_HELPER}
#define LOCALAI_HAS_N_CPU_FFN_DENSE ${HAS_N_CPU_FFN_DENSE}
#define LOCALAI_HAS_KV_UNIFIED_PER_SLOT ${HAS_KV_UNIFIED_PER_SLOT}
#define LOCALAI_HAS_SPEC_DRAFT_N_UBATCH ${HAS_SPEC_DRAFT_N_UBATCH}
#define LOCALAI_HAS_SPEC_DRAFT_SAMPLING ${HAS_SPEC_DRAFT_SAMPLING}
#define LOCALAI_HAS_SPEC_DRAFT_DEVICE ${HAS_SPEC_DRAFT_DEVICE}
#define LOCALAI_HAS_SPEC_TYPES_FROM_GGUF ${HAS_SPEC_TYPES_FROM_GGUF}
#define LOCALAI_HAS_MOE_CACHE ${HAS_MOE_CACHE}
#define LOCALAI_HAS_MOE_CACHE_CPU_SHARE ${HAS_MOE_CACHE_CPU_SHARE}
#define LOCALAI_HAS_SHORT_MTP ${HAS_SHORT_MTP}
#define LOCALAI_HAS_MTP_FIT ${HAS_MTP_FIT}
#define LOCALAI_HAS_RESIDENT_EXPERTS ${HAS_RESIDENT_EXPERTS}
#define LOCALAI_HAS_ENGRAM_FIT ${HAS_ENGRAM_FIT}
#define LOCALAI_HAS_GREEDY_ROWS_VOCAB ${HAS_GREEDY_ROWS_VOCAB}
#define LOCALAI_HAS_LAZY_MODE ${HAS_LAZY_MODE}
#define LOCALAI_HAS_RERANK_FILES ${HAS_RERANK_FILES}
#define LOCALAI_HAS_REALTIME ${HAS_REALTIME}
#define LOCALAI_HAS_TTS_VOICE ${HAS_TTS_VOICE}
#define LOCALAI_HAS_ASR_PRESET ${HAS_ASR_PRESET}
#define LOCALAI_HAS_DECISION_AUDIO_INPUT ${HAS_DECISION_AUDIO_INPUT}
#define LOCALAI_HAS_BACKEND_SAMPLING ${HAS_BACKEND_SAMPLING}
#define LOCALAI_HAS_GRAMMAR_VALUE ${HAS_GRAMMAR_VALUE}
#define LOCALAI_HAS_REASONING_CONTROL ${HAS_REASONING_CONTROL}
#define LOCALAI_HAS_SERVING_POLICY ${HAS_SERVING_POLICY}
#define LOCALAI_HAS_TASK_PRIORITY ${HAS_TASK_PRIORITY}
#define LOCALAI_HAS_ADMISSION_ORDER ${HAS_ADMISSION_ORDER}
#define LOCALAI_HAS_PROMPT_CACHE_DISK ${HAS_PROMPT_CACHE_DISK}
#define LOCALAI_HAS_PROMPT_CACHE_POLICY_ENV ${HAS_PROMPT_CACHE_POLICY_ENV}
#define LOCALAI_HAS_PROMPT_CACHE_RESIZE ${HAS_PROMPT_CACHE_RESIZE}
#define LOCALAI_HAS_STATE_ARENA ${HAS_STATE_ARENA}
#define LOCALAI_LLAMA_PIN "${LLAMA_PIN}"
#define LOCALAI_HAS_LLG_TEMPLATE_GRAMMARS ${HAS_LLG_TEMPLATE_GRAMMARS}
#define LOCALAI_HAS_SPEC_ADAPTIVE ${HAS_SPEC_ADAPTIVE}
#define LOCALAI_HAS_SPEC_AUTO ${HAS_SPEC_AUTO}
#define LOCALAI_HAS_SPEC_VOCAB_TRIM ${HAS_SPEC_VOCAB_TRIM}
#define LOCALAI_HAS_FIT_REPORT ${HAS_FIT_REPORT}
#define LOCALAI_HAS_FIT_STREAM ${HAS_FIT_STREAM}
#define LOCALAI_HAS_MOE_STREAM ${HAS_MOE_STREAM}
#define LOCALAI_HAS_MOE_CACHE_HOST ${HAS_MOE_CACHE_HOST}
#define LOCALAI_HAS_NO_HOST ${HAS_NO_HOST}
#define LOCALAI_HAS_MODEL_DEVICES ${HAS_MODEL_DEVICES}
#define LOCALAI_HAS_MEMORY_BREAKDOWN ${HAS_MEMORY_BREAKDOWN}
EOF

set +e
if grep -q "grpc-server" llama.cpp/tools/CMakeLists.txt; then
    echo "grpc-server already added"
else
    echo "add_subdirectory(grpc-server)" >> llama.cpp/tools/CMakeLists.txt
fi
set -e
