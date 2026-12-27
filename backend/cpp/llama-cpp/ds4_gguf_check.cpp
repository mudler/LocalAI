// SPDX-License-Identifier: MIT
//
// Checks ds4_gguf.h on a small header with the keys of a ds4 file. With two arguments it reads the header of a real
// ds4 file and of a llama.cpp conversion of the same model, and compares every deepseek41 and tokenizer key.
#include "ds4_gguf.h"

#include <cmath>
#include <cstdio>
#include <memory>

using ctx_ptr = std::unique_ptr<gguf_context, decltype(&gguf_free)>;

static int n_fail = 0;
#define CHECK(x) do { if (!(x)) { std::fprintf(stderr, "%s:%d: %s\n", __FILE__, __LINE__, #x); ++n_fail; } } while (0)

static ctx_ptr make() {
    ctx_ptr ctx(gguf_init_empty(), gguf_free);
    gguf_context * c = ctx.get();
    const std::string a = "deepseek41.";
    gguf_set_val_str(c, "general.architecture", "deepseek41");
    gguf_set_val_str(c, ds4_gguf::ENCODING_KEY, ds4_gguf::ENCODING);
    gguf_set_val_str(c, (a + "scoring_func").c_str(), "sqrtsoftplus");
    uint32_t v = 100;
    for (const char * k : { "num_hidden_layers", "max_position_embeddings", "hidden_size", "num_attention_heads", "num_key_value_heads",
            "head_dim", "qk_rope_head_dim", "q_lora_rank", "o_groups", "o_lora_rank", "sliding_window", "index_n_heads", "index_head_dim",
            "index_topk", "candidate_topk_blocks", "candidate_block_size", "candidate_source_layer_id", "n_routed_experts",
            "num_experts_per_tok", "n_shared_experts", "moe_intermediate_size", "hc_mult", "hc_sinkhorn_iters" }) {
        gguf_set_val_u32(c, (a + k).c_str(), v++);
    }
    gguf_set_val_u32(c, (a + "rope_theta").c_str(), 10000);
    gguf_set_val_u32(c, (a + "compress_rope_theta").c_str(), 160000);
    for (const char * k : { "rms_norm_eps", "routed_scaling_factor", "swiglu_limit", "hc_eps", "rope_scaling.factor", "rope_scaling.beta_fast",
            "rope_scaling.beta_slow" }) {
        gguf_set_val_f32(c, (a + k).c_str(), 1.5f);
    }
    gguf_set_val_f32 (c, (a + "rope_scaling.original_max_position_embeddings").c_str(), 65536.0f);
    gguf_set_val_bool(c, (a + "norm_topk_prob").c_str(), true);
    const auto arr = [&](const char * k, const std::vector<uint32_t> & x) { gguf_set_arr_data(c, (a + k).c_str(), GGUF_TYPE_UINT32, x.data(), x.size()); };
    arr("compress_ratios",        { 0, 2, 1 });
    arr("kv_source_layer_ids",    { 1 });
    arr("index_source_layer_ids", { 1, 2 });
    arr("engram.layer_ids",       { 1, 14 });
    std::vector<uint32_t> primes, rows(2, 0);
    for (uint32_t i = 0; i < 48; ++i) {
        primes.push_back(101 + i);
        rows[i/24] += primes.back();
    }
    arr("engram.primes",    primes);
    arr("engram.rows",      rows);
    arr("engram.token_map", { 5, 6, 7, 2, 2 });
    const std::vector<uint64_t> mult = { 1ull << 40, 3, 5, 7, 9, 11, 13, 15 };
    gguf_set_arr_data(c, (a + "engram.multipliers").c_str(), GGUF_TYPE_UINT64, mult.data(), mult.size());
    gguf_set_val_u32 (c, (a + "engram.pad_id").c_str(), 2);
    const char * toks[] = { "a", "<｜User｜>", "<think>", "<|EOT|>", "｜DSML｜", "<tool>" };
    const std::vector<int32_t> types(6, 1);
    gguf_set_arr_str (c, "tokenizer.ggml.tokens", toks, 6);
    gguf_set_arr_data(c, "tokenizer.ggml.token_type", GGUF_TYPE_INT32, types.data(), types.size());
    return ctx;
}

static bool throws(gguf_context * ctx) {
    try {
        ds4_gguf::adapt(ctx);
    } catch (const std::exception &) {
        return true;
    }
    return false;
}

