// SPDX-License-Identifier: MIT

#include "ngram_gate.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>

using namespace ngram_gate;

static int failures = 0;

#define EXPECT(cond, msg)                                       \
    do {                                                        \
        if (!(cond)) {                                          \
            std::fprintf(stderr, "FAIL %s:%d: %s\n", __FILE__,  \
                         __LINE__, msg);                        \
            failures++;                                         \
        }                                                       \
    } while (0)

// steps of one stream: plain steps take 100 us, a step with `extra` draft tokens takes 100 * (1 + cost_per_tok * extra)
static void feed(gate & g, double cost_per_tok, int extra, int times) {
    for (int i = 0; i < times; ++i) {
        g.observe_step(1, extra, (int64_t) (100.0 * (1.0 + cost_per_tok * extra)));
    }
}

static void test_classes() {
    EXPECT(batch_class(1) == 1 && batch_class(2) == 2 && batch_class(4) == 3, "small classes");
    EXPECT(batch_class(32) == 6 && batch_class(33) == 7 && batch_class(64) == 7 && batch_class(65) == 8, "the 32 and 64 edges");
    EXPECT(extra_class(8, 0) == 0 && extra_class(8, 1) == batch_class(9), "extra is by the batch it makes");
    EXPECT(stream_bucket(0) == 0 && stream_bucket(5) == 5 && stream_bucket(99) == 16, "buckets");
}

static void test_rho() {
    gate g;
    EXPECT(std::fabs(g.rho(1, 16) - 0.16) < 1e-9, "the prior before any measure");
    feed(g, 0.0, 0, 10);
    feed(g, 0.01, 16, 10); // a 16-token verify costs 16% more
    EXPECT(std::fabs(g.rho(1, 16) - 0.16) < 0.02, "measured rho of a cheap verify");
    feed(g, 0.1, 40, 10); // a 40-token verify costs 5x
    EXPECT(std::fabs(g.rho(1, 40) - 4.0) < 0.05, "measured rho of a verify that falls off the small path");
    EXPECT(g.rho(1, 0) == 0.0, "no draft, no cost");
    EXPECT(std::fabs(g.rho(2, 16) - 0.16) < 1e-9, "another stream count has its own table");
}

static void test_ramp() {
    gate g;
    feed(g, 0.0, 0, 10);
    EXPECT(g.cap(0, 1, 48) == 8, "a slot starts with a short draft");
    g.begin_step(1, 8, 1);
    g.observe(0, 1, 8, 8);
    EXPECT(g.cap(0, 1, 48) == 32, "a draft accepted whole allows one four times longer");
    g.begin_step(1, 32, 1);
    g.observe(0, 1, 32, 20);
    EXPECT(g.cap(0, 1, 48) == 48, "bounded by the longest draft the drafter makes");
    feed(g, 0.1, 48, 10); // a 48-token verify costs 5.8x
    g.begin_step(1, 48, 1);
    g.observe(0, 1, 48, 2); // little accepted at a cost: shrinks
    EXPECT(g.cap(0, 1, 48) < 48, "a draft that did not pay shortens the next ones");
    g.cap(0, 2, 48);
    EXPECT(g.cap(0, 3, 48) == 8, "a new request starts short again");
}

static void test_cheap_verify_keeps_drafting() {
    gate g;
    feed(g, 0.0, 0, 10);
    feed(g, 0.01, 16, 10);
    g.begin_step(1, 16, 1);
    for (int i = 0; i < 20; ++i) {
        EXPECT(g.cap(0, 1, 16) > 0, "a cheap verify keeps the slot on");
        g.observe(0, 1, 16, 1); // one token accepted of 16 is already a gain at rho 0.16
    }
    EXPECT(!g.is_off(0), "never off");
}

static void test_costly_verify_falls_back_and_recovers() {
    gate g;
    feed(g, 0.0, 0, 10);
    feed(g, 0.1, 40, 1); // one timed step is enough: rho about 4
    g.begin_step(1, 40, 1);
    g.cap(0, 1, 48);
    g.observe(0, 1, 40, 0);
    EXPECT(g.is_off(0), "one rejected costly draft turns the slot off");
    int zero = 0;
    while (g.cap(0, 1, 48) == 0 && zero < 100) {
        zero++;
    }
    EXPECT(zero == 8, "waits wait_min steps");
}

