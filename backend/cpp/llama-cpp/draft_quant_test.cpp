// draft_quant_test.cpp: the cache logic of draft_quant.h with in-memory files.
#include "draft_quant.h"

#include <cstdio>
#include <cstdlib>
#include <map>
#include <regex>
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
        f.worth = [this](const std::string &) { return full; };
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
    {
        // the NemoChonk MTP file: BF16 head, embedding, attention and shared expert; MXFP4 routed experts
        using ti = draft_quant::tensor_info;
        std::vector<ti> mtp = {
            { "output.weight", true, false, 1610612736 },     { "token_embd.weight", true, false, 1610612736 },
            { "blk.40.attn_q.weight", true, false, 25165824 }, { "blk.40.nextn.eh_proj.weight", true, false, 37748736 },
            { "blk.40.ffn_up_exps.weight", false, true, 855638016 }, { "blk.40.ffn_down_exps.weight", false, true, 855638016 },
        };
        const draft_quant::plan p = draft_quant::make_plan(mtp);
        EXPECT(p.worth, "a mixed MTP file is worth a copy");
        EXPECT(p.keep.size() == 2 && p.keep[0] == "blk.40.ffn_up_exps.weight", "the quantized experts keep their type");
        // a target file: Q6_K and Q8_0 matrices with a few small BF16 ones
        std::vector<ti> target = { { "blk.0.ssm_alpha.weight", true, false, 1000000 }, { "blk.0.attn_gate.weight", false, true, 50000000 },
                                   { "output.weight", false, true, 900000000 } };
        EXPECT(!draft_quant::make_plan(target).worth, "a target with a few BF16 matrices is not copied");
        EXPECT(!draft_quant::make_plan({ { "a.weight", false, true, 10 } }).worth, "a quantized file is not copied");
        EXPECT(!draft_quant::make_plan({}).worth, "an empty list is not copied");
        std::vector<ti> full = { { "a.weight", true, false, 10 }, { "b.weight", true, false, 10 } };
        const draft_quant::plan pf = draft_quant::make_plan(full);
        EXPECT(pf.worth && pf.keep.empty(), "a full-precision file is copied with nothing kept");
        EXPECT(draft_quant::make_plan({ { "a.weight", true, false, 25 }, { "b.weight", false, true, 75 } }).worth, "a quarter is enough");
        EXPECT(!draft_quant::make_plan({ { "a.weight", true, false, 24 }, { "b.weight", false, true, 76 } }).worth, "under a quarter is not");
        const std::string pat = draft_quant::exact_pattern("blk.40.ffn_up_exps.weight");
        EXPECT(pat == "^blk\\.40\\.ffn_up_exps\\.weight$", "exact pattern escapes the dots");
        const std::regex re(pat);
        EXPECT(std::regex_search("blk.40.ffn_up_exps.weight", re), "the pattern matches its name");
        EXPECT(!std::regex_search("blk.40.ffn_up_exps.weight2", re) && !std::regex_search("blk.4000ffn_up_exps.weight", re) &&
                   !std::regex_search("blk.140.ffn_up_exps.weight", re), "and no other name");
        EXPECT(draft_quant::exact_pattern("a+b(c)[d]") == "^a\\+b\\(c\\)\\[d\\]$", "regex characters are escaped");
    }
    if (failures) {
        std::fprintf(stderr, "draft_quant_test: %d failures\n", failures);
        return 1;
    }
    std::printf("draft_quant_test: ok\n");
    return 0;
}
