#include "mtp_lookup.h"

#include <cstdio>
#include <cstdlib>

using namespace mtp_lookup;

static void check(bool passed, const char * reason) {
    if (!passed) {
        std::fprintf(stderr, "mtp_lookup_test: %s\n", reason);
        std::exit(1);
    }
}

int main() {
    check(enabled(nullptr) && !enabled("0") && enabled("1"), "default and kill switch");

    tokens block;
    for (int i = 1; i <= 70; ++i) {
        block.push_back(i);
    }
    const int prompt = (int) block.size();
    tokens history = block;
    const tokens prefix(block.begin(), block.begin() + 63);
    history.insert(history.end(), prefix.begin(), prefix.end());
    tokens out;
    check(!match({}, 0, 64, 3, out), "empty prompt");
    check(!match(history, prompt + 1, 64, 3, out), "need 64 generated tokens");
    check(!match(history, prompt, 65, 3, out), "sampled token");
    check(!match(history, prompt, 64, 0, out), "zero budget");
    check(match(history, prompt, 64, 3, out) && out == tokens({65, 66, 67}), "matching prompt");
    check(!match(history, prompt, 64, 7, out), "continuation ends at prompt boundary");

    tokens repeated = block;
    repeated.insert(repeated.end(), history.begin(), history.end());
    check(match(repeated, 2 * prompt, 64, 6, out), "agreeing continuations");
    repeated[64] = 100;
    check(!match(repeated, 2 * prompt, 64, 6, out), "conflicting earlier continuation");
    check(match(repeated, prompt, 64, 6, out) && out.front() == 100, "ignore generated duplicates");
    repeated.assign(9000, 0);
    repeated.insert(repeated.end(), history.begin(), history.end());
    check(!match(repeated, 9000, 64, 3, out), "self repetition supplies no candidate");

    tokens old = block;
    old.resize(9000, 0);
    old.insert(old.end(), prefix.begin(), prefix.end());
    check(!match(old, 9000, 64, 3, out), "bounded search");

    policy p;
    int64_t now = 0;
    int task = 1;
    auto run = [&](int expected, int kept, int duration, int cap = 6, bool clean = true) {
        const auto * proposed = p.begin(task, now, history, prompt, 64, cap);
        check((proposed ? (int) proposed->size() : 0) == expected, "wrong proposal length or pause");
        const int offered = proposed ? (int) proposed->size() : 2;
        p.verify(offered, kept);
        p.verify(offered, 0); // a replay cannot replace the original acceptance
        now += duration;
        p.finish(now, clean);
    };
    run(0, 1, 100);
    run(0, 1, 100);
    run(3, 3, 100);
    run(6, 2, 100);
    run(3, 3, 100);
    run(1, 0, 100, 1);
    for (int i = 0; i < 8; ++i) {
        run(0, 1, 100);
    }
    run(3, 3, 1000);
    run(6, 6, 1000);
    run(6, 6, 1000);
    for (int i = 0; i < 16; ++i) {
        run(0, 1, 100);
    }
    run(3, 3, 100);
    run(6, 0, 200, 6, false); // mixed batch does not alter the estimate
    run(6, 6, 100);
    ++task;
    run(0, 1, 100);
    run(0, 1, 100);
    run(3, 3, 100);
    for (int i = 1; i < 16; ++i) {
        run(6, 6, 100);
    }
    run(0, 1, 100); // refresh the MTP reference
    run(6, 6, 100);
    std::puts("mtp_lookup_test: ok");
}
