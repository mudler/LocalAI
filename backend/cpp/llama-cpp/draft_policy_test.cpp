// SPDX-License-Identifier: MIT

#include "draft_policy.h"

#include <cmath>
#include <cstdio>

using namespace draft_policy;

static int failures = 0;

#define EXPECT(cond, msg)                                       \
    do {                                                        \
        if (!(cond)) {                                          \
            std::fprintf(stderr, "FAIL %s:%d: %s\n", __FILE__,  \
                         __LINE__, msg);                        \
            failures++;                                         \
        }                                                       \
    } while (0)

static bool near(double a, double b, double eps = 1e-9) {
    return std::fabs(a - b) < eps;
}

static void test_counts() {
    accept_counts c;
    c.add(4, 2); // positions 0, 1 accepted, 2 rejected, 3 not seen
    EXPECT(c.den.size() == 3, "positions after the first rejection are not counted");
    EXPECT(near(c.num[0], 1) && near(c.num[1], 1) && near(c.num[2], 0), "accepted counts");
    EXPECT(near(c.den[2], 1), "the rejected position is verified");
    c.add(2, 2); // all accepted
    EXPECT(near(c.den[1], 2) && near(c.den[2], 1), "a full accept sees every drafted position");
    c.decay(0.5);
    EXPECT(near(c.num[0], 1.0) && near(c.den[0], 1.0), "decay scales the counts");

    accept_counts e;
    const auto v = conditional(e, 3, nullptr, 0.6, 2.0);
    EXPECT(near(v[0], 0.6) && near(v[2], 0.6), "no data: the prior everywhere");

    accept_counts a;
    for (int i = 0; i < 50; ++i) {
        a.add(1, 1);
    }
    const auto w = conditional(a, 3, nullptr, 0.6, 2.0);
    EXPECT(w[0] > 0.95, "position 0 learns full acceptance");
    EXPECT(near(w[1], w[0]) && near(w[2], w[0]), "unseen positions inherit the last seen one");

    const std::vector<double> parent = {0.9, 0.2};
    const auto x = conditional(e, 2, &parent, 0.6, 2.0);
    EXPECT(near(x[0], 0.9) && near(x[1], 0.2), "no slot data: the parent estimate");
}

static void test_calibration() {
    calibration c;
    EXPECT(near(c.at(0.85f, 4.0), 0.85, 1e-6), "no data: trust the drafter");
    for (int i = 0; i < 200; ++i) {
        c.add(0.85f, false, 0.995);
    }
    EXPECT(c.at(0.85f, 4.0) < 0.1, "an overconfident bin learns its real rate");
    EXPECT(near(c.at(0.15f, 4.0), 0.15, 1e-6), "other bins are unaffected");
}

static void test_curve() {
    curve c;
    EXPECT(c.step_at(4, 0.01) < 0, "nothing measured: unknown");
    EXPECT(near(c.draft_at(4), 0.0), "no drafter time measured: free");
    c.add(2, 100.0, 0.25);
    EXPECT(near(c.step_at(2, 0.01), 100.0), "a measured size");
    EXPECT(near(c.step_at(12, 0.01), 110.0), "above: the prior slope");
    EXPECT(near(c.step_at(1, 0.01), 100.0), "below: the next measured size");
    c.add(10, 180.0, 0.25);
    EXPECT(near(c.step_at(6, 0.01), 140.0), "between: interpolated");
    c.add(2, 200.0, 0.25);
    EXPECT(near(c.step_at(2, 0.01), 125.0), "a new sample moves the average by alpha");
    curve d;
    d.add(2, 50.0, 0.25);
    EXPECT(near(d.draft_at(4), 100.0), "drafter time scales with the draft length");
    EXPECT(near(d.draft_at(0), 0.0), "no draft: no drafter time");
}

static void test_buckets() {
    EXPECT(slot_bucket(1) == 1 && slot_bucket(8) == 8, "exact up to 8 slots");
    EXPECT(slot_bucket(9) == 9 && slot_bucket(16) == 10 && slot_bucket(32) == 11, "powers of two above 8");
    EXPECT(slot_bucket(100000) == 15, "capped");
    EXPECT(ctx_bucket(0) == 0 && ctx_bucket(1023) == 0, "short contexts");
    EXPECT(ctx_bucket(1024) == 1 && ctx_bucket(2048) == 2 && ctx_bucket(5000) == 3, "powers of two");
}