static void test_probe_cycle() {
    gate g;
    feed(g, 0.0, 0, 10);
    feed(g, 0.1, 40, 10);
    feed(g, 0.01, 4, 10);
    g.begin_step(1, 40, 1);
    g.cap(0, 1, 48);
    g.observe(0, 1, 40, 0); // off
    int waited = 0;
    int32_t c = 0;
    while ((c = g.cap(0, 1, 48)) == 0) {
        waited++;
    }
    EXPECT(waited == 8 && c == 4, "the first probe comes after 8 steps with 4 tokens");
    g.begin_step(1, 4, 1);
    g.observe(0, 1, 4, 0); // the probe fails
    EXPECT(g.is_off(0), "a failed probe keeps the slot off");
    waited = 0;
    while ((c = g.cap(0, 1, 48)) == 0) {
        waited++;
    }
    EXPECT(waited == 16 && c == 4, "the wait doubles");
    g.begin_step(1, 4, 1);
    g.observe(0, 1, 4, 4); // the text repeats: the probe is accepted whole
    EXPECT(!g.is_off(0), "an accepted probe brings the slot back at once");
    EXPECT(g.cap(0, 1, 48) == 8, "back with a short draft");
    EXPECT(g.recovered == 1 && g.fell_back == 1, "counters");
}

static void test_rollback_costs_a_step() {
    gate g;
    feed(g, 0.0, 0, 10);
    feed(g, 0.01, 8, 10);
    EXPECT(g.cap(0, 1, 48) == 8, "cheap verify, no checkpoint seen: drafts");
    // a model that undoes a partly accepted draft with a checkpoint: 1 of 8 accepted costs a step more than it gains
    for (int i = 0; i < 6 && !g.is_off(0); ++i) {
        g.begin_step(1, 8, 1);
        g.observe(0, 1, 8, 1, true);
        g.cap(0, 1, 48);
    }
    EXPECT(g.is_off(0), "low acceptance with rollbacks turns the slot off");
    // whole acceptance never rolls back and keeps paying
    gate h;
    feed(h, 0.0, 0, 10);
    feed(h, 0.01, 8, 10);
    h.begin_step(1, 8, 1);
    h.observe(0, 1, 8, 3, true);
    h.begin_step(1, 8, 1);
    h.observe(0, 1, 8, 8, false);
    EXPECT(!h.is_off(0) && h.cap(0, 1, 48) > 0, "a draft accepted whole still pays after a rollback");
    // a slot whose acceptance is so low that no length pays does not stay on and silent: it waits, then probes
    gate k;
    feed(k, 0.0, 0, 10);
    feed(k, 0.01, 8, 10);
    k.begin_step(1, 8, 1);
    k.observe(0, 1, 8, 1, true);
    for (int i = 0; i < 4; ++i) {
        k.begin_step(1, 8, 1);
        k.observe(0, 1, 8, 0, true);
    }
    int32_t c = k.cap(0, 1, 48);
    int waited = 0;
    while (c == 0 && waited < 100) {
        c = k.cap(0, 1, 48);
        waited++;
    }
    EXPECT(c == 4 && waited < 100, "an off slot probes with 4 tokens after its wait");
}

static void test_wait_is_capped() {
    gate g;
    feed(g, 0.0, 0, 10);
    feed(g, 0.1, 40, 10);
    feed(g, 0.01, 4, 10);
    g.begin_step(1, 40, 1);
    g.cap(0, 1, 48);
    g.observe(0, 1, 40, 0);
    int last = 0;
    for (int round = 0; round < 8; ++round) {
        int waited = 0;
        while (g.cap(0, 1, 48) == 0) {
            waited++;
        }
        last = waited;
        g.begin_step(1, 4, 1);
        g.observe(0, 1, 4, 0);
    }
    EXPECT(last == 64, "the wait stops at wait_max");
}

static void test_good_acceptance_never_off_even_if_costly() {
    gate g;
    feed(g, 0.0, 0, 10);
    feed(g, 0.1, 40, 10); // rho 4
    g.begin_step(1, 40, 1);
    for (int i = 0; i < 10; ++i) {
        g.cap(0, 1, 48);
        g.observe(0, 1, 40, 30); // 30 accepted: a gain of 26 plain steps
    }
    EXPECT(!g.is_off(0), "a draft that pays for itself stays");
}

static void feed8(gate & g, int extra, int64_t us, int times) {
    for (int i = 0; i < times; ++i) {
        g.observe_step(8, extra, us);
    }
}

static std::vector<std::pair<int32_t, int64_t>> eight() {
    std::vector<std::pair<int32_t, int64_t>> v;
    for (int i = 0; i < 8; ++i) {
        v.push_back({ i, 1 });
    }
    return v;
}

