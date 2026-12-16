// SPDX-License-Identifier: MIT
#pragma once

#include <atomic>
#include <condition_variable>
#include <exception>
#include <functional>
#include <mutex>
#include <thread>
#include <utility>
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
    bool discard = false;
    bool invalid_turn = false;
public:
    void append(const std::string & pcm) {
        if (discard) return;
        if (pcm.size() % 2 || pcm.size() / 2 > 16000 * 120 - samples.size()) {
            samples.clear();
            discard = true;
            return;
        }
        for (size_t i = 0; i < pcm.size(); i += 2) {
            const int value = uint8_t(pcm[i]) + 256 * int8_t(pcm[i + 1]);
            samples.push_back(value / 32768.f);
        }
    }

    // Discard the tail through the next boundary. A response after a
    // rejected commit must not pick up a previous unconsumed input.
    bool blocked() const { return discard || invalid_turn; }
    void accept_item() { invalid_turn = false; }
    void clear() {
        samples.clear();
        invalid_turn |= discard;
        discard = false;
    }

    std::vector<float> commit() {
        if (discard) {
            clear();
            throw std::invalid_argument("expected PCM16 mono, at most 120 seconds per turn");
        }
        invalid_turn = samples.empty();
        if (samples.empty()) {
            throw std::invalid_argument("empty audio commit");
        }
        std::vector<float> result;
        samples.swap(result);
        return result;
    }
};

// Only the speech worker writes audio and transcript events. Allow one
// waiting clause while the talker decodes the current one. The producer
// joins the worker before writing the terminal event, including on errors.
class SpeechQueue {
public:
    using Stop = std::function<bool()>;
    using Play = std::function<bool(const std::string &, const Stop &)>;
private:
    Stop cancelled;
    Play play;
    std::mutex mutex;
    std::condition_variable changed;
    std::string pending;
    bool finishing = false;
    std::atomic<bool> aborted{false};
    std::exception_ptr failure;
    std::thread worker;

    void run() {
        try {
            const Stop stop = [this] { return aborted || cancelled(); };
            for (;;) {
                std::string text;
                {
                    std::unique_lock<std::mutex> lock(mutex);
                    changed.wait(lock, [&] { return finishing || !pending.empty(); });
                    if (pending.empty()) break;
                    text.swap(pending);
                    changed.notify_one();
                }
                if (stop() || !play(text, stop)) {
                    aborted = true;
                    break;
                }
            }
        } catch (...) {
            failure = std::current_exception();
            aborted = true;
        }
        std::lock_guard<std::mutex> lock(mutex);
        changed.notify_one();
    }

    void join() {
        {
            std::lock_guard<std::mutex> lock(mutex);
            finishing = true;
        }
        changed.notify_one();
        if (worker.joinable()) worker.join();
    }
public:
    SpeechQueue(Stop stop, Play speak) : cancelled(std::move(stop)), play(std::move(speak)) {}
    ~SpeechQueue() {
        aborted = true;
        join();
    }

    bool stopped() const { return aborted || cancelled(); }

    bool submit(const std::string & text) {
        std::unique_lock<std::mutex> lock(mutex);
        changed.wait(lock, [&] { return pending.empty() || aborted; });
        if (finishing || stopped()) return false;
        if (!worker.joinable()) worker = std::thread([this] { run(); });
        pending = text;
        changed.notify_one();
        return true;
    }

    bool drain() {
        join();
        if (failure) std::rethrow_exception(failure);
        return !stopped();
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
