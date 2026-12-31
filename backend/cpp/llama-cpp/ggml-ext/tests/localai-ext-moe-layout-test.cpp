// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// Host test of the layout of localai.moe.fp4 (core/localai-ext-moe-layout.h), no GPU and no ggml:
//
//   1. the planes of the weights hold the values of the GGUF rows: every value of random NVFP4 rows reads the same from
//      the GGUF block and from the planes, the scale bytes of a matrix are a permutation, and two matrices in one bank
//      (gate and up) do not overlap;
//   2. the same for MXFP4 rows (one E8M0 scale per 32 values): the planes times the factor of the matrix are the value of
//      the block, exactly, while the blocks are within 17 binades of the largest one; a block below that is counted;
//   3. the routing reference: every valid slot is in the list of its expert exactly once, unused slots are in none, and
//      the jobs cover every assignment once with at most `columns` each and never more jobs than the bound.
//
//   c++ -std=c++17 -I core tests/localai-ext-moe-layout-test.cpp -o moe-layout-test && ./moe-layout-test

#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <random>
#include <vector>

#include "localai-ext-moe-layout.h"

static int failures = 0;

#define CHECK(cond, ...) do { if (!(cond)) { if (failures < 20) { printf("FAIL %s:%d: ", __FILE__, __LINE__); printf(__VA_ARGS__); printf("\n"); } failures++; } } while (0)

static void test_planes(const int k, const int rows, const int branches, std::mt19937 & rng) {
    const int64_t row_bytes = (int64_t) k/64*LOCALAI_EXT_MOE_BLOCK_BYTES;
    const int bank_rows = rows*branches;
    std::vector<uint8_t> codes((size_t) localai_ext_moe_code_bytes(bank_rows, k), 0xAA);
    std::vector<uint8_t> scales((size_t) localai_ext_moe_scale_bytes(bank_rows, k), 0xFF);
    std::vector<std::vector<uint8_t>> src(branches);
    for (int b = 0; b < branches; b++) {
        src[b].resize((size_t) rows*row_bytes);
        for (uint8_t & v : src[b]) {
            v = (uint8_t) rng();
        }
        // valid scales only: 0..0x7E, and a few NaN codes that read as 0
        for (int r = 0; r < rows; r++) {
            for (int blk = 0; blk < k/64; blk++) {
                for (int s = 0; s < 4; s++) {
                    uint8_t & d = src[b][(size_t) r*row_bytes + blk*LOCALAI_EXT_MOE_BLOCK_BYTES + s];
                    d = rng() % 50 == 0 ? 0x7F : (uint8_t) (d & 0x7F) % 0x7F;
                }
            }
        }
        const int64_t bad = localai_ext_moe_repack_ref(src[b].data(), row_bytes, k, rows, b*rows, codes.data(), scales.data());
        CHECK(bad == 0, "k=%d rows=%d: %lld scales reported as not valid", k, rows, (long long) bad);
    }
    for (int b = 0; b < branches; b++) {
        for (int r = 0; r < rows; r++) {
            for (int i = 0; i < k; i++) {
                const float want = localai_ext_moe_gguf_value(src[b].data() + (size_t) r*row_bytes, i);
                const float got  = localai_ext_moe_plane_value(codes.data(), scales.data(), b*rows + r, i, k);
                CHECK(memcmp(&want, &got, sizeof(float)) == 0, "k=%d rows=%d branch=%d row=%d value=%d: %g in the block, %g in the planes", k, rows, b, r, i, want, got);
            }
        }
    }
    // every byte of the scale plane is the scale of exactly one group
    std::vector<int> hits(scales.size(), 0);
    for (int r = 0; r < bank_rows; r++) {
        for (int g = 0; g < k/16; g++) {
            const int64_t o = localai_ext_moe_scale_offset(r, g, k);
            CHECK(o >= 0 && o < (int64_t) scales.size(), "k=%d rows=%d: scale offset %lld out of the plane", k, bank_rows, (long long) o);
            if (o >= 0 && o < (int64_t) scales.size()) {
                hits[(size_t) o]++;
            }
        }
    }
    for (size_t i = 0; i < hits.size(); i++) {
        CHECK(hits[i] == 1, "k=%d rows=%d: scale byte %zu is the scale of %d groups", k, bank_rows, i, hits[i]);
    }
    // a scale with the sign bit is reported
    src[0][0] = 0x85;
    CHECK(localai_ext_moe_repack_ref(src[0].data(), row_bytes, k, rows, 0, codes.data(), scales.data()) == 1, "a scale with the sign bit was not reported");
}

