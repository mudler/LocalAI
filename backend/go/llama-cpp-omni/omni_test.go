//go:build !windows

package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// modelDir writes the file layout of the official GGUF repository with
// empty files and returns the LLM path.
func modelDir() string {
	root := GinkgoT().TempDir()
	files := []string{
		"MiniCPM-o-5_5-Q4_K_M.gguf",
		"audio/MiniCPM-o-5_5-audio-F16.gguf",
		"vision/MiniCPM-o-5_5-vision-F16.gguf",
		"tts/MiniCPM-o-5_5-tts-F16.gguf",
		"tts/MiniCPM-o-5_5-projector-F16.gguf",
	}
	for _, f := range token2wavFiles {
		files = append(files, "token2wav-gguf/"+f)
	}
	for _, f := range files {
		p := filepath.Join(root, f)
		Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
		Expect(os.WriteFile(p, []byte("GGUF"), 0o644)).To(Succeed())
	}
	return filepath.Join(root, files[0])
}

type logLine struct {
	Kind string          `json:"kind"`
	V    json.RawMessage `json:"v"`
	Pid  int             `json:"pid"`
}

type fakeEnv struct {
	model string
	log   string
}

func newFakeEnv() *fakeEnv {
	e := &fakeEnv{model: modelDir(), log: filepath.Join(GinkgoT().TempDir(), "fake.log")}
	Expect(os.Setenv("OMNI_FAKE_LOG", e.log)).To(Succeed())
	DeferCleanup(func() {
		_ = os.Unsetenv("OMNI_FAKE_LOG")
		_ = os.Unsetenv("OMNI_FAKE_CRASH_UNIT")
		_ = os.Unsetenv("OMNI_FAKE_STARTFAIL")
	})
	return e
}

func (e *fakeEnv) lines() []logLine {
	f, err := os.Open(e.log)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var out []logLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var l logLine
		if json.Unmarshal(sc.Bytes(), &l) == nil {
			out = append(out, l)
		}
	}
	return out
}

// received returns the messages of the given type the fake got.
func (e *fakeEnv) received(typ string) []map[string]any {
	var out []map[string]any
	for _, l := range e.lines() {
		if l.Kind != "recv" {
			continue
		}
		var m map[string]any
		_ = json.Unmarshal(l.V, &m)
		if m["type"] == typ {
			out = append(out, m)
		}
	}
	return out
}

func (e *fakeEnv) load(options ...string) *Omni {
	b := NewOmni()
	Expect(b.Load(&pb.ModelOptions{ModelFile: e.model, ContextSize: 4096, NGPULayers: 99, Options: options})).To(Succeed())
	DeferCleanup(func() { _ = b.Free() })
	return b
}

func chat(text string) *pb.PredictOptions {
	return &pb.PredictOptions{Messages: []*pb.Message{{Role: "system", Content: "Be brief."}, {Role: "user", Content: text}}, Temperature: 0.6, Tokens: 64}
}

// stream runs a streamed request and returns its replies.
func stream(ctx context.Context, b *Omni, opts *pb.PredictOptions) ([]*pb.Reply, error) {
	out := make(chan *pb.Reply, 1024)
	err := b.PredictStreamRichContext(ctx, opts, out)
	close(out)
	var rs []*pb.Reply
	for r := range out {
		rs = append(rs, r)
	}
	return rs, err
}

func joinText(rs []*pb.Reply) string {
	var b strings.Builder
	for _, r := range rs {
		b.Write(r.GetMessage())
	}
	return b.String()
}

// wav16 is a 16-bit PCM WAV of a 440 Hz tone.
func wav16(rate, channels int, seconds float64) []byte {
	n := int(float64(rate) * seconds)
	data := make([]byte, n*channels*2)
	for i := range n {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
		for c := range channels {
			binary.LittleEndian.PutUint16(data[(i*channels+c)*2:], uint16(v))
		}
	}
	h := make([]byte, 44)
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+len(data)))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], uint16(channels))
	binary.LittleEndian.PutUint32(h[24:], uint32(rate))
	binary.LittleEndian.PutUint32(h[28:], uint32(rate*channels*2))
	binary.LittleEndian.PutUint16(h[32:], uint16(channels*2))
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(len(data)))
	return append(h, data...)
}

