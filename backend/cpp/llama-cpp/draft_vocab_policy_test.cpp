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


// ---- the first probe of a boot, replayed from recorded numbers ----------------------------------------------------
//
// On a GB10 (Qwen4 35B-A3B, drafted docs, one stream) about 4 boots in 22 had a first probe that said the full head
// was 15% to 25% faster, and then held the full head for the docs cells, 13% to 15% slower per round. The server logs
// hold the rates of those probes, not their sums, so the sums are rebuilt here: the step times come from the time
// stamps of the segment changes in one of the logs (8 steps of the shortlist 214 ms, 8 steps of the full head 266 ms,
// that is 26.8 and 33.2 ms), the drafter time from the same boots (3 drafts at 1.2 and at 2.7 ms), and the tokens per
// step from the recorded rate times the step time. The tokens per step then differ by 50% between the heads in the
// probe, against 5% over the whole run: the shortlist segments fell on the poorer part of the text.
struct head_load {
    double tokens_per_step;
    double step_us;
    double draft_us;
};

// One probe: runs the controller until the probe ends (or `limit` steps pass) with each head giving the load it is
// given; fractional tokens carry over from step to step. Returns the steps used.
static int run_probe(controller & c, const head_load & shortlist, const head_load & full, int slots = 1, int limit = 400,
                     int slots_change_at = -1, int slots_after = 1) {
    double carry[2] = { 0.0, 0.0 };
    for (int i = 0; i < limit; ++i) {
        const bool t = c.head();
        const bool was_probing = c.probing;
        const head_load & l = t ? shortlist : full;
        carry[t ? 1 : 0] += l.tokens_per_step;
        const int n = (int) carry[t ? 1 : 0];
        carry[t ? 1 : 0] -= n;
        const int sl = slots_change_at >= 0 && i >= slots_change_at ? slots_after : slots;
        c.observe(n, l.step_us, l.draft_us, sl);
        if (was_probing && !c.probing) {
            return i + 1;
        }
    }
    return limit;
}

static head_load from_rate(double tok_per_s, double step_us, double draft_us) {
    return { tok_per_s * step_us / 1e6, step_us, draft_us };
}

// A controller at the end of its warm-up, ready to start its first probe on the next step.
static controller ready() {
    controller c;
    c.pair = 4;
    for (int i = 0; i < c.first_period - 1; ++i) {
        c.observe(3, 27000.0, 3600.0, 1);
    }
    return c;
}

static void test_recorded_probes() {
    struct rec { const char * boot; double s, f; }; // the first probe of four boots: tokens per second with the shortlist and with the full head
    const rec bad[] = { { "A", 84.6, 96.2 }, { "B", 80.7, 96.7 }, { "C", 81.6, 95.1 }, { "D", 76.2, 94.8 } };
    // the steady state of the same boots, whole runs (docs, one stream): 2.84 tokens in 27.2 ms with the shortlist,
    // 2.99 tokens in 31.3 ms with the full head
    const head_load s_steady = { 2.84, 27200.0, 3600.0 }, f_steady = { 2.99, 31300.0, 8100.0 };
    for (const rec & r : bad) {
        const head_load s = from_rate(r.s, 26800.0, 3600.0), f = from_rate(r.f, 33200.0, 8100.0);
        controller old_rule = ready();
        run_probe(old_rule, s, f);
        EXPECT(!old_rule.best(), "the old rule takes the full head on the recorded probe");
        EXPECT(old_rule.rate_of(false) > old_rule.rate_of(true) * 1.10, "the recorded probe shows the full head 10% faster");

        controller c = ready();
        run_probe(c, s, f);
        EXPECT(c.full_pays(), "the probe alone still favours the full head: its tokens per step differ by 50%");
        EXPECT(c.head() && c.votes == 1 && c.probes == 1, "the new rule keeps the shortlist after the first probe and counts a vote");
        // the next probe, on other text, shows the steady state: the shortlist wins, the vote is cleared
        const int before = c.n_since;
        run_probe(c, s_steady, f_steady);
        EXPECT(before == 0, "the wait counts from the end of the probe");
        EXPECT(c.head() && c.votes == 0 && !c.retry, "the next probe keeps the shortlist and clears the vote");
        // and nothing switches afterwards
        for (int k = 0; k < 4; ++k) {
            run_probe(c, s_steady, f_steady, 1, 5000);
            EXPECT(c.head(), "the shortlist stays");
        }
    }
    // the wait between the two probes is confirm_wait steps
    {
        controller c = ready();
        run_probe(c, from_rate(76.2, 26800.0, 3600.0), from_rate(94.8, 33200.0, 8100.0));
        int steps = 0;
        while (!c.probing && steps < 1000) {
            c.observe(3, 27000.0, 3600.0, 1);
            ++steps;
        }
        EXPECT(steps == c.confirm_wait, "the confirming probe starts confirm_wait steps after the first");
    }
    // the second recorded probes of boots A and C (512 steps later, in another kind of text): 108.0 / 61.0 and
    // 150.9 / 154.5; both keep the shortlist
    {
        controller c = ready();
        run_probe(c, from_rate(84.6, 26800.0, 3600.0), from_rate(96.2, 33200.0, 8100.0));
        run_probe(c, from_rate(108.0, 26800.0, 3600.0), from_rate(61.0, 47000.0, 8100.0));
        EXPECT(c.head() && c.votes == 0, "boot A: the second recorded probe keeps the shortlist");
        controller d = ready();
        run_probe(d, from_rate(81.6, 26800.0, 3600.0), from_rate(95.1, 33200.0, 8100.0));
        run_probe(d, from_rate(150.9, 26800.0, 3600.0), from_rate(154.5, 27600.0, 8100.0));
        EXPECT(d.head() && d.votes == 0, "boot C: the second recorded probe (a 2% tie) keeps the shortlist");
    }
}

