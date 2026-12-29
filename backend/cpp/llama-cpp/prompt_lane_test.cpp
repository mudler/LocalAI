// SPDX-License-Identifier: MIT
#include "prompt_lane.h"

#include <cstdio>
#include <string>

static int failures = 0;
static void expect(bool cond, const char * what) {
    if (!cond) {
        std::fprintf(stderr, "FAIL: %s\n", what);
        failures++;
    }
}

using namespace prompt_lane;

static config on_cfg() {
    config c;
    c.on = true;
    return c;
}

// the defaults of the backend with paged serving: n_batch 2048, n_ubatch 512, min_step 256
static checkpoint_inputs ckpt_in(int32_t n) {
    checkpoint_inputs in;
    in.on            = true;
    in.n_prompt      = n;
    in.n_batch       = 2048;
    in.n_batch_param = 2048;
    in.n_ubatch      = 512;
    in.min_step      = 256;
    in.near_end_once = true;
    return in;
}

static request ready() {
    request r;
    r.lane_ready   = true;
    r.lane_idle    = true;
    r.n_generating = 2;
    r.n_prompt     = 16384;
    r.n_past       = 0;
    r.n_tail       = 1;
    return r;
}

int main() {
    // the switch
    expect(!parse_on(nullptr), "unset is off");
    expect(!parse_on(""), "empty is off");
    expect(!parse_on("0"), "0 is off");
    expect(!parse_on("true"), "only 1 is on");
    expect(!parse_on("10"), "10 is off");
    expect(parse_on("1"), "1 is on");

    expect(parse_min(nullptr) == default_min_tokens, "min: unset is the default");
    expect(parse_min("0") == default_min_tokens, "min: 0 is the default");
    expect(parse_min("-5") == default_min_tokens, "min: negative is the default");
    expect(parse_min("12x") == default_min_tokens, "min: junk is the default");
    expect(parse_min("256") == 256, "min: a count is taken");

    expect(parse_share(nullptr) == default_share, "share: unset is the default");
    expect(parse_share("0") == default_share, "share: 0 is the default");
    expect(parse_share("abc") == default_share, "share: junk is the default");
    expect(parse_share("0.25") == 0.25, "share: a number is taken");
    expect(parse_share("2") == 2.0, "share: 2 is taken (no pacing)");

    {
        const config c = read_config(nullptr, nullptr, nullptr);
        expect(!c.on && c.min_tokens == default_min_tokens && c.share == default_share, "read_config: defaults");
    }

    // admission
    expect(admit(on_cfg(), ready()) == verdict::LANE, "a long uncached text prompt beside decoders goes to the lane");
    {
        config c; // off
        expect(admit(c, ready()) == verdict::OFF, "switch off");
    }
    {
        request r = ready(); r.lane_ready = false;
        expect(admit(on_cfg(), r) == verdict::OFF, "no lane for this model");
    }
    {
        request r = ready(); r.n_prompt = default_min_tokens - 1;
        expect(admit(on_cfg(), r) == verdict::SHORT, "short prompt");
        expect(!is_fallback(verdict::SHORT), "a short prompt is not a fallback");
    }
    {
        request r = ready(); r.n_prompt = default_min_tokens;
        expect(admit(on_cfg(), r) == verdict::LANE, "exactly the minimum goes to the lane");
    }
    {
        request r = ready(); r.n_past = 128;
        expect(admit(on_cfg(), r) == verdict::CACHED, "a reused prefix keeps the normal path");
        expect(is_fallback(verdict::CACHED), "a reused prefix is a fallback");
    }
    {
        request r = ready(); r.n_past = r.n_prompt - 100;
        expect(admit(on_cfg(), r) == verdict::SHORT, "the part to read counts, not the prompt");
    }
    {
        request r = ready(); r.n_generating = 0;
        expect(admit(on_cfg(), r) == verdict::ALONE, "nothing decodes");
    }
    {
        request r = ready(); r.lane_idle = false;
        expect(admit(on_cfg(), r) == verdict::BUSY, "lane busy");
    }
    {
        request r = ready(); r.text_only = false;
        expect(admit(on_cfg(), r) == verdict::MEDIA, "media");
    }
    {
        request r = ready(); r.plain_task = false;
        expect(admit(on_cfg(), r) == verdict::TASK, "not a plain completion");
    }
    {
        request r = ready(); r.no_lora = false;
        expect(admit(on_cfg(), r) == verdict::LORA, "lora");
    }
    {
        request r = ready(); r.fits = false;
        expect(admit(on_cfg(), r) == verdict::NO_FIT, "context shift");
    }
    {
        config c = on_cfg(); c.min_tokens = 1;
        request r = ready(); r.n_prompt = 4; r.n_tail = 8;
        expect(admit(c, r) == verdict::SHORT, "tail longer than the prompt: nothing to read");
    }

    // read count and tail
    expect(read_count(100, 1) == 99, "read count: all but the tail");
    expect(read_count(100, 0) == 99, "read count: the last token stays");
    expect(read_count(1, 1) == 0, "read count: one token is the tail");
    expect(state_reserve_bytes(400u << 20, nullptr) == (500u << 20), "state reserve: a quarter more than the lane memory");
    expect(state_reserve_bytes((size_t) 2000 << 20, nullptr) == ((size_t) 1024 << 20), "state reserve: capped at the default");
    expect(state_reserve_bytes((size_t) 2000 << 20, "4096") == ((size_t) 2500 << 20), "state reserve: a larger cap");
    expect(state_reserve_bytes((size_t) 2000 << 20, "0") == 0, "state reserve: 0 turns it off");
    expect(state_reserve_bytes((size_t) 2000 << 20, "x") == ((size_t) 1024 << 20), "state reserve: a bad value keeps the default");
    expect(tail_tokens(false, 2048, 2048) == 1, "tail without checkpoints: the last token");
    expect(tail_tokens(true, 2048, 2048) == 4, "tail with checkpoints: the last 4 tokens");
    expect(tail_tokens(true, 2, 2048) == 2, "tail with checkpoints: capped by the step batch");
    expect(tail_tokens(true, 2048, 3) == 3, "tail with checkpoints: capped by the batch option");
    expect(std::string(reason(verdict::PLAN)).size() > 0 && is_fallback(verdict::PLAN), "PLAN is a fallback with a reason");

    // checkpoint plan: the steps and checkpoints of the normal path, worked by hand
    {
        // a model with partial rollback makes no checkpoints: plain n_batch steps
        checkpoint_inputs in = ckpt_in(5000);
        in.on = false;
        in.user_starts = { 10, 3000 };
        in.last_user = 3000;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 2048, 4096 }), "no checkpoints: n_batch steps");
        expect(p.checkpoints.empty(), "no checkpoints: none");
        const lane_part l = lane_part_of(p, 5000 - tail_tokens(false, 2048, 2048), false);
        expect(l.ok && l.chunks == p.cuts && l.checkpoints.empty(), "no checkpoints: the lane reads n_batch chunks");
    }
    {
        // one user message after a system prompt of 10 tokens, n_ubatch 512
        checkpoint_inputs in = ckpt_in(5000);
        in.user_starts = { 10 };
        in.last_user = 10;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 10, 2058, 4106, 4484, 4996 }), "one user message: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 10, 4484, 4996 }), "one user message: user start, 516 and 4 before the end");
        const lane_part l = lane_part_of(p, 4996, true);
        expect(l.ok, "one user message: the lane ends at the last checkpoint");
        expect(l.chunks == std::vector<int32_t>({ 0, 10, 2058, 4106, 4484 }), "one user message: lane chunks");
        expect(l.checkpoints == p.checkpoints, "one user message: the lane takes all three");
    }
    {
        // n_ubatch = n_batch (the default of the backend): the first near-end stop is n_batch before the end
        checkpoint_inputs in = ckpt_in(5000);
        in.n_ubatch = 2048;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 2048, 2952, 4996 }), "n_ubatch 2048: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 2952, 4996 }), "n_ubatch 2048: 2048 and 4 before the end");
    }
    {
        // several user messages, farther apart than min_step (256)
        checkpoint_inputs in = ckpt_in(6000);
        in.user_starts = { 10, 300, 3000, 4000 };
        in.last_user = 4000;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 10, 300, 2348, 3000, 4000, 5484, 5996 }), "far user messages: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 10, 300, 3000, 4000, 5484, 5996 }), "far user messages: a checkpoint at each");
    }
    {
        // user messages closer than min_step: the read stops at 1100 (the newest checkpoint is still 10 while the step
        // that ends there is built), but the checkpoint at 1100 is within min_step of the one at 1000 and is not made
        checkpoint_inputs in = ckpt_in(6000);
        in.user_starts = { 10, 1000, 1100, 4000 };
        in.last_user = 4000;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 10, 1000, 1100, 3148, 4000, 5484, 5996 }), "close user messages: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 10, 1000, 4000, 5484, 5996 }), "close user messages: min_step skips 1100");
    }
    {
        // a user message right after the first: a step stops there, no checkpoint (within min_step of 10)
        checkpoint_inputs in = ckpt_in(5000);
        in.user_starts = { 10, 200, 3000 };
        in.last_user = 3000;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 10, 200, 2248, 3000, 4484, 4996 }), "user message within min_step: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 10, 3000, 4484, 4996 }), "user message within min_step: none at 200");
    }
    {
        // the last user message starts exactly at the first near-end stop: one checkpoint there
        checkpoint_inputs in = ckpt_in(5000);
        in.user_starts = { 4484 };
        in.last_user = 4484;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 2048, 4096, 4484, 4996 }), "user start at n - 516: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 4484, 4996 }), "user start at n - 516: one checkpoint there");
    }
    {
        // the last user message starts between n - 516 and n - n_ubatch: the step from n - 516 ends at the user start,
        // more than n_ubatch before the end, so the normal path makes no checkpoint at n - 516
        checkpoint_inputs in = ckpt_in(5000);
        in.user_starts = { 4486 };
        in.last_user = 4486;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 2048, 4096, 4484, 4486, 4996 }), "user start after n - 516: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 4486, 4996 }), "user start after n - 516: none at n - 516");
    }
    {
        // the last user message starts in the last n_ubatch tokens: n - 516 and the user start both checkpoint
        checkpoint_inputs in = ckpt_in(5000);
        in.user_starts = { 4700 };
        in.last_user = 4700;
        const read_plan p = plan_read(in);
        expect(p.checkpoints == std::vector<int32_t>({ 4484, 4700, 4996 }), "user start near the end: three checkpoints");
        in.near_end_once = false;
        expect(plan_read(in).checkpoints == std::vector<int32_t>({ 4484, 4700, 4996 }), "user start near the end, no paged serving");
    }
    {
        // a user message inside the tail: the lane takes the checkpoint at n - 4, the serving context the one after it
        checkpoint_inputs in = ckpt_in(5000);
        in.user_starts = { 4998 };
        in.last_user = 4998;
        const read_plan p = plan_read(in);
        expect(p.checkpoints == std::vector<int32_t>({ 4484, 4996, 4998 }), "user start in the tail: steps");
        const lane_part l = lane_part_of(p, 4996, true);
        expect(l.ok && l.checkpoints == std::vector<int32_t>({ 4484, 4996 }), "user start in the tail: the lane stops at n - 4");
    }
    {
        // a prompt shorter than the first offset: only n - 4 (no near-end window checkpoint, paged or not)
        checkpoint_inputs in = ckpt_in(300);
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 296 }), "short prompt: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 296 }), "short prompt: 4 before the end");
        in.user_starts = { 5 };
        in.last_user = 5;
        expect(plan_read(in).checkpoints == std::vector<int32_t>({ 5, 296 }), "short prompt with a user message");
        in.near_end_once = false;
        in.user_starts.clear();
        in.last_user = -1;
        // upstream rule: the step [0, 296) ends within n_ubatch of the end, but starts at 0 (nothing to save)
        expect(plan_read(in).checkpoints == std::vector<int32_t>({ 296 }), "short prompt, no paged serving");
    }
    {
        // n_batch below 4 + n_ubatch: the first near-end stop is n_batch before the end
        checkpoint_inputs in = ckpt_in(1000);
        in.n_batch = in.n_batch_param = in.n_ubatch = 256;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 256, 512, 744, 996 }), "small batch: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 744, 996 }), "small batch: checkpoints");
    }
    {
        // the slot still holds a checkpoint: a user start within min_step of it does not stop the read
        checkpoint_inputs in = ckpt_in(5000);
        in.user_starts = { 10, 3000 };
        in.last_user = 3000;
        in.last_ckpt = 5;
        const read_plan p = plan_read(in);
        expect(p.cuts == std::vector<int32_t>({ 0, 2048, 3000, 4484, 4996 }), "held checkpoint: steps");
        expect(p.checkpoints == std::vector<int32_t>({ 3000, 4484, 4996 }), "held checkpoint: none at 10");
    }
    {
        // a lane read that does not end at a step start of the normal path keeps the normal path
        read_plan p;
        p.cuts = { 0, 2048 };
        expect(!lane_part_of(p, 3000, true).ok, "n_read off the steps: not ok with checkpoints");
        expect(lane_part_of(p, 3000, false).ok, "n_read off the steps: ok without checkpoints");
        expect(!lane_part_of(p, 0, false).ok, "nothing to read: not ok");
    }

    // pacing
    expect(median_us({}) == 0, "median of nothing");
    expect(median_us({ 5, 1, 3 }) == 3, "median of an odd count");
    expect(median_us({ 4, 1, 3, 2 }) == 2, "median of an even count");
    expect(pace_period_us({ 10000, 10000, 10000 }, 0.5) == 20000, "period: median / share");
    expect(pace_period_us({ 10000 }, 1.0) == 0, "share 1: no pacing");
    expect(pace_period_us({ 10000 }, 3.0) == 0, "share above 1: no pacing");
    expect(pace_period_us({}, 0.5) == 0, "no samples: no pacing");
    expect(pace_sleep_us(20000, 5000) == 15000, "sleep: the rest of the period");
    expect(pace_sleep_us(20000, 25000) == 0, "sleep: none when the period passed");
    expect(pace_sleep_us(0, 5000) == 0, "sleep: none without a period");
    {
        std::vector<int64_t> v;
        for (int i = 1; i <= (int) pace_window + 10; ++i) {
            pace_record(v, i);
        }
        expect(v.size() == pace_window, "record: window size");
        expect(v.front() == 11, "record: the oldest go first");
        pace_record(v, 0);
        expect(v.size() == pace_window && v.back() == (int64_t) pace_window + 10, "record: 0 is ignored");
    }

    if (failures == 0) {
        std::printf("prompt_lane_test: OK\n");
        return 0;
    }
    return 1;
}
