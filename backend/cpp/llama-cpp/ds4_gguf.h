// SPDX-License-Identifier: MIT
//
// The DeepSeek V4.1 Flash GGUF layout of the ds4 engine (https://github.com/antirez/ds4).
//
// ds4 writes `general.architecture = deepseek41` like llama.cpp, but it names the hyperparameters after the
// Hugging Face config, keeps one Engram table per layer (`blk.N.engram_embd.weight`) in its own row format and
// leaves the marks of the added tokens and the chat template out. adapt() adds the keys that llama.cpp reads to
// the metadata in memory; the file is not changed. Every reader of such a file must call it: the model loader
// and the readers in common/ that open the GGUF themselves (patches/0348).
//
// Header only, so that it is checked (ds4_gguf_check.cpp) without a model.
#pragma once

#include "gguf.h"

#include "ds4_chat_template.h"
#include "ds4_engram_row.h"

#include <cstdint>
#include <cstring>
#include <exception>
#include <stdexcept>
#include <string>
#include <vector>

namespace ds4_gguf {

constexpr char ENCODING_KEY[] = "deepseek41.engram.encoding";
constexpr char ENCODING[]     = "e4m3_e8m0_32_row264";

namespace detail {

inline int64_t find(const gguf_context * ctx, const std::string & key, gguf_type type) {
    const int64_t id = gguf_find_key(ctx, key.c_str());
    if (id < 0 || gguf_get_kv_type(ctx, id) != type) {
        throw std::runtime_error("ds4 GGUF: missing key or wrong type: " + key);
    }
    return id;
}

inline uint32_t u32(const gguf_context * ctx, const std::string & key) {
    return gguf_get_val_u32(ctx, find(ctx, key, GGUF_TYPE_UINT32));
}

inline float f32(const gguf_context * ctx, const std::string & key) {
    return gguf_get_val_f32(ctx, find(ctx, key, GGUF_TYPE_FLOAT32));
}

inline std::string str(const gguf_context * ctx, const std::string & key) {
    return gguf_get_val_str(ctx, find(ctx, key, GGUF_TYPE_STRING));
}

template <typename T>
std::vector<T> arr(const gguf_context * ctx, const std::string & key, gguf_type type) {
    const int64_t id = find(ctx, key, GGUF_TYPE_ARRAY);
    if (gguf_get_arr_type(ctx, id) != type) {
        throw std::runtime_error("ds4 GGUF: wrong array type: " + key);
    }
    const T * data = static_cast<const T *>(gguf_get_arr_data(ctx, id));
    return std::vector<T>(data, data + gguf_get_arr_n(ctx, id));
}

inline bool wrapped(const std::string & s, const char * open, const char * close) {
    const size_t no = std::strlen(open);
    const size_t nc = std::strlen(close);
    return s.size() > no + nc && s.compare(0, no, open) == 0 && s.compare(s.size() - nc, nc, close) == 0;
}

// llama.cpp only matches the added tokens in a prompt when their type says so; ds4 stores them as normal tokens
inline void mark_added_tokens(gguf_context * ctx) {
    constexpr int32_t NORMAL = 1, CONTROL = 3, USER_DEFINED = 4; // LLAMA_TOKEN_TYPE_*

    const char * key_types = "tokenizer.ggml.token_type";
    auto types = arr<int32_t>(ctx, key_types, GGUF_TYPE_INT32);
    const int64_t id = find(ctx, "tokenizer.ggml.tokens", GGUF_TYPE_ARRAY);
    if (gguf_get_arr_type(ctx, id) != GGUF_TYPE_STRING || gguf_get_arr_n(ctx, id) != types.size()) {
        throw std::runtime_error("ds4 GGUF: the token list and the token types do not match");
    }
    for (size_t i = 0; i < types.size(); ++i) {
        if (types[i] != NORMAL) {
            continue;
        }
        const std::string s = gguf_get_arr_str(ctx, id, i);
        if (wrapped(s, "<｜", "｜>") || wrapped(s, "<|", "|>")) {
            types[i] = CONTROL;
        } else if (s == "<think>" || s == "</think>" || s == "｜DSML｜" || s == "<dsml:" || s == "</dsml:") {
            types[i] = USER_DEFINED;
        }
    }
    gguf_set_arr_data(ctx, key_types, GGUF_TYPE_INT32, types.data(), types.size());
}

} // namespace detail

// a DeepSeek V4.1 file in the ds4 layout, before or after adapt()
inline bool is_ds4(const gguf_context * ctx) {
    const int64_t arch = gguf_find_key(ctx, "general.architecture");
    return arch >= 0 && gguf_get_kv_type(ctx, arch) == GGUF_TYPE_STRING &&
        std::strcmp(gguf_get_val_str(ctx, arch), "deepseek41") == 0 && gguf_find_key(ctx, ENCODING_KEY) >= 0;
}

// Adds the llama.cpp keys to the metadata of a ds4 file. Returns false and changes nothing for any other file.
// Throws when a key of the ds4 layout is missing or has a value that llama.cpp cannot run.
inline bool adapt(gguf_context * ctx) {
    using namespace detail;
    const std::string a = "deepseek41.";
    if (!is_ds4(ctx) || gguf_find_key(ctx, (a + "block_count").c_str()) >= 0) {
        return false;
    }

    const auto expect = [&](const std::string & key, const std::string & want) {
        const std::string got = str(ctx, key);
        if (got != want) {
            throw std::runtime_error("ds4 GGUF: " + key + " is '" + got + "', only '" + want + "' is supported");
        }
    };
    expect(ENCODING_KEY, ENCODING);
    expect(a + "scoring_func", "sqrtsoftplus");

    // the same value under another name
    static const struct { const char * from, * to; } u32s[] = {
        { "num_hidden_layers",         "block_count"                            },
        { "max_position_embeddings",   "context_length"                         },
        { "hidden_size",               "embedding_length"                       },
        { "num_attention_heads",       "attention.head_count"                   },
        { "num_key_value_heads",       "attention.head_count_kv"                },
        { "head_dim",                  "attention.key_length"                   },
        { "head_dim",                  "attention.value_length"                 },
        { "qk_rope_head_dim",          "rope.dimension_count"                   },
        { "q_lora_rank",               "attention.q_lora_rank"                  },
        { "o_groups",                  "attention.output_group_count"           },
        { "o_lora_rank",               "attention.output_lora_rank"             },
        { "sliding_window",            "attention.sliding_window"               },
        { "index_n_heads",             "attention.indexer.head_count"           },
        { "index_head_dim",            "attention.indexer.key_length"           },
        { "index_topk",                "attention.indexer.top_k"                },
        { "candidate_topk_blocks",     "attention.indexer.candidate_top_k_blocks" },
        { "candidate_block_size",      "attention.indexer.candidate_block_size" },
        { "n_routed_experts",          "expert_count"                           },
        { "num_experts_per_tok",       "expert_used_count"                      },
        { "n_shared_experts",          "expert_shared_count"                    },
        { "moe_intermediate_size",     "expert_feed_forward_length"             },
        { "hc_mult",                   "hyper_connection.count"                 },
        { "hc_sinkhorn_iters",         "hyper_connection.sinkhorn_iterations"   },
    };
    static const struct { const char * from, * to; } f32s[] = {
        { "rms_norm_eps",              "attention.layer_norm_rms_epsilon"       },
        { "routed_scaling_factor",     "expert_weights_scale"                   },
        { "swiglu_limit",              "swiglu_clamp_exp"                       },
        { "swiglu_limit",              "swiglu_clamp_shexp"                     },
        { "hc_eps",                    "hyper_connection.epsilon"               },
        { "rope_scaling.factor",       "rope.scaling.factor"                    },
        { "rope_scaling.beta_fast",    "rope.scaling.yarn_beta_fast"            },
        { "rope_scaling.beta_slow",    "rope.scaling.yarn_beta_slow"            },
    };
    static const struct { const char * from, * to; } arrs[] = {
        { "compress_ratios",           "attention.compress_ratios"              },
        { "kv_source_layer_ids",       "attention.kv_source_layers"             },
        { "index_source_layer_ids",    "attention.indexer.source_layers"        },
        { "engram.layer_ids",          "ple.layers"                             },
    };
    for (const auto & k : u32s) {
        gguf_set_val_u32(ctx, (a + k.to).c_str(), u32(ctx, a + k.from));
    }
    for (const auto & k : f32s) {
        gguf_set_val_f32(ctx, (a + k.to).c_str(), f32(ctx, a + k.from));
    }
    for (const auto & k : arrs) {
        const auto v = arr<uint32_t>(ctx, a + k.from, GGUF_TYPE_UINT32);
        gguf_set_arr_data(ctx, (a + k.to).c_str(), GGUF_TYPE_UINT32, v.data(), v.size());
    }

    // another type or a constant of the architecture
    gguf_set_val_f32 (ctx, (a + "rope.freq_base").c_str(), float(u32(ctx, a + "rope_theta")));
    gguf_set_val_f32 (ctx, (a + "attention.compress_rope_freq_base").c_str(), float(u32(ctx, a + "compress_rope_theta")));
    gguf_set_val_str (ctx, (a + "rope.scaling.type").c_str(), "yarn");
    gguf_set_val_u32 (ctx, (a + "rope.scaling.original_context_length").c_str(),
                      uint32_t(f32(ctx, a + "rope_scaling.original_max_position_embeddings")));
    gguf_set_val_i32 (ctx, (a + "attention.indexer.candidate_source_layer").c_str(),
                      int32_t(u32(ctx, a + "candidate_source_layer_id")));
    gguf_set_val_u32 (ctx, (a + "expert_gating_func").c_str(), 4); // LLAMA_EXPERT_GATING_FUNC_TYPE_SQRT_SOFTPLUS
    gguf_set_val_bool(ctx, (a + "expert_weights_norm").c_str(),
                      gguf_get_val_bool(ctx, find(ctx, a + "norm_topk_prob", GGUF_TYPE_BOOL)));
    gguf_set_val_u32 (ctx, (a + "hash_layer_count").c_str(), 0);

    // Engram hash. The rows of a layer are its heads back to back, and each layer has a table of its own, so the
    // head offsets start at 0 in every layer
    const auto rows   = arr<uint32_t>(ctx, a + "engram.rows",        GGUF_TYPE_UINT32);
    const auto primes = arr<uint32_t>(ctx, a + "engram.primes",      GGUF_TYPE_UINT32);
    const auto mult   = arr<uint64_t>(ctx, a + "engram.multipliers", GGUF_TYPE_UINT64);
    const auto map    = arr<uint32_t>(ctx, a + "engram.token_map",   GGUF_TYPE_UINT32);
    const auto layers = arr<uint32_t>(ctx, a + "engram.layer_ids",   GGUF_TYPE_UINT32);
    constexpr uint32_t n_heads = 8; // part of the layout: the file has no key for it
    if (layers.empty() || rows.size() != layers.size() || primes.empty() || primes.size() % layers.size() != 0 ||
            mult.size() % layers.size() != 0) {
        throw std::runtime_error("ds4 GGUF: the Engram keys do not match the number of Engram layers");
    }
    const size_t n_cols = primes.size() / layers.size();
    const size_t n_gram = mult.size() / layers.size();
    if (n_gram < 2 || n_cols != (n_gram - 1) * n_heads) {
        throw std::runtime_error("ds4 GGUF: unexpected number of Engram heads");
    }
    std::vector<uint64_t> offsets, sizes;
    for (size_t e = 0; e < layers.size(); ++e) {
        uint64_t off = 0;
        for (size_t c = 0; c < n_cols; ++c) {
            offsets.push_back(off);
            sizes.push_back(primes[e * n_cols + c]);
            off += sizes.back();
        }
        if (off != rows[e]) {
            throw std::runtime_error("ds4 GGUF: the Engram heads do not add up to the rows of the table");
        }
    }
    gguf_set_val_u32 (ctx, (a + "ple.ngram_size").c_str(), uint32_t(n_gram));
    gguf_set_val_u32 (ctx, (a + "ple.heads_per_ngram").c_str(), n_heads);
    gguf_set_val_u32 (ctx, (a + "embedding_length_per_layer_input").c_str(), ROW_DIM);
    gguf_set_arr_data(ctx, (a + "ple.layer_multipliers").c_str(), GGUF_TYPE_UINT64, mult.data(), mult.size());
    gguf_set_arr_data(ctx, (a + "ple.head_offsets").c_str(),      GGUF_TYPE_UINT64, offsets.data(), offsets.size());
    gguf_set_arr_data(ctx, (a + "ple.head_vocab_sizes").c_str(),  GGUF_TYPE_UINT64, sizes.data(), sizes.size());

    // ds4 stores the pad as a compressed id, llama.cpp wants a token that maps to it. engram.token_map has the same name in both
    const uint32_t pad = u32(ctx, a + "engram.pad_id");
    size_t pad_token = 0;
    while (pad_token < map.size() && map[pad_token] != pad) {
        ++pad_token;
    }
    if (pad_token == map.size()) {
        throw std::runtime_error("ds4 GGUF: no token maps to the Engram pad id");
    }
    gguf_set_val_u32(ctx, (a + "engram.pad_token_id").c_str(), uint32_t(pad_token));

    mark_added_tokens(ctx);
    if (gguf_find_key(ctx, "tokenizer.chat_template") < 0) {
        gguf_set_val_str(ctx, "tokenizer.chat_template", CHAT_TEMPLATE);
    }
    return true;
}

// adapt() for a reader that only looks at a few keys: the model loader reports what is wrong with the file
inline void try_adapt(gguf_context * ctx) {
    try {
        adapt(ctx);
    } catch (const std::exception &) {
    }
}

} // namespace ds4_gguf
