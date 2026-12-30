// SPDX-License-Identifier: MIT
//
// Checks the disk prompt cache of patches/0006 and 0007 against the real
// server_prompt_cache_disk (server-slot-sched.cpp): a prompt saved in one
// cache namespace is found again after a restart in that namespace and only
// there, a zero-retention prompt never reaches the disk, a partial prefix is
// matched by comparing tokens, and the "written only after two requests
// share the prefix" rule counts per namespace. It also checks that the compat
// id of patches/0355 and 0361 follows the content of a model file, not its
// path, and the device class, and that a file another process adds is found.
//
// It links the server library of the llama.cpp tree, so it runs under ctest
// (-DLLAMA_GRPC_BUILD_TESTS=ON) and not in backend/cpp/run-unit-tests.sh.
#include "server-slot-sched.h"

#include "common.h"
#include "gguf.h"

#include <chrono>
#include <cstdio>
#include <filesystem>
#include <fstream>
#include <string>
#include <thread>

namespace fs = std::filesystem;

static int failures = 0;

#define CHECK(cond, what)                                              \
    do {                                                               \
        if (!(cond)) {                                                 \
            std::fprintf(stderr, "FAIL %d: %s\n", __LINE__, what);     \
            failures++;                                                \
        }                                                              \
    } while (0)

static const std::string COMPAT = "0123456789abcdef";

static prompt_cache_policy::salt_t salt_of(uint8_t v) {
    prompt_cache_policy::salt_t s;
    s.fill(v);
    return s;
}

// n tokens, the tokens from `diverge` on are shifted so two prompts differ there
static void fill(server_tokens & t, const prompt_cache_policy::salt_t & salt, bool persist, size_t n, size_t diverge = (size_t) -1) {
    for (size_t i = 0; i < n; i++) {
        t.push_back((llama_token) (100 + i + (i >= diverge ? 5000 : 0)));
    }
    t.set_cache_key(salt, persist, 0);
}

static server_prompt_cache_state make_state(const prompt_cache_policy::salt_t & salt, bool persist, size_t n) {
    server_prompt_cache_state st;
    fill(st.prompt.tokens, salt, persist, n);
    st.data.main.resize(4096);
    for (size_t i = 0; i < 4096; i++) {
        st.data.main.data()[i] = (uint8_t) (i * 31 + n);
    }
    return st;
}

static std::unique_ptr<server_prompt_cache_disk> open_disk(const fs::path & dir, uint32_t min_reuse) {
    auto disk = std::make_unique<server_prompt_cache_disk>(dir.string(), COMPAT, 0, false);
    server_prompt_cache_disk_opts opts;
    disk->min_tokens = 64;
    opts.free_space  = { 1, 1 }; // the free space of the build machine must not decide the result
    opts.min_reuse  = min_reuse;
    opts.queue_limit = 0; // synchronous writes
    disk->configure(opts);
    return disk;
}

static void write_file(const fs::path & path, const std::string & content) {
    std::ofstream(path, std::ios::binary) << content;
}

static std::string compat_of(const fs::path & model, const std::string & device_class = "cpu") {
    common_params params;
    params.model.path = model.string();
    return server_prompt_cache_disk_compat(params, device_class, 1, std::nullopt);
}

// A split GGUF whose first shard holds no tensor, only the shard count.
static fs::path write_split(const fs::path & dir) {
    fs::create_directories(dir);
    const fs::path first = dir / "split-00001-of-00002.gguf";
    gguf_context * gguf = gguf_init_empty();
    gguf_set_val_u16(gguf, "split.count", 2);
    gguf_write_to_file(gguf, first.string().c_str(), true);
    gguf_free(gguf);
    write_file(dir / "split-00002-of-00002.gguf", "weights");
    return first;
}

