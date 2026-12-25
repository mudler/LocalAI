// SPDX-License-Identifier: MIT
#include "gguf_shards.h"
#include "ggml.h"

#include <cstdio>
#include <cstdlib>
#include <cstring>

// Only the GGUF headers are written. ctest gives this check its own working directory.
int main() {
    const std::string first = "./moe-00001-of-00003.gguf", second = "./moe-00002-of-00003.gguf", third = "./moe-00003-of-00003.gguf";
    // the first shard holds the metadata and no tensor, as some converters write it
    auto write = [](const std::string & path, const char * tensor, int count) {
        auto ctx = gguf_init_empty();
        gguf_set_val_str(ctx, "general.architecture", "qwen3moe");
        if (count > 0) {
            gguf_set_val_u16(ctx, "split.count", (uint16_t) count);
        }
        auto gg = ggml_init({4096, nullptr, true});
        if (tensor) {
            auto * t = ggml_new_tensor_3d(gg, GGML_TYPE_F32, 4, 4, 2);
            ggml_set_name(t, tensor);
            gguf_add_tensor(ctx, t);
        }
        if (!gguf_write_to_file(ctx, path.c_str(), true)) {
            std::abort();
        }
        ggml_free(gg);
        gguf_free(ctx);
    };
    write(first, nullptr, 3);
    write(second, "blk.0.ffn_up_exps.weight", 3);
    write(third, "blk.1.ffn_up_exps.weight", 3);

    const auto all = localai_gguf::shard_paths({first});
    if (all != std::vector<std::string>{first, second, third}) {
        return 1;
    }
    int experts = 0;
    for (const auto & path : all) {
        auto * ctx = gguf_init_from_file(path.c_str(), {true, nullptr});
        if (!ctx) {
            return 2;
        }
        for (int64_t i = 0; i < gguf_get_n_tensors(ctx); ++i) {
            experts += std::strstr(gguf_get_tensor_name(ctx, i), "_exps.weight") != nullptr;
        }
        gguf_free(ctx);
    }
    if (experts != 2) {
        return 3;
    }
    // every shard named by the caller: no duplicates
    if (localai_gguf::shard_paths({first, second, third}) != all) {
        return 4;
    }
    // a shard from another directory replaces the derived name
    if (localai_gguf::shard_paths({first, "other/moe-00002-of-00003.gguf"}) !=
            std::vector<std::string>{first, "other/moe-00002-of-00003.gguf", third}) {
        return 5;
    }
    // a single file, and a split whose name does not say so, stay as they are
    write("./single.gguf", "blk.0.ffn_up_exps.weight", 0);
    if (localai_gguf::shard_paths({"./single.gguf"}) != std::vector<std::string>{"./single.gguf"}) {
        return 6;
    }
    write("./renamed.gguf", nullptr, 3);
    if (localai_gguf::shard_paths({"./renamed.gguf"}) != std::vector<std::string>{"./renamed.gguf"}) {
        return 7;
    }
    for (const auto & path : all) {
        std::remove(path.c_str());
    }
    std::remove("./single.gguf");
    std::remove("./renamed.gguf");
    return 0;
}
