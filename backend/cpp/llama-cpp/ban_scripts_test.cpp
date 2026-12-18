// Standalone test of ban_scripts.h. Run with backend/cpp/run-unit-tests.sh.
#include "ban_scripts.h"

#include <cstdio>

using llama_grpc::add_banned_scripts;
using llama_grpc::codepoint_range;
using llama_grpc::token_writes_banned_script;

static int failures = 0;

#define CHECK(cond)                                                  \
    do {                                                             \
        if (!(cond)) {                                               \
            std::fprintf(stderr, "FAIL line %d: %s\n", __LINE__, #cond); \
            failures++;                                              \
        }                                                            \
    } while (0)

static std::vector<codepoint_range> scripts(const std::string & list) {
    std::vector<codepoint_range> r;
    add_banned_scripts(list, r);
    return r;
}

int main() {
    const auto han = scripts("han");
    CHECK(token_writes_banned_script("\xE4\xB8\xAD", han));       // U+4E2D
    CHECK(token_writes_banned_script(" the \xE4\xB8\xAD", han));  // mixed with ASCII
    CHECK(token_writes_banned_script("\xF0\xA0\x80\x80", han));   // U+20000
    CHECK(!token_writes_banned_script("hello", han));
    CHECK(!token_writes_banned_script("\xC3\xA9", han));          // e acute
    CHECK(!token_writes_banned_script("\xE3\x80\x82", han));      // U+3002, punctuation
    CHECK(!token_writes_banned_script("\xE3\x81\x82", han));      // hiragana

    // partial characters
    CHECK(token_writes_banned_script("\xE4\xB8", han));
    CHECK(token_writes_banned_script("\xE4", han));
    CHECK(token_writes_banned_script("\xE9", han));
    CHECK(token_writes_banned_script("a\xE5", han));
    CHECK(token_writes_banned_script("\xF0\xA0", han));
    CHECK(!token_writes_banned_script("\xE3", han));       // mostly not Han
    CHECK(!token_writes_banned_script("\xF0", han));       // could be an emoji
    CHECK(!token_writes_banned_script("\xF0\x9F", han));   // emoji
    CHECK(!token_writes_banned_script("\xB8\xAD", han));   // tail of an earlier token
    CHECK(!token_writes_banned_script("\xE4z", han));      // broken sequence

    const auto hangul = scripts("hangul");
    CHECK(token_writes_banned_script("\xED\x95\x9C", hangul)); // U+D55C
    CHECK(token_writes_banned_script("\xED", hangul));         // surrogates are not reachable
    CHECK(!token_writes_banned_script("\xE4", hangul));

    const auto cyr = scripts("cyrillic");
    CHECK(token_writes_banned_script("\xD0\xB4", cyr));
    CHECK(token_writes_banned_script("\xD0", cyr));
    CHECK(!token_writes_banned_script("\xCE", cyr)); // Greek

    CHECK(token_writes_banned_script("\xE3\x81", scripts("hiragana")));
    CHECK(!token_writes_banned_script("\xE3\x82", scripts("hiragana"))); // hiragana and katakana
    CHECK(token_writes_banned_script("\xE3\x82", scripts("katakana,hiragana")));
    CHECK(token_writes_banned_script("\xE3\x82\xAB", scripts("han,katakana")));

    std::vector<codepoint_range> r;
    const auto unknown = add_banned_scripts("han,klingon,", r);
    CHECK(unknown.size() == 1 && unknown[0] == "klingon");
    CHECK(token_writes_banned_script("\xE4\xB8\xAD", r));
    CHECK(!token_writes_banned_script("\xE4\xB8\xAD", scripts("")));

    if (failures == 0) {
        std::printf("ban_scripts_test: all checks passed\n");
    }
    return failures == 0 ? 0 : 1;
}
