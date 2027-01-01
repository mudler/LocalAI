package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const nemochonkGGUF = "NemoChonk-Nano-95B-A7B-Preview-GSQ-RCO-IQ2_S.gguf"

// nemochonkDir makes a model directory with the given files (the model, the
// drafter, the Vision pack and the tokenizer folder when none are named).
func nemochonkDir(files ...string) string {
	dir := GinkgoT().TempDir()
	if len(files) == 0 {
		files = []string{nemochonkGGUF, nemochonkDrafterFile, nemochonkVisionFile, "tokenizer/" + nemochonkTokenizerFile, "tokenizer/" + nemochonkTemplateFile}
	}
	for _, f := range files {
		p := filepath.Join(dir, f)
		Expect(os.MkdirAll(filepath.Dir(p), 0o750)).To(Succeed())
		Expect(os.WriteFile(p, []byte("x"), 0o600)).To(Succeed())
	}
	return dir
}

func nemochonkOpts(dir, native string, extra ...string) *pb.ModelOptions {
	exe, _ := os.Executable()
	return &pb.ModelOptions{
		ModelFile: dir,
		Options:   append([]string{"family:nemochonk", "engine_path:" + exe, "strata_root:/unused", "native:" + native}, extra...),
	}
}

var _ = Describe("nemochonk family options", func() {
	It("finds the drafter, the Vision pack and the tokenizer folder and builds the start line", func() {
		dir := nemochonkDir()
		c, err := parseLoad(nemochonkOpts(dir, nemochonkGGUF))
		Expect(err).ToNot(HaveOccurred())
		Expect(c.family).To(Equal(familyNemochonk))
		Expect(c.engineArgs()).To(Equal([]string{
			"--model", filepath.Join(dir, nemochonkGGUF),
			"--ctx", "32768",
			"--dmtp5", filepath.Join(dir, nemochonkDrafterFile),
			"--vision", filepath.Join(dir, nemochonkVisionFile),
		}))
		Expect(c.env).To(ContainElement("STRATA_ENGINE_FAMILY=nemochonk"))
		Expect(c.pack).To(Equal(filepath.Join(dir, "tokenizer")))
		Expect(c.nemochonk.useVision()).To(BeTrue())
	})

	It("takes the context, KV type, picture device, cards and memory limits from the options", func() {
		dir := nemochonkDir()
		opts := nemochonkOpts(dir, nemochonkGGUF, "kv:q8_0", "vision_mode:cpu", "gpus:2", "ram_gib:48", "vram_gib:20.5", "vram_reserve_mib:1024")
		opts.ContextSize = 65536
		c, err := parseLoad(opts)
		Expect(err).ToNot(HaveOccurred())
		args := strings.Join(c.engineArgs(), " ")
		for _, want := range []string{"--ctx 65536", "--kv q8_0", "--vision-mode cpu", "--gpus 2", "--ram-gib 48", "--vram-gib 20.5", "--vram-reserve-mib 1024"} {
			Expect(args).To(ContainSubstring(want))
		}
	})

	It("starts without the drafter and the picture reader when they are off or missing", func() {
		dir := nemochonkDir()
		c, err := parseLoad(nemochonkOpts(dir, nemochonkGGUF, "drafter:off", "vision:off"))
		Expect(err).ToNot(HaveOccurred())
		args := strings.Join(c.engineArgs(), " ")
		Expect(args).ToNot(ContainSubstring("--dmtp5"))
		Expect(args).ToNot(ContainSubstring("--vision"))
		Expect(c.nemochonk.useVision()).To(BeFalse())

		dir = nemochonkDir(nemochonkGGUF, "tokenizer/"+nemochonkTokenizerFile, "tokenizer/"+nemochonkTemplateFile)
		c, err = parseLoad(nemochonkOpts(dir, nemochonkGGUF))
		Expect(err).ToNot(HaveOccurred())
		Expect(c.engineArgs()).To(Equal([]string{"--model", filepath.Join(dir, nemochonkGGUF), "--ctx", "32768"}))
	})

	It("takes a .strata pack and a tokenizer folder by name", func() {
		dir := nemochonkDir("NemoChonk-Nano-95B-A7B-Compact.strata", "tok2/"+nemochonkTokenizerFile, "tok2/"+nemochonkTemplateFile)
		c, err := parseLoad(nemochonkOpts(dir, "NemoChonk-Nano-95B-A7B-Compact.strata", "tokenizer_dir:tok2"))
		Expect(err).ToNot(HaveOccurred())
		Expect(c.nemochonk.native).To(Equal(filepath.Join(dir, "NemoChonk-Nano-95B-A7B-Compact.strata")))
		Expect(c.pack).To(Equal(filepath.Join(dir, "tok2")))
	})

	It("lets engine_args replace the drafter and the Vision pack, and puts them last", func() {
		dir := nemochonkDir()
		c, err := parseLoad(nemochonkOpts(dir, nemochonkGGUF, "engine_args:--dmtp5 /x.strata --vision /y.strata --peer-auto"))
		Expect(err).ToNot(HaveOccurred())
		args := c.engineArgs()
		Expect(strings.Join(args, " ")).ToNot(ContainSubstring(nemochonkDrafterFile))
		Expect(strings.Join(args, " ")).ToNot(ContainSubstring(nemochonkVisionFile))
		Expect(args[len(args)-5:]).To(Equal([]string{"--dmtp5", "/x.strata", "--vision", "/y.strata", "--peer-auto"}))
	})

	It("never sends the Qwen or Glimmer flags", func() {
		dir := nemochonkDir()
		opts := nemochonkOpts(dir, nemochonkGGUF)
		opts.MainGPU = "1"
		c, err := parseLoad(opts)
		Expect(err).ToNot(HaveOccurred())
		args := strings.Join(c.engineArgs(), " ")
		for _, f := range []string{"--pack", "--max-context", "--gpu ", "--native", "--spec", "--draft ", "--mmproj"} {
			Expect(args).ToNot(ContainSubstring(f))
		}
	})

	DescribeTable("refuses",
		func(files []string, extra []string, want string) {
			opts := nemochonkOpts(nemochonkDir(files...), nemochonkGGUF, extra...)
			if want == "native option" {
				opts.Options = []string{"family:nemochonk", opts.Options[1], "strata_root:/unused"}
			}
			_, err := parseLoad(opts)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(want))
		},
		Entry("no model option", nil, nil, "native option"),
		Entry("a missing model file", []string{"x.txt"}, nil, "native option"),
		Entry("a model that is not a GGUF or a pack", []string{"model.bin", "tokenizer/tokenizer.json", "tokenizer/chat_template.jinja"}, []string{"native:model.bin"}, "neither a GGUF file nor a .strata pack"),
		Entry("a missing tokenizer folder", []string{nemochonkGGUF}, nil, "no NemoChonk tokenizer"),
		Entry("a tokenizer folder without the template", []string{nemochonkGGUF, "tokenizer/tokenizer.json"}, nil, "no NemoChonk tokenizer"),
		Entry("vision forced on without the pack", []string{nemochonkGGUF, "tokenizer/tokenizer.json", "tokenizer/chat_template.jinja"}, []string{"vision:on"}, "Vision pack is missing"),
		Entry("a named drafter that is not there", nil, []string{"drafter:nope.strata"}, "drafter option"),
		Entry("an unknown KV type", nil, []string{"kv:fp8"}, "kv"),
		Entry("an unknown picture device", nil, []string{"vision_mode:tpu"}, "vision_mode"),
		Entry("three cards", nil, []string{"gpus:3"}, "gpus option"),
		Entry("a memory limit of zero", nil, []string{"ram_gib:0"}, "ram_gib"),
	)
})