var weatherTools = `[{"type":"function","function":{"name":"get_weather","description":"Weather <now>","parameters":{"type":"object","properties":{"city":{"type":"string"},"days":{"type":"integer"}},"required":["city"]}}}]`

var _ = Describe("Load", func() {
	It("names the missing module file", func() {
		e := newFakeEnv()
		Expect(os.Remove(filepath.Join(filepath.Dir(e.model), "token2wav-gguf", "prompt_cache.gguf"))).To(Succeed())
		err := NewOmni().Load(&pb.ModelOptions{ModelFile: e.model})
		Expect(err).To(MatchError(ContainSubstring("prompt_cache.gguf")))
		Expect(e.lines()).To(BeEmpty(), "no server is started for a broken layout")
	})

	It("does not need the speech files with use_tts:false", func() {
		e := newFakeEnv()
		Expect(os.RemoveAll(filepath.Join(filepath.Dir(e.model), "token2wav-gguf"))).To(Succeed())
		Expect(os.RemoveAll(filepath.Join(filepath.Dir(e.model), "tts"))).To(Succeed())
		e.load("use_tts:false")
		inits := e.received("session.init")
		Expect(inits).To(HaveLen(1))
		Expect(inits[0]["payload"]).To(HaveKeyWithValue("use_tts", false))
	})

	It("refuses a model without the MiniCPM-o layout", func() {
		dir := GinkgoT().TempDir()
		p := filepath.Join(dir, "llama.gguf")
		Expect(os.WriteFile(p, []byte("GGUF"), 0o644)).To(Succeed())
		Expect(NewOmni().Load(&pb.ModelOptions{ModelFile: p})).To(MatchError(ContainSubstring("audio")))
		Expect(NewOmni().Load(&pb.ModelOptions{ModelFile: dir})).To(MatchError(ContainSubstring("directory")))
	})

	It("starts the server on loopback and loads the model with one session", func() {
		e := newFakeEnv()
		e.load()
		var argv []string
		for _, l := range e.lines() {
			if l.Kind == "argv" {
				Expect(json.Unmarshal(l.V, &argv)).To(Succeed())
			}
		}
		Expect(strings.Join(argv, " ")).To(And(
			ContainSubstring("-m "+e.model),
			ContainSubstring("--host 127.0.0.1"),
			ContainSubstring("-c 4096"),
			ContainSubstring("-ngl 99")))
		inits := e.received("session.init")
		Expect(inits).To(HaveLen(1))
		Expect(inits[0]["payload"]).To(HaveKeyWithValue("mode", "turn_based"))
		Expect(e.received("session.close")).To(HaveLen(1))
	})

	It("reports a server that fails to start with its output", func() {
		e := newFakeEnv()
		Expect(os.Setenv("OMNI_FAKE_STARTFAIL", "1")).To(Succeed())
		err := NewOmni().Load(&pb.ModelOptions{ModelFile: e.model})
		Expect(err).To(MatchError(ContainSubstring("failed to load model")))
	})

	It("stops the server on Free", func() {
		e := newFakeEnv()
		b := e.load()
		pid := 0
		for _, l := range e.lines() {
			if l.Kind == "argv" {
				pid = l.Pid
			}
		}
		Expect(pid).ToNot(BeZero())
		Expect(b.Free()).To(Succeed())
		Expect(syscall.Kill(pid, 0)).To(MatchError(syscall.ESRCH))
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_UNINITIALIZED))
	})
})

var _ = Describe("Server working directory", func() {
	It("runs the server where it finds the default reference voice", func() {
		dir := GinkgoT().TempDir()
		program := filepath.Join(dir, serverName)
		ref := filepath.Join(dir, refAudioRel)
		Expect(os.MkdirAll(filepath.Dir(ref), 0o755)).To(Succeed())
		Expect(os.WriteFile(ref, []byte("RIFF"), 0o644)).To(Succeed())

		Expect(serverDir(program)).To(Equal(dir))
		Expect(serverEnv(program, []string{"A=1"})).To(ContainElement("OMNI_O5_DEFAULT_REF_AUDIO=" + ref))
		Expect(serverEnv(program, []string{"OMNI_O5_DEFAULT_REF_AUDIO=/own.wav"})).To(Equal([]string{"OMNI_O5_DEFAULT_REF_AUDIO=/own.wav"}),
			"a voice the operator sets is kept")
	})

	It("falls back to the temporary directory without the voice", func() {
		program := filepath.Join(GinkgoT().TempDir(), serverName)
		Expect(serverDir(program)).To(Equal(os.TempDir()))
		Expect(serverEnv(program, []string{"A=1"})).To(Equal([]string{"A=1"}))
	})
})

