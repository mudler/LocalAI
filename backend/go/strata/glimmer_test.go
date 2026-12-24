package main

import (
	"bytes"
	"context"
	"image"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const glimmerGGUF = "Muse-Glimmer-1.5-30B-GSQ-RCO-IQ2_XS.gguf"

// glimmerDir makes a model directory with the given files (the model, the
// drafter and the picture reader when none are named).
func glimmerDir(files ...string) string {
	dir := GinkgoT().TempDir()
	if len(files) == 0 {
		files = []string{glimmerGGUF, glimmerDrafterFiles[0], glimmerVisionFiles[0]}
	}
	for _, f := range files {
		Expect(os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600)).To(Succeed())
	}
	return dir
}

func glimmerOpts(dir, native string, extra ...string) *pb.ModelOptions {
	exe, _ := os.Executable()
	return &pb.ModelOptions{
		ModelFile: dir,
		Options:   append([]string{"family:glimmer", "engine_path:" + exe, "strata_root:/unused", "native:" + native}, extra...),
	}
}

var _ = Describe("glimmer family options", func() {
	It("finds the drafter and the picture reader next to the model and builds the start line", func() {
		dir := glimmerDir()
		c, err := parseLoad(glimmerOpts(dir, glimmerGGUF))
		Expect(err).ToNot(HaveOccurred())
		Expect(c.family).To(Equal(familyGlimmer))
		Expect(c.engineArgs()).To(Equal([]string{
			"--model", filepath.Join(dir, glimmerGGUF),
			"--ctx", "32768",
			"--draft", filepath.Join(dir, glimmerDrafterFiles[0]),
			"--mmproj", filepath.Join(dir, glimmerVisionFiles[0]),
		}))
		Expect(c.env).To(ContainElement("STRATA_ENGINE_FAMILY=glimmer"))
		Expect(c.glimmer.useVision()).To(BeTrue())
	})

	It("takes the context size, the KV type and the picture device from the options", func() {
		dir := glimmerDir()
		opts := glimmerOpts(dir, glimmerGGUF, "kv:q8_0", "vision_mode:cpu")
		opts.ContextSize = 8192
		c, err := parseLoad(opts)
		Expect(err).ToNot(HaveOccurred())
		args := strings.Join(c.engineArgs(), " ")
		Expect(args).To(ContainSubstring("--ctx 8192"))
		Expect(args).To(ContainSubstring("--kv q8_0"))
		Expect(args).To(ContainSubstring("--vision-mode cpu"))
	})

	It("starts without a drafter or a picture reader that is missing or switched off", func() {
		c, err := parseLoad(glimmerOpts(glimmerDir(glimmerGGUF), glimmerGGUF))
		Expect(err).ToNot(HaveOccurred())
		Expect(c.engineArgs()).To(Equal([]string{"--model", c.glimmer.native, "--ctx", "32768"}))
		Expect(c.glimmer.useVision()).To(BeFalse())

		c, err = parseLoad(glimmerOpts(glimmerDir(), glimmerGGUF, "drafter:off", "vision:off"))
		Expect(err).ToNot(HaveOccurred())
		Expect(strings.Join(c.engineArgs(), " ")).ToNot(ContainSubstring("--draft"))
		Expect(strings.Join(c.engineArgs(), " ")).ToNot(ContainSubstring("--mmproj"))
	})

	It("finds Meta's own drafter and picture reader for its INT4 build", func() {
		dir := glimmerDir("Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf", glimmerDrafterFiles[1], glimmerVisionFiles[2])
		c, err := parseLoad(glimmerOpts(dir, "Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf"))
		Expect(err).ToNot(HaveOccurred())
		Expect(c.glimmer.drafter).To(Equal(filepath.Join(dir, glimmerDrafterFiles[1])))
		Expect(c.glimmer.vision).To(Equal(filepath.Join(dir, glimmerVisionFiles[2])))
	})

	It("takes a named drafter and picture reader", func() {
		dir := glimmerDir(glimmerGGUF, "my-draft.gguf", "my-mmproj.gguf")
		c, err := parseLoad(glimmerOpts(dir, glimmerGGUF, "drafter:my-draft.gguf", "vision:my-mmproj.gguf"))
		Expect(err).ToNot(HaveOccurred())
		Expect(c.glimmer.drafter).To(Equal(filepath.Join(dir, "my-draft.gguf")))
		Expect(c.glimmer.vision).To(Equal(filepath.Join(dir, "my-mmproj.gguf")))
	})

	It("lets engine_args replace the drafter and the picture reader, and puts them last", func() {
		dir := glimmerDir()
		c, err := parseLoad(glimmerOpts(dir, glimmerGGUF, "engine_args:--draft /x.gguf --mmproj /y.gguf --gpus 2"))
		Expect(err).ToNot(HaveOccurred())
		args := c.engineArgs()
		Expect(strings.Join(args, " ")).ToNot(ContainSubstring(glimmerDrafterFiles[0]))
		Expect(strings.Join(args, " ")).ToNot(ContainSubstring(glimmerVisionFiles[0]))
		Expect(args[len(args)-6:]).To(Equal([]string{"--draft", "/x.gguf", "--mmproj", "/y.gguf", "--gpus", "2"}))
	})

	It("never sends the Qwen flags", func() {
		dir := glimmerDir()
		opts := glimmerOpts(dir, glimmerGGUF)
		opts.MainGPU = "1"
		c, err := parseLoad(opts)
		Expect(err).ToNot(HaveOccurred())
		args := strings.Join(c.engineArgs(), " ")
		for _, f := range []string{"--pack", "--max-context", "--gpu ", "--vision ", "--native", "--spec"} {
			Expect(args).ToNot(ContainSubstring(f))
		}
	})

	DescribeTable("refuses",
		func(files []string, extra []string, want string) {
			opts := glimmerOpts(glimmerDir(files...), glimmerGGUF, extra...)
			if want == "native option" {
				opts.Options = []string{"family:glimmer", opts.Options[1], "strata_root:/unused"}
			}
			_, err := parseLoad(opts)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(want))
		},
		Entry("no native option", nil, nil, "native option"),
		Entry("model file missing", []string{glimmerVisionFiles[0]}, nil, "native option"),
		Entry("vision on without a file", []string{glimmerGGUF}, []string{"vision:on"}, "mmproj file is missing"),
		Entry("named drafter missing", nil, []string{"drafter:nope.gguf"}, "drafter option"),
		Entry("named picture reader missing", nil, []string{"vision:nope.gguf"}, "vision option"),
		Entry("bad KV type", nil, []string{"kv:q2_0"}, "kv"),
		Entry("bad picture device", nil, []string{"vision_mode:tpu"}, "vision_mode"),
	)

	It("refuses a model that is not a GGUF", func() {
		dir := glimmerDir("model.strata")
		_, err := parseLoad(glimmerOpts(dir, "model.strata"))
		Expect(err).To(MatchError(ContainSubstring("not a GGUF")))
	})

	It("names glimmer among the families when the family is unknown", func() {
		_, err := parseLoad(&pb.ModelOptions{Options: []string{"family:llama"}})
		Expect(err).To(MatchError(ContainSubstring(familyGlimmer)))
	})
})