var _ = Describe("nemochonk INFO facts", func() {
	ncx := "ncx-serve-0"
	It("allows pictures only when the engine says images=1 and is an ncx engine", func() {
		n := &nemochonkConfig{vision: "/v"}
		Expect(n.applyInfo(map[string]string{"engine": ncx, "images": "1"})).To(BeEmpty())
		Expect(n.images).To(BeTrue())
		Expect(n.engineName).To(Equal(ncx))

		n = &nemochonkConfig{vision: "/v"}
		Expect(n.applyInfo(map[string]string{"engine": ncx, "images": "0"})).To(ContainElement(ContainSubstring("did not report images=1")))
		Expect(n.images).To(BeFalse())

		n = &nemochonkConfig{vision: "/v"}
		Expect(n.applyInfo(map[string]string{"engine": "strata-nemochonk-serve-0", "images": "1"})).To(ContainElement(ContainSubstring("not an ncx engine")))
		Expect(n.images).To(BeFalse())

		n = &nemochonkConfig{vision: "/v"}
		Expect(n.applyInfo(map[string]string{"arch": "nemochonk"})).ToNot(BeEmpty())
		Expect(n.images).To(BeFalse())
	})

	It("knows the engines that want the picture grid in the prompt", func() {
		Expect(nemochonkExpandsInServe("ncx-serve-0")).To(BeTrue())
		Expect(nemochonkExpandsInServe("ncsy-serve-0")).To(BeTrue())
		Expect(nemochonkExpandsInServe("strata-nemochonk-serve-0")).To(BeFalse())
		Expect(nemochonkExpandsInServe("")).To(BeFalse())
	})
})

