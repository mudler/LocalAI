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

    return failures == 0 ? 0 : 1;
}
