// draft_quant_test.cpp: the cache logic of draft_quant.h with in-memory files.
#include "draft_quant.h"

#include <cstdio>
#include <cstdlib>
#include <map>
#include <set>

static int failures = 0;
#define EXPECT(c, m) do { if (!(c)) { std::fprintf(stderr, "FAIL %s:%d %s\n", __FILE__, __LINE__, m); failures++; } } while (0)

struct fs {
    std::map<std::string, std::string> files;
    std::set<std::string> dirs;
    bool full = true, quant_ok = true, dir_ok = true;
    int  quantized = 0;
    draft_quant::io io() {
        draft_quant::io f;
        f.hash = [this](const std::string & p, uint64_t & h) {
            auto it = files.find(p);
            if (it == files.end()) return false;
            h = draft_quant::hash_bytes(reinterpret_cast<const unsigned char *>(it->second.data()), it->second.size(), 7);
            return true;
        };
        f.full_precision = [this](const std::string &) { return full; };
        f.make_dir = [this](const std::string & d) { if (!dir_ok) return false; dirs.insert(d); return true; };
        f.read_text = [this](const std::string & p, std::string & t) { auto it = files.find(p); if (it == files.end()) return false; t = it->second; return true; };
        f.write_text = [this](const std::string & p, const std::string & t) { files[p] = t; return true; };
        f.quantize = [this](const std::string & s, const std::string & d) {
            if (!quant_ok) { files[d] = "half"; return false; }
            quantized++; files[d] = "q8(" + files[s] + ")"; return true; };
        f.rename = [this](const std::string & a, const std::string & b) { auto it = files.find(a); if (it == files.end()) return false; files[b] = it->second; files.erase(it); return true; };
        f.remove = [this](const std::string & p) { files.erase(p); };
        return f;
    }
};

int main() {
    const std::string src = "/models/drafters/dflash2-Qwen4-BF16.gguf";
    EXPECT(draft_quant::dir_of(src) == "/models/drafters", "dir");
    EXPECT(draft_quant::base_of(src) == "dflash2-Qwen4-BF16", "base without .gguf");
    {
        fs v; v.files[src] = "weights-a";
        auto r = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r.made && r.path != src, "the first load makes the copy");
        EXPECT(r.path.rfind("/models/drafters/.localai-draft-cache/dflash2-Qwen4-BF16.q8_0.", 0) == 0, "the cache sits next to the drafter");
        EXPECT(v.files.count(r.path + ".ok") == 1 && v.files.count(r.path + ".part") == 0, "the ok file, no part file");
        auto r2 = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r2.cached && r2.path == r.path && v.quantized == 1, "the second load uses the cache");
        v.files[r.path] = "corrupt";
        auto r3 = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r3.made && v.quantized == 2 && v.files[r.path] == "q8(weights-a)", "a cache file that fails its hash is made again");
        v.files[src] = "weights-b";
        auto r4 = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r4.made && r4.path != r.path, "a changed source gets a new name");
        auto r5 = draft_quant::resolve(src, "q4_0", v.io());
        EXPECT(r5.made && r5.path != r4.path, "the type is in the name");
        for (const auto & kv : v.files) {
            EXPECT(kv.first.rfind("/models/drafters/", 0) == 0, "nothing outside the drafter's directory");
        }
    }
    {
        fs v; v.files[src] = "w"; v.quant_ok = false;
        auto r = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r.path == src && !r.made, "a failed quantize loads the source");
        EXPECT(v.files.size() == 1, "and leaves no partial file");
    }
    {
        fs v; v.files[src] = "w"; v.full = false;
        auto r = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r.path == src && v.quantized == 0, "a drafter that is already quantized loads as it is");
    }
    {
        fs v; v.files[src] = "w"; v.dir_ok = false;
        auto r = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r.path == src, "no cache directory: the source");
    }
    {
        fs v;
        auto r = draft_quant::resolve(src, "q8_0", v.io());
        EXPECT(r.path == src, "an unreadable source: the source path, the loader reports the error");
    }
    {
        // the real file hash
        const char * p = "draft_quant_test.tmp";
        FILE * f = std::fopen(p, "wb"); std::fputs("abc", f); std::fclose(f);
        uint64_t a = 0, b = 0;
        EXPECT(draft_quant::hash_file(p, a), "hash_file reads");
        f = std::fopen(p, "wb"); std::fputs("abd", f); std::fclose(f);
        EXPECT(draft_quant::hash_file(p, b) && a != b, "a changed byte changes the hash");
        std::remove(p);
        EXPECT(!draft_quant::hash_file(p, a), "a missing file is an error");
    }
    if (failures) {
        std::fprintf(stderr, "draft_quant_test: %d failures\n", failures);
        return 1;
    }
    std::printf("draft_quant_test: ok\n");
    return 0;
}
