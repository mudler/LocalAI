#pragma once
// draft_quant.h: a quantized copy of a drafter with full-precision weights, made once at load and kept next to it.
//
// A DFlash-family or MTP drafter often ships in BF16 only. Its weights are read at every drafted round, so their
// size is a part of the round time (Qwen4-35B-A3B's DFlash2 drafter: 754 MiB BF16, 401 MiB Q8_0). With the switch
// on, the backend quantizes the drafter file once (llama_model_quantize, a few seconds on the CPU) into a cache file
// in the same directory and loads that file. The target verifies every draft token, so the reply stays the target's.
//
// A drafter can also mix types: an MTP file of a mixture-of-experts model can have quantized routed experts (MXFP4)
// and a BF16 head, attention and shared expert. The copy then quantizes the BF16 and F16 matrices to Q8_0 and keeps
// every quantized and F32 tensor as it is (one exact-name override per tensor), so no weight is quantized twice and
// a small F32 projection stays F32. A file whose full-precision matrices are less than a quarter of its matrix bytes is loaded as it is: the
// gain would be small, and a target model file is not copied.
//
// The cache file is `<dir>/.localai-draft-cache/<name>.<type>.<hash>.gguf`, where <hash> is a 64-bit hash of the
// whole source file and the type, so a changed source makes a new name. A small side file `<cache>.ok` holds the
// hash of the cache file itself, written after the quantized file is complete; a cache file whose hash does not
// match is made again. Any error (no space, a read error, a failed quantize, a file with few full-precision weights)
// returns the source path: the drafter loads as it is. Nothing is written outside the drafter's directory.
//
// The functions here take the file operations as arguments (draft_quant_io), so the logic is testable without
// llama.cpp; grpc-server.cpp passes the real ones.

#include <cstdint>
#include <cstdio>
#include <functional>
#include <string>
#include <vector>

