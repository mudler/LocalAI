#include "gowhisper.h"
#include "ggml-backend.h"
#include "whisper.h"
#include <algorithm>
#include <atomic>
#include <string>
#include <vector>

static struct whisper_vad_context *vctx;
static struct whisper_context *ctx;
static std::string vad_model;
static std::vector<float> flat_segs;

static std::atomic<int> g_abort{0};

static std::atomic<uintptr_t> g_go_new_segment_cb{0};
static std::atomic<uintptr_t> g_go_new_segment_user_data{0};

static bool abort_cb(void * /*user_data*/) {
    return g_abort.load(std::memory_order_relaxed) != 0;
}

static void new_segment_cb(struct whisper_context *cb_ctx,
                           struct whisper_state * /*state*/, int n_new,
                           void * /*user_data*/) {
    uintptr_t go_cb = g_go_new_segment_cb.load(std::memory_order_relaxed);
    if (go_cb == 0) {
        return;
    }
    int total = whisper_full_n_segments(cb_ctx);
    int idx_first = total - n_new;
    if (idx_first < 0) {
        idx_first = 0;
    }
    uintptr_t ud = g_go_new_segment_user_data.load(std::memory_order_relaxed);
    reinterpret_cast<go_new_segment_cb>(go_cb)(idx_first, n_new, ud);
}

extern "C" void set_abort(int v) {
    g_abort.store(v, std::memory_order_relaxed);
}

extern "C" void set_new_segment_callback(uintptr_t cb_ptr, uintptr_t user_data) {
    g_go_new_segment_cb.store(cb_ptr, std::memory_order_relaxed);
    g_go_new_segment_user_data.store(user_data, std::memory_order_relaxed);
}

static void ggml_log_cb(enum ggml_log_level level, const char *log,
                        void *data) {
  const char *level_str;

  if (!log) {
    return;
  }

  switch (level) {
  case GGML_LOG_LEVEL_DEBUG:
    level_str = "DEBUG";
    break;
  case GGML_LOG_LEVEL_INFO:
    level_str = "INFO";
    break;
  case GGML_LOG_LEVEL_WARN:
    level_str = "WARN";
    break;
  case GGML_LOG_LEVEL_ERROR:
    level_str = "ERROR";
    break;
  default: /* Potential future-proofing */
    level_str = "?????";
    break;
  }

  fprintf(stderr, "[%-5s] ", level_str);
  fputs(log, stderr);
  fflush(stderr);
}

int load_model(const char *const model_path, const char *const vad_model_path) {
  whisper_log_set(ggml_log_cb, nullptr);
  ggml_backend_load_all();

  vad_model = vad_model_path;
  if (!vad_model.empty()) {
    // whisper_full() opens this file on the first request. Opening it here
    // makes a wrong path fail the load instead of every transcription.
    struct whisper_vad_context *probe = whisper_vad_init_from_file_with_params(
        vad_model_path, whisper_vad_default_context_params());
    if (probe == nullptr) {
      fprintf(stderr, "error: Failed to init VAD model: %s\n", vad_model_path);
      return 2;
    }
    whisper_vad_free(probe);
  }

  struct whisper_context_params cparams = whisper_context_default_params();

  ctx = whisper_init_from_file_with_params(model_path, cparams);
  if (ctx == nullptr) {
    fprintf(stderr, "error: Also failed to init model as transcriber\n");
    return 1;
  }

  return 0;
}

int load_model_vad(const char *const model_path) {
  whisper_log_set(ggml_log_cb, nullptr);
  ggml_backend_load_all();

  struct whisper_vad_context_params vcparams =
      whisper_vad_default_context_params();

  // XXX: Overridden to false in upstream due to performance?
  // vcparams.use_gpu = true;

  vctx = whisper_vad_init_from_file_with_params(model_path, vcparams);
  if (vctx == nullptr) {
    fprintf(stderr, "error: Failed to init model as VAD\n");
    return 1;
  }

  return 0;
}

int vad(float pcmf32[], size_t pcmf32_len, float **segs_out,
        size_t *segs_out_len) {
  if (!whisper_vad_detect_speech(vctx, pcmf32, pcmf32_len)) {
    fprintf(stderr, "error: failed to detect speech\n");
    return 1;
  }

  struct whisper_vad_params params = whisper_vad_default_params();
  struct whisper_vad_segments *segs =
      whisper_vad_segments_from_probs(vctx, params);
  size_t segn = whisper_vad_segments_n_segments(segs);

  // fprintf(stderr, "Got segments %zd\n", segn);

  flat_segs.clear();

  for (int i = 0; i < segn; i++) {
    flat_segs.push_back(whisper_vad_segments_get_segment_t0(segs, i));
    flat_segs.push_back(whisper_vad_segments_get_segment_t1(segs, i));
  }

  // fprintf(stderr, "setting out variables: %p=%p -> %p, %p=%zx -> %zx\n",
  //         segs_out, *segs_out, flat_segs.data(), segs_out_len, *segs_out_len,
  //         flat_segs.size());
  *segs_out = flat_segs.data();
  *segs_out_len = flat_segs.size();

  // fprintf(stderr, "freeing segs\n");
  whisper_vad_free_segments(segs);

  // fprintf(stderr, "returning\n");
  return 0;
}