static void test_planes_mxfp4(const int k, const int rows, const int span, std::mt19937 & rng) {
    const int64_t row_bytes = (int64_t) k/32*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES;
    std::vector<uint8_t> codes((size_t) localai_ext_moe_code_bytes(rows, k), 0xAA);
    std::vector<uint8_t> scales((size_t) localai_ext_moe_scale_bytes(rows, k), 0xFF);
    std::vector<uint8_t> src((size_t) rows*row_bytes);
    for (uint8_t & v : src) {
        v = (uint8_t) rng();
    }
    // E8M0 scales in [top - span, top], top = 127 + 3: a matrix of values around one
    const int top = 130;
    for (int r = 0; r < rows; r++) {
        for (int b = 0; b < k/32; b++) {
            src[(size_t) r*row_bytes + b*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES] = (uint8_t) (top - (int) (rng() % (unsigned) (span + 1)));
        }
    }
    src[0] = (uint8_t) top;
    float factor = 0.0f;
    const int64_t lost = localai_ext_moe_repack_mxfp4_ref(src.data(), row_bytes, k, rows, 0, codes.data(), scales.data(), &factor);
    CHECK(factor == std::ldexp(1.0f, top - 135), "MXFP4 k=%d: factor %g of the matrix", k, factor);
    int64_t want_lost = 0;
    for (int r = 0; r < rows; r++) {
        for (int b = 0; b < k/32; b++) {
            const uint8_t * blk = src.data() + (size_t) r*row_bytes + b*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES;
            bool nonzero = false;
            for (int j = 0; j < 16; j++) {
                nonzero = nonzero || (blk[1 + j] & 0x77) != 0;
            }
            const bool below = blk[0] < top - 17;
            want_lost += below && nonzero;
            for (int j = 0; j < 32; j++) {
                const float want = below ? 0.0f : localai_ext_moe_mxfp4_value(src.data() + (size_t) r*row_bytes, b*32 + j);
                const float got  = localai_ext_moe_plane_value(codes.data(), scales.data(), r, b*32 + j, k)*factor;
                CHECK(want == got, "MXFP4 k=%d row=%d value=%d (scale %d): %g in the block, %g in the planes", k, r, b*32 + j, blk[0], want, got);
            }
        }
    }
    CHECK(lost == want_lost, "MXFP4 k=%d span=%d: %lld blocks reported below the range, %lld expected", k, span, (long long) lost, (long long) want_lost);
    // the codes of a block: value j low nibble of byte j, value j + 16 high nibble
    uint8_t blk[LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES] = { 127 };
    for (int j = 0; j < 16; j++) {
        blk[1 + j] = (uint8_t) (j | ((15 - j) << 4));
    }
    for (int j = 0; j < 32; j++) {
        const float want = localai_ext_moe_e2m1(j < 16 ? j : 15 - (j - 16));
        CHECK(localai_ext_moe_mxfp4_value(blk, j) == want, "MXFP4 value %d of a block with scale 2^0", j);
    }
    // a scale that is not a number is reported
    src[0] = 0xFF;
    CHECK(localai_ext_moe_repack_mxfp4_ref(src.data(), row_bytes, k, rows, 0, codes.data(), scales.data(), &factor) == -1, "E8M0 0xFF was not reported");
    // the E4M3 codes of the powers of two
    for (int x = -9; x <= 8; x++) {
        CHECK(localai_ext_moe_e4m3(localai_ext_moe_pow2_e4m3(x)) == std::ldexp(1.0f, x), "E4M3 code of 2^%d", x);
    }
    CHECK(localai_ext_moe_pow2_e4m3(-10) == 0, "2^-10 is below E4M3");
    CHECK(localai_ext_moe_mxfp4_matrix_scale(0) == std::ldexp(1.0f, -135) && localai_ext_moe_mxfp4_matrix_scale(254) == std::ldexp(1.0f, 119),
        "factor of the matrix at the ends of E8M0");
}

static void test_codes() {
    // value i of a group is the nibble i: byte i low for i < 8, byte i - 8 high otherwise
    for (int i = 0; i < 16; i++) {
        for (int v = 1; v < 16; v++) {
            const uint64_t q = (uint64_t) v << (i < 8 ? 8*i : 8*(i - 8) + 4);
            const uint64_t c = localai_ext_moe_repack_codes(q);
            const uint64_t want = (uint64_t) v << (8*(i/2) + 4*(i & 1));
            CHECK(c == want, "value %d code %d: plane word %016llx, expected %016llx", i, v, (unsigned long long) c, (unsigned long long) want);
        }
    }
    static const float e2m1[8] = { 0.0f, 0.5f, 1.0f, 1.5f, 2.0f, 3.0f, 4.0f, 6.0f };
    for (int c = 0; c < 16; c++) {
        CHECK(localai_ext_moe_e2m1(c) == ((c & 8) ? -e2m1[c & 7] : e2m1[c & 7]), "E2M1 code %d", c);
    }
    CHECK(localai_ext_moe_e4m3(0x38) == 1.0f, "E4M3 0x38 is 1");
    CHECK(localai_ext_moe_e4m3(0x7E) == 448.0f, "E4M3 0x7E is 448");
    CHECK(localai_ext_moe_e4m3(0x01) == 0.001953125f, "E4M3 0x01 is 2^-9");
    CHECK(localai_ext_moe_e4m3(0x08) == 0.015625f, "E4M3 0x08 is 2^-6");
    CHECK(localai_ext_moe_e4m3(0x7F) == 0.0f && localai_ext_moe_e4m3(0) == 0.0f, "E4M3 NaN and 0 read as 0");
    for (int c = 1; c < 0x7E; c++) {
        CHECK(localai_ext_moe_e4m3((uint8_t) c) < localai_ext_moe_e4m3((uint8_t) (c + 1)), "E4M3 grows with the code at %d", c);
    }
}

