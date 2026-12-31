// SPDX-License-Identifier: MIT

#include "draft_policy.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>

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


static void test_curve_measured_slope() {
    curve c;
    c.add(1, 100.0, 0.25);
    EXPECT(near(c.step_at(3, 0.15), 130.0), "one size measured: the default slope");
    c.add(2, 135.0, 0.25);
    EXPECT(near(c.step_at(4, 0.15), 205.0), "two sizes measured: their slope");
    curve d;
    d.add(1, 100.0, 0.25);
    d.add(3, 90.0, 0.25);
    EXPECT(near(d.step_at(5, 0.15), 90.0), "a negative measured slope is taken as flat");
}

// A server model for automatic mode: one step decodes n streams. Plain
// decoding with the drafter idle costs idle_us; with the drafter running every
// step costs drafter_us more, plus per_token_us per drafted token and
// draft_us per draft position. Returns tokens per microsecond over the last
// `measure` steps and counts mode switches.
struct sim {
    int32_t n = 1;
    double idle_us = 16000, drafter_us = 800, per_token_us = 6000, draft_us = 300, accept = 0.8;
    int    change_at = -1;   // from this step on the text is different:
    double accept2   = 0.0;  // the acceptance after the change
};

static double run_auto(policy & pol, const sim & m, int steps, int measure, int32_t cap, int64_t * idle_steps = nullptr) {
    double tok = 0, us = 0;
    int64_t idle = 0;
    for (int i = 0; i < steps; ++i) {
        std::vector<slot_in> in;
        for (int32_t s = 0; s < m.n; ++s) {
            in.push_back({s, 1, cap, 500});
        }
        const auto k = pol.plan(in);
        int32_t kmax = 0, extra = 0, acc = 0;
        for (int32_t s = 0; s < m.n; ++s) {
            kmax = std::max(kmax, k[s]);
            extra += k[s];
        }
        if (kmax > 0) {
            pol.observe_draft((int64_t) (m.draft_us * kmax));
        }
        for (int32_t s = 0; s < m.n; ++s) {
            if (k[s] > 0) {
                int32_t a = 0;
                double p = 1.0;
                const double ac = (m.change_at >= 0 && i >= m.change_at) ? m.accept2 : m.accept;
                for (int32_t j = 0; j < k[s]; ++j) {
                    p *= ac;
                    if (p < 0.5) {
                        break;
                    }
                    a++;
                }
                pol.observe_accept(s, k[s], a, nullptr);
                acc += a;
            }
        }
        const bool is_idle = pol.idle();
        idle += is_idle;
        const double step = m.idle_us + (is_idle ? 0.0 : m.drafter_us) + m.per_token_us * extra;
        pol.observe_step((int64_t) step, m.n + extra, true);
        if (i >= steps - measure) {
            tok += m.n + acc;
            us  += step + (kmax > 0 ? m.draft_us * kmax : 0.0);
        }
    }
    if (idle_steps) {
        *idle_steps = idle;
    }
    return tok / us;
}

static double rate_plain(const sim & m) {
    return m.n / m.idle_us;
}

static void test_auto_picks_plain_when_drafting_loses() {
    sim m; // MoE-like: an extra token costs a third of a step
    m.n = 8; m.idle_us = 40000; m.per_token_us = 6000;
    policy pol(params(), true);
    int64_t idle = 0;
    const double r = run_auto(pol, m, 6000, 2000, 6, &idle);
    if (std::getenv("DPT_DEBUG")) {
        std::fprintf(stderr, "loses: ratio %.4f idle %lld arm %d step_us %.3g %.3g %.3g\n", r / rate_plain(m), (long long) idle,
                     pol.mode().chosen_arm(8), pol.mode().step_us(8, 0), pol.mode().step_us(8, 1), pol.mode().step_us(8, 2));
    }
    EXPECT(r >= 0.97 * rate_plain(m), "automatic mode is within 3% of plain decoding when drafting loses");
    EXPECT(!pol.mode().chosen_on(8), "plain decoding is chosen");
    EXPECT(pol.mode().switches() <= 1, "no flapping");
}

static void test_auto_drafts_when_it_pays() {
    sim m; // one stream of a dense model: verify tokens are cheap
    m.n = 1; m.idle_us = 16000; m.per_token_us = 400; m.accept = 0.9;
    policy pol(params(), true);
    const double r = run_auto(pol, m, 4000, 2000, 6);
    EXPECT(pol.mode().chosen_on(1), "drafting is chosen");
    EXPECT(r > 1.5 * rate_plain(m), "drafting pays");
}

static void test_auto_idle_means_no_drafter_cost() {
    sim m;
    m.n = 4; m.idle_us = 30000; m.drafter_us = 3000; m.per_token_us = 8000; m.accept = 0.6;
    policy pol(params(), true);
    const double r = run_auto(pol, m, 6000, 2000, 6);
    // the adaptive policy alone keeps the drafter running: at best plain decoding with the drafter cost
    EXPECT(r > 1.05 * (m.n / (m.idle_us + m.drafter_us)), "the drafter is idle in plain mode");
    policy fixed_only;
    const double r2 = run_auto(fixed_only, m, 6000, 2000, 6);
    EXPECT(r > r2, "automatic mode beats the adaptive length alone here");
}

static mode_params waking() {
    mode_params mp;
    mp.wake = 32;
    mp.multi_streams = 0; // the arms at every number of streams: what these tests exercise
    return mp;
}

static mode_params waking_multi() {
    mode_params mp;
    mp.wake = 32;
    return mp;
}

static void test_auto_waking_drafter_rests() {
    // a drafter that reads the target's hidden states (it cannot catch up) and costs a fifth of a
    // step to process: in plain decoding it rests, and wakes before each sample
    sim m;
    m.n = 8; m.idle_us = 40000; m.drafter_us = 8000; m.per_token_us = 6000; m.accept = 0.3;
    policy pol(params(), true, waking());
    int64_t idle = 0;
    const double r = run_auto(pol, m, 8000, 3000, 8, &idle);
    if (std::getenv("DPT_DEBUG")) {
        std::fprintf(stderr, "waking: ratio %.4f idle %lld\n", r / rate_plain(m), (long long) idle);
    }
    EXPECT(!pol.mode().chosen_on(8), "plain decoding is chosen");
    EXPECT(r >= 0.97 * rate_plain(m), "within 3% of plain decoding without the drafter");
}

static void test_auto_waking_drafter_rests_with_high_acceptance() {
    // MTP-like: most drafts are accepted, but at this load a verified token costs too much, so plain
    // decoding wins; whole samples are expected and must not keep the drafter awake
    sim m;
    m.n = 8; m.idle_us = 40000; m.drafter_us = 4000; m.per_token_us = 9000; m.accept = 0.93;
    policy pol(params(), true, waking());
    int64_t idle = 0;
    const double r = run_auto(pol, m, 8000, 3000, 6, &idle);
    if (std::getenv("DPT_DEBUG")) {
        std::fprintf(stderr, "waking high acceptance: ratio %.4f idle %lld\n", r / rate_plain(m), (long long) idle);
    }
    EXPECT(!pol.mode().chosen_on(8), "plain decoding is chosen");
    EXPECT(idle > 8000 * 8 / 10, "the drafter rests most of the time");
    EXPECT(r >= 0.95 * rate_plain(m), "within 5% of plain decoding without the drafter");
}

static void test_auto_waking_drafter_follows_new_prompts() {
    sim m;
    m.n = 4; m.idle_us = 20000; m.drafter_us = 4000; m.per_token_us = 1500; m.accept = 0.3; m.change_at = 6000; m.accept2 = 0.97;
    policy pol(params(), true, waking());
    int switch_at = -1;
    for (int i = 0; i < 9000; ++i) {
        sim one = m;
        one.change_at = i >= m.change_at ? 0 : -1;
        run_auto(pol, one, 1, 1, 8);
        if (i >= m.change_at && switch_at < 0 && pol.mode().chosen_on(4)) {
            switch_at = i - m.change_at;
        }
    }
    if (std::getenv("DPT_DEBUG")) {
        std::fprintf(stderr, "waking follows: switch after %d steps\n", switch_at);
    }
    EXPECT(switch_at >= 0 && switch_at < 1200, "drafting is taken after the prompts change");
}

static void test_auto_wake_precedes_drafting() {
    // after resting, the first steps before a draft or a sample are plain and not idle
    mode_controller mc(waking());
    const double e[3] = { 0.0, 0.5, 0.3 };
    const double t[3] = { 10.0, 30.0, 18.0 };
    bool rested = false, ok = true;
    int wake_run = 0;
    for (int i = 0; i < 20000; ++i) {
        const int a = mc.choose(4, 8, e);
        if (mc.resting()) {
            rested = true;
            wake_run = 0;
        } else if (a == 0 && !mc.sample()) {
            wake_run++;
        } else {
            // drafting or a sample right after a rest needs a full wake first
            ok = ok && (!rested || wake_run >= 32);
            rested = false;
            wake_run = 0;
        }
        mc.observe(t[a] + (mc.resting() ? 0.0 : 2.0), true, a ? e[a] : 0.0, a ? 4.0 * mode_controller::arm_len(a, 8) : 0.0);
    }
    EXPECT(ok, "a drafter wakes for 32 steps before it drafts");
}