// every shard of a split model is part of the id, not only the one that names it
static void check_compat_split(const fs::path & root) {
    const fs::path a = write_split(root / "split-a");
    const fs::path b = write_split(root / "split-b");
    const fs::path a2 = root / "split-a" / "split-00002-of-00002.gguf";
    const fs::path b2 = root / "split-b" / "split-00002-of-00002.gguf";
    const std::string sha_1(64, 'a');
    const std::string sha_2(64, 'b');
    for (const auto & p : { a, a2, b, b2 }) {
        write_file(p.string() + ".sha256", sha_1);
    }
    CHECK(compat_of(a) == compat_of(b), "the same shards give the same id");

    write_file(b2.string() + ".sha256", sha_2);
    CHECK(compat_of(a) != compat_of(b), "other content in a later shard gives another id");

    // without a sidecar the later shard is still known by path, size and mtime
    fs::remove(a2.string() + ".sha256");
    const std::string before = compat_of(a);
    write_file(a2, "other weights");
    CHECK(compat_of(a) != before, "a changed later shard without a sha256 file gives another id");
}

// copies of a model file on two machines: other directory, other mtime
static void check_compat(const fs::path & root) {
    const fs::path a = root / "a" / "model.gguf";
    const fs::path b = root / "b" / "model.gguf";
    const std::string sha_1(64, 'a');
    const std::string sha_2(64, 'b');
    for (const auto & p : { a, b }) {
        fs::create_directories(p.parent_path());
        write_file(p, "weights");
    }
    fs::last_write_time(b, fs::last_write_time(a) - std::chrono::hours(1));

    CHECK(compat_of(a) != compat_of(b), "without a sha256 file the path and mtime count");

    write_file(a.string() + ".sha256", sha_1);
    write_file(b.string() + ".sha256", sha_1 + "\n");
    CHECK(compat_of(a) == compat_of(b), "the same content gives the same id");
    CHECK(compat_of(a, "cpu") != compat_of(b, "gpu"), "another device class gives another id");

    write_file(b.string() + ".sha256", sha_2);
    CHECK(compat_of(a) != compat_of(b), "other content gives another id");

    // a sidecar older than its model file, or one without a digest, is ignored
    write_file(b.string() + ".sha256", sha_1);
    fs::last_write_time(b.string() + ".sha256", fs::last_write_time(b) - std::chrono::seconds(1));
    CHECK(compat_of(a) != compat_of(b), "a stale sha256 file is ignored");
    write_file(b.string() + ".sha256", "not a digest");
    CHECK(compat_of(a) != compat_of(b), "a malformed sha256 file is ignored");

    check_compat_split(root);
}

// a file that another process adds after the directory was read is found by
// the next has_better, also when the slot already holds a part of the prompt
static void check_added_file(const fs::path & dir) {
    fs::create_directories(dir);
    const auto salt = salt_of(0xa1);
    auto reader = open_disk(dir, 1);
    auto writer = open_disk(dir, 1);

    server_tokens req;
    fill(req, salt, true, 160);
    CHECK(!reader->has_better(req, 32, 4096, 0.25f), "nothing on disk yet");

    // the mtime of a directory has the resolution of the kernel tick
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    auto st = make_state(salt, true, 128);
    CHECK(writer->save(st), "another process saves a prompt");

    server_tokens req_private;
    fill(req_private, salt, false, 160);
    CHECK(!reader->has_better(req_private, 32, 4096, 0.25f), "a zero-retention request does not look");
    CHECK(reader->has_better(req, 32, 4096, 0.25f), "the added file is found on a warm slot");
    CHECK(!reader->has_better(req, 128, 4096, 0.25f), "nothing to gain over a slot that holds it all");
}

// the prompt speed is on disk with the first entry that follows its measure,
// while the process runs: a copy of the entry to another node carries it
static void check_live_speed(const fs::path & dir) {
    fs::create_directories(dir);
    const auto salt = salt_of(0xa1);
    auto disk = open_disk(dir, 1);

    auto st = make_state(salt, true, 128);
    CHECK(disk->save(st) && !fs::exists(dir / ".speed"), "no speed before a measure");

    disk->observe_prefill(4096, 2.0);
    auto st_long = make_state(salt, true, 256);
    CHECK(disk->save(st_long), "the next prompt is saved");
    const auto read = [&]() {
        std::ifstream in(dir / ".speed");
        std::string key;
        double value = 0;
        in >> key >> value;
        return key == "prefill_tps" ? value : -1.0;
    };
    CHECK(read() == 2048.0, "the speed is on disk while the cache is open");

    fs::remove(dir / ".speed");
    auto st_longer = make_state(salt, true, 384);
    CHECK(disk->save(st_longer) && read() == 2048.0, "a speed file that was removed comes back");
}