static void test_route(const int n_tokens, const int top_k, const int n_expert, const int stride, const int columns, const int skip_every, std::mt19937 & rng) {
    std::vector<int> ids((size_t) n_tokens*stride, -7);
    int valid = 0;
    for (int t = 0; t < n_tokens; t++) {
        for (int s = 0; s < top_k; s++) {
            int e = (int) (rng() % n_expert);
            if (n_expert >= 4 && rng() % 2 == 0) {
                e %= 4; // skewed: a few experts with many jobs
            }
            if (skip_every > 0 && (int) (rng() % skip_every) == 0) {
                e = rng() % 2 == 0 ? -1 : n_expert + (int) (rng() % 3);
            }
            ids[(size_t) t*stride + s] = e;
            valid += e >= 0 && e < n_expert;
        }
    }
    const localai_ext_moe_route r = localai_ext_moe_route_ref(ids.data(), stride, n_tokens, top_k, n_expert, columns);
    CHECK(r.offsets[n_expert] == valid && (int) r.assignments.size() == valid, "route: %d packed assignments, %d valid slots", r.offsets[n_expert], valid);
    std::vector<int> seen((size_t) n_tokens*top_k, 0);
    for (int e = 0; e < n_expert; e++) {
        CHECK(r.offsets[e + 1] - r.offsets[e] == r.counts[e], "route: offsets and counts of expert %d", e);
        for (int c = r.offsets[e]; c < r.offsets[e + 1]; c++) {
            const int a = r.assignments[c];
            CHECK(a >= 0 && a < n_tokens*top_k, "route: assignment %d out of range", a);
            if (a < 0 || a >= n_tokens*top_k) {
                continue;
            }
            CHECK(ids[(size_t) (a/top_k)*stride + a % top_k] == e, "route: assignment %d is in the list of expert %d", a, e);
            seen[a]++;
        }
    }
    for (int a = 0; a < n_tokens*top_k; a++) {
        const int e = ids[(size_t) (a/top_k)*stride + a % top_k];
        CHECK(seen[a] == (e >= 0 && e < n_expert ? 1 : 0), "route: slot %d of expert %d is packed %d times", a, e, seen[a]);
    }
    // the jobs
    CHECK(r.job_experts.size() == r.job_columns.size(), "route: job lists");
    CHECK((int) r.job_experts.size() <= localai_ext_moe_jobs_cap((int64_t) n_tokens*top_k, n_expert, columns), "route: %zu jobs, more than the bound %d",
        r.job_experts.size(), localai_ext_moe_jobs_cap((int64_t) n_tokens*top_k, n_expert, columns));
    std::vector<int> covered(valid, 0);
    for (size_t j = 0; j < r.job_experts.size(); j++) {
        const int e = r.job_experts[j];
        const int n = std::min(columns, r.counts[e] - r.job_columns[j]);
        CHECK(n > 0 && r.job_columns[j] % columns == 0, "route: job %zu of expert %d is empty or not aligned", j, e);
        for (int c = 0; c < n; c++) {
            covered[r.offsets[e] + r.job_columns[j] + c]++;
        }
    }
    for (int c = 0; c < valid; c++) {
        CHECK(covered[c] == 1, "route: packed assignment %d is in %d jobs", c, covered[c]);
    }
}

int main() {
    std::mt19937 rng(20261224);
    test_codes();
    test_planes(2048, 512, 2, rng);  // gate and up of a 2048-wide model with 512 rows per expert
    test_planes(512, 2048, 1, rng);  // its down matrix
    test_planes(256, 256, 2, rng);
    test_planes(1024, 768, 1, rng);
    test_planes(64, 128, 2, rng);
    test_planes_mxfp4(768, 256, 12, rng);   // up of NemoChonk Nano (fewer rows): all blocks in range
    test_planes_mxfp4(4096, 128, 12, rng);  // its down matrix
    test_planes_mxfp4(256, 128, 30, rng);   // blocks below the range
    test_route(2048, 8, 256, 8, 128, 0, rng);
    test_route(2048, 8, 256, 13, 128, 9, rng);
    test_route(1, 8, 256, 8, 128, 0, rng);
    test_route(333, 4, 32, 4, 128, 5, rng);
    test_route(4096, 1, 96, 3, 128, 0, rng);
    test_route(50, 6, 32, 6, 16, 2, rng);
    if (failures != 0) {
        printf("localai-ext-moe-layout-test: %d failures\n", failures);
        return 1;
    }
    printf("localai-ext-moe-layout-test: ok\n");
    return 0;
}
