// SPDX-License-Identifier: MIT
#pragma once

#include <atomic>
#include <cstdint>
#include <stdexcept>
#include <string>
#include <vector>

namespace sophon {
struct Models {
    std::string model, projector;
    bool enabled() const { return !model.empty(); }
};

// Auxiliary GGUFs must be siblings of the configured model. In particular,
// never interpret session input as a path or a URL.
template<class Options>
Models models(const Options & options) {
    Models result;
    for (const std::string & option : options) {
        const auto sep = option.find(':');
        const auto key = option.substr(0, sep);
        if (key != "sophon_talker" && key != "sophon_talker_mmproj") {
            continue;
        }
        auto & file = key == "sophon_talker" ? result.model : result.projector;
        if (!file.empty()) {
            throw std::invalid_argument("duplicate " + key);
        }
        file = option.substr(sep + 1);
        if (file.size() <= 5 || file.compare(file.size() - 5, 5, ".gguf") ||
            file.find_first_of("/\\:") != std::string::npos || file.find('\0') != std::string::npos) {
            throw std::invalid_argument(key + " requires a local GGUF filename");
        }
    }
    if (result.model.empty() != result.projector.empty()) {
        throw std::invalid_argument("set both sophon_talker and sophon_talker_mmproj");
    }
    return result;
}

class AudioBuffer {
    std::vector<float> samples;
public:
    void append(const std::string & pcm) {
        if (pcm.size() % 2 || pcm.size() / 2 > 16000 * 120 - samples.size()) {
            samples.clear();
            throw std::invalid_argument("expected PCM16 mono, at most 120 seconds per turn");
        }
        for (size_t i = 0; i < pcm.size(); i += 2) {
            const int value = uint8_t(pcm[i]) + 256 * int8_t(pcm[i + 1]);
            samples.push_back(value / 32768.f);
        }
    }

    std::vector<float> commit() {
        if (samples.empty()) {
            throw std::invalid_argument("empty audio commit");
        }
        std::vector<float> result;
        samples.swap(result);
        return result;
    }
};

// The reader may see a cancel before the worker starts the corresponding
// response. Never let a queued response clear its predecessor's cancellation.
class Turns {
    uint64_t latest = 0;
    std::atomic<uint64_t> cancelled_through{0};
public:
    uint64_t create() { return ++latest; }
    void cancel() { cancelled_through.store(latest); }
    bool cancelled(uint64_t id) const { return id <= cancelled_through.load(); }
};
} // namespace sophon
