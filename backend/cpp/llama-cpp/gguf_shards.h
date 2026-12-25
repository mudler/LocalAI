// SPDX-License-Identifier: MIT
#pragma once
#include "gguf.h"
#include "llama.h"

#include <memory>
#include <string>
#include <vector>

// The files of a GGUF model. A split model is named by its first shard only and the
// loader opens the others itself, so a reader of tensor headers has to list them too:
// the first shard of a split can hold no tensor at all.
namespace localai_gguf {

// `paths` with every shard that split.count of the first file announces, in shard order.
// A shard the caller names explicitly (another directory) replaces the derived name.
// Returns `paths` unchanged for a single file and for names without the split suffix.
inline std::vector<std::string> shard_paths(const std::vector<std::string> & paths) {
    if (paths.empty()) {
        return paths;
    }
    std::unique_ptr<gguf_context, decltype(&gguf_free)> first(
        gguf_init_from_file(paths.front().c_str(), {true, nullptr}), gguf_free);
    if (!first) {
        return paths;
    }
    const int64_t key = gguf_find_key(first.get(), "split.count");
    if (key < 0 || gguf_get_kv_type(first.get(), key) != GGUF_TYPE_UINT16) {
        return paths;
    }
    const int count = gguf_get_val_u16(first.get(), key);
    if (count <= 1) {
        return paths;
    }
    std::vector<char> prefix(paths.front().size() + 1), name(paths.front().size() + 32);
    if (!llama_split_prefix(prefix.data(), prefix.size(), paths.front().c_str(), 0, count)) {
        return paths;
    }
    const auto base = [](const std::string & p) { return p.substr(p.find_last_of("/\\") + 1); };
    std::vector<bool>        used(paths.size(), false);
    std::vector<std::string> out;
    for (int i = 0; i < count; ++i) {
        if (!llama_split_path(name.data(), name.size(), prefix.data(), i, count)) {
            return paths;
        }
        std::string path = name.data();
        for (size_t j = 0; j < paths.size(); ++j) {
            if (!used[j] && base(paths[j]) == base(path)) {
                path    = paths[j];
                used[j] = true;
                break;
            }
        }
        out.push_back(path);
    }
    for (size_t j = 0; j < paths.size(); ++j) {
        if (!used[j]) {
            out.push_back(paths[j]);
        }
    }
    return out;
}

} // namespace localai_gguf