var _ = Describe("Chat", func() {
	var e *fakeEnv
	var b *Omni
	BeforeEach(func() {
		e = newFakeEnv()
		b = e.load()
	})

	It("streams a text turn", func() {
		rs, err := stream(context.Background(), b, chat("hello"))
		Expect(err).ToNot(HaveOccurred())
		Expect(joinText(rs)).To(Equal("echo: hello [images=0 audios=0 samples=0 videos=0]"))
		Expect(rs[len(rs)-1].GetTokens()).To(BeNumerically(">", 0))
		for _, r := range rs {
			Expect(r.GetAudio()).To(BeEmpty())
		}

		inits := e.received("session.init")
		Expect(inits).To(HaveLen(2))
		Expect(inits[1]["payload"]).To(HaveKeyWithValue("config", HaveKeyWithValue("temperature", BeNumerically("~", 0.6, 1e-6))))
		app := e.received("input.append")
		Expect(app).To(HaveLen(1))
		in := app[0]["input"].(map[string]any)
		Expect(in).To(HaveKeyWithValue("streaming", true))
		Expect(in).To(HaveKeyWithValue("use_tts_template", false))
		Expect(in["generation"]).To(HaveKeyWithValue("max_new_tokens", BeNumerically("==", 64)))
		msgs := in["messages"].([]any)
		Expect(msgs).To(HaveLen(2))
		Expect(msgs[0]).To(HaveKeyWithValue("role", "system"))
	})

	It("returns the whole reply from Predict", func() {
		r, err := b.PredictRichContext(context.Background(), chat("hi"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(r.GetMessage())).To(HavePrefix("echo: hi"))
		Expect(r.GetChatDeltas()[0].GetContent()).To(HavePrefix("echo: hi"))
	})

	It("encodes images, audio and video for the last user message", func() {
		img := base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0jpeg"))
		opts := chat("what is this")
		opts.Images = []string{"data:image/jpeg;base64," + img}
		// 8 kHz stereo: the backend makes 16 kHz mono of it.
		opts.Audios = []string{base64.StdEncoding.EncodeToString(wav16(8000, 2, 0.5))}
		opts.Videos = []string{base64.StdEncoding.EncodeToString([]byte("mp4"))}
		rs, err := stream(context.Background(), b, opts)
		Expect(err).ToNot(HaveOccurred())
		Expect(joinText(rs)).To(ContainSubstring("[images=1 audios=1 samples=8000 videos=1]"))

		input := e.received("input.append")[0]["input"].(map[string]any)
		Expect(input).To(HaveKeyWithValue("max_slice_nums", BeNumerically("==", 1)), "images are encoded in one slice by default")
		msgs := input["messages"].([]any)
		parts := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
		Expect(parts[0]).To(HaveKeyWithValue("data", img), "the data URL prefix is stripped")
		audio, _ := base64.StdEncoding.DecodeString(parts[1].(map[string]any)["data"].(string))
		Expect(audio).To(HaveLen(8000 * 4))
		// float32 samples in [-1, 1]: the tone peaks near 8000/32768.
		peak := float32(0)
		for i := 0; i < len(audio); i += 4 {
			peak = max(peak, math.Float32frombits(binary.LittleEndian.Uint32(audio[i:])))
		}
		Expect(peak).To(BeNumerically("~", 8000.0/32768, 0.01))
	})

	It("leaves the slices to the server for text and with max_slice_nums:0", func() {
		_, err := stream(context.Background(), b, chat("hi"))
		Expect(err).ToNot(HaveOccurred())
		Expect(e.received("input.append")[0]["input"]).ToNot(HaveKey("max_slice_nums"))

		b = e.load("max_slice_nums:0")
		opts := chat("what is this")
		opts.Images = []string{base64.StdEncoding.EncodeToString([]byte("\xff\xd8jpeg"))}
		_, err = stream(context.Background(), b, opts)
		Expect(err).ToNot(HaveOccurred())
		appends := e.received("input.append")
		Expect(appends[len(appends)-1]["input"]).ToNot(HaveKey("max_slice_nums"))

		Expect(NewOmni().Load(&pb.ModelOptions{ModelFile: e.model, Options: []string{"max_slice_nums:12"}})).
			To(MatchError(ContainSubstring("max_slice_nums")))
	})

	It("refuses audio that is not WAV", func() {
		opts := chat("x")
		opts.Audios = []string{base64.StdEncoding.EncodeToString([]byte("ID3mp3data"))}
		_, err := stream(context.Background(), b, opts)
		Expect(err).To(MatchError(ContainSubstring("not a WAV")))
	})

	It("returns speech as 16-bit PCM at 24 kHz", func() {
		opts := chat("say hi")
		opts.Metadata = map[string]string{"output_modalities": "text,audio", "audio_voice": "default"}
		rs, err := stream(context.Background(), b, opts)
		Expect(err).ToNot(HaveOccurred())
		var pcm []byte
		for _, r := range rs {
			if len(r.GetAudio()) > 0 {
				Expect(r.GetAudioSampleRate()).To(BeEquivalentTo(24000))
				pcm = append(pcm, r.GetAudio()...)
			}
		}
		Expect(pcm).To(HaveLen(2 * 24000 * 2))
		// Sample 6 of the fake's 0.5-amplitude 440 Hz sine.
		want := math.Round(0.5 * math.Sin(2*math.Pi*440*6/24000) * 32767)
		Expect(float64(int16(binary.LittleEndian.Uint16(pcm[12:])))).To(BeNumerically("~", want, 1))
		Expect(e.received("input.append")[0]["input"]).To(HaveKeyWithValue("use_tts_template", true))

		r, err := b.PredictRichContext(context.Background(), opts)
		Expect(err).ToNot(HaveOccurred())
		Expect(r.GetAudio()).To(HaveLen(2 * 24000 * 2))
		Expect(r.GetAudioSampleRate()).To(BeEquivalentTo(24000))
	})

	It("parses a tool call and sends the tool result back", func() {
		opts := chat("weather in Paris?")
		opts.Tools = weatherTools
		rs, err := stream(context.Background(), b, opts)
		Expect(err).ToNot(HaveOccurred())
		Expect(joinText(rs)).ToNot(ContainSubstring("<function"), "the markup never streams out")
		var calls []*pb.ToolCallDelta
		var content strings.Builder
		for _, r := range rs {
			for _, d := range r.GetChatDeltas() {
				calls = append(calls, d.GetToolCalls()...)
				content.WriteString(d.GetContent())
			}
		}
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].GetName()).To(Equal("get_weather"))
		Expect(calls[0].GetArguments()).To(MatchJSON(`{"city":"Paris","days":3}`))
		Expect(strings.TrimSpace(content.String())).To(ContainSubstring("Let me check."))

		sys := e.received("input.append")[0]["input"].(map[string]any)["messages"].([]any)[0].(map[string]any)
		sysText := sys["content"].([]any)[0].(map[string]any)["text"].(string)
		Expect(sysText).To(HavePrefix("Be brief.\n\n" + toolPreamble + "<tools>\n"))
		Expect(sysText).To(ContainSubstring(`{"type": "function", "function": {"name": "get_weather", "description": "Weather <now>"`))

		// The second turn carries the call and its result.
		next := chat("weather in Paris?")
		next.Tools = weatherTools
		next.Messages = append(next.Messages,
			&pb.Message{Role: "assistant", Content: "Let me check.", ToolCalls: `[{"id":"call_0","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\",\"days\":3}"}}]`},
			&pb.Message{Role: "tool", ToolCallId: "call_0", Content: `{"sky":"clear"}`})
		r, err := b.PredictRichContext(context.Background(), next)
		Expect(err).ToNot(HaveOccurred())
		Expect(r.GetChatDeltas()[0].GetToolCalls()).To(BeEmpty())
		Expect(string(r.GetMessage())).To(Equal("It is sunny in Paris."))
		msgs := e.received("input.append")[1]["input"].(map[string]any)["messages"].([]any)
		text := func(i int) string {
			return msgs[i].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
		}
		Expect(text(2)).To(Equal(`Let me check.<tool_call><function name="get_weather"><param name="city">Paris</param><param name="days">3</param></function></tool_call>`))
		Expect(msgs[3]).To(HaveKeyWithValue("role", "user"))
		Expect(text(3)).To(Equal("<tool_response>\n{\"sky\":\"clear\"}\n</tool_response>"))
	})

	It("reports a session the server ends, then serves the next request", func() {
		_, err := stream(context.Background(), b, chat("fail now"))
		Expect(err).To(MatchError(ContainSubstring("prefill_failed")))
		rs, err := stream(context.Background(), b, chat("again"))
		Expect(err).ToNot(HaveOccurred())
		Expect(joinText(rs)).To(HavePrefix("echo: again"))
	})

	It("reports a server crash with its output and restarts it", func() {
		rs, err := stream(context.Background(), b, chat("crash now"))
		Expect(err).To(MatchError(ContainSubstring("segmentation fault")))
		Expect(joinText(rs)).To(Equal("partial"))
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_ERROR))

		rs, err = stream(context.Background(), b, chat("after"))
		Expect(err).ToNot(HaveOccurred())
		Expect(joinText(rs)).To(HavePrefix("echo: after"))
		starts := 0
		for _, l := range e.lines() {
			if l.Kind == "argv" {
				starts++
			}
		}
		Expect(starts).To(Equal(2))
	})

	It("stops a cancelled request through the server's close endpoint", func() {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(150*time.Millisecond, cancel)
		t0 := time.Now()
		rs, err := stream(ctx, b, chat("slow please"))
		Expect(err).To(MatchError(context.Canceled))
		Expect(time.Since(t0)).To(BeNumerically("<", 5*time.Second))
		Expect(joinText(rs)).To(ContainSubstring("tick"))
		closed := false
		for _, l := range e.lines() {
			closed = closed || l.Kind == "http_close"
		}
		Expect(closed).To(BeTrue())

		rs, err = stream(context.Background(), b, chat("next"))
		Expect(err).ToNot(HaveOccurred())
		Expect(joinText(rs)).To(HavePrefix("echo: next"))
	})

	It("runs concurrent requests one at a time", func() {
		var wg sync.WaitGroup
		errs := make([]error, 4)
		texts := make([]string, 4)
		for i := range 4 {
			wg.Go(func() {
				rs, err := stream(context.Background(), b, chat("n"+string(rune('a'+i))))
				errs[i], texts[i] = err, joinText(rs)
			})
		}
		wg.Wait()
		for i := range 4 {
			Expect(errs[i]).ToNot(HaveOccurred())
			Expect(texts[i]).To(HavePrefix("echo: n" + string(rune('a'+i))))
		}
		// Every session ended before the next began.
		open := 0
		for _, l := range e.lines() {
			var m map[string]any
			_ = json.Unmarshal(l.V, &m)
			switch {
			case l.Kind == "recv" && m["type"] == "session.init":
				open++
				Expect(open).To(Equal(1))
			case l.Kind == "session_end":
				open--
			}
		}
	})
})

