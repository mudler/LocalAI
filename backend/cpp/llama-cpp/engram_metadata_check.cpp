// SPDX-License-Identifier: MIT
#include "engram_metadata.h"
#include <cstdio>
#include <cstdlib>

// Only the GGUF headers are written: a reader that needs the tensor payload
// cannot pass this test. ctest gives this check its own working directory.
int main() {
    const std::string first = "test-00001-of-00002.gguf", second = "test-00002-of-00002.gguf";
    auto write = [&](const std::string & path, unsigned index, const char * arch) {
        auto ctx = gguf_init_empty();
        gguf_set_val_str(ctx, "general.architecture", arch);
        gguf_set_val_u16(ctx, "split.count", 2);
        gguf_set_val_u16(ctx, "split.no", index);
        auto gg = ggml_init({4096, nullptr, true});
        if (index && std::string(arch) != "llama") {
            auto * t = ggml_new_tensor_2d(gg, GGML_TYPE_Q4_0, 64, 3);
            ggml_set_name(t, engram_fit::tensor);
            gguf_add_tensor(ctx, t);
        }
        if (!gguf_write_to_file(ctx, path.c_str(), true)) std::abort();
        ggml_free(gg);
        gguf_free(ctx);
    };
    write(first, 0, "qwen4exp");
    write(second, 1, "qwen4exp");
    const auto m = engram_fit::inspect({first});
    if (m.architecture != "qwen4exp" || m.skip || m.bytes != 6 * 18) return 1;
    if (!engram_fit::inspect({first, second, "replacement.gguf"}).skip) return 2;
    write(first, 0, "gemma4");
    write(second, 1, "gemma4");
    if (engram_fit::inspect({first}).bytes != 6 * 18) return 3;
    write(first, 0, "llama");
    write(second, 1, "llama");
    if (engram_fit::inspect({first}).bytes) return 4;
    std::remove(second.c_str());
    if (!engram_fit::inspect({first}).skip) return 5;
    // ds4 files: one table per Engram layer, their sizes add up
    {
        auto ctx = gguf_init_empty();
        gguf_set_val_str(ctx, "general.architecture", "deepseek41");
        auto gg = ggml_init({4096, nullptr, true});
        for (const char * name : { "blk.1.engram_embd.weight", "blk.14.engram_embd.weight", "blk.1.engram_kv.weight" }) {
            auto * t = ggml_new_tensor_2d(gg, GGML_TYPE_I8, 264, 3);
            ggml_set_name(t, name);
            gguf_add_tensor(ctx, t);
        }
        if (!gguf_write_to_file(ctx, first.c_str(), true)) std::abort();
        ggml_free(gg);
        gguf_free(ctx);
        const auto d = engram_fit::inspect({first});
        if (d.architecture != "deepseek41" || d.skip || !d.layer_tables || d.bytes != 2 * 264 * 3) return 6;
    }
    std::remove(first.c_str());
}
