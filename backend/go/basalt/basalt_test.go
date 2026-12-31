package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

func TestBasalt(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "basalt backend")
}

// stubEngine is e2e/stub_engine.py, which needs python3 and nothing else.
func stubEngine() string {
	if _, err := exec.LookPath("python3"); err != nil {
		Skip("python3 is not installed")
	}
	p, err := filepath.Abs("e2e/stub_engine.py")
	Expect(err).ToNot(HaveOccurred())
	Expect(os.Chmod(p, 0o755)).To(Succeed()) // #nosec G302 -- the test's own script must be executable
	return p
}

// fakeHelper stands in for basalt_helper.py with the stub engine's byte
// vocabulary: ids 0..255 are bytes, 258 ends the reply.
type fakeHelper struct {
	mu       sync.Mutex
	started  map[string]string
	slots    int
	lastReq  map[string]any
	sessions map[int]bool
	next     int
}

func (f *fakeHelper) Start(info map[string]string, ctxLen, slots int, grammar bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started, f.slots, f.sessions = info, slots, map[int]bool{}
	return nil
}

func (f *fakeHelper) Encode(text string, special bool) ([]int, error) {
	ids := make([]int, len(text))
	for i := range len(text) {
		ids[i] = int(text[i])
	}
	return ids, nil
}

func (f *fakeHelper) Prompt(req map[string]any, raw bool) (preparedPrompt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastReq = req
	text, _ := req["prompt"].(string)
	if !raw {
		b, _ := json.Marshal(req["messages"])
		text = string(b)
	}
	if strings.Contains(text, "toolong") {
		return preparedPrompt{}, &badRequest{msg: "the prompt does not fit the context"}
	}
	ids, _ := f.Encode(text, true)
	f.next++
	f.sessions[f.next] = true
	maxNew := 64
	if n, ok := req["max_tokens"].(int); ok {
		maxNew = n
	}
	keys := "temperature=0.5"
	if k, ok := req["top_logprobs"].(int); ok {
		keys += " logprobs=" + strconv.Itoa(k)
	}
	return preparedPrompt{Session: f.next, IDs: ids, MaxNew: maxNew, Keys: keys}, nil
}

func (f *fakeHelper) Feed(sid int, ids []int) ([]parseEvent, bool, error) {
	var evs []parseEvent
	for _, id := range ids {
		if id == 258 {
			return evs, true, nil
		}
		if id < 256 {
			evs = append(evs, parseEvent{Kind: "content", Text: string(rune(id))})
		}
	}
	return evs, false, nil
}

func (f *fakeHelper) Finish(sid int, reason string) ([]parseEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, sid)
	return nil, nil
}

func (f *fakeHelper) Drop(sid int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, sid)
}

func (f *fakeHelper) TokenBytes(id int) ([]byte, bool) {
	if id < 0 || id >= 264 {
		return nil, false
	}
	if id < 256 {
		return []byte{byte(id)}, true
	}
	return []byte("<ctl>"), true
}

func (f *fakeHelper) Close() error { return nil }

func (f *fakeHelper) open() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sessions)
}

// writeModel writes a file that passes the model check (the magic only).
func writeModel(dir string) string {
	p := filepath.Join(dir, "m.basalt")
	Expect(os.WriteFile(p, []byte(basaltMagic+"\x00\x00\x00\x00"), 0o600)).To(Succeed())
	return p
}

func loadFake(slots string, extra ...string) (*Basalt, *fakeHelper) {
	eng := stubEngine()
	dir := GinkgoT().TempDir()
	model := writeModel(dir)
	fh := &fakeHelper{}
	b := NewBasalt()
	b.newHelper = func(python, root, m string, c loadConfig) (promptHelper, error) {
		Expect(m).To(Equal(model))
		return fh, nil
	}
	opts := append([]string{"engine_path:" + eng, "basalt_root:" + dir}, extra...)
	if slots != "" {
		opts = append(opts, "slots:"+slots)
	}
	Expect(b.Load(&pb.ModelOptions{ModelFile: model, ContextSize: 4096, Options: opts})).To(Succeed())
	DeferCleanup(func() { _ = b.Free() })
	return b, fh
}

