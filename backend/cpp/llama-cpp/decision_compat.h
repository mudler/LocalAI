// SPDX-License-Identifier: MIT
#pragma once

#include <cstddef>
#include <stdexcept>
#include <type_traits>
#include <utility>
#include <vector>

// Nimble framing needs every question. Detect the callable signature rather
// than a revision number so older decision-capable forks keep working too.
template <typename Decision, typename State, typename Questions, typename... Args>
void localai_fill_decision_task(const Decision & decision, const State & state,
                                const Questions & questions, Args &&... args) {
    if constexpr (std::is_invocable_v<decltype(&Decision::fill_task),
                  const Decision &, const State &, const Questions &, Args...>) {
        decision.fill_task(state, questions, std::forward<Args>(args)...);
    } else {
        decision.fill_task(state, std::forward<Args>(args)...);
    }
}

// Upstream post_systemone builds three kinds of decision tasks. Joint models
// (CLEF) put every question in one prompt, packed models (LFM3-D1) put sets of
// questions in one prompt, and the rest get one prompt per question variant.
// Each helper falls back to the per-question path on forks without the member.
namespace localai_decision_detail {
template <typename D, typename = void>
struct has_is_joint : std::false_type {};
template <typename D>
struct has_is_joint<D, std::void_t<decltype(std::declval<const D &>().is_joint())>> : std::true_type {};

template <typename D, typename Q, typename = void>
struct has_set_size : std::false_type {};
template <typename D, typename Q>
struct has_set_size<D, Q, std::void_t<decltype(std::declval<const D &>().set_size(std::declval<const Q &>()))>>
    : std::true_type {};

template <typename D, typename S, typename = void>
struct has_prepare_state : std::false_type {};
template <typename D, typename S>
struct has_prepare_state<D, S, std::void_t<decltype(std::declval<const D &>().prepare_state(std::declval<const S &>()))>>
    : std::true_type {};
} // namespace localai_decision_detail

template <typename Decision>
bool localai_decision_is_joint(const Decision & decision) {
    if constexpr (localai_decision_detail::has_is_joint<Decision>::value) {
        return decision.is_joint();
    } else {
        return false;
    }
}

// Questions per packed prompt, 0 when each question has its own prompts.
template <typename Decision, typename Questions>
size_t localai_decision_set_size(const Decision & decision, const Questions & questions) {
    if constexpr (localai_decision_detail::has_set_size<Decision, Questions>::value) {
        return decision.set_size(questions);
    } else {
        return 0;
    }
}

// The state as the model reads it (H2O Lightning quotes and cuts it once per request).
template <typename Decision, typename State>
State localai_decision_prepare_state(const Decision & decision, State state) {
    if constexpr (localai_decision_detail::has_prepare_state<Decision, State>::value) {
        return decision.prepare_state(state);
    } else {
        return state;
    }
}

// Split the score vectors of packed results into one vector per question.
// n_options[i] is the option count of question i, in request order; each
// packed result holds the scores of consecutive questions. Throws
// std::runtime_error if the results do not line up with the questions.
inline std::vector<std::vector<float>> localai_slice_packed_scores(
        const std::vector<size_t> & n_options,
        const std::vector<const std::vector<float> *> & packed) {
    std::vector<std::vector<float>> per_question;
    per_question.reserve(n_options.size());
    size_t i_result = 0;
    size_t i_score = 0;
    for (const size_t n : n_options) {
        if (i_result >= packed.size() || i_score + n > packed[i_result]->size()) {
            throw std::runtime_error("decision result does not match the number of options");
        }
        const auto & scores = *packed[i_result];
        per_question.emplace_back(scores.begin() + i_score, scores.begin() + i_score + n);
        i_score += n;
        if (i_score == scores.size()) {
            ++i_result;
            i_score = 0;
        }
    }
    if (i_result != packed.size() || i_score != 0) {
        throw std::runtime_error("decision result has more scores than options");
    }
    return per_question;
}

// format_answer takes whether the request had images or audio on newer revisions.
template <typename Decision, typename Question, typename Scores>
auto localai_format_decision_answer(const Decision & decision, const Question & question,
                                    const Scores & scores, bool has_media) {
    if constexpr (std::is_invocable_v<decltype(&Decision::format_answer),
                  const Decision &, const Question &, const Scores &, bool>) {
        return decision.format_answer(question, scores, has_media);
    } else {
        (void) has_media;
        return decision.format_answer(question, scores);
    }
}

namespace localai_decision_detail {
template <typename D, typename = void>
struct has_fill_task_joint : std::false_type {};
template <typename D>
struct has_fill_task_joint<D, std::void_t<decltype(&D::fill_task_joint)>> : std::true_type {};

template <typename D, typename = void>
struct has_fill_task_set : std::false_type {};
template <typename D>
struct has_fill_task_set<D, std::void_t<decltype(&D::fill_task_set)>> : std::true_type {};
} // namespace localai_decision_detail

// Fill one prompt with all the given questions (joint models) or one packed set
// of them. Only reached when is_joint() or set_size() said so, which implies
// the member exists.
template <typename Decision, typename... Args>
void localai_fill_joint_decision_task(const Decision & decision, Args &&... args) {
    if constexpr (localai_decision_detail::has_fill_task_joint<Decision>::value) {
        decision.fill_task_joint(std::forward<Args>(args)...);
    } else {
        throw std::logic_error("joint decision task on a revision without fill_task_joint");
    }
}

template <typename Decision, typename... Args>
void localai_fill_decision_set_task(const Decision & decision, Args &&... args) {
    if constexpr (localai_decision_detail::has_fill_task_set<Decision>::value) {
        decision.fill_task_set(std::forward<Args>(args)...);
    } else {
        throw std::logic_error("packed decision task on a revision without fill_task_set");
    }
}
