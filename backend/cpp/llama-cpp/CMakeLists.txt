set(TARGET grpc-server)
set(CMAKE_CXX_STANDARD 17)
cmake_minimum_required(VERSION 3.15)
set(TARGET grpc-server)
set(_PROTOBUF_LIBPROTOBUF libprotobuf)
set(_REFLECTION grpc++_reflection)

if (${CMAKE_SYSTEM_NAME} MATCHES "Darwin")
    # Set correct Homebrew install folder for Apple Silicon and Intel Macs
    if (CMAKE_HOST_SYSTEM_PROCESSOR MATCHES "arm64")
        set(HOMEBREW_DEFAULT_PREFIX "/opt/homebrew")
    else()
        set(HOMEBREW_DEFAULT_PREFIX "/usr/local")
    endif()

    link_directories("${HOMEBREW_DEFAULT_PREFIX}/lib")
    include_directories("${HOMEBREW_DEFAULT_PREFIX}/include")
endif()

find_package(absl CONFIG REQUIRED)
find_package(Protobuf CONFIG REQUIRED)
find_package(gRPC CONFIG REQUIRED)

find_program(_PROTOBUF_PROTOC protoc)
set(_GRPC_GRPCPP grpc++)
find_program(_GRPC_CPP_PLUGIN_EXECUTABLE grpc_cpp_plugin)

include_directories(${CMAKE_CURRENT_BINARY_DIR})
include_directories(${Protobuf_INCLUDE_DIRS})

message(STATUS "Using protobuf version ${Protobuf_VERSION} | Protobuf_INCLUDE_DIRS: ${Protobuf_INCLUDE_DIRS} | CMAKE_CURRENT_BINARY_DIR: ${CMAKE_CURRENT_BINARY_DIR}")

# Proto file
get_filename_component(hw_proto "../../../../../../backend/backend.proto" ABSOLUTE)
get_filename_component(hw_proto_path "${hw_proto}" PATH)

# Generated sources
set(hw_proto_srcs "${CMAKE_CURRENT_BINARY_DIR}/backend.pb.cc")
set(hw_proto_hdrs "${CMAKE_CURRENT_BINARY_DIR}/backend.pb.h")
set(hw_grpc_srcs "${CMAKE_CURRENT_BINARY_DIR}/backend.grpc.pb.cc")
set(hw_grpc_hdrs "${CMAKE_CURRENT_BINARY_DIR}/backend.grpc.pb.h")

add_custom_command(
      OUTPUT "${hw_proto_srcs}" "${hw_proto_hdrs}" "${hw_grpc_srcs}" "${hw_grpc_hdrs}"
      COMMAND ${_PROTOBUF_PROTOC}
      ARGS --grpc_out "${CMAKE_CURRENT_BINARY_DIR}"
        --cpp_out "${CMAKE_CURRENT_BINARY_DIR}"
        -I "${hw_proto_path}"
        --plugin=protoc-gen-grpc="${_GRPC_CPP_PLUGIN_EXECUTABLE}"
        "${hw_proto}"
      DEPENDS "${hw_proto}")

# hw_grpc_proto: force STATIC. Under the CPU_ALL_VARIANTS build BUILD_SHARED_LIBS=ON
# (ggml/llama become shared), which would otherwise make this glue library a DSO. As a
# DSO it references the hidden-visibility symbols in the static libprotobuf.a, which the
# linker cannot satisfy ("hidden symbol ... in libprotobuf.a is referenced by DSO").
# Keeping it STATIC links protobuf/gRPC directly into the grpc-server executable while
# only ggml/llama stay shared. No effect on the static variants (already BUILD_SHARED_LIBS=OFF).
add_library(hw_grpc_proto STATIC
  ${hw_grpc_srcs}
  ${hw_grpc_hdrs}
  ${hw_proto_srcs}
  ${hw_proto_hdrs} )

add_executable(${TARGET} grpc-server.cpp json.hpp httplib.h)

target_include_directories(${TARGET} PRIVATE ../llava)
target_include_directories(${TARGET} PRIVATE ${CMAKE_SOURCE_DIR})

