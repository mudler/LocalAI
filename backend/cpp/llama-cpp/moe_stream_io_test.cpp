// SPDX-License-Identifier: MIT

#include "moe_stream_io.h"

#include <cstdio>

using namespace localai_moe_stream;

static int failures = 0;

#define CHECK(cond)                                                          \
    do {                                                                     \
        if (!(cond)) {                                                       \
            std::fprintf(stderr, "%s:%d: check failed: %s\n", __FILE__,      \
                         __LINE__, #cond);                                   \
            failures++;                                                      \
        }                                                                    \
    } while (0)

static void test_coalesce() {
    // out of order, one empty read, two runs in file 0 and one in file 1
    std::vector<read_req> in = {
        { 0, 300, 300, 100 },
        { 0, 100, 100, 100 },
        { 1, 0, 1000, 50 },
        { 0, 200, 200, 100 },
        { 0, 500, 500, 0 },
        { 0, 600, 600, 10 },
    };
    const auto out = coalesce(in);
    CHECK(out.size() == 3);
    CHECK(out[0].file == 0 && out[0].file_off == 100 && out[0].dst_off == 100 && out[0].size == 300);
    CHECK(out[1].file == 0 && out[1].file_off == 600 && out[1].size == 10);
    CHECK(out[2].file == 1 && out[2].file_off == 0 && out[2].dst_off == 1000 && out[2].size == 50);

    // contiguous in the file but not in the destination: kept apart
    const auto apart = coalesce({ { 0, 0, 0, 10 }, { 0, 10, 50, 10 } });
    CHECK(apart.size() == 2);

    CHECK(coalesce({}).empty());
}

static uint64_t total(const std::vector<chunk> & chunks) {
    uint64_t n = 0;
    for (const auto & c : chunks) {
        for (const auto & p : c.pieces) {
            n += p.size;
        }
    }
    return n;
}

static void test_plan_chunks() {
    // one read of 10 units, pieces of at most 3, staging of 8
    const auto chunks = plan_chunks({ { 0, 1000, 0, 10 } }, 8, 3, 1);
    CHECK(chunks.size() == 2);
    CHECK(total(chunks) == 10);
    CHECK(chunks[0].pieces.size() == 3); // 3 + 3 + 2
    CHECK(chunks[0].used == 8);
    CHECK(chunks[0].pieces[2].size == 2 && chunks[0].pieces[2].staging_off == 6);
    CHECK(chunks[1].pieces.size() == 1 && chunks[1].pieces[0].size == 2);
    CHECK(chunks[1].pieces[0].file_off == 1008 && chunks[1].pieces[0].dst_off == 8 && chunks[1].pieces[0].staging_off == 0);

    // every piece stays inside its chunk and pieces map file and destination in step
    const std::vector<read_req> reqs = { { 0, 0, 0, 1000 }, { 1, 77, 5000, 333 }, { 0, 4096, 2000, 1 } };
    const auto c2 = plan_chunks(reqs, 256, 100, 64);
    CHECK(total(c2) == 1334);
    for (const auto & c : c2) {
        CHECK(c.used <= 256);
        for (const auto & p : c.pieces) {
            CHECK(p.size > 0 && p.size <= 100);
            CHECK(p.staging_off % 64 == 0);
            CHECK(p.staging_off + p.size <= 256);
            // the request the piece comes from keeps its file to destination offset
            const read_req & r = p.file == 1 ? reqs[1] : (p.file_off >= 4096 ? reqs[2] : reqs[0]);
            CHECK(p.file_off >= r.file_off && p.file_off + p.size <= r.file_off + r.size);
            CHECK(p.dst_off - r.dst_off == p.file_off - r.file_off);
        }
    }

    // a piece larger than the staging buffer is cut to it
    const auto c3 = plan_chunks({ { 0, 0, 0, 20 } }, 8, 100, 1);
    CHECK(c3.size() == 3 && total(c3) == 20);

    CHECK(plan_chunks({ { 0, 0, 0, 20 } }, 0, 4, 1).empty());
    CHECK(plan_chunks({ { 0, 0, 0, 20 } }, 8, 0, 1).empty());
    CHECK(plan_chunks({}, 8, 4, 1).empty());
}

static void test_direct_span() {
    const auto s = direct_span_for(5000, 100, 4096);
    CHECK(s.begin == 4096 && s.skip == 904 && s.length == 4096);
    const auto t = direct_span_for(4096, 4096, 4096);
    CHECK(t.begin == 4096 && t.skip == 0 && t.length == 4096);
    const auto u = direct_span_for(4000, 200, 4096); // crosses a block boundary
    CHECK(u.begin == 0 && u.skip == 4000 && u.length == 8192);
    const auto v = direct_span_for(123, 45, 1); // no alignment
    CHECK(v.begin == 123 && v.skip == 0 && v.length == 45);
}

static void test_modes() {
    CHECK(parse_mode("auto") == mode::automatic);
    CHECK(parse_mode("AUTO") == mode::automatic);
    CHECK(parse_mode("on") == mode::on && parse_mode("1") == mode::on && parse_mode("true") == mode::on);
    CHECK(parse_mode("off") == mode::off && parse_mode("0") == mode::off && parse_mode("false") == mode::off);
    CHECK(parse_mode("") == mode::invalid && parse_mode("yes please") == mode::invalid);

    const uint64_t GiB = 1ull << 30;
    auto direct = [](mode m, bool streaming, uint64_t file, uint64_t mem, uint64_t avail, uint64_t cached) {
        return choose_direct(m, streaming, file, mem, avail, cached).direct;
    };
    auto why = [](mode m, bool streaming, uint64_t file, uint64_t mem, uint64_t avail, uint64_t cached) {
        return choose_direct(m, streaming, file, mem, avail, cached).why;
    };
    // forced: the memory does not matter
    CHECK(direct(mode::on, false, 1, 100 * GiB, 100 * GiB, 0));
    CHECK(why(mode::on, true, 1, 100 * GiB, 100 * GiB, 0) == direct_reason::forced_on);
    CHECK(!direct(mode::off, true, 100 * GiB, 1, 1, 0));
    CHECK(why(mode::off, true, 100 * GiB, 1, 1, 0) == direct_reason::forced_off);
    // auto, not streaming: a file that fits in half the memory goes through the page cache
    CHECK(!direct(mode::automatic, false, 40 * GiB, 120 * GiB, 0, 0));
    CHECK(why(mode::automatic, false, 40 * GiB, 120 * GiB, 0, 0) == direct_reason::fits);
    CHECK(direct(mode::automatic, false, 40 * GiB, 16 * GiB, 0, 0));
    CHECK(why(mode::automatic, false, 40 * GiB, 16 * GiB, 0, 0) == direct_reason::too_big);
    CHECK(!direct(mode::automatic, false, 40 * GiB, 0, 0, 0)); // memory unknown
    // auto, streaming: the page cache when the free memory holds the file and the margin
    CHECK(!direct(mode::automatic, true, 44 * GiB, 120 * GiB, 90 * GiB, 0));
    CHECK(why(mode::automatic, true, 44 * GiB, 120 * GiB, 90 * GiB, 0) == direct_reason::spare_ram);
    CHECK(!direct(mode::automatic, true, 44 * GiB, 120 * GiB, 48 * GiB, 0));            // exactly file + margin
    CHECK(direct(mode::automatic, true, 44 * GiB, 120 * GiB, 48 * GiB - 1, 0));         // one byte short
    CHECK(direct(mode::automatic, true, 44 * GiB, 120 * GiB, 12 * GiB, 0));             // tight
    CHECK(why(mode::automatic, true, 44 * GiB, 120 * GiB, 12 * GiB, 0) == direct_reason::tight);
    // the files already read through the page cache count against the free memory
    CHECK(!direct(mode::automatic, true, 20 * GiB, 120 * GiB, 50 * GiB, 20 * GiB));
    CHECK(direct(mode::automatic, true, 20 * GiB, 120 * GiB, 40 * GiB, 20 * GiB));
    // free memory not known (not Linux): direct, as before
    CHECK(direct(mode::automatic, true, 1 * GiB, 120 * GiB, 0, 0));
    CHECK(why(mode::automatic, true, 1 * GiB, 120 * GiB, 0, 0) == direct_reason::memory_unknown);
    for (direct_reason r : { direct_reason::forced_on, direct_reason::forced_off, direct_reason::fits, direct_reason::too_big,
                             direct_reason::spare_ram, direct_reason::tight, direct_reason::memory_unknown }) {
        CHECK(direct_reason_text(r)[0] != 0);
    }
}

static void test_mem_available() {
    const std::string meminfo =
        "MemTotal:       130000000 kB\n"
        "MemFree:         2000000 kB\n"
        "MemAvailable:   94371840 kB\n"
        "Buffers:           12345 kB\n";
    CHECK(parse_mem_available(meminfo) == 94371840ull * 1024);
    CHECK(parse_mem_available("MemTotal: 1 kB\n") == 0);
    CHECK(parse_mem_available("MemAvailable: kB\n") == 0);
    CHECK(parse_mem_available("XMemAvailable: 5 kB\n") == 0);
    CHECK(parse_mem_available("") == 0);

    const uint64_t GiB = 1ull << 30;
    CHECK(parse_cgroup_bytes("max\n") == 0);
    CHECK(parse_cgroup_bytes("34359738368\n") == 32 * GiB);
    CHECK(parse_cgroup_bytes("") == 0);
    CHECK(usable_memory(90 * GiB, 0, 0) == 90 * GiB);                 // no cgroup limit
    CHECK(usable_memory(90 * GiB, 32 * GiB, 20 * GiB) == 12 * GiB);   // the limit is smaller
    CHECK(usable_memory(10 * GiB, 64 * GiB, 20 * GiB) == 10 * GiB);   // MemAvailable is smaller
    CHECK(usable_memory(90 * GiB, 32 * GiB, 40 * GiB) == 1);          // over the limit: no room, but known
    CHECK(usable_memory(0, 32 * GiB, 20 * GiB) == 12 * GiB);          // no MemAvailable
    CHECK(usable_memory(0, 0, 0) == 0);                               // not known
}

static void test_preload() {
    CHECK(preload_slots_per_layer(1000, 40) == 25);
    CHECK(preload_slots_per_layer(1010, 40) == 25); // the rest stays free
    CHECK(preload_slots_per_layer(8, 40) == 0);
    CHECK(preload_slots_per_layer(0, 40) == 0);
    CHECK(preload_slots_per_layer(1000, 0) == 0);

    // the most used experts, returned in index order
    const std::vector<uint32_t> counts = { 0, 5, 1, 9, 0, 5, 2 };
    CHECK((preload_pick(counts, 3) == std::vector<int32_t>{ 1, 3, 5 }));
    // ties go to the lower index
    CHECK((preload_pick(counts, 2) == std::vector<int32_t>{ 1, 3 }));
    // a budget above the used experts takes every used one and no unused one
    CHECK((preload_pick(counts, 10) == std::vector<int32_t>{ 1, 2, 3, 5, 6 }));
    CHECK(preload_pick(counts, 0).empty());
    CHECK(preload_pick({ 0, 0, 0 }, 2).empty());
}

int main() {
    test_preload();
    test_coalesce();
    test_plan_chunks();
    test_direct_span();
    test_modes();
    test_mem_available();
    if (failures == 0) {
        std::printf("moe_stream_io_test: ok\n");
    }
    return failures == 0 ? 0 : 1;
}
