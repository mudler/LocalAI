#pragma once

// The `logit_bias_file` model option and the order in which the backend applies
// the biases of a model. grpc-server.cpp reads the file at model load.

#include <nlohmann/json.hpp>

#include <cerrno>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <cstdlib>
#include <filesystem>
#include <limits>
#include <map>
#include <string>
#include <unordered_set>
#include <vector>

namespace llama_grpc {

// Resolves the value of `logit_bias_file` against the models directory. The file
// must stay inside it, so an absolute path or a ".." element is an error.
inline bool resolve_bias_file(const std::string & models_dir, const std::string & value, std::string & path,
                              std::string & err) {
    const std::filesystem::path file = std::filesystem::u8path(value);
    if (value.empty()) {
        err = "logit_bias_file needs a file name";
        return false;
    }
    bool parent = false;
    for (const auto & part : file) {
        parent = parent || part == "..";
    }
    if (parent || file.has_root_path() || value[0] == '\\' || value.find("..\\") != std::string::npos) {
        err = "logit_bias_file '" + value + "' must be a relative path inside the models directory";
        return false;
    }
    path = (std::filesystem::u8path(models_dir) / file).u8string();
    return true;
}

// Parses {"<token id>": <number or false>}; false is a hard ban (-inf). The
// errors never quote the file.
inline bool parse_bias_file(const std::string & text, std::map<int64_t, float> & out, std::string & err) {
    nlohmann::json j;
    try {
        j = nlohmann::json::parse(text);
    } catch (const nlohmann::json::parse_error & e) {
        err = "not valid JSON (error at byte " + std::to_string(e.byte) + ")";
        return false;
    } catch (const nlohmann::json::exception &) {
        err = "not valid JSON";
        return false;
    }
    if (!j.is_object()) {
        err = "not a JSON object of token id to bias";
        return false;
    }
    size_t n = 0;
    for (const auto & item : j.items()) {
        n++;
        const std::string & key = item.key();
        if (key.empty() || key.find_first_not_of("0123456789") != std::string::npos) {
            err = "key " + std::to_string(n) + " is not a token id";
            return false;
        }
        // an id too large for int64 saturates and is then outside every vocabulary
        const int64_t id = std::strtoll(key.c_str(), nullptr, 10);
        const auto & v = item.value();
        if (v.is_boolean() && !v.get<bool>()) {
            out[id] = -std::numeric_limits<float>::infinity();
        } else if (v.is_number() && std::isfinite(static_cast<float>(v.get<double>()))) {
            out[id] = static_cast<float>(v.get<double>());
        } else {
            err = "the bias of token " + std::to_string(id) + " is not a number or false";
            return false;
        }
    }
    return true;
}

// Adds the biases of the model to those of a request, which already hold the
// logit_bias of the request and of the model config. llama.cpp adds up entries
// for the same token, so each token must come from one source:
//   ban_scripts over the request, the request over the file.
// `Bias` is llama_logit_bias: {token, bias}.
template <class Bias>
void apply_model_bias(std::vector<Bias> & request, const std::vector<Bias> & file, const std::vector<Bias> & ban,
                      const std::unordered_set<int32_t> & banned) {
    if (file.empty() && ban.empty()) {
        return;
    }
    size_t kept = 0;
    std::unordered_set<int32_t> named;
    for (const auto & b : request) {
        if (banned.count(b.token) == 0) {
            named.insert(b.token);
            request[kept++] = b;
        }
    }
    request.resize(kept);
    request.reserve(kept + file.size() + ban.size());
    for (const auto & b : file) {
        if (banned.count(b.token) == 0 && named.count(b.token) == 0) {
            request.push_back(b);
        }
    }
    request.insert(request.end(), ban.begin(), ban.end());
}

} // namespace llama_grpc