static void test_budget_follows_the_cliff() {
    gate g;
    feed8(g, 0, 800, 10);
    feed8(g, 32, 880, 10);    // 40 tokens in the batch: class 33-64 ... costs 1.1x
    feed8(g, 64, 20000, 10);  // 72 tokens: class 65-128, 25x
    g.begin_plan(eight());
    // 8 slots with 8 tokens each: 64 extra, 72 in the batch, 25x: not worth it; 4 tokens each is 40 in the batch, cheap
    EXPECT(g.cap(0, 1, 48) == 4, "the draft shrinks to the length whose verify is cheap");
}

static void test_probes_take_turns() {
    gate g;
    feed8(g, 0, 800, 10);
    feed8(g, 32, 80000, 10); // never worth it: every slot goes off after one draft
    for (int i = 0; i < 8; ++i) {
        g.begin_plan(eight());
        g.begin_step(8, 32, 8);
        g.cap(i, 1, 4);
        g.observe(i, 1, 4, 0);
    }
    int total = 0, most = 0;
    for (int step = 0; step < 12; ++step) {
        g.begin_plan(eight());
        int now = 0;
        for (int i = 0; i < 8; ++i) {
            if (g.is_off(i) && g.cap(i, 1, 48) > 0) {
                now++;
            }
        }
        total += now;
        most = std::max(most, now);
    }
    EXPECT(most <= 1 && total >= 1, "no more than one probe per step, and the probes happen");
}

static void test_shared_cost() {
    gate g;
    for (int i = 0; i < 10; ++i) {
        g.observe_step(4, 0, 400);
        g.observe_step(4, 64, 800); // rho 1: the step takes twice as long, with 4 streams held back
    }
    g.begin_step(4, 64, 4);
    g.cap(0, 1, 16);
    g.observe(0, 1, 16, 3); // charge 4 * 1 / 4 = 1: a gain of 2
    EXPECT(!g.is_off(0), "a draft that pays for its share stays");
    for (int i = 0; i < 4; ++i) {
        g.begin_step(4, 64, 4);
        g.cap(0, 1, 16);
        g.observe(0, 1, 16, 0);
    }
    EXPECT(g.is_off(0), "all streams wait for the verify: a draft that gains nothing goes off");
}

static void test_streams_pay_for_the_verify() {
    gate g;
    for (int i = 0; i < 10; ++i) {
        g.observe_step(8, 0, 800);
        g.observe_step(8, 128, 20000); // rho 24, as on a streamed model above 32 tokens
    }
    // 8 slots drafting, each accepts 20: they gain 160 tokens and the 8 streams lose 8 * 24 = 192
    g.begin_step(8, 128, 8);
    g.cap(0, 1, 16);
    g.observe(0, 1, 16, 20);
    g.begin_step(8, 128, 8);
    g.cap(0, 1, 16);
    g.observe(0, 1, 16, 20);
    EXPECT(g.is_off(0), "accepting 20 of 16 slots each does not pay when the verify costs 24 steps for 8 streams");
}

static void test_untimed_class_is_not_cheaper() {
    gate g;
    for (int i = 0; i < 10; ++i) {
        g.observe_step(1, 0, 100);
        g.observe_step(1, 32, 1000); // class 17-32 timed: rho 9
    }
    EXPECT(g.rho(1, 32) > 8.0 && g.rho(1, 60) >= g.rho(1, 32), "a larger class that was never timed costs at least the smaller one");
}

// 12 steps with drafting allowed, 12 without, then a stretch in the winner
static void run_blocks(gate & g, int n_streams, double tok_on_step, double tok_off_step, int steps) {
    std::vector<std::pair<int32_t, int64_t>> gen;
    for (int i = 0; i < n_streams; ++i) {
        gen.push_back({ i, 1 });
    }
    g.begin_plan(gen);
    for (int i = 0; i < steps; ++i) {
        const bool on = g.allow();
        g.observe_iteration(n_streams, (int64_t) ((on ? tok_on_step : tok_off_step) * 100.0), 100);
    }
}

static void run_blocks8(gate & g, double tok_on_step, double tok_off_step, int steps) {
    for (int i = 0; i < steps; ++i) {
        const bool on = g.allow();
        g.observe_iteration(8, (int64_t) ((on ? tok_on_step : tok_off_step) * 100.0), 100);
    }
}

