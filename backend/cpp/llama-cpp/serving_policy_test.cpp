// SPDX-License-Identifier: MIT

#include "serving_policy.h"

#include <cstdio>

using namespace serving_policy;

static int failures = 0;

#define EXPECT(cond, msg)                                       \
    do {                                                        \
        if (!(cond)) {                                          \
            std::fprintf(stderr, "FAIL %s:%d: %s\n", __FILE__,  \
                         __LINE__, msg);                        \
            failures++;                                         \
        }                                                       \
    } while (0)

static void test_prefill_budget() {
    // Off: the stock n_batch limit, whatever the decode load.
    EXPECT(prefill_tokens_this_step(0, 0, 2048) == 2048, "budget off must return n_batch");
    EXPECT(prefill_tokens_this_step(0, 7, 512) == 512, "budget off must ignore the decode tokens");
    EXPECT(prefill_tokens_this_step(-5, 3, 512) == 512, "a negative budget is off");

    // On: decode first, prefill gets the rest of the budget.
    EXPECT(prefill_tokens_this_step(256, 0, 2048) == 256, "no decode: the whole budget");
    EXPECT(prefill_tokens_this_step(256, 4, 2048) == 252, "four streams: budget minus four");
    EXPECT(prefill_tokens_this_step(512, 100, 2048) == 412, "budget minus decode");

    // Floor at a quarter of the budget, so a long prompt always advances.
    EXPECT(prefill_tokens_this_step(256, 250, 2048) == 64, "heavy decode: floor at budget/4");
    EXPECT(prefill_tokens_this_step(256, 1000, 2048) == 64, "decode above budget: floor at budget/4");

    // Never above n_batch, never below 1.
    EXPECT(prefill_tokens_this_step(4096, 0, 2048) == 2048, "budget above n_batch is clamped");
    EXPECT(prefill_tokens_this_step(2, 10, 2048) == 1, "tiny budget still adds one token");
    EXPECT(prefill_tokens_this_step(256, 0, 0) == 1, "degenerate n_batch still adds one token");
}

static void test_step_batch_limit() {
    EXPECT(step_batch_limit(4096, 0, 2048) == 4096, "no slot decodes: the whole chunk");
    EXPECT(step_batch_limit(4096, 1, 2048) == 2048, "one slot decodes: the batch before the chunk");
    EXPECT(step_batch_limit(4096, 7, 2048) == 2048, "seven slots decode: the same limit");
    EXPECT(step_batch_limit(4096, 3, 0) == 4096, "no cap: n_batch");
    EXPECT(step_batch_limit(2048, 3, 4096) == 2048, "never above n_batch");
    EXPECT(step_batch_limit(2048, 3, -1) == 2048, "a negative cap is off");
    // With a slot decoding, the adaptive budget sees the batch of the load before the chunk,
    // so every budget equals the one of a load without the chunk.
    for (int32_t d = 1; d <= 16; d++) {
        EXPECT(step_prefill_budget(-1, d, step_batch_limit(4096, d, 2048)) == step_prefill_budget(-1, d, 2048),
               "the capped budget equals the budget without the chunk");
    }
    EXPECT(step_prefill_budget(-1, 0, step_batch_limit(4096, 0, 2048)) == 4096, "alone, the budget is the chunk");
}

static void test_adaptive_budget() {
    EXPECT(adaptive_prefill_budget(0, 2048) == 2048, "no decoder: the whole batch");
    EXPECT(adaptive_prefill_budget(1, 2048) == 2048, "one decoder: the whole batch");
    EXPECT(adaptive_prefill_budget(2, 2048) == 1024, "two decoders");
    EXPECT(adaptive_prefill_budget(4, 2048) == 512, "four decoders");
    EXPECT(adaptive_prefill_budget(8, 2048) == 256, "eight decoders");
    EXPECT(adaptive_prefill_budget(32, 2048) == 128, "floor at 128");
    EXPECT(adaptive_prefill_budget(2, 512) == 512, "never above n_batch");
    EXPECT(adaptive_prefill_budget(64, 64) == 64, "a tiny batch caps the floor");
    for (int32_t n_batch : {64, 512, 2048, 8192}) {
        int32_t prev = adaptive_prefill_budget(0, n_batch);
        for (int32_t d = 1; d <= 128; d++) {
            const int32_t b = adaptive_prefill_budget(d, n_batch);
            EXPECT(b <= prev, "the budget never grows with more decoders");
            EXPECT(b >= 1 && b <= n_batch, "the budget stays in [1, n_batch]");
            prev = b;
        }
    }
    EXPECT(step_prefill_budget(256, 8, 2048) == 256, "an explicit budget is fixed");
    EXPECT(step_prefill_budget(0, 8, 2048) == 0, "0 is off");
    EXPECT(step_prefill_budget(prefill_budget_adaptive, 8, 2048) == 256, "adaptive follows the decoders");
}

