// SPDX-License-Identifier: MIT
// Unit test of prompt_sweep.h: g++ -std=c++17 prompt_sweep_test.cpp && ./a.out

#include "prompt_sweep.h"

#include <cstdio>

using namespace localai_prompt_sweep;

static int failed = 0;

#define CHECK(x) do { if (!(x)) { std::printf("%s:%d: %s\n", __FILE__, __LINE__, #x); failed++; } } while (0)

static input base() {
    input in;
    in.arch      = "deepseek41";
    in.moe_cache = true;
    in.n_ctx     = 131072;
    in.n_batch   = 2048;
    in.n_ubatch  = 2048;
    return in;
}

int main() {
    CHECK(batch_size(base()) == 16384);
    { auto in = base(); in.env = "";      CHECK(batch_size(in) == 16384); }
    { auto in = base(); in.env = "1";     CHECK(batch_size(in) == 16384); }
    { auto in = base(); in.env = "true";  CHECK(batch_size(in) == 16384); }
    { auto in = base(); in.env = "0";     CHECK(batch_size(in) == 2048); }
    { auto in = base(); in.env = "false"; CHECK(batch_size(in) == 2048); }
    { auto in = base(); in.env = "32768"; CHECK(batch_size(in) == 32768); }
    { auto in = base(); in.env = "10000"; CHECK(batch_size(in) == 8192); }   // whole micro-batches
    { auto in = base(); in.env = "512";   CHECK(batch_size(in) == 2048); }   // never below the batch
    { auto in = base(); in.n_ctx = 5000;  CHECK(batch_size(in) == 4096); }
    { auto in = base(); in.n_ctx = 0;     CHECK(batch_size(in) == 16384); }
    { auto in = base(); in.arch = "deepseek4";  CHECK(batch_size(in) == 2048); }
    { auto in = base(); in.moe_cache = false;   CHECK(batch_size(in) == 2048); }
    { auto in = base(); in.embeddings = true;   CHECK(batch_size(in) == 2048); }
    { auto in = base(); in.drafter = true;      CHECK(batch_size(in) == 2048); }
    { auto in = base(); in.n_ubatch = 0;        CHECK(batch_size(in) == 2048); }
    { auto in = base(); in.n_batch = 32768;     CHECK(batch_size(in) == 32768); }

    CHECK(step_batch(16384, 2048, 1) == 16384);
    CHECK(step_batch(16384, 2048, 2) == 2048);
    CHECK(step_batch(2048, 2048, 4) == 2048);
    CHECK(step_batch(1024, 2048, 4) == 1024); // the context may cap the batch

    std::printf(failed ? "FAILED: %d\n" : "OK\n", failed);
    return failed != 0;
}
