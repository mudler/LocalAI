package main

import (
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/go-audio/wav"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ = Describe("text assembly", func() {
	It("spaces words unless they join", func() {
		var text strings.Builder
		Expect(appendText(&text, []word{{Text: "Hello,"}, {Text: "world."}})).To(Equal("Hello, world."))
		Expect(appendText(&text, []word{{Text: "Again"}})).To(Equal(" Again"))
		Expect(appendText(&text, []word{{Text: "中", Join: true}, {Text: "文", Join: true}})).To(Equal("中文"))
		Expect(text.String()).To(Equal("Hello, world. Again中文"))
	})
})

var _ = Describe("live events", func() {
	It("forwards commits and end of turn, and drops partials", func() {
		s := &liveSession{}
		resp, err := s.response(`[{"type":"partial","open":[{"text":"hi"}],"tail":[]}]`)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp).To(BeNil())

		resp, err = s.response(`[{"type":"commit","words":[{"text":"Hi.","start":0.5,"end":1}]},{"type":"eou","at":1.2,"p":0.9}]`)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.Delta).To(Equal("Hi."))
		Expect(resp.Eou).To(BeTrue())
		Expect(resp.Words).To(HaveLen(1))
		Expect(resp.Words[0].Start).To(Equal(int64(5e8)))

		resp, err = s.response(`[{"type":"eou","at":2,"p":0.2}]`)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp).To(BeNil())
	})
})

var _ = Describe("model files", func() {
	It("decompresses .gz assets and keeps others", func() {
		dir := GinkgoT().TempDir()
		plain := filepath.Join(dir, "a.tzf")
		Expect(os.WriteFile(plain, []byte("TZF"), 0o600)).To(Succeed())
		f, err := os.Create(plain + ".gz")
		Expect(err).NotTo(HaveOccurred())
		w := gzip.NewWriter(f)
		_, err = w.Write([]byte("TZF"))
		Expect(err).NotTo(HaveOccurred())
		Expect(w.Close()).To(Succeed())
		Expect(f.Close()).To(Succeed())

		for _, p := range []string{plain, plain + ".gz"} {
			Expect(readAsset(p)).To(Equal([]byte("TZF")))
		}
	})

	It("refuses models it cannot serve", func() {
		t := &TinyASR{}
		Expect(t.Load(&pb.ModelOptions{ModelFile: "/models/llama.gguf"})).To(MatchError(ContainSubstring("not a TinyASR model")))
		Expect(t.Load(&pb.ModelOptions{ModelFile: "/nowhere/x.tzf"})).To(MatchError(ContainSubstring("Silero VAD")))
		Expect(t.Load(&pb.ModelOptions{ModelFile: "/nowhere/x.tzf", Options: []string{"beam_size:0"}})).To(MatchError(ContainSubstring("beam_size")))
	})

	It("frees a model only after its last user", func() {
		freed := 0
		orig := cFree
		cFree = func(uintptr) { freed++ }
		DeferCleanup(func() { cFree = orig })

		t := &TinyASR{}
		t.swap(&model{ptr: 1})
		m, err := t.acquire()
		Expect(err).NotTo(HaveOccurred())
		Expect(t.Free()).To(Succeed())
		Expect(freed).To(Equal(0))
		_, err = t.acquire()
		Expect(status.Code(err)).To(Equal(codes.FailedPrecondition))
		m.release()
		Expect(freed).To(Equal(1))
	})
})

