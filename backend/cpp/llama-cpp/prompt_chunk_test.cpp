// SPDX-License-Identifier: MIT
#include "prompt_chunk.h"

#include <cstdio>

static int failures = 0;
static void expect(bool cond, const char * what) {
    if (!cond) {
        std::fprintf(stderr, "FAIL: %s\n", what);
        failures++;
    }
}

using namespace llama_grpc;

static prompt_chunk_in base(const char * env) {
    prompt_chunk_in in;
    in.env = env; in.batch_managed = true; in.n_batch = 2048; in.n_ubatch = 2048; in.n_ctx = 32768; in.gpu = true;
    return in;
}

int main() {
    expect(prompt_chunk_target(base(nullptr)) == 0, "unset: no change");
    expect(prompt_chunk_target(base("")) == 0, "empty: no change");
    expect(prompt_chunk_target(base("0")) == 0, "0: no change");
    expect(prompt_chunk_target(base("false")) == 0, "false: no change");
    expect(prompt_chunk_target(base("1")) == prompt_chunk_default, "1: the default chunk");
    expect(prompt_chunk_target(base("true")) == prompt_chunk_default, "true: the default chunk");
    expect(prompt_chunk_target(base("4096")) == 4096, "a size of 256 or more is taken as it is");
    expect(prompt_chunk_target(base("16")) == prompt_chunk_default, "a small number is the default");
    {
        auto in = base("1"); in.batch_managed = false;
        expect(prompt_chunk_target(in) == 0, "a batch the user set stays");
    }
    {
        auto in = base("1"); in.n_ubatch = 512;
        expect(prompt_chunk_target(in) == 0, "a micro-batch the user set stays");
    }
    {
        auto in = base("1"); in.gpu = false;
        expect(prompt_chunk_target(in) == 0, "a CPU model stays");
    }
    {
        auto in = base("1"); in.embedding = true;
        expect(prompt_chunk_target(in) == 0, "an embedding model stays");
    }
    {
        auto in = base("1"); in.n_ctx = 4096;
        expect(prompt_chunk_target(in) == 4096, "the chunk is capped by the context");
    }
    {
        auto in = base("1"); in.n_ctx = 2048;
        expect(prompt_chunk_target(in) == 0, "a context not above the batch gives no change");
    }
    {
        auto in = base("1"); in.n_batch = 16384; in.n_ubatch = 16384;
        expect(prompt_chunk_target(in) == 0, "a batch above the chunk stays");
    }
    if (failures == 0) {
        std::printf("prompt_chunk_test: ok\n");
    }
    return failures == 0 ? 0 : 1;
}