static void test_protected_streams() {
    // No held-back prompt: every decoding stream counts, as before.
    EXPECT(protected_streams({ 10, 20, 30 }, -1) == 3, "no held-back prompt: all streams count");
    EXPECT(protected_streams({}, 100) == 0, "no stream decodes");

    // Only the streams that decoded before the oldest held-back prompt arrived.
    EXPECT(protected_streams({ 10, 20, 30 }, 25) == 2, "two streams decoded before the prompt arrived");
    EXPECT(protected_streams({ 10, 20, 30 }, 20) == 1, "a stream that starts in the same microsecond is not older");
    EXPECT(protected_streams({ 0, 50 }, 25) == 1, "an unknown start (0) counts as protected");

    // A burst of 32 equal long prompts that all arrived at t=100: the streams of
    // the burst that finished their prompts first are not protected, so the
    // rest of the burst is read in whole batches.
    std::vector<int64_t> burst;
    for (int i = 0; i < 31; i++) {
        burst.push_back(1000 + i);
    }
    const int32_t n_burst = protected_streams(burst, 100);
    EXPECT(n_burst == 0, "burst: early finishers are not protected");
    EXPECT(step_prefill_budget(prefill_budget_adaptive, n_burst, 2048) == 2048, "burst: whole batch");

    // mixed: 8 chats decoding since before a long prompt arrived keep their budget.
    const int32_t n_mixed = protected_streams({ 1, 2, 3, 4, 5, 6, 7, 8 }, 100);
    EXPECT(n_mixed == 8, "chats decoding before the long prompt are protected");
    EXPECT(step_prefill_budget(prefill_budget_adaptive, n_mixed, 2048) == 256, "mixed: the budget of 8 streams");

    // A burst of long prompts while old chats decode: the old chats still count,
    // the burst's own streams do not.
    std::vector<int64_t> both = { 1, 2, 3, 4 };
    for (int i = 0; i < 12; i++) {
        both.push_back(500 + i);
    }
    EXPECT(protected_streams(both, 100) == 4, "a burst over old chats protects the old chats only");

    // Starvation: a long prompt next to 32 old streams still advances (floor 128).
    std::vector<int64_t> many(32, 1);
    const int32_t n_many = protected_streams(many, 100);
    EXPECT(n_many == 32, "32 old streams");
    EXPECT(prefill_tokens_this_step(step_prefill_budget(prefill_budget_adaptive, n_many, 2048), 32, 2048) == 96,
           "32 old streams: the long prompt still gets 96 tokens");

    // A fixed budget ignores the count.
    EXPECT(step_prefill_budget(256, protected_streams(burst, 100), 2048) == 256, "a fixed budget stays fixed");
}

static void test_near_end_checkpoint() {
    const int32_t ub = 2048, nb = 2048;
    // Whole-batch steps of a 4096-token prompt split at min(n_batch, 4 + n_ubatch)
    // and 4 tokens before the end: 0..2048, 2048..4092, 4092..4096. Upstream
    // makes a checkpoint at 2048 and at 4092: both are kept.
    EXPECT(near_end_checkpoint(4096, 2048, -1, ub, nb), "first step in the window");
    EXPECT(near_end_checkpoint(4096, 4092, 2048, ub, nb), "the step 4 tokens before the end");

    // Small steps through the window: only the first one and the last one.
    int n_ckpt = -1, n_made = 0;
    for (int64_t start = 2048; start < 4092; start += 175) {
        if (near_end_checkpoint(4096, start, n_ckpt, ub, nb)) {
            n_ckpt = (int) start;
            n_made++;
        }
    }
    EXPECT(n_made == 1, "small steps: one checkpoint inside the window");
    EXPECT(near_end_checkpoint(4096, 4092, n_ckpt, ub, nb), "small steps: the end checkpoint stays");

    // A checkpoint of this request before the window does not count.
    EXPECT(near_end_checkpoint(8192, 6144, 1000, ub, nb), "an earlier checkpoint is outside the window");
    EXPECT(!near_end_checkpoint(8192, 6400, 6144, ub, nb), "a checkpoint at the window start counts");
    // n_ubatch below n_batch: the window starts 4 + n_ubatch tokens before the end.
    EXPECT(near_end_checkpoint(4096, 3580, -1, 512, 2048), "ubatch 512: window start");
    EXPECT(!near_end_checkpoint(4096, 3800, 3580, 512, 2048), "ubatch 512: no second one in the window");

    // A cached prefix that starts inside the window (the next turn of a chat):
    // no checkpoint of this request yet, so the step makes one, as upstream.
    EXPECT(near_end_checkpoint(4096, 3500, -1, ub, nb), "a prefix hit inside the window");
    EXPECT(near_end_checkpoint(4096, 4094, 3500, ub, nb), "within the last 4 tokens: always");

    // A small n_batch shrinks both offsets, as upstream's min(n_batch, offset).
    EXPECT(near_end_checkpoint(1000, 990, -1, 512, 2), "n_batch 2: the end offset is 2");
    EXPECT(!near_end_checkpoint(1000, 994, 992, 512, 8), "n_batch 8: window of 8, one checkpoint in it already");
}