# Upstream llama.cpp renamed the `common` helpers library to `llama-common`.
# Forks that branched before the rename still
# expose it as `common`. Detect which one is present so the same CMakeLists
# drives both builds — otherwise an unresolved name silently degrades to a
# plain `-l` flag and the PUBLIC include dir (where common.h lives) is lost.
if (TARGET llama-common)
    set(_LLAMA_COMMON_TARGET llama-common)
else()
    set(_LLAMA_COMMON_TARGET common)
endif()

target_link_libraries(${TARGET} PRIVATE ${_LLAMA_COMMON_TARGET} llama mtmd ${CMAKE_THREAD_LIBS_INIT} absl::flags hw_grpc_proto
  absl::flags_parse
  gRPC::${_REFLECTION}
  gRPC::${_GRPC_GRPCPP}
  protobuf::${_PROTOBUF_LIBPROTOBUF})
# Match grpc-server.cpp's native-decision guard: older forks do not need
# strict decision image decoders and must not acquire new dependencies.
if(EXISTS "${CMAKE_CURRENT_SOURCE_DIR}/../server/server-decision.cpp")
    find_package(ZLIB REQUIRED)
    find_package(JPEG REQUIRED)
    target_link_libraries(${TARGET} PRIVATE ZLIB::ZLIB JPEG::JPEG)
    # decision_images.h decodes with whichever image library the pin vendors:
    # wuffs after llama.cpp 2fff9e6 (a static lib, also linked by mtmd), stb
    # (header and implementation inside mtmd) before it.
    if(TARGET vendor::wuffs)
        target_link_libraries(${TARGET} PRIVATE vendor::wuffs)
    endif()
endif()
target_compile_features(${TARGET} PRIVATE cxx_std_11)
if(TARGET BUILD_INFO)
  add_dependencies(${TARGET} BUILD_INFO)
endif()