// fakeExporter writes a stand-in for strata-glimmer that implements
// --export-tokenizer and logs each call.
func fakeExporter(dir, mode string) (path, log string) {
	log = filepath.Join(dir, "calls.log")
	body := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	switch mode {
	case "ok":
		body += `[ "$1" = "--export-tokenizer" ] || exit 2
mkdir -p "$3"
for f in vocab.json merges.txt token_type.json tokenizer.json chat_template.jinja; do echo x > "$3/$f"; done
`
	case "fail":
		body += "echo 'no tokenizer.ggml.tokens' >&2\nexit 1\n"
	case "empty":
		body += "mkdir -p \"$3\"\n"
	}
	path = filepath.Join(dir, "fake-glimmer")
	Expect(os.WriteFile(path, []byte(body), 0o755)).To(Succeed()) // #nosec G306 -- a test stand-in program
	return path, log
}

var _ = Describe("glimmer tokenizer", func() {
	BeforeEach(func() {
		if runtime.GOOS == "windows" {
			Skip("the stand-in engine is a shell script")
		}
	})

	newJob := func(mode string) (glimmerTokenizerJob, string) {
		dir := GinkgoT().TempDir()
		exe, log := fakeExporter(dir, mode)
		native := filepath.Join(dir, glimmerGGUF)
		Expect(os.WriteFile(native, []byte("abc"), 0o600)).To(Succeed())
		return glimmerTokenizerJob{native: native, pack: glimmerPackDir(native), engine: exe}, log
	}

	It("names the pack after the model file", func() {
		Expect(filepath.Base(glimmerPackDir("/m/" + glimmerGGUF))).To(Equal("Muse-Glimmer-1.5-30B-GSQ-RCO-IQ2_XS.tokenizer"))
	})

	It("makes the tokenizer directory with the engine's --export-tokenizer, once", func() {
		job, log := newJob("ok")
		Expect(prepareGlimmerTokenizer(job)).To(Succeed())
		for _, f := range glimmerTokenizerFiles {
			Expect(filepath.Join(job.pack, "tokenizer", f)).To(BeARegularFile())
		}
		Expect(job.pack + ".partial").ToNot(BeADirectory())
		calls, _ := os.ReadFile(log)
		Expect(string(calls)).To(ContainSubstring("--export-tokenizer " + job.native + " " + job.pack + ".partial" + string(filepath.Separator) + "tokenizer"))

		Expect(prepareGlimmerTokenizer(job)).To(Succeed())
		after, _ := os.ReadFile(log)
		Expect(string(after)).To(Equal(string(calls)), "a finished tokenizer is not made again")
	})

	It("makes it again when the model file changes", func() {
		job, log := newJob("ok")
		Expect(prepareGlimmerTokenizer(job)).To(Succeed())
		Expect(os.WriteFile(job.native, []byte("abcdef"), 0o600)).To(Succeed())
		Expect(prepareGlimmerTokenizer(job)).To(Succeed())
		calls, _ := os.ReadFile(log)
		Expect(strings.Count(string(calls), "--export-tokenizer")).To(Equal(2))
	})

	It("reports a failed export with the engine's words and leaves nothing behind", func() {
		job, _ := newJob("fail")
		err := prepareGlimmerTokenizer(job)
		Expect(err).To(MatchError(ContainSubstring("no tokenizer.ggml.tokens")))
		Expect(job.pack).ToNot(BeADirectory())
		Expect(job.pack + ".partial").ToNot(BeADirectory())
	})

	It("does not take an export that wrote no files for a tokenizer", func() {
		job, _ := newJob("empty")
		Expect(prepareGlimmerTokenizer(job)).To(MatchError(ContainSubstring("without a finished tokenizer")))
		Expect(job.pack).ToNot(BeADirectory())
	})
})

