// SPDX-License-Identifier: MIT
#pragma once

// Included after the server implementation, like RealtimeStreamSession.
#include "sophon_dialogue.h"
#include "hash/hash.h"
#include <deque>

namespace sophon {
using Json = nlohmann::json;

class Talker {
    common_params params;
    std::thread loop;
public:
    server_context server;

    Talker(const Models & files, const common_params & brain) {
        const auto directory = std::filesystem::u8path(brain.model.path).parent_path();
        params.model.path = (directory / std::filesystem::u8path(files.model)).u8string();
        params.mmproj.path = (directory / std::filesystem::u8path(files.projector)).u8string();
        params.n_ctx = 8192;
        params.n_parallel = 1;
        params.n_gpu_layers = brain.n_gpu_layers;
        params.devices = brain.devices;
        params.mmproj_use_gpu = brain.mmproj_use_gpu;
        params.cpuparams = brain.cpuparams;
        params.cpuparams_batch = brain.cpuparams_batch;
        if (!server.load_model(params) || !server.impl->mtmd_cap.sophon_tts ||
            mtmd_gen_audio_get_info(server.impl->mctx).sample_rate != 24000) {
            throw std::runtime_error("expected Sophon-TTS-Flash and its audio projector");
        }
        loop = std::thread([this] { server.start_loop(); });
    }

    ~Talker() {
        server.terminate();
        loop.join();
    }
};

inline server_tokens tokenize(mtmd_context * mctx, const Prompt & prompt) {
    mtmd::bitmaps bitmaps;
    std::string text = prompt.text;
    const auto marker = get_media_marker();
    size_t pos = 0;
    for (const auto & window : prompt.audio) {
        pos = text.find("<|audio|>", pos);
        if (pos == std::string::npos) {
            throw std::runtime_error("missing Sophon audio placeholder");
        }
        text.replace(pos, 9, marker);
        pos += marker.size();
        bitmaps.entries.emplace_back(mtmd_bitmap_init_from_audio(window.size(), window.data()));
        auto & bitmap = bitmaps.entries.back();
        if (!bitmap.ptr) {
            throw std::runtime_error("cannot allocate Sophon audio window");
        }
        // Prefix reuse across turns must distinguish equal-length utterances.
        bitmap.set_id(hash_sha256_hex(window.data(), window.size() * sizeof(float)).c_str());
    }
    mtmd_input_text input{text.data(), text.size(), true, true};
    mtmd::input_chunks chunks(mtmd_input_chunks_init());
    auto media = bitmaps.c_ptr();
    if (mtmd_tokenize(mctx, chunks.ptr.get(), &input, media.data(), media.size())) {
        throw std::runtime_error("cannot tokenize Sophon input");
    }
    return server_tokens(chunks, true);
}

class Session {
    using Stream = grpc::ServerReaderWriter<backend::AudioToAudioResponse, backend::AudioToAudioRequest>;
    server_context & brain;
    server_context & talker;
    grpc::ServerContext & context;
    Stream & stream;
    Dialogue dialogue;
    std::mutex tokenize_mutex;
    AudioBuffer buffer;
    Turns turns;
    rts::ResponseOptions defaults{rts::OutMode::Audio, 1024, rts::ToolChoice::Auto};
    std::string voice, tools;
    int64_t sequence = 0;
    std::atomic<bool> closed{false};

    void send(const std::string & event, const Json & meta, const std::string & audio = {}) {
        backend::AudioToAudioResponse response;
        response.set_event(event);
        response.set_sequence(++sequence);
        if (!audio.empty()) {
            response.set_pcm(tts_pcm_f32_to_s16(audio));
            response.set_sample_rate(24000);
        } else {
            response.set_meta(meta.dump(-1, ' ', false, Json::error_handler_t::replace));
        }
        if (!stream.Write(response)) {
            closed = true;
            context.TryCancel();
        }
    }

    Completion generate(const Request & request, const Token & token, const Cancelled & stop) {
        auto reader = brain.get_response_reader();
        server_task task(SERVER_TASK_TYPE_COMPLETION);
        task.id = reader.get_new_id();
        task.id_slot = request.slot;
        {
            std::lock_guard<std::mutex> lock(tokenize_mutex);
            task.tokens = tokenize(brain.impl->mctx, request.prompt);
        }
        task.params.stream = true;
        task.params.n_predict = request.max_tokens;
        task.params.antiprompt = request.stops;
        task.params.sampling.temp = 0;
        if (request.ignore_eos) {
            task.params.sampling.ignore_eos = true;
            task.params.sampling.logit_bias = brain.get_meta().logit_bias_eog;
        }
        Completion completion;
        if (stop()) return completion;
        reader.post_task(std::move(task));
        while (auto result = reader.next(stop)) {
            if (result->is_error()) throw std::runtime_error(result->to_json().dump());
            if (auto * part = dynamic_cast<server_task_result_cmpl_partial *>(result.get())) {
                if (part->is_begin || part->is_progress) continue;
                completion.text += part->content.text;
                if (token && !token(part->content.text)) break;
            } else if (auto * end = dynamic_cast<server_task_result_cmpl_final *>(result.get())) {
                completion.eos = end->stop == STOP_TYPE_EOS;
                if (end->stop == STOP_TYPE_WORD) completion.text += end->stopping_word;
                break;
            } else {
                throw std::runtime_error("unexpected Sophon completion result");
            }
        }
        return completion;
    }

