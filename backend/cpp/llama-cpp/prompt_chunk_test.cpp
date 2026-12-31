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
    expect(prompt_chunk_target(base(nullptr)) == 0, "unset without the node: no change");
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
        // The user set ubatch to the same number as the batch (2048 and 2048): the sizes alone cannot tell it
        // from the default, the option does.
        auto in = base("1"); in.ubatch_option = true;
        expect(prompt_chunk_target(in) == 0, "a micro-batch the user set to the batch size stays");
        in.env = "4096";
        expect(prompt_chunk_target(in) == 0, "an explicit size does not raise a micro-batch the user set");
        in.env = nullptr; in.moe_fp4 = true;
        expect(prompt_chunk_target(in) == 0, "the node rule does not raise a micro-batch the user set");
        in.ubatch_option = false;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "the same load without the option gets the chunk");
        expect(!prompt_chunk_ubatch_is_default([] { auto x = base("1"); x.ubatch_option = true; return x; }()),
            "ubatch_is_default is false when the option is set");
        expect(prompt_chunk_ubatch_is_default(base("1")), "ubatch_is_default is true for the batch the load chose");
        expect(!prompt_chunk_ubatch_is_default([] { auto x = base("1"); x.n_ubatch = 512; return x; }()),
            "ubatch_is_default is false for another size");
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
    // Unset follows the localai.moe.fp4 node.
    {
        auto in = base(nullptr); in.moe_fp4 = true;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "unset with the node: the default chunk");
        in.env = "";
        expect(prompt_chunk_target(in) == prompt_chunk_default, "empty with the node: the default chunk");
        in.env = "0";
        expect(prompt_chunk_target(in) == 0, "0 wins over the node");
        in.env = "false";
        expect(prompt_chunk_target(in) == 0, "false wins over the node");
        in.env = nullptr; in.batch_managed = false;
        expect(prompt_chunk_target(in) == 0, "unset with the node: a batch the user set stays");
        in.batch_managed = true; in.n_ctx = 2048;
        expect(prompt_chunk_target(in) == 0, "unset with the node: a context not above the batch gives no change");
        in.n_ctx = 32768; in.n_parallel = 8;
        expect(prompt_chunk_target(in) == 0, "unset with the node: several slots keep 2048");
        in.n_parallel = 2;
        expect(prompt_chunk_target(in) == 0, "unset with the node: two slots keep 2048");
        in.env = "1";
        expect(prompt_chunk_target(in) == prompt_chunk_default, "1 works with several slots");
        in.env = "8192"; in.n_parallel = 8;
        expect(prompt_chunk_target(in) == 8192, "a size works with several slots");
        in.env = nullptr; in.n_parallel = 1;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "unset with the node and one slot: the default chunk");
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == 0, "one slot: no step limit");
    }
    // Several slots with the step limit (localai_prompt_chunk_slots).
    {
        auto in = base(nullptr); in.moe_fp4 = true; in.n_parallel = 8; in.step_cap = true;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "unset with the node, 8 slots and the step limit: the chunk");
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == 2048, "8 slots: a step holds 2048 while a slot decodes");
        in.moe_fp4 = false;
        expect(prompt_chunk_target(in) == 0, "unset without the node: no change, also with the step limit");
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == 0, "no chunk: no step limit");
        in.env = "1";
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == 2048, "1 with 8 slots: the step limit");
        in.step_cap = false;
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == 0, "1 with 8 slots and the switch off: no step limit, as before");
        in.env = nullptr; in.moe_fp4 = true;
        expect(prompt_chunk_target(in) == 0, "unset with the node and the switch off: several slots keep 2048");
        in.env = "0"; in.step_cap = true;
        expect(prompt_chunk_target(in) == 0, "0 wins with the step limit");
        expect(prompt_chunk_slots_on(nullptr) && prompt_chunk_slots_on("1") && prompt_chunk_slots_on("true"), "the switch is on unless 0");
        expect(!prompt_chunk_slots_on("0") && !prompt_chunk_slots_on("false"), "0 and false turn the switch off");
    }
    // Unset, the rule of the device class (device class and architecture measured): one slot, or several with the step limit.
    {
        auto in = base(nullptr); in.one_slot_rule = true;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "unset, one slot, rule admits: the default chunk");
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == 0, "one slot rule: no step limit");
        in.n_parallel = 2;
        expect(prompt_chunk_target(in) == 0, "unset, rule of the device class, two slots without the step limit: 2048");
        in.n_parallel = 2; in.step_cap = true;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "unset, rule of the device class, two slots with the step limit: the default chunk");
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == in.n_batch, "two slots: a step holds the batch while a slot decodes");
        in.n_parallel = 8; in.step_cap = true;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "unset, rule of the device class, 8 slots with the step limit (paged serving default): the default chunk");
        expect(prompt_chunk_step_cap(in, prompt_chunk_target(in)) == 2048, "8 slots: a step holds 2048 tokens while a slot decodes");
        in.n_batch = 512; in.n_ubatch = 512;
        expect(prompt_chunk_target(in) == 0, "8 slots: a batch of 512 that LocalAI picked for the memory stays");
        in.n_batch = 2048; in.n_ubatch = 2048;
        in.ubatch_option = true;
        expect(prompt_chunk_target(in) == 0, "8 slots: a micro-batch the user set stays");
        in.ubatch_option = false; in.one_slot_rule = false;
        expect(prompt_chunk_target(in) == 0, "8 slots with the step limit, rule does not admit: 2048");
        in.one_slot_rule = true;
        in.n_parallel = 8; in.step_cap = false;
        expect(prompt_chunk_target(in) == 0, "unset, rule of the device class, 8 slots without the step limit: 2048");
        in.n_parallel = 1; in.ubatch_option = true;
        expect(prompt_chunk_target(in) == 0, "rule for one slot: a micro-batch the user set, even equal to the batch, stays");
        in.ubatch_option = false;
        expect(prompt_chunk_target(in) == prompt_chunk_default, "rule for one slot: without the option the chunk is back");
        in.n_parallel = 1; in.step_cap = false; in.env = "0";
        expect(prompt_chunk_target(in) == 0, "0 wins over the rule for one slot");
        in.env = "false";
        expect(prompt_chunk_target(in) == 0, "false wins over the rule for one slot");
        in.env = nullptr; in.batch_managed = false;
        expect(prompt_chunk_target(in) == 0, "rule for one slot: a batch the user set stays");
        in.batch_managed = true; in.embedding = true;
        expect(prompt_chunk_target(in) == 0, "rule for one slot: an embedding model stays");
        in.embedding = false; in.gpu = false;
        expect(prompt_chunk_target(in) == 0, "rule for one slot: a CPU model stays");
        in.gpu = true; in.n_ctx = 3000;
        expect(prompt_chunk_target(in) == 3000, "rule for one slot: capped by the context");
        in.n_ctx = 32768; in.n_batch = 512; in.n_ubatch = 512;
        expect(prompt_chunk_target(in) == 0, "rule for one slot: a batch of 512 that LocalAI picked for the memory stays");
        in.env = "1";
        expect(prompt_chunk_target(in) == prompt_chunk_default, "1 still raises a batch of 512");
        in.env = nullptr; in.n_batch = 2048; in.n_ubatch = 2048; in.one_slot_rule = false;
        expect(prompt_chunk_target(in) == 0, "unset, one slot, rule does not admit: 2048");
        expect(prompt_chunk_arch_measured("qwen4exp") && prompt_chunk_arch_measured("nemochonk"), "the measured architectures");
        expect(!prompt_chunk_arch_measured("llama") && !prompt_chunk_arch_measured("qwen3moe") && !prompt_chunk_arch_measured(""),
               "other architectures are not measured");
    }
    {
        const uint64_t GiB = 1ull << 30;
        prompt_chunk_moe_fp4_in m;
        m.env = "1"; m.gb10 = true; m.expert_bytes = 17 * GiB; m.model_bytes = 21 * GiB; m.free_bytes = 110 * GiB;
        expect(prompt_chunk_moe_fp4_expected(m), "the node on a GB10 with free memory");
        auto t = m; t.env = "true";
        expect(prompt_chunk_moe_fp4_expected(t), "true asks for the node");
        t.env = "2";
        expect(prompt_chunk_moe_fp4_expected(t), "2 (measurement) asks for the node");
        t.env = nullptr;
        expect(!prompt_chunk_moe_fp4_expected(t), "unset: the node is off");
        t.env = "0";
        expect(!prompt_chunk_moe_fp4_expected(t), "0: the node is off");
        t = m; t.gb10 = false;
        expect(!prompt_chunk_moe_fp4_expected(t), "another GPU keeps the stock micro-batch");
        t = m; t.expert_bytes = 0;
        expect(!prompt_chunk_moe_fp4_expected(t), "no NVFP4 experts: no node");
        t = m; t.free_bytes = 0;
        expect(!prompt_chunk_moe_fp4_expected(t), "unknown free memory: off");
        t = m; t.free_bytes = t.model_bytes + 2 * t.expert_bytes + prompt_chunk_moe_fp4_margin;
        expect(prompt_chunk_moe_fp4_expected(t), "free memory at the limit");
        t.free_bytes -= 1;
        expect(!prompt_chunk_moe_fp4_expected(t), "free memory below the limit");
    }
    if (failures == 0) {
        std::printf("prompt_chunk_test: ok\n");
    }
    return failures == 0 ? 0 : 1;
}
