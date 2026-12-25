// SPDX-License-Identifier: MIT

#include "draft_vocab_policy.h"

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>

using namespace draft_vocab_policy;

static int failures = 0;

#define EXPECT(cond, msg)                                       \
    do {                                                        \
        if (!(cond)) {                                          \
            std::fprintf(stderr, "FAIL %s:%d: %s\n", __FILE__,  \
                         __LINE__, msg);                        \
            failures++;                                         \
        }                                                       \
    } while (0)

static void test_parse() {
    option o;
    EXPECT(parse("auto", o) && o.m == mode::automatic, "auto");
    EXPECT(parse("AUTO", o) && o.m == mode::automatic, "case");
    EXPECT(parse("off", o) && o.m == mode::off, "off");
    EXPECT(parse("false", o) && o.m == mode::off, "false is off");
    EXPECT(parse("0", o) && o.m == mode::off, "0 is off");
    EXPECT(parse("32768", o) && o.m == mode::size && o.size == 32768, "a size");
    EXPECT(parse("1", o) && o.m == mode::off, "one id is no shortlist");
    EXPECT(parse("/models/ids.json", o) && o.m == mode::file && o.path == "/models/ids.json", "a path keeps its case");
    EXPECT(!parse("", o), "empty");
    EXPECT(!parse("-5", o), "negative");
    EXPECT(!parse("99999999999", o), "too long a number");
}

static void test_sizes() {
    EXPECT(auto_size(32000) == 0, "a small vocabulary gains nothing");
    EXPECT(auto_size(151936) == 18432, "an eighth of 151936, rounded down to 1024");
    EXPECT(auto_size(248320) == 30720, "an eighth of 248320");
    EXPECT(auto_size(100000) == 16384, "never below 16384");
}

static void test_shortlist() {
    std::vector<bool> keep(100, false);
    keep[90] = keep[95] = true;
    const auto ids = shortlist(100, 10, keep);
    EXPECT(ids.size() == 10, "exactly size ids");
    EXPECT(ids[0] == 0 && ids[7] == 7 && ids[8] == 90 && ids[9] == 95, "kept ids plus the lowest ones, sorted");
    const auto all = shortlist(10, 50, std::vector<bool>(10, false));
    EXPECT(all.size() == 10, "never more than the vocabulary");
    const auto k = shortlist(10, 1, std::vector<bool>(10, true));
    EXPECT(k.size() == 10, "kept ids are never dropped");
}

static void feed(controller & c, int steps, int tokens, double us) {
    for (int i = 0; i < steps; ++i) {
        c.observe(tokens, us);
    }
}

// Runs the controller where the shortlist head gives `tr` tokens per step and
// the full head `fr`, each step taking 10 ms; returns the share of steps on the shortlist.
static double run(double tr, double fr, int steps) {
    controller c;
    c.pair = 0;
    int on = 0;
    for (int i = 0; i < steps; ++i) {
        const bool t = c.head();
        on += t ? 1 : 0;
        c.observe(1, 10000.0 / (t ? tr : fr));
    }
    return (double) on / steps;
}

static void test_controller() {
    controller c;
    c.pair = 0;
    EXPECT(c.head(), "starts on the shortlist");
    feed(c, 47, 1, 1000);
    EXPECT(c.head(), "no decision inside a window");
    feed(c, 1, 1, 1000);
    EXPECT(!c.head(), "after the first window the full head is measured once");

    EXPECT(run(1.1, 1.0, 4000) > 0.9, "a faster shortlist stays");
    EXPECT(run(1.0, 1.0, 4000) > 0.9, "a tie keeps the shortlist");
    EXPECT(run(0.8, 1.0, 4000) < 0.25, "a shortlist that loses falls back to the full head");

    // the text changes: the shortlist loses first, wins again later
    controller d;
    d.pair = 0;
    int on_late = 0;
    for (int i = 0; i < 8000; ++i) {
        const double tr = i < 3000 ? 0.7 : 1.2; // tokens per step with the shortlist
        const bool t = d.head();
        if (i >= 6000) {
            on_late += t ? 1 : 0;
        }
        d.observe(1, 10000.0 / (t ? tr : 1.0));
    }
    EXPECT(on_late > 1800, "the shortlist is chosen again when it wins again");
}