// nemochonkFakeTokenizer is the fake tokenizer with the picture op of the real helper:
// it widens each id 91 ("[") of the prompt as the engine would want its picture's grid,
// here to two ids, and remembers the files it was given.
type nemochonkFakeTokenizer struct {
	fakeTokenizer
	files []string
}

func (f *nemochonkFakeTokenizer) ExpandImages(ids []int, files []string) ([]int, error) {
	f.files = files
	var out []int
	for _, id := range ids {
		if id == fakePad {
			out = append(out, 10, 13)
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

// loadedNemochonk loads a NemoChonk model through Load with the stub engine.
func loadedNemochonk(files []string, env []string, extra ...string) (*Strata, *nemochonkFakeTokenizer, engineConfig) {
	dir := nemochonkDir(files...)
	ft := &nemochonkFakeTokenizer{}
	s := NewStrata()
	var seen engineConfig
	s.newTokenizer = func(_, _, pack, family string, _ time.Duration) (Tokenizer, error) {
		Expect(family).To(Equal(familyNemochonk))
		Expect(pack).To(Equal(filepath.Join(dir, "tokenizer")))
		return ft, nil
	}
	s.startEngine = func(c engineConfig) (*engine, error) {
		c.Env = append(c.Env, "STRATA_STUB_MODE=ok")
		c.Env = append(c.Env, env...)
		seen = c
		return startEngine(c)
	}
	opts := nemochonkOpts(dir, nemochonkGGUF, append([]string{"ready_timeout:5s"}, extra...)...)
	opts.ContextSize = 2048
	Expect(s.Load(opts)).To(Succeed())
	DeferCleanup(func() { _ = s.Free() })
	return s, ft, seen
}

var ncxInfo = " engine=ncx-serve-0 arch=nemochonk mtp=1 images=1"

var _ = Describe("nemochonk backend", func() {
	It("starts the engine with the NemoChonk line and stops on </s>", func() {
		s, _, seen := loadedNemochonk(nil, []string{"STRATA_STUB_TOKENS=72,105,2", "STRATA_STUB_INFO=" + ncxInfo})
		args := strings.Join(seen.Args, " ")
		Expect(args).To(ContainSubstring("--dmtp5 "))
		Expect(args).To(ContainSubstring("--vision "))
		Expect(args).To(ContainSubstring("--ctx 2048"))
		Expect(seen.Env).To(ContainElement("STRATA_ENGINE_FAMILY=nemochonk"))
		r, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Messages: []*pb.Message{{Role: "user", Content: "hello"}}, Tokens: 20,
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.Message)).To(Equal("Hi"))
	})

	It("sends a picture as an image= key and the widened prompt when the engine says images=1", func() {
		log := filepath.Join(GinkgoT().TempDir(), "gen.log")
		s, ft, _ := loadedNemochonk(nil, []string{"STRATA_STUB_LOG=" + log, "STRATA_STUB_TOKENS=65", "STRATA_STUB_INFO=" + ncxInfo})
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Tokens: 5, Images: []string{tinyPNG()},
			Messages: []*pb.Message{{Role: "user", Content: "what is this <__media__>"}},
		})
		Expect(err).ToNot(HaveOccurred())
		b, _ := os.ReadFile(log)
		line := strings.TrimSpace(string(b))
		Expect(line).To(HavePrefix("GEN 5 image="))
		Expect(line).To(MatchRegexp(`,10,13,`)) // the fake widened the picture placeholder
		Expect(ft.files).To(HaveLen(1))
		_, statErr := os.Stat(ft.files[0])
		Expect(os.IsNotExist(statErr)).To(BeTrue()) // removed after the request
	})

	It("refuses a picture when the engine did not say images=1", func() {
		s, _, _ := loadedNemochonk(nil, []string{"STRATA_STUB_INFO= engine=ncx-serve-0 images=0"})
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Tokens: 5, Images: []string{tinyPNG()},
			Messages: []*pb.Message{{Role: "user", Content: "x <__media__>"}},
		})
		Expect(err).To(MatchError(ContainSubstring("did not report images=1")))
	})

	It("refuses a picture from an engine that is not an ncx engine", func() {
		s, _, _ := loadedNemochonk(nil, []string{"STRATA_STUB_INFO= engine=strata-nemochonk-serve-0 images=1"})
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Tokens: 5, Images: []string{tinyPNG()},
			Messages: []*pb.Message{{Role: "user", Content: "x <__media__>"}},
		})
		Expect(err).To(MatchError(ContainSubstring("did not report images=1")))
	})

	It("refuses a picture when the model has no Vision pack", func() {
		s, _, seen := loadedNemochonk([]string{nemochonkGGUF, "tokenizer/tokenizer.json", "tokenizer/chat_template.jinja"}, []string{"STRATA_STUB_INFO=" + ncxInfo})
		Expect(strings.Join(seen.Args, " ")).ToNot(ContainSubstring("--vision"))
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{
			UseTokenizerTemplate: true, Tokens: 5, Images: []string{tinyPNG()},
			Messages: []*pb.Message{{Role: "user", Content: "x <__media__>"}},
		})
		Expect(err).To(MatchError(ContainSubstring("Vision pack is missing")))
	})

	It("refuses logprobs, a logit bias and sampling penalties, which the engine does not have", func() {
		s, _, _ := loadedNemochonk(nil, []string{"STRATA_STUB_INFO=" + ncxInfo})
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, Logprobs: 1, TopLogprobs: 2})
		Expect(err).To(MatchError(ContainSubstring("logprobs")))
		_, err = s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, LogitBias: `{"5": 1}`})
		Expect(err).To(MatchError(ContainSubstring("NemoChonk")))
		_, err = s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, Penalty: 1.1})
		Expect(err).To(MatchError(ContainSubstring("repetition_penalty")))
		_, err = s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, FrequencyPenalty: 0.5})
		Expect(err).To(MatchError(ContainSubstring("frequency_penalty")))
		_, err = s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, PresencePenalty: 0.5})
		Expect(err).To(MatchError(ContainSubstring("presence_penalty")))
	})

	It("accepts a neutral repetition penalty", func() {
		s, _, _ := loadedNemochonk(nil, []string{"STRATA_STUB_TOKENS=65", "STRATA_STUB_INFO=" + ncxInfo})
		_, err := s.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Tokens: 5, Penalty: 1})
		Expect(err).ToNot(HaveOccurred())
	})
})

var _ = Describe("nemochonk engine launcher", func() {
	BeforeEach(func() {
		if runtime.GOOS != "linux" {
			Skip("the launcher scripts run on Linux")
		}
	})

	It("follows the nemochonk family", func() {
		root := fakeBackend([]string{"cuda12"})
		out, err := shell(root, "strata-engine", []string{"STRATA_ENGINE_FAMILY=nemochonk"}, "--print-engine-dir")
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal(filepath.Join(root, "engines-nemochonk", "cuda12")))
	})
})
