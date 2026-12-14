// SPDX-License-Identifier: MIT
#include "sophon_session.h"
#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <vector>

int main() {
    using namespace sophon;
    using Options = std::vector<std::string>;
    assert(!models(Options{"parallel:2"}).enabled());
    const auto paths = models(Options{"sophon_talker:v.gguf", "sophon_talker_mmproj:m.gguf"});
    assert(paths.enabled() && paths.model == "v.gguf" && paths.projector == "m.gguf");
    for (const auto & bad : {"", "../a.gguf", "x\\a.gguf", "/a.gguf", "https://a.gguf", "foo.wav"}) {
        try {
            models(Options{std::string("sophon_talker:") + bad, "sophon_talker_mmproj:m.gguf"});
            assert(false);
        } catch (const std::invalid_argument &) {}
    }
    try {
        models(Options{"sophon_talker:v.gguf"});
        assert(false);
    } catch (const std::invalid_argument &) {}
    AudioBuffer buf;
    buf.append(std::string("\x00\x80\xff\x7f", 4));
    buf.append(std::string(2, 0));
    const auto audio = buf.commit();
    assert(audio.size() == 3 && audio[0] == -1 && audio[1] > .999 && audio[2] == 0);
    try { buf.commit(); assert(false); } catch (const std::invalid_argument &) {}
    try { buf.append("x"); assert(false); } catch (const std::invalid_argument &) {}
    Turns turns;
    const auto first = turns.create();
    turns.cancel();
    const auto second = turns.create();
    assert(turns.cancelled(first) && !turns.cancelled(second));
}
