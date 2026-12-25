#!/bin/bash
# SPDX-License-Identifier: MIT
# Test the rule that decides when the huge-page hint of a state save is given (patches/0145):
# the reading of /proc/buddyinfo and the values of LLAMA_LOCALAI_CKPT_HUGEPAGES.
# Run after prepare.sh in the llama.cpp backend. Only a C++17 compiler is required.
set -euo pipefail

build=$(mktemp -d)
trap 'rm -r -- "$build"' EXIT
cat >"$build/check.cpp" <<'CPP'
#include "localai-hugepages.h"
#include <cassert>
#include <cstdio>
#include <vector>

using namespace localai_hugepages;

int main() {
    // 4 KiB pages: column 9 is a block of 2 MiB, column 10 a block of 4 MiB
    const char * text =
        "Node 0, zone      DMA      0      0      0      0      0      0      0      0      1      1      2 \n"
        "Node 0, zone    DMA32      5      4      3      2      1      1      1      1      1      3    100 \n"
        "Node 0, zone   Normal   1000    900    800    700    600    500    400    300    200      7      9 \n";
    const int64_t page = 4096;
    const int64_t huge = 2ll << 20;
    const int64_t mib  = 1ll << 20;
    const int64_t gib  = 1ll << 30;
    const buddy_free f = buddy_free_bytes(text, page, huge);
    assert(f.huge == (1 * 2 + 2 * 4 + 3 * 2 + 100 * 4 + 7 * 2 + 9 * 4) * mib);
    // all orders: 4 KiB << i for column i
    int64_t total = 0;
    const int64_t counts[3][11] = { { 0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 2 }, { 5, 4, 3, 2, 1, 1, 1, 1, 1, 3, 100 },
                                    { 1000, 900, 800, 700, 600, 500, 400, 300, 200, 7, 9 } };
    for (const auto & zone : counts) {
        for (int i = 0; i < 11; i++) {
            total += zone[i] * (page << i);
        }
    }
    assert(f.total == total);
    // only the largest blocks count for a larger huge page, and none when no block is large enough
    assert(buddy_free_bytes(text, page, 4 * mib).huge == (2 * 4 + 100 * 4 + 9 * 4) * mib);
    assert(buddy_free_bytes(text, 65536, 512 * mib).huge == 0);
    // text that is not a zone line, a short line and a last line without a line break
    assert(buddy_free_bytes("", page, huge).total == 0);
    assert(buddy_free_bytes("no such line\nNode 0, zone Normal 1 2\n", page, huge).huge == 0);
    assert(buddy_free_bytes("no such line\nNode 0, zone Normal 1 2\n", page, huge).total == 5 * page);
    assert(buddy_free_bytes("Node 0, zone Normal 1 2 3 4 5 6 7 8 9 10", page, huge).huge == 10 * huge);
    // a short line does not take the counts of the next line
    assert(buddy_free_bytes("Node 0, zone DMA 1 2 3\nNode 0, zone Normal 0 0 0 0 0 0 0 0 0 4\n", page, huge).huge == 4 * huge);

    // the share of the free memory that stays in huge blocks: 25%, or the kernel's background target plus 5 points
    assert(huge_share_percent(-1) == 25 && huge_share_percent(0) == 25 && huge_share_percent(20) == 25);
    assert(huge_share_percent(40) == 45 && huge_share_percent(100) == 100);
    // the rule: after the buffer, 1 GiB and that share of the free memory are left in huge blocks
    auto mem = [](int64_t total_bytes, int64_t huge_bytes) { buddy_free m; m.total = total_bytes; m.huge = huge_bytes; return m; };
    assert(allowed(mem(8 * gib, 8 * gib), 64 * mib, 25));
    assert(allowed(mem(8 * gib, 2 * gib + 64 * mib), 64 * mib, 25));   // exactly a quarter left
    assert(!allowed(mem(8 * gib, 2 * gib), 64 * mib, 25));             // under a quarter after the buffer
    assert(!allowed(mem(2 * gib, 1 * gib), 64 * mib, 25));             // under the 1 GiB reserve after the buffer
    assert(allowed(mem(2 * gib, 1 * gib + 64 * mib), 64 * mib, 25));
    assert(!allowed(mem(9573 * mib, 2214 * mib), 63 * mib, 25));       // the host of the measurement in PATCHES.md
    assert(!allowed(mem(0, 0), 64 * mib, 25));                         // /proc/buddyinfo not readable
    assert(!allowed(mem(8 * gib, 3 * gib), 64 * mib, 45));

    assert(mode_of(nullptr) == MODE_AUTO && mode_of("") == MODE_AUTO && mode_of("auto") == MODE_AUTO);
    assert(mode_of("0") == MODE_OFF && mode_of("off") == MODE_OFF);
    assert(mode_of("1") == MODE_ALWAYS && mode_of("on") == MODE_ALWAYS);

    // a hint never fails the caller: no buffer, a small buffer and a real one
    std::vector<unsigned char> buf(64 * mib);
    assert(hint(nullptr, buf.size()) == -1);
    assert(hint(buf.data(), 1 * mib) == -1);
    const int r = hint(buf.data(), buf.size());
    assert(r == -1 || r == 0 || r == 1);
    buf[buf.size() / 2] = 1;
    std::puts("ckpt-hugepages-policy: ok");
    return 0;
}
CPP
${CXX:-c++} -std=c++17 -Wall -Wextra -Werror -Illama.cpp/src "$build/check.cpp" -o "$build/check"
"$build/check"
LLAMA_LOCALAI_CKPT_HUGEPAGES=1 "$build/check"
LLAMA_LOCALAI_CKPT_HUGEPAGES=0 "$build/check"