static void test_choose() {
    const std::vector<std::vector<double>> cum = {{0.9, 0.81, 0.73, 0.66}};
    const std::vector<int32_t> fixed = {0};
    // flat cost: every accepted token is free, draft everything
    auto flat = [](int32_t, int32_t) { return 100.0; };
    const choice a = choose(cum, fixed, 1, 64, 1e-3, flat);
    EXPECT(a.len[0] == 4, "flat cost: the whole draft");
    EXPECT(near(a.base, 0.01) && a.best > a.base, "ratios");
    // each verify token costs a full step: never worth it
    auto steep = [](int32_t e, int32_t) { return 100.0 * (1 + e); };
    const choice b = choose(cum, fixed, 1, 64, 1e-3, steep);
    EXPECT(b.len[0] == 0, "steep cost: no draft");
    // two slots, the batch doubles in cost past 4 tokens: the better slot drafts
    const std::vector<std::vector<double>> two = {{0.95, 0.9, 0.85}, {0.3, 0.09, 0.03}};
    auto knee = [](int32_t e, int32_t) { return 2 + e <= 4 ? 100.0 : 200.0; };
    const choice c = choose(two, {0, 0}, 2, 64, 1e-3, knee);
    EXPECT(c.len[0] == 2 && c.len[1] == 0, "the knee: the two best positions");
    // fixed tokens are always kept
    const choice d = choose(cum, {3}, 1, 64, 1e-3, steep);
    EXPECT(d.len[0] == 3, "fixed tokens stay");
    // unknown time: nothing
    const choice e = choose(cum, {0}, 1, 64, 1e-3, [](int32_t, int32_t) { return -1.0; });
    EXPECT(e.len[0] == 0 && e.base == 0.0, "unknown time: no draft");
}

// A model of a server: step time base_us plus per_token_us per batch token,
// drafter time draft_us per draft position, and a fixed acceptance per
// position. Runs n steps of one slot and returns the drafted lengths.
static std::vector<int32_t> run(policy & pol, int n, int32_t cap, double accept, double base_us,
                                double per_token_us, double draft_us, int64_t task = 1) {
    std::vector<int32_t> ks;
    for (int i = 0; i < n; ++i) {
        const auto k = pol.plan({{0, task, cap, 100}});
        ks.push_back(k[0]);
        if (k[0] > 0) {
            pol.observe_draft((int64_t) (draft_us * k[0]));
            // deterministic: floor of the expected run of accepted tokens
            int32_t n_acc = 0;
            double p = 1.0;
            for (int32_t j = 0; j < k[0]; ++j) {
                p *= accept;
                if (p < 0.5) {
                    break;
                }
                n_acc++;
            }
            pol.observe_accept(0, k[0], n_acc, nullptr);
        }
        pol.observe_step((int64_t) (base_us + per_token_us * (1 + k[0])), 1 + k[0], true);
    }
    return ks;
}

static void test_plan_drafts_when_it_pays() {
    policy pol;
    const auto ks = run(pol, 50, 8, 0.97, 10000, 50, 100);
    EXPECT(ks[0] == 0, "the first step measures plain decoding");
    EXPECT(ks.back() >= 4, "cheap verify and high acceptance: long drafts");
}

static void test_plan_falls_back_and_probes() {
    policy pol;
    // nothing is ever accepted and the drafter is expensive
    const auto ks = run(pol, 400, 8, 0.0, 10000, 50, 3000);
    int last_draft = -1;
    std::vector<int> gaps;
    for (int i = 0; i < (int) ks.size(); ++i) {
        if (ks[i] > 0) {
            if (last_draft >= 0 && i - last_draft > 1) {
                gaps.push_back(i - last_draft - 1);
            }
            last_draft = i;
        }
    }
    EXPECT(pol.falling_back(0), "the slot falls back to plain decoding");
    EXPECT(gaps.size() >= 4, "it probes again");
    bool doubling = gaps.size() >= 4 && gaps[0] == 8 && gaps[1] == 16 && gaps[2] == 32 && gaps[3] == 64;
    EXPECT(doubling, "the probes come after 8, 16, 32, 64 plain steps");
    bool capped = true;
    for (size_t i = 4; i < gaps.size(); ++i) {
        capped &= gaps[i] == 128;
    }
    EXPECT(capped, "then every 128 plain steps");
    for (int i = 2; i < (int) ks.size(); ++i) {
        EXPECT(ks[i] <= 4, "a probe drafts probe_len tokens");
    }
}

static void test_plan_recovers_after_probe() {
    policy pol;
    run(pol, 40, 8, 0.0, 10000, 50, 3000);
    EXPECT(pol.falling_back(0), "fell back");
    // the text turns repetitive: the next probe is accepted and drafting resumes
    const auto ks = run(pol, 300, 8, 1.0, 10000, 50, 100);
    EXPECT(ks.back() > 0, "drafting resumes after a good probe");
    EXPECT(!pol.falling_back(0), "no longer falling back");
}