static void test_ab_turns_drafting_off_when_it_loses() {
    gate g;
    EXPECT(g.allow(), "starts with drafting allowed");
    run_blocks(g, 8, 0.7, 1.0, 24);
    EXPECT(!g.allow() && g.tests_lost == 1, "a mode that makes 30% fewer tokens per second is turned off");
    run_blocks(g, 8, 0.7, 1.0, 120);
    EXPECT(!g.allow(), "stays off for the stretch");
    run_blocks(g, 8, 0.7, 1.0, 40);
    EXPECT(g.tests_lost == 2, "and is tested again after it");
}

static void test_ab_keeps_drafting_when_it_wins_or_ties() {
    gate g;
    run_blocks(g, 2, 2.0, 1.0, 24);
    EXPECT(g.allow(), "a mode that doubles the tokens stays on");
    gate h;
    run_blocks(h, 4, 1.0, 1.0, 24);
    EXPECT(h.allow(), "a tie keeps drafting on");
    gate k;
    run_blocks(k, 4, 0.98, 1.0, 24);
    EXPECT(k.allow(), "within the margin keeps drafting on");
}

static void test_ab_off_blocks_forbid_drafts() {
    gate g;
    run_blocks(g, 2, 1.0, 1.0, 12);
    EXPECT(!g.allow(), "the second block is plain");
    g.begin_plan({ { 0, 1 }, { 1, 1 } });
    EXPECT(g.cap(0, 1, 48) == 0, "no draft in a plain block");
}

static void test_ab_skips_the_plain_block_when_drafting_wins_clearly() {
    gate g;
    for (int i = 0; i < 10; ++i) {
        g.observe_step(4, 0, 1000); // plain steps: 4 tokens in 1000 us
    }
    std::vector<std::pair<int32_t, int64_t>> gen;
    for (int i = 0; i < 4; ++i) {
        gen.push_back({ i, 1 });
    }
    g.begin_plan(gen);
    for (int i = 0; i < 12; ++i) {
        EXPECT(g.allow(), "the first block runs with drafting");
        g.observe_iteration(4, 12, 1000); // 12 tokens in 1000 us: three times the plain rate
    }
    EXPECT(g.allow(), "no plain block follows a clear win");
    const auto v = g.take_verdicts();
    EXPECT(v.size() == 1 && v[0].keep, "the verdict is to keep drafting");
    gate h;
    for (int i = 0; i < 10; ++i) {
        h.observe_step(4, 0, 1000);
    }
    h.begin_plan(gen);
    for (int i = 0; i < 12; ++i) {
        h.observe_iteration(4, 4, 1000); // as fast as plain: not a clear win
    }
    EXPECT(!h.allow(), "an even result is tested against a plain block");
}

static void test_ab_is_per_number_of_streams() {
    gate g;
    g.begin_plan(eight());
    run_blocks8(g, 0.7, 1.0, 24);
    EXPECT(!g.allow(), "off at 8 streams");
    g.begin_plan({ { 0, 1 }, { 1, 1 } });
    EXPECT(g.allow(), "two streams have a test of their own, and start with drafting on");
    g.begin_plan({ { 0, 1 } });
    EXPECT(g.allow(), "one stream is never tested");
    g.begin_plan(eight());
    EXPECT(!g.allow(), "and the verdict for 8 streams is kept");
    const auto v = g.take_verdicts();
    EXPECT(v.size() == 1 && v[0].streams == 8 && !v[0].keep && v[0].rate_off > v[0].rate_on, "the verdict is reported");
}

int main() {
    test_classes();
    test_rho();
    test_ramp();
    test_cheap_verify_keeps_drafting();
    test_costly_verify_falls_back_and_recovers();
    test_probe_cycle();
    test_wait_is_capped();
    test_rollback_costs_a_step();
    test_good_acceptance_never_off_even_if_costly();
    test_budget_follows_the_cliff();
    test_probes_take_turns();
    test_ab_turns_drafting_off_when_it_loses();
    test_ab_keeps_drafting_when_it_wins_or_ties();
    test_ab_off_blocks_forbid_drafts();
    test_ab_skips_the_plain_block_when_drafting_wins_clearly();
    test_ab_is_per_number_of_streams();
    test_shared_cost();
    test_streams_pay_for_the_verify();
    test_untimed_class_is_not_cheaper();
    if (failures) {
        std::fprintf(stderr, "%d failures\n", failures);
        return 1;
    }
    std::puts("ngram_gate_test: ok");
    return 0;
}
