package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/go-audio/audio"
	"github.com/go-audio/wav"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestWhisper(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Whisper Backend Suite")
}

var (
	libLoadOnce sync.Once
	libLoadErr  error
)

// ensureLibLoaded mirrors main.go's bootstrap so a Go test can drive the
// bridge without spinning up the gRPC server. Skips the current spec when the
// shared library isn't present (e.g. running before `make backends/whisper`).
func ensureLibLoaded() {
	libLoadOnce.Do(func() {
		libName := os.Getenv("WHISPER_LIBRARY")
		if libName == "" {
			libName = "./libgowhisper-fallback.so"
		}
		if _, err := os.Stat(libName); err != nil {
			libLoadErr = err
			return
		}
		gosd, err := purego.Dlopen(libName, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			libLoadErr = err
			return
		}
		purego.RegisterLibFunc(&CppLoadModel, gosd, "load_model")
		purego.RegisterLibFunc(&CppTranscribe, gosd, "transcribe")
		purego.RegisterLibFunc(&CppGetSegmentText, gosd, "get_segment_text")
		purego.RegisterLibFunc(&CppGetSegmentStart, gosd, "get_segment_t0")
		purego.RegisterLibFunc(&CppGetSegmentEnd, gosd, "get_segment_t1")
		purego.RegisterLibFunc(&CppNTokens, gosd, "n_tokens")
		purego.RegisterLibFunc(&CppGetTokenID, gosd, "get_token_id")
		purego.RegisterLibFunc(&CppGetSegmentSpeakerTurnNext, gosd, "get_segment_speaker_turn_next")
		purego.RegisterLibFunc(&CppGetDetectedLanguage, gosd, "get_detected_language")
		purego.RegisterLibFunc(&CppSetAbort, gosd, "set_abort")
		purego.RegisterLibFunc(&CppSetNewSegmentCallback, gosd, "set_new_segment_callback")
	})
	if libLoadErr != nil {
		Skip("whisper library not loadable: " + libLoadErr.Error())
	}
}

// fixturesOrSkip returns the model + audio paths or skips the spec if either
// env var is unset. The test never runs in default CI — it requires a real
// whisper model and a long audio file (~3 minutes) on disk.
func fixturesOrSkip() (string, string) {
	modelPath := os.Getenv("WHISPER_MODEL_PATH")
	audioPath := os.Getenv("WHISPER_AUDIO_PATH")
	if modelPath == "" || audioPath == "" {
		Skip("set WHISPER_MODEL_PATH and WHISPER_AUDIO_PATH to run this spec")
	}
	return modelPath, audioPath
}

// clipSeconds is how much of the WHISPER_AUDIO_PATH clip speechAfterSilence
// repeats.
const clipSeconds = 8

// speechAfterSilence writes a 16 kHz WAV that has, for each of the silences
// (in seconds), that silence and then the start of the clip. Without a clip it
// is silence only.
func speechAfterSilence(clipPath string, silences ...int) string {
	dir := GinkgoT().TempDir()
	var clip []int
	if clipPath != "" {
		converted := filepath.Join(dir, "converted.wav")
		Expect(utils.AudioToWav(clipPath, converted)).To(Succeed())
		in, err := os.Open(converted)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = in.Close() }()
		buf, err := wav.NewDecoder(in).FullPCMBuffer()
		Expect(err).ToNot(HaveOccurred())
		clip = buf.Data[:clipSeconds*16000]
	}

	var samples []int
	for _, silence := range silences {
		samples = append(samples, make([]int, silence*16000)...)
		samples = append(samples, clip...)
	}

	path := filepath.Join(dir, "track.wav")
	out, err := os.Create(path)
	Expect(err).ToNot(HaveOccurred())
	defer func() { _ = out.Close() }()
	enc := wav.NewEncoder(out, 16000, 16, 1, 1)
	Expect(enc.Write(&audio.IntBuffer{
		Format:         &audio.Format{NumChannels: 1, SampleRate: 16000},
		Data:           samples,
		SourceBitDepth: 16,
	})).To(Succeed())
	Expect(enc.Close()).To(Succeed())
	return path
}