// s2s drives AudioToAudioStream.
type s2s struct {
	in   chan *pb.AudioToAudioRequest
	out  chan *pb.AudioToAudioResponse
	errc chan error
	seen []*pb.AudioToAudioResponse
}

func openS2S(b *Omni, cfg *pb.AudioToAudioConfig) *s2s {
	s := &s2s{in: make(chan *pb.AudioToAudioRequest, 1024), out: make(chan *pb.AudioToAudioResponse, 4096), errc: make(chan error, 1)}
	go func() { s.errc <- b.AudioToAudioStream(s.in, s.out) }()
	s.in <- &pb.AudioToAudioRequest{Payload: &pb.AudioToAudioRequest_Config{Config: cfg}}
	DeferCleanup(func() {
		defer func() { _ = recover() }()
		close(s.in)
	})
	return s
}

// next returns the next event named ev, keeping what came before it.
func (s *s2s) next(ev string) *pb.AudioToAudioResponse {
	GinkgoHelper()
	t := time.After(10 * time.Second)
	for {
		select {
		case r, ok := <-s.out:
			Expect(ok).To(BeTrue(), "the stream ended before "+ev)
			s.seen = append(s.seen, r)
			if r.GetEvent() == ev {
				return r
			}
		case <-t:
			Fail("no " + ev + " event")
		}
	}
}