static void test_full_head_wins() {
    // text the shortlist does not cover (another language, say): the full head gives 40% more tokens per round in
    // every probe, for 4.5 ms more of drafter time per round of 27 ms
    const head_load s = { 2.0, 26800.0, 3600.0 }, f = { 2.9, 31300.0, 8100.0 };
    controller c = ready();
    run_probe(c, s, f);
    EXPECT(c.head() && c.votes == 1, "first probe: one vote, still the shortlist");
    run_probe(c, s, f);
    EXPECT(!c.head(), "second probe in a row: the full head");
    EXPECT(c.votes == 0 && c.backoff == 1, "the vote is spent and the wait is back to `period`");
    // the full head is dropped again by one probe when the text changes back
    for (int i = 0; i < c.period + 10 && !c.probing; ++i) {
        c.observe(3, 31000.0, 8100.0, 1);
    }
    run_probe(c, { 2.9, 26800.0, 3600.0 }, { 3.0, 31300.0, 8100.0 });
    EXPECT(c.head(), "one probe that favours the shortlist is enough to go back");
}

static void test_cost_rule() {
    // the shortlist steps were slowed by something else (40 ms against 26.8), the tokens per step are the same:
    // the rate of the full head looks 30% better, but its tokens per step rise by 2% against a cost of 17%
    const head_load s = { 2.84, 40000.0, 3600.0 }, f = { 2.90, 31300.0, 8100.0 };
    controller c = ready();
    run_probe(c, s, f);
    EXPECT(c.rate_of(false) > c.rate_of(true) * 1.25, "the rate rule alone would pass this probe by a wide margin");
    EXPECT(!c.full_pays(), "the cost rule: 2% more tokens do not pay for 4.5 ms of drafter time on a round of 26.8 ms");
    EXPECT(c.head() && c.votes == 0, "no vote");
    // the same probe with the gain above the cost (25% more tokens against 17%)
    controller d = ready();
    run_probe(d, { 2.84, 40000.0, 3600.0 }, { 3.55, 31300.0, 8100.0 });
    EXPECT(d.full_pays(), "the cost rule passes 25% more tokens for 17% more time");
    // no drafter time reported: the whole step time difference counts as the cost
    controller e = ready();
    run_probe(e, { 2.84, 26800.0, -1.0 }, { 3.20, 31300.0, -1.0 });
    EXPECT(!e.full_pays(), "no drafter time: 13% more tokens for 17% more time does not pay");
}

