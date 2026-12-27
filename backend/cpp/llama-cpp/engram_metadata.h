// SPDX-License-Identifier: MIT
#pragma once

#include "gguf.h"
#include "llama.h"
#include <cstring>
#include <memory>
#include <string>
#include <vector>

namespace engram_fit {
constexpr char tensor[] = "per_layer_token_embd.weight";
// The files of the ds4 engine have a table per Engram layer: blk.N.engram_embd.weight (patches/0348).
constexpr char layer_tensor[] = ".engram_embd.weight";
struct metadata {
    size_t bytes = 0;
    const char * skip = nullptr;
    std::string architecture;
    bool layer_tables = false; // ds4 file: the tables stay mapped from the file
};

inline metadata inspect(const std::vector<std::string> & paths) {
    using ctx = std::unique_ptr<gguf_context, decltype(&gguf_free)>;
    auto open = [](const std::string & path) {
        return ctx(gguf_init_from_file(path.c_str(), {true, nullptr}), gguf_free);
    };
    if (paths.empty()) return {};
    auto shard = open(paths.front());
    if (!shard) return {};
    const auto arch = gguf_find_key(shard.get(), "general.architecture");
    if (arch < 0 || gguf_get_kv_type(shard.get(), arch) != GGUF_TYPE_STRING) return {};
    const std::string architecture = gguf_get_val_str(shard.get(), arch);
    metadata m{0, nullptr, architecture};
    const metadata unknown{0, "incomplete split metadata", architecture};
    unsigned count = 1;
    const auto key = gguf_find_key(shard.get(), "split.count");
    if (key >= 0) {
        if (gguf_get_kv_type(shard.get(), key) != GGUF_TYPE_UINT16) return unknown;
        count = gguf_get_val_u16(shard.get(), key);
        if (!count) return unknown;
    }
    // Extra explicit paths can replace the bundled PLE, including a missing backbone shard.
    if (paths.size() > count) return {0, "explicit extra shard", architecture};
    std::vector<char> prefix(paths.front().size() + 1), name(prefix.size());
    bool numbered = count > 1 && llama_split_prefix(prefix.data(), prefix.size(), paths.front().c_str(), 0, count);
    if (!numbered && count != paths.size()) return unknown;
    size_t supplied = 1;
    for (unsigned i = 0; i < count; ++i) {
        if (i) {
            std::string path;
            if (numbered) {
                if (!llama_split_path(name.data(), name.size(), prefix.data(), i, count)) return unknown;
                path = name.data();
                // The loader permits explicit backbone shards from other directories.
                auto basename = [](const std::string & p) { return p.substr(p.find_last_of("/\\") + 1); };
                for (size_t j = 1; j < paths.size(); ++j) {
                    if (basename(paths[j]) == basename(path)) { path = paths[j]; ++supplied; break; }
                }
            } else {
                path = paths[i]; ++supplied;
            }
            shard = open(path);
            if (!shard) return unknown;
        }
        if (count > 1) {
            const auto idx = gguf_find_key(shard.get(), "split.no");
            if (idx < 0 || gguf_get_kv_type(shard.get(), idx) != GGUF_TYPE_UINT16 || gguf_get_val_u16(shard.get(), idx) != i) return unknown;
        }
        const auto id = gguf_find_tensor(shard.get(), tensor);
        if (id >= 0) {
            if (m.bytes) return unknown;
            m.bytes = gguf_get_tensor_size(shard.get(), id);
        }
        for (int64_t t = 0; t < gguf_get_n_tensors(shard.get()); ++t) {
            const std::string name = gguf_get_tensor_name(shard.get(), t);
            const size_t n = sizeof(layer_tensor) - 1;
            if (name.size() > n && name.compare(name.size() - n, n, layer_tensor) == 0) {
                m.bytes += gguf_get_tensor_size(shard.get(), t);
                m.layer_tables = true;
            }
        }
    }
    if (supplied != paths.size()) return {0, "explicit extra shard", architecture};
    return m;
}
} // namespace engram_fit
