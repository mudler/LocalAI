// SPDX-License-Identifier: MIT

#include "fit_report.h"

#include <cstdio>

static int failures = 0;

#define EXPECT(cond)                                                     \
    do {                                                                 \
        if (!(cond)) {                                                   \
            std::fprintf(stderr, "%s:%d: %s\n", __FILE__, __LINE__, #cond); \
            failures++;                                                  \
        }                                                                \
    } while (0)

int main() {
    // The request mapping: only the "not set" value becomes auto.
    EXPECT(llama_grpc::gpu_layers_from_request(llama_grpc::kUnsetGPULayers) == -1);
    EXPECT(llama_grpc::gpu_layers_from_request(999) == 999);
    EXPECT(llama_grpc::gpu_layers_from_request(0) == 0);
    EXPECT(llama_grpc::gpu_layers_from_request(20) == 20);
    EXPECT(llama_grpc::gpu_layers_from_request(-1) == -1);

    if (failures > 0) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::printf("fit_report_test: OK\n");
    return 0;
}