static void test_auto_floor_arm() {
    // text that accepts little: the ceiling and its half lose to plain decoding, a draft of 1 does not.
    // The floor arm is chosen, so the drafter does not rest and needs no wake
    const double e[4] = { 0.0, 0.2, 0.2, 0.65 };
    const double t[4] = { 20.0, 65.0, 44.0, 27.0 };
    mode_params mp = waking();
    mp.floor_len = 1;
    mode_controller mc(mp);
    int rests = 0, floors = 0;
    for (int i = 0; i < 4000; ++i) {
        const int a = mc.choose(1, 6, e);
        if (i >= 2000) {
            rests  += mc.resting() ? 1 : 0;
            floors += a == mode_controller::floor_arm ? 1 : 0;
        }
        mc.observe(t[a], true, a ? e[a] : 0.0, a ? 1.0 * mode_controller::arm_len(a, 6, 1) : 0.0);
    }
    EXPECT(mc.chosen_arm(1) == mode_controller::floor_arm, "the floor arm wins on text that accepts little");
    EXPECT(rests == 0 && floors > 1900, "the drafter does not rest under the floor arm");
    EXPECT(mode_controller::arm_len(mode_controller::floor_arm, 6, 1) == 1 && mode_controller::arm_len(mode_controller::floor_arm, 6) == 0,
           "the floor length");

    // text that accepts whole drafts: the ceiling still wins with a floor arm
    const double e2[4] = { 0.0, 5.8, 3.0, 1.0 };
    mode_controller mc2(mp);
    for (int i = 0; i < 4000; ++i) {
        const int a = mc2.choose(1, 6, e2);
        mc2.observe(t[a], true, a ? e2[a] : 0.0, a ? 1.0 * mode_controller::arm_len(a, 6, 1) : 0.0);
    }
    EXPECT(mc2.chosen_arm(1) == 1, "the ceiling wins on text that accepts whole drafts");

    // no floor arm: switched off, a floor as long as the half arm, or a drafter that catches up
    mode_params off = waking();
    off.floor_len = 0;
    mode_params half = waking();
    half.floor_len = 3;
    mode_params catches = mp;
    catches.wake = 0;
    EXPECT(!mode_controller(off).has_floor(6) && !mode_controller(half).has_floor(6) && !mode_controller(catches).has_floor(6),
           "no floor arm");
    EXPECT(mode_controller(half).has_floor(16) && mode_controller(mp).has_floor(6) && !mode_controller(mp).has_floor(3), "floor arm");
    mode_controller mc3(off);
    bool three = true;
    for (int i = 0; i < 4000; ++i) {
        const int a = mc3.choose(1, 6, e);
        three = three && a < mode_controller::floor_arm;
        mc3.observe(t[a], true, a ? e[a] : 0.0, a ? 1.0 * mode_controller::arm_len(a, 6) : 0.0);
    }
    EXPECT(three, "without the floor the arms are the three of before");

    // the timing before the first choice: plain decoding is timed in one window with the floor arm (its
    // window rests the drafter and costs a wake), in two without it
    const auto plain_before_choice = [&](const mode_params & p, int32_t ceiling) {
        mode_controller c(p);
        int plain = 0;
        for (int i = 0; i < 4000 && !c.settled(1); ++i) {
            const int a = c.choose(1, ceiling, e2);
            plain += a == 0 ? 1 : 0;
            c.observe(t[a], true, a ? e2[a] : 0.0, a ? 1.0 * mode_controller::arm_len(a, ceiling, p.floor_len) : 0.0);
        }
        return plain;
    };
    const int with_floor = plain_before_choice(mp, 6), without_floor = plain_before_choice(off, 6);
    EXPECT(without_floor >= 2 * (off.window + off.wake), "two plain windows and their wakes without the floor arm");
    EXPECT(with_floor >= mp.window && with_floor == without_floor - (mp.window + mp.wake),
           "one plain window and its wake less before the first choice with the floor arm");
}

static void test_auto_follows_new_prompts() {
    // prose: drafts are mostly rejected and plain decoding wins; then code edits: almost every
    // drafted token is accepted. The samples of plain decoding notice it within a few hundred steps.
    sim m;
    m.n = 4; m.idle_us = 20000; m.per_token_us = 1500; m.accept = 0.3; m.change_at = 6000; m.accept2 = 0.97;
    policy pol(params(), true);
    std::vector<int> arms;
    double tok = 0, us = 0;
    int switch_at = -1;
    for (int i = 0; i < 9000; ++i) {
        // run one step at a time through run_auto's model
        sim one = m;
        one.change_at = i >= m.change_at ? 0 : -1;
        const double r = run_auto(pol, one, 1, 1, 8);
        (void) r;
        if (i >= m.change_at && switch_at < 0 && pol.mode().chosen_on(4)) {
            switch_at = i - m.change_at;
        }
        if (i == m.change_at - 1) {
            EXPECT(!pol.mode().chosen_on(4), "plain decoding on prose");
        }
        (void) tok; (void) us;
    }
    EXPECT(switch_at >= 0 && switch_at < 400, "drafting is taken soon after the prompts change");
}

static void test_auto_controller_picks_the_best_prediction() {
    mode_controller mc;
    // four streams, step time: plain 10, drafts of 8: 30, drafts of 4: 18 (microseconds)
    const double t[3] = { 10.0, 30.0, 18.0 };
    double e[3] = { 0.0, 12.0, 6.0 };   // expected accepted tokens: (4+12)/30 = 0.53, (4+6)/18 = 0.56, 4/10 = 0.4
    for (int i = 0; i < 2000; ++i) {
        const int a = mc.choose(4, 8, e);
        mc.observe(t[a], true, e[a]);
    }
    EXPECT(mc.chosen_arm(4) == 2, "half the ceiling has the best prediction");
    EXPECT(mc.take_event().find("chose drafting up to 4 tokens at 4 decoding streams") != std::string::npos, "the choice is logged");
    // the text changes: nothing is accepted any more
    e[1] = 0.0; e[2] = 0.0;
    const int a = mc.choose(4, 8, e);
    mc.observe(t[a], true, e[a]);
    EXPECT(mc.chosen_arm(4) == 0, "plain decoding at once when the acceptance drops");
    EXPECT(mc.switches() == 1, "one switch");
}

static void test_auto_corrects_short_drafts() {
    mode_controller mc;
    // the drafter makes only a quarter of the allowed tokens: the controller reports it
    const double t[3] = { 10.0, 30.0, 18.0 };
    const double e[3] = { 0.0, 12.0, 6.0 };
    for (int i = 0; i < 3000; ++i) {
        const int a = mc.choose(4, 8, e);
        mc.observe(t[a], true, a == 0 ? 0.0 : 0.25 * 4 * 8, a == 0 ? 0.0 : 4 * 8);
    }
    EXPECT(std::fabs(mc.length_ratio(4, 1) - 0.25) < 0.01, "the effective length is measured");
    EXPECT(mc.length_ratio(1, 1) == 1.0, "other stream counts are not touched");
}

static void test_auto_short_drafter_in_policy() {
    // a drafter that stops after 2 tokens whatever the allowed length, accepted whole:
    // the policy predicts with 2 tokens, not with the ceiling
    policy pol(params(), true);
    std::vector<slot_in> in = { { 0, 1, 16, 100 } };
    int drafting = 0;
    for (int i = 0; i < 4000; ++i) {
        const auto out = pol.plan(in);
        int n = 0;
        if (out[0] > 0) {
            pol.observe_draft(10);
        }
        if (out[0] > 0) {
            n = std::min(out[0], 2);
            pol.observe_accept(0, n, n, nullptr);
        }
        // plain 1 token in 10, a drafting step 2+1 tokens in 40: plain wins (0.1 > 0.075)
        pol.observe_step(out[0] > 0 ? 40 : 10, 1 + n, true);
        drafting += (i > 3000 && out[0] > 4) ? 1 : 0;
    }
    EXPECT(drafting < 100, "the short drafts turn the choice to plain decoding");
}

static void test_auto_ceiling_is_sticky() {
    // a request near its end caps its draft shorter: the arms keep the lengths of the limit
    policy pol(params(), true);
    std::vector<slot_in> in = { { 0, 1, 16, 100 } };
    std::vector<slot_in> end = { { 0, 1, 2, 100 } };
    pol.plan(in);
    pol.observe_step(10, 1, true);
    const auto out = pol.plan(end);
    EXPECT(out[0] <= 2, "the cap still holds");
    EXPECT(pol.mode().arm_len(1, 16) == 16, "arm lengths come from the limit");
    for (int i = 0; i < 200; ++i) {
        const auto o = pol.plan(i % 3 ? in : end);
        if (o[0] > 0) {
            pol.observe_accept(0, o[0], o[0], nullptr);
        }
        pol.observe_step(10, 1 + o[0], true);
    }
    EXPECT(pol.mode().switches() < 4, "short caps do not make the choice flap");
}

static void test_auto_new_count_starts_from_neighbour() {
    mode_controller mc;
    const double t[3] = { 10.0, 30.0, 18.0 };
    const double e[3] = { 0.0, 4.0, 2.0 };
    for (int i = 0; i < 2000; ++i) {
        const int a = mc.choose(8, 8, e);
        mc.observe(t[a], true, e[a], 8.0 * mode_controller::arm_len(a, 8));
    }
    EXPECT(!mc.chosen_on(8), "plain at 8 streams");
    // the tail of a wave: 7 streams for a short while drafts nothing
    int drafted = 0;
    for (int i = 0; i < 16 * 8; ++i) {
        const int a = mc.choose(7, 8, e);
        drafted += a != 0 ? 1 : 0;
        mc.observe(t[a], true, e[a], 7.0 * mode_controller::arm_len(a, 8));
    }
    EXPECT(drafted == 0, "a new stream count starts from its neighbour's choice");
    EXPECT(mc.settled(7), "settled at once");
}

static void test_auto_hysteresis() {
    mode_controller mc;
    const double t[3] = { 10.0, 20.0, 15.0 };
    double e[3] = { 0.0, 4.1, 2.0 };   // drafts of 8: 8.1/20 = 0.405 against plain 0.4: 1% faster
    int flips = 0, prev = -1;
    for (int i = 0; i < 4000; ++i) {
        e[1] = (i % 2) ? 4.1 : 3.95;    // noise around the tie
        const int a = mc.choose(4, 8, e);
        mc.observe(t[a], true, e[a]);
        if (mc.settled(4)) {
            flips += prev >= 0 && mc.chosen_arm(4) != prev;
            prev = mc.chosen_arm(4);
        }
    }
    EXPECT(flips <= 1, "no flapping inside the hysteresis");
}

