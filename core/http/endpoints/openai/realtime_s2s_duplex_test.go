package openai

import (
	"context"
	"encoding/json"
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
)

// fakeS2SOpener opens a scripted stream, as the backend RPC would.
type fakeS2SOpener struct{ stream S2SStream }

func (o fakeS2SOpener) OpenS2S(context.Context) (S2SStream, error) { return o.stream, nil }

// createdScript answers the config with session.created. turns is what the
// backend says about detecting turns itself.
func createdScript(turns bool, next func(f *fakeS2SStream, req *proto.AudioToAudioRequest)) func(f *fakeS2SStream, req *proto.AudioToAudioRequest) {
	return func(f *fakeS2SStream, req *proto.AudioToAudioRequest) {
		if req.GetConfig() != nil {
			f.push("session.created", nil, map[string]any{
				"input_sample_rate":  16000,
				"output_sample_rate": 24000,
				"turn_detection":     turns,
			})
			return
		}
		if next != nil {
			next(f, req)
		}
	}
}

// itemIDOf returns the item_id of a client event, or "" when it has none.
func itemIDOf(e types.ServerEvent) string {
	b, _ := json.Marshal(e)
	var m struct {
		ItemID string `json:"item_id"`
		Item   struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	_ = json.Unmarshal(b, &m)
	if m.ItemID != "" {
		return m.ItemID
	}
	return m.Item.ID
}

var _ = Describe("realtime speech-to-speech with turns detected by the backend", func() {
	const rate = 16000

	// newDuplexSession opens a session on a stream whose backend detects turns
	// (or not), the way runRealtimeSession does.
	newDuplexSession := func(stream *fakeS2SStream, vadModel string) (*Session, *fakeTransport, *Conversation) {
		m := &fakeModel{cfg: &config.ModelConfig{}, transcribeFinal: &schema.TranscriptionResult{Text: "unused"}}
		conv := &Conversation{ID: "conv"}
		session := &Session{
			ModelInterface:        m,
			ModelConfig:           &config.ModelConfig{Name: "omni", Pipeline: config.Pipeline{VAD: vadModel}},
			InputSampleRate:       rate,
			OutputSampleRate:      24000,
			respSink:              newResponseSink(),
			Conversations:         map[string]*Conversation{"conv": conv},
			DefaultConversationID: "conv",
		}
		session.sessionCtx, session.sessionCancel = context.WithCancel(context.Background())
		tr := &fakeTransport{}
		Expect(openS2SForSession(session, fakeS2SOpener{stream}, tr)).To(Succeed())
		stream.owner = session.s2s
		DeferCleanup(func() {
			session.sessionCancel()
			session.respSink.shutdown()
			session.closeS2S()
		})
		return session, tr, conv
	}
	appendAudio := func(session *Session, pcm []byte) {
		session.AudioBufferLock.Lock()
		session.InputAudioBuffer = append(session.InputAudioBuffer, pcm...)
		session.s2sOnAppendLocked(pcm)
		session.AudioBufferLock.Unlock()
	}
	configParams := func(stream *fakeS2SStream) map[string]string {
		for _, r := range stream.requests() {
			if c := r.GetConfig(); c != nil {
				return c.GetParams()
			}
		}
		return nil
	}

	It("asks the backend to detect turns and starts with server VAD when it can", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(true, nil)
		session, _, _ := newDuplexSession(stream, "")

		Expect(configParams(stream)).To(HaveKeyWithValue("turn_detection", "server_vad"))
		Expect(session.s2sBackendTurns()).To(BeTrue())
		Expect(turnDetectionActive(session.TurnDetection)).To(BeTrue())
		Expect(session.localVADActive()).To(BeFalse(), "no VAD loop runs for a backend that detects turns")
		Expect(checkS2SUpdate(session, &types.RealtimeSession{Audio: &types.RealtimeSessionAudio{Input: &types.SessionAudioInput{
			TurnDetectionSet: true,
			TurnDetection:    &types.TurnDetectionUnion{ServerVad: &types.ServerVad{}},
		}}})).To(Succeed())
	})

	It("keeps manual turns when the backend cannot detect them", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(false, nil)
		session, _, _ := newDuplexSession(stream, "")

		Expect(session.s2sBackendTurns()).To(BeFalse())
		Expect(session.TurnDetection).To(BeNil())
		appendAudio(session, make([]byte, 640))
		Expect(framesBytes(stream)).To(BeZero(), "manual audio waits for the commit")
	})

	It("leaves the turns to a VAD model of the session", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(true, nil)
		session, _, _ := newDuplexSession(stream, "silero")

		Expect(configParams(stream)).ToNot(HaveKey("turn_detection"))
		Expect(session.s2sBackendTurns()).To(BeFalse())
	})

	It("forwards all audio, maps one turn to one item and answers it", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(true, func(f *fakeS2SStream, req *proto.AudioToAudioRequest) {
			if isControl(req, "response.create") {
				f.push("response.audio_transcript.delta", nil, map[string]any{"delta": "hi"})
				f.push("response.audio.delta", []byte{1, 2, 3, 4}, nil)
				f.push("response.done", nil, map[string]any{"status": "completed", "text": "hi"})
			}
		})
		session, tr, conv := newDuplexSession(stream, "")

		// Audio goes out as it arrives: there is no commit to wait for.
		appendAudio(session, make([]byte, 640))
		Expect(framesBytes(stream)).To(Equal(640))

		stream.push("input_audio_buffer.speech_started", nil, map[string]any{"audio_start_ms": 100, "item_id": "b1"})
		appendAudio(session, make([]byte, 640))
		stream.push("input_audio_buffer.speech_stopped", nil, map[string]any{"audio_end_ms": 900, "item_id": "b1"})
		stream.push("input_audio_buffer.committed", nil, map[string]any{"item_id": "b1"})
		stream.push("conversation.item.input_audio_transcription.completed", nil, map[string]any{"item_id": "b1", "transcript": "hello there"})

		Eventually(func() int { return tr.countEvents(types.ServerEventTypeResponseDone) }, 2*time.Second).Should(Equal(1))
		Eventually(func() int {
			return tr.countEvents(types.ServerEventTypeConversationItemInputAudioTranscriptionCompleted)
		}, 2*time.Second).Should(Equal(1))

		names := eventTypeNames(tr.events())
		Expect(names).To(ContainElements(
			"input_audio_buffer.speech_started", "input_audio_buffer.speech_stopped",
			"input_audio_buffer.committed", "conversation.item.added",
			"response.created", "response.output_audio.delta", "response.done"))

		// Every event of the user turn names the same item.
		var ids []string
		for _, e := range tr.events() {
			switch e.ServerEventType() {
			case types.ServerEventTypeInputAudioBufferSpeechStarted,
				types.ServerEventTypeInputAudioBufferSpeechStopped,
				types.ServerEventTypeInputAudioBufferCommitted,
				types.ServerEventTypeConversationItemAdded,
				types.ServerEventTypeConversationItemInputAudioTranscriptionCompleted:
				if e.ServerEventType() == types.ServerEventTypeConversationItemAdded {
					if ev, ok := e.(types.ConversationItemAddedEvent); !ok || ev.Item.User == nil {
						continue
					}
				}
				ids = append(ids, itemIDOf(e))
			}
		}
		Expect(ids).To(HaveLen(5))
		for _, id := range ids {
			Expect(id).To(Equal(ids[0]))
		}
		Expect(ids[0]).ToNot(Equal("b1"), "the backend's own id stays private")

		// The endpoint never commits for the backend; it only asks for the response.
		Expect(stream.controls()).To(Equal([]string{"response.create"}))
		Eventually(func() string {
			conv.Lock.Lock()
			defer conv.Lock.Unlock()
			for _, it := range conv.Items {
				if it.User != nil && len(it.User.Content) > 0 {
					return it.User.Content[0].Transcript
				}
			}
			return ""
		}, 2*time.Second).Should(Equal("hello there"))
	})

	It("cancels the response in flight when the backend hears the user speak", func() {
		stream := newFakeS2SStream()
		cancelled := make(chan struct{})
		stream.script = createdScript(true, func(f *fakeS2SStream, req *proto.AudioToAudioRequest) {
			switch {
			case isControl(req, "response.create"):
				go func() {
					for {
						select {
						case <-cancelled:
							return
						case <-time.After(5 * time.Millisecond):
							f.push("response.audio.delta", []byte{1, 1}, nil)
						}
					}
				}()
			case isControl(req, "response.cancel"):
				close(cancelled)
				f.push("response.done", nil, map[string]any{"status": "cancelled"})
			}
		})
		session, tr, conv := newDuplexSession(stream, "")

		session.issueClientResponse(types.ResponseCreateParams{}, conv, tr)
		Eventually(func() int { return tr.countEvents(types.ServerEventTypeResponseOutputAudioDelta) }, 2*time.Second).
			Should(BeNumerically(">=", 2))

		// Full duplex: the user's audio still flows while the reply plays.
		appendAudio(session, make([]byte, 640))
		Expect(framesBytes(stream)).To(Equal(640))

		stream.push("input_audio_buffer.speech_started", nil, nil)
		Eventually(func() int { return tr.countEvents(types.ServerEventTypeResponseDone) }, 2*time.Second).Should(Equal(1))
		Expect(countCancels(stream)).To(Equal(1))
		var done types.ResponseDoneEvent
		for _, e := range tr.events() {
			if d, ok := e.(types.ResponseDoneEvent); ok {
				done = d
			}
		}
		Expect(done.Response.Status).To(Equal(types.ResponseStatusCancelled))
	})

	It("does not hold a tool result back while the backend listens", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(true, nil)
		session, _, _ := newDuplexSession(stream, "")

		out := &types.MessageItemFunctionCallOutput{ID: "item_out", CallID: "call_1", Output: "{}"}
		Expect(session.s2s.forwardToolResult(out, out.ID, &session.AudioBufferLock)).To(BeTrue())
		Expect(stream.controls()).To(ContainElement("conversation.item.create"))
	})

	It("tells the backend when turn detection goes off and on, and stops forwarding while off", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(true, nil)
		session, _, _ := newDuplexSession(stream, "")

		turnDetections := func() []string {
			var out []string
			for _, r := range stream.requests() {
				if c := r.GetControl(); c != nil && c.GetEvent() == "session.update" {
					var p map[string]any
					_ = json.Unmarshal(c.GetPayload(), &p)
					if v, ok := p["turn_detection"].(string); ok {
						out = append(out, v)
					}
				}
			}
			return out
		}

		sessionLock.Lock()
		session.TurnDetection = nil
		sessionLock.Unlock()
		session.s2sSyncConfig()
		Expect(turnDetections()).To(Equal([]string{"none"}))
		appendAudio(session, make([]byte, 640))
		Expect(framesBytes(stream)).To(BeZero())

		sessionLock.Lock()
		session.TurnDetection = defaultTurnDetection(session.ModelConfig)
		sessionLock.Unlock()
		session.s2sSyncConfig()
		Expect(turnDetections()).To(Equal([]string{"none", "server_vad"}))
		// The audio buffered while it was off goes first.
		Expect(framesBytes(stream)).To(Equal(640))
	})

	It("sends the clear to the backend that holds the audio", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(true, nil)
		session, _, _ := newDuplexSession(stream, "")

		session.s2sClearInput()
		Expect(stream.controls()).To(ContainElement("input_audio_buffer.clear"))
	})

	It("reports a backend transcript of a client commit on the committed item", func() {
		stream := newFakeS2SStream()
		stream.script = createdScript(false, func(f *fakeS2SStream, req *proto.AudioToAudioRequest) {
			if isControl(req, "input_audio_buffer.commit") {
				f.push("input_audio_buffer.committed", nil, nil)
				f.push("conversation.item.input_audio_transcription.completed", nil, map[string]any{"transcript": "typed by voice"})
			}
		})
		session, tr, conv := newDuplexSession(stream, "")

		session.InputAudioBuffer = make([]byte, 640)
		commitClientAudio(session, conv, tr)
		Eventually(func() int {
			return tr.countEvents(types.ServerEventTypeConversationItemInputAudioTranscriptionCompleted)
		}, 2*time.Second).Should(Equal(1))
		Eventually(func() int { return tr.countEvents(types.ServerEventTypeConversationItemAdded) }, 2*time.Second).Should(Equal(1))

		var committed, added, transcribed string
		for _, e := range tr.events() {
			switch e.ServerEventType() {
			case types.ServerEventTypeInputAudioBufferCommitted:
				committed = itemIDOf(e)
			case types.ServerEventTypeConversationItemAdded:
				added = itemIDOf(e)
			case types.ServerEventTypeConversationItemInputAudioTranscriptionCompleted:
				transcribed = itemIDOf(e)
			}
		}
		Expect(committed).ToNot(BeEmpty())
		Expect(added).To(Equal(committed))
		Expect(transcribed).To(Equal(committed))
	})

	It("ends its stream goroutines when the client goes away", func() {
		before := runtime.NumGoroutine()
		stream := newFakeS2SStream()
		stream.script = createdScript(true, nil)
		m := &fakeModel{cfg: &config.ModelConfig{}}
		session := &Session{
			ModelInterface:        m,
			ModelConfig:           &config.ModelConfig{Name: "omni"},
			InputSampleRate:       rate,
			respSink:              newResponseSink(),
			Conversations:         map[string]*Conversation{"conv": {ID: "conv"}},
			DefaultConversationID: "conv",
		}
		session.sessionCtx, session.sessionCancel = context.WithCancel(context.Background())
		Expect(openS2SForSession(session, fakeS2SOpener{stream}, &fakeTransport{})).To(Succeed())
		appendAudio(session, make([]byte, 640))

		// What the teardown of a closed connection does.
		session.sessionCancel()
		session.respSink.shutdown()
		session.closeS2S()

		Eventually(session.s2s.dead, 2*time.Second).Should(BeClosed())
		Eventually(runtime.NumGoroutine, 2*time.Second).Should(BeNumerically("<=", before))
	})

	Describe("a model that declares realtime audio output", func() {
		newCfg := func() *config.ModelConfig {
			return &config.ModelConfig{
				Name:                  "omni",
				KnownUsecases:         withUsecases(config.FLAG_REALTIME_AUDIO),
				KnownOutputModalities: []string{config.ModalityText, config.ModalityAudio},
			}
		}
		It("is an any-to-any model without pipeline.any_to_any", func() {
			cfg := newCfg()
			_, _, ok := prepareRealtimeConfig(cfg)
			Expect(ok).To(BeTrue())
			Expect(cfg.Pipeline.IsAnyToAny()).To(BeTrue())
			Expect(cfg.Pipeline.LLM).To(Equal("omni"))
			Expect(cfg.Pipeline.TTS).To(BeEmpty())
		})
		It("keeps the chained pipeline with pipeline.any_to_any false", func() {
			cfg := newCfg()
			off := false
			cfg.Pipeline.AnyToAny = &off
			Expect(cfg.RealtimeAnyToAny()).To(BeFalse())
		})
		It("keeps the chained pipeline when it names a stage model", func() {
			cfg := newCfg()
			cfg.Pipeline.TTS = "voice"
			Expect(cfg.RealtimeAnyToAny()).To(BeFalse())
		})
		It("is not any-to-any without audio output", func() {
			cfg := newCfg()
			cfg.KnownOutputModalities = []string{config.ModalityText}
			Expect(cfg.RealtimeAnyToAny()).To(BeFalse())
		})
	})
})
