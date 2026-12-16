// SPDX-License-Identifier: MIT

#include "fit_report.h"

#include <cstdio>
#include <string>

static int failures = 0;

#define EXPECT(cond)                                                     \
    do {                                                                 \
        if (!(cond)) {                                                   \
            std::fprintf(stderr, "%s:%d: %s\n", __FILE__, __LINE__, #cond); \
            failures++;                                                  \
        }                                                                \
    } while (0)

using llama_grpc::build_fit_report;
using llama_grpc::fit_override;
using llama_grpc::fit_report_input;

static fit_report_input one_gpu(uint32_t n_layer) {
    fit_report_input in;
    in.fit_ran         = true;
    in.fit_status      = 0;
    in.n_gpu_layers_in = -1;
    in.n_gpu_layers    = -1;
    in.n_ctx_requested = 8192;
    in.n_ctx_fit       = 8192;
    in.n_ctx           = 8192;
    in.n_layer         = n_layer;
    in.devices         = {"CUDA0"};
    in.split           = {0.0f};
    return in;
}

int main() {
    // The request mapping: only the "not set" value becomes auto.
    EXPECT(llama_grpc::gpu_layers_from_request(llama_grpc::kUnsetGPULayers) == -1);
    EXPECT(llama_grpc::gpu_layers_from_request(999) == 999);
    EXPECT(llama_grpc::gpu_layers_from_request(0) == 0);
    EXPECT(llama_grpc::gpu_layers_from_request(20) == 20);
    EXPECT(llama_grpc::gpu_layers_from_request(-1) == -1);

    // Layer index of the override patterns of the fit and of --n-cpu-moe.
    EXPECT(llama_grpc::layer_of_pattern("blk\\.12\\.ffn_(up|down|gate_up|gate)_(ch|)exps") == 12);
    EXPECT(llama_grpc::layer_of_pattern("blk\\.0\\.ffn_(gate|up|gate_up|down).*") == 0);
    EXPECT(llama_grpc::layer_of_pattern("blk.7.ffn_up_exps") == 7);
    EXPECT(llama_grpc::layer_of_pattern("\\.ffn_(up|down|gate|gate_up)_(ch|)exps") == -1);
    EXPECT(llama_grpc::layer_of_pattern("blk\\.\\d+\\.ffn_up_exps") == -1);

    // Everything fits: the fit changes nothing.
    {
        const auto j = build_fit_report(one_gpu(40));
        EXPECT(j["status"] == "unchanged");
        EXPECT(j["auto_layers"] == true);
        EXPECT(j["gpu_layers"] == 41);
        EXPECT(j["total_layers"] == 41);
        EXPECT(j["expert_host_layers"] == 0);
        EXPECT(j["devices"][0]["layers"] == 41);
        EXPECT(!j.contains("reason"));
    }

    // MoE model larger than the GPU: all 41 layers on the GPU, the experts of
    // the 10 layers in front in host memory (what the fit writes).
    {
        auto in = one_gpu(40);
        in.n_gpu_layers = 41;
        for (int il = 0; il < 10; il++) {
            in.overrides.push_back({"blk\\." + std::to_string(il) + "\\.ffn_(up|down|gate_up|gate)_(ch|)exps", true});
        }
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "adjusted");
        EXPECT(j["gpu_layers"] == 41);
        EXPECT(j["expert_host_layers"] == 10);
        EXPECT(j["devices"][0]["expert_host_layers"] == 10);
    }

    // Dense model: the fit offloads only 30 of 41 layers.
    {
        auto in = one_gpu(40);
        in.n_gpu_layers = 30;
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "adjusted");
        EXPECT(j["gpu_layers"] == 30);
        EXPECT(j["expert_host_layers"] == 0);
    }

    // An override on a layer that stays on the CPU is not counted.
    {
        auto in = one_gpu(40);
        in.n_gpu_layers = 30;
        in.overrides.push_back({"blk\\.3\\.ffn_up_exps", true});
        in.overrides.push_back({"blk\\.35\\.ffn_up_exps", true});
        const auto j = build_fit_report(in);
        EXPECT(j["expert_host_layers"] == 1);
    }

    // A pattern for every layer (cpu_moe) counts every repeating layer.
    {
        auto in = one_gpu(40);
        in.overrides.push_back({"\\.ffn_(up|down|gate|gate_up)_(ch|)exps", true});
        const auto j = build_fit_report(in);
        EXPECT(j["expert_host_layers"] == 40);
    }

    // An override to another GPU is not host memory.
    {
        auto in = one_gpu(40);
        in.overrides.push_back({"blk\\.5\\.ffn_down.*", false});
        const auto j = build_fit_report(in);
        EXPECT(j["expert_host_layers"] == 0);
    }

    // gpu_layers set by the user: the fit gives up and says why.
    {
        auto in = one_gpu(40);
        in.n_gpu_layers_in = 999;
        in.n_gpu_layers    = 999;
        in.fit_status      = 1;
        in.fit_message     = "n_gpu_layers already set by user to 999, abort";
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "failed");
        EXPECT(j["reason"] == "n_gpu_layers already set by user to 999, abort");
        EXPECT(j["auto_layers"] == false);
        EXPECT(j["gpu_layers"] == 41);
    }

    // The fit is off.
    {
        auto in = one_gpu(40);
        in.fit_ran = false;
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "off");
        EXPECT(j["auto_layers"] == false);
    }

    // A smaller context than requested counts as a change.
    {
        auto in = one_gpu(40);
        in.n_ctx_fit = 4096;
        in.n_ctx     = 4096;
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "adjusted");
        EXPECT(j["context_size"] == 4096);
        EXPECT(j["context_requested"] == 8192);
    }

    // The loaded context is padded above the request: not a change of the fit.
    {
        auto in = one_gpu(40);
        in.n_ctx = 8448;
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "unchanged");
        EXPECT(j["context_size"] == 8448);
    }

    // No GPU: nothing is offloaded.
    {
        auto in = one_gpu(40);
        in.devices.clear();
        in.split.clear();
        const auto j = build_fit_report(in);
        EXPECT(j["gpu_layers"] == 0);
        EXPECT(j["devices"].empty());
    }

    // Two GPUs with the layer counts the fit writes to tensor_split; the
    // experts of layers 0-4 (on device 0) stay in host memory.
    {
        auto in = one_gpu(40);
        in.devices      = {"CUDA0", "CUDA1"};
        in.split        = {20.0f, 21.0f};
        in.n_gpu_layers = 41;
        for (int il = 0; il < 5; il++) {
            in.overrides.push_back({"blk\\." + std::to_string(il) + "\\.ffn_(up|down|gate_up|gate)_(ch|)exps", true});
        }
        const auto j = build_fit_report(in);
        EXPECT(j["devices"][0]["layers"] == 20);
        EXPECT(j["devices"][1]["layers"] == 21);
        EXPECT(j["devices"][0]["expert_host_layers"] == 5);
        EXPECT(j["devices"][1]["expert_host_layers"] == 0);
    }

    // Two GPUs without a split: llama.cpp splits by free memory, unknown here.
    {
        auto in = one_gpu(40);
        in.devices = {"CUDA0", "CUDA1"};
        in.split   = {0.0f, 0.0f};
        const auto j = build_fit_report(in);
        EXPECT(j["gpu_layers"] == 41);
        EXPECT(!j["devices"][0].contains("layers"));
    }

    // fit_stream option values.
    EXPECT(llama_grpc::parse_fit_stream("off") == 0);
    EXPECT(llama_grpc::parse_fit_stream("auto") == 1);
    EXPECT(llama_grpc::parse_fit_stream("on") == 2);
    EXPECT(llama_grpc::parse_fit_stream("true") == 2);
    EXPECT(llama_grpc::parse_fit_stream("0") == 0);
    EXPECT(!llama_grpc::parse_fit_stream("yes").has_value());
    EXPECT(!llama_grpc::parse_fit_stream("").has_value());

    // The model option wins over the instance default (LOCALAI_FIT_STREAM).
    {
        bool bad = false;
        EXPECT(llama_grpc::resolve_fit_stream(0, "on", &bad) == 0);
        EXPECT(llama_grpc::resolve_fit_stream(2, "off", &bad) == 2);
        EXPECT(llama_grpc::resolve_fit_stream(std::nullopt, "off", &bad) == 0);
        EXPECT(llama_grpc::resolve_fit_stream(std::nullopt, "on", &bad) == 2);
        EXPECT(llama_grpc::resolve_fit_stream(std::nullopt, "auto", &bad) == 1);
        EXPECT(!llama_grpc::resolve_fit_stream(std::nullopt, nullptr, &bad).has_value());
        EXPECT(!llama_grpc::resolve_fit_stream(std::nullopt, "", &bad).has_value());
        EXPECT(!bad);
        EXPECT(!llama_grpc::resolve_fit_stream(std::nullopt, "sometimes", &bad).has_value());
        EXPECT(bad);
    }

    // Without fit_stream in the tree, no stream fields.
    {
        const auto j = build_fit_report(one_gpu(40));
        EXPECT(!j.contains("fit_stream"));
        EXPECT(!j.contains("streaming"));
    }

    // fit_stream decided to stream: the fields are there and the status says
    // that the load changed, even when the GPU placement did not.
    {
        auto in = one_gpu(40);
        in.devices.clear();
        in.split.clear();
        in.stream.present          = true;
        in.stream.fit_stream       = "auto";
        in.stream.load_mode        = "mmap";
        in.stream.repack           = false;
        in.stream.no_host          = true;
        in.stream.host_weights_mib = 38000;
        in.stream.ram_avail_mib    = 24000;
        in.stream.streaming        = true;
        in.stream.reasons          = {"host memory needs 38000 MiB"};
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "adjusted");
        EXPECT(j["fit_stream"] == "auto");
        EXPECT(j["streaming"] == true);
        EXPECT(j["repack"] == false);
        EXPECT(j["no_host"] == true);
        EXPECT(j["load_mode"] == "mmap");
        EXPECT(j["host_weights_mib"] == 38000);
        EXPECT(j["ram_avail_mib"] == 24000);
        EXPECT(j["stream_reasons"].size() == 1);
    }

    // fit_stream sized the MoE cache.
    {
        auto in = one_gpu(40);
        in.stream.present        = true;
        in.stream.fit_stream     = "auto";
        in.stream.moe_cache_mib  = 2048;
        in.stream.moe_cache_auto = true;
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "adjusted");
        EXPECT(j["moe_cache_mib"] == 2048);
        EXPECT(j["streaming"] == false);
    }

    // fit_stream streamed through the MoE cache tiers (patches/0083).
    {
        auto in = one_gpu(40);
        in.stream.present            = true;
        in.stream.fit_stream         = "auto";
        in.stream.moe_cache_mib      = 18432;
        in.stream.moe_cache_auto     = true;
        in.stream.streaming          = true;
        in.stream.moe_cache_host_mib = 768;
        in.stream.n_ubatch           = 4096;
        const auto j = build_fit_report(in);
        EXPECT(j["status"] == "adjusted");
        EXPECT(j["moe_cache_host_mib"] == 768);
        EXPECT(j["n_ubatch"] == 4096);
        EXPECT(j["moe_cache_mib"] == 18432);
    }

    if (failures > 0) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::printf("fit_report_test: OK\n");
    return 0;
}