var _ = Describe("Whisper", func() {
	Context("AudioTranscription cancellation", func() {
		It("returns codes.Canceled and resets the abort flag for the next call", func() {
			modelPath, audioPath := fixturesOrSkip()
			ensureLibLoaded()

			w := &Whisper{}
			Expect(w.Load(&pb.ModelOptions{ModelFile: modelPath})).To(Succeed())

			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				time.Sleep(100 * time.Millisecond)
				cancel()
			}()

			start := time.Now()
			_, err := w.AudioTranscription(ctx, &pb.TranscriptRequest{
				Dst:      audioPath,
				Threads:  4,
				Language: "en",
			})
			elapsed := time.Since(start)

			Expect(err).To(HaveOccurred(), "transcription completed in %s without cancel — try a longer audio file", elapsed)
			st, ok := status.FromError(err)
			Expect(ok).To(BeTrue(), "expected gRPC status error, got %v", err)
			Expect(st.Code()).To(Equal(codes.Canceled), "expected codes.Canceled, got %v", err)
			Expect(elapsed).To(BeNumerically("<", 5*time.Second), "cancellation took %s, expected <5s", elapsed)

			// Subsequent transcription must succeed — proves g_abort reset.
			res, err := w.AudioTranscription(context.Background(), &pb.TranscriptRequest{
				Dst:      audioPath,
				Threads:  4,
				Language: "en",
			})
			Expect(err).ToNot(HaveOccurred(), "post-cancel transcription failed")
			Expect(res.Text).ToNot(BeEmpty(), "post-cancel transcription returned empty text")
		})
	})

	Context("AudioTranscriptionStream", func() {
		It("emits multiple deltas progressively for a multi-segment clip", func() {
			modelPath, audioPath := fixturesOrSkip()
			ensureLibLoaded()

			// The streaming method dispatches through the package-level
			// goNewSegmentCb. main.go normally builds it; in this test
			// process main() is never called, so build it here lazily.
			// purego.NewCallback returns a stable pointer; calling it once
			// per process is correct.
			if goNewSegmentCb == 0 {
				goNewSegmentCb = purego.NewCallback(onNewSegment)
			}

			w := &Whisper{}
			Expect(w.Load(&pb.ModelOptions{ModelFile: modelPath})).To(Succeed())

			results := make(chan *pb.TranscriptStreamResponse, 64)
			done := make(chan error, 1)
			go func() {
				done <- w.AudioTranscriptionStream(context.Background(), &pb.TranscriptRequest{
					Dst:      audioPath,
					Threads:  4,
					Language: "en",
					Stream:   true,
				}, results)
			}()

			var deltas []string
			var assembled strings.Builder
			var finalText string
			var finalSegmentCount int
			for chunk := range results {
				if d := chunk.GetDelta(); d != "" {
					deltas = append(deltas, d)
					assembled.WriteString(d)
				}
				if final := chunk.GetFinalResult(); final != nil {
					finalText = final.GetText()
					finalSegmentCount = len(final.GetSegments())
				}
			}
			Expect(<-done).ToNot(HaveOccurred())

			// The whisper-specific bar: real streaming via new_segment_callback
			// fires once per decoded segment, so a multi-segment clip MUST
			// produce >=2 delta events. A faked-streaming impl (run
			// whisper_full to completion, then walk the segment list) would
			// also pass len(deltas) >= 1, which is why the generic e2e spec
			// is not strict enough.
			Expect(len(deltas)).To(BeNumerically(">=", 2),
				"expected multiple deltas from a multi-segment clip, got %d (assembled=%q)",
				len(deltas), assembled.String())
			Expect(finalSegmentCount).To(BeNumerically(">=", 2),
				"expected final to carry multiple segments")
			Expect(assembled.String()).To(Equal(finalText),
				"concat(deltas) must equal final.Text")
		})
	})
})