    bool speak(const std::string & text, const Cancelled & stop) {
        if (stop()) return false;
        bool emitted = false;
        auto reader = talker.get_response_reader();
        server_task task(SERVER_TASK_TYPE_TTS);
        task.id = reader.get_new_id();
        task.tts_inp.set_prompt(text);
        task.tts_inp.set_sophon_voice(voice);
        task.tts_inp.set_lang(voice == "chelsie_zh" || voice == "brand_zh" ? "zh" : "en");
        task.tts_inp.data.top_k = 50;
        task.tts_inp.data.stream = true;
        task.tts_inp.data.out_type = MTMD_HELPER_GEN_AUDIO_OUTTYPE_PCM;
        task.params.stream = true;
        task.params.sampling.temp = .7f;
        task.params.sampling.top_k = 50;
        reader.post_task(std::move(task));
        while (auto result = reader.next(stop)) {
            if (stop()) return false;
            if (result->is_error()) throw std::runtime_error(result->to_json().dump());
            auto * part = dynamic_cast<server_task_result_tts *>(result.get());
            if (!part) throw std::runtime_error("unexpected Sophon speech result");
            if (!part->audio.empty()) {
                send("response.audio.delta", {}, part->audio);
                emitted = true;
            }
            if (part->final) {
                if (!emitted) throw std::runtime_error("Sophon produced no speech");
                return !stop();
            }
        }
        return false;
    }

    rts::ResponseOptions options(const Json & payload) const {
        rts::ResponseOptions out;
        std::string error;
        if (!rts::parse_response_options(payload, defaults.out_mode, defaults.max_output_tokens,
                                         defaults.tool_choice, out, error)) {
            throw std::invalid_argument(error);
        }
        if (out.tool_choice == rts::ToolChoice::Required) {
            throw std::invalid_argument("Sophon supports tool_choice auto or none");
        }
        return out;
    }

    void update(const Json & data, bool initial) {
        const auto next = options(data);
        const auto speaker = data.value("voice", voice);
        if (!speaker.empty() && speaker != "chelsie" && speaker != "chelsie_zh" &&
            speaker != "brand" && speaker != "brand_en" && speaker != "brand_zh") {
            throw std::invalid_argument("unknown Sophon voice");
        }
        if (data.contains("tools") && !data.at("tools").is_array()) {
            throw std::invalid_argument("expected a tools array");
        }
        dialogue.instructions = data.value("instructions", dialogue.instructions);
        if (data.contains("tools")) tools = data.at("tools").dump();
        defaults = next;
        voice = speaker;
        send(initial ? "session.created" : "session.updated",
             {{"input_sample_rate", 16000}, {"output_sample_rate", 24000},
              {"voices", {"chelsie", "brand", "chelsie_zh", "brand_zh"}}});
    }

    void respond(uint64_t id, const Json & data) {
        if (buffer.blocked()) throw std::invalid_argument("Sophon needs a valid new input");
        const auto opts = options(data);
        dialogue.tools = opts.tool_choice == rts::ToolChoice::None ? "" : tools;
        dialogue.max_tokens = opts.max_output_tokens;
        Cancelled cancelled = [&] { return closed || turns.cancelled(id) || context.IsCancelled(); };
        std::string transcript;
        SpeechQueue speech(cancelled, [&](const std::string & text, const Cancelled & stop) {
            if (!speak(text, stop) || stop()) return false;
            // Publish only clauses the talker actually finished. A queued
            // or interrupted clause must not appear as completed speech.
            send("response.audio_transcript.delta", {{"delta", text}});
            transcript += text;
            return !stop();
        });
        Cancelled stop = [&] { return speech.stopped(); };
        const bool ok = dialogue.reply(
            [&](const Request & req, Token token) { return generate(req, token, stop); },
            [&](const std::string & text) {
                if (stop()) return false;
                if (opts.out_mode != rts::OutMode::Text) return speech.submit(text);
                send("response.text.delta", {{"delta", text}});
                transcript += text;
                return !stop();
            },
            [&](const ToolCall & call) {
                if (!stop()) send("response.function_call_arguments.done",
                    {{"call_id", call.id}, {"return_call_id", true}, {"name", call.name}, {"arguments", call.arguments}});
            }, stop, [&] { return speech.drain(); });
        // Early returns can bypass the history commit callback. Join even
        // then so a decoder failure reaches the client before response.done.
        if (!speech.drain() && !cancelled()) throw std::runtime_error("Sophon speech interrupted");
        if (!ok && !cancelled()) throw std::invalid_argument("Sophon needs user input or a pending tool result");
        send("response.done", {{"status", cancelled() ? "cancelled" : "completed"}, {"text", transcript}});
    }

