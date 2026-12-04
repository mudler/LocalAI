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
}