func (s *s2s) names() []string {
	var n []string
	for _, r := range s.seen {
		n = append(n, r.GetEvent())
	}
	return n
}

func (s *s2s) control(ev string, payload any) {
	var b []byte
	if payload != nil {
		b, _ = json.Marshal(payload)
	}
	s.in <- &pb.AudioToAudioRequest{Payload: &pb.AudioToAudioRequest_Control{Control: &pb.AudioToAudioControl{Event: ev, Payload: b}}}
}

// speech sends seconds of tone (loud) or silence in 20 ms frames.
func (s *s2s) speech(seconds float64, loud bool) {
	frames := int(seconds * 50)
	for f := range frames {
		pcm := make([]byte, 640)
		if loud {
			for i := range 320 {
				v := int16(10000 * math.Sin(2*math.Pi*440*float64(f*320+i)/16000))
				binary.LittleEndian.PutUint16(pcm[2*i:], uint16(v))
			}
		}
		s.in <- &pb.AudioToAudioRequest{Payload: &pb.AudioToAudioRequest_Frame{Frame: &pb.AudioToAudioFrame{Pcm: pcm}}}
	}
}

func meta(r *pb.AudioToAudioResponse) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal(r.GetMeta(), &m)
	return m
}

var _ = Describe("Realtime", func() {
	var e *fakeEnv
	var b *Omni
	BeforeEach(func() {
		e = newFakeEnv()
	})

	It("maps the model's own turns to the turn events and waits for response.create", func() {
		b = e.load()
		s := openS2S(b, &pb.AudioToAudioConfig{SystemPrompt: "Be kind.", Params: map[string]string{"turn_detection": "server_vad"}})
		created := s.next("session.created")
		Expect(meta(created)).To(And(HaveKeyWithValue("turn_detection", true), HaveKeyWithValue("output_sample_rate", BeNumerically("==", 24000))))
		init := e.received("session.init")[1]["payload"].(map[string]any)
		Expect(init).To(And(HaveKeyWithValue("mode", "full_duplex"), HaveKeyWithValue("system_prompt", "Be kind.")))

		s.speech(2, true)
		s.speech(2, false)
		started := s.next("input_audio_buffer.speech_started")
		s.next("input_audio_buffer.speech_stopped")
		committed := s.next("input_audio_buffer.committed")
		Expect(meta(committed)["item_id"]).To(Equal(meta(started)["item_id"]))
		// Nothing of the reply goes out before response.create.
		Consistently(s.out, 300*time.Millisecond).ShouldNot(Receive())

		s.control("response.create", map[string]any{"output_modalities": []string{"audio"}})
		s.seen = nil
		done := s.next("response.done")
		Expect(meta(done)).To(And(HaveKeyWithValue("status", "completed"), HaveKeyWithValue("text", "Hi there. How can I help?")))
		var pcm int
		for _, r := range s.seen {
			if r.GetEvent() == "response.audio.delta" {
				Expect(r.GetSampleRate()).To(BeEquivalentTo(24000))
				pcm += len(r.GetPcm())
			}
		}
		Expect(pcm).To(Equal(2*24000*2), "the late audio of both units is in the reply")
		Expect(s.names()).To(ContainElement("response.audio_transcript.delta"))

		units := e.received("input.append")
		Expect(len(units)).To(BeNumerically(">=", 4))
		raw, _ := base64.StdEncoding.DecodeString(units[0]["input"].(map[string]any)["audio_base64"].(string))
		Expect(raw).To(HaveLen(unitBytes*2), "one second of float32 at 16 kHz")
	})

	It("refuses chat requests while it is open", func() {
		b = e.load()
		s := openS2S(b, &pb.AudioToAudioConfig{})
		s.next("session.created")
		_, err := stream(context.Background(), b, chat("hi"))
		Expect(status.Code(err)).To(Equal(codes.FailedPrecondition))
		Expect(errors.Is(err, errDuplexOpen)).To(BeTrue())
		close(s.in)
		Eventually(s.errc, 10*time.Second).Should(Receive(BeNil()))
		_, err = stream(context.Background(), b, chat("hi"))
		Expect(err).ToNot(HaveOccurred())
	})

	It("answers a manual commit, feeding silence until the model speaks", func() {
		b = e.load()
		s := openS2S(b, &pb.AudioToAudioConfig{Params: map[string]string{"output_modalities": `["text"]`}})
		Expect(meta(s.next("session.created"))).To(HaveKeyWithValue("turn_detection", false))
		s.speech(1.5, true)
		s.control("input_audio_buffer.commit", nil)
		s.next("input_audio_buffer.committed")
		s.control("response.create", nil)
		s.seen = nil
		done := s.next("response.done")
		Expect(meta(done)).To(HaveKeyWithValue("text", "Hi there. How can I help?"))
		Expect(s.names()).To(ContainElement("response.text.delta"))
		Expect(s.names()).ToNot(ContainElement("response.audio.delta"))
		Expect(s.names()).ToNot(ContainElement("input_audio_buffer.speech_started"))
	})

	It("runs a tool call through an FC session", func() {
		b = e.load()
		s := openS2S(b, &pb.AudioToAudioConfig{SystemPrompt: "Use tools.", Tools: weatherTools, Params: map[string]string{"turn_detection": "server_vad"}})
		s.next("session.created")
		init := e.received("session.init")[1]["payload"].(map[string]any)
		Expect(init).To(And(HaveKeyWithValue("fc_duplex", true), HaveKeyWithValue("input_mode", "audio"), Not(HaveKey("system_prompt"))))
		Expect(init["system"]).To(HaveKeyWithValue("segments", ContainElement(HaveKeyWithValue("text", "Use tools."))))

		s.speech(2, true)
		s.speech(1, false)
		s.next("input_audio_buffer.committed")
		s.control("response.create", nil)
		call := s.next("response.function_call_arguments.done")
		m := meta(call)
		Expect(m).To(And(HaveKeyWithValue("name", "get_weather"), HaveKeyWithValue("call_id", "tc_1"), HaveKeyWithValue("return_call_id", true)))
		Expect(m["arguments"]).To(MatchJSON(`{"city":"Paris"}`))
		s.next("response.done")

		s.control("conversation.item.create", map[string]any{"type": "function_call_output", "call_id": "tc_1", "output": "clear sky"})
		s.control("response.create", nil)
		s.seen = nil
		done := s.next("response.done")
		Expect(meta(done)["text"]).To(Equal("Hi there. Sunny: clear sky"))
		res := e.received("input.tool_result")
		Expect(res).To(HaveLen(1))
		Expect(res[0]).To(And(HaveKeyWithValue("tool_call_id", "tc_1"), HaveKeyWithValue("content", "clear sky")))
	})

	It("cancels a reply and forces the model to listen", func() {
		b = e.load()
		s := openS2S(b, &pb.AudioToAudioConfig{Params: map[string]string{"turn_detection": "server_vad"}})
		s.next("session.created")
		s.speech(2, true)
		s.speech(1, false)
		s.next("input_audio_buffer.committed")
		s.control("response.create", nil)
		s.next("response.audio_transcript.delta")
		s.control("response.cancel", nil)
		done := s.next("response.done")
		Expect(meta(done)).To(HaveKeyWithValue("status", "cancelled"))
		Eventually(func() bool {
			for _, u := range e.received("input.append") {
				if f, _ := u["input"].(map[string]any)["force_listen"].(bool); f {
					return true
				}
			}
			return false
		}, 5*time.Second).Should(BeTrue())
		s.control("response.cancel", nil)
		Expect(meta(s.next("error"))).To(HaveKeyWithValue("type", "response_cancel_not_active"))
	})

	It("ends the stream with an error when the server crashes", func() {
		Expect(os.Setenv("OMNI_FAKE_CRASH_UNIT", "2")).To(Succeed())
		b = e.load()
		s := openS2S(b, &pb.AudioToAudioConfig{})
		s.next("session.created")
		s.speech(3, true)
		Expect(meta(s.next("error"))["message"]).To(ContainSubstring("duplex unit crashed"))
		var err error
		Eventually(s.errc, 10*time.Second).Should(Receive(&err))
		Expect(err).To(MatchError(ContainSubstring("duplex unit crashed")))
	})
})