static void test_auto_samples_and_refresh() {
    mode_controller mc;
    const double t[3] = { 10.0, 40.0, 25.0 };
    const double e[3] = { 0.0, 0.5, 0.3 };   // plain wins
    int samples = 0, timing = 0, steps = 0;
    for (int i = 0; i < 20000; ++i) {
        const int a = mc.choose(4, 8, e);
        samples += mc.sample();
        if (mc.settled(4)) {
            steps++;
            timing += a != 0;
        }
        mc.observe(t[a], true, e[a]);
    }
    EXPECT(!mc.chosen_on(4), "plain chosen");
    EXPECT(samples > 0 && samples < 20000 / 8, "samples while plain decoding runs");
    EXPECT(timing < steps / 100, "the step times of the other arms are refreshed rarely (under 1% of the steps)");
}

static void test_auto_buckets_and_dirty_steps() {
    mode_controller mc;
    const double e1[3] = { 0.0, 4.0, 2.0 }, e8[3] = { 0.0, 1.0, 0.5 };
    for (int i = 0; i < 4000; ++i) {
        int a = mc.choose(1, 8, e1);
        mc.observe(a == 0 ? 10.0 : 14.0, true, e1[a]);   // one stream: drafting wins
        a = mc.choose(8, 8, e8);
        mc.observe(a == 0 ? 10.0 : 30.0, true, e8[a]);   // eight streams: plain wins
        mc.choose(8, 8, e8);
        mc.observe(1e6, false);                   // a prompt step is not timed
    }
    EXPECT(mc.chosen_on(1) && !mc.chosen_on(8), "each number of streams has its own choice");
    EXPECT(mc.step_us(8, 0) < 11.0, "prompt steps are not timed");
}

static void test_auto_paused_steps_not_counted() {
    policy pol(params(), true);
    for (int i = 0; i < 100; ++i) {
        const auto k = pol.plan({{0, 1, 0, 100}}); // cap 0: drafting paused
        EXPECT(k[0] == 0 && pol.idle(), "a paused step does not draft, and the drafter rests");
        pol.observe_step(1000, 1, true);
    }
    EXPECT(!pol.mode().settled(1), "paused steps do not measure the modes");
}

static void test_auto_refresh_ends_after_a_surprise() {
    // A hard stretch turns the choice to plain decoding. The text turns easy again, samples are accepted
    // whole, and drafting takes over before the series of close samples ends. Plain decoding is timed
    // again later: that window must end, or the stream never drafts again.
    policy pol(params(), true, waking());
    const std::vector<slot_in> one = { { 0, 1, 3, 100 } };
    const int steps = 20000;
    int drafted = 0;
    for (int i = 0; i < steps; ++i) {
        const auto k = pol.plan(one);
        if (k[0] > 0) {
            const bool hard = i >= 1500 && i < 1800;
            const int  n    = hard ? 0 : i % 3 == 0 ? k[0] : i % 3 == 1 ? 1 : 0;
            pol.observe_accept(0, k[0], n, nullptr);
            drafted += i >= steps / 2;
        }
        pol.observe_step(10000 + 2000 * k[0], 1 + k[0], true);
    }
    EXPECT(pol.mode().switches() >= 2, "plain decoding on the hard stretch, then drafting again");
    EXPECT(pol.mode().chosen_on(1), "drafting is the choice at the end");
    EXPECT(drafted > steps / 2 * 9 / 10, "and the stream drafts");
}

static void test_auto_paused_drafter_wakes() {
    // a drafter that cannot catch up: after a pause it processes `wake` batches before it drafts
    policy pol(params(), true, waking());
    std::vector<slot_in> one = { { 0, 1, 8, 100 } };
    for (int i = 0; i < 600; ++i) {           // settle on drafting at one stream
        const auto k = pol.plan(one);
        if (k[0] > 0) {
            pol.observe_accept(0, k[0], k[0], nullptr);
        }
        pol.observe_step(k[0] > 0 ? 12000 : 10000, 1 + k[0], true);
    }
    EXPECT(pol.mode().chosen_on(1), "drafting at one stream");
    for (int i = 0; i < 50; ++i) {            // paused: cap 0
        pol.plan({ { 0, 1, 0, 100 } });
        EXPECT(pol.idle(), "rests while paused");
        pol.observe_step(10000, 1, true);
    }
    int plain = 0;
    for (int i = 0; i < 40; ++i) {
        const auto k = pol.plan(one);
        if (k[0] > 0) {
            break;
        }
        EXPECT(!pol.idle(), "a waking drafter processes the batch");
        plain++;
        pol.observe_step(10000, 1, true);
    }
    EXPECT(plain == 32, "32 batches before the first draft after a pause");
}

// One stream of task `task` for `steps` steps with the given step times; returns the steps that drafted
// the ceiling and, in `first`, the step of the first draft.
static int run_one(policy & pol, int64_t task, int steps, double accept, int * first = nullptr) {
    int full = 0;
    if (first) { *first = -1; }
    for (int i = 0; i < steps; ++i) {
        const auto k = pol.plan({ { 0, task, 8, 100 } });
        if (k[0] > 0) {
            if (first && *first < 0) { *first = i; }
            full += k[0] == 8;
            pol.observe_accept(0, k[0], (int) (k[0] * accept), nullptr);
        }
        pol.observe_step(pol.idle() ? 10000 : 11000 + 1000 * k[0], 1 + k[0], true);
    }
    return full;
}

static void test_auto_new_request_drafts_at_once() {
    // a request on which drafting loses leaves plain decoding chosen and the drafter at rest; the
    // next request drafts from its first step, without a wake, and keeps drafting when it pays
    policy pol(params(), true, waking_multi());
    run_one(pol, 1, 2000, 0.0);
    EXPECT(!pol.mode().chosen_on(1), "plain decoding after a text with no accepted draft");
    pol.plan({});                        // the next prompt, read by the drafter
    pol.observe_step(50000, 500, false);
    int first = -1;
    run_one(pol, 2, 200, 1.0, &first);
    EXPECT(first == 0, "a new request drafts at once");
    EXPECT(pol.mode().chosen_on(1), "drafting is kept when it pays");
}

static void test_auto_new_request_without_its_prompt() {
    // the prompt went by while the drafter rested: a new request does not get the trial
    policy pol(params(), true, waking_multi());
    run_one(pol, 1, 2000, 0.0);
    for (int i = 0; i < 4; ++i) {
        pol.plan({ { 0, 1, 8, 100 } });
        if (pol.idle()) {
            break;
        }
        pol.observe_step(11000, 1, true);
    }
    EXPECT(pol.idle(), "the drafter rests");
    pol.observe_step(50000, 500, false); // a prompt read in an idle step
    int first = -1;
    run_one(pol, 2, 20, 1.0, &first);
    EXPECT(first != 0, "no draft without a wake");
}

static void test_auto_new_request_of_a_drafter_that_catches_up() {
    // a draft model or n-gram drafting: a new request keeps the last choice
    policy pol(params(), true);
    run_one(pol, 1, 2000, 0.0);
    EXPECT(!pol.mode().chosen_on(1), "plain decoding after a text with no accepted draft");
    pol.plan({});
    pol.observe_step(50000, 500, false);
    int first = -1;
    run_one(pol, 2, 4, 1.0, &first);
    EXPECT(first != 0, "no trial for a drafter that catches up");
}

// Many streams, a drafter that cannot catch up: a fixed short draft kept while its measured
// break-even holds. The simulation: n streams, a plain step of tp us, a step with drafts of td us,
// and a mean of `acc` accepted tokens per slot (spread over the steps).
struct multi_sim {
    int    n = 4;
    double tp = 60000.0, td = 130000.0, acc = 2.4;
    double tokens = 0.0, us = 0.0;
    int    draft_steps = 0, steps = 0, max_len = 0;
    double carry = 0.0;
    bool   idle_seen = false;
    int    cap = 8;
    int64_t task = 1;  // the request of every stream; a new value is a new request on each
    int    long_steps = 0; // steps with a draft of 7 or more
    int    start_steps = 0;  // the first steps of each run_multi call (a new request) accept start_acc
    double start_acc = 1.0;
};

static void run_multi(policy & pol, multi_sim & m, int steps) {
    std::vector<slot_in> in;
    for (int i = 0; i < m.n; ++i) {
        in.push_back({ i, m.task, m.cap, 100 });
    }
    for (int s = 0; s < steps; ++s) {
        const auto k = pol.plan(in);
        m.idle_seen = m.idle_seen || pol.idle();
        bool drafting = false;
        for (int i = 0; i < m.n; ++i) {
            drafting = drafting || k[i] > 0;
        }
        const double t = drafting ? m.td : m.tp;
        // the server times the step first, then verifies the drafts
        pol.observe_step((int64_t) t, m.n + (drafting ? m.n * 4 : 0), true);
        double got = 0.0;
        for (int i = 0; i < m.n; ++i) {
            if (k[i] > 0) {
                m.max_len = std::max(m.max_len, (int) k[i]);
                m.long_steps += (i == 0 && k[i] >= 7) ? 1 : 0;
                m.carry += s < m.start_steps ? m.start_acc : m.acc;
                const int a = std::min((int) m.carry, (int) k[i]);
                m.carry -= a;
                pol.observe_accept(i, k[i], a, nullptr);
                got += a;
            }
        }
        m.tokens += m.n + got;
        m.us += t;
        m.steps++;
        m.draft_steps += drafting;
    }
}

static void test_multi_drafts_when_it_pays() {
    multi_sim m;
    policy pol(params(), true, waking_multi());
    run_multi(pol, m, 3000);
    const double plain = m.n / m.tp;
    EXPECT(m.max_len == 3, "a fixed length of 3");
    EXPECT(m.draft_steps > 0.9 * m.steps, "drafts nearly every step when (1 + acc) beats the step ratio");
    EXPECT(m.tokens / m.us > 1.3 * plain, "faster than plain decoding");
    EXPECT(!m.idle_seen, "the drafter never rests with several streams");
}