namespace draft_quant {

// FNV-1a over 64-bit words, seeded; a fast content hash (not a cryptographic one) for the cache name.
inline uint64_t hash_bytes(const unsigned char * p, size_t n, uint64_t h) {
    const uint64_t prime = 1099511628211ULL;
    size_t i = 0;
    for (; i + 8 <= n; i += 8) {
        uint64_t w = 0;
        for (int b = 0; b < 8; ++b) {
            w |= (uint64_t) p[i + b] << (8 * b);
        }
        h ^= w;
        h *= prime;
    }
    for (; i < n; ++i) {
        h ^= p[i];
        h *= prime;
    }
    return h;
}

// Hash of a whole file and its size; false on a read error.
inline bool hash_file(const std::string & path, uint64_t & out) {
    FILE * f = std::fopen(path.c_str(), "rb");
    if (!f) {
        return false;
    }
    uint64_t h = 14695981039346656037ULL;
    uint64_t size = 0;
    static thread_local unsigned char buf[1 << 20];
    size_t n;
    while ((n = std::fread(buf, 1, sizeof(buf), f)) > 0) {
        h = hash_bytes(buf, n, h);
        size += n;
    }
    const bool ok = !std::ferror(f);
    std::fclose(f);
    h = hash_bytes(reinterpret_cast<const unsigned char *>(&size), sizeof(size), h);
    out = h;
    return ok;
}

inline std::string hex64(uint64_t v) {
    char b[17];
    std::snprintf(b, sizeof(b), "%016llx", (unsigned long long) v);
    return b;
}

inline std::string dir_of(const std::string & path) {
    const size_t s = path.find_last_of('/');
    return s == std::string::npos ? std::string(".") : (s == 0 ? std::string("/") : path.substr(0, s));
}

inline std::string base_of(const std::string & path) {
    const size_t s = path.find_last_of('/');
    std::string b = s == std::string::npos ? path : path.substr(s + 1);
    if (b.size() > 5 && b.compare(b.size() - 5, 5, ".gguf") == 0) {
        b.resize(b.size() - 5);
    }
    return b;
}

inline std::string cache_dir(const std::string & src) {
    return dir_of(src) + "/.localai-draft-cache";
}

// type: the quant type name in lower case ("q8_0"); src_hash: hash_file of the source
inline std::string cache_path(const std::string & src, const std::string & type, uint64_t src_hash) {
    const uint64_t key = hash_bytes(reinterpret_cast<const unsigned char *>(type.data()), type.size(), src_hash);
    return cache_dir(src) + "/" + base_of(src) + "." + type + "." + hex64(key) + ".gguf";
}

// One weight matrix of a drafter file (1-D tensors and biases are left out by the caller).
struct tensor_info {
    std::string name;
    bool        full = false;      // BF16 or F16
    bool        quantized = false; // a quantized type (kept as it is)
    uint64_t    bytes = 0;
};

struct plan {
    bool                     worth = false; // make a copy
    std::vector<std::string> keep;          // quantized matrices that keep their type
};

// A copy is worth making when the full-precision matrices are at least a quarter of the matrix bytes.
inline plan make_plan(const std::vector<tensor_info> & ts) {
    plan p;
    uint64_t full = 0, all = 0;
    for (const tensor_info & t : ts) {
        all += t.bytes;
        if (t.full) {
            full += t.bytes;
        } else if (t.quantized) {
            p.keep.push_back(t.name);
        }
    }
    p.worth = full > 0 && 4 * full >= all;
    return p;
}

// A pattern (std::regex, ECMAScript) that matches exactly one tensor name, for the tensor overrides of
// llama_model_quantize.
inline std::string exact_pattern(const std::string & name) {
    std::string r = "^";
    for (const char c : name) {
        if (std::string("\\^$.|?*+()[]{}").find(c) != std::string::npos) {
            r += '\\';
        }
        r += c;
    }
    return r + "$";
}

struct io {
    std::function<bool(const std::string &, uint64_t &)> hash = hash_file;          // whole-file hash
    std::function<bool(const std::string &)> worth;                                 // make_plan(...).worth for the file
    std::function<bool(const std::string &)> make_dir;                              // creates the cache dir (ok if it exists)
    std::function<bool(const std::string &, std::string &)> read_text;              // false when missing
    std::function<bool(const std::string &, const std::string &)> write_text;
    std::function<bool(const std::string &, const std::string &)> quantize;         // src, dst
    std::function<bool(const std::string &, const std::string &)> rename;           // from, to (same directory)
    std::function<void(const std::string &)> remove;
};

struct result {
    std::string path;      // the file to load
    bool        made = false;  // quantized now
    bool        cached = false; // a verified cache file was used
    std::string note;      // a line for the log
};

// The drafter file to load: a verified quantized copy of src, made if needed, or src itself.
inline result resolve(const std::string & src, const std::string & type, const io & f) {
    result r;
    r.path = src;
    uint64_t hs = 0;
    if (!f.hash(src, hs)) {
        r.note = "the drafter could not be read for its hash; loading it as it is";
        return r;
    }
    const std::string dst = cache_path(src, type, hs);
    const std::string ok  = dst + ".ok";
    std::string want;
    uint64_t hd = 0;
    if (f.read_text(ok, want) && f.hash(dst, hd) && want == hex64(hd)) {
        r.path = dst;
        r.cached = true;
        r.note = "the " + type + " copy of the drafter from the cache: " + dst;
        return r;
    }
    if (!f.worth(src)) {
        r.note = "the drafter has few full-precision weights; loading it as it is";
        return r;
    }
    if (!f.make_dir(cache_dir(src))) {
        r.note = "no cache directory next to the drafter; loading it as it is";
        return r;
    }
    const std::string tmp = dst + ".part";
    f.remove(ok);
    f.remove(tmp);
    if (!f.quantize(src, tmp) || !f.hash(tmp, hd) || !f.rename(tmp, dst) || !f.write_text(ok, hex64(hd))) {
        f.remove(tmp);
        f.remove(dst);
        f.remove(ok);
        r.note = "the " + type + " copy of the drafter failed; loading the drafter as it is";
        return r;
    }
    r.path = dst;
    r.made = true;
    r.note = "made the " + type + " copy of the drafter: " + dst;
    return r;
}

} // namespace draft_quant
