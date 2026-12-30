package openai

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("chat audio output", func() {
	var origInference modelInferenceFunc
	BeforeEach(func() { origInference = backend.ModelInferenceFunc })
	AfterEach(func() { backend.ModelInferenceFunc = origInference })

	pcm := []byte{1, 0, 2, 0, 3, 0, 4, 0}

	// fakeBackend answers "hello there" and, when asked for it, PCM audio.
	// The stream sends the text and the audio in two slices each.
	fakeBackend := func(seen *map[string]string) {
		backend.ModelInferenceFunc = func(
			ctx context.Context, s string, messages schema.Messages,
			images, videos, audios []string,
			loader *model.ModelLoader, c *config.ModelConfig, cl *config.ModelConfigLoader,
			o *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool,
			tools, toolChoice string,
			logprobs, topLogprobs *int,
			logitBias map[string]float64,
			metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			if seen != nil {
				*seen = metadata
			}
			withAudio := metadata["output_modalities"] == "text,audio"
			return func() (backend.LLMResponse, error) {
				resp := backend.LLMResponse{Response: "hello there", Usage: backend.TokenUsage{Prompt: 3, Completion: 2}}
				if withAudio {
					resp.Audio = pcm
					resp.AudioSampleRate = 16000
				}
				if tokenCallback != nil {
					tokenCallback("hello", backend.TokenUsage{Audio: pcm[:4], AudioSampleRate: 16000})
					tokenCallback(" there", backend.TokenUsage{Audio: pcm[4:], AudioSampleRate: 16000})
					tokenCallback("", backend.TokenUsage{Completion: 2})
				}
				return resp, nil
			}, nil
		}
	}

	audioCfg := func(modalities ...string) *config.ModelConfig {
		return &config.ModelConfig{Name: "omni", Backend: "stub", KnownOutputModalities: modalities}
	}

	serve := func(cfg *config.ModelConfig, body string) (*httptest.ResponseRecorder, error) {
		var input schema.OpenAIRequest
		Expect(json.Unmarshal([]byte(body), &input)).To(Succeed())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		input.Model = "omni"
		input.Messages = userMessages("hi")
		input.Context = ctx
		input.Cancel = cancel

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		err := ChatEndpoint(nil, nil, templates.NewEvaluator(GinkgoT().TempDir()), config.NewApplicationConfig(), nil, nil, nil, nil)(c)
		return rec, err
	}

	httpStatus := func(err error) int {
		var he *echo.HTTPError
		Expect(err).To(HaveOccurred())
		Expect(err).To(BeAssignableToTypeOf(he))
		return err.(*echo.HTTPError).Code
	}

	Describe("non-streaming", func() {
		It("returns WAV audio with its transcript next to the text", func() {
			var meta map[string]string
			fakeBackend(&meta)
			rec, err := serve(audioCfg("text", "audio"), `{"modalities":["text","audio"],"audio":{"voice":"alloy","format":"wav"}}`)
			Expect(err).ToNot(HaveOccurred())
			Expect(meta).To(HaveKeyWithValue("audio_voice", "alloy"))

			var resp schema.OpenAIResponse
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			Expect(resp.Choices).To(HaveLen(1))
			msg := resp.Choices[0].Message
			Expect(messageContentText(msg)).To(Equal("hello there"))
			Expect(msg.Audio).ToNot(BeNil())
			Expect(msg.Audio.ID).ToNot(BeEmpty())
			Expect(msg.Audio.Transcript).To(Equal("hello there"))
			Expect(msg.Audio.ExpiresAt).To(BeNumerically(">", 0))
			Expect(msg.Audio.SampleRate).To(Equal(16000))

			wav, err := base64.StdEncoding.DecodeString(msg.Audio.Data)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(wav[0:4])).To(Equal("RIFF"))
			Expect(string(wav[8:12])).To(Equal("WAVE"))
			Expect(binary.LittleEndian.Uint32(wav[24:28])).To(Equal(uint32(16000)))
			Expect(wav[44:]).To(Equal(pcm))
		})

		It("returns raw PCM for pcm16 and defaults to 24000 Hz when the backend gives no rate", func() {
			fakeBackend(nil)
			rec, err := serve(audioCfg("audio"), `{"modalities":["audio"],"audio":{"format":"pcm16"}}`)
			Expect(err).ToNot(HaveOccurred())
			var resp schema.OpenAIResponse
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			raw, err := base64.StdEncoding.DecodeString(resp.Choices[0].Message.Audio.Data)
			Expect(err).ToNot(HaveOccurred())
			Expect(raw).To(Equal(pcm))
			Expect(clipRate(0)).To(Equal(24000))
		})

		It("omits audio when the backend returned none", func() {
			fakeBackend(nil)
			backend.ModelInferenceFunc = func(
				ctx context.Context, s string, messages schema.Messages, images, videos, audios []string,
				loader *model.ModelLoader, c *config.ModelConfig, cl *config.ModelConfigLoader, o *config.ApplicationConfig,
				tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
				logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
			) (func() (backend.LLMResponse, error), error) {
				return func() (backend.LLMResponse, error) { return backend.LLMResponse{Response: "text only"}, nil }, nil
			}
			rec, err := serve(audioCfg("audio"), `{"modalities":["text","audio"]}`)
			Expect(err).ToNot(HaveOccurred())
			Expect(rec.Body.String()).ToNot(ContainSubstring(`"audio"`))
		})
	})

	Describe("validation", func() {
		BeforeEach(func() { fakeBackend(nil) })

		It("rejects audio on a model that does not declare it", func() {
			_, err := serve(audioCfg("text"), `{"modalities":["text","audio"]}`)
			Expect(httpStatus(err)).To(Equal(http.StatusBadRequest))
			Expect(err.(*echo.HTTPError).Message).To(ContainSubstring("known_output_modalities"))
		})

		It("rejects audio on a model with no declared modalities", func() {
			_, err := serve(audioCfg(), `{"modalities":["audio"]}`)
			Expect(httpStatus(err)).To(Equal(http.StatusBadRequest))
		})

		It("rejects an unknown audio format", func() {
			_, err := serve(audioCfg("audio"), `{"modalities":["audio"],"audio":{"format":"mp3"}}`)
			Expect(httpStatus(err)).To(Equal(http.StatusBadRequest))
			Expect(err.(*echo.HTTPError).Message).To(ContainSubstring(`"mp3"`))
		})

		It("rejects an unknown modality", func() {
			_, err := serve(audioCfg("audio"), `{"modalities":["text","image"]}`)
			Expect(httpStatus(err)).To(Equal(http.StatusBadRequest))
		})

		It("rejects audio options without the audio modality", func() {
			_, err := serve(audioCfg("audio"), `{"modalities":["text"],"audio":{"voice":"x"}}`)
			Expect(httpStatus(err)).To(Equal(http.StatusBadRequest))
		})

		It("rejects wav on a streaming request", func() {
			_, err := serve(audioCfg("audio"), `{"stream":true,"modalities":["audio"],"audio":{"format":"wav"}}`)
			Expect(httpStatus(err)).To(Equal(http.StatusBadRequest))
		})

		It("accepts text-only modalities on a model without audio", func() {
			rec, err := serve(audioCfg(), `{"modalities":["text"]}`)
			Expect(err).ToNot(HaveOccurred())
			Expect(rec.Code).To(Equal(http.StatusOK))
		})
	})

	Describe("streaming", func() {
		type chunk struct {
			Choices []struct {
				Delta schema.Message `json:"delta"`
			} `json:"choices"`
		}
		chunks := func(body string) []chunk {
			var out []chunk
			for _, line := range strings.Split(body, "\n") {
				payload, ok := strings.CutPrefix(line, "data: ")
				if !ok || payload == "[DONE]" {
					continue
				}
				var c chunk
				Expect(json.Unmarshal([]byte(payload), &c)).To(Succeed())
				out = append(out, c)
			}
			return out
		}

		It("sends audio deltas with the transcript piece next to the text deltas", func() {
			fakeBackend(nil)
			rec, err := serve(audioCfg("text", "audio"), `{"stream":true,"modalities":["text","audio"]}`)
			Expect(err).ToNot(HaveOccurred())

			var audio []byte
			var transcript, text string
			ids := map[string]bool{}
			for _, c := range chunks(rec.Body.String()) {
				if len(c.Choices) == 0 {
					continue
				}
				d := c.Choices[0].Delta
				text += messageContentText(&d)
				if d.Audio != nil {
					raw, err := base64.StdEncoding.DecodeString(d.Audio.Data)
					Expect(err).ToNot(HaveOccurred())
					audio = append(audio, raw...)
					transcript += d.Audio.Transcript
					ids[d.Audio.ID] = true
					Expect(d.Audio.SampleRate).To(Equal(16000))
				}
			}
			Expect(audio).To(Equal(pcm))
			Expect(transcript).To(Equal("hello there"))
			Expect(text).To(Equal("hello there"))
			Expect(ids).To(HaveLen(1))
		})
	})

	Describe("text-only requests", func() {
		stamp := regexp.MustCompile(`"(id|created)":("[^"]*"|[0-9]+)`)
		normalize := func(s string) string { return stamp.ReplaceAllString(s, `"$1":"x"`) }

		It("answers the same bytes with and without modalities:[text], stream and not", func() {
			fakeBackend(nil)
			for _, stream := range []string{"false", "true"} {
				base, err := serve(audioCfg(), `{"stream":`+stream+`}`)
				Expect(err).ToNot(HaveOccurred())
				text, err := serve(audioCfg(), `{"stream":`+stream+`,"modalities":["text"]}`)
				Expect(err).ToNot(HaveOccurred())
				Expect(normalize(text.Body.String())).To(Equal(normalize(base.Body.String())))
				Expect(base.Body.String()).ToNot(ContainSubstring(`"audio"`))
			}
		})

		It("does not touch the request metadata", func() {
			var meta map[string]string
			fakeBackend(&meta)
			_, err := serve(audioCfg("audio"), `{}`)
			Expect(err).ToNot(HaveOccurred())
			Expect(meta).ToNot(HaveKey("output_modalities"))
		})

		It("keeps the non-streaming body shape", func() {
			fakeBackend(nil)
			rec, err := serve(audioCfg(), `{}`)
			Expect(err).ToNot(HaveOccurred())
			Expect(normalize(rec.Body.String())).To(ContainSubstring(
				`"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"hello there"}}]`))
		})
	})
})