    void handle(const backend::AudioToAudioRequest & req, uint64_t id) {
        if (req.has_config()) {
            const auto & config = req.config();
            rts::SessionParams p;
            std::string error;
            if (!rts::parse_session_params({config.params().begin(), config.params().end()}, p, error)) {
                throw std::invalid_argument(error);
            }
            Json data{{"instructions", config.system_prompt()}, {"voice", config.voice()}};
            if (!config.tools().empty()) data["tools"] = Json::parse(config.tools());
            defaults = {p.out_mode.value_or(rts::OutMode::Audio), p.max_output_tokens, p.tool_choice};
            if (config.reset()) {
                dialogue.reset();
                buffer = {};
            }
            tools.clear();
            update(data, sequence == 0);
            return;
        }
        if (req.has_frame()) {
            buffer.append(req.frame().pcm());
            if (!req.frame().end_of_input()) return;
        }
        const auto & ctl = req.control();
        const auto & name = ctl.event();
        const auto data = ctl.payload().empty() ? Json::object() : Json::parse(ctl.payload());
        if (req.has_frame() || name == "input_audio_buffer.commit") {
            try {
                dialogue.hear(buffer.commit());
            } catch (const std::invalid_argument &) {
                dialogue.discard_pending();
                throw;
            }
            send("input_audio_buffer.committed", Json::object());
        } else if (name == "input_audio_buffer.clear") {
            buffer.clear();
            if (buffer.blocked()) dialogue.discard_pending();
        } else if (name == "session.update") {
            update(data, false);
        } else if (name == "response.create") {
            respond(id, data);
        } else if (name == "conversation.item.create") {
            if (data.at("type") == "function_call_output") {
                if (!dialogue.tool_result(data.at("call_id"), data.at("output"))) {
                    throw std::invalid_argument("unexpected function result");
                }
                buffer.accept_item();
            } else if (data.at("type") == "message" && data.at("role") == "user") {
                std::string text;
                for (const auto & part : data.at("content")) {
                    if (part.at("type") == "input_text") text += part.at("text").get<std::string>();
                }
                try {
                    dialogue.type(text);
                } catch (const std::invalid_argument &) {
                    dialogue.discard_pending();
                    throw;
                }
                if (!text.empty()) buffer.accept_item();
            } else {
                throw std::invalid_argument("unsupported conversation item");
            }
        } else {
            throw std::invalid_argument("unknown Sophon control event");
        }
    }

public:
    Session(server_context & brain, server_context & talker, grpc::ServerContext & context, Stream & stream)
        : brain(brain), talker(talker), context(context), stream(stream) {}

    grpc::Status run() {
        backend::AudioToAudioRequest req;
        if (!stream.Read(&req) || !req.has_config()) {
            return {grpc::StatusCode::INVALID_ARGUMENT, "expected audio config"};
        }
        try {
            handle(req, 0);
        } catch (const std::exception & e) {
            return {grpc::StatusCode::INVALID_ARGUMENT, e.what()};
        }
        // The worker owns dialogue state and hands off writes to the speech
        // queue during synthesis. The RPC thread keeps reading controls.
        std::mutex mutex;
        std::condition_variable ready;
        std::deque<std::pair<backend::AudioToAudioRequest, uint64_t>> pending;
        size_t bytes = 0;
        std::thread worker([&] {
            while (true) {
                std::unique_lock<std::mutex> lock(mutex);
                ready.wait(lock, [&] { return closed || !pending.empty(); });
                if (closed) break;
                auto item = std::move(pending.front());
                pending.pop_front();
                bytes -= item.first.ByteSizeLong();
                lock.unlock();
                try {
                    handle(item.first, item.second);
                } catch (const std::exception & e) {
                    if (item.second && turns.cancelled(item.second)) {
                        send("response.done", {{"status", "cancelled"}});
                    } else {
                        send("error", {{"type", "server_error"}, {"message", e.what()},
                                       {"response_scoped", item.second != 0}});
                    }
                }
            }
        });
        grpc::Status status;
        while (!closed && stream.Read(&req)) {
            if (req.control().event() == "response.cancel") {
                turns.cancel();
                continue;
            }
            std::lock_guard<std::mutex> lock(mutex);
            bytes += req.ByteSizeLong();
            if (bytes > 8 * 1024 * 1024 || pending.size() >= 8192) {
                status = {grpc::StatusCode::RESOURCE_EXHAUSTED, "Sophon input queue full"};
                break;
            }
            const auto id = req.control().event() == "response.create" ? turns.create() : 0;
            pending.emplace_back(std::move(req), id);
            ready.notify_one();
        }
        {
            std::lock_guard<std::mutex> lock(mutex);
            closed = true;
        }
        ready.notify_one();
        worker.join();
        return status;
    }
};
} // namespace sophon
