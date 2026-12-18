package e2ebackends_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	laudio "github.com/mudler/LocalAI/pkg/audio"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/sound"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/phayes/freeport"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Environment variables consumed by the suite.
//
// Required (one of):
//
//	BACKEND_IMAGE            Docker image tag to test (e.g. local-ai-backend:llama-cpp).
//
// Required model source (one of):
//
//	BACKEND_TEST_MODEL_URL   HTTP(S) URL of a model file to download before the test.
//	BACKEND_TEST_MODEL_FILE  Path to an already-available model file (skips download).
//	BACKEND_TEST_MODEL_NAME  HuggingFace model id (e.g. "Qwen/Qwen2.5-0.5B-Instruct").
//	                         Passed verbatim as ModelOptions.Model; backends like vllm
//	                         resolve it themselves and no local file is downloaded.
//
// Optional:
//
//	BACKEND_TEST_MMPROJ_URL  HTTP(S) URL of an mmproj file (audio/vision encoder)
//	                         to download alongside the main model — required for
//	                         multimodal models like Qwen3-ASR-0.6B-GGUF.
//	BACKEND_TEST_MMPROJ_FILE Path to an already-available mmproj file.
//	BACKEND_TEST_EXTRA_FILES Pipe-separated list of companion files to download
//	                         next to the main model. Each entry is "<url>" or
//	                         "<url>#<local-name>" (the optional suffix renames
//	                         the file on disk — useful for sherpa-onnx models
//	                         whose loader expects specific names like
//	                         encoder.int8.onnx).
//	BACKEND_TEST_AUDIO_URL   HTTP(S) URL of a sample audio file used by the
//	                         transcription specs.
//	BACKEND_TEST_AUDIO_FILE  Path to an already-available sample audio file.
//	BACKEND_TEST_CAPS        Comma-separated list of capabilities to exercise.
//	                         Supported values: health, load, predict, stream,
//	                         embeddings, tools, transcription, image.
//	                         Defaults to "health,load,predict,stream".
//	                         A backend that only does embeddings would set this to
//	                         "health,load,embeddings"; an image-generation backend
//	                         that cannot be driven by a text prompt can set it to
//	                         "health,load,image".
//	                         "tools" asks the backend to extract a tool call from the
//	                         model output into ChatDelta.tool_calls.
//	                         "image" exercises the GenerateImage RPC and asserts a
//	                         non-empty file is written to the requested dst path.
//	                         "context_overflow" streams a prompt longer than the
//	                         context and asserts the backend fails the stream with
//	                         an error status WITHOUT first sending the error text as
//	                         a content chunk (which clients would read as model output).
//	                         "long_prefill" sends a prompt long enough to span more
//	                         than one prefill batch and asserts the answer still
//	                         reflects the prompt. Catches GPU backends whose kernels
//	                         were built for the wrong architecture, which corrupt
//	                         batched prefill while short prompts stay correct.
//	BACKEND_TEST_IMAGE_PROMPT Override the positive prompt for the image spec
//	                         (default: "a photograph of an astronaut riding a horse").
//	BACKEND_TEST_IMAGE_STEPS Override the diffusion step count for the image spec
//	                         (default: 4 — keeps CPU-only runs under a few minutes).
//	BACKEND_TEST_PROMPT      Override the prompt used by predict/stream specs.
//	BACKEND_TEST_CTX_SIZE    Override the context size passed to LoadModel (default 512).
//	BACKEND_TEST_THREADS     Override Threads passed to LoadModel (default 4).
//	BACKEND_TEST_OPTIONS     Comma-separated Options[] entries passed to LoadModel,
//	                         e.g. "tool_parser:hermes,reasoning_parser:qwen3".
//	BACKEND_TEST_EMBEDDING_LAYOUT Expected EmbeddingResult layout: "final" or
//	                         "per_token". When set, the embeddings spec also
//	                         validates tokens/dim against the returned payload.
//	BACKEND_TEST_CACHE_TYPE_K Sets ModelOptions.CacheTypeKey (llama.cpp -ctk),
//	                         e.g. "q8_0" — exercises KV-cache quantization code paths.
//	BACKEND_TEST_CACHE_TYPE_V Sets ModelOptions.CacheTypeValue (llama.cpp -ctv).
//	BACKEND_TEST_TOOL_PROMPT Override the user prompt for the tools spec
//	                         (default: "What's the weather like in Paris, France?").
//	BACKEND_TEST_TOOL_NAME   Override the function name expected in the tool call
//	                         (default: "get_weather").
//	BACKEND_TEST_TTS_TEXT    Override the text synthesized by the tts/ttsstream
//	                         specs (default: "The quick brown fox jumps over the
//	                         lazy dog.").
//	BACKEND_TEST_TTS_MIN_SECONDS, BACKEND_TEST_TTS_MAX_SECONDS,
//	BACKEND_TEST_TTS_MIN_RMS
//	                         When any is set, the tts spec also decodes the WAV
//	                         it wrote and asserts the duration is inside the
//	                         range and the s16 RMS is at least the floor. This
//	                         separates real speech from a silent or runaway
//	                         (missing EOS) output.
//	BACKEND_TEST_TRANSCRIPT_CONTAINS
//	                         Comma-separated words; the transcription spec asserts
//	                         the text contains at least one (case-insensitive),
//	                         e.g. "country" for the jfk.wav sample.
//	                         "grammar" constrains Predict with a tool-call grammar
//	                         built from a JSON schema, sent in GBNF and in the
//	                         llguidance form, and checks the call. With
//	                         BACKEND_TEST_GRAMMAR_ENGINE (gbnf or llguidance) it
//	                         also checks which of the two forms the backend used.
//	                         "grammar_stress" does the same with a large tool set
//	                         (BACKEND_TEST_GRAMMAR_STRESS_TOOLS tools, default 48)
//	                         and reports the time per token.
//	                         "paged_overcommit", "paged_parity", "paged_budget",
//	                         "paged_cache" and "paged_attach" exercise the llama.cpp paged serving mode
//	                         and need BACKEND_TEST_OPTIONS with paged_kv and parallel
//	                         (see the test-extra-backend-llama-cpp-paged target):
//	                         more requests than the KV pool holds all complete,
//	                         greedy output does not change when requests share
//	                         the pool or are preempted, decoding streams keep
//	                         advancing while a long prompt is read, and the prompt
//	                         cache still serves a repeated prompt.
//	                         The "s2s" capability exercises AudioToAudioStream
//	                         with BACKEND_TEST_AUDIO_* as the spoken input
//	                         (a text turn with a tool, then its result).
//
// The suite is intentionally model-format-agnostic: it only ever passes the
// file path to LoadModel, so GGUF, ONNX, safetensors, .bin etc. all work so
// long as the backend under test accepts that format.
const (
	capHealth         = "health"
	capLoad           = "load"
	capPredict        = "predict"
	capStream         = "stream"
	capCtxOverflow    = "context_overflow"
	capEmbeddings     = "embeddings"
	capTools          = "tools"
	capTranscription  = "transcription"
	capTTS            = "tts"
	capS2S            = "s2s"
	capImage          = "image"
	capFaceDetect     = "face_detect"
	capFaceEmbed      = "face_embed"
	capFaceVerify     = "face_verify"
	capFaceAnalyze    = "face_analyze"
	capFaceAntispoof  = "face_antispoof"
	capVoiceEmbed     = "voice_embed"
	capVoiceVerify    = "voice_verify"
	capVoiceAnalyze   = "voice_analyze"
	capAudioTransform = "audio_transform"
	capLogprobs       = "logprobs"
	capLongPrefill    = "long_prefill"
	capLogitBias      = "logit_bias"
	capTokenize       = "tokenize"
	capTokenClassify  = "token_classify"
	capGrammar        = "grammar"
	capGrammarStress  = "grammar_stress"
	capPagedOver      = "paged_overcommit"
	capPagedParity    = "paged_parity"
	capPagedBudget    = "paged_budget"
	capPagedCache     = "paged_cache"
	capPagedAttach    = "paged_attach"
	capPagedResume    = "paged_resume"
	capPagedStash     = "paged_stash"

	defaultPrompt             = "The capital of France is"
	streamPrompt              = "Once upon a time"
	defaultToolPrompt         = "What's the weather like in Paris, France?"
	defaultToolName           = "get_weather"
	defaultImagePrompt        = "a photograph of an astronaut riding a horse"
	defaultImageSteps         = 4
	defaultVerifyDistanceCeil = float32(0.6) // upper bound for same-person; SFace runs closer to 0.5 ArcFace to 0.35.
	defaultTTSText            = "The quick brown fox jumps over the lazy dog."
)

func defaultCaps() map[string]bool {
	return map[string]bool{
		capHealth:  true,
		capLoad:    true,
		capPredict: true,
		capStream:  true,
	}
}

// splitURLAndName parses a "<url>#<local-name>" entry. The #name suffix is
// optional — if absent, defaultName is returned. Used by the main-model
// and extras download paths so a test can rename downloaded files to the
// shape the backend's loader expects.
func splitURLAndName(entry, defaultName string) (url, name string) {
	if hash := strings.Index(entry, "#"); hash >= 0 {
		return entry[:hash], entry[hash+1:]
	}
	return entry, defaultName
}

// parseCaps reads BACKEND_TEST_CAPS and returns the enabled capability set.
// An empty/unset value falls back to defaultCaps().
func parseCaps() map[string]bool {
	raw := strings.TrimSpace(os.Getenv("BACKEND_TEST_CAPS"))
	if raw == "" {
		return defaultCaps()
	}
	caps := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(strings.ToLower(part))
		if part != "" {
			caps[part] = true
		}
	}
	return caps
}

