// Standalone test of model_bias.h. Run with backend/cpp/run-unit-tests.sh.
#include "model_bias.h"

#include <cstdio>

using llama_grpc::apply_model_bias;
using llama_grpc::parse_bias_file;
using llama_grpc::resolve_bias_file;

static int failures = 0;

#define CHECK(cond)                                                  \
    do {                                                             \
        if (!(cond)) {                                               \
            std::fprintf(stderr, "FAIL line %d: %s\n", __LINE__, #cond); \
            failures++;                                              \
        }                                                            \
    } while (0)

struct bias {
    int32_t token;
    float   value;
};

static std::map<int32_t, float> sum(const std::vector<bias> & v) {
    std::map<int32_t, float> out;
    for (const auto & b : v) {
        CHECK(out.count(b.token) == 0); // llama.cpp would add up a duplicate
        out[b.token] = b.value;
    }
    return out;
}

int main() {
    std::string path, err;
    CHECK(resolve_bias_file("/models", "ban.json", path, err));
    CHECK(path == (std::filesystem::path("/models") / "ban.json").string());
    CHECK(resolve_bias_file("/models", "qwen/ban..v2.json", path, err));
    for (const char * bad : {"", "/etc/passwd", "../ban.json", "a/../../ban.json", "..", "\\ban.json", "..\\ban.json"}) {
        err.clear();
        CHECK(!resolve_bias_file("/models", bad, path, err));
        CHECK(!err.empty());
    }

    std::map<int64_t, float> m;
    CHECK(parse_bias_file(R"({"1": -100, "2": 2.5, "3": false, "99999999999999999999": 1})", m, err));
    CHECK(m.size() == 4 && m[1] == -100.0f && m[2] == 2.5f && std::isinf(m[3]) && m[3] < 0);
    m.clear();
    CHECK(parse_bias_file("{}", m, err) && m.empty());
    for (const char * bad : {"", "{", "[]", "[[1,-100]]", R"({"a": 1})", R"({"-1": 1})", R"({"1": true})",
                             R"({"1": "x"})", R"({"1": null})", R"({"1": 1e39})"}) {
        err.clear();
        m.clear();
        CHECK(!parse_bias_file(bad, m, err));
        CHECK(!err.empty());
    }
    CHECK(!parse_bias_file(R"({"secretword": )", m, err) && err.find("secretword") == std::string::npos);

    // request over file, ban over both
    std::vector<bias> req = {{1, 5}, {3, 0}, {7, 100}};
    const std::vector<bias> file = {{1, -100}, {2, -50}, {3, -INFINITY}, {7, 4}};
    const std::vector<bias> ban = {{7, -INFINITY}, {8, -INFINITY}};
    apply_model_bias(req, file, ban, {7, 8});
    const auto got = sum(req);
    CHECK(got.size() == 5);
    CHECK(got.at(1) == 5 && got.at(2) == -50 && got.at(3) == 0);
    CHECK(std::isinf(got.at(7)) && got.at(7) < 0); // also no NaN from +x and -inf
    CHECK(std::isinf(got.at(8)));

    // nothing configured leaves the request alone
    std::vector<bias> twice = {{1, 1}, {1, 1}};
    apply_model_bias(twice, {}, {}, {});
    CHECK(twice.size() == 2);

    if (failures == 0) {
        std::printf("model_bias_test: all checks passed\n");
    }
    return failures == 0 ? 0 : 1;
}