# Unit test for the message-content normalization helper (message_content.h).
# Off by default so the normal backend build is untouched; enable with
# -DLLAMA_GRPC_BUILD_TESTS=ON and run via ctest. It reuses llama.cpp's vendored
# <nlohmann/json.hpp> (propagated by the common helpers library) so it has no
# extra dependency beyond what the backend already builds against.
option(LLAMA_GRPC_BUILD_TESTS "Build grpc-server unit tests" OFF)
if(LLAMA_GRPC_BUILD_TESTS)
    enable_testing()
    add_executable(message_content_test message_content_test.cpp message_content.h)
    target_include_directories(message_content_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(message_content_test PRIVATE ${_LLAMA_COMMON_TARGET})
    target_compile_features(message_content_test PRIVATE cxx_std_17)
    add_test(NAME message_content_test COMMAND message_content_test)

    # Parent-death watcher test (parent_watch.h) — standard library only, but
    # needs a threading runtime for std::thread.
    find_package(Threads REQUIRED)
    add_executable(parent_watch_test parent_watch_test.cpp parent_watch.h)
    target_include_directories(parent_watch_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(parent_watch_test PRIVATE Threads::Threads)
    target_compile_features(parent_watch_test PRIVATE cxx_std_17)
    add_test(NAME parent_watch_test COMMAND parent_watch_test)

    add_executable(passthrough_options_test passthrough_options_test.cpp passthrough_options.h)
    target_include_directories(passthrough_options_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(passthrough_options_test PRIVATE cxx_std_17)
    add_test(NAME passthrough_options_test COMMAND passthrough_options_test)

    add_executable(ban_scripts_test ban_scripts_test.cpp ban_scripts.h)
    target_include_directories(ban_scripts_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(ban_scripts_test PRIVATE cxx_std_17)
    add_test(NAME ban_scripts_test COMMAND ban_scripts_test)

    add_executable(model_bias_test model_bias_test.cpp model_bias.h)
    target_include_directories(model_bias_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(model_bias_test PRIVATE ${_LLAMA_COMMON_TARGET}) # vendored nlohmann/json
    target_compile_features(model_bias_test PRIVATE cxx_std_17)
    add_test(NAME model_bias_test COMMAND model_bias_test)

    add_executable(cached_tokens_test cached_tokens_test.cpp cached_tokens.h)
    target_include_directories(cached_tokens_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(cached_tokens_test PRIVATE ${_LLAMA_COMMON_TARGET}) # vendored nlohmann/json
    target_compile_features(cached_tokens_test PRIVATE cxx_std_17)
    add_test(NAME cached_tokens_test COMMAND cached_tokens_test)

    add_executable(tts_request_options_test tts_request_options_test.cpp tts_request_options.h)
    target_include_directories(tts_request_options_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(tts_request_options_test PRIVATE cxx_std_17)
    add_test(NAME tts_request_options_test COMMAND tts_request_options_test)

    add_executable(transcription_prompt_test transcription_prompt_test.cpp transcription_prompt.h)
    target_include_directories(transcription_prompt_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(transcription_prompt_test PRIVATE cxx_std_17)
    add_test(NAME transcription_prompt_test COMMAND transcription_prompt_test)

    add_executable(thread_params_test thread_params_test.cpp thread_params.h)
    target_include_directories(thread_params_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(thread_params_test PRIVATE cxx_std_17)
    add_test(NAME thread_params_test COMMAND thread_params_test)

    add_executable(backend_sampling_test backend_sampling_test.cpp backend_sampling.h)
    target_include_directories(backend_sampling_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(backend_sampling_test PRIVATE cxx_std_17)
    add_test(NAME backend_sampling_test COMMAND backend_sampling_test)

    add_executable(grammar_engine_test grammar_engine_test.cpp grammar_engine.h)
    target_include_directories(grammar_engine_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(grammar_engine_test PRIVATE cxx_std_17)
    add_test(NAME grammar_engine_test COMMAND grammar_engine_test)

    add_executable(moe_cache_option_test moe_cache_option_test.cpp moe_cache_option.h)
    target_include_directories(moe_cache_option_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(moe_cache_option_test PRIVATE cxx_std_17)
    add_test(NAME moe_cache_option_test COMMAND moe_cache_option_test)

    add_executable(option_parse_test option_parse_test.cpp option_parse.h)
    target_include_directories(option_parse_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(option_parse_test PRIVATE cxx_std_17)
    add_test(NAME option_parse_test COMMAND option_parse_test)

    add_executable(patch_switches_test patch_switches_test.cpp patch_switches.h)
    target_include_directories(patch_switches_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(patch_switches_test PRIVATE cxx_std_17)
    add_test(NAME patch_switches_test COMMAND patch_switches_test)

    # engine_defaults: devices and what each patch switch does on them.
    add_executable(patch_report_test patch_report_test.cpp patch_report.h patch_switches.h)
    target_include_directories(patch_report_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(patch_report_test PRIVATE ${_LLAMA_COMMON_TARGET}) # vendored nlohmann/json
    target_compile_features(patch_report_test PRIVATE cxx_std_17)
    add_test(NAME patch_report_test COMMAND patch_report_test)

    # 0134: the fusion families each architecture should fire.
    add_executable(prefill_recipes_test prefill_recipes_test.cpp prefill_recipes.h)
    target_include_directories(prefill_recipes_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(prefill_recipes_test PRIVATE cxx_std_17)
    add_test(NAME prefill_recipes_test COMMAND prefill_recipes_test)

    add_executable(parallel_params_test parallel_params_test.cpp parallel_params.h)
    target_include_directories(parallel_params_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(parallel_params_test PRIVATE cxx_std_17)
    add_test(NAME parallel_params_test COMMAND parallel_params_test)

    add_executable(serving_policy_test serving_policy_test.cpp serving_policy.h)
    target_include_directories(serving_policy_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(serving_policy_test PRIVATE cxx_std_17)
    add_test(NAME serving_policy_test COMMAND serving_policy_test)

    add_executable(prompt_cache_policy_test prompt_cache_policy_test.cpp prompt_cache_policy.h serving_policy.h)
    target_include_directories(prompt_cache_policy_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(prompt_cache_policy_test PRIVATE cxx_std_17)
    add_test(NAME prompt_cache_policy_test COMMAND prompt_cache_policy_test)

    add_executable(draft_policy_test draft_policy_test.cpp draft_policy.h)
    target_include_directories(draft_policy_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(draft_policy_test PRIVATE cxx_std_17)
    add_test(NAME draft_policy_test COMMAND draft_policy_test)

    add_executable(ngram_gate_test ngram_gate_test.cpp ngram_gate.h)
    target_include_directories(ngram_gate_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(ngram_gate_test PRIVATE cxx_std_17)
    add_test(NAME ngram_gate_test COMMAND ngram_gate_test)

    add_executable(mtp_lookup_test mtp_lookup_test.cpp mtp_lookup.h)
    target_compile_features(mtp_lookup_test PRIVATE cxx_std_17)
    add_test(NAME mtp_lookup_test COMMAND mtp_lookup_test)

    # MoE streaming engine (patches/0082, 0083): read planning and fit policy.
    add_executable(moe_stream_io_test moe_stream_io_test.cpp moe_stream_io.h)
    target_include_directories(moe_stream_io_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(moe_stream_io_test PRIVATE cxx_std_17)
    add_test(NAME moe_stream_io_test COMMAND moe_stream_io_test)

    add_executable(moe_stream_policy_test moe_stream_policy_test.cpp moe_stream_policy.h)
    target_include_directories(moe_stream_policy_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(moe_stream_policy_test PRIVATE cxx_std_17)
    add_test(NAME moe_stream_policy_test COMMAND moe_stream_policy_test)

    add_executable(draft_vocab_policy_test draft_vocab_policy_test.cpp draft_vocab_policy.h)
    target_include_directories(draft_vocab_policy_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(draft_vocab_policy_test PRIVATE cxx_std_17)
    add_test(NAME draft_vocab_policy_test COMMAND draft_vocab_policy_test)

    add_executable(draft_quant_test draft_quant_test.cpp draft_quant.h)
    target_include_directories(draft_quant_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(draft_quant_test PRIVATE cxx_std_17)
    add_test(NAME draft_quant_test COMMAND draft_quant_test)

    add_executable(mtp_prompt_tail_test mtp_prompt_tail_test.cpp mtp_prompt_tail.h)
    target_include_directories(mtp_prompt_tail_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(mtp_prompt_tail_test PRIVATE cxx_std_17)
    add_test(NAME mtp_prompt_tail_test COMMAND mtp_prompt_tail_test)

    add_executable(slot_cache_test slot_cache_test.cpp slot_cache.h)
    target_include_directories(slot_cache_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(slot_cache_test PRIVATE ${_LLAMA_COMMON_TARGET}) # vendored nlohmann/json
    target_compile_features(slot_cache_test PRIVATE cxx_std_17)
    add_test(NAME slot_cache_test COMMAND slot_cache_test)

    # Load progress tracker of the LoadProgress RPC (standard library only).
    add_executable(load_progress_test load_progress_test.cpp load_progress.h)
    target_include_directories(load_progress_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(load_progress_test PRIVATE Threads::Threads)
    target_compile_features(load_progress_test PRIVATE cxx_std_17)
    add_test(NAME load_progress_test COMMAND load_progress_test)

    # Device rules of the automatic switch defaults and the table of device classes (standard library only).
    add_executable(device_rules_test device_rules_test.cpp device_rules.h)
    target_include_directories(device_rules_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(device_rules_test PRIVATE cxx_std_17)
    add_test(NAME device_rules_test COMMAND device_rules_test)

    # Prompt chunk of the Maximum level of faster prompts (standard library only).
    add_executable(prompt_chunk_test prompt_chunk_test.cpp prompt_chunk.h)
    target_include_directories(prompt_chunk_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(prompt_chunk_test PRIVATE cxx_std_17)
    add_test(NAME prompt_chunk_test COMMAND prompt_chunk_test)

    # Prompt lane rules of patches/0361 (standard library and serving_policy.h).
    add_executable(prompt_lane_test prompt_lane_test.cpp prompt_lane.h serving_policy.h)
    target_include_directories(prompt_lane_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(prompt_lane_test PRIVATE cxx_std_17)
    add_test(NAME prompt_lane_test COMMAND prompt_lane_test)

    # Prompt sweep of patches/0344 (standard library only).
    add_executable(prompt_sweep_test prompt_sweep_test.cpp prompt_sweep.h)
    target_include_directories(prompt_sweep_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(prompt_sweep_test PRIVATE cxx_std_17)
    add_test(NAME prompt_sweep_test COMMAND prompt_sweep_test)

    add_executable(model_load_error_test model_load_error_test.cpp model_load_error.h)
    target_include_directories(model_load_error_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(model_load_error_test PRIVATE cxx_std_17)
    add_test(NAME model_load_error_test COMMAND model_load_error_test)

    # Dead-stream tracker (standard library only).
    add_executable(stream_peer_test stream_peer_test.cpp stream_peer.h)
    target_include_directories(stream_peer_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_compile_features(stream_peer_test PRIVATE cxx_std_17)
    add_test(NAME stream_peer_test COMMAND stream_peer_test)

    add_executable(stream_replies_test stream_replies_test.cpp stream_replies.h)
    target_link_libraries(stream_replies_test PRIVATE ${_LLAMA_COMMON_TARGET})
    target_compile_features(stream_replies_test PRIVATE cxx_std_17)
    add_test(NAME stream_replies_test COMMAND stream_replies_test)

    # GGUF files of the ds4 engine: the Engram row decode and the metadata (patches/0348).
    add_executable(ds4_engram_row_test ds4_engram_row_test.cpp ds4_engram_row.h)
    target_compile_features(ds4_engram_row_test PRIVATE cxx_std_17)
    add_test(NAME ds4_engram_row_test COMMAND ds4_engram_row_test)
    add_executable(ds4_gguf_check ds4_gguf_check.cpp ds4_gguf.h ds4_chat_template.h)
    target_link_libraries(ds4_gguf_check PRIVATE ggml)
    target_compile_features(ds4_gguf_check PRIVATE cxx_std_17)
    add_test(NAME ds4_gguf_check COMMAND ds4_gguf_check)

    # The memory fit report and the gpu_layers mapping (nlohmann/json only).
    if (EXISTS "${CMAKE_SOURCE_DIR}/common/engram_placement.h")
        if (EXISTS "${CMAKE_SOURCE_DIR}/common/localai-fit-auto.cpp")
            add_executable(engram_loader_check engram_loader_check.cpp)
            target_include_directories(engram_loader_check PRIVATE ${CMAKE_SOURCE_DIR}/ggml/src)
            target_link_libraries(engram_loader_check PRIVATE ${_LLAMA_COMMON_TARGET} llama ggml)
            add_test(NAME engram_loader_check COMMAND engram_loader_check)
            foreach(env_value IN ITEMS empty invalid)
                set(value "")
                if (env_value STREQUAL "invalid")
                    set(value "invalid")
                endif()
                add_test(NAME engram_stream_${env_value} COMMAND ${CMAKE_COMMAND} -E env
                    "LLAMA_LOCALAI_FIT_STREAM=${value}" $<TARGET_FILE:engram_loader_check> stream-default)
            endforeach()
            set_tests_properties(engram_stream_invalid PROPERTIES PASS_REGULAR_EXPRESSION "ignoring LLAMA_LOCALAI_FIT_STREAM")
        endif()
        add_executable(engram_metadata_check engram_metadata_check.cpp)
        target_include_directories(engram_metadata_check PRIVATE ${CMAKE_SOURCE_DIR}/common)
        target_link_libraries(engram_metadata_check PRIVATE llama ggml)
        file(MAKE_DIRECTORY "${CMAKE_CURRENT_BINARY_DIR}/engram-fixture")
        add_test(NAME engram_metadata_check COMMAND engram_metadata_check)
        set_tests_properties(engram_metadata_check PROPERTIES WORKING_DIRECTORY "${CMAKE_CURRENT_BINARY_DIR}/engram-fixture")

        # Shard list of a split GGUF (patches/0325).
        add_executable(gguf_shards_check gguf_shards_check.cpp)
        target_include_directories(gguf_shards_check PRIVATE ${CMAKE_SOURCE_DIR}/common)
        target_link_libraries(gguf_shards_check PRIVATE llama ggml)
        file(MAKE_DIRECTORY "${CMAKE_CURRENT_BINARY_DIR}/shards-fixture")
        add_test(NAME gguf_shards_check COMMAND gguf_shards_check)
        set_tests_properties(gguf_shards_check PROPERTIES WORKING_DIRECTORY "${CMAKE_CURRENT_BINARY_DIR}/shards-fixture")
    endif()

    add_executable(fit_report_test fit_report_test.cpp fit_report.h)
    target_include_directories(fit_report_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(fit_report_test PRIVATE ${_LLAMA_COMMON_TARGET}) # vendored nlohmann/json
    target_compile_features(fit_report_test PRIVATE cxx_std_17)
    add_test(NAME fit_report_test COMMAND fit_report_test)

    # Conversation logic of AudioToAudioStream (nlohmann/json only).
    add_executable(realtime_session_test realtime_session_test.cpp realtime_session.h)
    target_include_directories(realtime_session_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
    target_link_libraries(realtime_session_test PRIVATE ${_LLAMA_COMMON_TARGET}) # vendored nlohmann/json
    target_compile_features(realtime_session_test PRIVATE cxx_std_17)
    add_test(NAME realtime_session_test COMMAND realtime_session_test)

    add_executable(sophon_session_test sophon_session_test.cpp sophon_session.h)
    target_link_libraries(sophon_session_test PRIVATE Threads::Threads)
    add_test(NAME sophon_session_test COMMAND sophon_session_test)

    add_executable(sophon_dialogue_test sophon_dialogue_test.cpp sophon_dialogue.h)
    target_link_libraries(sophon_dialogue_test PRIVATE ${_LLAMA_COMMON_TARGET} Threads::Threads)
    add_test(NAME sophon_dialogue_test COMMAND sophon_dialogue_test)

    # The same logic against the real LFM3 chat template from the llama.cpp tree.
    if(EXISTS "${CMAKE_SOURCE_DIR}/models/templates/LFM3.jinja")
        add_executable(realtime_chat_check realtime_chat_check.cpp realtime_session.h)
        target_include_directories(realtime_chat_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
        target_link_libraries(realtime_chat_check PRIVATE ${_LLAMA_COMMON_TARGET})
        target_compile_features(realtime_chat_check PRIVATE cxx_std_17)
        add_test(NAME realtime_chat_check COMMAND realtime_chat_check "${CMAKE_SOURCE_DIR}/models/templates/LFM3.jinja")
    endif()

    # patches/0006 and 0007: the disk prompt cache against the real server_prompt_cache_disk.
    if(TARGET server-context AND EXISTS "${CMAKE_CURRENT_SOURCE_DIR}/prompt_cache_policy.h")
        add_executable(prompt_cache_disk_check prompt_cache_disk_check.cpp)
        target_include_directories(prompt_cache_disk_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
        target_link_libraries(prompt_cache_disk_check PRIVATE server-context ${_LLAMA_COMMON_TARGET} llama mtmd ${CMAKE_THREAD_LIBS_INIT})
        target_compile_features(prompt_cache_disk_check PRIVATE cxx_std_17)
        add_test(NAME prompt_cache_disk_check COMMAND prompt_cache_disk_check "${CMAKE_CURRENT_BINARY_DIR}")
    endif()

    # patches/0011: with thinking off, Gemma 4 closes the thought channel after a tool result.
    if(EXISTS "${CMAKE_SOURCE_DIR}/models/templates/google-gemma-4-31B-it.jinja")
        add_executable(gemma4_thinking_check gemma4_thinking_check.cpp)
        target_link_libraries(gemma4_thinking_check PRIVATE ${_LLAMA_COMMON_TARGET})
        target_compile_features(gemma4_thinking_check PRIVATE cxx_std_17)
        add_test(NAME gemma4_thinking_check COMMAND gemma4_thinking_check "${CMAKE_SOURCE_DIR}/models/templates/google-gemma-4-31B-it.jinja")
    endif()

    # patches/0008: the tool grammar of every chat template of the tree, translated to llguidance,
    # compiled and replayed against GBNF, with the vocab files of the tree. Catches drift on a bump.
    if(LLAMA_LLGUIDANCE AND EXISTS "${CMAKE_SOURCE_DIR}/common/gbnf-to-lark.h")
        add_executable(llg_template_grammars_check llg_template_grammars_check.cpp)
        target_include_directories(llg_template_grammars_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})
        target_link_libraries(llg_template_grammars_check PRIVATE ${_LLAMA_COMMON_TARGET} llama)
        target_compile_features(llg_template_grammars_check PRIVATE cxx_std_17)
        add_test(NAME llg_template_grammars_check COMMAND llg_template_grammars_check
                 "${CMAKE_SOURCE_DIR}/models/templates"
                 "${CMAKE_SOURCE_DIR}/models/ggml-vocab-qwen35.gguf"
                 "${CMAKE_SOURCE_DIR}/models/ggml-vocab-llama-bpe.gguf"
                 "${CMAKE_SOURCE_DIR}/models/ggml-vocab-gemma-4.gguf")
    endif()
endif()