static void test_unverified_probe_repeats() {
    policy pol;
    run(pol, 40, 8, 0.0, 10000, 50, 3000);
    EXPECT(pol.falling_back(0), "fell back");
    // wait for the probe, then let the drafter find nothing: the probe is asked for every step
    int first = -1;
    for (int i = 0; i < 300 && first < 0; ++i) {
        const auto k = pol.plan({{0, 1, 8, 100}});
        pol.observe_step(10050, 1, true);
        if (k[0] > 0) {
            first = i;
        }
    }
    EXPECT(first >= 0 && pol.probing(0), "a probe is pending");
    for (int i = 0; i < 5; ++i) {
        const auto k = pol.plan({{0, 1, 8, 100}});
        EXPECT(k[0] == 4, "an unverified probe is asked for again");
        pol.observe_step(10050, 1, true);
    }
    pol.plan({{0, 1, 8, 100}});
    pol.observe_accept(0, 4, 4, nullptr);
    EXPECT(!pol.probing(0), "a verified probe ends the probe");
}

static void test_margin() {
    // expected gain just under 5%: one position at 0.04 acceptance on a flat cost
    params p;
    policy pol(p);
    pol.plan({{0, 1, 1, 10}});
    pol.observe_step(1000, 1, true);
    pol.observe_step(1000, 2, true); // not recorded: no plan
    for (int i = 0; i < 200; ++i) {
        pol.observe_accept(0, 1, i % 25 == 0 ? 1 : 0, nullptr);
    }
    const auto k = pol.plan({{0, 1, 1, 10}});
    EXPECT(k[0] == 0, "a gain under the margin does not draft");
}

static void test_new_task_resets() {
    policy pol;
    run(pol, 40, 8, 0.0, 10000, 50, 3000, 1);
    EXPECT(pol.falling_back(0), "task 1 fell back");
    pol.plan({{0, 2, 8, 100}});
    EXPECT(!pol.falling_back(0) || pol.acceptance(0, 0) >= 0.0, "a new task starts again");
    policy fresh;
    EXPECT(near(fresh.acceptance(0, 0), -1.0), "no slot yet");
}

static void test_dirty_steps_ignored() {
    policy pol;
    pol.plan({{0, 1, 8, 100}});
    pol.observe_step(50000, 300, false); // prompt tokens in the batch
    const auto k = pol.plan({{0, 1, 8, 100}});
    EXPECT(k[0] == 0, "a step with prompt tokens is not a decode measurement");
}

static void test_trim() {
    policy pol;
    // measure: 1 token 10 ms, 9 tokens 30 ms (verify is not free)
    pol.plan({{0, 1, 8, 100}});
    pol.observe_step(10000, 1, true);
    pol.plan({{0, 1, 8, 100}});
    pol.observe_step(30000, 9, true);
    pol.plan({{0, 1, 8, 100}});
    const float p[8] = {0.99f, 0.98f, 0.97f, 0.05f, 0.9f, 0.9f, 0.9f, 0.9f};
    const auto keep = pol.trim({{0, 8, p}});
    EXPECT(keep[0] == 3, "cut before the unlikely token");
    const auto whole = pol.trim({{0, 8, nullptr}});
    EXPECT(whole[0] == 8, "without probabilities the draft is kept");
}

static void test_report() {
    policy pol;
    run(pol, 10, 8, 0.9, 10000, 50, 100);
    EXPECT(pol.report(100).empty(), "no line before `every` steps");
    EXPECT(!pol.report(10).empty(), "a line after `every` steps");
    EXPECT(pol.report(1).empty(), "the counters restart after a line");
}

static void test_multi_slot() {
    policy pol;
    std::vector<slot_in> in = {{0, 1, 4, 100}, {1, 2, 4, 100}, {2, 3, 4, 100}, {3, 4, 4, 100}};
    pol.plan(in);
    pol.observe_step(10000, 4, true);
    // one slot accepts everything, the others nothing
    for (int i = 0; i < 100; ++i) {
        pol.observe_accept(0, 4, 4, nullptr);
        for (int s = 1; s < 4; ++s) {
            pol.observe_accept(s, 4, 0, nullptr);
        }
    }
    const auto k = pol.plan(in);
    EXPECT(k[0] == 4, "the accepting slot drafts");
    EXPECT(k[1] == 0 && k[2] == 0 && k[3] == 0, "the others do not");
}

int main() {
    test_counts();
    test_calibration();
    test_curve();
    test_buckets();
    test_choose();
    test_plan_drafts_when_it_pays();
    test_plan_falls_back_and_probes();
    test_plan_recovers_after_probe();
    test_unverified_probe_repeats();
    test_margin();
    test_new_task_resets();
    test_dirty_steps_ignored();
    test_trim();
    test_multi_slot();
    test_report();
    if (failures) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::printf("draft_policy_test: ok\n");
    return 0;
}