static void test_multi_falls_back_to_plain() {
    multi_sim m;
    m.acc = 0.8; // 1.8 tokens per step for a step 2.2 times as long
    policy pol(params(), true, waking_multi());
    run_multi(pol, m, 6000);
    const double plain = m.n / m.tp;
    EXPECT(m.draft_steps < 0.15 * m.steps, "mostly plain steps when drafts lose");
    EXPECT(m.tokens / m.us > 0.94 * plain, "within 6% of plain decoding");
    EXPECT(!m.idle_seen, "the drafter never rests with several streams");
}

static void test_multi_recovers() {
    multi_sim m;
    m.acc = 0.5;
    policy pol(params(), true, waking_multi());
    run_multi(pol, m, 2000);
    EXPECT(m.draft_steps < 0.2 * m.steps, "plain while acceptance is low");
    m.acc = 2.6;
    m.draft_steps = 0; m.steps = 0; m.tokens = 0.0; m.us = 0.0;
    run_multi(pol, m, 3000);
    EXPECT(m.draft_steps > 0.7 * m.steps, "drafts again after acceptance rises");
}

// The hold after a lost verdict: level text (ratio between 1/1.03 and 1.03) keeps the short hold, a clear
// loss doubles it, and new requests end a long hold (multi_hold_fix).
static void test_multi_hold_fix() {
    for (int fix = 0; fix < 2; ++fix) {
        mode_params mp = waking_multi();
        mp.multi_hold_fix = fix != 0;
        // level: (1 + 1.15) * 60 / 130 = 0.99
        multi_sim lv; lv.acc = 1.15;
        policy pl(params(), true, mp);
        run_multi(pl, lv, 4000);
        const double share = (double) lv.draft_steps / lv.steps;
        if (fix) {
            EXPECT(share > 0.2, "level text: drafting is measured again after the short hold");
        } else {
            EXPECT(share < 0.12, "level text without the fix: the hold doubles up to 512 steps");
        }
        // a clear loss (0.92x) for long, then new requests that draft well (1.66x)
        multi_sim m; m.acc = 1.0;
        policy pol(params(), true, mp);
        run_multi(pol, m, 3000);
        EXPECT(m.draft_steps < 0.15 * m.steps, "mostly plain while drafts lose clearly");
        m.task = 2; m.acc = 2.6;
        m.draft_steps = 0; m.steps = 0;
        run_multi(pol, m, 300);
        if (fix) {
            EXPECT(m.draft_steps > 0.6 * m.steps, "new requests end the long hold");
        } else {
            EXPECT(m.draft_steps < 0.5 * m.steps, "without the fix the long hold goes on into new requests");
        }
    }
    setenv("LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX", "0", 1);
    EXPECT(!mode_params().multi_hold_fix, "LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX=0 turns it off");
    unsetenv("LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX");
    EXPECT(mode_params().multi_hold_fix, "on by default");
}

// The acceptance gate forgets the text of the earlier requests (gate_forget). One stream, a fixed block of 3 and a
// gate length of 7. Every request starts with 12 steps that accept one token a draft (the first drafts of a reply
// accept less on all text). Structured requests accept 2.8 tokens a draft, documents 1.5 (score 0.75, under the
// close mark). The gate must stay open from one structured request to the next and close early on documents.
static void test_gate_forgets_across_requests() {
    int struct_long[2] = { 0, 0 }, docs_long[2] = { 0, 0 };
    for (int fg = 0; fg < 2; ++fg) {
        mode_params mp = waking_multi();
        mp.multi_len = 3;
        mp.multi_fixed = false;
        mp.multi_streams = 1;
        mp.one_fixed_len = 3;
        mp.one_gate_len = 7;
        mp.gate_forget = fg != 0;
        policy pol(params(), true, mp);
        multi_sim m;
        m.n = 1;
        m.start_steps = 12;
        m.start_acc = 1.0;
        for (int r = 0; r < 5; ++r) { // structured requests
            m.task++;
            m.acc = 2.8;
            m.long_steps = 0;
            run_multi(pol, m, 150);
            if (r >= 2) {
                struct_long[fg] += m.long_steps;
            }
        }
        m.task++; // the first documents request after them
        m.acc = 1.5;
        m.long_steps = 0;
        run_multi(pol, m, 150);
        docs_long[fg] = m.long_steps;
        if (std::getenv("DPT_DEBUG")) {
            std::fprintf(stderr, "gate_forget %d: long steps in structured requests 3 to 5: %d of 450; in the documents: %d of 150\n",
                         fg, struct_long[fg], docs_long[fg]);
        }
    }
    EXPECT(struct_long[1] >= struct_long[0] - 10, "the gate stays open from one structured request to the next");
    EXPECT(struct_long[1] > 400, "structured requests draft the gate length");
    EXPECT(docs_long[1] < 70, "documents after structured requests close the gate after the fresh drafts");
    EXPECT(docs_long[0] > docs_long[1] + 30, "without gate_forget the old memory keeps the gate open longer");
    // a closed gate does not open on the fresh drafts: prose that never opens it stays at the fixed length
    {
        mode_params mp = waking_multi();
        mp.multi_len = 3;
        mp.multi_fixed = false;
        mp.multi_streams = 1;
        mp.one_fixed_len = 3;
        mp.one_gate_len = 7;
        policy pol(params(), true, mp);
        multi_sim m;
        m.n = 1;
        m.acc = 1.5;
        for (int r = 0; r < 6; ++r) {
            m.task++;
            run_multi(pol, m, 100);
        }
        EXPECT(m.max_len == 3, "documents alone never open the gate");
    }
    setenv("LLAMA_LOCALAI_SPEC_GATE_FORGET", "0", 1);
    EXPECT(!mode_params().gate_forget, "LLAMA_LOCALAI_SPEC_GATE_FORGET=0 turns it off");
    unsetenv("LLAMA_LOCALAI_SPEC_GATE_FORGET");
    EXPECT(mode_params().gate_forget, "on by default");
}

// A random one-stream sim of the acceptance gate: position i of a draft is accepted with probability p[i] once the
// earlier ones were; the first start_rounds rounds of a request accept with p scaled by start_scale (the first drafts
// of a reply accept less on all text). Returns the share of rounds with a draft of 7 or more.
struct rand_text {
    std::vector<double> p;
};
static const rand_text TEXT_STRUCT = { { 0.87, 0.87, 0.80, 0.75, 0.70, 0.65, 0.60 } };
static const rand_text TEXT_DOCS   = { { 0.81, 0.77, 0.70, 0.60, 0.55, 0.50, 0.45 } };
static const rand_text TEXT_PROSE  = { { 0.72, 0.68, 0.60, 0.50, 0.45, 0.40, 0.35 } };

struct rand_one {
    uint64_t rng = 1;
    int64_t  task = 100;
    int      start_rounds = 10;
    double   start_scale = 0.8;
    double   tok = 0.0, us = 0.0; // of the last request
    double next() {
        rng = rng * 6364136223846793005ULL + 1442695040888963407ULL;
        return (double) (rng >> 11) / (double) (1ULL << 53);
    }
    double request(policy & pol, const rand_text & t, int rounds) {
        task++;
        int lng = 0;
        tok = 0.0;
        us = 0.0;
        for (int r = 0; r < rounds; ++r) {
            const auto k = pol.plan({ { 0, task, 8, 100 } });
            pol.observe_step(30000 + 1000 * k[0], 1 + k[0], true);
            us += 30000 + 1000 * k[0];
            tok += 1;
            if (k[0] <= 0) {
                continue;
            }
            lng += k[0] >= 7;
            int a = 0;
            while (a < k[0] && a < (int) t.p.size() && next() < t.p[a] * (r < start_rounds ? start_scale : 1.0)) {
                a++;
            }
            pol.observe_accept(0, k[0], a, nullptr);
            tok += a;
        }
        return (double) lng / rounds;
    }
};

static mode_params one_gate_params() {
    mode_params mp = waking_multi();
    mp.multi_len = 3;
    mp.multi_fixed = false;
    mp.multi_streams = 1;
    mp.one_fixed_len = 3;
    mp.one_gate_len = 7;
    return mp;
}

// The gate at one stream, random acceptance (rand_one). After 3 prose requests, 4 structured ones, then documents and
// prose. Mean over seeds of the share of long rounds in each request.
static void gate_rand_scenario(const mode_params & mp, int seeds, double out[9], double spd[9] = nullptr) {
    double dummy[9];
    if (!spd) spd = dummy;
    for (int i = 0; i < 9; ++i) out[i] = spd[i] = 0.0;
    for (int sd = 0; sd < seeds; ++sd) {
        policy pol(params(), true, mp);
        rand_one g;
        g.rng = 1000 + 7919 * (uint64_t) sd;
        for (int i = 0; i < 3; ++i) g.request(pol, TEXT_PROSE, 100);
        const rand_text * seq[9] = { &TEXT_STRUCT, &TEXT_STRUCT, &TEXT_STRUCT, &TEXT_STRUCT, &TEXT_DOCS, &TEXT_DOCS,
                                     &TEXT_PROSE, &TEXT_PROSE, &TEXT_DOCS };
        for (int i = 0; i < 9; ++i) {
            out[i] += g.request(pol, *seq[i], 100) / seeds;
            spd[i] += 1e6 * g.tok / g.us / seeds;
        }
    }
}

// gate_fresh_open: structured requests after prose open the gate within the request; documents and prose are not
// slower (random acceptance, 400 seeds, sim time of a round 30 ms plus 1 ms a draft token).
static void test_gate_fresh_open() {
    double o_off[9], v_off[9], o_on[9], v_on[9];
    mode_params mp = one_gate_params();
    mp.gate_fresh_open = false;
    gate_rand_scenario(mp, 400, o_off, v_off);
    mp.gate_fresh_open = true;
    gate_rand_scenario(mp, 400, o_on, v_on);
    EXPECT(v_on[0] > 1.04 * v_off[0] && v_on[1] > 1.04 * v_off[1], "the first structured requests after prose are faster");
    EXPECT(o_on[1] > 0.5, "the second structured request drafts the gate length for most of its rounds");
    for (int i = 2; i < 9; ++i) {
        EXPECT(v_on[i] > 0.985 * v_off[i], "no request is slower");
    }
    EXPECT(o_on[6] < 0.06 && o_on[7] < 0.02, "prose seldom opens the gate");
    setenv("LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN", "0", 1);
    EXPECT(!mode_params().gate_fresh_open, "LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN=0 turns it off");
    unsetenv("LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN");
    EXPECT(mode_params().gate_fresh_open, "on by default");
}

