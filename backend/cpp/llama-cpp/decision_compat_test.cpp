// SPDX-License-Identifier: MIT
#include "decision_compat.h"
#include <cassert>
#include <stdexcept>
#include <string>
#include <vector>

struct legacy_decision {
    void fill_task(const int & state, int question, int & result) const {
        result = state + question;
    }
    std::string format_answer(int question, const std::vector<std::vector<float>> & scores) const {
        return std::to_string(question) + ":" + std::to_string(scores.size());
    }
};
struct full_request_decision {
    const std::vector<int> * expected;
    void fill_task(const int & state, const std::vector<int> & questions,
                   int question, int & result) const {
        assert(&questions == expected); // no copy or singleton substitution
        assert(questions.size() == 2);
        result = state + question + questions[1];
    }
};
// A revision with joint (CLEF) and packed (LFM3-D1) prompts.
struct joint_decision {
    bool joint;
    size_t set;
    bool is_joint() const { return joint; }
    size_t set_size(const std::vector<int> & questions) const { return questions.empty() ? 0 : set; }
    int prepare_state(const int & state) const { return state * 10; }
    void fill_task_joint(const int & state, const std::vector<int> & questions, int & result) const {
        result = state + static_cast<int>(questions.size());
    }
    void fill_task_set(const int & state, const std::vector<int> & questions, int & result) const {
        result = -(state + static_cast<int>(questions.size()));
    }
    std::string format_answer(int question, const std::vector<std::vector<float>> & scores, bool has_media) const {
        return std::to_string(question) + ":" + std::to_string(scores.size()) + (has_media ? ":media" : "");
    }
};

static void test_fill_task_signatures() {
    const std::vector<int> questions{3, 7};
    int result = 0;
    localai_fill_decision_task(legacy_decision{}, 2, questions, 3, result);
    assert(result == 5);
    localai_fill_decision_task(full_request_decision{&questions}, 2, questions, 3, result);
    assert(result == 12);
}

static void test_joint_and_packed_detection() {
    const std::vector<int> questions{3, 7};
    // Revisions without the members use one prompt per question variant.
    assert(!localai_decision_is_joint(legacy_decision{}));
    assert(localai_decision_set_size(legacy_decision{}, questions) == 0);
    assert(localai_decision_prepare_state(legacy_decision{}, 4) == 4);
    assert(localai_format_decision_answer(legacy_decision{}, 1, std::vector<std::vector<float>>{{}}, true) == "1:1");

    const joint_decision clef{true, 0};
    assert(localai_decision_is_joint(clef));
    assert(localai_decision_prepare_state(clef, 4) == 40);
    int result = 0;
    localai_fill_joint_decision_task(clef, 1, questions, result);
    assert(result == 3);
    assert(localai_format_decision_answer(clef, 1, std::vector<std::vector<float>>{{}}, true) == "1:1:media");

    const joint_decision lfm3{false, 2};
    assert(!localai_decision_is_joint(lfm3));
    assert(localai_decision_set_size(lfm3, questions) == 2);
    localai_fill_decision_set_task(lfm3, 1, questions, result);
    assert(result == -3);

    bool threw = false;
    try {
        localai_fill_joint_decision_task(legacy_decision{}, 1, questions, result);
    } catch (const std::logic_error &) {
        threw = true;
    }
    assert(threw);
}

static void test_slice_packed_scores() {
    // One joint result for three questions with 2, 3 and 1 options.
    const std::vector<float> joint{0.1f, 0.9f, 0.2f, 0.3f, 0.5f, 1.0f};
    auto sliced = localai_slice_packed_scores({2, 3, 1}, {&joint});
    assert(sliced.size() == 3);
    assert((sliced[0] == std::vector<float>{0.1f, 0.9f}));
    assert((sliced[1] == std::vector<float>{0.2f, 0.3f, 0.5f}));
    assert((sliced[2] == std::vector<float>{1.0f}));

    // Packed sets of two questions: the second result starts a new set.
    const std::vector<float> set_a{1, 2, 3, 4};
    const std::vector<float> set_b{5, 6, 7};
    sliced = localai_slice_packed_scores({2, 2, 3}, {&set_a, &set_b});
    assert((sliced[1] == std::vector<float>{3, 4}));
    assert((sliced[2] == std::vector<float>{5, 6, 7}));

    // An empty score vector (the failure in #13742) is reported, not read past.
    const std::vector<float> empty;
    bool threw = false;
    try {
        localai_slice_packed_scores({3}, {&empty});
    } catch (const std::runtime_error &) {
        threw = true;
    }
    assert(threw);

    // Leftover scores mean the results and questions disagree.
    threw = false;
    try {
        localai_slice_packed_scores({2}, {&joint});
    } catch (const std::runtime_error &) {
        threw = true;
    }
    assert(threw);
}

int main() {
    test_fill_task_signatures();
    test_joint_and_packed_detection();
    test_slice_packed_scores();
}
