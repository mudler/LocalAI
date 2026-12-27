// SPDX-License-Identifier: MIT
#pragma once

#include "engram_fit.h"
#include "engram_metadata.h"
#include "common.h"
#include "fit.h"
#include "localai-moe-stream-fit.h"
#include "log.h"
#include "speculative.h"
#include <cstdlib>
#include <limits>
#include <cstring>
#include <regex>

namespace engram_fit {
// What a draft model, or the MTP context of the target, adds to the load. The
// general fit counts it too (common_fit_params, `extra`): both are allocated
// next to the target and compete for the same memory.
struct extra_model {
    std::vector<common_memory_breakdown_row> rows;
    bool shares_model = false; // an MTP context runs on the weights of the target
};

inline extra_model measure_extra(const common_params & p, const llama_context_params & cp) {
    extra_model x;
    const bool dft = p.speculative.has_dft();
    const bool mtp = std::find(p.speculative.types.begin(), p.speculative.types.end(),
            COMMON_SPECULATIVE_TYPE_DRAFT_MTP) != p.speculative.types.end();
    if (!dft && !mtp) return x;
    auto pd = common_base_params_to_speculative(p);
    auto mpd = common_model_params_to_llama(pd);
    auto cpd = common_context_params_to_llama(pd);
    if (mtp) cpd.ctx_type = LLAMA_CONTEXT_TYPE_MTP;
    cpd.n_rs_seq = 0;
    cpd.n_ctx = cp.n_ctx;
    x.shares_model = !dft;
    x.rows = common_fit_measure(pd.model.get_paths(), &mpd, &cpd, nullptr, nullptr, GGML_LOG_LEVEL_ERROR);
    return x;
}

inline outcome measure(const common_params & p, const llama_model_params & mp, const llama_context_params & cp,
                       int64_t available, uint64_t reserve, size_t & actual, const extra_model & x, size_t expected = 0) {
    estimate e{};
    std::vector<std::string> names;
    // false: the device table of the estimate is full or a device is not usable
    auto add = [&](const common_memory_breakdown_row & row, bool weights) {
        const auto need = (weights ? row.model : 0) + row.context + row.compute;
        if (row.kind != common_memory_breakdown_row::DEVICE) {
            e.host += need;
            if (row.kind == common_memory_breakdown_row::HOST && weights) e.host_model += row.model;
            return true;
        }
        const auto seen = std::find(names.begin(), names.end(), row.name) - names.begin();
        if (size_t(seen) < names.size()) {
            e.devices[seen].need += need;
            return true;
        }
        auto * dev = ggml_backend_dev_by_name(row.name.c_str());
        if (!dev || row.free <= 0 || e.devices.size() >= p.fit_params_target.size()) return false;
        ggml_backend_dev_props props;
        ggml_backend_dev_get_props(dev, &props);
        // The table lives in a CPU buffer, so the mmap capability of the device does not matter here:
        // an integrated GPU without it still gets a lazy file mapping of the table.
        if (props.type == GGML_BACKEND_DEVICE_TYPE_META) return false;
        names.push_back(row.name);
        e.devices.push_back({need, uint64_t(row.free), p.fit_params_target[e.devices.size()], localai_device_shares_ram(dev)});
        return true;
    };
    for (const auto & row : common_fit_measure(p.model.get_paths(), &mp, &cp, nullptr, nullptr, GGML_LOG_LEVEL_ERROR, &actual)) {
        if (!add(row, true)) return outcome::unknown;
    }
    for (const auto & row : x.rows) {
        if (!add(row, !x.shares_model)) return outcome::unknown;
    }
    if (e.devices.empty() && !p.fit_params_target.empty()) reserve = std::max<uint64_t>(reserve, p.fit_params_target.front());
    return expected ? check_mapping(e, available, reserve, expected, actual) : check(e, available, reserve);
}

// A discrete GPU only: every GPU device has memory of its own. On a device that shares the RAM the
// lazy mapping and the page cache are the same memory, so a resident copy would only duplicate it.
inline bool discrete_gpus_only() {
    int gpus = 0;
    for (size_t i = 0; i < ggml_backend_dev_count(); ++i) {
        auto * dev = ggml_backend_dev_get(i);
        const auto type = ggml_backend_dev_type(dev);
        if (type == GGML_BACKEND_DEVICE_TYPE_IGPU) return false;
        if (type != GGML_BACKEND_DEVICE_TYPE_GPU) continue;
        if (localai_device_shares_ram(dev)) return false;
        ++gpus;
    }
    return gpus > 0;
}

// LLAMA_LOCALAI_RESIDENT_ENGRAM=0 keeps the upstream lazy mapping of the table.
inline bool resident_engram_enabled() {
    const char * v = std::getenv("LLAMA_LOCALAI_RESIDENT_ENGRAM");
    return !v || std::strcmp(v, "0") != 0;
}

// Called before the general fit changes context, offload or streaming policy.
// Return true only if the requested configuration needs no further fitting.
inline bool place(const metadata & m, common_params & p, llama_model_params & mp, const llama_context_params & cp,
                  int64_t available, uint64_t reserve, bool auto_stream) {
    auto report = [&](const char * policy, const char * why) {
        const auto msg = (m.architecture + " engram bytes=") + (m.bytes ? std::to_string(m.bytes) : "unknown") +
            " policy=" + policy + ": " + why;
        LOG_INF("%s\n", msg.c_str());
        return msg;
    };
    auto defer = [&](const char * why) { report("existing-fit", why); return false; };
    if (m.skip) return defer(m.skip);
    if (!cp.n_ctx && !cp.kv_unified && cp.n_seq_max > 1) return defer("general fit resolves per-sequence context");
    const bool auto_load = auto_stream && !p.localai_lazy_explicit && mp.lazy_mode == LLAMA_LAZY_MODE_AUTO &&
            !mp.check_tensors && (mp.load_mode == LLAMA_LOAD_MODE_AUTO || mp.load_mode == LLAMA_LOAD_MODE_MMAP);
    auto * cpu = ggml_backend_dev_by_type(GGML_BACKEND_DEVICE_TYPE_CPU);
    ggml_backend_dev_props props{};
    if (cpu) ggml_backend_dev_get_props(cpu, &props);
    const bool cpu_mapping = llama_supports_mmap() && props.caps.buffer_from_host_ptr;
    try {
        bool matching = false;
        for (auto * o = mp.tensor_buft_overrides; o && o->pattern; ++o) {
            if (std::regex_search(tensor, std::regex(o->pattern))) { matching = true; break; }
        }
        if (!can_intervene(auto_load, cpu_mapping, matching)) {
            return defer(matching ? "matching placement override" : !cpu_mapping ? "CPU mapping unavailable" : "explicit loading policy");
        }
        const auto extra = measure_extra(p, cp);
        size_t auto_bytes = 0;
        const auto normal = measure(p, mp, cp, available, reserve, auto_bytes, extra);
        if (normal == outcome::fits) {
            // The default (AUTO) maps the table lazily from the file and reads a row on its first
            // use: about 1 ms per prompt token while the rows are not in the page cache, so a
            // prompt is read at about 1,000 tokens/s whatever the GPU. When the whole table fits in
            // RAM next to everything else on a discrete GPU, load it into memory instead.
            // The resident table is pinned and cannot be reclaimed: leave room for the RAM prompt
            // cache and the checkpoints too, not only 2 GiB (issue 14058, OOM after hours on 32 GiB).
            const auto headroom = resident_headroom(p.cache_ram_mib, p.n_ctx_checkpoints, p.n_parallel);
            size_t headroom_bytes = 0;
            if (auto_bytes == m.bytes && !m.layer_tables && resident_engram_enabled() && discrete_gpus_only() &&
                headroom <= std::numeric_limits<uint64_t>::max() - reserve &&
                measure(p, mp, cp, available, reserve + headroom, headroom_bytes, extra) == outcome::fits) {
                mp.lazy_mode = LLAMA_LAZY_MODE_OFF;
                mp.load_mode = LLAMA_LOAD_MODE_NONE;
                p.localai_fit.reasons.push_back(
                    report("resident", "the table fits in RAM on a discrete GPU; loaded once instead of read lazily"));
                return false;
            }
            report("loader-default", "requested configuration fits without a placement change");
            return false;
        }
        if (normal == outcome::unknown) return defer("budget or mapping capability unavailable");
        auto lazy = mp;
        lazy.lazy_mode = LLAMA_LAZY_MODE_ON;
        // ON places the architecture-marked tensor on CPU *before* regex overrides. The
        // fit's no_alloc CPU model row includes its full stored size even when lazy.
        size_t lazy_bytes = 0;
        if (decide(normal, measure(p, lazy, cp, available, reserve, lazy_bytes, extra, m.bytes)) != policy::file_backed) {
            return defer("remaining allocations do not fit or estimate unavailable");
        }
        std::string reason;
        if (auto_bytes == m.bytes) {
            reason = report("loader-default", "upstream AUTO already maps the table; remaining allocations fit");
        } else {
            mp.lazy_mode = lazy.lazy_mode;
            reason = report("file-backed", "only the CPU-mapped table relieves memory pressure");
        }
        p.localai_fit.reasons.push_back(reason);
        return true;
    } catch (const std::exception & ex) {
        return defer(ex.what());
    }
}
} // namespace engram_fit