static void test_gate_rand_report() {
    if (!std::getenv("DPT_GATE_RAND")) {
        return;
    }
    for (const double at : { 0.0, 0.84, 0.86, 0.88 }) {
        mode_params mp = one_gate_params();
        mp.gate_fresh_open = at > 0.0;
        mp.gate_fresh_open_at = at;
        double o[9], v[9];
        gate_rand_scenario(mp, 400, o, v);
        std::fprintf(stderr, "fresh_open at %.2f: long share struct %.2f %.2f %.2f %.2f | docs %.3f %.3f | prose %.3f %.3f | docs %.3f\n", at, o[0], o[1], o[2], o[3], o[4], o[5], o[6], o[7], o[8]);
        std::fprintf(stderr, "                  tok/s    struct %.2f %.2f %.2f %.2f | docs %.3f %.3f | prose %.3f %.3f | docs %.3f\n", v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7], v[8]);
    }
}

static void test_multi_respects_caps_and_one_stream() {
    // a slot with cap 2 drafts at most 2; one stream keeps the arms and rests like before
    policy pol(params(), true, waking_multi());
    std::vector<slot_in> in = { { 0, 1, 2, 100 }, { 1, 1, 8, 100 } };
    const auto k = pol.plan(in);
    EXPECT(k[0] <= 2 && k[1] <= 3, "caps and the fixed length bound the draft");
    pol.observe_step(60000, 2, true);
    policy one(params(), true, waking_multi());
    for (int i = 0; i < 400; ++i) {
        const auto q = one.plan({ { 0, 1, 8, 100 } });
        one.observe_step(10000 + 2000 * q[0], 1 + q[0], true);
    }
    EXPECT(one.mode().settled(1), "one stream still runs the arms");
}

static void test_multi_takes_the_users_length() {
    mode_params mp = waking_multi();
    mp.multi_len = 6; // spec_n_max set by the user
    multi_sim m;
    policy pol(params(), true, mp);
    run_multi(pol, m, 500);
    EXPECT(m.max_len == 6, "drafts of the user's length");
    multi_sim lose;
    lose.acc = 0.8;
    policy p2(params(), true, mp);
    run_multi(p2, lose, 4000);
    EXPECT(lose.draft_steps < 0.15 * lose.steps, "the user's length is still kept only while it pays");
}


// Measured draft length: a step costs base + per_token * length microseconds, every drafted position is
// accepted with probability `acc` (given the one before). The policy has to settle near the length with the
// most tokens a second, and a stream count above one gets its own length.
struct tune_sim {
    int    n = 1;
    double base = 30000.0, per_token = 2500.0, acc = 0.8;
    uint64_t rng = 12345;
    double tokens = 0.0, us = 0.0;
    std::vector<int> lens;
    double u() {
        rng = rng * 6364136223846793005ULL + 1442695040888963407ULL;
        return (double) (rng >> 11) / 9007199254740992.0;
    }
    double rate(int len) const {
        double e = 0.0, c = 1.0;
        for (int j = 0; j < len; ++j) {
            c *= acc;
            e += c;
        }
        return (1.0 + e) / (base + per_token * len);
    }
    int best(int cap) const {
        int b = 1;
        for (int l = 1; l <= cap; ++l) {
            if (rate(l) > rate(b)) {
                b = l;
            }
        }
        return b;
    }
};

static void run_tune(policy & pol, tune_sim & m, int steps, int cap = 8) {
    std::vector<slot_in> in;
    for (int i = 0; i < m.n; ++i) {
        in.push_back({ i, 1, cap, 100 });
    }
    for (int s = 0; s < steps; ++s) {
        const auto k = pol.plan(in);
        const int len = k[0];
        const double t = m.base + m.per_token * len;
        pol.observe_step((int64_t) t, m.n + m.n * len, true);
        double got = 0.0;
        for (int i = 0; i < m.n; ++i) {
            int a = 0;
            while (a < k[i] && m.u() < m.acc) {
                ++a;
            }
            if (k[i] > 0) {
                pol.observe_accept(i, k[i], a, nullptr);
            }
            got += a;
        }
        m.tokens += m.n + got;
        m.us += t;
        m.lens.push_back(len);
    }
}

static mode_params tuning() {
    mode_params mp = waking_multi();
    mp.len_tune = true;
    mp.multi_streams = 1;
    mp.multi_len = 3;
    return mp;
}

static double tail_mean(const std::vector<int> & v, size_t n) {
    double s = 0.0;
    for (size_t i = v.size() - n; i < v.size(); ++i) {
        s += v[i];
    }
    return s / (double) n;
}

static void test_tune_finds_the_best_length() {
    for (const double acc : { 0.45, 0.65, 0.8, 0.92 }) {
        for (const double per_token : { 800.0, 2500.0, 6000.0 }) {
            tune_sim m;
            m.acc = acc;
            m.per_token = per_token;
            policy pol(params(), true, tuning());
            run_tune(pol, m, 12000);
            // the speed of the last 4000 steps against the best fixed length
            tune_sim chk = m;
            const int b = m.best(8);
            double r = 0.0;
            for (size_t i = m.lens.size() - 4000; i < m.lens.size(); ++i) {
                r += m.rate(m.lens[i]);
            }
            r /= 4000.0;
            if (std::getenv("DPT_DEBUG")) {
                std::fprintf(stderr, "tune acc %.2f per_token %.0f: best %d, tail mean length %.2f, speed %.3f of best\n",
                             acc, per_token, b, tail_mean(m.lens, 4000), r / chk.rate(b));
            }
            EXPECT(r > 0.97 * chk.rate(b), "the measured length is within 3% of the best fixed length");
        }
    }
}

static void test_tune_follows_the_text() {
    tune_sim m;
    m.acc = 0.9;
    m.per_token = 1500.0;
    policy pol(params(), true, tuning());
    run_tune(pol, m, 8000);
    EXPECT(tail_mean(m.lens, 2000) >= 4.5, "long drafts while the acceptance is high");
    m.acc = 0.5;
    m.lens.clear();
    run_tune(pol, m, 12000);
    double r = 0.0;
    for (size_t k = m.lens.size() - 2000; k < m.lens.size(); ++k) {
        r += m.rate(m.lens[k]);
    }
    EXPECT(r / 2000.0 > 0.97 * m.rate(m.best(8)), "a length near the best one after the acceptance falls");
}

static void test_tune_many_streams_and_off() {
    tune_sim m;
    m.n = 4;
    m.acc = 0.7;
    m.per_token = 4000.0;
    policy pol(params(), true, tuning());
    run_tune(pol, m, 10000);
    const int b = m.best(8);
    EXPECT(std::abs(tail_mean(m.lens, 3000) - b) <= 1.2, "four streams settle near their best length");
    // without the switch the length stays the fixed one
    mode_params off = waking_multi();
    off.multi_streams = 1;
    tune_sim fix;
    policy p2(params(), true, off);
    run_tune(p2, fix, 3000);
    int most = 0;
    for (const int l : fix.lens) {
        most = std::max(most, l);
    }
    EXPECT(most == 3, "no tuning without the switch");
}

static void test_multi_fixed_from_two_streams() {
    mode_params mp = waking_multi();
    mp.multi_len = 2;
    mp.multi_fixed = true;
    // drafts that lose (acceptance 0.8, a verify step twice the plain one): the verdict path would stop them
    multi_sim lose;
    lose.acc = 0.8;
    policy pol(params(), true, mp);
    run_multi(pol, lose, 2000);
    EXPECT(lose.draft_steps >= lose.steps - mp.wake - 1, "fixed drafts at every step, no probes, no verdicts");
    EXPECT(lose.max_len == 2, "the fixed length");
    multi_sim two;
    two.n = 2;
    policy p2(params(), true, mp);
    run_multi(p2, two, 500);
    EXPECT(two.draft_steps >= two.steps - mp.wake - 1 && two.max_len == 2, "two streams are enough");
    // one stream still runs the arms, as before
    policy one(params(), true, mp);
    for (int i = 0; i < 400; ++i) {
        const auto q = one.plan({ { 0, 1, 8, 100 } });
        one.observe_step(10000 + 2000 * q[0], 1 + q[0], true);
    }
    EXPECT(one.mode().settled(1), "one stream keeps the controller");
    mode_params off = waking_multi();
    off.multi_fixed = false;
    multi_sim lose2;
    lose2.acc = 0.8;
    policy p3(params(), true, off);
    run_multi(p3, lose2, 4000);
    EXPECT(lose2.draft_steps < 0.15 * lose2.steps, "without the switch the verdict still stops losing drafts");
}

static void test_multi_fixed_few_streams_length() {
    mode_params mp = waking_multi();
    mp.multi_len = 2;
    mp.multi_fixed = true;
    mp.multi_few_len = 3;
    mp.multi_few_streams = 4;
    for (int n : { 2, 4 }) {
        multi_sim sim;
        sim.n = n;
        policy pol(params(), true, mp);
        run_multi(pol, sim, 300);
        EXPECT(sim.max_len == 3, "up to the few-streams limit the longer fixed length is drafted");
    }
    multi_sim many;
    many.n = 8;
    policy pm(params(), true, mp);
    run_multi(pm, many, 300);
    EXPECT(many.max_len == 2, "above the few-streams limit the usual fixed length is drafted");
    mp.multi_few_len = 0;
    multi_sim off;
    off.n = 2;
    policy po(params(), true, mp);
    run_multi(po, off, 300);
    EXPECT(off.max_len == 2, "no few-streams length: one length at every number of streams");
}