var _ = Describe("glimmer pictures", func() {
	pngBytes := func() []byte {
		var b bytes.Buffer
		Expect(png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)))).To(Succeed())
		return b.Bytes()
	}

	It("passes PNG through", func() {
		in := pngBytes()
		out, err := glimmerNormalizeImage(in)
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal(in))
	})

	It("passes WebP through, which the engine reads itself", func() {
		in := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 8)...)
		out, err := glimmerNormalizeImage(in)
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal(in))
		Expect(imageExt(in)).To(Equal(".webp"))
	})

	It("turns a GIF, which the engine does not read, into a PNG", func() {
		var g bytes.Buffer
		Expect(gif.Encode(&g, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil)).To(Succeed())
		out, err := glimmerNormalizeImage(g.Bytes())
		Expect(err).ToNot(HaveOccurred())
		Expect(bytes.HasPrefix(out, []byte("\x89PNG\r\n\x1a\n"))).To(BeTrue())
	})

	It("refuses what is no picture", func() {
		_, err := glimmerNormalizeImage([]byte("not a picture"))
		Expect(err).To(HaveOccurred())
	})

	It("writes one file and one image= key per picture, and removes the files on release", func() {
		keys, release, err := glimmerImageKeys([]string{
			"data:image/png;base64," + tinyPNG(),
			tinyPNG(),
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(keys).To(HaveLen(2))
		path := strings.TrimPrefix(keys[0], "image=")
		Expect(path).To(BeARegularFile())
		release()
		Expect(path).ToNot(BeARegularFile())
	})

	It("writes the image placeholder of the chat template for a plain prompt", func() {
		Expect(glimmerImageText).To(Equal("<|image|>"))
	})
})

// loadedGlimmer loads a Muse-Glimmer model through Load with the stub engine
// and a stubbed tokenizer export.
func loadedGlimmer(files []string, env []string, extra ...string) (*Strata, *glimmerTokenizerJob, engineConfig) {
	dir := glimmerDir(files...)
	ft := &fakeTokenizer{}
	s := NewStrata()
	var seen engineConfig
	job := &glimmerTokenizerJob{}
	s.prepareGlimmerTokenizer = func(j glimmerTokenizerJob) error { *job = j; return nil }
	s.newTokenizer = func(_, _, pack, family string, _ time.Duration) (Tokenizer, error) {
		Expect(family).To(Equal(familyGlimmer))
		Expect(pack).To(Equal(job.pack))
		return ft, nil
	}
	s.startEngine = func(c engineConfig) (*engine, error) {
		c.Env = append(c.Env, "STRATA_STUB_MODE=ok")
		c.Env = append(c.Env, env...)
		seen = c
		return startEngine(c)
	}
	opts := glimmerOpts(dir, glimmerGGUF, append([]string{"ready_timeout:5s"}, extra...)...)
	opts.ContextSize = 2048
	Expect(s.Load(opts)).To(Succeed())
	DeferCleanup(func() { _ = s.Free() })
	Expect(job.native).To(Equal(filepath.Join(dir, glimmerGGUF)))
	return s, job, seen
}

