#pragma once

// Progress of the model load of this process, for the LoadProgress RPC.
//
// llama.cpp reports load progress per stage (the text model, then a draft or
// MTP model, then the multimodal projector) through the state callback of
// server_context. The callback runs on the LoadModel thread; the RPC that reads
// the progress runs on another gRPC thread while LoadModel still blocks, so the
// tracker is guarded by its own mutex and never by the load mutex.
//
// The controller treats an advance as progress of the load and extends the
// deadline of the load phase, so the overall value only grows during a load:
// a stage that starts again at 0 does not move it back.

#include <algorithm>
#include <mutex>
#include <string>
#include <vector>

namespace llama_grpc {

class LoadProgressTracker {
public:
    struct Snapshot {
        bool reported = false;
        float progress = 0.0f; // 0..1 over all stages
        std::string stage;
    };

    // update records value (0..1) of stage current. stages is the ordered
    // list of the stages of this load; empty or not naming current means the
    // load has one stage.
    void update(const std::vector<std::string>& stages, const std::string& current, float value) {
        std::lock_guard<std::mutex> lock(mu_);
        if (!stages.empty()) {
            stages_ = stages;
        }
        reported_ = true;
        stage_ = current;
        progress_ = std::max(progress_, overall(current, value));
    }

    // enter_stage records that stage current started, with no value yet.
    void enter_stage(const std::string& current) {
        std::lock_guard<std::mutex> lock(mu_);
        reported_ = true;
        stage_ = current;
        progress_ = std::max(progress_, overall(current, 0.0f));
    }

    // finish records a load that completed.
    void finish() {
        std::lock_guard<std::mutex> lock(mu_);
        reported_ = true;
        progress_ = 1.0f;
    }

    Snapshot snapshot() const {
        std::lock_guard<std::mutex> lock(mu_);
        return Snapshot{reported_, progress_, stage_};
    }

private:
    // overall maps the value of one stage onto the whole load. Must hold mu_.
    float overall(const std::string& current, float value) const {
        float v = std::clamp(value, 0.0f, 1.0f);
        auto it = std::find(stages_.begin(), stages_.end(), current);
        if (stages_.empty() || it == stages_.end()) {
            return v;
        }
        const float n = static_cast<float>(stages_.size());
        const float index = static_cast<float>(std::distance(stages_.begin(), it));
        return (index + v) / n;
    }

    mutable std::mutex mu_;
    bool reported_ = false;
    float progress_ = 0.0f;
    std::string stage_;
    std::vector<std::string> stages_;
};

} // namespace llama_grpc