static void test_multi_fixed_from_one_stream() {
    mode_params mp = waking_multi();
    mp.multi_len = 2;
    mp.multi_fixed = true;
    mp.multi_few_len = 3;
    mp.multi_streams = 1; // LLAMA_LOCALAI_SPEC_MULTI_STREAMS=1, the GB10 MTP default
    multi_sim one;
    one.n = 1;
    one.acc = 0.8; // drafts that lose: the fixed path drafts anyway, no arms, no rests
    policy pol(params(), true, mp);
    run_multi(pol, one, 500);
    EXPECT(one.draft_steps >= one.steps - mp.wake - 1, "one stream drafts at every step");
    EXPECT(one.max_len == 3, "one stream drafts the few-streams length");
    EXPECT(!one.idle_seen, "the drafter never rests");
    EXPECT(!pol.mode().settled(1), "the arms of one stream are not used");
    multi_sim four;
    four.n = 4;
    policy p4(params(), true, mp);
    run_multi(p4, four, 300);
    EXPECT(four.max_len == 3, "four streams keep the few-streams length");
    setenv("LLAMA_LOCALAI_SPEC_MULTI_STREAMS", "1", 1);
    EXPECT(mode_params().multi_streams == 1, "the variable sets the first stream count of the path");
    unsetenv("LLAMA_LOCALAI_SPEC_MULTI_STREAMS");
    EXPECT(mode_params().multi_streams == 2, "two streams when unset");
}

static void test_one_fixed_len_one_stream_only() {
    // localai_dflash_one_stream: one stream drafts a fixed block (no arms, no rests, no verdicts); two and more
    // streams keep the verdicts of the many-stream path
    mode_params mp = waking_multi();
    mp.multi_len = 3;
    mp.multi_fixed = false;
    mp.multi_streams = 1;
    mp.one_fixed_len = 3;
    mp.one_gate_len = 7;
    multi_sim one;
    one.n = 1;
    one.acc = 0.3; // drafts that lose: the fixed length is drafted anyway, and the gate stays closed
    policy pol(params(), true, mp);
    run_multi(pol, one, 500);
    EXPECT(one.draft_steps >= one.steps - mp.wake - 1, "one stream drafts at every step");
    EXPECT(one.max_len == 3, "one stream drafts the fixed length while few drafts are accepted");
    EXPECT(!one.idle_seen, "the drafter never rests");
    EXPECT(!pol.mode().settled(1), "the arms of one stream are not used");
    multi_sim good;
    good.n = 1;
    good.acc = 2.8; // the first two positions are nearly always accepted: the gate opens
    policy pg(params(), true, mp);
    run_multi(pg, good, 600);
    EXPECT(good.max_len == 7, "one stream drafts the gate length on text that accepts the drafts");
    mp.one_gate_len = 0;
    multi_sim nogate;
    nogate.n = 1;
    nogate.acc = 2.8;
    policy pn(params(), true, mp);
    run_multi(pn, nogate, 600);
    EXPECT(nogate.max_len == 3, "without the gate length one stream keeps the fixed length");
    mp.one_gate_len = 7;
    multi_sim many;
    many.n = 4;
    many.acc = 0.3;
    policy p4(params(), true, mp);
    run_multi(p4, many, 4000);
    EXPECT(many.max_len == 3, "four streams keep the many-stream length");
    EXPECT(many.draft_steps < 0.15 * many.steps, "four streams keep the verdicts");
    mp.multi_streams = 2; // the path does not start at one stream: the length is not used
    multi_sim off;
    off.n = 1;
    policy po(params(), true, mp);
    for (int i = 0; i < 400; ++i) {
        const auto q = po.plan({ { 0, 1, 8, 100 } });
        po.observe_step(10000 + 2000 * q[0], 1 + q[0], true);
    }
    EXPECT(po.mode().settled(1), "without the path at one stream, one stream keeps the controller");
    setenv("LLAMA_LOCALAI_SPEC_ONE_FIXED_LEN", "7", 1);
    EXPECT(mode_params().one_fixed_len == 7, "the variable sets the length");
    unsetenv("LLAMA_LOCALAI_SPEC_ONE_FIXED_LEN");
    EXPECT(mode_params().one_fixed_len == 0, "off when unset");
    setenv("LLAMA_LOCALAI_DFLASH_ONE_STREAM", "1", 1);
    EXPECT(mode_params().one_fixed_len == 3, "the switch drafts 3 tokens");
    EXPECT(mode_params().one_gate_len == 7, "and 7 while the gate is open");
    setenv("LLAMA_LOCALAI_DFLASH_ONE_STREAM", "0", 1);
    EXPECT(mode_params().one_fixed_len == 0, "the switch at 0 is off");
    unsetenv("LLAMA_LOCALAI_DFLASH_ONE_STREAM");
}

static void test_short_mtp_group() {
    short_mtp_group group;
    std::vector<slot_in> in;
    short_mtp_group::request req{128, 127, true};
    auto get = [&](int) { return req; };
    for (int i = 0; i < 8; ++i) {
        in.push_back({i, i, 6, 512});
        EXPECT(group.pause(in, get) == (i == 7), "only a full burst can start a pause");
    }
    req.remaining = 42;
    EXPECT(group.pause(in, get), "same eight tasks continue together");
    in.pop_back();
    EXPECT(!group.pause(in, get), "early completion leaves a long residual");
    req.remaining = 2;
    EXPECT(!group.pause(in, get), "a partial batch cannot rejoin");
    in.push_back({7, 7, 6, 512});
    req = {512, 96, true};
    EXPECT(!group.pause(in, get), "use original generation budget, not remaining tokens");
    req = {-1, -1, true};
    EXPECT(!group.pause(in, get), "unbounded request");
    req = {128, 126, false};
    EXPECT(!group.pause(in, get), "honor sampler and replay exclusions");
    req = {128, 126, true};
    EXPECT(!group.pause(in, [&](int i) {
        return i == 0 ? short_mtp_group::request{64, 63, true} : req;
    }), "different generation limits");
    EXPECT(group.pause(in, get), "synchronized burst");
    req.remaining = 8;
    in.resize(1);
    EXPECT(group.pause(in, get), "same task finishes its final eight tokens");
    in.front().task = 99;
    EXPECT(!group.pause(in, get), "slot reuse does not inherit the pause");
    EXPECT(!group.pause({}, get), "empty batch");
}

// ---- pending drafts are not rests

// A step in which no slot may draft because every slot still holds a draft to verify: the batch carries
// those drafts (more tokens than slots), so the drafter processes it and no wake follows. A real pause
// (a batch of one token per slot) still rests the drafter.
static void test_new_requests_after_a_rest_draft_at_once() {
    // the last steps of the earlier requests rest the drafter (no slot may draft, one token each); the next
    // requests arrive together and the drafter reads their prompts: they draft at once, without a wake
    for (const int variant : { 0, 1, 2 }) {
        // 0: the fix; 1: LLAMA_LOCALAI_SPEC_PENDING_REST=1; 2: the measured length path, which keeps the old reading
        const bool old_reading = variant != 0;
        mode_params mp = waking_multi();
        mp.multi_fixed   = variant != 2;
        mp.multi_streams = 1;
        mp.multi_len     = 3;
        mp.pending_rest  = variant == 1;
        policy pol(params(), true, mp);
        std::vector<slot_in> in, next, pending;
        for (int i = 0; i < 4; ++i) {
            in.push_back({ i, 1, 6, 100 });
            next.push_back({ i, 2, 6, 100 });
            pending.push_back({ i, 2, 0, 100 });
        }
        for (int s = 0; s < 50; ++s) {
            const auto k = pol.plan(in);
            pol.observe_step(50000, 4 + 4 * k[0], true);
            for (int i = 0; i < 4; ++i) {
                pol.observe_accept(i, k[i], 2, nullptr);
            }
        }
        pol.plan({ { 0, 1, 0, 100 } }); // the last token of the last request: a real rest
        pol.observe_step(40000, 1, true);
        pol.plan(pending);                // the first step after the prompts: every slot holds its draft
        pol.observe_step(50000, 16, true);
        const auto k = pol.plan(next);
        if (old_reading) {
            EXPECT(k[0] == 0, "the old reading: new requests wait for a wake");
        } else {
            EXPECT(k[0] == 3, "new requests whose prompts the drafter read draft at once");
        }
        pol.observe_step(50000, 4 + 4 * k[0], true);
    }
}

static void test_pending_drafts_are_not_rests() {
    for (const bool old_reading : { false, true }) {
        mode_params mp = waking_multi();
        mp.multi_fixed  = true;
        mp.multi_len    = 3;
        mp.pending_rest = old_reading;
        policy pol(params(), true, mp);
        std::vector<slot_in> in, pending;
        for (int i = 0; i < 4; ++i) {
            in.push_back({ i, 1, 6, 100 });
            pending.push_back({ i, 1, 0, 100 });
        }
        for (int s = 0; s < 50; ++s) {
            const auto k = pol.plan(in);
            pol.observe_step(50000, 4 + 4 * k[0], true);
            for (int i = 0; i < 4; ++i) {
                pol.observe_accept(i, k[i], 2, nullptr);
            }
        }
        pol.plan(pending);
        pol.observe_step(50000, 16, true); // four slots, each with its draft of 3
        const auto k = pol.plan(in);
        if (old_reading) {
            EXPECT(k[0] == 0, "the old reading: a wake after the step of pending drafts");
        } else {
            EXPECT(k[0] == 3, "pending drafts: the next round drafts at once");
        }
        pol.observe_step(50000, 4 + 4 * k[0], true);
    }
    mode_params mp = waking_multi();
    mp.multi_fixed = true;
    policy pol(params(), true, mp);
    std::vector<slot_in> in = { { 0, 1, 6, 100 }, { 1, 1, 6, 100 } };
    for (int s = 0; s < 20; ++s) {
        const auto k = pol.plan(in);
        pol.observe_step(40000, 2 + 2 * k[0], true);
    }
    pol.plan({ { 0, 1, 0, 100 }, { 1, 1, 0, 100 } });
    EXPECT(pol.idle(), "a pause rests the drafter");
    pol.observe_step(30000, 2, true); // plain batch: the drafter skipped it
    int plain = 0;
    for (int s = 0; s < 40; ++s) {
        const auto k = pol.plan(in);
        if (k[0] > 0) {
            break;
        }
        plain++;
        pol.observe_step(30000, 2, true);
    }
    EXPECT(plain == mp.wake, "a real pause still wakes the drafter before it drafts");
}

