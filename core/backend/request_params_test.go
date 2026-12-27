package backend

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/promptmarkers"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CheckRequestParams", func() {
	DescribeTable("accepts the params that backends document",
		func(key, value string) {
			Expect(CheckRequestParams(map[string]string{key: value})).To(Succeed())
		},
		Entry("a number", "seed", "42"),
		Entry("a negative number", "noise_gate_threshold_dbfs", "-50"),
		Entry("a switch", "noise_gate", "true"),
		Entry("a name", "stem", "drums"),
		Entry("a language", "language", "pt-BR"),
		Entry("a scheduler", "scheduler", "unipc"),
		Entry("tiling", "tiling", "aggressive"),
		Entry("an operation", "operation", "print_remesh"),
		Entry("a plan", "cot", "melody"),
		Entry("a transcript with dots and slashes", "ref_text", "/ Well .. and/or ../ that."),
		Entry("the other spelling of a transcript", "reference_text", "/start"),
		Entry("the text of a transform", "target_text", "either .. or"),
		Entry("a style", "style", "80s / synth, .. slow"),
		Entry("lyrics", "lyrics", "[verse]\n/ la .. la"),
		Entry("a ratio", "ratio", "16/9"),
		Entry("dots in a word", "note", "wait..."),
		Entry("a numeric name that contains path", "max_active_paths", "4"),
		Entry("codes", "audio_codes", "1,2,3"),
		Entry("a score", "abc", "[CEG]/2 D2 | ~G3 A |"),
		Entry("an instruction", "instruction", "slow, ~120 bpm"),
		Entry("a glossary", "glossary", "and/or, /etc"),
		Entry("keywords", "keywords", "/ stop"),
		Entry("context", "context", "a / b .. c"),
		Entry("a system prompt", "system_prompt", "/no_think"),
		Entry("questions", "questions", `{"q":{"question":"either / or?"}}`),
		Entry("JSON with an escape", "names", `["caf\u00e9"]`),
	)

	It("never treats a key as both free text and a file", func() {
		for _, key := range textParams {
			Expect(CheckRequestParams(map[string]string{key: "/x"})).To(Succeed(), key)
			Expect(fileParams).NotTo(HaveKey(key))
		}
		for key := range fileParams {
			Expect(CheckRequestParams(map[string]string{key: "x"})).To(MatchError(ErrInvalidRequestParam), key)
			Expect(key).NotTo(HaveSuffix("_text"))
		}
	})

	DescribeTable("refuses params that name a file, whatever the value",
		func(key string) {
			Expect(CheckRequestParams(map[string]string{key: "x"})).To(MatchError(ErrInvalidRequestParam))
		},
		Entry(nil, "ref_image"), Entry(nil, "ref_video"), Entry(nil, "audio_prompt_path"),
		Entry(nil, "multi_reference_cond"), Entry(nil, "reference_audio"), Entry(nil, "voice_samples"),
		Entry(nil, "abc_file"), Entry(nil, "export_speaker_embedding_file"), Entry(nil, "codes_dump_file"),
		Entry(nil, "text_encoder_repo"), Entry(nil, "cache_dir"), Entry(nil, "source_audio"),
		Entry(nil, "video"), Entry(nil, "pronunciations"), Entry(nil, "previous_takes"), Entry(nil, "speaker_probabilities"),
		Entry(nil, "vibevoice.voice_samples"), Entry(nil, "vibevoice.lora"),
		Entry("upper case", "Ref_Image"), Entry("hyphens", "audio-prompt-path"), Entry("spaces", " abc_file "),
	)

	DescribeTable("refuses values that are paths",
		func(value string) {
			Expect(CheckRequestParams(map[string]string{"custom": value})).To(MatchError(ErrInvalidRequestParam))
		},
		Entry(nil, "/srv/a.wav"), Entry(nil, "../a.wav"), Entry(nil, "a/../../b"), Entry(nil, ".."),
		Entry(nil, `C:\a.wav`), Entry(nil, `..\a.wav`), Entry(nil, "~/a.wav"), Entry(nil, "file:///srv/a.wav"),
		Entry("in a list", "a.wav,/srv/b.wav"), Entry("in JSON", `[{"audio":"/srv/a.wav"}]`), Entry("NUL", "a\x00b"),
		Entry("in JSON with escapes", `[{"audio":"a/\u002e\u002e/b.wav"}]`),
	)

	It("names the request field to use instead", func() {
		Expect(CheckRequestParams(map[string]string{"ref_image": "x"})).To(MatchError(ContainSubstring(`"ref_images"`)))
	})
})

var _ = Describe("prompt markers of images and videos", func() {
	var (
		appConfig     *config.ApplicationConfig
		models, loras string
	)
	BeforeEach(func() {
		models, loras = GinkgoT().TempDir(), GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())
		appConfig = config.NewApplicationConfig(config.WithSystemState(state))
		file := filepath.Join(loras, "a.safetensors")
		Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
		Expect(os.Symlink(file, filepath.Join(models, "a.safetensors"))).To(Succeed())
	})

	It("refuses them before the model is loaded", func() {
		// A nil loader: reaching it would panic.
		_, err := ImageGeneration(context.Background(), 1, 1, 1, 0, "<lora:/srv/a:1>", "", "", "", nil, config.ModelConfig{}, appConfig, nil)
		Expect(err).To(MatchError(promptmarkers.ErrRefused))
		_, err = ImageGeneration(context.Background(), 1, 1, 1, 0, "x", "<image:a.png>", "", "", nil, config.ModelConfig{}, appConfig, nil)
		Expect(err).To(MatchError(promptmarkers.ErrRefused))
		_, err = VideoGeneration(VideoGenerationOptions{Prompt: "x", NegativePrompt: "<lora:../a:1>"}, nil, config.ModelConfig{Backend: "vllm-cpp"}, appConfig)
		Expect(err).To(MatchError(promptmarkers.ErrRefused))
	})

	It("follows the LoRA directory of the model configuration", func() {
		check := func(backend string, options ...string) error {
			return checkPromptMarkers(config.ModelConfig{Backend: backend, Options: options}, appConfig, "<lora:a:1>")
		}
		Expect(check("stablediffusion-ggml")).To(MatchError(promptmarkers.ErrRefused))
		Expect(check("stablediffusion-ggml", "lora_dir:"+loras)).To(Succeed())
		Expect(check("vllm-cpp", "video_lora_dir:"+loras)).To(Succeed())
	})

	It("leaves <image:> to backends that do not read it", func() {
		Expect(checkPromptMarkers(config.ModelConfig{Backend: "diffusers"}, appConfig, "<image:a>")).To(Succeed())
	})
})