// A weak reference observes allocation identity without keeping the old data alive.
static void check_ram_eviction(const fs::path & dir) {
    enum scenario { match, no_draft, shared_main, shared_draft, resized_main, resized_draft,
                    other_namespace, private_prompt, other_lora, disk_writer, multiple, spare_room };
    for (auto test : { match, no_draft, shared_main, shared_draft, resized_main, resized_draft,
                       other_namespace, private_prompt, other_lora, disk_writer, multiple, spare_room }) {
        server_prompt_cache cache(1, 0);
        if (test == disk_writer) {
            cache.disk = open_disk(dir, 1);
        }
        if (test == multiple) {
            cache.states.push_back(make_state(salt_of(3), true, 128));
        }
        cache.states.push_back(make_state(salt_of(1), true, 128));
        auto & old = cache.states.back();
        old.data.drft.assign(test == no_draft ? 0 : 256, 42);
        cache.limit_size = test == spare_room ? 16384 : 4608;
        std::weak_ptr<common_state_data> main = old.data.main.buf;
        std::weak_ptr<common_state_data> draft = old.data.drft.buf;
        auto reader = test == shared_main ? main.lock() : test == shared_draft ? draft.lock() : nullptr;

        server_prompt next;
        fill(next.tokens, salt_of(test == other_namespace ? 2 : 1), test != private_prompt, 128, 120);
        next.n_system = 11;
        if (test == other_lora) {
            next.lora.emplace_back();
        }
        auto * entry = cache.alloc(next, test == resized_main ? 4095 : 4096,
                                   test == no_draft ? 0 : test == resized_draft ? 255 : 256);
        CHECK(entry && entry == &cache.states.back(), "export targets the newest entry");
        if (!entry) {
            continue;
        }
        const bool reuse = test == match || test == no_draft;
        CHECK((main.lock() == entry->data.main.buf) == reuse, "target ownership after eviction");
        CHECK((draft.lock() == entry->data.drft.buf) == reuse, "draft ownership after eviction");
        CHECK(entry->prompt.n_system == 11 && entry->prompt.tokens.get_common_prefix(next.tokens) == 128,
              "replacement uses the incoming metadata and tokens");
        CHECK(cache.states.size() == (test == spare_room ? 2u : 1u), "capacity determines eviction");
        CHECK(cache.size() <= cache.limit_size, "replacement respects the RAM limit");
    }
}