// ---- window price

// n streams; a round of drafts of `len` costs base + row * n * len + draft * len microseconds; drafted position
// j is accepted (given the one before) with chance acc(j). `rate(len)` is the true speed of a fixed length.
struct wp_sim {
    int    n = 4;
    double base = 28000.0, row = 1600.0, draft = 1500.0;
    std::vector<double> acc = { 0.8, 0.75, 0.75, 0.75, 0.75, 0.75, 0.75, 0.75 };
    double hard_long = -1.0; // >= 0: rounds longer than the floor accept every position with this chance (a trap)
    int    floor_len = 3;
    double warm = 1.0;       // the first 2 rounds of each length cost this many times more (a new graph)
    int    seen[33] = {};
    uint64_t rng = 99;
    double tokens = 0.0, us = 0.0;
    std::vector<int> lens;
    double u() {
        rng = rng * 6364136223846793005ULL + 1442695040888963407ULL;
        return (double) (rng >> 11) / 9007199254740992.0;
    }
    double cost(int len) const { return base + row * n * len + draft * len; }
    double rate(int len) const {
        double e = 0.0, c = 1.0;
        for (int j = 0; j < len; ++j) {
            c *= acc[std::min<size_t>(j, acc.size() - 1)];
            e += c;
        }
        return n * (1.0 + e) / cost(len);
    }
    int best(int cap) const {
        int b = 1;
        for (int l = 1; l <= cap; ++l) {
            if (rate(l) > rate(b)) {
                b = l;
            }
        }
        return b;
    }
};

static mode_params pricing(int floor_len = 3) {
    mode_params mp = waking_multi();
    mp.multi_fixed   = true;
    mp.multi_streams = 1;
    mp.multi_len     = floor_len;
    mp.window_price  = true;
    return mp;
}

static void run_wp(policy & pol, wp_sim & m, int rounds, int cap = 8) {
    std::vector<slot_in> in;
    for (int i = 0; i < m.n; ++i) {
        in.push_back({ i, 1, cap, 100 });
    }
    for (int s = 0; s < rounds; ++s) {
        const auto k = pol.plan(in);
        const int len = k[0];
        const double t = m.cost(len) * (m.seen[std::min(len, 32)]++ < 2 ? m.warm : 1.0);
        pol.observe_step((int64_t) t, m.n + m.n * len, true);
        double got = 0.0;
        for (int i = 0; i < m.n; ++i) {
            int a = 0;
            while (a < k[i]) {
                const double q = m.hard_long >= 0.0 && len > m.floor_len ? m.hard_long : m.acc[std::min<size_t>(a, m.acc.size() - 1)];
                if (m.u() >= q) {
                    break;
                }
                ++a;
            }
            if (k[i] > 0) {
                pol.observe_accept(i, k[i], a, nullptr);
            }
            got += a;
        }
        m.tokens += m.n + got;
        m.us += t;
        m.lens.push_back(len);
    }
}

static void test_wp_finds_the_best_length() {
    for (const int n : { 2, 4, 8 }) {
        for (const double a : { 0.45, 0.65, 0.8, 0.92 }) {
            for (const double row : { 600.0, 1600.0, 3000.0 }) {
                wp_sim m;
                m.n = n;
                m.row = row;
                m.acc.assign(8, a);
                policy pol(params(), true, pricing());
                run_wp(pol, m, 6000);
                double r = 0.0;
                for (size_t i = m.lens.size() - 3000; i < m.lens.size(); ++i) {
                    r += m.rate(m.lens[i]);
                }
                r /= 3000.0;
                const int b = m.best(8);
                if (std::getenv("DPT_DEBUG")) {
                    std::fprintf(stderr, "wp n %d acc %.2f row %.0f: best %d, tail mean length %.2f, speed %.3f of best, %.3f of floor 3\n",
                                 n, a, row, b, tail_mean(m.lens, 3000), r / m.rate(b), r / m.rate(3));
                }
                EXPECT(r > 0.95 * m.rate(b), "the priced length is within 5% of the best fixed length");
                EXPECT(r > 0.99 * m.rate(3), "never below the floor length by more than 1%");
            }
        }
    }
}

static void test_wp_follows_the_text() {
    // the text alternates every 300 rounds between one that accepts much and one that accepts little: the price
    // follows it within a few rounds and beats every fixed length
    wp_sim m;
    m.n = 4;
    policy pol(params(), true, pricing());
    std::vector<slot_in> in;
    double best_fixed = 0.0;
    wp_sim hi = m, lo = m;
    hi.acc.assign(8, 0.92);
    lo.acc.assign(8, 0.45);
    for (int l = 1; l <= 8; ++l) {
        best_fixed = std::max(best_fixed, 2.0 / (1.0 / hi.rate(l) + 1.0 / lo.rate(l)));
    }
    for (int phase = 0; phase < 20; ++phase) {
        m.acc = phase % 2 ? lo.acc : hi.acc;
        run_wp(pol, m, 300);
    }
    // the speed over the run (time weighted) against the best fixed length on the same mix
    EXPECT(m.tokens / m.us > 1.05 * best_fixed, "the per-round length beats the best fixed length by 5% on a changing text");
}

static void test_wp_guard_falls_back_to_the_floor() {
    // a trap: rounds longer than the floor accept little, the floor rounds much, so the pooled counts mislead the
    // price. The checks against the floor length catch it and the path drafts the floor.
    wp_sim m;
    m.n = 4;
    m.row = 300.0;
    m.draft = 300.0;
    m.acc.assign(8, 0.95);
    m.hard_long = 0.05;
    policy pol(params(), true, pricing());
    run_wp(pol, m, 20000);
    wp_sim floor_only = m;
    double r_floor = floor_only.rate(3);
    double r = 0.0;
    for (size_t i = m.lens.size() - 5000; i < m.lens.size(); ++i) {
        r += m.lens[i] > 3 ? 0.0 : 1.0;
    }
    if (std::getenv("DPT_DEBUG")) {
        std::fprintf(stderr, "wp trap: speed %.3f of the floor, %.2f of the last 5000 rounds at the floor or shorter\n",
                     (m.tokens / m.us) / r_floor, r / 5000.0);
    }
    EXPECT(r / 5000.0 > 0.8, "the floor length after lost checks");
    EXPECT(m.tokens / m.us > 0.85 * r_floor, "the trap costs at most 15% over the whole run");
    const std::string log = pol.report(1);
    EXPECT(log.find("window price off") != std::string::npos, "the fallback is logged");
}

static void test_wp_off_keeps_the_fixed_length() {
    mode_params mp = pricing();
    mp.window_price = false;
    wp_sim m;
    m.acc.assign(8, 0.92);
    policy pol(params(), true, mp);
    run_wp(pol, m, 500);
    int most = 0;
    for (const int l : m.lens) {
        most = std::max(most, l);
    }
    EXPECT(most == 3, "without the switch the fixed length stays");
    setenv("LLAMA_LOCALAI_SPEC_WINDOW_PRICE", "1", 1);
    EXPECT(mode_params().window_price, "the variable turns it on");
    setenv("LLAMA_LOCALAI_SPEC_WINDOW_PRICE", "0", 1);
    EXPECT(!mode_params().window_price, "0 turns it off");
    unsetenv("LLAMA_LOCALAI_SPEC_WINDOW_PRICE");
    EXPECT(!mode_params().window_price, "off when unset");
}

// ---- acceptance gate

static mode_params gated(int floor_len = 3) {
    mode_params mp = waking_multi();
    mp.multi_fixed   = true;
    mp.multi_streams = 1;
    mp.multi_len     = floor_len;
    mp.accept_gate   = true;
    mp.gate_yields   = false;
    return mp;
}

static double share_of(const std::vector<int> & lens, size_t from, int len) {
    double n = 0.0;
    for (size_t i = from; i < lens.size(); ++i) {
        n += lens[i] == len ? 1.0 : 0.0;
    }
    return n / (double) (lens.size() - from);
}

static void test_accept_gate_pure() {
    // opens only at the upper mark and on enough drafts, closes only at the lower mark
    EXPECT(!accept_gate_next(false, 0.90, 0.90, 10.0, 10.0, 0.84, 0.79, 48.0), "not on few drafts");
    EXPECT(accept_gate_next(false, 0.90, 0.80, 100.0, 80.0, 0.84, 0.79, 48.0), "opens at a mean of 0.85");
    EXPECT(!accept_gate_next(false, 0.86, 0.80, 100.0, 80.0, 0.84, 0.79, 48.0), "stays closed at a mean of 0.83");
    EXPECT(accept_gate_next(true, 0.82, 0.80, 100.0, 80.0, 0.84, 0.79, 48.0), "stays open between the marks");
    EXPECT(!accept_gate_next(true, 0.80, 0.78, 100.0, 80.0, 0.84, 0.79, 48.0), "closes at the lower mark");
    EXPECT(accept_gate_next(false, 0.85, 0.0, 100.0, 0.0, 0.84, 0.79, 48.0), "the first position alone when the second is unknown");
    // the guard: a long round too long, or too few tokens for its time
    EXPECT(accept_gate_stop(70000.0, 98000.0, 2.7, 4.3, 1.5, 0.9) == 0, "more tokens a ms: goes on");
    EXPECT(accept_gate_stop(70000.0, 110000.0, 2.7, 4.3, 1.5, 0.9) == 1, "a round 1.57 times longer is too long");
    EXPECT(accept_gate_stop(70000.0, 98000.0, 2.7, 3.2, 1.5, 0.9) == 2, "under 0.9 of the floor's tokens a ms pauses it");
    EXPECT(accept_gate_stop(0.0, 98000.0, 2.7, 3.2, 1.5, 0.9) == 0, "no verdict before both lengths are timed");
    // a measured case: 5 drafts, 74.8 ms and 4.01 tokens a slot against 55.2 ms and 3.51 predicted for 3 drafts,
    // in a cell that ran 5% faster with the long length: the default mark does not pause it
    EXPECT(accept_gate_stop(55200.0, 74800.0, 3.51, 4.01, mode_params().gate_stretch, mode_params().gate_gain) == 0,
           "the default mark leaves a length that is faster within the error of the comparison");
}