static int check_small() {
    using namespace ds4_gguf::detail;
    auto ctx = make();
    gguf_context * c = ctx.get();
    CHECK(ds4_gguf::adapt(c));
    CHECK(ds4_gguf::is_ds4(c));
    CHECK(!ds4_gguf::adapt(c)); // only once
    CHECK(u32(c, "deepseek41.block_count") == 100);
    CHECK(u32(c, "deepseek41.context_length") == 101);
    CHECK(u32(c, "deepseek41.attention.key_length") == u32(c, "deepseek41.attention.value_length"));
    CHECK(u32(c, "deepseek41.rope.scaling.original_context_length") == 65536);
    CHECK(f32(c, "deepseek41.rope.freq_base") == 10000.0f);
    CHECK(u32(c, "deepseek41.engram.pad_token_id") == 3); // the first token that maps to 2
    CHECK(u32(c, "deepseek41.ple.ngram_size") == 4);
    const auto off = arr<uint64_t>(c, "deepseek41.ple.head_offsets", GGUF_TYPE_UINT64);
    CHECK(off.size() == 48 && off[0] == 0 && off[1] == 101 && off[24] == 0 && off[25] == 125);
    CHECK((arr<int32_t>(c, "tokenizer.ggml.token_type", GGUF_TYPE_INT32) == std::vector<int32_t>{ 1, 3, 4, 3, 4, 1 }));
    CHECK(str(c, "tokenizer.chat_template") == ds4_gguf::CHAT_TEMPLATE);

    ctx = make(); // a template in the file wins
    gguf_set_val_str(ctx.get(), "tokenizer.chat_template", "own");
    CHECK(ds4_gguf::adapt(ctx.get()) && str(ctx.get(), "tokenizer.chat_template") == "own");
    ctx = make();
    gguf_set_val_str(ctx.get(), ds4_gguf::ENCODING_KEY, "another");
    CHECK(throws(ctx.get()));
    ds4_gguf::try_adapt(ctx.get()); // does not throw
    ctx = make();
    gguf_remove_key(ctx.get(), "deepseek41.hidden_size");
    CHECK(throws(ctx.get()));
    ctx = make();
    gguf_set_val_u32(ctx.get(), "deepseek41.engram.pad_id", 99);
    CHECK(throws(ctx.get()));

    ctx_ptr other(gguf_init_empty(), gguf_free); // a llama.cpp file is left alone
    gguf_set_val_str(other.get(), "general.architecture", "deepseek41");
    CHECK(!ds4_gguf::adapt(other.get()) && gguf_get_n_kv(other.get()) == 1);
    return n_fail;
}

// a number as double, so that a key may have another integer type
static std::vector<double> numbers(const gguf_context * c, int64_t id) {
    std::vector<double> out;
    const bool is_arr = gguf_get_kv_type(c, id) == GGUF_TYPE_ARRAY;
    const gguf_type type = is_arr ? gguf_get_arr_type(c, id) : gguf_get_kv_type(c, id);
    const void * data = is_arr ? gguf_get_arr_data(c, id) : gguf_get_val_data(c, id);
    for (size_t i = 0; i < (is_arr ? gguf_get_arr_n(c, id) : 1); ++i) {
        switch (type) {
            case GGUF_TYPE_UINT32:  out.push_back(((const uint32_t *) data)[i]); break;
            case GGUF_TYPE_INT32:   out.push_back(((const int32_t  *) data)[i]); break;
            case GGUF_TYPE_UINT64:  out.push_back((double) ((const uint64_t *) data)[i]); break;
            case GGUF_TYPE_FLOAT32: out.push_back(((const float    *) data)[i]); break;
            case GGUF_TYPE_BOOL:    out.push_back(((const int8_t   *) data)[i] != 0); break;
            default:                out.push_back(NAN);
        }
    }
    return out;
}

static int check_files(const char * path_ds4, const char * path_ref) {
    ctx_ptr c(gguf_init_from_file(path_ds4, {true, nullptr}), gguf_free);
    ctx_ptr r(gguf_init_from_file(path_ref, {true, nullptr}), gguf_free);
    if (!c || !r || !ds4_gguf::adapt(c.get())) {
        std::fprintf(stderr, "not a ds4 file and a reference\n");
        return 1;
    }
    for (int64_t i = 0; i < gguf_get_n_kv(r.get()); ++i) {
        const std::string key = gguf_get_key(r.get(), i);
        if (key.rfind("deepseek41.", 0) != 0 && key.rfind("tokenizer.", 0) != 0) {
            continue;
        }
        const int64_t id = gguf_find_key(c.get(), key.c_str());
        bool same = false;
        if (id >= 0) {
            const gguf_type t = gguf_get_kv_type(r.get(), i);
            if (t == GGUF_TYPE_STRING) {
                same = gguf_get_kv_type(c.get(), id) == t && !std::strcmp(gguf_get_val_str(r.get(), i), gguf_get_val_str(c.get(), id));
            } else if (t == GGUF_TYPE_ARRAY && gguf_get_arr_type(r.get(), i) == GGUF_TYPE_STRING) {
                same = gguf_get_arr_n(r.get(), i) == gguf_get_arr_n(c.get(), id);
                for (size_t j = 0; same && j < gguf_get_arr_n(r.get(), i); ++j) {
                    same = !std::strcmp(gguf_get_arr_str(r.get(), i, j), gguf_get_arr_str(c.get(), id, j));
                }
            } else {
                auto x = numbers(r.get(), i), y = numbers(c.get(), id);
                if (x.size() > y.size() && y.size() == 1) { y.resize(x.size(), y[0]); } // one value for all layers
                same = x == y;
            }
        }
        std::printf("%s %s\n", id < 0 ? "MISSING" : same ? "same   " : "DIFFERS", key.c_str());
    }
    return 0;
}

int main(int argc, char ** argv) {
    if (argc == 3) {
        return check_files(argv[1], argv[2]);
    }
    if (check_small()) {
        return 1;
    }
    std::printf("ds4_gguf_check: ok\n");
    return 0;
}