static void test_slot_change() {
    const head_load s = { 2.84, 27200.0, 3600.0 }, f = { 2.99, 31300.0, 8100.0 };
    controller c = ready();
    // the slot count goes from 4 to 3 inside the probe: the probe is dropped, with no verdict
    run_probe(c, s, f, 4, 400, 20, 3);
    EXPECT(!c.probing && c.head() && c.discards == 1 && c.retry, "a probe whose slot count changes is dropped");
    EXPECT(c.rate_of(true) == 0.0 && c.rate_of(false) == 0.0, "a dropped probe leaves no rates");
    EXPECT(c.dropped == 1 && c.probes == 0, "the drop is counted, and it is not a probe with a verdict");
    // the retry comes after confirm_wait steps
    const auto wait_for_probe = [](controller & k, int slots) {
        int n = 0;
        while (!k.probing && n < 1000) {
            k.observe(3, 27000.0, 3600.0, slots);
            ++n;
        }
        return n;
    };
    EXPECT(wait_for_probe(c, 4) == c.confirm_wait, "the next probe follows after confirm_wait steps");
    // dropped again: two probes dropped in a row
    run_probe(c, s, f, 4, 400, 20, 3);
    EXPECT(c.discards == 2 && !c.probing, "two probes dropped in a row");
    wait_for_probe(c, 4);
    // the third probe counts, whatever the slots do
    run_probe(c, s, f, 4, 400, 20, 3);
    EXPECT(!c.probing && c.discards == 0 && c.rate_of(true) > 0.0, "the third probe is used although the slots changed");
    // a constant slot count is never dropped; slot count 0 (not reported) never is either
    controller d = ready();
    run_probe(d, s, f, 4);
    EXPECT(d.discards == 0 && d.rate_of(true) > 0.0, "constant slot count: the probe counts");
    controller e = ready();
    run_probe(e, s, f, 0, 400, 20, 3);
    EXPECT(e.discards == 0 && e.rate_of(true) > 0.0, "slot count not reported: the probe counts");
}

// A boot's first probe on noisy text, old rule against new: the tokens per step of every segment of 4 steps of both
// heads move with the text (a factor between 0.3 and 1.7, which gives the old rule a false verdict on about one boot in seven), the heads are equal in tokens
// per step at the same text and the full head adds 4.5 ms of 27 ms. The old rule must switch on some boots, the new
// one on far fewer. Synthetic (a fixed generator), not a measurement.
static void test_noise() {
    int old_switch = 0, new_switch = 0;
    const int boots = 400;
    uint32_t x = 12345u;
    const auto u = [&x]() { x = x * 1103515245u + 12345u; return (double) ((x >> 8) & 0xffff) / 65536.0; };
    for (int b = 0; b < boots; ++b) {
        controller o = ready(), n = ready();
        // the same noise for both: one text factor per segment of 4 steps and probe
        double text[2][16];
        for (auto & pr : text) {
            for (double & v : pr) {
                v = 0.3 + 1.4 * u();
            }
        }
        controller * cs[2] = { &o, &n };
        for (controller * c : cs) {
            for (int pr = 0; pr < 2; ++pr) {
                int step = 0;
                double carry[2] = { 0.0, 0.0 };
                for (int i = 0; i < 400; ++i) {
                    const bool t = c->head();
                    const bool was = c->probing;
                    const int seg = std::min(step / 4, 15);
                    const double y = 2.84 * text[pr][seg] * (t ? 1.0 : 1.05);
                    carry[t ? 1 : 0] += y;
                    const int k = (int) carry[t ? 1 : 0];
                    carry[t ? 1 : 0] -= k;
                    c->observe(k, t ? 27200.0 : 31300.0, t ? 3600.0 : 8100.0, 1);
                    if (c->probing) {
                        ++step;
                    }
                    if (was && !c->probing) {
                        break;
                    }
                }
                if (c == &o) {
                    break; // the old rule decides on the first probe
                }
            }
        }
        // the old rule: the first probe's verdict; the new one: what the controller did after two probes
        old_switch += !o.best() ? 1 : 0;
        new_switch += !n.head() ? 1 : 0;
    }
    std::printf("noise: old rule %d of %d boots on the full head, new rule %d\n", old_switch, boots, new_switch);
    EXPECT(old_switch >= boots / 20, "the noise makes the old rule take the full head on a share of the boots");
    EXPECT(new_switch * 3 <= old_switch, "the new rule takes it on at most a third as many");
}

int main() {
    test_parse();
    test_sizes();
    test_shortlist();
    test_controller();
    test_paired();
    test_recorded_probes();
    test_full_head_wins();
    test_cost_rule();
    test_slot_change();
    test_noise();
    if (failures) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::puts("ok");
    return 0;
}
