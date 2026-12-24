// SPDX-License-Identifier: MIT
#include "engram_fit.h"
#include <cassert>
using namespace engram_fit;
int main() {
    estimate e{100, 80, {{40, 50, 10, false}}};
    assert(check(e, 110, 10) == outcome::fits);
    assert(check(e, 109, 10) == outcome::over);
    assert(check(e, 30, 10, 80) == outcome::fits);
    assert(check(e, 29, 10, 80) == outcome::over);
    assert(check(e, -1, 0) == outcome::unknown);
    assert(check(e, 200, 0, 81) == outcome::unknown);
    assert(check_mapping(e, 30, 10, 80, 80) == outcome::fits); // marked table
    assert(check_mapping(e, 30, 10, 80, 0) == outcome::unknown); // unmarked lookalike
    assert(check_mapping(e, 30, 10, 80, 79) == outcome::unknown);
    assert(can_intervene(true, true, false));
    assert(!can_intervene(true, false, false)); // unsupported mmap
    assert(!can_intervene(false, true, false)); // explicit loading policy
    assert(!can_intervene(true, true, true));   // matching placement override
    e.devices.front().shared = true;
    assert(check(e, 70, 10, 80) == outcome::fits);
    assert(check(e, 69, 10, 80) == outcome::over);
    e.devices.front().available--;
    assert(check(e, 1000, 10, 80) == outcome::over);
    e.devices.front().available = 0;
    assert(check(e, 1000, 10, 80) == outcome::unknown);
    assert(decide(outcome::fits, outcome::fits) == policy::normal);
    assert(decide(outcome::over, outcome::fits) == policy::file_backed);
    assert(decide(outcome::over, outcome::over) == policy::defer);
    assert(decide(outcome::unknown, outcome::fits) == policy::defer);

    // A 16 GiB container: the table (11.5 GiB), the other host allocations (2.4 GiB) and a draft
    // model (1 GiB), the weights on an integrated GPU that has memory of its own (not shared).
    constexpr uint64_t G = 1ull << 30, table = 11 * G + G / 2;
    const int64_t ram = 16 * G;
    auto load = [&](uint64_t draft, uint64_t mapped) {
        estimate x{table + 2 * G + G * 2 / 5 + draft, table + draft, {{26 * G, 60 * G, 0, false}}};
        return check(x, ram, 2 * G, mapped);
    };
    assert(load(0, 0) == outcome::fits);           // without the draft counted it looks fine
    assert(load(G, 0) == outcome::over);           // with it, the table pushes the container over the limit
    assert(decide(load(G, 0), load(G, table)) == policy::file_backed);
    assert(decide(load(0, 0), load(0, table)) == policy::normal);

    // The resident table cannot be reclaimed: the RAM prompt cache and the checkpoints need room too.
    assert(resident_headroom(2048, 32, 1) == 2 * G + 2 * G + 4 * G);
    assert(resident_headroom(8192, 32, 1) == 14 * G); // the defaults of llama-server
    assert(resident_headroom(0, 0, 1) == resident_floor);
    assert(resident_headroom(2048, 32, 4) == 2 * G + 2 * G + 16 * G);
    assert(resident_headroom(-1, 32, 1) == std::numeric_limits<uint64_t>::max());
}