static void test_accept_gate_follows_the_text() {
    for (const int n : { 1, 4, 8 }) {
        const int floor_len = n <= 4 ? 3 : 2;
        // predictable text: the long length; the cost model makes a long round under 1.5 times the floor round
        wp_sim hi;
        hi.n = n;
        hi.row = 600.0;
        hi.acc.assign(8, 0.88);
        policy pol(params(), true, gated(floor_len));
        run_wp(pol, hi, 600);
        EXPECT(share_of(hi.lens, 200, 5) > 0.95, "high acceptance drafts the long length");
        // the text changes to prose: back to the fixed length, and it stays there
        wp_sim lo;
        lo.n = n;
        lo.row = 600.0;
        lo.acc = { 0.76, 0.72, 0.72, 0.72, 0.72 };
        run_wp(pol, lo, 600);
        EXPECT(share_of(lo.lens, 200, floor_len) == 1.0, "low acceptance drafts the fixed length");
        // and a policy that only ever saw prose or conversation never drafts the long length
        for (const double a : { 0.60, 0.70, 0.78 }) {
            wp_sim m;
            m.n = n;
            m.acc.assign(8, a);
            policy p2(params(), true, gated(floor_len));
            run_wp(p2, m, 1500);
            EXPECT(share_of(m.lens, 0, floor_len) >= (a < 0.75 ? 1.0 : 0.97), "the gate stays closed under its upper mark");
            if (std::getenv("DPT_DEBUG")) {
                std::fprintf(stderr, "gate n %d acc %.2f: fixed length share %.4f\n", n, a, share_of(m.lens, 0, floor_len));
            }
        }
    }
}

static void test_accept_gate_guard_and_switches() {
    // rows that cost more: at 8 streams a round of 5 drafts takes 1.76 times the round of 2 and one of 4 takes
    // 1.51 times, so the guard shortens the long length to 3 (1.25 times) and logs it
    wp_sim m;
    m.n = 8;
    m.acc.assign(8, 0.9);
    policy pol(params(), true, gated(2));
    std::string log;
    for (int i = 0; i < 10; ++i) {
        run_wp(pol, m, 100);
        log += pol.report(1);
    }
    EXPECT(share_of(m.lens, 500, 3) > 0.95, "the guard settles on the longest length under the stretch");
    EXPECT(log.find("acceptance gate drafts 3, not 4") != std::string::npos, "the shorter length is logged");
    // long drafts that the model rejects (a trap): the acceptance falls and the gate closes itself
    wp_sim trap;
    trap.n = 4;
    trap.row = 600.0;
    trap.acc.assign(8, 0.9);
    trap.hard_long = 0.3;
    policy p_trap(params(), true, gated(3));
    run_wp(p_trap, trap, 2000);
    EXPECT(share_of(trap.lens, 0, 5) < 0.2, "long rounds that are rejected stay few");
    // off without the switch; the window price replaces it; the confidence cut owns one stream
    mode_params off = gated();
    off.accept_gate = false;
    wp_sim a;
    a.acc.assign(8, 0.92);
    policy p_off(params(), true, off);
    run_wp(p_off, a, 400);
    EXPECT(share_of(a.lens, 0, 3) == 1.0, "without the switch the fixed length stays");
    mode_params cut = gated();
    cut.gate_yields = true;
    wp_sim one, four;
    one.n = 1;
    one.acc.assign(8, 0.92);
    four.acc.assign(8, 0.92);
    four.row = 600.0;
    policy p_one(params(), true, cut), p_four(params(), true, cut);
    run_wp(p_one, one, 400);
    run_wp(p_four, four, 400);
    EXPECT(share_of(one.lens, 0, 3) == 1.0, "with the confidence cut on, one stream is not the gate's");
    EXPECT(share_of(four.lens, 200, 5) > 0.95, "and four streams are");
    // where the draft length is measured, not fixed (multi_fixed off), the gate does nothing
    mode_params tuned = gated();
    tuned.multi_fixed = false;
    wp_sim t1, t2;
    t1.acc.assign(8, 0.92);
    t2.acc.assign(8, 0.92);
    policy p_tuned(params(), true, tuned);
    tuned.accept_gate = false;
    policy p_plain(params(), true, tuned);
    run_wp(p_tuned, t1, 600);
    run_wp(p_plain, t2, 600);
    EXPECT(t1.lens == t2.lens, "off the fixed-length path the switch changes no draft length");
    setenv("LLAMA_LOCALAI_SPEC_ACCEPT_GATE", "1", 1);
    EXPECT(mode_params().accept_gate, "the variable turns it on");
    setenv("LLAMA_LOCALAI_SPEC_ACCEPT_GATE", "0", 1);
    EXPECT(!mode_params().accept_gate, "0 turns it off");
    unsetenv("LLAMA_LOCALAI_SPEC_ACCEPT_GATE");
    EXPECT(!mode_params().accept_gate, "off when unset");
}

static void test_wp_one_stream_keeps_its_length() {
    // one stream: the verify pass is most of the round, so the price stays out and the floor length runs
    wp_sim m;
    m.n = 1;
    m.acc.assign(8, 0.92);
    policy pol(params(), true, pricing());
    run_wp(pol, m, 600);
    bool all3 = true;
    for (const int l : m.lens) {
        all3 = all3 && l == 3;
    }
    EXPECT(all3, "one stream drafts the floor length with the switch on");
}

static void test_wp_new_shapes_are_not_timed() {
    // the first rounds of each length cost 6 times more (the graph of a new batch shape): the price still finds a
    // length within 5% of the best, because those rounds are not timed
    wp_sim m;
    m.n = 4;
    m.acc.assign(8, 0.9);
    m.row = 600.0;
    m.warm = 6.0;
    policy pol(params(), true, pricing());
    run_wp(pol, m, 4000);
    double r = 0.0;
    for (size_t i = m.lens.size() - 2000; i < m.lens.size(); ++i) {
        r += m.rate(m.lens[i]);
    }
    r /= 2000.0;
    EXPECT(r > 0.95 * m.rate(m.best(8)), "new shapes do not price a length out");
}

static void test_wp_respects_caps() {
    // a slot near the end of its reply has a smaller cap: it drafts at most that; the length never passes the ceiling
    policy pol(params(), true, pricing());
    std::vector<slot_in> in = { { 0, 1, 2, 100 }, { 1, 1, 5, 100 } };
    for (int s = 0; s < 400; ++s) {
        const auto k = pol.plan(in);
        EXPECT(k[0] <= 2 && k[1] <= 5, "caps bound the draft");
        pol.observe_step(30000 + 2000 * k[1], 2 + k[0] + k[1], true);
        pol.observe_accept(0, k[0], k[0], nullptr);
        pol.observe_accept(1, k[1], k[1], nullptr);
    }
}

int main() {
    test_short_mtp_group();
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
    test_curve_measured_slope();
    test_auto_picks_plain_when_drafting_loses();
    test_auto_drafts_when_it_pays();
    test_auto_idle_means_no_drafter_cost();
    test_auto_follows_new_prompts();
    test_auto_waking_drafter_rests();
    test_auto_waking_drafter_follows_new_prompts();
    test_auto_waking_drafter_rests_with_high_acceptance();
    test_auto_wake_precedes_drafting();
    test_auto_controller_picks_the_best_prediction();
    test_auto_corrects_short_drafts();
    test_auto_short_drafter_in_policy();
    test_auto_ceiling_is_sticky();
    test_auto_new_count_starts_from_neighbour();
    test_auto_hysteresis();
    test_auto_samples_and_refresh();
    test_auto_buckets_and_dirty_steps();
    test_auto_paused_steps_not_counted();
    test_auto_refresh_ends_after_a_surprise();
    test_auto_paused_drafter_wakes();
    test_auto_floor_arm();
    test_auto_new_request_drafts_at_once();
    test_auto_new_request_without_its_prompt();
    test_auto_new_request_of_a_drafter_that_catches_up();
    test_multi_drafts_when_it_pays();
    test_multi_falls_back_to_plain();
    test_multi_recovers();
    test_multi_hold_fix();
    test_gate_forgets_across_requests();
    test_gate_fresh_open();
    test_gate_rand_report();
    test_multi_respects_caps_and_one_stream();
    test_multi_fixed_from_two_streams();
    test_multi_fixed_few_streams_length();
    test_multi_fixed_from_one_stream();
    test_one_fixed_len_one_stream_only();
    test_multi_takes_the_users_length();
    test_tune_finds_the_best_length();
    test_tune_follows_the_text();
    test_tune_many_streams_and_off();
    test_pending_drafts_are_not_rests();
    test_new_requests_after_a_rest_draft_at_once();
    test_wp_finds_the_best_length();
    test_wp_follows_the_text();
    test_wp_guard_falls_back_to_the_floor();
    test_wp_off_keeps_the_fixed_length();
    test_wp_one_stream_keeps_its_length();
    test_accept_gate_pure();
    test_accept_gate_follows_the_text();
    test_accept_gate_guard_and_switches();
    test_wp_new_shapes_are_not_timed();
    test_wp_respects_caps();
    if (failures) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::printf("draft_policy_test: ok\n");
    return 0;
}