// Replies of 18 to 36 steps whose tokens per step differ by up to 7 times (prose to lists), as with the wide MTP
// drafts of patch 0311; a step with the shortlist takes `gain` times less time. Returns the share of steps on the
// shortlist.
static double run_replies(controller & c, double gain, int steps, uint32_t seed) {
    static const int kinds[6] = { 2, 3, 6, 9, 12, 15 };
    uint32_t x = seed;
    const auto next = [&x](uint32_t n) { x = x * 1103515245u + 12345u; return (x >> 16) % n; };
    int left = 0, base = 0, on = 0;
    for (int i = 0; i < steps; ++i) {
        if (left == 0) {
            left = 18 + (int) next(19);
            base = kinds[next(6)];
        }
        left--;
        const bool t = c.head();
        on += t ? 1 : 0;
        const int n = std::max(1, base + (int) next(5) - 2);
        c.observe(n, (30000.0 + 5000.0 * n) / (t ? gain : 1.0));
    }
    return (double) on / steps;
}

static void test_paired() {
    controller c;
    c.pair = 4;
    for (int i = 0; i < c.first_period - 1; ++i) {
        c.observe(10, 80000.0);
    }
    EXPECT(c.head() && !c.probing, "paired: the shortlist and no probe before `first_period` steps");
    c.observe(10, 80000.0);
    EXPECT(c.probing && c.head(), "paired: the probe starts with the shortlist");
    for (int i = 0; i < c.pair; ++i) {
        c.observe(10, 80000.0);
    }
    EXPECT(!c.head(), "paired: the second segment uses the full head");

    double lo_win = 1.0, hi_lose = 0.0;
    for (uint32_t seed = 1; seed <= 5; ++seed) {
        controller w, l;
        w.pair = l.pair = 4;
        lo_win  = std::min(lo_win, run_replies(w, 1.25, 20000, seed));
        hi_lose = std::max(hi_lose, run_replies(l, 0.75, 20000, seed));
    }
    EXPECT(lo_win > 0.9, "paired: a shortlist 25% faster on every reply is kept, whatever the text of the windows");
    EXPECT(hi_lose < 0.2, "paired: a shortlist 25% slower falls back to the full head");

    // a probe that keeps the head doubles the wait, up to period * max_backoff
    {
        controller k;
        k.pair = 4;
        int starts = 0, last = -1, gaps[4] = { 0, 0, 0, 0 };
        for (int i = 0; i < 9000 && starts < 5; ++i) {
            const bool was = k.probing;
            k.observe(10, k.head() ? 50000.0 : 80000.0);
            if (k.probing && !was) {
                if (last >= 0 && starts <= 4) {
                    gaps[starts - 1] = i - last;
                }
                last = i;
                ++starts;
            }
        }
        const int run = k.segments * k.pair;
        EXPECT(gaps[0] == run + 2 * k.period && gaps[1] == run + 4 * k.period && gaps[2] == run + 4 * k.period,
               "paired: the wait grows 1024, 2048, 2048 steps after probes that keep the shortlist");
    }
    // when the text changes and the shortlist starts to lose, the head follows within the longest wait
    {
        controller k;
        k.pair = 4;
        uint32_t s = 3;
        run_replies(k, 1.25, 8000, s);
        EXPECT(k.head(), "paired: the shortlist after a long run where it wins");
        int i = 0;
        for (; i < 4 * k.period * k.max_backoff && k.head(); ++i) {
            k.observe(6, k.head() ? 90000.0 : 60000.0);
        }
        EXPECT(!k.head() && i <= k.period * k.max_backoff + k.segments * k.pair,
               "paired: a shortlist that starts to lose is dropped within one longest wait and one probe");
    }

    controller tie;
    tie.pair = 4;
    EXPECT(run_replies(tie, 1.0, 20000, 7) > 0.85, "paired: a tie keeps the shortlist on most steps");

#ifndef _WIN32
    unsetenv("LLAMA_LOCALAI_SPEC_VOCAB_PAIRED");
    unsetenv("LLAMA_LOCALAI_MTP_WIDE");
    EXPECT(controller::paired_from_env() == 0, "no variable: windows");
    setenv("LLAMA_LOCALAI_MTP_WIDE", "1", 1);
    EXPECT(controller::paired_from_env() == 4, "the wide MTP drafts: paired probes");
    setenv("LLAMA_LOCALAI_SPEC_VOCAB_PAIRED", "0", 1);
    EXPECT(controller::paired_from_env() == 0, "the variable turns paired probes off");
    setenv("LLAMA_LOCALAI_MTP_WIDE", "0", 1);
    setenv("LLAMA_LOCALAI_SPEC_VOCAB_PAIRED", "1", 1);
    EXPECT(controller::paired_from_env() == 4, "the variable turns paired probes on");
    unsetenv("LLAMA_LOCALAI_SPEC_VOCAB_PAIRED");
    unsetenv("LLAMA_LOCALAI_MTP_WIDE");
#endif
}

int main() {
    test_parse();
    test_sizes();
    test_shortlist();
    test_controller();
    test_paired();
    if (failures) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::puts("ok");
    return 0;
}