var _ = Describe("Backend container", Ordered, func() {
	var (
		caps       map[string]bool
		workDir    string
		binaryDir  string
		modelFile  string // set when a local file is used
		modelName  string // set when a HuggingFace model id is used
		mmprojFile string // optional multimodal projector
		mediaMark  string // the media marker the backend reported at load
		audioFile  string // optional audio fixture for transcription specs
		// Face fixtures: two photos of the same person + one different person.
		faceFile1 string
		faceFile2 string
		faceFile3 string
		// Spoof fixture: a photo that the antispoofing model should
		// classify as fake (e.g. printed photo / screen replay). Only
		// exercised when capFaceAntispoof is enabled and the env var
		// is set.
		faceSpoofFile string
		// Voice fixtures: two clips of the same speaker + one different speaker.
		voiceFile1 string
		voiceFile2 string
		voiceFile3 string
		// voiceVerifyCeiling is the upper-bound cosine distance for a
		// same-speaker pair; varies with the recognizer (ECAPA-TDNN
		// runs close to 0.2, WeSpeaker around 0.3).
		voiceVerifyCeiling float32
		// verifyCeiling is the upper-bound cosine distance for a
		// same-person pair; each model configuration can override it via
		// BACKEND_TEST_VERIFY_DISTANCE_CEILING because SFace's distance
		// distribution is wider than ArcFace's.
		verifyCeiling float32
		addr          string
		serverCmd     *exec.Cmd
		conn          *grpc.ClientConn
		client        pb.BackendClient
		prompt        string
		options       []string
	)

	BeforeAll(func() {
		image := os.Getenv("BACKEND_IMAGE")
		// BACKEND_BINARY is an escape hatch for hardware-gated backends (e.g. ds4)
		// where building a full Docker image around an 80+ GB model is impractical.
		// Points at a `run.sh` produced by `make -C backend/cpp/<name> package`
		// (`make -C backend/go/ds4 build` for ds4).
		binary := os.Getenv("BACKEND_BINARY")
		Expect(image != "" || binary != "").To(BeTrue(),
			"either BACKEND_IMAGE or BACKEND_BINARY env var must be set")
		Expect(image != "" && binary != "").To(BeFalse(),
			"BACKEND_IMAGE and BACKEND_BINARY are mutually exclusive")
		if binary != "" {
			Expect(filepath.Base(binary)).To(Equal("run.sh"),
				"BACKEND_BINARY must point at a run.sh produced by 'make -C backend/cpp/<name> package'")
		}

		modelURL := os.Getenv("BACKEND_TEST_MODEL_URL")
		modelFile = os.Getenv("BACKEND_TEST_MODEL_FILE")
		modelName = os.Getenv("BACKEND_TEST_MODEL_NAME")
		Expect(modelURL != "" || modelFile != "" || modelName != "").To(BeTrue(),
			"one of BACKEND_TEST_MODEL_URL, BACKEND_TEST_MODEL_FILE, or BACKEND_TEST_MODEL_NAME must be set")

		caps = parseCaps()
		src := image
		if src == "" {
			src = binary
		}
		GinkgoWriter.Printf("Testing src=%q with capabilities=%v\n", src, keys(caps))

		prompt = os.Getenv("BACKEND_TEST_PROMPT")
		if prompt == "" {
			prompt = defaultPrompt
		}

		if raw := strings.TrimSpace(os.Getenv("BACKEND_TEST_OPTIONS")); raw != "" {
			for _, opt := range strings.Split(raw, ",") {
				opt = strings.TrimSpace(opt)
				if opt != "" {
					options = append(options, opt)
				}
			}
		}

		var err error
		workDir, err = os.MkdirTemp("", "backend-e2e-*")
		Expect(err).NotTo(HaveOccurred())

		if image != "" {
			binaryDir = filepath.Join(workDir, "rootfs")
			Expect(os.MkdirAll(binaryDir, 0o755)).To(Succeed())
			extractImage(image, binaryDir)
		} else {
			binaryDir = filepath.Dir(binary)
		}
		Expect(filepath.Join(binaryDir, "run.sh")).To(BeAnExistingFile())

		// Download the model once if not provided and no HF name given.
		// BACKEND_TEST_MODEL_URL accepts an optional "#<local-name>" suffix
		// for cases where the backend expects the model file to have a
		// specific name (e.g. sherpa-onnx's online recognizer finds
		// encoder/decoder/joiner by filename substring).
		if modelFile == "" && modelName == "" {
			url, name := splitURLAndName(modelURL, "model.bin")
			modelFile = filepath.Join(workDir, name)
			downloadFile(url, modelFile)
		}

		// Multi-file models (sherpa-onnx streaming zipformer, sherpa-onnx
		// Omnilingual, any split encoder/decoder/joiner bundle) need
		// companion files next to the main model. BACKEND_TEST_EXTRA_FILES
		// is a pipe-separated list of "<url>[#<local-name>]" entries; each
		// is downloaded into the same directory as modelFile. The optional
		// <local-name> renames the saved file (useful when upstream URLs
		// have stamp/version suffixes the loader doesn't recognise).
		if extraSpec := strings.TrimSpace(os.Getenv("BACKEND_TEST_EXTRA_FILES")); extraSpec != "" && modelFile != "" {
			modelDir := filepath.Dir(modelFile)
			for _, entry := range strings.Split(extraSpec, "|") {
				entry = strings.TrimSpace(entry)
				if entry == "" {
					continue
				}
				url, name := splitURLAndName(entry, filepath.Base(entry))
				downloadFile(url, filepath.Join(modelDir, name))
			}
		}

		// Multimodal projector (mmproj): required by audio/vision-capable
		// llama.cpp models like Qwen3-ASR-0.6B-GGUF. Either file or URL.
		mmprojFile = os.Getenv("BACKEND_TEST_MMPROJ_FILE")
		if mmprojFile == "" {
			if url := os.Getenv("BACKEND_TEST_MMPROJ_URL"); url != "" {
				mmprojFile = filepath.Join(workDir, "mmproj.bin")
				downloadFile(url, mmprojFile)
			}
		}

		// Audio fixture for the transcription specs.
		audioFile = os.Getenv("BACKEND_TEST_AUDIO_FILE")
		if audioFile == "" {
			if url := os.Getenv("BACKEND_TEST_AUDIO_URL"); url != "" {
				audioFile = filepath.Join(workDir, "sample.wav")
				downloadFile(url, audioFile)
			}
		}

		// Face fixtures for the face-recognition specs.
		faceFile1 = resolveFaceFixture(workDir, "BACKEND_TEST_FACE_IMAGE_1", "face_a_1.jpg")
		faceFile2 = resolveFaceFixture(workDir, "BACKEND_TEST_FACE_IMAGE_2", "face_a_2.jpg")
		faceFile3 = resolveFaceFixture(workDir, "BACKEND_TEST_FACE_IMAGE_3", "face_b.jpg")
		faceSpoofFile = resolveFaceFixture(workDir, "BACKEND_TEST_FACE_SPOOF_IMAGE", "face_spoof.jpg")
		verifyCeiling = envFloat32("BACKEND_TEST_VERIFY_DISTANCE_CEILING", defaultVerifyDistanceCeil)

		// Voice fixtures for the voice-recognition specs. Same resolver
		// as faces — the helper is content-agnostic.
		voiceFile1 = resolveFaceFixture(workDir, "BACKEND_TEST_VOICE_AUDIO_1", "voice_a_1.wav")
		voiceFile2 = resolveFaceFixture(workDir, "BACKEND_TEST_VOICE_AUDIO_2", "voice_a_2.wav")
		voiceFile3 = resolveFaceFixture(workDir, "BACKEND_TEST_VOICE_AUDIO_3", "voice_b.wav")
		voiceVerifyCeiling = envFloat32("BACKEND_TEST_VOICE_VERIFY_DISTANCE_CEILING", 0.4)

		// Pick a free port and launch the backend.
		port, err := freeport.GetFreePort()
		Expect(err).NotTo(HaveOccurred())
		addr = fmt.Sprintf("127.0.0.1:%d", port)

		Expect(os.Chmod(filepath.Join(binaryDir, "run.sh"), 0o755)).To(Succeed())
		// Mark any other top-level files executable (extraction may strip perms).
		entries, _ := os.ReadDir(binaryDir)
		for _, e := range entries {
			if !e.IsDir() && !strings.HasSuffix(e.Name(), ".sh") {
				_ = os.Chmod(filepath.Join(binaryDir, e.Name()), 0o755)
			}
		}

		serverCmd = exec.Command(filepath.Join(binaryDir, "run.sh"), "--addr="+addr)
		serverCmd.Stdout = GinkgoWriter
		serverCmd.Stderr = GinkgoWriter
		Expect(serverCmd.Start()).To(Succeed())

		// Wait for the gRPC port to accept connections.
		Eventually(func() error {
			c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
			if err != nil {
				return err
			}
			_ = c.Close()
			return nil
		}, 30*time.Second, 200*time.Millisecond).Should(Succeed(), "backend did not start")

		conn, err = grpc.Dial(addr,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(50*1024*1024)),
		)
		Expect(err).NotTo(HaveOccurred())
		client = pb.NewBackendClient(conn)
	})

	AfterAll(func() {
		if conn != nil {
			_ = conn.Close()
		}
		if serverCmd != nil && serverCmd.Process != nil {
			_ = serverCmd.Process.Kill()
			_, _ = serverCmd.Process.Wait()
		}
		if workDir != "" {
			_ = os.RemoveAll(workDir)
		}
	})

	It("responds to Health", func() {
		if !caps[capHealth] {
			Skip("health capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := client.Health(ctx, &pb.HealthMessage{})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetMessage()).NotTo(BeEmpty())
	})

	It("loads the model", func() {
		if !caps[capLoad] {
			Skip("load capability not enabled")
		}
		ctxSize := envInt32("BACKEND_TEST_CTX_SIZE", 512)
		threads := envInt32("BACKEND_TEST_THREADS", 4)

		// Prefer a HuggingFace model id when provided (e.g. for vllm);
		// otherwise fall back to a downloaded/local file path.
		modelRef := modelFile
		var modelPath string
		if modelName != "" {
			modelRef = modelName
		} else {
			modelPath = modelFile
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		res, err := client.LoadModel(ctx, &pb.ModelOptions{
			Model:          modelRef,
			ModelFile:      modelPath,
			ContextSize:    ctxSize,
			Threads:        threads,
			NGPULayers:     0,
			MMap:           true,
			NBatch:         128,
			Embeddings:     caps[capEmbeddings],
			Options:        options,
			MMProj:         mmprojFile,
			CacheTypeKey:   os.Getenv("BACKEND_TEST_CACHE_TYPE_K"),
			CacheTypeValue: os.Getenv("BACKEND_TEST_CACHE_TYPE_V"),
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetSuccess()).To(BeTrue(), "LoadModel failed: %s", res.GetMessage())
		if mmprojFile != "" {
			meta, err := client.ModelMetadata(ctx, &pb.ModelOptions{Model: modelRef, ModelFile: modelPath})
			if err == nil {
				mediaMark = meta.GetMediaMarker()
			}
		}
	})

	It("generates output via Predict", func() {
		if !caps[capPredict] {
			Skip("predict capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		res, err := client.Predict(ctx, &pb.PredictOptions{
			Prompt:      prompt,
			Tokens:      20,
			Temperature: 0.1,
			TopK:        40,
			TopP:        0.9,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetMessage()).NotTo(BeEmpty(), "Predict produced empty output")
		GinkgoWriter.Printf("Predict: %q (tokens=%d, prompt_tokens=%d)\n",
			res.GetMessage(), res.GetTokens(), res.GetPromptTokens())
	})

	// Regression guard for GPU backends compiled without an explicit device
	// architecture. LocalAI built ds4's CUDA objects with no -arch/-gencode, so
	// on a GB10 (sm_121) the kernels ran as JIT'd PTX for nvcc's default
	// architecture and silently corrupted any prefill batch of 128 tokens or
	// more: the model produced text unrelated to the prompt. Short prompts stayed
	// correct, so every other spec here passed. Only a prompt long enough to need
	// a multi-batch prefill exposes it.
	It("answers a prompt long enough to span multiple prefill batches", func() {
		if !caps[capLongPrefill] {
			Skip("long_prefill capability not enabled")
		}
		const needle = "PLATYPUS"
		filler := strings.Repeat("The merchants kept careful ledgers of every voyage they financed. ", 20)
		longPrompt := "Read this passage.\n\n" + filler +
			"\nThe secret word is " + needle + ".\n" + filler +
			"\nQuestion: what is the secret word?\nAnswer: The secret word is"

		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
		defer cancel()
		res, err := client.Predict(ctx, &pb.PredictOptions{
			Prompt:      longPrompt,
			Tokens:      300,
			Temperature: 0.1,
			TopK:        40,
			TopP:        0.9,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetMessage()).NotTo(BeEmpty(), "long prompt produced empty output")
		// Only meaningful if the prompt really did exceed one batch. Backends that
		// do not report prompt tokens still run the substring assertion below.
		if res.GetPromptTokens() > 0 {
			Expect(res.GetPromptTokens()).To(BeNumerically(">", 128),
				"prompt is too short to span multiple prefill batches; this spec would not prove anything")
		}
		Expect(strings.ToUpper(string(res.GetMessage()))).To(ContainSubstring(needle),
			"a long prompt lost information the model repeats correctly from a short one - "+
				"batched prefill is corrupting state (check the backend's device architecture flags)")
		GinkgoWriter.Printf("LongPrefill: prompt_tokens=%d tokens=%d msg=%q\n",
			res.GetPromptTokens(), res.GetTokens(), res.GetMessage())
	})

	// Regression guard for the raw-prompt tokenize RPC. The llama.cpp handler
	// read the prompt from the wrong JSON key ("content" instead of "prompt"),
	// so any non-empty prompt threw and the RPC returned "Unexpected error in
	// RPC handling". The mock backend reimplements TokenizeString in Go, so only
	// a real backend exercises the C++ path — this spec is that coverage.
	It("tokenizes a prompt via TokenizeString", func() {
		if !caps[capTokenize] {
			Skip("tokenize capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := client.TokenizeString(ctx, &pb.PredictOptions{Prompt: prompt})
		Expect(err).NotTo(HaveOccurred(), "TokenizeString RPC failed")
		Expect(res.GetTokens()).NotTo(BeEmpty(), "TokenizeString returned no tokens for a non-empty prompt")
		GinkgoWriter.Printf("Tokenize: %d tokens for %q\n", len(res.GetTokens()), prompt)
	})

	It("streams output via PredictStream", func() {
		if !caps[capStream] {
			Skip("stream capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		stream, err := client.PredictStream(ctx, &pb.PredictOptions{
			Prompt:      streamPrompt,
			Tokens:      20,
			Temperature: 0.1,
			TopK:        40,
			TopP:        0.9,
		})
		Expect(err).NotTo(HaveOccurred())

		var chunks int
		var combined string
		var firstChunks []string
		for {
			msg, err := stream.Recv()
			if err == io.EOF {
				break
			}
			Expect(err).NotTo(HaveOccurred())
			if len(msg.GetMessage()) > 0 {
				chunks++
				combined += string(msg.GetMessage())
				if len(firstChunks) < 2 {
					firstChunks = append(firstChunks, string(msg.GetMessage()))
				}
			}
		}
		Expect(chunks).To(BeNumerically(">", 0), "no stream chunks received")
		// Regression guard: a bug in llama-cpp's grpc-server.cpp caused the
		// role-init array element to get the same ChatDelta stamped, duplicating
		// the first content token. Applies to any streaming backend.
		if len(firstChunks) >= 2 {
			Expect(firstChunks[0]).NotTo(Equal(firstChunks[1]),
				"first content token was duplicated: %v", firstChunks)
		}
		GinkgoWriter.Printf("Stream: %d chunks, combined=%q\n", chunks, combined)
	})

	It("fails a stream whose prompt exceeds the context without emitting content", func() {
		if !caps[capCtxOverflow] {
			Skip("context_overflow capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		// Far more tokens than any test context (default 512).
		stream, err := client.PredictStream(ctx, &pb.PredictOptions{
			Prompt: strings.Repeat("overflow ", 8*int(envInt32("BACKEND_TEST_CTX_SIZE", 512))+64),
			Tokens: 8,
		})
		Expect(err).NotTo(HaveOccurred())

		var content string
		var streamErr error
		for {
			msg, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				streamErr = err
				break
			}
			content += string(msg.GetMessage())
		}
		Expect(streamErr).To(HaveOccurred(), "an over-long prompt must fail the stream")
		Expect(streamErr.Error()).To(ContainSubstring("exceeds the available context size"))
		// Before the fix the backend wrote the error text as a Reply message
		// first. LocalAI forwarded it as assistant content on a 200 stream.
		Expect(content).To(BeEmpty(), "error text was streamed as content: %q", content)
	})

	// Logprobs: backends that wire OpenAI-compatible logprobs return a
	// JSON-encoded payload in Reply.logprobs (see backend.proto). The exact
	// shape is backend-specific; we only assert that the field is populated
	// when requested. Gated by capLogprobs because not every backend
	// implements it.
	It("returns logprobs when requested", func() {
		if !caps[capLogprobs] {
			Skip("logprobs capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		res, err := client.Predict(ctx, &pb.PredictOptions{
			Prompt:      prompt,
			Tokens:      10,
			Temperature: 0.1,
			TopK:        40,
			TopP:        0.9,
			Logprobs:    1,
			TopLogprobs: 1,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetMessage()).NotTo(BeEmpty(), "Predict produced empty output")
		Expect(res.GetLogprobs()).NotTo(BeEmpty(), "Reply.logprobs was empty when requested")
		GinkgoWriter.Printf("Logprobs: %d bytes\n", len(res.GetLogprobs()))
	})

	// Logit bias: encoded as a JSON string keyed by token id. We don't
	// know the model's tokenizer, so we exercise the API path with a
	// nonsense bias map that any backend should accept and ignore for
	// unknown ids. The assertion is that the request succeeds — proving
	// the LogitBias plumbing is wired end-to-end.
	It("accepts logit_bias when supplied", func() {
		if !caps[capLogitBias] {
			Skip("logit_bias capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		res, err := client.Predict(ctx, &pb.PredictOptions{
			Prompt:      prompt,
			Tokens:      10,
			Temperature: 0.1,
			TopK:        40,
			TopP:        0.9,
			LogitBias:   `{"1":-100}`,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetMessage()).NotTo(BeEmpty(), "Predict produced empty output with logit_bias")
	})

	It("computes embeddings via Embedding", func() {
		if !caps[capEmbeddings] {
			Skip("embeddings capability not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := client.Embedding(ctx, &pb.PredictOptions{
			Embeddings: prompt,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetEmbeddings()).NotTo(BeEmpty(), "Embedding returned empty vector")

		expectedLayout := strings.ToLower(strings.TrimSpace(os.Getenv("BACKEND_TEST_EMBEDDING_LAYOUT")))
		if expectedLayout != "" {
			var layout pb.EmbeddingLayout
			switch expectedLayout {
			case "final":
				layout = pb.EmbeddingLayout_EMBEDDING_LAYOUT_FINAL
				Expect(res.GetTokens()).To(Equal(int32(1)), "a final embedding must contain one vector")
			case "per_token":
				layout = pb.EmbeddingLayout_EMBEDDING_LAYOUT_PER_TOKEN
				Expect(res.GetTokens()).To(BeNumerically(">", 1), "the test prompt should produce multiple token vectors")
			default:
				Fail(fmt.Sprintf("unsupported BACKEND_TEST_EMBEDDING_LAYOUT %q", expectedLayout))
			}

			Expect(res.GetLayout()).To(Equal(layout))
			Expect(res.GetDim()).To(BeNumerically(">", 0))
			Expect(res.GetEmbeddings()).To(HaveLen(int(res.GetTokens() * res.GetDim())))
		}

		GinkgoWriter.Printf("Embedding: layout=%s vectors=%d dim=%d\n",
			res.GetLayout(), res.GetTokens(), res.GetDim())
	})

	// TokenClassify is the PII-NER RPC (privacy-filter backend). The crown-jewel
	// invariant is byte-offset correctness: Start/End are half-open BYTE offsets
	// into the original UTF-8 text, and the backend's emitted text for a span must
	// equal text[Start:End]. We run at Threshold 0 (raw, unfiltered) and assert
	// every returned span is in range, rune-aligned, and self-consistent. The
	// prompt carries multibyte runes BEFORE the PII so a rune/byte confusion in
	// the engine would surface as a shifted slice here. Override the text with
	// BACKEND_TEST_TOKEN_CLASSIFY_TEXT for a model that detects a different class.
	It("classifies PII spans with byte-correct offsets via TokenClassify", func() {
		if !caps[capTokenClassify] {
			Skip("token_classify capability not enabled")
		}
		text := os.Getenv("BACKEND_TEST_TOKEN_CLASSIFY_TEXT")
		if text == "" {
			text = "Müller paid at café in Zürich; reach john.doe@example.com tomorrow."
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		res, err := client.TokenClassify(ctx, &pb.TokenClassifyRequest{Text: text, Threshold: 0})
		Expect(err).NotTo(HaveOccurred(), "TokenClassify RPC failed")
		ents := res.GetEntities()
		Expect(ents).NotTo(BeEmpty(), "TokenClassify returned no entities for an obvious-PII sentence")
		for _, e := range ents {
			start, end := int(e.GetStart()), int(e.GetEnd())
			Expect(start).To(BeNumerically(">=", 0))
			Expect(end).To(BeNumerically(">", start))
			Expect(end).To(BeNumerically("<=", len(text)))
			Expect(utf8.RuneStart(text[start])).To(BeTrue(), "start %d is mid-rune in %q", start, text)
			if end < len(text) {
				Expect(utf8.RuneStart(text[end])).To(BeTrue(), "end %d is mid-rune in %q", end, text)
			}
			slice := text[start:end]
			Expect(utf8.ValidString(slice)).To(BeTrue(), "span %q is not valid UTF-8", slice)
			Expect(e.GetText()).To(Equal(slice), "entity text must equal text[start:end]")
			GinkgoWriter.Printf("TokenClassify: %q [%d:%d] %s score=%.3f\n",
				slice, start, end, e.GetEntityGroup(), e.GetScore())
		}
	})

	It("generates an image via GenerateImage", func() {
		if !caps[capImage] {
			Skip("image capability not enabled")
		}

		imgPrompt := os.Getenv("BACKEND_TEST_IMAGE_PROMPT")
		if imgPrompt == "" {
			imgPrompt = defaultImagePrompt
		}
		steps := envInt32("BACKEND_TEST_IMAGE_STEPS", defaultImageSteps)

		dst := filepath.Join(workDir, "generated.png")

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		res, err := client.GenerateImage(ctx, &pb.GenerateImageRequest{
			PositivePrompt: imgPrompt,
			NegativePrompt: "",
			Width:          512,
			Height:         512,
			Step:           steps,
			Seed:           42,
			Dst:            dst,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetSuccess()).To(BeTrue(), "GenerateImage failed: %s", res.GetMessage())

		info, err := os.Stat(dst)
		Expect(err).NotTo(HaveOccurred(), "GenerateImage did not write a file at %s", dst)
		Expect(info.Size()).To(BeNumerically(">", int64(0)),
			"GenerateImage wrote an empty file at %s", dst)
		GinkgoWriter.Printf("GenerateImage: wrote %s (%d bytes)\n", dst, info.Size())
	})

	It("extracts tool calls into ChatDelta", func() {
		if !caps[capTools] {
			Skip("tools capability not enabled")
		}

		toolPrompt := os.Getenv("BACKEND_TEST_TOOL_PROMPT")
		if toolPrompt == "" {
			toolPrompt = defaultToolPrompt
		}
		toolName := os.Getenv("BACKEND_TEST_TOOL_NAME")
		if toolName == "" {
			toolName = defaultToolName
		}

		toolsJSON := fmt.Sprintf(`[{
			"type": "function",
			"function": {
				"name": %q,
				"description": "Get the current weather for a location",
				"parameters": {
					"type": "object",
					"properties": {
						"location": {
							"type": "string",
							"description": "The city and state, e.g. San Francisco, CA"
						}
					},
					"required": ["location"]
				}
			}
		}]`, toolName)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res, err := client.Predict(ctx, &pb.PredictOptions{
			Messages: []*pb.Message{
				{Role: "system", Content: "You are a helpful assistant. Use the provided tool when the user asks about weather."},
				{Role: "user", Content: toolPrompt},
			},
			Tools:                toolsJSON,
			ToolChoice:           "auto",
			UseTokenizerTemplate: true,
			Tokens:               200,
			Temperature:          0.1,
		})
		Expect(err).NotTo(HaveOccurred())

		// Collect tool calls from every delta — some backends emit a single
		// final delta, others stream incremental pieces in one Reply.
		var toolCalls []*pb.ToolCallDelta
		for _, delta := range res.GetChatDeltas() {
			toolCalls = append(toolCalls, delta.GetToolCalls()...)
		}

		GinkgoWriter.Printf("Tool call: raw=%q deltas=%d tool_calls=%d\n",
			string(res.GetMessage()), len(res.GetChatDeltas()), len(toolCalls))

		Expect(toolCalls).NotTo(BeEmpty(),
			"Predict did not return any ToolCallDelta. raw=%q", string(res.GetMessage()))

		matched := false
		for _, tc := range toolCalls {
			GinkgoWriter.Printf("  - idx=%d id=%q name=%q args=%q\n",
				tc.GetIndex(), tc.GetId(), tc.GetName(), tc.GetArguments())
			if tc.GetName() == toolName {
				matched = true
			}
		}
		Expect(matched).To(BeTrue(),
			"Expected a tool call named %q in ChatDelta.tool_calls", toolName)
	})

	It("constrains Predict to a tool-call grammar built from a JSON schema", func() {
		if !caps[capGrammar] {
			Skip("grammar capability not enabled")
		}
		gbnf, llg := toolCallGrammars(weatherFunctions())
		run := predictWithGrammar(client, "What is the weather in Paris, in celsius?", gbnf, llg, 128)
		GinkgoWriter.Printf("Grammar: %q (tokens=%d, %.2f ms/token)\n", run.Output, run.Tokens, run.MsPerToken)
		name, args := parseToolCall(run.Output)
		Expect(name).To(Equal("get_weather"))
		Expect(args).To(HaveKeyWithValue("city", BeAssignableToTypeOf("")))
		Expect(args).To(HaveKeyWithValue("unit", BeElementOf("celsius", "fahrenheit")))
	})

	It("samples with the grammar engine that grammar_engine selects", func() {
		if !caps[capGrammar] {
			Skip("grammar capability not enabled")
		}
		engine := os.Getenv("BACKEND_TEST_GRAMMAR_ENGINE")
		if engine == "" {
			Skip("BACKEND_TEST_GRAMMAR_ENGINE not set")
		}
		// Two forms that cannot be confused: the output shows which one the
		// backend sampled with.
		run := predictWithGrammar(client, "Say a word.",
			`root ::= "\"gbnf\""`, "%llguidance {}\nstart: \"\\\"llg\\\"\"\n", 8)
		GinkgoWriter.Printf("Engine: %q\n", run.Output)
		switch engine {
		case "gbnf":
			Expect(run.Output).To(Equal(`"gbnf"`))
		case "llguidance":
			Expect(run.Output).To(Equal(`"llg"`))
		default:
			Fail("BACKEND_TEST_GRAMMAR_ENGINE must be gbnf or llguidance, not " + engine)
		}
	})

	It("constrains Predict to the grammar of a large tool set", func() {
		if !caps[capGrammarStress] {
			Skip("grammar_stress capability not enabled")
		}
		n := 48
		if v := os.Getenv("BACKEND_TEST_GRAMMAR_STRESS_TOOLS"); v != "" {
			_, err := fmt.Sscanf(v, "%d", &n)
			Expect(err).NotTo(HaveOccurred())
		}
		funcs := stressFunctions(n)
		gbnf, llg := toolCallGrammars(funcs)
		run := predictWithGrammar(client,
			"Call tool_07 for item A-1 titled Report, count 3, ratio 0.5, enabled, high priority, owned by Ann (ann@example.com, core team).",
			gbnf, llg, 384)
		GinkgoWriter.Printf("Grammar stress: tools=%d gbnf_bytes=%d tokens=%d wall=%s %.2f ms/token\n%s\n",
			n, len(gbnf), run.Tokens, run.Wall, run.MsPerToken, run.Output)
		AddReportEntry("grammar_stress", fmt.Sprintf("tools=%d tokens=%d wall=%s ms_per_token=%.2f", n, run.Tokens, run.Wall, run.MsPerToken))
		name, _ := parseToolCall(run.Output)
		Expect(name).To(HavePrefix("tool_"))
	})

	It("transcribes audio via AudioTranscription", func() {
		if !caps[capTranscription] {
			Skip("transcription capability not enabled")
		}
		Expect(audioFile).NotTo(BeEmpty(),
			"BACKEND_TEST_AUDIO_FILE or BACKEND_TEST_AUDIO_URL must be set when transcription cap is enabled")

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res, err := client.AudioTranscription(ctx, &pb.TranscriptRequest{
			Dst:         audioFile,
			Threads:     uint32(envInt32("BACKEND_TEST_THREADS", 4)),
			Temperature: 0.0,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(strings.TrimSpace(res.GetText())).NotTo(BeEmpty(),
			"AudioTranscription returned empty text")
		GinkgoWriter.Printf("AudioTranscription: text=%q language=%q duration=%v\n",
			res.GetText(), res.GetLanguage(), res.GetDuration())
		if want := os.Getenv("BACKEND_TEST_TRANSCRIPT_CONTAINS"); want != "" {
			Expect(containsAnyFold(res.GetText(), strings.Split(want, ",")...)).To(BeTrue(),
				"transcript %q contains none of %q", res.GetText(), want)
		}
	})

	It("streams audio transcription via AudioTranscriptionStream", func() {
		if !caps[capTranscription] {
			Skip("transcription capability not enabled")
		}
		Expect(audioFile).NotTo(BeEmpty(),
			"BACKEND_TEST_AUDIO_FILE or BACKEND_TEST_AUDIO_URL must be set when transcription cap is enabled")

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		stream, err := client.AudioTranscriptionStream(ctx, &pb.TranscriptRequest{
			Dst:         audioFile,
			Threads:     uint32(envInt32("BACKEND_TEST_THREADS", 4)),
			Temperature: 0.0,
			Stream:      true,
		})
		Expect(err).NotTo(HaveOccurred())

		var deltas []string
		var assembled strings.Builder
		var finalText string
		for {
			chunk, err := stream.Recv()
			if err == io.EOF {
				break
			}
			Expect(err).NotTo(HaveOccurred())
			if d := chunk.GetDelta(); d != "" {
				deltas = append(deltas, d)
				assembled.WriteString(d)
			}
			if final := chunk.GetFinalResult(); final != nil && final.GetText() != "" {
				finalText = final.GetText()
			}
		}
		// At least one of: a delta arrived, or the final event carried text.
		Expect(deltas).NotTo(BeEmpty(),
			"AudioTranscriptionStream did not emit any deltas (assembled=%q final=%q)",
			assembled.String(), finalText)

		// If both arrived, the final event should match the assembled deltas.
		if finalText != "" && assembled.Len() > 0 {
			Expect(finalText).To(Equal(assembled.String()),
				"final transcript should match concatenated deltas")
		}
		GinkgoWriter.Printf("AudioTranscriptionStream: deltas=%d assembled=%q final=%q\n",
			len(deltas), assembled.String(), finalText)
	})

	// ─── face recognition specs ─────────────────────────────────────────

	It("detects faces via Detect", func() {
		if !caps[capFaceDetect] {
			Skip("face_detect capability not enabled")
		}
		Expect(faceFile1).NotTo(BeEmpty(), "BACKEND_TEST_FACE_IMAGE_1_FILE or _URL must be set")

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := client.Detect(ctx, &pb.DetectOptions{Src: base64File(faceFile1)})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetDetections()).NotTo(BeEmpty(), "Detect returned no faces")
		for _, d := range res.GetDetections() {
			Expect(d.GetClassName()).To(Equal("face"))
			Expect(d.GetWidth()).To(BeNumerically(">", 0))
			Expect(d.GetHeight()).To(BeNumerically(">", 0))
		}
		GinkgoWriter.Printf("face_detect: %d faces\n", len(res.GetDetections()))
	})

	It("produces face embeddings via Embedding", func() {
		if !caps[capFaceEmbed] {
			Skip("face_embed capability not enabled")
		}
		Expect(faceFile1).NotTo(BeEmpty(), "BACKEND_TEST_FACE_IMAGE_1_FILE or _URL must be set")

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := client.Embedding(ctx, &pb.PredictOptions{Images: []string{base64File(faceFile1)}})
		Expect(err).NotTo(HaveOccurred())
		vec := res.GetEmbeddings()
		Expect(vec).NotTo(BeEmpty(), "Embedding returned empty vector")
		// Face embeddings are L2-normalized — expect unit norm.
		var sumSq float64
		for _, v := range vec {
			sumSq += float64(v) * float64(v)
		}
		Expect(sumSq).To(BeNumerically("~", 1.0, 0.05),
			"face embedding should be L2-normed (sum(x^2)=%.3f, dim=%d)", sumSq, len(vec))
		GinkgoWriter.Printf("face_embed: dim=%d\n", len(vec))
	})

	It("verifies faces via FaceVerify", func() {
		if !caps[capFaceVerify] {
			Skip("face_verify capability not enabled")
		}
		Expect(faceFile1).NotTo(BeEmpty(), "BACKEND_TEST_FACE_IMAGE_1_FILE or _URL must be set")

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		// Same image twice — expected verified=true with very small distance.
		b1 := base64File(faceFile1)
		same, err := client.FaceVerify(ctx, &pb.FaceVerifyRequest{Img1: b1, Img2: b1, Threshold: verifyCeiling})
		Expect(err).NotTo(HaveOccurred())
		Expect(same.GetVerified()).To(BeTrue(), "same image should verify: dist=%.3f", same.GetDistance())
		Expect(same.GetDistance()).To(BeNumerically("<", 0.1))
		GinkgoWriter.Printf("face_verify(same): dist=%.3f confidence=%.1f\n", same.GetDistance(), same.GetConfidence())

		// Different images — assert relative ordering when the detector
		// actually finds a face in both images. Some fixtures (masked
		// faces, profile shots, etc.) are legitimately borderline for
		// SCRFD's default threshold, so we don't fail the suite when the
		// second image gets a NotFound — we just log and skip the
		// cross-person check. The same-image assertion above is the
		// definitive proof the RPC works end-to-end.
		if faceFile3 != "" {
			b3 := base64File(faceFile3)
			diff, err := client.FaceVerify(ctx, &pb.FaceVerifyRequest{Img1: b1, Img2: b3, Threshold: verifyCeiling})
			if err != nil {
				GinkgoWriter.Printf("face_verify(diff): skipped — %v\n", err)
			} else {
				Expect(diff.GetDistance()).To(BeNumerically(">", same.GetDistance()),
					"cross-person distance %.3f should exceed same-image distance %.3f", diff.GetDistance(), same.GetDistance())
				GinkgoWriter.Printf("face_verify(diff): dist=%.3f verified=%v\n", diff.GetDistance(), diff.GetVerified())
			}
		}

		// If two photos of the same person were provided, the ordering
		// should also hold: d(a1,a2) < ceiling. Best-effort as above —
		// skip if the detector doesn't find a face in the second image.
		if faceFile2 != "" {
			b2 := base64File(faceFile2)
			sp, err := client.FaceVerify(ctx, &pb.FaceVerifyRequest{Img1: b1, Img2: b2, Threshold: verifyCeiling})
			if err != nil {
				GinkgoWriter.Printf("face_verify(same-person): skipped — %v\n", err)
			} else {
				Expect(sp.GetDistance()).To(BeNumerically("<", verifyCeiling),
					"same-person (different photos) distance %.3f exceeds ceiling %.3f", sp.GetDistance(), verifyCeiling)
				GinkgoWriter.Printf("face_verify(same-person): dist=%.3f verified=%v\n", sp.GetDistance(), sp.GetVerified())
			}
		}

		// Liveness: exercise BOTH real and spoof paths when the cap is
		// enabled. Gated on capFaceAntispoof so model configs without
		// MiniFASNet weights (which would correctly surface
		// FAILED_PRECONDITION) can still run the rest of the verify
		// spec.
		if caps[capFaceAntispoof] {
			// (a) Real-face path: same image twice → both is_real=true,
			// verified stays true, scores populated.
			asReal, err := client.FaceVerify(ctx, &pb.FaceVerifyRequest{
				Img1: b1, Img2: b1, Threshold: verifyCeiling, AntiSpoofing: true,
			})
			Expect(err).NotTo(HaveOccurred(), "FaceVerify(anti_spoofing=true, real) failed")
			Expect(asReal.GetImg1IsReal()).To(BeTrue(), "real face should be is_real=true (score=%.3f)", asReal.GetImg1AntispoofScore())
			Expect(asReal.GetImg2IsReal()).To(BeTrue(), "real face should be is_real=true (score=%.3f)", asReal.GetImg2AntispoofScore())
			Expect(asReal.GetImg1AntispoofScore()).To(BeNumerically(">", 0), "img1_antispoof_score must be populated")
			Expect(asReal.GetImg2AntispoofScore()).To(BeNumerically(">", 0), "img2_antispoof_score must be populated")
			Expect(asReal.GetVerified()).To(BeTrue(), "same image + real face should still verify with liveness on")
			GinkgoWriter.Printf("face_antispoof(verify,real): img1_score=%.3f img2_score=%.3f\n",
				asReal.GetImg1AntispoofScore(), asReal.GetImg2AntispoofScore())

			// (b) Spoof path: img2 is a known-spoof fixture → img2
			// classified as fake, liveness veto forces verified=false
			// even though img1 vs img2 similarity isn't tested (could
			// match or not). Skipped if no spoof fixture was provided,
			// since a synthetic spoof is not a reliable assertion.
			if faceSpoofFile != "" {
				bSpoof := base64File(faceSpoofFile)
				asFake, err := client.FaceVerify(ctx, &pb.FaceVerifyRequest{
					Img1: b1, Img2: bSpoof, Threshold: verifyCeiling, AntiSpoofing: true,
				})
				Expect(err).NotTo(HaveOccurred(), "FaceVerify(anti_spoofing=true, spoof img2) failed")
				Expect(asFake.GetImg1IsReal()).To(BeTrue(), "img1 (real) should still be is_real=true")
				Expect(asFake.GetImg2IsReal()).To(BeFalse(), "spoof fixture must classify as is_real=false (score=%.3f)", asFake.GetImg2AntispoofScore())
				Expect(asFake.GetVerified()).To(BeFalse(), "failed liveness on img2 must force verified=false regardless of similarity")
				GinkgoWriter.Printf("face_antispoof(verify,spoof): img1_score=%.3f img2_score=%.3f verified=%v\n",
					asFake.GetImg1AntispoofScore(), asFake.GetImg2AntispoofScore(), asFake.GetVerified())
			}
		}
	})

	It("analyzes faces via FaceAnalyze", func() {
		if !caps[capFaceAnalyze] {
			Skip("face_analyze capability not enabled")
		}
		Expect(faceFile1).NotTo(BeEmpty(), "BACKEND_TEST_FACE_IMAGE_1_FILE or _URL must be set")

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := client.FaceAnalyze(ctx, &pb.FaceAnalyzeRequest{Img: base64File(faceFile1)})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetFaces()).NotTo(BeEmpty(), "FaceAnalyze returned no faces")
		for _, f := range res.GetFaces() {
			Expect(f.GetFaceConfidence()).To(BeNumerically(">", 0))
			Expect(f.GetAge()).To(BeNumerically(">", 0), "age should be populated by analyze-capable engines")
			Expect(f.GetDominantGender()).To(BeElementOf("Man", "Woman"))
		}
		GinkgoWriter.Printf("face_analyze: %d faces\n", len(res.GetFaces()))

		// Liveness: exercise BOTH real and spoof paths. Gated on
		// capFaceAntispoof.
		if caps[capFaceAntispoof] {
			// (a) Real: every face on the real-face fixture must
			// classify as is_real=true with a non-zero score.
			asReal, err := client.FaceAnalyze(ctx, &pb.FaceAnalyzeRequest{
				Img: base64File(faceFile1), AntiSpoofing: true,
			})
			Expect(err).NotTo(HaveOccurred(), "FaceAnalyze(anti_spoofing=true, real) failed")
			Expect(asReal.GetFaces()).NotTo(BeEmpty())
			for _, f := range asReal.GetFaces() {
				Expect(f.GetIsReal()).To(BeTrue(), "real-face fixture must classify as is_real=true (score=%.3f)", f.GetAntispoofScore())
				Expect(f.GetAntispoofScore()).To(BeNumerically(">", 0), "antispoof_score must be populated")
			}
			GinkgoWriter.Printf("face_antispoof(analyze,real): %d faces\n", len(asReal.GetFaces()))

			// (b) Spoof: at least one detected face on the spoof
			// fixture must classify as is_real=false. Skipped if no
			// spoof fixture was provided.
			if faceSpoofFile != "" {
				asFake, err := client.FaceAnalyze(ctx, &pb.FaceAnalyzeRequest{
					Img: base64File(faceSpoofFile), AntiSpoofing: true,
				})
				Expect(err).NotTo(HaveOccurred(), "FaceAnalyze(anti_spoofing=true, spoof) failed")
				Expect(asFake.GetFaces()).NotTo(BeEmpty(), "detector must find a face in the spoof fixture")
				sawFake := false
				for _, f := range asFake.GetFaces() {
					if !f.GetIsReal() {
						sawFake = true
					}
					GinkgoWriter.Printf("face_antispoof(analyze,spoof): is_real=%v score=%.3f\n", f.GetIsReal(), f.GetAntispoofScore())
				}
				Expect(sawFake).To(BeTrue(), "known spoof fixture must produce at least one is_real=false face")
			}
		}
	})

	// ─── voice (speaker) recognition specs ──────────────────────────────

	It("produces speaker embeddings via VoiceEmbed", func() {
		if !caps[capVoiceEmbed] {
			Skip("voice_embed capability not enabled")
		}
		Expect(voiceFile1).NotTo(BeEmpty(), "BACKEND_TEST_VOICE_AUDIO_1_FILE or _URL must be set")

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := client.VoiceEmbed(ctx, &pb.VoiceEmbedRequest{Audio: voiceFile1})
		Expect(err).NotTo(HaveOccurred())
		vec := res.GetEmbedding()
		Expect(vec).NotTo(BeEmpty(), "VoiceEmbed returned empty vector")
		GinkgoWriter.Printf("voice_embed: dim=%d\n", len(vec))
	})

	It("verifies speakers via VoiceVerify", func() {
		if !caps[capVoiceVerify] {
			Skip("voice_verify capability not enabled")
		}
		Expect(voiceFile1).NotTo(BeEmpty(), "BACKEND_TEST_VOICE_AUDIO_1_FILE or _URL must be set")

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		// Same clip twice — expected verified=true with very small distance.
		same, err := client.VoiceVerify(ctx, &pb.VoiceVerifyRequest{
			Audio1: voiceFile1, Audio2: voiceFile1, Threshold: voiceVerifyCeiling,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(same.GetVerified()).To(BeTrue(), "same clip should verify: dist=%.3f", same.GetDistance())
		Expect(same.GetDistance()).To(BeNumerically("<", 0.05),
			"identical-clip distance should be near zero, got %.3f", same.GetDistance())
		GinkgoWriter.Printf("voice_verify(same): dist=%.3f confidence=%.1f\n", same.GetDistance(), same.GetConfidence())

		// Cross-pair distance — assert relative ordering: d(file1,file3) > d(same).
		// We don't require the fixtures to contain true same-speaker pairs —
		// good same-speaker audio is hard to source un-gated. The RPC
		// correctness is pinned by the same-clip check above; the pair
		// distances here are about asserting the embedding actually encodes
		// speaker info (ordering changes with speaker identity).
		var d12, d13 float32
		if voiceFile3 != "" {
			res, err := client.VoiceVerify(ctx, &pb.VoiceVerifyRequest{
				Audio1: voiceFile1, Audio2: voiceFile3, Threshold: voiceVerifyCeiling,
			})
			if err != nil {
				GinkgoWriter.Printf("voice_verify(1vs3): skipped — %v\n", err)
			} else {
				d13 = res.GetDistance()
				Expect(d13).To(BeNumerically(">", same.GetDistance()),
					"cross-clip distance %.3f should exceed same-clip distance %.3f", d13, same.GetDistance())
				GinkgoWriter.Printf("voice_verify(1vs3): dist=%.3f verified=%v\n", d13, res.GetVerified())
			}
		}

		if voiceFile2 != "" {
			res, err := client.VoiceVerify(ctx, &pb.VoiceVerifyRequest{
				Audio1: voiceFile1, Audio2: voiceFile2, Threshold: voiceVerifyCeiling,
			})
			if err != nil {
				GinkgoWriter.Printf("voice_verify(1vs2): skipped — %v\n", err)
			} else {
				d12 = res.GetDistance()
				Expect(d12).To(BeNumerically(">", same.GetDistance()),
					"cross-clip distance %.3f should exceed same-clip distance %.3f", d12, same.GetDistance())
				GinkgoWriter.Printf("voice_verify(1vs2): dist=%.3f verified=%v\n", d12, res.GetVerified())
			}
		}

		// If both pair distances were computed, record their ordering.
		// We log rather than assert: ordering depends on the specific
		// fixtures used, and CI defaults point at three different speakers.
		if d12 > 0 && d13 > 0 {
			GinkgoWriter.Printf("voice_verify ordering: d(1,2)=%.3f d(1,3)=%.3f\n", d12, d13)
		}
	})

	It("analyzes voice via VoiceAnalyze", func() {
		if !caps[capVoiceAnalyze] {
			Skip("voice_analyze capability not enabled")
		}
		Expect(voiceFile1).NotTo(BeEmpty(), "BACKEND_TEST_VOICE_AUDIO_1_FILE or _URL must be set")

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := client.VoiceAnalyze(ctx, &pb.VoiceAnalyzeRequest{Audio: voiceFile1})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetSegments()).NotTo(BeEmpty(), "VoiceAnalyze returned no segments")
		for _, s := range res.GetSegments() {
			Expect(s.GetAge()).To(BeNumerically(">", 0), "age should be populated by analyze-capable engines")
			// Audeering's age-gender head outputs female / male / child;
			// LocalAI capitalises those to Female / Male / Child. Custom
			// checkpoints wired via the age_gender_model option may use
			// different labels, so accept anything non-empty.
			Expect(s.GetDominantGender()).NotTo(BeEmpty())
		}
		GinkgoWriter.Printf("voice_analyze: %d segments\n", len(res.GetSegments()))
	})

	It("synthesizes speech via TTS", func() {
		if !caps[capTTS] {
			Skip("tts capability not enabled")
		}
		text := os.Getenv("BACKEND_TEST_TTS_TEXT")
		if text == "" {
			text = defaultTTSText
		}
		dst := filepath.Join(workDir, "tts.wav")

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := client.TTS(ctx, &pb.TTSRequest{Text: text, Dst: dst})
		Expect(err).NotTo(HaveOccurred())

		info, err := os.Stat(dst)
		Expect(err).NotTo(HaveOccurred(), "TTS did not write a file at %s", dst)
		Expect(info.Size()).To(BeNumerically(">", int64(1024)),
			"TTS output too small: %d bytes", info.Size())
		GinkgoWriter.Printf("TTS: wrote %s (%d bytes)\n", dst, info.Size())
		assertTTSAudio(dst)
	})

	It("streams PCM via TTSStream", func() {
		if !caps[capTTS] {
			Skip("tts capability not enabled")
		}
		text := os.Getenv("BACKEND_TEST_TTS_TEXT")
		if text == "" {
			text = defaultTTSText
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		stream, err := client.TTSStream(ctx, &pb.TTSRequest{Text: text})
		Expect(err).NotTo(HaveOccurred())

		var chunks, totalBytes int
		for {
			reply, err := stream.Recv()
			if err == io.EOF {
				break
			}
			Expect(err).NotTo(HaveOccurred())
			if audio := reply.GetAudio(); len(audio) > 0 {
				chunks++
				totalBytes += len(audio)
			}
		}
		// Header + at least one PCM chunk proves real streaming (not emit-once).
		Expect(chunks).To(BeNumerically(">=", 2),
			"expected >=2 chunks (header + PCM), got %d (bytes=%d)", chunks, totalBytes)
		Expect(totalBytes).To(BeNumerically(">", 1024),
			"streamed audio too short: %d bytes", totalBytes)
		GinkgoWriter.Printf("TTSStream: %d chunks, %d bytes\n", chunks, totalBytes)
	})

	It("runs a speech-to-speech session via AudioToAudioStream", func() {
		if !caps[capS2S] {
			Skip("s2s capability not enabled")
		}
		Expect(audioFile).NotTo(BeEmpty(),
			"BACKEND_TEST_AUDIO_FILE or BACKEND_TEST_AUDIO_URL must be set when s2s cap is enabled")
		raw, err := os.ReadFile(audioFile)
		Expect(err).NotTo(HaveOccurred())
		pcm, rate := laudio.ParseWAV(raw)
		Expect(rate).To(BeNumerically(">", 0), "%s is not a WAV file", audioFile)
		samples := sound.ResampleInt16(sound.BytesToInt16sLE(pcm), rate, 16000)
		input := sound.Int16toBytesLE(samples)

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		stream, err := client.AudioToAudioStream(ctx)
		Expect(err).NotTo(HaveOccurred())

		tools, err := json.Marshal([]map[string]any{{
			"type": "function",
			"function": map[string]any{
				"name":        "get_time",
				"description": "Returns the current time.",
				"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
			},
		}})
		Expect(err).NotTo(HaveOccurred())
		send := func(req *pb.AudioToAudioRequest) {
			GinkgoHelper()
			Expect(stream.Send(req)).To(Succeed())
		}
		control := func(event string, payload any) {
			GinkgoHelper()
			b, err := json.Marshal(payload)
			Expect(err).NotTo(HaveOccurred())
			send(&pb.AudioToAudioRequest{Payload: &pb.AudioToAudioRequest_Control{
				Control: &pb.AudioToAudioControl{Event: event, Payload: b}}})
		}

		// A single reader goroutine, so Recv is never called concurrently.
		type s2sEvent struct {
			event string
			pcm   []byte
			meta  map[string]any
			err   error
		}
		events := make(chan s2sEvent, 1024)
		go func() {
			defer GinkgoRecover()
			defer close(events)
			for {
				r, err := stream.Recv()
				if err != nil {
					if err != io.EOF {
						events <- s2sEvent{err: err}
					}
					return
				}
				e := s2sEvent{event: r.GetEvent(), pcm: r.GetPcm()}
				if len(r.GetMeta()) > 0 {
					_ = json.Unmarshal(r.GetMeta(), &e.meta)
				}
				events <- e
			}
		}()
		// collect reads until response.done and returns the events of that response.
		collect := func() []s2sEvent {
			GinkgoHelper()
			var got []s2sEvent
			timeout := time.After(10 * time.Minute)
			for {
				select {
				case e, ok := <-events:
					Expect(ok).To(BeTrue(), "stream closed before response.done")
					Expect(e.err).NotTo(HaveOccurred())
					Expect(e.event).NotTo(Equal("error"), "backend error: %v", e.meta)
					got = append(got, e)
					if e.event == "response.done" {
						return got
					}
				case <-timeout:
					Fail("timed out waiting for response.done")
				}
			}
		}

		send(&pb.AudioToAudioRequest{Payload: &pb.AudioToAudioRequest_Config{Config: &pb.AudioToAudioConfig{
			InputSampleRate:  16000,
			OutputSampleRate: 24000,
			Tools:            string(tools),
		}}})
		created := <-events
		Expect(created.err).NotTo(HaveOccurred())
		Expect(created.event).To(Equal("session.created"))
		Expect(created.meta["input_sample_rate"]).To(BeNumerically("==", 16000))
		Expect(created.meta["output_sample_rate"]).To(BeNumerically("==", 24000))

		// Turn 1: spoken input in 20 ms frames, commit, then ask for a bounded reply.
		frame := 16000 * 20 / 1000 * 2
		for off := 0; off < len(input); off += frame {
			end := min(off+frame, len(input))
			send(&pb.AudioToAudioRequest{Payload: &pb.AudioToAudioRequest_Frame{
				Frame: &pb.AudioToAudioFrame{Pcm: input[off:end]}}})
		}
		control("input_audio_buffer.commit", map[string]any{})
		control("response.create", map[string]any{"max_output_tokens": 200})
		turn1 := collect()
		var gotCommit bool
		var audio []byte
		for _, e := range turn1 {
			switch e.event {
			case "input_audio_buffer.committed":
				gotCommit = true
			case "response.audio.delta":
				audio = append(audio, e.pcm...)
			}
		}
		Expect(gotCommit).To(BeTrue(), "no input_audio_buffer.committed")
		Expect(turn1[len(turn1)-1].meta["status"]).To(Equal("completed"))
		Expect(audio).NotTo(BeEmpty(), "no response.audio.delta in turn 1")
		Expect(sound.CalculateRMS16(sound.BytesToInt16sLE(audio))).To(BeNumerically(">", 100),
			"turn 1 audio is silent")

		// Turn 2: a text item that needs the tool.
		control("conversation.item.create", map[string]any{"item": map[string]any{
			"type": "message", "role": "user",
			"content": []map[string]any{{"type": "input_text", "text": "Call the get_time tool."}},
		}})
		control("response.create", map[string]any{"max_output_tokens": 200})
		turn2 := collect()
		var callID string
		var calls int
		for _, e := range turn2 {
			if e.event == "response.function_call_arguments.done" {
				calls++
				Expect(e.meta["name"]).To(Equal("get_time"))
				callID, _ = e.meta["call_id"].(string)
			}
		}
		Expect(calls).To(Equal(1), "expected one get_time call")
		Expect(callID).NotTo(BeEmpty())

		// Turn 3: the tool result, then a spoken answer.
		control("conversation.item.create", map[string]any{"item": map[string]any{
			"type": "function_call_output", "call_id": callID, "output": `{"time":"12:00"}`,
		}})
		control("response.create", map[string]any{"max_output_tokens": 200})
		turn3 := collect()
		var out3 []byte
		for _, e := range turn3 {
			if e.event == "response.audio.delta" {
				out3 = append(out3, e.pcm...)
			}
		}
		Expect(turn3[len(turn3)-1].meta["status"]).To(Equal("completed"))
		Expect(out3).NotTo(BeEmpty(), "no audio after the tool result")
		GinkgoWriter.Printf("s2s: turn1 audio=%d bytes, tool call %s, turn3 audio=%d bytes\n",
			len(audio), callID, len(out3))
		Expect(stream.CloseSend()).To(Succeed())
	})

	It("transforms audio via AudioTransform (batch)", func() {
		if !caps[capAudioTransform] {
			Skip("audio_transform capability not enabled")
		}
		// Need an audio fixture — reuse the transcription audio knob.
		Expect(audioFile).NotTo(BeEmpty(),
			"BACKEND_TEST_AUDIO_FILE or BACKEND_TEST_AUDIO_URL must be set when audio_transform cap is enabled")

		dst := filepath.Join(workDir, "transformed.wav")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := client.AudioTransform(ctx, &pb.AudioTransformRequest{
			AudioPath: audioFile,
			Dst:       dst,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res).NotTo(BeNil())
		Expect(res.SampleRate).To(BeNumerically(">", int32(0)),
			"AudioTransform did not report a sample rate")
		Expect(res.Samples).To(BeNumerically(">", int32(0)),
			"AudioTransform did not report any output samples")
		Expect(res.ReferenceProvided).To(BeFalse())

		info, err := os.Stat(dst)
		Expect(err).NotTo(HaveOccurred(), "AudioTransform did not write a file at %s", dst)
		Expect(info.Size()).To(BeNumerically(">", int64(1024)),
			"AudioTransform output too small: %d bytes", info.Size())
		GinkgoWriter.Printf("AudioTransform: wrote %s (%d bytes, sr=%d, samples=%d)\n",
			dst, info.Size(), res.SampleRate, res.Samples)
	})

	It("streams audio via AudioTransformStream (bidi)", func() {
		if !caps[capAudioTransform] {
			Skip("audio_transform capability not enabled")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		stream, err := client.AudioTransformStream(ctx)
		Expect(err).NotTo(HaveOccurred())

		// First message: Config. Pick the most permissive defaults so the
		// test works against any audio-transform backend (LocalVQE wants
		// 16 kHz / 256-sample / s16; other backends may default differently).
		err = stream.Send(&pb.AudioTransformFrameRequest{
			Payload: &pb.AudioTransformFrameRequest_Config{
				Config: &pb.AudioTransformStreamConfig{
					SampleFormat: pb.AudioTransformStreamConfig_S16_LE,
				},
			},
		})
		Expect(err).NotTo(HaveOccurred())

		// Send a handful of synthetic silent frames — 256 mono s16 samples
		// each — and assert the backend echoes a frame back per input.
		const (
			frameSamples = 256
			sampleSize   = 2 // s16
			nFrames      = 5
		)
		silentFrame := make([]byte, frameSamples*sampleSize)
		for i := 0; i < nFrames; i++ {
			err = stream.Send(&pb.AudioTransformFrameRequest{
				Payload: &pb.AudioTransformFrameRequest_Frame{
					Frame: &pb.AudioTransformFrame{AudioPcm: silentFrame},
				},
			})
			Expect(err).NotTo(HaveOccurred(),
				"sending frame %d failed", i)
		}
		Expect(stream.CloseSend()).To(Succeed())

		var rxFrames int
		var rxBytes int
		for {
			resp, err := stream.Recv()
			if err == io.EOF {
				break
			}
			Expect(err).NotTo(HaveOccurred())
			if pcm := resp.GetPcm(); len(pcm) > 0 {
				rxFrames++
				rxBytes += len(pcm)
			}
		}
		Expect(rxFrames).To(BeNumerically(">=", nFrames),
			"AudioTransformStream returned %d frames for %d sent", rxFrames, nFrames)
		GinkgoWriter.Printf("AudioTransformStream: rx %d frames, %d bytes\n", rxFrames, rxBytes)
	})

	// Paged serving (llama.cpp paged_kv). The KV pool holds about two of these
	// requests at once, so without admission control the server runs out of
	// cells and fails every request with "Context size has been exceeded".
	It("completes more concurrent requests than the KV pool holds", func() {
		if !caps[capPagedOver] {
			Skip("paged_overcommit capability not enabled")
		}
		ctxSize := int(envInt32("BACKEND_TEST_CTX_SIZE", 512))
		prompts := make([]string, 8)
		for i := range prompts {
			prompts[i] = pagedPrompt(i, ctxSize/4)
		}
		res := pagedConcurrent(client, prompts, 32, 10*time.Minute)
		for i, r := range res {
			Expect(r.err).NotTo(HaveOccurred(), "request %d failed", i)
			Expect(r.chunk).To(HaveLen(32), "request %d did not get all its tokens", i)
		}
	})

	It("keeps greedy output when requests share the pool or are preempted", func() {
		if !caps[capPagedParity] {
			Skip("paged_parity capability not enabled")
		}
		ctxSize := int(envInt32("BACKEND_TEST_CTX_SIZE", 512))
		prompts := make([]string, 6)
		for i := range prompts {
			// about a fifth of the pool each: four fit with the 16-token reserve
			// of the make target, but not with their 96 output tokens, so some preempt
			prompts[i] = pagedPrompt(100+i, ctxSize/5)
		}
		serial := make([]pagedStream, len(prompts))
		for i, p := range prompts {
			serial[i] = pagedPredict(client, p, 96, 5*time.Minute)
			Expect(serial[i].err).NotTo(HaveOccurred())
		}
		together := pagedConcurrent(client, prompts, 96, 10*time.Minute)
		same := 0
		for i := range prompts {
			Expect(together[i].err).NotTo(HaveOccurred(), "concurrent request %d failed", i)
			if together[i].text == serial[i].text {
				same++
			} else {
				GinkgoWriter.Printf("paged parity: request %d differs\n serial:     %q\n concurrent: %q\n", i, serial[i].text, together[i].text)
			}
		}
		// A different batch composition can flip a near tie, so one stream may differ.
		Expect(same).To(BeNumerically(">=", len(prompts)-1), "greedy output changed under paged serving")
	})

	// Preempted requests resume by recompute on every memory type, including
	// the recurrent state of hybrid models, instead of failing with the
	// retryable "KV pool full" error. Greedy text may change at near ties, so
	// this checks completion only. A follow-up that branches right after one
	// prompt reuses its prefix through the context checkpoint the recompute
	// makes again.
	It("resumes preempted requests instead of failing them", func() {
		if !caps[capPagedResume] {
			Skip("paged_resume capability not enabled")
		}
		ctxSize := int(envInt32("BACKEND_TEST_CTX_SIZE", 512))
		prompts := make([]string, 6)
		for i := range prompts {
			prompts[i] = pagedPrompt(700+i, ctxSize/5)
		}
		res := pagedConcurrent(client, prompts, 96, 10*time.Minute)
		for i, r := range res {
			Expect(r.err).NotTo(HaveOccurred(), "request %d failed instead of resuming", i)
			Expect(r.chunk).To(HaveLen(96), "request %d did not get all its tokens", i)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		next, err := client.Predict(ctx, &pb.PredictOptions{
			Prompt: prompts[len(prompts)-1] + " Question: next.", Tokens: 4, Temperature: 0, TopK: 1, Seed: 1, PromptCacheAll: true,
		})
		Expect(err).NotTo(HaveOccurred())
		GinkgoWriter.Printf("paged resume: follow-up prompt processing %.1f ms\n", next.GetTimingPromptProcessing())
	})

	// A request with an image cannot be rebuilt by recompute (its KV holds
	// the encoded image), so under pool pressure it is saved to the RAM stash
	// with its sequence state and restored when there is room again,
	// instead of failing with the retryable "KV pool full" error.
	It("stashes image requests that are preempted instead of failing them", func() {
		if !caps[capPagedStash] {
			Skip("paged_stash capability not enabled")
		}
		Expect(mmprojFile).NotTo(BeEmpty(), "paged_stash needs a vision model and its mmproj")
		marker := mediaMark
		if marker == "" {
			marker = "<__media__>"
		}
		ctxSize := int(envInt32("BACKEND_TEST_CTX_SIZE", 512))
		img := pagedImage()
		res := make([]pagedStream, 6)
		var wg sync.WaitGroup
		for i := range res {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				res[i] = pagedPredictOpts(client, &pb.PredictOptions{
					Prompt: marker + " Describe the picture. " + pagedPrompt(800+i, ctxSize/8),
					Images: []string{img}, Tokens: 96, Temperature: 0, TopK: 1, Seed: 1, IgnoreEOS: true,
				}, 10*time.Minute)
			}(i)
		}
		wg.Wait()
		for i, r := range res {
			Expect(r.err).NotTo(HaveOccurred(), "image request %d failed instead of being stashed", i)
			Expect(r.chunk).To(HaveLen(96), "image request %d did not get all its tokens", i)
		}
	})

	It("keeps decoding while a long prompt is read with a prefill budget", func() {
		if !caps[capPagedBudget] {
			Skip("paged_budget capability not enabled")
		}
		budget := pagedOption(options, "prefill_budget", 0)
		Expect(budget).To(BeNumerically(">", 0), "paged_budget needs prefill_budget in BACKEND_TEST_OPTIONS")
		ctxSize := int(envInt32("BACKEND_TEST_CTX_SIZE", 512))
		long := pagedPrompt(200, ctxSize/3)
		tctx, tcancel := context.WithTimeout(context.Background(), time.Minute)
		tok, err := client.TokenizeString(tctx, &pb.PredictOptions{Prompt: long})
		tcancel()
		Expect(err).NotTo(HaveOccurred())
		nLong := len(tok.GetTokens())

		chat := make([]pagedStream, 2)
		var wg sync.WaitGroup
		for i := range chat {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				chat[i] = pagedPredict(client, pagedPrompt(300+i, 20), 120, 10*time.Minute)
			}(i)
		}
		time.Sleep(2 * time.Second) // let the two streams start decoding
		lr := pagedPredict(client, long, 4, 10*time.Minute)
		wg.Wait()
		Expect(lr.err).NotTo(HaveOccurred())
		Expect(lr.chunk).NotTo(BeEmpty())

		// Without a budget the long prompt takes about nLong/n_batch steps; with it,
		// at least nLong/budget steps, and each step gives every stream one token.
		minSteps := nLong / budget
		for i, c := range chat {
			Expect(c.err).NotTo(HaveOccurred())
			got := chunksBetween(c, lr.sent, lr.chunk[0])
			GinkgoWriter.Printf("paged budget: stream %d got %d tokens while %d prompt tokens were read (budget %d)\n", i, got, nLong, budget)
			Expect(got).To(BeNumerically(">=", minSteps/2),
				"decoding stalled during the long prompt: the prefill budget is not applied")
		}
	})

	// Prefix sharing between live slots: a request whose prompt starts with the
	// prompt of a request that is still generating starts from that slot's
	// cells instead of reading the shared part again.
	It("shares a prompt prefix with a request that is still generating", func() {
		if !caps[capPagedAttach] {
			Skip("paged_attach capability not enabled")
		}
		ctxSize := int(envInt32("BACKEND_TEST_CTX_SIZE", 512))
		predict := func(p string) *pb.Reply {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			res, err := client.Predict(ctx, &pb.PredictOptions{
				Prompt: p, Tokens: 4, Temperature: 0, TopK: 1, Seed: 1, PromptCacheAll: true,
			})
			Expect(err).NotTo(HaveOccurred())
			return res
		}
		system := pagedPrompt(600, ctxSize/4)
		tctx, tcancel := context.WithTimeout(context.Background(), time.Minute)
		tok, err := client.TokenizeString(tctx, &pb.PredictOptions{Prompt: system})
		tcancel()
		Expect(err).NotTo(HaveOccurred())
		nSystem := len(tok.GetTokens())

		started := make(chan struct{})
		done := make(chan pagedStream, 1)
		go func() {
			done <- pagedPredictOpts(client, &pb.PredictOptions{
				Prompt: system + " Question: two.", Tokens: 200, Temperature: 0, TopK: 1, Seed: 1,
				IgnoreEOS: true, PromptCacheAll: true,
			}, 5*time.Minute, func() { close(started) })
		}()
		// A token means that the whole prompt of the first request is in its cells.
		select {
		case <-started:
		case r := <-done:
			Fail(fmt.Sprintf("the first request ended without a token: %v", r.err))
		}
		warm := predict(system + " Question: three.")
		warmDone := time.Now()
		first := <-done
		Expect(first.err).NotTo(HaveOccurred())
		// A finished slot would give its prefix through slot reuse, not by sharing.
		Expect(first.chunk[len(first.chunk)-1]).To(BeTemporally(">", warmDone),
			"the first request finished too early to test sharing with a live slot")
		GinkgoWriter.Printf("paged attach: %d of %d prompt tokens cached, shared prefix of %d tokens\n",
			warm.GetCachedTokens(), warm.GetPromptTokens(), nSystem)
		// Counted by the server, so a loaded machine cannot change the result.
		// The margin is for a token boundary at the end of the shared text.
		Expect(warm.GetCachedTokens()).To(BeNumerically(">=", nSystem-4),
			"the shared prefix was read again instead of attached")
	})

	// With paged serving the RAM prompt cache is loaded when a request is
	// admitted, not when it is assigned a slot (a waiting request holds no
	// cells). The cache must still give a repeated prompt its cached prefix.
	It("reuses the prompt cache when the cache load waits for admission", func() {
		if !caps[capPagedCache] {
			Skip("paged_cache capability not enabled")
		}
		ctxSize := int(envInt32("BACKEND_TEST_CTX_SIZE", 512))
		predict := func(p string) *pb.Reply {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			res, err := client.Predict(ctx, &pb.PredictOptions{
				Prompt: p, Tokens: 4, Temperature: 0, TopK: 1, Seed: 1, PromptCacheAll: true,
			})
			Expect(err).NotTo(HaveOccurred())
			return res
		}
		long := pagedPrompt(400, ctxSize/3)
		first := predict(long)
		// Other prompts move the first one out of its slot into the RAM cache.
		for i := 0; i < 4; i++ {
			predict(pagedPrompt(500+i, 20))
		}
		again := predict(long)
		GinkgoWriter.Printf("paged cache: prompt processing %.1f ms, then %.1f ms from the cache\n",
			first.GetTimingPromptProcessing(), again.GetTimingPromptProcessing())
		Expect(again.GetTimingPromptProcessing()).To(BeNumerically("<", first.GetTimingPromptProcessing()/2),
			"the repeated prompt was read again instead of coming from the prompt cache")
	})
})

// ─── ds4 layer-split distributed inference (opt-in, hardware-gated) ──────────
//
// ds4 distributes a single model across machines by transformer layer: a
// coordinator (LocalAI's ds4 backend) listens and owns a low layer slice; one
// or more `ds4-worker` processes dial in and own the higher slices (the last
// owns the output head). The route is "ready" only once coordinator + workers
// cover every layer; until then the coordinator returns gRPC UNAVAILABLE.
//
// This spec is entirely opt-in. It only runs when BACKEND_TEST_DS4_DISTRIBUTED=1
// is set, AND the suite's normal BACKEND_BINARY (the packaged ds4 run.sh) and
// BACKEND_TEST_MODEL_FILE (the GGUF, present on this machine) are provided. With
// none of those set it compiles and SKIPs cleanly: no hardware, model, or
// network required.
//
// What it covers (single-host, two-process): coordinator option-loading
// (ds4_role/ds4_layers/ds4_listen) through the real gRPC LoadModel path, a
// real ds4-worker process spawned for the upper layers dialing the listen
// address, route formation, and a short successful Predict once the route is
// up. It then tears the worker down.
//
// What it does NOT cover: multi-host networking, >1 worker, failure/timeout
// paths, or the `local-ai worker ds4-distributed` CLI wrapper (that resolves
// the backend + execs ds4-worker and is unit-tested separately); here we exec
// the packaged ds4-worker binary directly so the e2e stays self-contained.
//
// Env vars (in addition to BACKEND_BINARY + BACKEND_TEST_MODEL_FILE):
//
//	BACKEND_TEST_DS4_DISTRIBUTED       Set to "1" to enable this spec.
//	BACKEND_TEST_DS4_WORKER_BINARY     Path to the packaged `ds4-worker` binary.
//	                                   Defaults to a `ds4-worker` sitting next to
//	                                   the BACKEND_BINARY run.sh.
//	BACKEND_TEST_DS4_COORDINATOR_LAYERS Coordinator's own layer slice (default "0:19").
//	BACKEND_TEST_DS4_WORKER_LAYERS     Worker's layer slice (default "20:output").
//	BACKEND_TEST_DS4_LISTEN            Address workers dial into (default "127.0.0.1:<free port>").
//	BACKEND_TEST_DS4_WORKER_ACCEL      Optional accel flag for the worker:
//	                                   "cpu" (default), "cuda", or "metal".
var _ = Describe("ds4 layer-split distributed inference", Ordered, func() {
	var (
		workDir   string
		binaryDir string
		modelFile string
		listen    string

		coordCmd  *exec.Cmd
		workerCmd *exec.Cmd
		conn      *grpc.ClientConn
		client    pb.BackendClient
	)

	BeforeAll(func() {
		if os.Getenv("BACKEND_TEST_DS4_DISTRIBUTED") != "1" {
			Skip("ds4 distributed spec is opt-in; set BACKEND_TEST_DS4_DISTRIBUTED=1 (plus BACKEND_BINARY and BACKEND_TEST_MODEL_FILE) to run it")
		}

		binary := os.Getenv("BACKEND_BINARY")
		Expect(binary).NotTo(BeEmpty(),
			"ds4 distributed spec requires BACKEND_BINARY pointing at the packaged ds4 run.sh")
		Expect(filepath.Base(binary)).To(Equal("run.sh"),
			"BACKEND_BINARY must point at a run.sh produced by 'make -C backend/go/ds4 build'")
		binaryDir = filepath.Dir(binary)
		Expect(filepath.Join(binaryDir, "run.sh")).To(BeAnExistingFile())

		modelFile = os.Getenv("BACKEND_TEST_MODEL_FILE")
		Expect(modelFile).NotTo(BeEmpty(),
			"ds4 distributed spec requires BACKEND_TEST_MODEL_FILE (GGUF present on this host)")
		Expect(modelFile).To(BeAnExistingFile())

		// Locate the ds4-worker binary the same way the suite locates the
		// backend: next to the packaged run.sh, overridable via env.
		workerBin := os.Getenv("BACKEND_TEST_DS4_WORKER_BINARY")
		if workerBin == "" {
			workerBin = filepath.Join(binaryDir, "ds4-worker")
		}
		Expect(workerBin).To(BeAnExistingFile(),
			"ds4-worker binary not found (set BACKEND_TEST_DS4_WORKER_BINARY or package it next to run.sh)")

		coordLayers := os.Getenv("BACKEND_TEST_DS4_COORDINATOR_LAYERS")
		if coordLayers == "" {
			coordLayers = "0:19"
		}
		workerLayers := os.Getenv("BACKEND_TEST_DS4_WORKER_LAYERS")
		if workerLayers == "" {
			workerLayers = "20:output"
		}

		listen = os.Getenv("BACKEND_TEST_DS4_LISTEN")
		if listen == "" {
			lp, err := freeport.GetFreePort()
			Expect(err).NotTo(HaveOccurred())
			listen = fmt.Sprintf("127.0.0.1:%d", lp)
		}
		// The worker dials the listen host/port as two separate CLI args.
		listenHost, listenPort, err := net.SplitHostPort(listen)
		Expect(err).NotTo(HaveOccurred(), "BACKEND_TEST_DS4_LISTEN must be host:port, got %q", listen)

		workDir, err = os.MkdirTemp("", "ds4-dist-e2e-*")
		Expect(err).NotTo(HaveOccurred())

		Expect(os.Chmod(filepath.Join(binaryDir, "run.sh"), 0o755)).To(Succeed())
		_ = os.Chmod(workerBin, 0o755)

		// 1) Start the coordinator gRPC backend.
		port, err := freeport.GetFreePort()
		Expect(err).NotTo(HaveOccurred())
		coordAddr := fmt.Sprintf("127.0.0.1:%d", port)

		coordCmd = exec.Command(filepath.Join(binaryDir, "run.sh"), "--addr="+coordAddr)
		coordCmd.Stdout = GinkgoWriter
		coordCmd.Stderr = GinkgoWriter
		Expect(coordCmd.Start()).To(Succeed())

		Eventually(func() error {
			c, derr := net.DialTimeout("tcp", coordAddr, 500*time.Millisecond)
			if derr != nil {
				return derr
			}
			_ = c.Close()
			return nil
		}, 30*time.Second, 200*time.Millisecond).Should(Succeed(), "coordinator backend did not start")

		conn, err = grpc.Dial(coordAddr,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(50*1024*1024)),
		)
		Expect(err).NotTo(HaveOccurred())
		client = pb.NewBackendClient(conn)

		// 2) Load the coordinator model with distributed options. This proves
		// ds4_role/ds4_layers/ds4_listen option parsing through the real
		// LoadModel path.
		loadCtx, loadCancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer loadCancel()
		ctxSize := envInt32("BACKEND_TEST_CTX_SIZE", 512)
		res, err := client.LoadModel(loadCtx, &pb.ModelOptions{
			Model:       modelFile,
			ModelFile:   modelFile,
			ContextSize: ctxSize,
			Threads:     envInt32("BACKEND_TEST_THREADS", 4),
			NGPULayers:  0,
			MMap:        true,
			Options: []string{
				"ds4_role:coordinator",
				"ds4_layers:" + coordLayers,
				"ds4_listen:" + listen,
			},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.GetSuccess()).To(BeTrue(), "coordinator LoadModel failed: %s", res.GetMessage())

		// 3) Spawn the ds4-worker for the upper layers, dialing the coordinator.
		accel := strings.ToLower(strings.TrimSpace(os.Getenv("BACKEND_TEST_DS4_WORKER_ACCEL")))
		workerArgs := []string{
			"--role", "worker",
			"--model", modelFile,
			"--layers", workerLayers,
			"--coordinator", listenHost, listenPort,
			"-c", fmt.Sprintf("%d", ctxSize),
		}
		switch accel {
		case "", "cpu":
			workerArgs = append(workerArgs, "--cpu")
		case "cuda":
			workerArgs = append(workerArgs, "--cuda")
		case "metal":
			workerArgs = append(workerArgs, "--metal")
		default:
			Fail(fmt.Sprintf("unsupported BACKEND_TEST_DS4_WORKER_ACCEL=%q (want cpu|cuda|metal)", accel))
		}
		workerCmd = exec.Command(workerBin, workerArgs...)
		workerCmd.Stdout = GinkgoWriter
		workerCmd.Stderr = GinkgoWriter
		Expect(workerCmd.Start()).To(Succeed())
	})

	AfterAll(func() {
		if conn != nil {
			_ = conn.Close()
		}
		if workerCmd != nil && workerCmd.Process != nil {
			_ = workerCmd.Process.Kill()
			_, _ = workerCmd.Process.Wait()
		}
		if coordCmd != nil && coordCmd.Process != nil {
			_ = coordCmd.Process.Kill()
			_, _ = coordCmd.Process.Wait()
		}
		if workDir != "" {
			_ = os.RemoveAll(workDir)
		}
	})

	It("forms the route and generates a short completion", func() {
		// The coordinator returns UNAVAILABLE until the worker has connected and
		// the layer range is fully covered. Eventually retries until the route
		// is up (or the worker dies), then asserts non-empty content.
		var last string
		Eventually(func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			res, err := client.Predict(ctx, &pb.PredictOptions{
				Prompt:      defaultPrompt,
				Tokens:      20,
				Temperature: 0.1,
				TopK:        40,
				TopP:        0.9,
			})
			if err != nil {
				return err
			}
			last = string(res.GetMessage())
			if last == "" {
				return fmt.Errorf("predict returned empty content")
			}
			return nil
		}, 5*time.Minute, 2*time.Second).Should(Succeed(),
			"coordinator never produced a completion once the worker route should have formed")
		GinkgoWriter.Printf("ds4 distributed Predict: %q\n", last)
	})
})

// extractImage runs `docker create` + `docker export` to materialise the image
// rootfs into dest. Using export (not save) avoids dealing with layer tarballs.
func extractImage(image, dest string) {
	GinkgoHelper()
	// The backend images have no default ENTRYPOINT/CMD, so docker create fails
	// unless we override one; run.sh is harmless and guaranteed to exist.
	create := exec.Command("docker", "create", "--entrypoint=/run.sh", image)
	out, err := create.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), "docker create failed: %s", string(out))
	cid := strings.TrimSpace(string(out))
	DeferCleanup(func() {
		_ = exec.Command("docker", "rm", "-f", cid).Run()
	})

	// Pipe `docker export <cid>` into `tar -xf - -C dest`.
	exp := exec.Command("docker", "export", cid)
	expOut, err := exp.StdoutPipe()
	Expect(err).NotTo(HaveOccurred())
	exp.Stderr = GinkgoWriter
	Expect(exp.Start()).To(Succeed())

	tar := exec.Command("tar", "-xf", "-", "-C", dest)
	tar.Stdin = expOut
	tar.Stderr = GinkgoWriter
	Expect(tar.Run()).To(Succeed())
	Expect(exp.Wait()).To(Succeed())
}

// downloadFile fetches url into dest using curl -L. Used for CI convenience;
// local runs can use BACKEND_TEST_MODEL_FILE to skip downloading.
// Model files can be huge (the vibevoice ASR e2e model is >10 GB), so a
// wall-clock cap per attempt (--max-time) is the wrong guard: on a slow CDN
// day no attempt can ever finish, and curl's --retry restarts from byte
// zero, so repeated attempts make no forward progress (this hung the
// vibevoice transcription job until the suite timeout). Instead, abort only
// on a real stall (--speed-limit/--speed-time) and resume from the bytes
// already on disk (-C -), with the retry loop out here because curl does
// not re-evaluate the resume offset on its internal retries.
func downloadFile(url, dest string) {
	GinkgoHelper()
	var err error
	for attempt := 1; attempt <= 6; attempt++ {
		if attempt > 1 {
			time.Sleep(5 * time.Second)
		}
		cmd := exec.Command("curl", "-sSfL",
			"--connect-timeout", "30",
			"-C", "-",
			"--speed-limit", "1048576",
			"--speed-time", "120",
			"-o", dest, url)
		cmd.Stdout = GinkgoWriter
		cmd.Stderr = GinkgoWriter
		if err = cmd.Run(); err == nil {
			break
		}
	}
	Expect(err).NotTo(HaveOccurred(), "failed to download %s", url)
	fi, err := os.Stat(dest)
	Expect(err).NotTo(HaveOccurred())
	Expect(fi.Size()).To(BeNumerically(">", 1024), "downloaded file is suspiciously small")
}

func envInt32(name string, def int32) int32 {
	raw := os.Getenv(name)
	if raw == "" {
		return def
	}
	var v int32
	_, err := fmt.Sscanf(raw, "%d", &v)
	if err != nil {
		return def
	}
	return v
}

func envFloat32(name string, def float32) float32 {
	raw := os.Getenv(name)
	if raw == "" {
		return def
	}
	var v float32
	if _, err := fmt.Sscanf(raw, "%f", &v); err != nil {
		return def
	}
	return v
}

// resolveFaceFixture returns the local path of a face-fixture image,
// preferring BACKEND_TEST_<prefix>_FILE when set and otherwise
// downloading BACKEND_TEST_<prefix>_URL into workDir. Returns an empty
// string when neither is configured — specs that need it should skip.
func resolveFaceFixture(workDir, prefix, defaultName string) string {
	if path := os.Getenv(prefix + "_FILE"); path != "" {
		return path
	}
	url := os.Getenv(prefix + "_URL")
	if url == "" {
		return ""
	}
	dest := filepath.Join(workDir, defaultName)
	downloadFile(url, dest)
	return dest
}

// base64File reads a file and returns its base64 encoding.
func base64File(path string) string {
	GinkgoHelper()
	data, err := os.ReadFile(path)
	Expect(err).NotTo(HaveOccurred(), "reading %s", path)
	return base64.StdEncoding.EncodeToString(data)
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	return out
}

// containsAnyFold reports whether text contains any of words, ignoring case
// and surrounding spaces.
func containsAnyFold(text string, words ...string) bool {
	lower := strings.ToLower(text)
	for _, w := range words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" && strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

func envFloat(name string) (float64, bool) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, false
	}
	var v float64
	if _, err := fmt.Sscanf(raw, "%g", &v); err != nil {
		return 0, false
	}
	return v, true
}

// assertTTSAudio applies the optional duration and RMS bounds from
// BACKEND_TEST_TTS_{MIN,MAX}_SECONDS and BACKEND_TEST_TTS_MIN_RMS to a WAV.
func assertTTSAudio(path string) {
	GinkgoHelper()
	minSec, hasMin := envFloat("BACKEND_TEST_TTS_MIN_SECONDS")
	maxSec, hasMax := envFloat("BACKEND_TEST_TTS_MAX_SECONDS")
	minRMS, hasRMS := envFloat("BACKEND_TEST_TTS_MIN_RMS")
	if !hasMin && !hasMax && !hasRMS {
		return
	}
	raw, err := os.ReadFile(path)
	Expect(err).NotTo(HaveOccurred())
	pcm, rate := laudio.ParseWAV(raw)
	Expect(rate).To(BeNumerically(">", 0), "TTS output is not a WAV")
	samples := sound.BytesToInt16sLE(pcm)
	seconds := float64(len(samples)) / float64(rate)
	rms := sound.CalculateRMS16(samples)
	GinkgoWriter.Printf("TTS audio: %.2f s, rms %.0f\n", seconds, rms)
	if hasMin {
		Expect(seconds).To(BeNumerically(">=", minSec), "TTS audio too short")
	}
	if hasMax {
		Expect(seconds).To(BeNumerically("<=", maxSec), "TTS audio too long (missing EOS?)")
	}
	if hasRMS {
		Expect(rms).To(BeNumerically(">=", minRMS), "TTS audio is silent")
	}
}