var _ = Describe("vad_model", func() {
	Context("Load", func() {
		var gotVAD string
		var ret int

		BeforeEach(func() {
			gotVAD, ret = "unset", 0
			saved := CppLoadModel
			CppLoadModel = func(_ string, vadModelPath string) int {
				gotVAD = vadModelPath
				return ret
			}
			DeferCleanup(func() { CppLoadModel = saved })
		})

		load := func(options ...string) error {
			return (&Whisper{}).Load(&pb.ModelOptions{
				ModelFile: "/models/ggml-base.bin",
				ModelPath: "/models",
				Options:   options,
			})
		}

		It("leaves VAD off without the option", func() {
			Expect(load()).To(Succeed())
			Expect(gotVAD).To(BeEmpty())
		})

		It("leaves VAD off when the option is empty", func() {
			Expect(load("vad_model:")).To(Succeed())
			Expect(gotVAD).To(BeEmpty())
		})

		It("resolves a relative path against the models directory", func() {
			Expect(load("vad_model:vad/silero.bin")).To(Succeed())
			Expect(gotVAD).To(Equal(filepath.Join("/models", "vad", "silero.bin")))
		})

		It("keeps an absolute path", func() {
			abs := filepath.Join(GinkgoT().TempDir(), "silero.bin")
			Expect(load("vad_model:" + abs)).To(Succeed())
			Expect(gotVAD).To(Equal(abs))
		})

		It("names the VAD model when that is the one that fails to load", func() {
			ret = 2
			Expect(load("vad_model:silero.bin")).To(MatchError(ContainSubstring("silero.bin")))
		})
	})

	Context("AudioTranscription", func() {
		var w *Whisper
		var audioPath string

		BeforeEach(func() {
			var modelPath string
			modelPath, audioPath = fixturesOrSkip()
			vadPath := os.Getenv("WHISPER_VAD_MODEL_PATH")
			if vadPath == "" {
				Skip("set WHISPER_VAD_MODEL_PATH to run this spec")
			}
			ensureLibLoaded()

			w = &Whisper{}
			Expect(w.Load(&pb.ModelOptions{
				ModelFile: modelPath,
				Options:   []string{"vad_model:" + vadPath},
			})).To(Succeed())
		})

		It("puts every segment where its speech is in the file", func() {
			res, err := w.AudioTranscription(context.Background(), &pb.TranscriptRequest{
				Dst:     speechAfterSilence(audioPath, 10, 20, 20, 20),
				Threads: 4,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Text).ToNot(BeEmpty())
			Expect(res.Language).ToNot(BeEmpty())
			Expect(res.Duration).To(BeNumerically("==", 10+20+20+20+4*clipSeconds))

			near := func(start int) types.GomegaMatcher {
				return And(BeNumerically(">=", start-1), BeNumerically("<=", start+clipSeconds+1))
			}
			inSpeech := Or(near(10), near(38), near(66), near(94))
			for _, segment := range res.Segments {
				Expect(time.Duration(segment.Start).Seconds()).To(inSpeech, "start of %q", segment.Text)
				Expect(time.Duration(segment.End).Seconds()).To(inSpeech, "end of %q", segment.Text)
			}
			Expect(time.Duration(res.Segments[0].Start).Seconds()).To(near(10))
			Expect(time.Duration(res.Segments[len(res.Segments)-1].End).Seconds()).To(near(94))
		})

		It("returns no text and no language for a file without speech", func() {
			_, err := w.AudioTranscription(context.Background(), &pb.TranscriptRequest{Dst: audioPath, Threads: 4})
			Expect(err).ToNot(HaveOccurred())

			res, err := w.AudioTranscription(context.Background(), &pb.TranscriptRequest{
				Dst:     speechAfterSilence("", 40),
				Threads: 4,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Segments).To(BeEmpty())
			Expect(res.Text).To(BeEmpty())
			Expect(res.Language).To(BeEmpty(), "the language of the previous file leaked into this one")
			Expect(res.Duration).To(BeNumerically("==", 40))
		})

		It("fails the load when the file is not a VAD model", func() {
			modelPath, _ := fixturesOrSkip()
			err := (&Whisper{}).Load(&pb.ModelOptions{
				ModelFile: modelPath,
				Options:   []string{"vad_model:" + filepath.Join(GinkgoT().TempDir(), "missing.bin")},
			})
			Expect(err).To(MatchError(ContainSubstring("vad_model")))
		})
	})
})

var _ = Describe("resultLanguage", func() {
	detected := func() string { return "it" }

	It("returns the requested language unchanged", func() {
		Expect(resultLanguage("de", detected)).To(Equal("de"))
	})

	It("returns the detected language when none was requested", func() {
		Expect(resultLanguage("", detected)).To(Equal("it"))
	})

	It("returns the detected language when auto was requested", func() {
		Expect(resultLanguage("auto", detected)).To(Equal("it"))
	})

	It("returns empty when detection reports nothing", func() {
		Expect(resultLanguage("", func() string { return "" })).To(BeEmpty())
	})

	It("falls back to the request when the library has no detection hook", func() {
		Expect(resultLanguage("", nil)).To(BeEmpty())
	})
})