var _ = Describe("options", func() {
	var dir, eng, model string
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		eng = filepath.Join(dir, "basalt")
		Expect(os.WriteFile(eng, []byte("#!/bin/sh\n"), 0o700)).To(Succeed()) // #nosec G306 -- a test executable
		model = writeModel(dir)
	})
	load := func(o ...string) (loadConfig, error) {
		return parseLoad(&pb.ModelOptions{ModelFile: model, ContextSize: 8192, MainGPU: "1", CacheTypeKey: "q8_0",
			Options: append([]string{"engine_path:" + eng, "basalt_root:" + dir}, o...)})
	}

	It("maps the model options to the engine flags", func() {
		c, err := load("spec:4", "drafter:mtp", "slots:8", "grammar:on", "engine_args:--kv-pool 300k", "env:A=1")
		Expect(err).ToNot(HaveOccurred())
		Expect(c.engineArgs()).To(Equal([]string{"--model", model, "--max-context", "8192", "--gpu", "1", "--kv", "int8",
			"--spec", "4", "--drafter", "mtp", "--max-running", "8", "--grammar", "on", "--kv-pool", "300k"}))
		Expect(c.env).To(ContainElement("A=1"))
		Expect(c.engineConfig().Batch).To(BeTrue())
	})

	It("runs one slot without the batch protocol", func() {
		c, err := load()
		Expect(err).ToNot(HaveOccurred())
		Expect(c.engineArgs()).ToNot(ContainElement("--max-running"))
		Expect(c.engineConfig().Batch).To(BeFalse())
	})

	It("passes a Basalt KV type through", func() {
		c, err := load("kv:nvfp4")
		Expect(err).ToNot(HaveOccurred())
		Expect(c.kv).To(Equal("nvfp4"))
	})

	It("refuses what it cannot serve", func() {
		_, err := load("slots:65")
		Expect(err).To(MatchError(ContainSubstring("between 1 and 64")))
		_, err = load("spec:x")
		Expect(err).To(MatchError(ContainSubstring("spec")))
		_, err = load("grammar:maybe")
		Expect(err).To(MatchError(ContainSubstring("grammar")))
		_, err = load("vision:dynamic")
		Expect(err).To(MatchError(ContainSubstring("vision")))
		_, err = load("ready_timeout:-1s")
		Expect(err).To(MatchError(ContainSubstring("ready_timeout")))

		gguf := filepath.Join(dir, "m.gguf")
		Expect(os.WriteFile(gguf, []byte("GGUF...."), 0o600)).To(Succeed())
		_, err = parseLoad(&pb.ModelOptions{ModelFile: gguf, Options: []string{"engine_path:" + eng, "basalt_root:" + dir}})
		Expect(err).To(MatchError(ContainSubstring("not a Basalt model file")))

		_, err = parseLoad(&pb.ModelOptions{ModelFile: model, Options: []string{"engine_path:relative", "basalt_root:" + dir}})
		Expect(err).To(MatchError(ContainSubstring("absolute path")))
		GinkgoT().Setenv("BASALT_ROOT", "")
		_, err = parseLoad(&pb.ModelOptions{ModelFile: model, Options: []string{"engine_path:" + eng}})
		Expect(err).To(MatchError(ContainSubstring("basalt_root")))
	})
})

