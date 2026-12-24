// SPDX-License-Identifier: MIT

#include "prefill_recipes.h"

#include <cstdio>
#include <set>
#include <string>

static int failures = 0;

static void check(bool ok, const char * what) {
    if (!ok) {
        std::fprintf(stderr, "FAIL: %s\n", what);
        failures++;
    }
}

static bool has(const std::vector<std::string> & w, const std::string & text) {
    for (const auto & s : w) {
        if (s == text) {
            return true;
        }
    }
    return false;
}

int main() {
    using namespace llama_grpc;

    // Architectures are listed once, families once per recipe.
    std::set<std::string> archs;
    for (const auto & r : prefill_recipes()) {
        check(archs.insert(r.arch).second, "architecture listed once");
        std::set<std::string> fams;
        for (const char * f : r.families) {
            check(fams.insert(f).second, "family listed once per recipe");
        }
        check(r.chunk_hint >= 0, "chunk hint is not negative");
    }
    check(find_prefill_recipe("qwen4exp") != nullptr, "qwen4exp has a recipe");
    check(find_prefill_recipe("no-such-arch") == nullptr, "unknown architecture has no recipe");
    check(prefill_recipe_warnings("no-such-arch", {}).empty(), "no recipe, no warning");
    check(prefill_recipe_warnings(nullptr, {}).empty(), "null recipe, no warning");

    // Each listed family must be in the build, on, and have planned or fired.
    const prefill_recipe r = { "test", { "fired", "planned", "off", "idle", "missing" }, 0 };
    const std::vector<prefill_family_state> report = {
        { "fired", true, 0, 3 },
        { "planned", true, 2, 0 },
        { "off", false, 0, 0 },
        { "idle", true, 0, 0 },
        { "other", true, 0, 0 },  // not in the recipe: no warning
    };
    const auto w = prefill_recipe_warnings(&r, report);
    check(w.size() == 3, "three warnings");
    check(has(w, "prefill family off of the test recipe is off"), "off family warns");
    check(has(w, "prefill family idle of the test recipe did not fire"), "idle family warns");
    check(has(w, "prefill family missing of the test recipe is not in this build"), "missing family warns");

    if (failures == 0) {
        std::printf("prefill_recipes_test: ok\n");
    }
    return failures == 0 ? 0 : 1;
}