static void test_effective_reserve() {
    EXPECT(effective_reserve(256, -1) == 256, "unlimited output keeps the reserve");
    EXPECT(effective_reserve(256, 200) == 200, "reserve is capped at n_predict");
    EXPECT(effective_reserve(256, 1000) == 256, "large n_predict keeps the reserve");
    EXPECT(effective_reserve(0, 200) == 0, "reserve off");
    EXPECT(effective_reserve(-1, 200) == 0, "negative reserve is off");
    EXPECT(effective_reserve(256, 0) == 0, "n_predict 0 needs no output cells");
}

static void test_admit() {
    pool_view v;
    v.n_pool = 2048;

    // Alone: always admitted, even when it does not fit.
    EXPECT(admit(v, 100) == admit_result::ADMIT, "alone and fits");
    EXPECT(admit(v, 5000) == admit_result::ADMIT, "alone and too large: the context checks reject it later");
    v.idle_cells = true;
    v.n_used = 1500;
    EXPECT(admit(v, 804) == admit_result::PURGE_IDLE, "alone but idle cells in the way: purge first");
    EXPECT(admit(v, 100) == admit_result::ADMIT, "alone, fits next to the idle cells");
    v.idle_cells = false;
    EXPECT(admit(v, 804) == admit_result::ADMIT, "alone, nothing left to purge: admit");

    // The overcommit trace: 604-token prompts, 200 output, pool 2048.
    v = pool_view{};
    v.n_pool   = 2048;
    v.n_active = 1;
    v.n_used   = 604;
    v.n_pending = slot_claim(0, 200, 0);
    EXPECT(admit(v, 804) == admit_result::ADMIT, "second request fits");
    v.n_active = 2;
    v.n_used   = 1208;
    v.n_pending = 2 * slot_claim(0, 200, 0);
    EXPECT(admit(v, 804) == admit_result::WAIT, "third request must wait");
    v.idle_cells = true;
    EXPECT(admit(v, 804) == admit_result::PURGE_IDLE, "idle cells are purged before waiting");

    // Pending prompt of another slot counts against the pool.
    v = pool_view{};
    v.n_pool    = 2048;
    v.n_active  = 1;
    v.n_used    = 100;
    v.n_pending = 1500;
    EXPECT(admit(v, 500) == admit_result::WAIT, "the rest of another prompt is reserved");

    // First come, first served.
    v = pool_view{};
    v.n_pool        = 2048;
    v.n_active      = 1;
    v.older_waiting = true;
    EXPECT(admit(v, 10) == admit_result::WAIT, "an older waiting request goes first");
    v.n_active = 0;
    EXPECT(admit(v, 10) == admit_result::WAIT, "older waiting request goes first even on an empty pool");
}

static void test_claim() {
    EXPECT(slot_claim(700, 256, 0) == 956, "prompt left plus the whole reserve");
    EXPECT(slot_claim(0, 256, 100) == 156, "the generated part of the reserve is in use already");
    EXPECT(slot_claim(0, 256, 300) == 0, "past the reserve: nothing claimed");
    EXPECT(slot_claim(-4, 0, 0) == 0, "never negative");
}

static void test_demand() {
    EXPECT(slot_demand(true, 0, 0) == 1, "plain decode needs one cell");
    EXPECT(slot_demand(true, 3, 0) == 4, "decode with drafts");
    EXPECT(slot_demand(true, -1, 0) == 1, "negative draft is ignored");
    EXPECT(slot_demand(false, 0, 700) == 700, "prefill needs the rest of the prompt");
    EXPECT(slot_demand(false, 0, -3) == 0, "nothing left");
    EXPECT(!pool_short(2048, 2000, 48), "exactly full is not short");
    EXPECT(pool_short(2048, 2000, 49), "one over is short");
}

static void test_pick_victim() {
    std::vector<victim_candidate> c;
    EXPECT(pick_victim(c) == -1, "no candidates");
    c.push_back({0, 10, true});
    EXPECT(pick_victim(c) == -1, "the only running slot is never preempted");
    c.push_back({1, 12, true});
    c.push_back({2, 11, true});
    EXPECT(pick_victim(c) == 1, "youngest resumable");

    // A younger non-resumable slot is not chosen while a resumable one exists.
    c.push_back({3, 20, false});
    EXPECT(pick_victim(c) == 1, "resumable preferred over younger non-resumable");

    // Last resort: only non-resumable slots.
    std::vector<victim_candidate> nr = {{0, 5, false}, {1, 9, false}, {2, 7, false}};
    EXPECT(pick_victim(nr) == 1, "youngest non-resumable as last resort");

    // One resumable, one not: the resumable one, even if older.
    std::vector<victim_candidate> mix = {{0, 1, true}, {1, 2, false}};
    EXPECT(pick_victim(mix) == 0, "old resumable before young non-resumable");
}