int transcribe(uint32_t threads, char *lang, bool translate, bool tdrz,
               float pcmf32[], size_t pcmf32_len, size_t *segs_out_len, char *prompt,
               float temperature) {
  whisper_full_params wparams =
      whisper_full_default_params(WHISPER_SAMPLING_GREEDY);

  wparams.n_threads = threads;
  if (*lang != '\0')
    wparams.language = lang;
  else {
    wparams.language = nullptr;
  }

  wparams.translate = translate;
  wparams.debug_mode = true;
  wparams.print_progress = true;
  wparams.tdrz_enable = tdrz;
  wparams.initial_prompt = prompt;
  // 0 keeps whisper.cpp's default: start greedy and fall back to higher
  // temperatures on decode failure, which is what OpenAI does for 0 too.
  wparams.temperature = temperature;
  wparams.vad = !vad_model.empty();
  wparams.vad_model_path = vad_model.c_str();

  // Reset stale abort flag from any prior cancelled call, then install the
  // ggml abort hook so a subsequent set_abort(1) from Go aborts the next
  // compute graph step.
  g_abort.store(0, std::memory_order_relaxed);
  // Only install the new-segment callback when streaming is requested
  // (Go side calls set_new_segment_callback before transcribe()). Leaving
  // it always-on is harmless but adds a function-pointer dispatch per
  // segment for the offline path.
  if (g_go_new_segment_cb.load(std::memory_order_relaxed) != 0) {
      wparams.new_segment_callback = new_segment_cb;
      wparams.new_segment_callback_user_data = nullptr;
  }
  wparams.abort_callback = abort_cb;
  wparams.abort_callback_user_data = nullptr;

  fprintf(stderr, "info: Enable tdrz: %d\n", tdrz);
  fprintf(stderr, "info: Initial prompt: \"%s\"\n", prompt);

  if (whisper_full(ctx, wparams, pcmf32, pcmf32_len)) {
    if (g_abort.load(std::memory_order_relaxed)) {
      return 2;   // aborted by client
    }
    fprintf(stderr, "error: transcription failed\n");
    return 1;
  }

  *segs_out_len = whisper_full_n_segments(ctx);

  return 0;
}

const char *get_segment_text(int i) {
  return whisper_full_get_segment_text(ctx, i);
}

// With VAD, whisper.cpp joins the stretches of speech with a 0.1 s pause and
// maps that pause onto all the silence it cut out. A segment boundary inside
// the pause then lands anywhere in the silence, so both getters move it to the
// speech it belongs to.
int64_t get_segment_t0(int i) {
  int64_t t0 = whisper_full_get_segment_t0(ctx, i);
  for (int s = 0; s < whisper_full_n_vad_segments(ctx); s++) {
    if (t0 < whisper_full_get_vad_segment_t1(ctx, s)) {
      return std::max(t0, whisper_full_get_vad_segment_t0(ctx, s));
    }
  }
  return t0;
}

int64_t get_segment_t1(int i) {
  int64_t t1 = whisper_full_get_segment_t1(ctx, i);
  for (int s = whisper_full_n_vad_segments(ctx) - 1; s >= 0; s--) {
    if (t1 > whisper_full_get_vad_segment_t0(ctx, s)) {
      t1 = std::min(t1, whisper_full_get_vad_segment_t1(ctx, s));
      return std::max(t1, get_segment_t0(i));
    }
  }
  return t1;
}

int n_tokens(int i) { return whisper_full_n_tokens(ctx, i); }

int32_t get_token_id(int i, int j) {
  return whisper_full_get_token_id(ctx, i, j);
}

bool get_segment_speaker_turn_next(int i) {
  return whisper_full_get_segment_speaker_turn_next(ctx, i);
}

// Language of the last whisper_full() run. When no language was requested
// this is the one whisper.cpp auto-detected. Returns "" when no id is known.
const char *get_detected_language() {
  // Without any speech whisper_full() returns before the detection, and the id
  // is still the one of an earlier run.
  if (!vad_model.empty() && whisper_full_n_vad_segments(ctx) == 0) {
    return "";
  }
  int id = whisper_full_lang_id(ctx);
  if (id < 0) {
    return "";
  }
  const char *lang = whisper_lang_str(id);
  return lang != nullptr ? lang : "";
}
