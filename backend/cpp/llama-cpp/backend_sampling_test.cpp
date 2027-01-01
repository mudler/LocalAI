#include "backend_sampling.h"

#include <cstdio>

using namespace llama_grpc;

static int failures = 0;

static void check(bool ok, const char * what) {
    if (!ok) {
        std::fprintf(stderr, "FAIL: %s\n", what);
        failures++;
    }
}

int main() {
    // Parsing: on/off/auto, with the boolean spellings a UI toggle writes.
    for (const char * v : {"on", "true", "1", "yes", "enabled", "ON", "True"}) {
        check(parse_backend_sampling_mode(v) == backend_sampling_mode::on, v);
    }
    for (const char * v : {"off", "false", "0", "no", "disabled", "OFF"}) {
        check(parse_backend_sampling_mode(v) == backend_sampling_mode::off, v);
    }
    check(parse_backend_sampling_mode("auto") == backend_sampling_mode::automatic, "auto");
    check(parse_backend_sampling_mode("AUTO") == backend_sampling_mode::automatic, "AUTO");
    check(!parse_backend_sampling_mode("").has_value(), "empty is unknown");
    check(!parse_backend_sampling_mode("gpu").has_value(), "gpu is unknown");

    backend_sampling_model gpu;
    gpu.gpu_offload = true;
    const backend_sampling_request plain;

    // The rule: on only with GPU offload, no tensor split, a plain request, and
    // enough requests running.
    check(gpu.min_slots == 16, "default threshold 16");
    check(use_backend_sampling(gpu, plain, 16), "16 slots on a GPU");
    check(use_backend_sampling(gpu, plain, 32), "32 slots on a GPU");
    check(!use_backend_sampling(gpu, plain, 15), "below the default threshold");
    check(!use_backend_sampling(gpu, plain, 8), "8 slots: no gain measured");
    check(!use_backend_sampling(gpu, plain, 1), "a single slot");

    backend_sampling_model cpu = gpu;
    cpu.gpu_offload = false;
    check(!use_backend_sampling(cpu, plain, 16), "CPU-only model");

    backend_sampling_model tensor = gpu;
    tensor.tensor_split = true;
    check(!use_backend_sampling(tensor, plain, 16), "tensor split");

    backend_sampling_request grammar;
    grammar.grammar = true;
    check(!use_backend_sampling(gpu, grammar, 16), "grammar");

    backend_sampling_request budget;
    budget.reasoning_budget = true;
    check(!use_backend_sampling(gpu, budget, 16), "reasoning budget");

    backend_sampling_request probs;
    probs.pre_sampling_probs = true;
    check(!use_backend_sampling(gpu, probs, 16), "pre-sampling logprobs");

    backend_sampling_model low = gpu;
    low.min_slots = 1;
    check(use_backend_sampling(low, plain, 1), "threshold 1");
    low.min_slots = 0;
    check(use_backend_sampling(low, plain, 1), "threshold 0 counts as 1");
    check(!use_backend_sampling(low, plain, 0), "no request running");

    check(backend_sampling_default_allowed(false), "no drafting: the default policy applies");
    check(!backend_sampling_default_allowed(true), "drafting: the default policy keeps the host path");
    check(!backend_sampling_typical_active(0.0f), "typical-p 0 is unset");
    check(!backend_sampling_typical_active(1.0f), "typical-p 1 is off");
    check(backend_sampling_typical_active(0.5f), "typical-p 0.5 filters");
    {
        backend_sampling_chain unset_typical;
        unset_typical.greedy_pick = true;
        unset_typical.typical     = backend_sampling_typical_active(0.0f);
        check(backend_sampling_greedy_chain(unset_typical), "greedy chain with typical-p unset");
        unset_typical.typical = backend_sampling_typical_active(0.5f);
        check(!backend_sampling_greedy_chain(unset_typical), "typical-p 0.5 keeps the host path");
    }
    check(backend_sampling_bans_only({}), "no bias bans only");
    check(backend_sampling_bans_only({-INFINITY, -INFINITY}), "bans only");
    check(!backend_sampling_bans_only({-INFINITY, -5.0f}), "a bias of minus five is no ban");
    check(!backend_sampling_bans_only({INFINITY}), "a bias of plus infinity is no ban");

    // A greedy request with a plain chain takes the backend from one request on.
    backend_sampling_request greedy;
    greedy.greedy_chain = true;
    check(gpu.greedy_max_slots == 8, "default greedy limit is eight requests");
    check(use_backend_sampling(gpu, greedy, 1), "greedy request alone");
    check(use_backend_sampling(gpu, greedy, 2), "greedy request with another one running");
    check(use_backend_sampling(gpu, greedy, 8), "greedy request at the default limit");
    check(!use_backend_sampling(gpu, greedy, 9), "greedy request above the limit, below min slots");
    check(use_backend_sampling(gpu, greedy, 16), "greedy request at min slots");
    check(!use_backend_sampling(gpu, greedy, 0), "greedy, no request running");
    check(!use_backend_sampling(cpu, greedy, 1), "greedy on a CPU-only model");
    check(!use_backend_sampling(tensor, greedy, 1), "greedy with a tensor split");
    backend_sampling_request greedy_grammar = greedy;
    greedy_grammar.grammar = true;
    check(!use_backend_sampling(gpu, greedy_grammar, 1), "greedy with a grammar");
    backend_sampling_request greedy_budget = greedy;
    greedy_budget.reasoning_budget = true;
    check(!use_backend_sampling(gpu, greedy_budget, 1), "greedy with a reasoning budget");
    backend_sampling_request greedy_probs = greedy;
    greedy_probs.pre_sampling_probs = true;
    check(!use_backend_sampling(gpu, greedy_probs, 1), "greedy with pre-sampling logprobs");

    backend_sampling_model wide = gpu;
    wide.greedy_max_slots = 4;
    check(use_backend_sampling(wide, greedy, 4), "greedy limit 4, four requests");
    check(!use_backend_sampling(wide, greedy, 5), "greedy limit 4, five requests");
    wide.greedy_max_slots = 0;
    check(!use_backend_sampling(wide, greedy, 1), "greedy limit 0 turns the greedy rule off");

    // The default without the option: greedy requests only, at any slot count.
    backend_sampling_model only = gpu;
    only.greedy_only = true;
    check(use_backend_sampling(only, greedy, 1), "greedy-only, one request");
    check(use_backend_sampling(only, greedy, 8), "greedy-only, eight requests");
    check(!use_backend_sampling(only, greedy, 9), "greedy-only, nine requests");
    check(!use_backend_sampling(only, plain, 16), "greedy-only: another request kind keeps the CPU at 16");
    check(!use_backend_sampling(only, plain, 1), "greedy-only: another request kind keeps the CPU at 1");

    // localai_ext_head_screen_rows: a greedy request keeps the device greedy pick, other kinds are not changed.
    backend_sampling_model screen = only;
    screen.greedy_device_ids = true;
    check(!use_backend_sampling(screen, greedy, 1), "head screen rows: a greedy request keeps the device greedy pick");
    check(!use_backend_sampling(screen, greedy, 8), "head screen rows: eight greedy requests keep the device greedy pick");
    backend_sampling_model screen_all = gpu;
    screen_all.greedy_device_ids = true;
    check(use_backend_sampling(screen_all, plain, 16), "head screen rows: another request kind at 16 is not changed");

    // The head sketch of a GPU with no device pick: only a lone greedy request keeps off the backend.
    backend_sampling_model sketch_one = only;
    sketch_one.greedy_device_ids = true;
    sketch_one.greedy_device_ids_max_slots = 1;
    check(!use_backend_sampling(sketch_one, greedy, 1), "head sketch: one greedy request keeps off the backend");
    check(use_backend_sampling(sketch_one, greedy, 2), "head sketch: two greedy requests are sampled on the backend");
    check(use_backend_sampling(sketch_one, greedy, 8), "head sketch: eight greedy requests are sampled on the backend");
    check(!use_backend_sampling(sketch_one, plain, 1), "head sketch: another request kind keeps the CPU at 1");

    // The chain of a request.
    backend_sampling_chain chain;
    check(!backend_sampling_greedy_chain(chain), "no greedy pick, no greedy chain");
    chain.greedy_pick = true;
    check(backend_sampling_greedy_chain(chain), "greedy pick with a plain chain");
    for (bool backend_sampling_chain::* field : {&backend_sampling_chain::penalties, &backend_sampling_chain::dry,
             &backend_sampling_chain::xtc, &backend_sampling_chain::typical, &backend_sampling_chain::top_n_sigma,
             &backend_sampling_chain::mirostat, &backend_sampling_chain::adaptive_p, &backend_sampling_chain::logit_bias,
             &backend_sampling_chain::probabilities}) {
        backend_sampling_chain c = chain;
        c.*field = true;
        check(!backend_sampling_greedy_chain(c), "a sampler that can change the pick keeps the host path");
    }

    // The plain temperature chain (localai_gpu_sample_temp).
    {
        backend_sampling_chain t;
        check(!backend_sampling_temperature_chain(t), "no temperature pick, no temperature chain");
        t.temperature_pick = true;
        check(backend_sampling_temperature_chain(t), "temperature pick and a plain chain");
        for (bool backend_sampling_chain::* field : {&backend_sampling_chain::penalties, &backend_sampling_chain::dry,
                 &backend_sampling_chain::xtc, &backend_sampling_chain::typical, &backend_sampling_chain::top_n_sigma,
                 &backend_sampling_chain::mirostat, &backend_sampling_chain::adaptive_p, &backend_sampling_chain::logit_bias,
                 &backend_sampling_chain::probabilities}) {
            backend_sampling_chain c = t;
            c.*field = true;
            check(!backend_sampling_temperature_chain(c), "a sampler the backend does not run keeps the host path");
        }
        backend_sampling_chain g = t;
        g.greedy_pick = true;
        check(!backend_sampling_temperature_chain(g), "a greedy pick is no temperature chain");

        backend_sampling_request sampled;
        sampled.temperature_chain = true;
        backend_sampling_model off = gpu;
        off.greedy_only = true;
        check(!use_backend_sampling(off, sampled, 1), "temperature chain, switch off: host path");
        backend_sampling_model on = off;
        on.temperature_chain = true;
        check(on.temperature_max_slots == 8, "default temperature limit is eight requests");
        check(use_backend_sampling(on, sampled, 1), "temperature chain alone");
        check(use_backend_sampling(on, sampled, 8), "temperature chain at the limit");
        check(!use_backend_sampling(on, sampled, 9), "temperature chain above the limit");
        check(!use_backend_sampling(on, sampled, 0), "temperature chain, no request running");
        backend_sampling_request sampled_grammar = sampled;
        sampled_grammar.grammar = true;
        check(!use_backend_sampling(on, sampled_grammar, 1), "temperature chain with a grammar");
        backend_sampling_request sampled_probs = sampled;
        sampled_probs.pre_sampling_probs = true;
        check(!use_backend_sampling(on, sampled_probs, 1), "temperature chain with pre-sampling logprobs");
        check(!use_backend_sampling(cpu, sampled, 1), "temperature chain on a CPU-only model");
        // With the switch alone (no greedy default) a greedy request keeps the host path.
        backend_sampling_model tonly = on;
        tonly.greedy_requests = false;
        check(!use_backend_sampling(tonly, greedy, 1), "greedy request when only the temperature switch applies");
        check(use_backend_sampling(tonly, sampled, 1), "temperature request when only the temperature switch applies");
        on.temperature_max_slots = 2;
        check(use_backend_sampling(on, sampled, 2), "temperature limit 2, two requests");
        check(!use_backend_sampling(on, sampled, 3), "temperature limit 2, three requests");
    }
    // A penalty chain (localai_gpu_sample_penalty).
    {
        check(!backend_sampling_penalty_window_ok(0), "window 0 keeps the host chain");
        check(!backend_sampling_penalty_window_ok(-1), "window -1 (the context) keeps the host chain");
        check(backend_sampling_penalty_window_ok(64), "window 64 runs on the backend");
        check(backend_sampling_penalty_window_ok(backend_sampling_penalty_max_last_n), "window at the limit runs");
        check(!backend_sampling_penalty_window_ok(backend_sampling_penalty_max_last_n + 1), "window above the limit keeps the host");
        backend_sampling_chain p;
        p.penalties = true;
        p.penalty_last_n = 64;
        check(!backend_sampling_penalty_chain(p), "a penalty without a pick is no chain");
        p.greedy_pick = true;
        check(backend_sampling_penalty_chain(p), "greedy pick with a penalty");
        check(!backend_sampling_greedy_chain(p), "a penalty is not a plain greedy chain");
        p.greedy_pick = false;
        p.temperature_pick = true;
        check(backend_sampling_penalty_chain(p), "temperature pick with a penalty");
        check(!backend_sampling_temperature_chain(p), "a penalty is not a plain temperature chain");
        backend_sampling_chain wide = p;
        wide.penalty_last_n = 4096;
        check(!backend_sampling_penalty_chain(wide), "a wide window keeps the host chain");
        for (bool backend_sampling_chain::* field : {&backend_sampling_chain::dry, &backend_sampling_chain::xtc,
                 &backend_sampling_chain::typical, &backend_sampling_chain::top_n_sigma, &backend_sampling_chain::mirostat,
                 &backend_sampling_chain::adaptive_p, &backend_sampling_chain::logit_bias, &backend_sampling_chain::probabilities}) {
            backend_sampling_chain c = p;
            c.*field = true;
            check(!backend_sampling_penalty_chain(c), "another sampler the backend does not run keeps the host path");
        }
        backend_sampling_request req;
        req.penalty_chain = true;
        backend_sampling_model off = gpu;
        off.greedy_only = true;
        check(!use_backend_sampling(off, req, 1), "penalty chain, switch off: host path");
        backend_sampling_model on = off;
        on.penalty_chain = true;
        check(use_backend_sampling(on, req, 1), "penalty chain, one request");
        check(use_backend_sampling(on, req, 8), "penalty chain at the limit");
        check(!use_backend_sampling(on, req, 9), "penalty chain above the limit");
        backend_sampling_request gram = req;
        gram.grammar = true;
        check(!use_backend_sampling(on, gram, 1), "penalty chain with a grammar");
        check(!use_backend_sampling(cpu, req, 1), "penalty chain on a CPU-only model");
    }
    check(!backend_sampling_penalty_switch("0", true), "penalty switch 0 turns it off");
    check(backend_sampling_penalty_switch(nullptr, true), "penalty switch unset: the hardware default");
    check(backend_sampling_penalty_switch("1", false), "penalty switch 1 turns it on everywhere");
    check(backend_sampling_temperature_switch(nullptr, true), "unset: the hardware default (on)");
    check(!backend_sampling_temperature_switch(nullptr, false), "unset: the hardware default (off)");
    check(backend_sampling_temperature_switch("", true), "empty: the hardware default");
    check(backend_sampling_temperature_switch("1", false), "1 turns it on everywhere");
    check(backend_sampling_temperature_switch("true", false), "true turns it on");
    check(!backend_sampling_temperature_switch("0", true), "0 turns it off");
    check(!backend_sampling_temperature_switch("False", true), "False turns it off");

    return failures == 0 ? 0 : 1;
}