static void test_resolve_paged() {
    auto c = resolve_paged(std::nullopt, true, false, true);
    EXPECT(c.on && c.info.empty() && c.error.empty(), "on by default");
    c = resolve_paged(false, true, false, true);
    EXPECT(!c.on && c.info.empty() && c.error.empty(), "paged_kv:false turns it off quietly");
    c = resolve_paged(true, true, false, true);
    EXPECT(c.on, "explicit paged_kv:true");

    // Defaults step aside for a model that cannot run paged, with one info line.
    c = resolve_paged(std::nullopt, false, false, true);
    EXPECT(!c.on && c.error.empty() && c.info.find("kv_unified:false") != std::string::npos, "kv_unified:false turns the default off");
    c = resolve_paged(std::nullopt, true, true, true);
    EXPECT(!c.on && c.error.empty() && c.info.find("context_shift") != std::string::npos, "context_shift turns the default off");
    c = resolve_paged(std::nullopt, true, false, false);
    EXPECT(!c.on && c.error.empty() && c.info.find("cont_batching:false") != std::string::npos, "cont_batching:false turns the default off");

    // An explicit paged_kv:true with a conflicting option fails the load.
    c = resolve_paged(true, false, false, true);
    EXPECT(!c.on && c.error.find("kv_unified:false") != std::string::npos, "explicit paged_kv with kv_unified:false is an error");
    c = resolve_paged(true, true, true, true);
    EXPECT(!c.on && c.error.find("context_shift") != std::string::npos, "explicit paged_kv with context_shift is an error");
    c = resolve_paged(true, true, false, false);
    EXPECT(!c.on && c.error.find("cont_batching:false") != std::string::npos, "explicit paged_kv with cont_batching:false is an error");
    // paged_kv:false with a conflict: nothing to say.
    c = resolve_paged(false, false, true, false);
    EXPECT(!c.on && c.info.empty() && c.error.empty(), "off and conflicting: quiet");

    EXPECT(paged_default_parallel == 8, "paged serving defaults to 8 slots");
}

static void test_resolve_prefill_budget() {
    // Paging off: no budget unless the model sets one, as in upstream.
    EXPECT(resolve_prefill_budget(std::nullopt, false) == 0, "paging off: budget off by default");
    EXPECT(resolve_prefill_budget(256, false) == 256, "paging off: an explicit budget is kept");
    EXPECT(resolve_prefill_budget(prefill_budget_adaptive, false) == prefill_budget_adaptive, "paging off: explicit auto is kept");
    // Paging on: the paged default, adaptive unless switched back to a fixed value.
    EXPECT(resolve_prefill_budget(std::nullopt, true) == default_prefill_budget_paged, "paging on: the paged default");
    EXPECT(default_prefill_budget_paged == prefill_budget_adaptive, "the paged default is adaptive");
    EXPECT(resolve_prefill_budget(256, true) == 256, "paging on: an explicit budget is kept");
    EXPECT(resolve_prefill_budget(0, true) == 0, "paging on: an explicit 0 turns it off");

    // The prompt-fill limit of one step, as the server loop computes it.
    auto fill_limit = [](int32_t option, int32_t n_generating, int32_t n_in_batch, int32_t n_batch, int64_t n_prompt) {
        const int32_t budget = step_prefill_budget(option, n_generating, n_batch);
        const int32_t n_fill_max = budget <= 0 ? n_batch :
            std::min(n_batch, n_in_batch + prefill_tokens_this_step(budget, n_in_batch, n_batch));
        return budget_applies(n_prompt, default_prefill_long) ? n_fill_max : n_batch;
    };
    // The adaptive budget (the paged default, pinned above).
    const int32_t paged_default = prefill_budget_adaptive;
    const int32_t off_default   = resolve_prefill_budget(std::nullopt, false);
    for (int32_t n_batch : {512, 2048}) {
        // One long prompt alone, or next to one decoding stream: the whole batch.
        EXPECT(fill_limit(paged_default, 0, 0, n_batch, 65536) == n_batch, "adaptive, no decoder: the whole batch");
        EXPECT(fill_limit(paged_default, 1, 1, n_batch, 65536) == n_batch, "adaptive, one decoder: the whole batch");
        EXPECT(fill_limit(off_default, 8, 8, n_batch, 65536) == n_batch, "paging off: the whole batch whatever the load");
        // A short prompt is read whole under load.
        EXPECT(fill_limit(paged_default, 8, 8, n_batch, 400) == n_batch, "adaptive: a short prompt is not held back");
    }
    // Under load the step shrinks: 2048 / n_decoding, never below 128.
    EXPECT(fill_limit(paged_default, 2, 2, 2048, 65536) == 1024, "two decoders: half of 2048");
    EXPECT(fill_limit(paged_default, 8, 8, 2048, 65536) == 256, "eight decoders: 256");
    EXPECT(fill_limit(paged_default, 32, 32, 2048, 65536) == 128, "32 decoders: floor at 128");
    EXPECT(fill_limit(paged_default, 4, 4, 512, 65536) == 512, "four decoders: 2048/4 is the whole of a 512 batch");
}

static void test_unique_cells() {
    EXPECT(unique_cells({}) == 0, "empty");
    EXPECT(unique_cells({{100}, {50}}) == 150, "no sharing");
    // A child copied 80 cells of its parent's prompt, then added 20 of its own.
    EXPECT(unique_cells({{80}, {100, 0, 80}}) == 100, "shared prefix counted once");
    // Two children of the same parent.
    EXPECT(unique_cells({{80}, {100, 0, 80}, {90, 0, 80}}) == 110, "two children");
    // The parent was cleared (preempted, released): the child owns the cells now.
    EXPECT(unique_cells({{0}, {100, 0, 80}}) == 100, "source gone");
    // The parent kept only part of the prefix.
    EXPECT(unique_cells({{30}, {100, 0, 80}}) == 100, "source shrank");
    EXPECT(unique_cells({{50, 0, 50}}) == 50, "a slot never shares with itself");
    EXPECT(unique_cells({{50, 7, 50}}) == 50, "out of range source is ignored");
}

