// SPDX-License-Identifier: MIT
#include "localai-top-k-chunk.h"

static_assert(localai_top_k_chunk_rows(512, true, 512, 16384, 2048) == 128);
static_assert(localai_top_k_chunk_rows(512, true, 512, 65536, 2048) == 88);
static_assert(localai_top_k_chunk_rows(512, true, 512, 65537, 2048) == 87);
static_assert(localai_top_k_chunk_rows(512, true, 512, 1048576, 2048) == 5);
static_assert(localai_top_k_chunk_rows(3, true, 512, 1048576, 2048) == 3);

static_assert(localai_top_k_chunk_rows(512, false, 512, 65536, 2048) == 512);
static_assert(localai_top_k_chunk_rows(512, true, 512, 16383, 2048) == 512);
static_assert(localai_top_k_chunk_rows(512, true, 512, 1048577, 2048) == 512);
static_assert(localai_top_k_chunk_rows(511, true, 511, 65536, 2048) == 511);
static_assert(localai_top_k_chunk_rows(513, true, 513, 65536, 2048) == 513);
static_assert(localai_top_k_chunk_rows(512, true, 512, 65536, 2047) == 512);
static_assert(localai_top_k_chunk_rows(512, true, 512, 65536, 2049) == 512);