// These specs run the library on a real model. TINYASR_TEST_LANG must be a
// language of TINYASR_TEST_MODEL, and TINYASR_TEST_WAV speech in it.
var _ = Describe("with a model", Ordered, func() {
	var (
		t         *TinyASR
		wav, lang string
	)

	BeforeAll(func() {
		modelFile, vad := os.Getenv("TINYASR_TEST_MODEL"), os.Getenv("TINYASR_TEST_VAD")
		wav, lang = os.Getenv("TINYASR_TEST_WAV"), os.Getenv("TINYASR_TEST_LANG")
		if os.Getenv("TINYASR_LIBRARY") == "" || modelFile == "" || vad == "" || wav == "" || lang == "" {
			Skip("set TINYASR_LIBRARY and TINYASR_TEST_MODEL, _VAD, _WAV, _LANG")
		}
		t = &TinyASR{}
		Expect(t.Load(&pb.ModelOptions{ModelFile: modelFile, Threads: 2, Options: []string{"vad_model:" + vad}})).To(Succeed())
		DeferCleanup(t.Free)
	})

	transcribe := func(language string) (pb.TranscriptResult, error) {
		return t.AudioTranscription(context.Background(), &pb.TranscriptRequest{Dst: wav, Language: language})
	}

	live := func(language string, pcm []float32) (string, error) {
		in := make(chan *pb.TranscriptLiveRequest)
		out := make(chan *pb.TranscriptLiveResponse)
		done := make(chan error, 1)
		go func() { done <- t.AudioTranscriptionLive(in, out) }()
		go func() {
			defer close(in)
			in <- &pb.TranscriptLiveRequest{Payload: &pb.TranscriptLiveRequest_Config{Config: &pb.TranscriptLiveConfig{Language: language}}}
			for len(pcm) > 0 {
				n := min(len(pcm), 1600)
				in <- &pb.TranscriptLiveRequest{Payload: &pb.TranscriptLiveRequest_Audio{Audio: &pb.TranscriptLiveAudio{Pcm: pcm[:n]}}}
				pcm = pcm[n:]
			}
		}()
		var delta, final string
		for r := range out {
			delta += r.Delta
			if r.FinalResult != nil {
				final = r.FinalResult.Text
			}
		}
		// Unblock the sender if the session refused the config.
		go func() {
			for range in {
			}
		}()
		err := <-done
		if err == nil {
			Expect(delta).To(Equal(final))
		}
		return final, err
	}

	It("transcribes a file with word timestamps", func() {
		res, err := transcribe(lang)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Text).NotTo(BeEmpty())
		Expect(res.Duration).To(BeNumerically(">", 0))
		var last int64
		for _, s := range res.Segments {
			for _, w := range s.Words {
				Expect(w.Start).To(BeNumerically(">=", last))
				Expect(w.End).To(BeNumerically(">=", w.Start))
				last = w.Start
			}
		}
		Expect(last).To(BeNumerically(">", 0))
	})

	It("streams deltas that add up to the final text", func() {
		results := make(chan *pb.TranscriptStreamResponse)
		done := make(chan error, 1)
		go func() {
			done <- t.AudioTranscriptionStream(context.Background(), &pb.TranscriptRequest{Dst: wav, Language: lang}, results)
		}()
		var delta string
		var final *pb.TranscriptResult
		for r := range results {
			delta += r.Delta
			if r.FinalResult != nil {
				final = r.FinalResult
			}
		}
		Expect(<-done).NotTo(HaveOccurred())
		Expect(final).NotTo(BeNil())
		Expect(delta).To(Equal(final.Text))
	})

	It("rejects a missing, unknown or multiple language", func() {
		for _, bad := range []string{"", "xx", lang + "," + lang} {
			_, err := transcribe(bad)
			Expect(status.Code(err)).To(Equal(codes.InvalidArgument), "language %q: %v", bad, err)
			_, err = live(bad, nil)
			Expect(status.Code(err)).To(Equal(codes.InvalidArgument), "live language %q: %v", bad, err)
		}
	})

	It("stops when the request is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := t.AudioTranscription(ctx, &pb.TranscriptRequest{Dst: wav, Language: lang})
		Expect(status.Code(err)).To(Equal(codes.Canceled))
	})

	It("serves concurrent file and live requests", func() {
		want, err := transcribe(lang)
		Expect(err).NotTo(HaveOccurred())
		pcm := readPCM(wav)
		wantLive, err := live(lang, pcm)
		Expect(err).NotTo(HaveOccurred())
		Expect(wantLive).NotTo(BeEmpty())

		var wg sync.WaitGroup
		for range 4 {
			wg.Add(2)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				got, err := transcribe(lang)
				Expect(err).NotTo(HaveOccurred())
				Expect(got.Text).To(Equal(want.Text))
			}()
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				got, err := live(lang, pcm)
				Expect(err).NotTo(HaveOccurred())
				Expect(got).NotTo(BeEmpty())
			}()
		}
		wg.Wait()
	})

	It("survives Free while a live session is open", func() {
		in := make(chan *pb.TranscriptLiveRequest)
		out := make(chan *pb.TranscriptLiveResponse, 64)
		done := make(chan error, 1)
		go func() { done <- t.AudioTranscriptionLive(in, out) }()
		in <- &pb.TranscriptLiveRequest{Payload: &pb.TranscriptLiveRequest_Config{Config: &pb.TranscriptLiveConfig{Language: lang}}}
		Expect((<-out).Ready).To(BeTrue())
		Expect(t.Free()).To(Succeed())
		in <- &pb.TranscriptLiveRequest{Payload: &pb.TranscriptLiveRequest_Audio{Audio: &pb.TranscriptLiveAudio{Pcm: readPCM(wav)}}}
		close(in)
		for range out {
		}
		Expect(<-done).NotTo(HaveOccurred())
		_, err := transcribe(lang)
		Expect(status.Code(err)).To(Equal(codes.FailedPrecondition))
	})
})

// readPCM converts the audio as a transcription request does and returns it as
// float samples.
func readPCM(path string) []float32 {
	converted := filepath.Join(GinkgoT().TempDir(), "pcm.wav")
	Expect(utils.AudioToWav(path, converted)).To(Succeed())
	f, err := os.Open(converted)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = f.Close() }()
	buf, err := wav.NewDecoder(f).FullPCMBuffer()
	Expect(err).NotTo(HaveOccurred())
	pcm := make([]float32, len(buf.Data))
	for i, v := range buf.Data {
		pcm[i] = float32(v) / 32768
	}
	return pcm
}