var _ = Describe("requests", func() {
	It("writes GEN and BGEN lines", func() {
		r := genRequest{MaxNew: 9, Keys: "temperature=0.5 logprobs=2", IDs: []int{1, 2, 3}, Logprobs: true}
		Expect(r.Line()).To(Equal("GEN 9 temperature=0.5 logprobs=2 1,2,3"))
		Expect(r.SlotLine(3)).To(Equal("BGEN 3 9 temperature=0.5 logprobs=2 1,2,3"))
		Expect(genRequest{MaxNew: 1, IDs: []int{7}}.Line()).To(Equal("GEN 1 7"))
	})

	It("reads DONE lines", func() {
		r := parseDone("DONE 5 30 1.5 22.5 stop 3 4 12 0 0")
		Expect(r.Produced).To(Equal(5))
		Expect(r.PromptTokens).To(Equal(30))
		Expect(r.PromptMS).To(Equal(1.5))
		Expect(r.DecodeMS).To(Equal(22.5))
		Expect(r.Finish).To(Equal("stop"))
		Expect(r.Resumed).To(Equal(12))
	})

	It("turns the proto request into Basalt's OpenAI fields", func() {
		opts := &pb.PredictOptions{
			Messages: []*pb.Message{{Role: "user", Content: "hi"},
				{Role: "assistant", ToolCalls: `[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]`},
				{Role: "tool", Content: "42", ToolCallId: "c1"}},
			Tools:       `[{"type":"function","function":{"name":"f"}}]`,
			ToolChoice:  `"required"`,
			Metadata:    map[string]string{"enable_thinking": "false", "reasoning_effort": "low"},
			Temperature: 0.7, TopP: 0.9, TopK: 20, MinP: 0.05, Penalty: 1.1, Repeat: 32, Seed: 7, Tokens: 100,
			StopPrompts: []string{"", "END"}, Logprobs: 1, TopLogprobs: 3, LogitBias: `{"5":-100}`,
		}
		req, err := chatRequest(opts)
		Expect(err).ToNot(HaveOccurred())
		Expect(addSampling(req, opts)).To(Succeed())
		Expect(req["tool_choice"]).To(Equal("required"))
		Expect(req["chat_template_kwargs"]).To(Equal(map[string]any{"enable_thinking": false}))
		Expect(req["reasoning_effort"]).To(Equal("low"))
		msgs := req["messages"].([]map[string]any)
		Expect(msgs).To(HaveLen(3))
		Expect(msgs[1]["tool_calls"]).To(HaveLen(1))
		Expect(msgs[2]["tool_call_id"]).To(Equal("c1"))
		Expect(req["temperature"]).To(BeNumerically("~", 0.7, 1e-6))
		Expect(req["top_k"]).To(Equal(20))
		Expect(req["repetition_penalty"]).To(BeNumerically("~", 1.1, 1e-6))
		Expect(req["penalty_last_n"]).To(Equal(32))
		Expect(req["max_tokens"]).To(Equal(100))
		Expect(req["stop"]).To(Equal([]string{"END"}))
		Expect(req["top_logprobs"]).To(Equal(3))
		Expect(req["logit_bias"]).To(Equal(map[string]float64{"5": -100}))

		Expect(addSampling(map[string]any{}, &pb.PredictOptions{LogitBias: `{"x":1}`})).To(MatchError(ContainSubstring("not a token id")))
		_, err = chatRequest(&pb.PredictOptions{Tools: "{"})
		Expect(err).To(MatchError(ContainSubstring("tools is not valid JSON")))
	})
})