static void test_preemption_cap() {
    // The youngest request has been preempted twice: the next youngest goes instead.
    std::vector<victim_candidate> c = {{0, 1, true, 0}, {1, 2, true, 0}, {2, 3, true, paged_max_preemptions}};
    EXPECT(pick_victim(c) == 1, "a request at the cap is skipped");
    // All at the cap: still preempt rather than fail a request.
    c = {{0, 1, true, 2}, {1, 2, true, 2}};
    EXPECT(pick_victim(c) == 1, "cap gives way when every slot reached it");
    // A capped resumable slot still goes before a non-resumable one.
    c = {{0, 1, true, 2}, {1, 9, false, 0}};
    EXPECT(pick_victim(c) == 0, "capped resumable before non-resumable");
}

static void test_victim_cells() {
    // the fewest cells go first: they are the cheapest to recompute
    std::vector<victim_candidate> c = {{0, 1, true, 0, 300}, {1, 2, true, 0, 900}, {2, 3, true, 0, 500}};
    EXPECT(pick_victim(c) == 0, "fewest cells, even when older");
    c = {{0, 1, true, 0, 400}, {1, 5, true, 0, 400}, {2, 3, true, 0, 400}};
    EXPECT(pick_victim(c) == 1, "equal cells: the youngest");
    c = {{0, 1, true, paged_max_preemptions, 10}, {1, 2, true, 0, 900}};
    EXPECT(pick_victim(c) == 1, "the cap still comes before the cell count");
    c = {{0, 1, false, 0, 10}, {1, 2, true, 0, 900}};
    EXPECT(pick_victim(c) == 1, "resumable before non-resumable, whatever the cells");
}

static void test_resume_need() {
    EXPECT(resume_need(700, 64) == 700 + 256, "small reserve: at least 256 extra");
    EXPECT(resume_need(700, 256) == 700 + 512, "twice the reserve");
    EXPECT(resume_need(700, 0) == 700 + 256, "no reserve: still 256");
    EXPECT(resume_need(700, 64) > slot_claim(700, 64, 0), "more room than a first admission");
}

static void test_stash_fits() {
    const uint64_t mib = 1024 * 1024;
    EXPECT(stash_fits(0, 100 * mib, 8192), "fits an empty stash");
    EXPECT(stash_fits(8000 * mib, 192 * mib, 8192), "fits up to the cap");
    EXPECT(!stash_fits(8000 * mib, 193 * mib, 8192), "not over the cap");
    EXPECT(!stash_fits(0, 1, 0), "cache_ram 0 turns the stash off");
    EXPECT(stash_fits(1ull << 40, 1ull << 40, -1), "cache_ram -1 has no limit");
}

static void test_budget_long() {
    EXPECT(budget_applies(5000, default_prefill_long), "a long prompt is held back by the budget");
    EXPECT(!budget_applies(400, default_prefill_long), "a short prompt of a burst is read whole");
    EXPECT(!budget_applies(1024, 1024), "up to the threshold is short");
    EXPECT(budget_applies(1025, 1024), "above it is long");
    EXPECT(budget_applies(10, 0), "prefill_long 0 holds back every prompt");
}

static void test_readmission() {
    // A preempted request (old task id) waits: newer requests stay behind it.
    pool_view v;
    v.n_pool        = 2048;
    v.n_active      = 2;
    v.n_used        = 400;
    v.older_waiting = true;
    EXPECT(admit(v, 10) == admit_result::WAIT, "new arrivals wait behind a preempted request");
    // The preempted request itself: it already generated past its reserve, so it
    // needs only the cells of its tokens.
    EXPECT(slot_claim(700, 256, 300) == 700, "a running request claims no reserve it has used up");
    EXPECT(slot_claim(700, 256, 100) == 856, "and the rest of its reserve otherwise");
}

static void test_attach() {
    EXPECT(!should_attach(0, paged_min_attach - 1), "too short to attach");
    EXPECT(should_attach(0, paged_min_attach), "long enough");
    EXPECT(!should_attach(600, 600), "no gain over the own cache");
    EXPECT(should_attach(300, 600), "longer than the own cache");
}

static void test_spec_pause() {
    EXPECT(!spec_paused(false, 100, 0), "0 never pauses");
    EXPECT(!spec_paused(false, 4, 4), "at the limit: still drafting");
    EXPECT(spec_paused(false, 5, 4), "above the limit: paused");
    EXPECT(spec_paused(true, 4, 4), "hysteresis: stays paused at the limit");
    EXPECT(!spec_paused(true, 3, 4), "resumes one below the limit");
    EXPECT(spec_paused(true, 13, 16) && spec_paused(true, 13, 16), "16: stays paused down to 13");
    EXPECT(!spec_paused(true, 12, 16), "16: resumes at 12");
    EXPECT(spec_paused(true, 2, 1) && !spec_paused(true, 1, 1), "1: resumes at one stream, not only when idle");
    // no flapping: a count that moves by one around the limit does not flip it
    bool p = false;
    int flips = 0;
    for (int k = 0; k < 20; k++) {
        const bool q = spec_paused(p, (k % 2) ? 8 : 9, 8);
        flips += q != p;
        p = q;
    }
    EXPECT(flips == 1, "one flip for a count hovering at the limit");
}

