// SPDX-License-Identifier: MIT

#pragma once

// What llama.cpp's memory fit (--fit, common/fit.cpp) decided for a load, as
// the JSON object LocalAI returns in LoadModel's Result.metadata under
// "memory_fit". grpc-server.cpp collects the inputs from the loaded model and
// from common_params::localai_fit (patches/0060); everything here is pure so
// that fit_report_test.cpp can check it without a model.

#include <nlohmann/json.hpp>

#include <algorithm>
#include <cctype>
#include <cstdint>
#include <optional>
#include <string>
#include <vector>

namespace llama_grpc {

// LocalAI sends this n_gpu_layers when the model config does not set
// gpu_layers (core/config/defaults.go, DefaultNGPULayers). Keep both in sync.
constexpr int32_t kUnsetGPULayers = 99999999;

// gpu_layers_from_request maps the n_gpu_layers of a load request to
// common_params::n_gpu_layers. "Not set" becomes -1, llama.cpp's auto value:
// the memory fit only places layers and MoE experts when n_gpu_layers is -1,
// and gives up on any other value ("n_gpu_layers already set by user").
// An explicit value, 999 included, is kept.
inline int32_t gpu_layers_from_request(int32_t requested) {
    return requested == kUnsetGPULayers ? -1 : requested;
}

// One entry of the tensor buffer type override list: its pattern and whether
// the matched tensors go to host memory.
struct fit_override {
    std::string pattern;
    bool        host = false;
};

// The host-memory part of the fit (fit_stream, patches/0061).
struct fit_stream_input {
    bool        present          = false; // the llama.cpp tree has fit_stream
    std::string fit_stream;               // off, auto or on
    int64_t     moe_cache_mib    = 0;
    bool        moe_cache_auto   = false;
    std::string load_mode;
    bool        repack           = true;
    bool        no_host          = false;
    int64_t     host_weights_mib = -1;
    int64_t     ram_avail_mib    = -1;
    bool        streaming        = false;
    std::vector<std::string> reasons;
    // MoE streaming tiers (patches/0083): host tier of the MoE cache (0 = off) and the prompt ubatch fit_stream set (0 = unchanged)
    int64_t     moe_cache_host_mib = 0;
    int32_t     n_ubatch           = 0;
};

// parse_fit_stream reads the fit_stream model option: off, auto or on
// (0 off, 1 auto, 2 on, as common_params::localai_fit_stream).
inline std::optional<int> parse_fit_stream(const std::string & value) {
    if (value == "off" || value == "false" || value == "0") {
        return 0;
    }
    if (value == "auto") {
        return 1;
    }
    if (value == "on" || value == "true" || value == "1") {
        return 2;
    }
    return std::nullopt;
}

// resolve_fit_stream picks the fit_stream mode of a load: the model option when
// it is set, else the instance default from the environment variable
// LOCALAI_FIT_STREAM, else nothing (llama.cpp's default, auto). An invalid
// environment value is ignored; the caller can tell it from "unset" with
// env_invalid.
inline std::optional<int> resolve_fit_stream(const std::optional<int> & option, const char * env, bool * env_invalid = nullptr) {
    if (option) {
        return option;
    }
    if (env != nullptr && *env != '\0') {
        if (const auto v = parse_fit_stream(env)) {
            return v;
        }
        if (env_invalid != nullptr) {
            *env_invalid = true;
        }
    }
    return std::nullopt;
}

struct fit_report_input {
    bool        fit_ran          = false; // the fit ran (fit_params on, the patch present)
    int         fit_status       = -1;    // common_params_fit_status: 0 success, 1 failure, 2 error
    std::string fit_message;              // why the fit gave up
    int32_t     n_gpu_layers_in  = 0;     // before the fit (-1 = auto)
    int32_t     n_gpu_layers     = 0;     // after the fit (-1 = auto: all layers)
    uint32_t    n_ctx_requested  = 0;     // context size of the request (0 = from the model)
    uint32_t    n_ctx_fit        = 0;     // context size the fit chose
    uint32_t    n_ctx            = 0;     // context size of the loaded context
    uint32_t    n_layer          = 0;     // repeating layers of the model
    std::vector<std::string> devices;     // GPU devices of the model, in order
    std::vector<float>       split;       // tensor_split per device (layer counts after a fit)
    std::vector<fit_override> overrides;  // the tensor buffer type overrides in use
    fit_stream_input stream;
};

// layer_of_pattern returns the layer index of a "blk\.N\." or "blk.N." pattern,
// or -1 when the pattern names no single layer.
inline int layer_of_pattern(const std::string & pattern) {
    const std::string prefixes[] = {"blk\\.", "blk."};
    for (const auto & prefix : prefixes) {
        const size_t at = pattern.find(prefix);
        if (at == std::string::npos) {
            continue;
        }
        size_t i = at + prefix.size();
        if (i >= pattern.size() || !std::isdigit(static_cast<unsigned char>(pattern[i]))) {
            continue;
        }
        int layer = 0;
        while (i < pattern.size() && std::isdigit(static_cast<unsigned char>(pattern[i]))) {
            layer = layer * 10 + (pattern[i] - '0');
            if (layer > 1000000) {
                return -1;
            }
            i++;
        }
        return layer;
    }
    return -1;
}

// device_of_layer returns the device that the llama.cpp model loader gives
// layer il (counted from 0 over n_layer + 1 layers, the output layer last),
// or -1 when the layer stays on the CPU. It follows the loader: the last
// n_gpu layers go to the GPUs, split by the cumulative share of each device.
inline int device_of_layer(uint32_t il, uint32_t n_total, uint32_t n_gpu,
        const std::vector<float> & split, size_t n_dev) {
    if (n_dev == 0 || n_gpu == 0 || il >= n_total) {
        return -1;
    }
    const uint32_t start = n_total - n_gpu;
    if (il < start) {
        return -1;
    }
    if (n_dev == 1) {
        return 0;
    }
    float sum = 0.0f;
    for (size_t d = 0; d < n_dev; d++) {
        sum += d < split.size() ? split[d] : 0.0f;
    }
    if (sum <= 0.0f) {
        return -2; // split unknown (llama.cpp splits by free memory)
    }
    std::vector<float> cumulative(n_dev);
    float acc = 0.0f;
    for (size_t d = 0; d < n_dev; d++) {
        cumulative[d] = acc / sum;
        acc += d < split.size() ? split[d] : 0.0f;
    }
    const float pos = float(il - start) / float(n_gpu);
    const auto it = std::upper_bound(cumulative.begin(), cumulative.end(), pos);
    return int(it - cumulative.begin()) - 1;
}

// build_fit_report returns the "memory_fit" object. Fields:
//   status              off | unchanged | adjusted | failed | error
//   reason              why the fit failed or errored (llama.cpp's message)
//   auto_layers         true when n_gpu_layers was left to the fit
//   gpu_layers          layers on the GPUs, total_layers all layers (the
//                       output layer counts as one, as in llama.cpp's log)
//   expert_host_layers  layers on a GPU whose FFN or MoE expert weights are
//                       in host memory
//   context_size        context of the loaded model; context_requested the
//                       one asked for (0 = from the model)
//   devices             per GPU: name, layers, expert_host_layers (layers is
//                       left out when the split is not known)
// With fit_stream (patches/0061) also:
//   fit_stream          off, auto or on
//   moe_cache_mib       MoE cache in use; moe_cache_auto when fit_stream sized it
//   load_mode, repack, no_host   how the weights are loaded after fit_stream
//   host_weights_mib    weights, context and compute buffers in host memory
//                       (-1 when not measured)
//   ram_avail_mib       RAM available to the process (-1 when unknown)
//   streaming           host weights read on demand from the mapped file
//   stream_reasons      why fit_stream changed what it changed
//   moe_cache_host_mib  host tier of the MoE cache (patches/0083): the routed
//                       experts stay in the model file, 0 when off
//   n_ubatch            prompt ubatch fit_stream set for streaming, 0 when it
//                       kept the configured one
inline nlohmann::json build_fit_report(const fit_report_input & in) {
    nlohmann::json out = nlohmann::json::object();

    const uint32_t n_total = in.n_layer + 1;
    const size_t   n_dev   = in.devices.size();
    uint32_t n_gpu = 0;
    if (n_dev > 0) {
        n_gpu = in.n_gpu_layers < 0 ? n_total : std::min<uint32_t>(uint32_t(in.n_gpu_layers), n_total);
    }

    // Layers whose FFN or expert weights an override sends to host memory.
    std::vector<bool> ffn_host(n_total, false);
    for (const auto & o : in.overrides) {
        if (!o.host || o.pattern.find("ffn_") == std::string::npos) {
            continue;
        }
        const int il = layer_of_pattern(o.pattern);
        if (il < 0) {
            std::fill(ffn_host.begin(), ffn_host.begin() + in.n_layer, true);
        } else if (uint32_t(il) < n_total) {
            ffn_host[il] = true;
        }
    }

    std::vector<uint32_t> dev_layers(n_dev, 0);
    std::vector<uint32_t> dev_expert_host(n_dev, 0);
    bool split_known = true;
    uint32_t expert_host = 0;
    for (uint32_t il = 0; il < n_total; il++) {
        const int d = device_of_layer(il, n_total, n_gpu, in.split, n_dev);
        if (d == -1) {
            continue;
        }
        if (ffn_host[il]) {
            expert_host++;
        }
        if (d < 0) {
            split_known = false;
            continue;
        }
        dev_layers[d]++;
        if (ffn_host[il]) {
            dev_expert_host[d]++;
        }
    }

    std::string status;
    if (!in.fit_ran) {
        status = "off";
    } else if (in.fit_status == 1) {
        status = "failed";
    } else if (in.fit_status == 2) {
        status = "error";
    } else {
        const bool changed = in.n_gpu_layers != in.n_gpu_layers_in ||
            in.n_ctx_fit != in.n_ctx_requested ||
            (in.n_gpu_layers_in == -1 && expert_host > 0);
        status = changed ? "adjusted" : "unchanged";
    }

    out["status"] = status;
    if (!in.fit_message.empty() && (status == "failed" || status == "error")) {
        out["reason"] = in.fit_message;
    }
    out["auto_layers"]        = in.fit_ran && in.n_gpu_layers_in == -1;
    out["gpu_layers"]         = n_gpu;
    out["total_layers"]       = n_total;
    out["expert_host_layers"] = expert_host;
    out["context_size"]       = in.n_ctx;
    out["context_requested"]  = in.n_ctx_requested;

    nlohmann::json devices = nlohmann::json::array();
    for (size_t d = 0; d < n_dev; d++) {
        nlohmann::json dev = {{"name", in.devices[d]}};
        if (split_known) {
            dev["layers"]             = dev_layers[d];
            dev["expert_host_layers"] = dev_expert_host[d];
        }
        devices.push_back(dev);
    }
    out["devices"] = devices;

    if (in.stream.present) {
        out["fit_stream"]       = in.stream.fit_stream;
        out["moe_cache_mib"]    = in.stream.moe_cache_mib;
        out["moe_cache_auto"]   = in.stream.moe_cache_auto;
        out["load_mode"]        = in.stream.load_mode;
        out["repack"]           = in.stream.repack;
        out["no_host"]          = in.stream.no_host;
        out["host_weights_mib"] = in.stream.host_weights_mib;
        out["ram_avail_mib"]    = in.stream.ram_avail_mib;
        out["streaming"]        = in.stream.streaming;
        out["stream_reasons"]   = in.stream.reasons;
        out["moe_cache_host_mib"] = in.stream.moe_cache_host_mib;
        out["n_ubatch"]           = in.stream.n_ubatch;
        if (status == "unchanged" && (in.stream.streaming || in.stream.moe_cache_auto)) {
            out["status"] = "adjusted";
        }
    }
    return out;
}

} // namespace llama_grpc
