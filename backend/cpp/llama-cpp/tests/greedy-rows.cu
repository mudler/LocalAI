// Built by greedy-rows.sh with the reductions from patches 0021 and 0108.
#include <cuda_runtime.h>

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <random>
#include <vector>

#include "reference.h"
#include "reduce.cuh"

static void check(cudaError_t status) {
    if (status != cudaSuccess) {
        fprintf(stderr, "CUDA failure: %s\n", cudaGetErrorString(status));
        exit(1);
    }
}

static float bits(uint32_t value) {
    float f;
    memcpy(&f, &value, sizeof(f));
    return f;
}

int main() {
    using namespace localai_greedy;
    maximum * partial;
    float * logits;
    int * ids;
    check(cudaMalloc(&logits, 64*vocab*sizeof(float)));
    check(cudaMalloc(&partial, 64*tiles*sizeof(maximum)));
    check(cudaMalloc(&ids, 64*sizeof(int)));
    std::mt19937 gen(37);

    // 1 to 8 rows are the plain greedy rows (0108, 0220); 9 to 64 are the verify rows of speculative decoding (0367)
    for (const int rows : {1, 2, 3, 4, 5, 6, 7, 8, 9, 12, 16, 24, 32, 33, 48, 64}) {
        std::vector<float> batch(rows*vocab);
        int result[64];
        int fallback = 0;
        int unique = 0;
        for (int test = 0; test < 40; ++test) {
            for (int row = 0; row < rows; ++row) {
                float * x = batch.data() + row*vocab;
                for (int i = 0; i < vocab; ++i) {
                    x[i] = -1.f - (gen()%65536)*0.0001f;
                }
                x[gen()%vocab] = -0.5f;
                switch ((test + row)%20) {
                    case  0: x[1] = x[vocab-1] = 1; break;
                    case  1: x[0] = +0.f; x[vocab-1] = -0.f; break;
                    case  2: x[0] = NAN; break;
                    case  3: x[vocab-1] = bits(0xff800001); break;
                    case  4: x[vocab-1] = INFINITY; break;
                    case  5: std::fill(x, x+vocab, -INFINITY); break;
                    case  6: x[0] = -INFINITY; x[vocab-1] = -0.f; break;
                    case  7: x[0] = 0.f; x[1] = bits(1); break;
                    case  8: x[1] = x[257] = 3; break;
                    case  9: x[1] = x[32769] = 0; break;
                    case 10: x[0] = x[vocab-1] = 1; x[32769] = 2; break;
                    case 11: x[511] = NAN; x[3] = 3.f; break;
                    case 12: x[8] = bits(0x80000001); x[7] = bits(0x80000002); break;
                    case 13: x[846] = bits(0x7f7fffff); break;
                    case 14: x[7] = 1.f; x[9] = bits(0x3f800001); break;
                    case 15: x[5] = x[31] = 5.f; break;
                }
            }

            check(cudaMemcpy(logits, batch.data(), batch.size()*sizeof(float), cudaMemcpyHostToDevice));
            reduce<false><<<dim3(tiles, rows), threads>>>(logits, partial, ids);
            reduce<true><<<dim3(1, rows), threads>>>(logits, partial, ids);
            check(cudaGetLastError());
            check(cudaMemcpy(result, ids, rows*sizeof(int), cudaMemcpyDeviceToHost));
            for (int row = 0; row < rows; ++row) {
                int expected = localai_fast_sample_row_argmax(batch.data() + row*vocab, vocab);
                if (expected != result[row]) {
                    fprintf(stderr, "rows=%d test=%d row=%d expected=%d got=%d\n",
                            rows, test, row, expected, result[row]);
                    return 1;
                }
                if (expected < 0) {
                    ++fallback;
                } else {
                    ++unique;
                }
            }
        }
        printf("PASS rows=%d unique=%d fallback=%d\n", rows, unique, fallback);
    }
    check(cudaFree(ids));
    check(cudaFree(partial));
    check(cudaFree(logits));
}