static void test_spec_adaptive_default() {
    using k = drafter_kind;
    EXPECT(resolve_spec_adaptive(std::nullopt, std::nullopt, {k::draft_model}), "draft model: on");
    EXPECT(!resolve_spec_adaptive(std::nullopt, std::nullopt, {k::ngram}), "n-gram: off");
    EXPECT(!resolve_spec_adaptive(std::nullopt, std::nullopt, {k::other}), "MTP, DFlash, DSpark: off");
    EXPECT(!resolve_spec_adaptive(std::nullopt, std::nullopt, {}), "no drafter: off");
    EXPECT(resolve_spec_adaptive(std::nullopt, std::nullopt, {k::draft_model, k::ngram}), "draft model and n-gram: on");
    EXPECT(!resolve_spec_adaptive(std::nullopt, std::nullopt, {k::draft_model, k::other}), "draft model and unmeasured: off");
    EXPECT(!resolve_spec_adaptive(false, std::nullopt, {k::draft_model}), "explicit false wins over a draft model");
    EXPECT(resolve_spec_adaptive(true, std::nullopt, {k::ngram}), "explicit true wins over n-gram");
    EXPECT(resolve_spec_adaptive(true, false, {}), "the option wins over the flag");
    EXPECT(!resolve_spec_adaptive(std::nullopt, false, {k::draft_model}), "the flag wins over the default");
    EXPECT(resolve_spec_adaptive(std::nullopt, true, {k::other}), "the flag turns it on for any drafter");
}