int main(int argc, char ** argv) {
    const fs::path dir = fs::path(argc > 1 ? argv[1] : ".") / "prompt-cache-disk-check";
    std::error_code ec;
    fs::remove_all(dir, ec);
    fs::create_directories(dir);

    check_ram_eviction(dir / "eviction");

    const auto salt_a = salt_of(0xa1);
    const auto salt_b = salt_of(0xb2);

    {
        auto disk = open_disk(dir, 1);

        // zero-retention: never written, never read
        auto st_private = make_state(salt_a, false, 128);
        CHECK(!disk->wants(st_private), "a zero-retention prompt is not wanted");
        CHECK(!disk->save(st_private), "a zero-retention prompt is not saved");

        // too short for a block
        auto st_short = make_state(salt_a, true, 10);
        CHECK(!disk->save(st_short), "a prompt under one block is not saved");

        auto st = make_state(salt_a, true, 128);
        CHECK(disk->wants(st), "a persistable prompt is wanted");
        CHECK(disk->save(st), "a persistable prompt is saved");
        CHECK(disk->get_entries().size() == 1, "one file");

        const std::string name = disk->get_entries().front().name;
        CHECK(name.size() == 72 && name.compare(17, 16, prompt_cache_policy::ns_id(salt_a)) == 0, "the namespace is in the file name");
    }

    // restart: a new object reads the directory again
    {
        auto disk = open_disk(dir, 1);
        CHECK(disk->get_entries().size() == 1, "the file is found after a restart");

        // the same namespace, the same prompt and more tokens: a hit
        server_tokens req_a;
        fill(req_a, salt_a, true, 160);
        server_prompt_cache_state out;
        CHECK(disk->load(req_a, 0, 4096, out), "restart hit in the same namespace");
        CHECK(out.prompt.tokens.size() == 128, "the saved prompt came back");
        CHECK(out.prompt.tokens.get_salt() == salt_a && out.prompt.tokens.get_persist(), "it takes the salt of the request and can be persisted again");
        CHECK(out.data.main.size() == 4096 && out.data.main.data()[7] == (uint8_t) (7 * 31 + 128), "the state is intact");

        // another namespace, the same tokens: no hit
        server_tokens req_b;
        fill(req_b, salt_b, true, 160);
        server_prompt_cache_state out_b;
        CHECK(!disk->load(req_b, 0, 4096, out_b), "no hit across namespaces");

        // the shared namespace is a namespace too
        server_tokens req_0;
        fill(req_0, salt_of(0), true, 160);
        server_prompt_cache_state out_0;
        CHECK(!disk->load(req_0, 0, 4096, out_0), "no hit from the shared namespace");

        // a zero-retention request reads nothing, whatever its salt
        server_tokens req_p;
        fill(req_p, salt_a, false, 160);
        server_prompt_cache_state out_p;
        CHECK(!disk->load(req_p, 0, 4096, out_p), "a zero-retention request does not read the disk");

        // a partial prefix is matched by comparing tokens: the request diverges at 100 of 128 tokens
        server_tokens req_part;
        fill(req_part, salt_a, true, 160, 100);
        server_prompt_cache_state out_part;
        CHECK(disk->load(req_part, 0, 4096, out_part), "a partial prefix hits");

        // a request that shares less than a quarter of the file does not trash it
        server_tokens req_far;
        fill(req_far, salt_a, true, 160, 10);
        server_prompt_cache_state out_far;
        CHECK(!disk->load(req_far, 0, 4096, out_far), "a short common prefix is not worth a read");

        // the file is no worse than the prefix the slot already holds
        server_tokens req_same;
        fill(req_same, salt_a, true, 160);
        server_prompt_cache_state out_same;
        CHECK(!disk->load(req_same, 128, 4096, out_same), "nothing to gain over the slot");
    }

    // the same prompt in another namespace is another file
    {
        auto disk = open_disk(dir, 1);
        auto st = make_state(salt_b, true, 128);
        CHECK(disk->save(st), "the same tokens in another namespace are saved");
        CHECK(disk->get_entries().size() == 2, "two files");

        server_tokens req_b;
        fill(req_b, salt_b, true, 160);
        server_prompt_cache_state out;
        CHECK(disk->load(req_b, 0, 4096, out) && out.prompt.tokens.get_salt() == salt_b, "each namespace finds its own");
    }

    // the reuse rule: written only after two requests share the prefix, counted per namespace
    {
        auto disk = open_disk(dir, 2);
        auto st = make_state(salt_a, true, 128);
        CHECK(!disk->likely_reused(st), "never seen");
        disk->observe_prompt(st.prompt.tokens);
        CHECK(!disk->likely_reused(st), "seen once");
        CHECK(!disk->wants_write_behind(st.prompt.tokens), "seen once: no background write");
        disk->observe_prompt(st.prompt.tokens);
        CHECK(disk->likely_reused(st), "seen twice");
        CHECK(disk->wants_write_behind(st.prompt.tokens), "seen twice: a background write is wanted");

        auto st_b = make_state(salt_b, true, 128);
        CHECK(!disk->likely_reused(st_b), "another namespace does not share the count");

        // a longer prompt that shares the first blocks counts too
        auto st_long = make_state(salt_a, true, 256);
        CHECK(disk->likely_reused(st_long), "the shared prefix of a longer prompt is reused");
    }

    // a server with a multimodal projector holds media placeholders: the reuse counter must not assert on it
    {
        auto disk = open_disk(dir, 2);
        auto st = make_state(salt_a, true, 128);
        st.prompt.tokens.has_mtmd = true;
        disk->observe_prompt(st.prompt.tokens);
        disk->observe_prompt(st.prompt.tokens);
        CHECK(disk->likely_reused(st), "the reuse rule works with a multimodal projector loaded");
        CHECK(disk->wants_write_behind(st.prompt.tokens), "and so does the background write");
    }

    check_compat(dir);
    check_added_file(dir / "added");
    check_live_speed(dir / "speed");

    fs::remove_all(dir, ec);

    if (failures > 0) {
        std::fprintf(stderr, "%d prompt cache disk check(s) failed\n", failures);
        return 1;
    }
    std::printf("prompt cache disk: all checks passed\n");
    return 0;
}