var _ = Describe("the backend with the stub engine", func() {
	It("predicts, streams and reports usage", func() {
		b, fh := loadFake("")
		Expect(fh.started).To(HaveKeyWithValue("logit_bias", "264"))
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "hello", Tokens: 20, Logprobs: 1, TopLogprobs: 2})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.GetMessage())).To(Equal("Paris is the capital"))
		Expect(r.GetTokens()).To(Equal(int32(20)))
		Expect(r.GetPromptTokens()).To(Equal(int32(5)))
		var lp struct {
			Content []logprobEntry `json:"content"`
		}
		Expect(json.Unmarshal(r.GetLogprobs(), &lp)).To(Succeed())
		Expect(lp.Content).To(HaveLen(20))
		Expect(lp.Content[0].Token).To(Equal("P"))
		Expect(lp.Content[0].TopLogprobs).To(HaveLen(2))

		out := make(chan *pb.Reply, 200)
		Expect(b.PredictStreamRichContext(context.Background(), &pb.PredictOptions{Prompt: "hello"}, out)).To(Succeed())
		close(out)
		var text string
		var last *pb.Reply
		for r := range out {
			text += string(r.GetMessage())
			last = r
		}
		Expect(text).To(Equal("Paris is the capital of France and its largest city."))
		Expect(last.GetTokens()).To(BeNumerically(">", 0))
		Expect(fh.open()).To(BeZero())

		st, err := b.Status()
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(pb.StatusResponse_READY))
	})

	It("cuts the raw text at a stop string and stops the engine", func() {
		b, _ := loadFake("")
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "hello", StopPrompts: []string{"capital"}})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.GetMessage())).To(Equal("Paris is the "))
		r, err = b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "again"})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.GetMessage())).To(HavePrefix("Paris"))
	})

	It("returns request errors and keeps serving", func() {
		b, fh := loadFake("2")
		_, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "toolong"})
		Expect(err).To(MatchError("basalt: the prompt does not fit the context"))
		_, err = b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: strings.Repeat("x", 5000)})
		Expect(err).To(MatchError(ContainSubstring("exceeds the available context size: the engine refused it: context_overflow")))
		_, err = b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Grammar: "root ::= \"a\""})
		Expect(err).To(MatchError(ContainSubstring("GBNF")))
		_, err = b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "x", Images: []string{"aGk="}})
		Expect(err).To(MatchError(ContainSubstring("image")))
		_, err = b.Embeddings(&pb.PredictOptions{})
		Expect(err).To(MatchError(ContainSubstring("embeddings are not supported")))
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "ok"})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.GetMessage()).ToNot(BeEmpty())
		Expect(fh.open()).To(BeZero())
	})

	It("runs requests in slots at the same time", func() {
		b, fh := loadFake("3")
		Expect(fh.slots).To(Equal(3))
		var wg sync.WaitGroup
		msgs := make([]string, 6)
		for i := range msgs {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "q", Logprobs: 1, TopLogprobs: 1})
				Expect(err).ToNot(HaveOccurred())
				msgs[i] = string(r.GetMessage())
			}()
		}
		wg.Wait()
		for _, m := range msgs {
			Expect(m).To(Equal("Paris is the capital of France and its largest city."))
		}
	})

	It("stops a cancelled request in its slot", func() {
		b, fh := loadFake("2")
		ctx, cancel := context.WithCancel(context.Background())
		n := 0
		out := make(chan *pb.Reply, 200)
		go func() {
			for range out {
				n++
				if n == 3 {
					cancel()
				}
			}
		}()
		err := b.PredictStreamRichContext(ctx, &pb.PredictOptions{Prompt: "q"}, out)
		Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		Eventually(fh.open).Should(BeZero())
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "q"})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.GetMessage()).ToNot(BeEmpty())
	})

	It("tokenizes and detokenizes", func() {
		b, _ := loadFake("")
		t, err := b.TokenizeString(&pb.PredictOptions{Prompt: "abc"})
		Expect(err).ToNot(HaveOccurred())
		Expect(t.Tokens).To(Equal([]int32{97, 98, 99}))
		d, err := b.Detokenize(&pb.DetokenizeRequest{Tokens: []int32{104, 105}})
		Expect(err).ToNot(HaveOccurred())
		Expect(d.Content).To(Equal("hi"))
		_, err = b.Detokenize(&pb.DetokenizeRequest{Tokens: []int32{9999}})
		Expect(err).To(MatchError(ContainSubstring("outside the vocabulary")))
	})

	It("starts a dead engine again", func() {
		b, _ := loadFake("")
		eng, _, err := b.state()
		Expect(err).ToNot(HaveOccurred())
		eng.Kill()
		Eventually(eng.Alive).Should(BeFalse())
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "q"})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.GetMessage()).ToNot(BeEmpty())
	})

	It("reports no model before Load and after Free", func() {
		b := NewBasalt()
		_, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "q"})
		Expect(err).To(HaveOccurred())
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_UNINITIALIZED))
	})
})