static void test_spec_mode() {
    using k = drafter_kind;
    using m = spec_mode;
    const std::nullopt_t no = std::nullopt;
    EXPECT(resolve_spec_mode(no, no, no, true, {k::other}) == m::automatic, "default: automatic for MTP");
    EXPECT(resolve_spec_mode(no, no, no, true, {k::ngram}) == m::automatic, "default: automatic for n-gram");
    EXPECT(resolve_spec_mode(no, no, no, true, {k::draft_model}) == m::automatic, "default: automatic for a draft model");
    EXPECT(resolve_spec_mode(no, no, no, false, {k::draft_model}) == m::adaptive, "no auto in the build: old default");
    EXPECT(resolve_spec_mode(no, no, no, false, {k::other}) == m::fixed, "no auto in the build: MTP fixed");
    EXPECT(resolve_spec_mode(m::fixed, true, m::automatic, true, {}) == m::fixed, "spec_mode wins");
    EXPECT(resolve_spec_mode(m::off, no, no, true, {k::other}) == m::off, "off is kept");
    EXPECT(resolve_spec_mode(no, true, m::fixed, true, {}) == m::adaptive, "spec_adaptive:true wins over a flag");
    EXPECT(resolve_spec_mode(no, false, no, true, {}) == m::fixed, "spec_adaptive:false is fixed");
    EXPECT(resolve_spec_mode(no, no, m::fixed, true, {}) == m::fixed, "a flag wins over the default");
    EXPECT(resolve_spec_mode(m::automatic, no, no, false, {}) == m::adaptive, "auto without the build falls back");
    EXPECT(resolve_spec_mode(no, no, no, true, {k::draft_model}, true) == m::fixed, "device default: fixed");
    EXPECT(resolve_spec_mode(m::automatic, no, no, true, {k::draft_model}, true) == m::automatic, "spec_mode wins over the device");
    EXPECT(resolve_spec_mode(no, no, m::automatic, true, {k::draft_model}, true) == m::automatic, "a flag wins over the device");
    EXPECT(resolve_spec_mode(no, true, no, true, {k::draft_model}, true) == m::adaptive, "spec_adaptive wins over the device");
    EXPECT(device_fixed_draft(true, true, {k::draft_model}), "Thor, a draft model: fixed");
    EXPECT(!device_fixed_draft(false, true, {k::draft_model}), "not Thor: automatic");
    EXPECT(!device_fixed_draft(true, false, {k::draft_model}), "Thor, EAGLE3: automatic");
    EXPECT(!device_fixed_draft(true, true, {k::mtp}), "Thor, MTP: automatic");
    EXPECT(!device_fixed_draft(true, true, {k::draft_model, k::ngram}), "Thor, a draft model and n-gram: automatic");
    EXPECT(!device_fixed_draft(true, true, {}), "Thor, no drafter: automatic");
    // The fixed MTP default: a load whose drafters are all the MTP head, on GB10 or when the variable says so
    using d = mtp_draft;
    EXPECT(mtp_draft_default(no, true, {k::mtp}) == d::fixed_many, "GB10 or Thor, MTP: fixed from two streams, controller at one");
    EXPECT(mtp_draft_default(no, false, {k::mtp}) == d::controller, "another device, MTP: automatic");
    EXPECT(mtp_draft_default(true, false, {k::mtp}) == d::fixed, "LLAMA_LOCALAI_MTP_FIXED=1 forces fixed at every stream count on any device");
    EXPECT(mtp_draft_default(false, true, {k::mtp}) == d::controller, "LLAMA_LOCALAI_MTP_FIXED=0 keeps the controller on GB10");
    EXPECT(mtp_draft_default(true, true, {k::block}) == d::controller && mtp_draft_default(true, true, {k::draft_model}) == d::controller &&
           mtp_draft_default(true, true, {k::ngram}) == d::controller && mtp_draft_default(true, true, {k::other}) == d::controller, "only MTP");
    EXPECT(mtp_draft_default(true, true, {k::mtp, k::ngram}) == d::controller && mtp_draft_default(true, true, {k::mtp, k::block}) == d::controller,
           "MTP chained with another drafter keeps automatic mode");
    EXPECT(mtp_draft_default(true, true, {}) == d::controller, "no drafter, nothing to fix");
    EXPECT(mtp_fixed_n_max == 2, "the fixed MTP length");
    EXPECT(parse_mtp_fixed_env("1") == true && parse_mtp_fixed_env("on") == true && parse_mtp_fixed_env("true") == true, "env on");
    EXPECT(parse_mtp_fixed_env("0") == false && parse_mtp_fixed_env("off") == false && parse_mtp_fixed_env("false") == false, "env off");
    EXPECT(!parse_mtp_fixed_env(nullptr) && !parse_mtp_fixed_env("") && !parse_mtp_fixed_env("auto"), "env unset or unknown: the device decides");
    EXPECT(resolve_spec_mode(no, no, no, true, {k::mtp}, true) == m::fixed, "the forced fixed MTP policy resolves to fixed");
    EXPECT(resolve_spec_mode(no, no, no, true, {k::mtp}, false) == m::automatic, "the default (fixed from two streams) stays in automatic mode");
    EXPECT(resolve_spec_mode(m::automatic, no, no, true, {k::mtp}, true) == m::automatic, "spec_mode:auto restores the controller");
    EXPECT(resolve_spec_mode(no, no, m::automatic, true, {k::mtp}, true) == m::automatic, "--spec-auto restores the controller");
    EXPECT(parse_spec_mode("auto") == m::automatic && parse_spec_mode("automatic") == m::automatic, "parse auto");
    EXPECT(parse_spec_mode("off") == m::off && parse_spec_mode("none") == m::off, "parse off");
    EXPECT(parse_spec_mode("fixed") == m::fixed && parse_spec_mode("adaptive") == m::adaptive, "parse fixed, adaptive");
    EXPECT(!parse_spec_mode("fast"), "parse rejects unknown values");
    EXPECT(std::string(spec_mode_name(m::automatic)) == "auto", "name");
    EXPECT(!resolve_spec_adaptive(no, no, {k::mtp}) && !resolve_spec_adaptive(no, no, {k::draft_model, k::block}),
           "MTP and block drafters count as not measured for spec_adaptive");
    EXPECT(auto_draft_ceiling({k::mtp}).n_max == 6 && auto_draft_ceiling({k::mtp}).p_min == 0.75f, "MTP ceiling");
    EXPECT(auto_draft_ceiling({k::mtp}, 16).n_max == 16 && auto_draft_ceiling({k::mtp}, 16).p_min == 0.75f, "wide MTP ceiling");
    EXPECT(auto_draft_ceiling({k::draft_model}, 4).n_max == 16, "the MTP ceiling does not touch a draft model");
    EXPECT(!parse_mtp_ceiling_env(nullptr) && !parse_mtp_ceiling_env(""), "no MTP ceiling value");
    EXPECT(parse_mtp_ceiling_env("16") == 16 && parse_mtp_ceiling_env("1") == 1 && parse_mtp_ceiling_env("32") == 32,
           "MTP ceiling values");
    EXPECT(!parse_mtp_ceiling_env("0") && !parse_mtp_ceiling_env("33") && !parse_mtp_ceiling_env("16x") &&
           !parse_mtp_ceiling_env("wide"), "MTP ceiling rejects other values");
    EXPECT(parse_mtp_wide_env("1") && !parse_mtp_wide_env("0") && !parse_mtp_wide_env(nullptr) && !parse_mtp_wide_env("") &&
           !parse_mtp_wide_env("true") && !parse_mtp_wide_env("11"), "only 1 turns the wide MTP drafts on");
    EXPECT(mtp_auto_ceiling(std::nullopt, false) == 6 && mtp_auto_ceiling(std::nullopt, true) == 16, "the ceiling follows wide");
    EXPECT(mtp_auto_ceiling(8, true) == 8 && mtp_auto_ceiling(12, false) == 12, "a ceiling value wins over wide");
    EXPECT(auto_draft_ceiling({k::mtp}).max_streams == 0, "MTP is not paused: the policy guards many streams itself");
    EXPECT(auto_draft_ceiling({k::draft_model}).max_streams == 0, "a draft model is never paused by default");
    EXPECT(auto_keeps_mtp_pause({k::mtp}, true, 0.75f), "a model p_min above 0 keeps MTP at one stream");
    EXPECT(!auto_keeps_mtp_pause({k::mtp}, false, 0.75f), "Automatic's own p_min does not");
    EXPECT(!auto_keeps_mtp_pause({k::mtp}, true, 0.0f), "p_min 0 does not");
    EXPECT(!auto_keeps_mtp_pause({k::block}, true, 0.75f), "only MTP");
    EXPECT(auto_mtp_pause_streams({k::mtp}, true) == 2, "MTP on Strix Halo with Vulkan pauses above two streams");
    EXPECT(auto_mtp_pause_streams({k::mtp, k::ngram}, true) == 2, "chained with another drafter");
    EXPECT(auto_mtp_pause_streams({k::mtp}, false) == 0, "other devices keep the many-stream guard");
    EXPECT(auto_mtp_pause_streams({k::block}, true) == 0, "only MTP");
    EXPECT(auto_mtp_pause_streams({k::draft_model}, true) == 0, "a draft model is not paused");
    EXPECT(auto_mtp_pause_streams({}, true) == 0, "no drafter, nothing to pause");
    EXPECT(auto_draft_ceiling({k::block}).n_max == 16 && auto_draft_ceiling({k::block}).p_min < 0, "block ceiling");
    EXPECT(auto_draft_ceiling({k::ngram}).n_max == 0, "n-gram keeps its own limits");
    EXPECT(auto_draft_ceiling({k::draft_model, k::ngram}).n_max == 16, "chained: the draft model sets it");
}