var _ = Describe("glimmer backend", func() {
	It("starts the engine with the Glimmer line and stops on the Glimmer end token", func() {
		s, job, seen := loadedGlimmer(nil, []string{"STRATA_STUB_TOKENS=72,105,200008"})
		args := strings.Join(seen.Args, " ")
		Expect(args).To(ContainSubstring("--model " + job.native))
		Expect(args).To(ContainSubstring("--ctx 2048"))
		Expect(args).To(ContainSubstring("--draft "))
		Expect(args).To(ContainSubstring("--mmproj "))
		Expect(seen.Env).To(ContainElement("STRATA_ENGINE_FAMILY=glimmer"))
		Expect(job.engine).ToNot(BeEmpty())
		r, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Messages: []*pb.Message{{Role: "user", Content: "hello"}}, Tokens: 20,
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.Message)).To(Equal("Hi"))
	})

	It("stops on the end of text token too", func() {
		s, _, _ := loadedGlimmer(nil, []string{"STRATA_STUB_TOKENS=72,105,200001"})
		r, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Messages: []*pb.Message{{Role: "user", Content: "hello"}}, Tokens: 20,
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.Message)).To(Equal("Hi"))
	})

	It("sends a picture as an image= key", func() {
		log := filepath.Join(GinkgoT().TempDir(), "gen.log")
		s, _, _ := loadedGlimmer(nil, []string{"STRATA_STUB_LOG=" + log, "STRATA_STUB_TOKENS=65"})
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Tokens: 5, Images: []string{tinyPNG()},
			Messages: []*pb.Message{{Role: "user", Content: "what is this <__media__>"}},
		})
		Expect(err).ToNot(HaveOccurred())
		b, _ := os.ReadFile(log)
		line := strings.TrimSpace(string(b))
		Expect(line).To(HavePrefix("GEN 5 image="))
		path := strings.TrimPrefix(strings.Fields(line)[2], "image=")
		_, statErr := os.Stat(path)
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})

	It("refuses a picture when the model has no picture reader file", func() {
		s, _, seen := loadedGlimmer([]string{glimmerGGUF}, nil)
		Expect(strings.Join(seen.Args, " ")).ToNot(ContainSubstring("--mmproj"))
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Tokens: 5, Images: []string{tinyPNG()},
			Messages: []*pb.Message{{Role: "user", Content: "x <__media__>"}},
		})
		Expect(err).To(MatchError(ContainSubstring("cannot read images")))
	})

	It("refuses logprobs and a logit bias, which the engine does not have", func() {
		s, _, _ := loadedGlimmer(nil, nil)
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, Logprobs: 1, TopLogprobs: 2})
		Expect(err).To(MatchError(ContainSubstring("logprobs")))
		_, err = s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, LogitBias: `{"5": 1}`})
		Expect(err).To(MatchError(ContainSubstring("Muse-Glimmer")))
	})
})

var _ = Describe("glimmer engine launcher", func() {
	BeforeEach(func() {
		if runtime.GOOS != "linux" {
			Skip("the launcher scripts run on Linux")
		}
	})

	It("follows the glimmer family", func() {
		root := fakeBackend([]string{"cuda12"})
		out, err := shell(root, "strata-engine", []string{"STRATA_ENGINE_FAMILY=glimmer"}, "--print-engine-dir")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal(filepath.Join(root, "engines-glimmer", "cuda12")))
	})

	It("says why when the build has no Glimmer package", func() {
		root := fakeBackend([]string{"sycl"})
		Expect(os.RemoveAll(filepath.Join(root, "engines-glimmer", "sycl"))).To(Succeed())
		out, err := shell(root, "strata-engine", []string{"STRATA_ENGINE_FAMILY=glimmer"}, "--print-engine-dir")
		Expect(err).To(HaveOccurred())
		Expect(out).To(ContainSubstring("no Muse-Glimmer engine"))
	})
})