// The real helper needs a Basalt tree and a Python with its dependencies:
// BASALT_ROOT and BASALT_TEST_PYTHON (make test sets them when they are there).
var _ = Describe("the backend with Basalt's own helper", func() {
	var b *Basalt
	BeforeEach(func() {
		root, py := os.Getenv("BASALT_ROOT"), os.Getenv("BASALT_TEST_PYTHON")
		if root == "" || py == "" {
			Skip("BASALT_ROOT and BASALT_TEST_PYTHON are not set")
		}
		eng := stubEngine()
		model := filepath.Join(GinkgoT().TempDir(), "e2e.basalt")
		cmd := exec.Command(py, "e2e/make_pack.py", root, model) // #nosec G204 -- test helper with test paths
		cmd.Stderr = GinkgoWriter
		Expect(cmd.Run()).To(Succeed())
		b = NewBasalt()
		Expect(b.Load(&pb.ModelOptions{ModelFile: model, ContextSize: 4096,
			Options: []string{"engine_path:" + eng, "basalt_root:" + root, "python:" + py, "slots:2"}})).To(Succeed())
		DeferCleanup(func() { _ = b.Free() })
	})

	weather := `[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object","properties":{"location":{"type":"string"}}}}}]`

	It("reads the thinking and the tool call of a chat reply", func() {
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{
			Messages:             []*pb.Message{{Role: "user", Content: "Weather in Paris?"}},
			Tools:                weather,
			UseTokenizerTemplate: true,
			Tokens:               200,
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.GetChatDeltas()).To(HaveLen(1))
		d := r.GetChatDeltas()[0]
		Expect(d.GetReasoningContent()).To(ContainSubstring("Let me think."))
		Expect(d.GetToolCalls()).To(HaveLen(1))
		Expect(d.GetToolCalls()[0].GetName()).To(Equal("get_weather"))
		Expect(d.GetToolCalls()[0].GetArguments()).To(MatchJSON(`{"location":"Paris, France"}`))
	})

	It("streams content without the reasoning in Message", func() {
		out := make(chan *pb.Reply, 500)
		Expect(b.PredictStreamRichContext(context.Background(), &pb.PredictOptions{
			Messages:             []*pb.Message{{Role: "user", Content: "Capital of France?"}},
			UseTokenizerTemplate: true,
		}, out)).To(Succeed())
		close(out)
		var msg, reasoning string
		for r := range out {
			msg += string(r.GetMessage())
			for _, d := range r.GetChatDeltas() {
				reasoning += d.GetReasoningContent()
			}
		}
		Expect(reasoning).To(ContainSubstring("Let me think."))
		Expect(msg).To(ContainSubstring("Paris is the capital of France and its largest city."))
		Expect(msg).ToNot(ContainSubstring("think"))
	})

	It("refuses a logit_bias the engine cannot apply beside other slots, as Basalt's server does", func() {
		_, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: "hello", LogitBias: `{"1":-100}`})
		Expect(err).To(MatchError(ContainSubstring("logit_bias: not supported beside other slots")))
	})

	It("tokenizes a chat with the template", func() {
		t, err := b.TokenizeString(&pb.PredictOptions{
			Messages: []*pb.Message{{Role: "user", Content: "hi"}}, UseTokenizerTemplate: true})
		Expect(err).ToNot(HaveOccurred())
		Expect(t.Tokens[0]).To(Equal(int32(257))) // <|im_start|>
	})

	It("refuses a prompt that does not fit before the engine sees it", func() {
		_, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{Prompt: strings.Repeat("overflow ", 600)})
		Expect(err).To(MatchError(MatchRegexp(`^basalt: request \(5400 tokens\) exceeds the available context size \(4096 tokens\)`)))
	})

	It("passes sampling and logprobs as Basalt's server does", func() {
		r, err := b.PredictRichContext(context.Background(), &pb.PredictOptions{
			Prompt: "hello", Tokens: 8, Temperature: 0.5, TopK: 40, Logprobs: 1, TopLogprobs: 1})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.GetMessage())).To(Equal("Paris is"))
		Expect(r.GetLogprobs()).ToNot(BeEmpty())
	})
})
