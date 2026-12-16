#include "load_progress.h"

#include <cmath>
#include <cstdio>
#include <thread>

static int failures = 0;

static void expect(bool cond, const char* what) {
    if (!cond) {
        std::fprintf(stderr, "FAIL: %s\n", what);
        failures++;
    }
}

static bool near(float a, float b) { return std::fabs(a - b) < 1e-5f; }

using namespace llama_grpc;

int main() {
    {
        LoadProgressTracker t;
        auto s = t.snapshot();
        expect(!s.reported, "nothing is reported before the load starts");
        expect(near(s.progress, 0.0f), "zero before the load starts");
    }
    {
        // One stage: the value is the progress.
        LoadProgressTracker t;
        t.update({"text_model"}, "text_model", 0.25f);
        auto s = t.snapshot();
        expect(s.reported, "reported after the first callback");
        expect(near(s.progress, 0.25f), "one stage: value is progress");
        expect(s.stage == "text_model", "stage name kept");
    }
    {
        // Two stages: each covers half of the load.
        LoadProgressTracker t;
        const std::vector<std::string> stages = {"text_model", "mmproj_model"};
        t.update(stages, "text_model", 1.0f);
        expect(near(t.snapshot().progress, 0.5f), "first of two stages done is half");
        t.enter_stage("mmproj_model");
        expect(near(t.snapshot().progress, 0.5f), "entering the second stage keeps half");
        t.update(stages, "mmproj_model", 0.5f);
        expect(near(t.snapshot().progress, 0.75f), "half of the second stage");
        expect(t.snapshot().stage == "mmproj_model", "current stage reported");
    }
    {
        // The value never goes back, so the controller never sees a regression.
        LoadProgressTracker t;
        t.update({}, "text_model", 0.8f);
        t.update({}, "text_model", 0.1f);
        expect(near(t.snapshot().progress, 0.8f), "progress is monotonic");
    }
    {
        // Values out of range are clamped; an unknown stage counts as one stage.
        LoadProgressTracker t;
        t.update({"text_model"}, "other", 1.7f);
        expect(near(t.snapshot().progress, 1.0f), "clamped to 1");
        LoadProgressTracker u;
        u.update({"text_model"}, "text_model", -3.0f);
        expect(u.snapshot().reported && near(u.snapshot().progress, 0.0f), "clamped to 0");
    }
    {
        LoadProgressTracker t;
        t.update({"text_model", "spec_model"}, "text_model", 0.3f);
        t.finish();
        expect(near(t.snapshot().progress, 1.0f), "a finished load is complete");
    }
    {
        // A reader on another thread while the loader writes: no torn reads.
        LoadProgressTracker t;
        std::thread writer([&] {
            for (int i = 0; i <= 1000; i++) {
                t.update({"text_model"}, "text_model", i / 1000.0f);
            }
        });
        float last = 0.0f;
        bool monotonic = true;
        for (int i = 0; i < 1000; i++) {
            float p = t.snapshot().progress;
            if (p + 1e-6f < last) monotonic = false;
            last = p;
        }
        writer.join();
        expect(monotonic, "a concurrent reader sees progress only grow");
        expect(near(t.snapshot().progress, 1.0f), "writer finished at 1");
    }

    if (failures == 0) {
        std::printf("load_progress_test: OK\n");
        return 0;
    }
    return 1;
}
