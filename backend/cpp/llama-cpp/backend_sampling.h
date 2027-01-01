#pragma once

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdlib>
#include <limits>
#include <vector>
#include <optional>
#include <string>

namespace llama_grpc {

// backend_sampling_mode is the value of the backend_sampling model option.
// Backend sampling runs the sampler chain on the device that holds the output
// (the GPU) instead of copying the logits to the host and sampling each slot in
// turn on the CPU.
enum class backend_sampling_mode {
    off,       // sample on the CPU (llama.cpp's default)
    on,        // sample on the backend for every request llama.cpp allows
    automatic, // decide per request with use_backend_sampling
};

// The model option backend_sampling has no value when nobody sets it. The
// server then runs the automatic mode with the thresholds below: only a
// greedy request, and only while few requests run. Greedy decoding gives the
// same token on the backend as on the CPU, so this default changes no output.
// off is the way to switch it off.
//
// The switch localai_gpu_sample_temp adds the
// plain temperature chain to that default: temperature, top-k, top-p, min-p
// and a seeded draw. The backend draws the same random number as the CPU
// chain, but it sums the probabilities in another order, so for a given seed
// the token can differ in rare cases; the distribution is the same.

// parse_backend_sampling_mode reads on/off/auto. true/false, 1/0, yes/no and
// enabled/disabled are on and off. An unknown value returns nullopt.
inline std::optional<backend_sampling_mode> parse_backend_sampling_mode(std::string value) {
    std::transform(value.begin(), value.end(), value.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    if (value == "on" || value == "true" || value == "1" || value == "yes" || value == "enabled") {
        return backend_sampling_mode::on;
    }
    if (value == "off" || value == "false" || value == "0" || value == "no" || value == "disabled") {
        return backend_sampling_mode::off;
    }
    if (value == "auto") {
        return backend_sampling_mode::automatic;
    }
    return std::nullopt;
}

// The default of backend_sampling_min_slots. On a GB10 with Qwen3-8B, backend
// sampling for every request gained nothing at 8 decoding streams, 2.5% at
// 12 and 6.5% at 16 (aggregate tokens per second).
constexpr int backend_sampling_default_min_slots = 16;

// The default of backend_sampling_greedy_max_slots: a greedy request with a
// plain chain is sampled on the backend while at most this many requests run.
// The gain at few slots is the logits copy and the host argmax of each token,
// about 2.5% of a plain token on a GB10 with one stream. The host argmax and
// the stream synchronizations of each slot grow with the number of slots, so
// the limit covers the 1 to 8 slots that a plain decode step batches.
constexpr int backend_sampling_default_greedy_max_slots = 8;

// The default of the limit for a plain temperature chain. The same reasoning
// as for the greedy limit: the gain is the logits copy and the host sampling
// of each slot, and both grow with the number of slots a step batches.
constexpr int backend_sampling_default_temperature_max_slots = 8;

// The largest penalty window (repeat_last_n) the backend runs. The backend
// penalty sampler takes the counts of the window from the host as two small
// arrays on every step, so a bounded window keeps that copy and the sort of
// the entries small. A larger window, or the whole context (-1), keeps the host
// chain.
constexpr int backend_sampling_penalty_max_last_n = 1024;

// The chain of a request is greedy when the last sampler picks the maximum
// (temperature 0, or top-k 1) and no probabilities are asked for.
// backend_sampling_chain is the part of a request's sampling settings the
// decision needs. A field is true when the setting is active.
struct backend_sampling_chain {
    bool greedy_pick      = false; // the chain ends in a greedy pick
    bool temperature_pick = false; // the chain ends in a draw from the distribution (temperature above 0)
    bool penalties        = false; // repeat, frequency or presence penalty
    int  penalty_last_n   = 0;     // the window of the penalties (repeat_last_n), when penalties is true
    bool dry              = false; // DRY repetition penalty
    bool xtc              = false; // XTC sampler
    bool typical          = false; // typical-p below 1
    bool top_n_sigma      = false; // top-n-sigma sampler
    bool mirostat         = false; // mirostat 1 or 2
    bool adaptive_p       = false; // adaptive-p sampler
    bool logit_bias       = false; // a logit bias that is not a ban (ignore_eos is one)
    bool probabilities    = false; // n_probs above 0
};

// backend_sampling_bans_only is true when every logit bias of a request bans
// its token (bias minus infinity). ignore_eos makes such a bias for the
// end-of-generation tokens. The backend adds the same sparse bias to the
// logits before the argmax, so a ban gives the token the host gives; any
// other bias keeps the host path.
inline bool backend_sampling_bans_only(const std::vector<float> & biases) {
    return std::all_of(biases.begin(), biases.end(), [](float b) { return std::isinf(b) && b < 0.0f; });
}

// backend_sampling_default_allowed is false when the model drafts (MTP or a
// draft model). A verify step puts several rows of one request in a batch, and
// the backend sampler of the default policy did not handle them in an early
// test: with MTP on, the GB10 and the Thor aborted with an illegal memory access
// in the second 512-token request. Such a model keeps the host path unless the
// option says otherwise (backend_sampling:on or auto).
inline bool backend_sampling_default_allowed(bool speculative) {
    return !speculative;
}

// The variable of the switch, read once per call. The model option
// localai_gpu_sample_temp writes it before the model loads.
inline const char * backend_sampling_temperature_env() { return std::getenv("LLAMA_LOCALAI_GPU_SAMPLE_TEMP"); }

// backend_sampling_temperature_switch decides the switch from the value of that
// variable (backend_sampling_temperature_env). Unset or empty
// gives automatic_default (the hardware default). 0, false, off, no and disabled
// give false; any other value gives true.
inline bool backend_sampling_temperature_switch(const char * env, bool automatic_default) {
    if (env == nullptr || *env == '\0') {
        return automatic_default;
    }
    std::string v(env);
    std::transform(v.begin(), v.end(), v.begin(), [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    return !(v == "0" || v == "false" || v == "off" || v == "no" || v == "disabled");
}

// The same for localai_gpu_sample_penalty (LLAMA_LOCALAI_GPU_SAMPLE_PENALTY): the model option writes the
// variable before the model loads, and the value is read the same way.
inline const char * backend_sampling_penalty_env() { return std::getenv("LLAMA_LOCALAI_GPU_SAMPLE_PENALTY"); }
inline bool backend_sampling_penalty_switch(const char * env, bool automatic_default) {
    return backend_sampling_temperature_switch(env, automatic_default);
}

// backend_sampling_typical_active is true when a typical-p value filters tokens.
// PredictOptions.TypicalP is a bare proto float, so a caller that names no value
// sends 0 rather than 1 (off). 0 is treated as unset, the same as 1.
inline bool backend_sampling_typical_active(float typ_p) {
    return typ_p > 0.0f && typ_p < 1.0f;
}

// backend_sampling_greedy_chain is true when the whole chain of the request
// leaves the maximum of the logits as the token, so the backend argmax equals
// the host argmax: the filters of a plain chain (top-k, top-p, min-p) all keep
// the best token, and every sampler that could change the order or remove the
// best token is off. A request with such a setting keeps the host path.
inline bool backend_sampling_greedy_chain(const backend_sampling_chain & c) {
    return c.greedy_pick && !c.penalties && !c.dry && !c.xtc && !c.typical && !c.top_n_sigma &&
           !c.mirostat && !c.adaptive_p && !c.logit_bias && !c.probabilities;
}

// backend_sampling_temperature_chain is true when the chain of the request is
// the plain temperature chain: the filters of a plain chain (top-k, top-p,
// min-p), the temperature and a draw from what is left. Every sampler the
// backend cannot run, or that needs state the backend does not keep, keeps the
// host path, as for a greedy request. A grammar is left out by the request
// check of use_backend_sampling, not here.
inline bool backend_sampling_temperature_chain(const backend_sampling_chain & c) {
    return c.temperature_pick && !c.greedy_pick && !c.penalties && !c.dry && !c.xtc && !c.typical && !c.top_n_sigma &&
           !c.mirostat && !c.adaptive_p && !c.logit_bias && !c.probabilities;
}

// backend_sampling_penalty_window_ok is true when the window of a penalty
// request is one the backend sampler runs: at least 1 token and at most
// backend_sampling_penalty_max_last_n.
inline bool backend_sampling_penalty_window_ok(int last_n) {
    return last_n > 0 && last_n <= backend_sampling_penalty_max_last_n;
}

// backend_sampling_penalty_chain is true when the chain of the request is a
// greedy or a plain temperature chain with a repeat, frequency or presence
// penalty and a window the backend runs (localai_gpu_sample_penalty). Every
// other sampler the backend cannot run keeps the host path. The backend
// penalty sampler gives the penalised logits the host gives: it adds the same
// terms, but it multiplies by the inverse of the repeat penalty where the
// host divides, so with a repeat penalty a near tie can break the other way.
inline bool backend_sampling_penalty_chain(const backend_sampling_chain & c) {
    return c.penalties && backend_sampling_penalty_window_ok(c.penalty_last_n) &&
           (c.greedy_pick || c.temperature_pick) && !c.dry && !c.xtc && !c.typical && !c.top_n_sigma &&
           !c.mirostat && !c.adaptive_p && !c.logit_bias && !c.probabilities;
}

// backend_sampling_model is what backend_sampling:auto knows about the loaded
// model.
struct backend_sampling_model {
    bool gpu_offload  = false; // a GPU device is present and n_gpu_layers is not 0
    bool tensor_split = false; // split_mode is tensor
    int  min_slots    = backend_sampling_default_min_slots;
    // A greedy request with a plain chain is sampled on the backend from one
    // request up to greedy_max_slots requests. Above that, min_slots decides.
    int  greedy_max_slots = backend_sampling_default_greedy_max_slots;
    // Set when the option is unset. Only a greedy request with a plain chain
    // is sampled on the backend, whatever the number of requests.
    bool greedy_only = false;
    // False when the option is unset and the greedy default does not apply
    // (a discrete card, a model that drafts) but the temperature switch does:
    // a greedy request keeps the host path then.
    bool greedy_requests = true;
    // localai_gpu_sample_temp: a request with a plain temperature chain
    // is sampled on the backend as well, up to temperature_max_slots requests.
    bool temperature_chain = false;
    int  temperature_max_slots = backend_sampling_default_temperature_max_slots;
    // localai_gpu_sample_penalty: a greedy or plain temperature chain with a
    // penalty is sampled on the backend as well, up to temperature_max_slots
    // requests.
    bool penalty_chain = false;
    // localai_ext_head_screen_rows: the screen of the output head runs for the steps whose rows take the device greedy
    // pick (patches 0108, 0220) and not for rows a backend sampler reads. A greedy request with a plain chain then keeps
    // the device greedy pick, which gives the same token, and is not sampled on the backend.
    bool greedy_device_ids = false;
    // The most active requests for which greedy_device_ids keeps a greedy request off the backend. Above it the request is
    // sampled on the backend as usual: the GPUs that read the head of a step of 1 row through a sketch (the head sketch
    // of an AMD GPU that shares the CPU memory) have no device pick, so a step of several rows reads the full head and
    // the host takes the largest value, which is slower than sampling on the backend.
    int greedy_device_ids_max_slots = std::numeric_limits<int>::max();
};

// backend_sampling_request is what backend_sampling:auto knows about a request.
// Each field is a case where llama.cpp turns backend sampling off for the
// request anyway, so asking for it there gains nothing and changes the sampler
// state of the slot for no reason.
struct backend_sampling_request {
    bool grammar          = false; // a grammar, JSON schema or tool grammar
    bool reasoning_budget = false; // a reasoning budget sampler
    bool pre_sampling_probs = false; // logprobs taken before sampling
    bool greedy_chain       = false; // backend_sampling_greedy_chain() of the request
    bool temperature_chain  = false; // backend_sampling_temperature_chain() of the request
    bool penalty_chain      = false; // backend_sampling_penalty_chain() of the request
};

// use_backend_sampling is the decision of backend_sampling:auto for one
// request, given the number of completion requests running, this one included.
// The gain of backend sampling grows with the number of slots that decode
// together: one slot saves only a logits copy, many slots also stop the CPU
// from sampling them one after the other. A greedy request with a plain chain
// takes the backend from one request on, up to greedy_max_slots requests,
// because it gives the same token there as on the CPU.
inline bool use_backend_sampling(const backend_sampling_model & model,
                                 const backend_sampling_request & request,
                                 int active_slots) {
    if (!model.gpu_offload || model.tensor_split || request.grammar || request.reasoning_budget ||
            request.pre_sampling_probs || active_slots < 1) {
        return false;
    }
    if (request.greedy_chain && model.greedy_device_ids && active_slots <= model.greedy_device_ids_max_slots) {
        return false;
    }
    if (request.greedy_chain && model.greedy_requests && active_slots <= model.greedy_max_slots) {
        return true;
    }
    if (request.temperature_chain && model.temperature_chain && active_slots <= model.temperature_max_slots) {
        return true;
    }
    if (request.penalty_chain && model.penalty_chain && active_slots <= model.temperature_max_slots) {
        return true;
    }
    return !model.greedy_only && active_slots >= std::max(1, model.min_slots);
}

} // namespace llama_grpc
