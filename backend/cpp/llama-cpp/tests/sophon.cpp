// SPDX-License-Identifier: MIT
// Run against the prepared mtmd headers. No model or backend library required.
#include "mtmd-helper-impl.h"

#include <cassert>
#include <map>
#include <string>

int main() {
    // Voice tokens in Sophon-TTS-Flash r15. The IDs are arbitrary.
    const std::map<std::string, llama_token> vocab = {
        {"<|spk_chelsie|>", 0}, {"<|spk_chelsie_zh|>", 1},
        {"<|spk_brand_en|>", 2}, {"<|spk_brand_zh|>", 3},
    };
    auto lookup = [&](const std::string & key) {
        const auto it = vocab.find(key);
        return it == vocab.end() ? LLAMA_TOKEN_NULL : it->second;
    };
    assert(mtmd_sophon_speaker("", "english", lookup) == 0);
    assert(mtmd_sophon_speaker("", "chinese", lookup) == 1);
    assert(mtmd_sophon_speaker("brand", "english", lookup) == 2);
    assert(mtmd_sophon_speaker("brand", "chinese", lookup) == 3);
    assert(mtmd_sophon_speaker("brand_zh", "english", lookup) == 3);
    assert(mtmd_sophon_speaker("chelsie", "english", lookup) == 0);
    assert(mtmd_sophon_speaker("unknown", "english", lookup) == LLAMA_TOKEN_NULL);

    assert(mtmd_qwen3tts_window(true, true, 72) == 8);
    assert(mtmd_qwen3tts_window(true, false, 72) == 10);
    assert(mtmd_qwen3tts_window(true, false, 6) == 6);
    assert(mtmd_qwen3tts_window(false, true, 72) == 72);
    assert(mtmd_qwen3tts_window(false, false, 72) == 72);
}
