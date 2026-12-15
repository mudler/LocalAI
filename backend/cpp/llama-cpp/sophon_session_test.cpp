// SPDX-License-Identifier: MIT
#include "sophon_session.h"
#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <vector>
#include <future>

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
    for (const auto & bad : {std::string("x"), std::string(120 * 16000 * 2, 0)}) {
        buf.append("ab");
        buf.append(bad);
        buf.append("cd");
        assert(buf.blocked());
        try { buf.commit(); assert(false); } catch (const std::invalid_argument &) {}
        assert(buf.blocked());
        buf.append("ef");
        assert(buf.commit().size() == 1 && !buf.blocked());
        buf.append("x");
        buf.clear();
        assert(buf.blocked());
        buf.accept_item();
        assert(!buf.blocked());
    }

    // One clause can play while the next is generated. A second clause
    // cannot overtake the first, even when cancellation races with drain.
    for (bool cancel : {false, true}) {
        std::promise<void> started, release;
        std::atomic<bool> interrupted{false};
        std::string spoken;
        SpeechQueue queue([&] { return interrupted.load(); },
            [&](const std::string & text, const SpeechQueue::Stop & stop) {
                if (text == "one") {
                    started.set_value();
                    release.get_future().wait();
                }
                if (stop()) return false;
                spoken += text;
                return true;
            });
        assert(queue.submit("one"));
        started.get_future().wait();
        assert(queue.submit("two"));
        interrupted = cancel;
        release.set_value();
        assert(queue.drain() == !cancel);
        assert(spoken == (cancel ? "" : "onetwo"));
    }
    {
        SpeechQueue queue([] { return false; },
            [](const std::string &, const SpeechQueue::Stop &) -> bool {
                throw std::runtime_error("decoder failed");
            });
        assert(queue.submit("test"));
        try { queue.drain(); assert(false); } catch (const std::runtime_error & e) {
            assert(std::string(e.what()) == "decoder failed");
        }
    }
    {
        std::promise<void> started;
        std::atomic<bool> stopped{false};
        {
            SpeechQueue queue([] { return false; },
                [&](const std::string &, const SpeechQueue::Stop & stop) {
                    started.set_value();
                    while (!stop()) std::this_thread::yield();
                    stopped = true;
                    return false;
                });
            assert(queue.submit("test"));
            started.get_future().wait();
        }
        assert(stopped);
    }
    Turns turns;
    const auto first = turns.create();
    turns.cancel();
    const auto second = turns.create();
    assert(turns.cancelled(first) && !turns.cancelled(second));
}
