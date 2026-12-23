// SPDX-License-Identifier: MIT
#pragma once

// Prefill recipes (patches/0134): per model architecture, the fusion families
// of the CUDA prefill framework that should fire on its prompt graphs, and a
// prompt chunk hint. After a load the backend compares the families the
// framework planned with the recipe of the model's general.architecture and
// warns about a listed family that planned nothing: a graph change upstream, a
// shape the family does not take, or a family that is off.
//
// The change that adds a family adds it to the recipes of the architectures it
// targets, in the same change. A NUMERICS family is listed only for the case
// its own switch turns it on.

#include <string>
#include <vector>

namespace llama_grpc {

struct prefill_recipe {
    const char *              arch;        // general.architecture
    std::vector<const char *> families;    // families that should plan an image or fire
    int                       chunk_hint;  // prompt ubatch the families were tuned at, 0 = no hint
};

inline const std::vector<prefill_recipe> & prefill_recipes() {
    static const std::vector<prefill_recipe> recipes = {
        // Qwen4 (hyper-connection streams): the migration of 0097, 0116 and
        // 0117 onto the framework fills this row.
        { "qwen4exp", {}, 2048 },
    };
    return recipes;
}

inline const prefill_recipe * find_prefill_recipe(const std::string & arch) {
    for (const auto & r : prefill_recipes()) {
        if (arch == r.arch) {
            return &r;
        }
    }
    return nullptr;
}

// One family of the framework report (ggml_backend_localai_pf_report).
struct prefill_family_state {
    std::string name;
    bool        enabled = false;
    long long   planned = 0;
    long long   fired   = 0;
};

// The warnings for a recipe against the report; empty when every listed family
// planned or fired at least once, or when there is no recipe.
inline std::vector<std::string> prefill_recipe_warnings(const prefill_recipe * r,
        const std::vector<prefill_family_state> & report) {
    std::vector<std::string> out;
    if (r == nullptr) {
        return out;
    }
    const std::string arch = r->arch;
    for (const char * fam : r->families) {
        const prefill_family_state * s = nullptr;
        for (const auto & f : report) {
            if (f.name == fam) {
                s = &f;
                break;
            }
        }
        if (s == nullptr) {
            out.push_back(std::string("prefill family ") + fam + " of the " + arch + " recipe is not in this build");
        } else if (!s->enabled) {
            out.push_back(std::string("prefill family ") + fam + " of the " + arch + " recipe is off");
        } else if (s->planned == 0 && s->fired == 0) {
            out.push_back(std::string("prefill family ") + fam + " of the " + arch + " recipe did not fire");
        }
    }
    return out;
}

inline std::vector<std::string> prefill_recipe_warnings(const std::string & arch,
        const std::vector<prefill_family_state> & report) {
    return prefill_recipe_warnings(find_prefill_recipe(arch), report);
}

} // namespace llama_grpc
