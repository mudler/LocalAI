// SPDX-License-Identifier: MIT
#include "localai-top-k-chunk.h"

#include <cstddef>

constexpr size_t MiB = 1024 * 1024;

// GB10 (24 MiB of L2): a budget of 16 MiB of scores per chunk
static_assert(localai_top_k_chunk_rows(4096, true, 24 * MiB, 16384) == 256);
static_assert(localai_top_k_chunk_rows(4096, true, 24 * MiB, 12288) == 320);
static_assert(localai_top_k_chunk_rows(4096, true, 24 * MiB, 8192) == 512);
static_assert(localai_top_k_chunk_rows(4096, true, 24 * MiB, 4096) == 512);   // at most 512 rows
static_assert(localai_top_k_chunk_rows(512, true, 24 * MiB, 65536) == 64);
static_assert(localai_top_k_chunk_rows(512, true, 24 * MiB, 65537) == 63);     // 64 rows or fewer: no rounding
static_assert(localai_top_k_chunk_rows(512, true, 24 * MiB, 1048576) == 4);
static_assert(localai_top_k_chunk_rows(512, true, 24 * MiB, 16777216) == 1);   // never below one row
static_assert(localai_top_k_chunk_rows(3, true, 24 * MiB, 1048576) == 3);      // the histogram bound still wins

// off, narrow tables and an unknown L2 keep the histogram bound
static_assert(localai_top_k_chunk_rows(4096, false, 24 * MiB, 16384) == 4096);
static_assert(localai_top_k_chunk_rows(4096, true, 24 * MiB, 4095) == 4096);
static_assert(localai_top_k_chunk_rows(4096, true, 0, 16384) == 4096);