static void test_order() {
    order_params p;
    wait_key a, b;
    a.id = 1; b.id = 2;
    EXPECT(goes_before(a, b, p) && !goes_before(b, a, p), "same class and size: arrival");
    b.klass = class_interactive;
    EXPECT(goes_before(b, a, p), "interactive before default");
    a.klass = class_batch; b.klass = 0;
    EXPECT(goes_before(b, a, p), "default before batch");
    a.t_wait_us = 25 * 1000000;
    EXPECT(effective_class(a, p) == 0, "a batch request ages into default after aging_us");
    EXPECT(goes_before(a, b, p), "then it goes by arrival");
    // fewest uncached first, within a class
    wait_key c, d;
    c.id = 1; c.n_uncached = 3000;
    d.id = 2; d.n_uncached = 100;
    EXPECT(goes_before(d, c, p), "a cached or short prompt overtakes a long one");
    p.by_cache = false;
    EXPECT(goes_before(c, d, p), "without cache order: arrival");
    p.by_cache = true;
    c.n_overtaken = p.max_overtake;
    EXPECT(goes_before(c, d, p), "overtaken too often: served by arrival");
    c.n_overtaken = 0; c.t_wait_us = p.max_wait_us;
    EXPECT(goes_before(c, d, p), "waited too long: served by arrival");
    c.t_wait_us = 0; c.preempted = true;
    EXPECT(goes_before(c, d, p), "preempted requests are not pushed back again");
    EXPECT(effective_class({class_interactive, 0, 999999999}, p) == class_interactive, "class is capped");
}

static void test_prefill_cap() {
    EXPECT(request_prefill_cap(512, 1, 2048) == 2048, "alone: the whole step");
    EXPECT(request_prefill_cap(512, 3, 2048) == 512, "shared: capped");
    EXPECT(request_prefill_cap(512, 3, 256) == 256, "never above the step");
    EXPECT(request_prefill_cap(0, 3, 2048) == 2048, "0 is off");
}

static void test_idle_trim() {
    EXPECT(idle_trim(800, 100, true) == paged_min_trim, "trim at least paged_min_trim, from the tail");
    EXPECT(idle_trim(800, 300, true) == 300, "trim only what is needed above that");
    EXPECT(idle_trim(100, 1, true) == 100, "a short slot is cleared");
    EXPECT(idle_trim(800, 1000, true) == 800, "at most the whole slot");
    EXPECT(idle_trim(800, 100, false) == 800, "no partial removal: the whole slot");
    EXPECT(idle_trim(0, 100, true) == 0, "nothing to trim");
}

int main() {
    test_prefill_budget();
    test_step_batch_limit();
    test_adaptive_budget();
    test_protected_streams();
    test_near_end_checkpoint();
    test_effective_reserve();
    test_admit();
    test_claim();
    test_demand();
    test_pick_victim();
    test_resolve_paged();
    test_resolve_prefill_budget();
    test_unique_cells();
    test_preemption_cap();
    test_readmission();
    test_victim_cells();
    test_stash_fits();
    test_budget_long();
    test_resume_need();
    test_attach();
    test_spec_pause();
    test_spec_adaptive_default();
    test_spec_mode();
    test_order();
    test_prefill_cap();
    test_idle_trim();
    if (failures > 0) {
        std::fprintf(stderr, "%d serving policy check(s) failed\n", failures);
        return 1;
    }
    std::printf("serving policy: all checks passed\n");
    return 0;
}
