// SPDX-License-Identifier: MIT
#include "engram_placement.h"
#include "ggml-backend-impl.h"
#include "localai-fit-auto.h"
#include <cstdio>
#include <stdexcept>

namespace {
ggml_backend_dev_t cpu_only[] = {nullptr};
void require(bool ok, const char * why) {
    if (!ok) throw std::runtime_error(why);
}

// Ask each architecture to describe its own tensors, then serialize them to a
// small GGUF. Measurement below reopens the file with the real weight loader
// (the virtual-tensor creation path itself does not run lazy placement).
void fixture(const std::string & path, const std::string & arch) {
    auto meta = gguf_init_empty();
    gguf_set_val_str(meta, "general.architecture", arch.c_str());
    gguf_set_val_str(meta, "tokenizer.ggml.model", "none");
    auto key = [&](const char * name) { return arch + "." + name; };
    auto u32 = [&](const char * name, uint32_t v) { gguf_set_val_u32(meta, key(name).c_str(), v); };
    u32("context_length", 128); u32("embedding_length", 64); u32("block_count", 2);
    u32("feed_forward_length", 128); u32("attention.head_count", 1); u32("attention.head_count_kv", 1);
    u32("attention.sliding_window", 64); u32("vocab_size", 256);
    gguf_set_val_f32(meta, key("attention.layer_norm_rms_epsilon").c_str(), 1e-5f);
    if (arch == "gemma4") {
        const uint32_t swa[] = {1, 0};
        gguf_set_arr_data(meta, key("attention.sliding_window_pattern").c_str(), GGUF_TYPE_UINT32, swa, 2);
        u32("attention.key_length_swa", 64); u32("attention.value_length_swa", 64);
        u32("embedding_length_per_layer_input", 256);
    }
    auto mp = llama_model_default_params();
    mp.devices = cpu_only;
    mp.n_gpu_layers = 0;
    auto fill = [](ggml_tensor * t, void * data) {
        auto ctx = static_cast<gguf_context *>(data);
        if (gguf_find_tensor(ctx, t->name) >= 0) return;
        ggml_backend_tensor_memset(t, 0, 0, ggml_nbytes(t));
        gguf_add_tensor(ctx, t);
    };
    auto tensors = gguf_init_empty();
    gguf_set_kv(tensors, meta);
    auto model = llama_model_init_from_user(meta, fill, tensors, mp);
    require(model && gguf_write_to_file(tensors, path.c_str(), false), "fixture creation failed");
    llama_model_free(model);
    gguf_free(tensors);
    gguf_free(meta);
}


// A test device that looks like an integrated GPU of ROCm or Vulkan: no mmap
// capability, a memory total that equals the RAM, buffers in system memory.
struct fake_igpu {
    ggml_backend_buffer_type buft;
    ggml_backend_device dev;
    ggml_backend_dev_t cpu;
    size_t total;
    static fake_igpu & self(ggml_backend_dev_t d) { return *static_cast<fake_igpu *>(d->context); }
    fake_igpu(size_t total_bytes) : cpu(ggml_backend_dev_by_type(GGML_BACKEND_DEVICE_TYPE_CPU)), total(total_bytes) {
        buft = *ggml_backend_cpu_buffer_type();
        buft.device = &dev;
        buft.iface.get_name = [](ggml_backend_buffer_type_t) { return "fake-igpu"; };
        buft.iface.alloc_buffer = [](ggml_backend_buffer_type_t b, size_t n) {
            return ggml_backend_cpu_buffer_type()->iface.alloc_buffer(b, n);
        };
        dev = *cpu;
        dev.context = this;
        dev.iface.get_name = [](ggml_backend_dev_t) { return "FakeIGPU0"; };
        dev.iface.get_memory = [](ggml_backend_dev_t d, size_t * free, size_t * tot) { *free = *tot = self(d).total; };
        dev.iface.get_type = [](ggml_backend_dev_t) { return GGML_BACKEND_DEVICE_TYPE_IGPU; };
        dev.iface.get_props = [](ggml_backend_dev_t d, ggml_backend_dev_props * props) {
            self(d).cpu->iface.get_props(self(d).cpu, props);
            props->name = "FakeIGPU0";
            props->type = GGML_BACKEND_DEVICE_TYPE_IGPU;
            props->caps.mmap_support = false; // what the HIP and Vulkan integrated GPUs report
            props->caps.buffer_from_host_ptr = false;
            props->memory_free = props->memory_total = self(d).total;
        };
        dev.iface.get_buffer_type = [](ggml_backend_dev_t d) { return &self(d).buft; };
        dev.iface.supports_buft = [](ggml_backend_dev_t d, ggml_backend_buffer_type_t b) { return b == &self(d).buft || ggml_backend_buft_is_host(b); };
        dev.iface.buffer_from_host_ptr = nullptr;
        dev.iface.init_backend = [](ggml_backend_dev_t d, const char * params) { return self(d).cpu->iface.init_backend(self(d).cpu, params); };
        ggml_backend_device_register(&dev);
    }
};

void exercise(const std::string & arch, bool marked) {
    common_params p;
    p.model.path = arch + "-engram-test.gguf";
    fixture(p.model.path, arch);
    p.fit_params_target.assign(llama_max_devices(), 0);
    auto mp = llama_model_default_params();
    mp.devices = cpu_only;
    mp.n_gpu_layers = 0;
    auto cp = llama_context_default_params();
    cp.n_ctx = cp.n_batch = cp.n_ubatch = 64;
    const auto meta = engram_fit::inspect(p.model.get_paths());
    require(meta.bytes != 0, "both models must have the same-named table");
    size_t mapped = 0;
    auto rows = common_fit_measure(p.model.get_paths(), &mp, &cp, nullptr, nullptr, GGML_LOG_LEVEL_ERROR, &mapped);
    require(!mapped, "small table must not be lazy under AUTO");
    size_t need = 0;
    for (const auto & r : rows) need += r.model + r.context + r.compute;
    auto lazy = mp;
    lazy.lazy_mode = LLAMA_LAZY_MODE_ON;
    common_fit_measure(p.model.get_paths(), &lazy, &cp, nullptr, nullptr, GGML_LOG_LEVEL_ERROR, &mapped);
    require(mapped == (marked ? meta.bytes : 0), "wrong loader eligibility");
    require(engram_fit::place(meta, p, mp, cp, need - meta.bytes / 2, 0, true) == marked, "wrong fit decision");
    require(mp.lazy_mode == (marked ? LLAMA_LAZY_MODE_ON : LLAMA_LAZY_MODE_AUTO), "wrong load mode");
    if (marked) require(p.localai_fit.reasons.back().find("policy=file-backed") != std::string::npos, "not a fit intervention");
    if (marked) {
        // A distinct buffer type with a CPU allocator stands in for a device:
        // no GPU is needed to observe whether the loader honored the override.
        auto device_buffer = *ggml_backend_cpu_buffer_type();
        device_buffer.iface.get_name = [](ggml_backend_buffer_type_t) { return "test-device"; };
        int allocations = 0;
        device_buffer.context = &allocations;
        device_buffer.iface.alloc_buffer = [](ggml_backend_buffer_type_t b, size_t n) {
            ++*static_cast<int *>(b->context);
            return ggml_backend_cpu_buffer_type()->iface.alloc_buffer(b, n);
        };
        llama_model_tensor_buft_override overrides[] = {{"^per_layer_token_embd", &device_buffer}, {nullptr, nullptr}};
        lazy.tensor_buft_overrides = overrides;
        common_fit_measure(p.model.get_paths(), &lazy, &cp, nullptr, nullptr, GGML_LOG_LEVEL_ERROR, &mapped);
        require(mapped == 0, "no_alloc ignored explicit device override");
        allocations = 0;
        auto model = llama_model_load_from_file(p.model.path.c_str(), lazy);
        require(model && allocations, "real load ignored explicit device override");
        llama_model_free(model);
        overrides[0].buft = ggml_backend_cpu_buffer_type();
        common_fit_measure(p.model.get_paths(), &lazy, &cp, nullptr, nullptr, GGML_LOG_LEVEL_ERROR, &mapped);
        require(mapped == meta.bytes, "explicit CPU lazy recipe lost its mapping");
    }
    std::remove(p.model.path.c_str());
}

// The decision on a device that reports no mmap support and shares the RAM,
// with and without a draft model that competes for the same memory.
void exercise_igpu() {
    fake_igpu igpu(size_t(8) << 30);
    ggml_backend_dev_t devs[] = {&igpu.dev, nullptr};
    common_params p;
    p.model.path = "gemma4-igpu-test.gguf";
    const std::string draft_path = "gemma3n-igpu-draft-test.gguf";
    fixture(p.model.path, "gemma4");
    fixture(draft_path, "gemma3n");
    p.fit_params_target.assign(llama_max_devices(), 0);
    auto mp = llama_model_default_params();
    mp.devices = devs;
    mp.n_gpu_layers = 99;
    auto cp = llama_context_default_params();
    cp.n_ctx = cp.n_batch = cp.n_ubatch = 64;
    const auto meta = engram_fit::inspect(p.model.get_paths());
    size_t mapped = 0;
    auto sum = [](const std::vector<common_memory_breakdown_row> & rows) {
        size_t n = 0;
        for (const auto & r : rows) n += r.model + r.context + r.compute;
        return n;
    };
    const auto target_rows = common_fit_measure(p.model.get_paths(), &mp, &cp, nullptr, nullptr, GGML_LOG_LEVEL_ERROR, &mapped);
    bool on_device = false;
    for (const auto & r : target_rows) on_device |= r.kind == common_memory_breakdown_row::DEVICE;
    require(on_device, "the test device carries no weights");
    require(!mapped, "AUTO must not map a small table");
    const size_t need = sum(target_rows);
    p.speculative.draft.mparams.path = draft_path;
    p.speculative.draft.devices = {&igpu.dev, nullptr};
    p.speculative.draft.n_gpu_layers = 99;
    const size_t extra = sum(engram_fit::measure_extra(p, cp).rows);
    require(extra > 0, "the draft model is not measured");
    p.speculative.draft.mparams.path.clear();

    auto run = [&](bool draft, size_t available) {
        p.speculative.draft.mparams.path = draft ? draft_path : "";
        auto m = mp;
        const bool placed = engram_fit::place(meta, p, m, cp, available, 0, true);
        require(placed == (m.lazy_mode == LLAMA_LAZY_MODE_ON), "decision and load mode disagree");
        return placed;
    };
    const size_t table = meta.bytes;
    require(run(false, need - table / 2), "no draft: table must be file-backed when only that relieves memory");
    require(!run(false, need), "no draft: the table fits, nothing changes");
    require(run(true, need + extra - table / 2), "with a draft: the draft must count and the table become file-backed");
    require(!run(true, need + extra), "with a draft: everything fits, nothing changes");
    require(!run(true, need + extra - table - 1), "with a draft: not even a file-backed table fits");
    require(!run(false, need - table - 1), "no draft: not even a file-backed table fits");
    std::remove(p.model.path.c_str());
    std::remove(draft_path.c_str());
}
}

int main(int argc, char ** argv) {
    if (argc == 2 && std::string(argv[1]) == "stream-default") {
        require(localai_resolve_fit_stream(common_params{}) == LOCALAI_FIT_STREAM_AUTO, "invalid/empty stream mode must retain AUTO");
        return 0;
    }
    ggml_backend_load_all();
    exercise("gemma4", true);
    exercise("gemma3n", false);
    exercise_igpu();
}
