// SPDX-License-Identifier: MIT

#include "draft_vocab_policy.h"

#include <cstdio>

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

int main() {
    test_parse();
    test_sizes();
    test_shortlist();
    test_controller();
    if (failures) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::puts("ok");
    return 0;
}
