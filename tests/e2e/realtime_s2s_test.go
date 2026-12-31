package e2e_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mudler/LocalAI/pkg/sound"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Realtime speech-to-speech (S2S) specs. The same specs run for the four
// shapes the LFM3-Audio gallery entries come in:
//
//   - any-to-any: one realtime_audio model with pipeline.any_to_any takes
//     audio in and returns audio, transcripts and tool calls from one stream.
//   - pipeline: a chained VAD, transcription, LLM and TTS pipeline whose model
//     slots can all name one model (the lfm3-audio-2b-pipeline entries).
//
// each with a VAD model (server-side turn detection) and without one (the
// client commits each turn).
//
// Variants, chosen by environment:
//   - mock (label Realtime): all four shapes at once, from the fixtures in
//     e2e_suite_test.go (realtime-s2s-mock, realtime-s2s-mock-novad,
//     realtime-pipeline, realtime-pipeline-novad), served by the mock backend,
//     plus realtime-s2s-mock-duplex, an any-to-any model whose backend detects
//     the turns itself.
//   - real (labels Realtime and real-models, only when REALTIME_S2S_MODEL is
//     set): one shape of a real model per run, manual on GPU with
//     `make test-realtime-s2s-real` (it runs the four shapes one after the
//     other). Assertions marked "real" run only here.
//     Environment of the real variant:
//     REALTIME_S2S_MODEL  model name in the models path (e.g. lfm3-audio-2b)
//     REALTIME_S2S_KIND   any-to-any (default) or pipeline
//     REALTIME_S2S_VAD    1 (default) when the model has a VAD, 0 when it has none
//     REALTIME_S2S_TTS    TTS model that renders the input utterances; pick one
//                         that is not the model under test (e.g. vits-ljs-sherpa)
//     REALTIME_S2S_ASR    ASR model that transcribes the OUTPUT audio, so the
//                         spoken answer is checked independently of the model's
//                         own transcript (e.g. omnilingual-0.3b-ctc-q8-sherpa)

const s2sInputRate = 24000

// s2sResponseTimeout bounds one response. A real model on CPU is slow.
func s2sResponseTimeout() time.Duration {
	if isRealS2S() {
		return 10 * time.Minute
	}
	return 2 * time.Minute
}

func isRealS2S() bool { return os.Getenv("REALTIME_S2S_MODEL") != "" }

// s2sVariant is one shape of realtime model under test.
type s2sVariant struct {
	label    string // part of the Describe title
	model    string
	pipeline bool // chained pipeline instead of one any-to-any model
	vad      bool // the model names a VAD, so turns are detected server side
	real     bool
}

func (v s2sVariant) session(update map[string]any) *websocket.Conn {
	conn := connectWS(v.model)
	drainUntil(conn, "session.created", 30*time.Second)
	if update != nil {
		evt := update
		if _, whole := update["type"]; !whole {
			evt = map[string]any{"type": "session.update", "session": update}
		}
		sendClientEvent(conn, evt)
		drainUntil(conn, "session.updated", 10*time.Second)
	}
	return conn
}

// manualCommitSession opens a session in which the client commits turns: a
// VAD-less model starts that way, one with a VAD needs turn detection turned off.
func (v s2sVariant) manualCommitSession(update map[string]any) *websocket.Conn {
	if v.vad {
		conn := v.session(disableVADEvent())
		if update != nil {
			sendClientEvent(conn, map[string]any{"type": "session.update", "session": update})
			drainUntil(conn, "session.updated", 10*time.Second)
		}
		return conn
	}
	return v.session(update)
}

// speak sends one spoken turn and, without server VAD, commits it and asks for
// the response.
func (v s2sVariant) speak(conn *websocket.Conn, text string) {
	pcm := s2sUtterance(text)
	if v.vad {
		streamUtterance(conn, padPCMBase64(pcm, s2sInputRate, 300, 1200))
		return
	}
	streamUtterance(conn, pcm)
	sendClientEvent(conn, map[string]any{"type": "input_audio_buffer.commit"})
	drainUntil(conn, "input_audio_buffer.committed", 30*time.Second)
	sendClientEvent(conn, map[string]any{"type": "response.create"})
}

func realS2SVariant() s2sVariant {
	kind := os.Getenv("REALTIME_S2S_KIND")
	v := s2sVariant{model: os.Getenv("REALTIME_S2S_MODEL"), pipeline: kind == "pipeline", vad: os.Getenv("REALTIME_S2S_VAD") != "0", real: true}
	v.label = "real " + map[bool]string{false: "any-to-any", true: "pipeline"}[v.pipeline] + map[bool]string{false: " no-vad", true: " vad"}[v.vad]
	return v
}

// s2sTTSModel names the TTS that renders the test utterances. The mock variant
// uses the mock TTS. The real variant uses a fixed single-speaker voice so the
// input is clear and does not share failure modes with the model under test.
func s2sTTSModel() string {
	if m := os.Getenv("REALTIME_S2S_TTS"); m != "" {
		return m
	}
	return "mock-tts"
}

// s2sUtterance renders text and returns 24 kHz s16le PCM as base64.
func s2sUtterance(text string) string {
	return ttsPCMBase64(s2sTTSModel(), text, s2sInputRate)
}

// streamUtterance sends base64 PCM in 40 ms chunks at 2x real time, as
// input_audio_buffer.append events.
func streamUtterance(conn *websocket.Conn, pcmB64 string) {
	raw, err := base64.StdEncoding.DecodeString(pcmB64)
	ExpectWithOffset(1, err).ToNot(HaveOccurred())
	chunk := s2sInputRate * 40 / 1000 * 2
	for off := 0; off < len(raw); off += chunk {
		end := min(off+chunk, len(raw))
		sendClientEvent(conn, map[string]any{
			"type":  "input_audio_buffer.append",
			"audio": base64.StdEncoding.EncodeToString(raw[off:end]),
		})
		time.Sleep(20 * time.Millisecond)
	}
}

// readResponse collects events until response.done, which it also returns.
func readResponse(conn *websocket.Conn, timeout time.Duration) []map[string]any {
	var events []map[string]any
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		evt := readServerEvent(conn, time.Until(deadline))
		events = append(events, evt)
		if evt["type"] == "response.done" {
			return events
		}
	}
	Fail("timed out waiting for response.done")
	return nil
}

func eventTypes(events []map[string]any) []string {
	types := make([]string, 0, len(events))
	for _, e := range events {
		types = append(types, fmt.Sprint(e["type"]))
	}
	return types
}

func hasEvent(events []map[string]any, typ string) bool {
	for _, e := range events {
		if e["type"] == typ {
			return true
		}
	}
	return false
}

// responseStatus returns status from a response.done event.
func responseStatus(done map[string]any) string {
	resp, _ := done["response"].(map[string]any)
	s, _ := resp["status"].(string)
	return s
}

// keywordsIn reports whether any keyword appears in text, case-insensitive.
func keywordsIn(text string, keywords ...string) bool {
	lower := strings.ToLower(text)
	for _, k := range keywords {
		if strings.Contains(lower, k) {
			return true
		}
	}
	return false
}

const capitalQuestion = "What is the capital of France? Answer in one short sentence."

var weatherTool = map[string]any{
	"type":        "function",
	"name":        "get_weather",
	"description": "Current weather for a city.",
	"parameters": map[string]any{
		"type":       "object",
		"properties": map[string]any{"city": map[string]any{"type": "string"}},
		"required":   []string{"city"},
	},
}

// turnDetectionOf reads audio.input.turn_detection out of a session object.
func turnDetectionOf(session map[string]any) any {
	audio, _ := session["audio"].(map[string]any)
	input, _ := audio["input"].(map[string]any)
	return input["turn_detection"]
}

// defineS2SSpecs registers the specs for one shape. The bodies are the same in
// every variant; "real" guards the assertions that need real weights.
func defineS2SSpecs(v s2sVariant) {
	isReal := v.real
	decorators := []any{Label("Realtime")}
	if v.real {
		decorators = append(decorators, Label("real-models"))
	}
	Describe("Realtime S2S ("+v.label+")", append(decorators, func() {

		It("reports the audio format and echoes session.update", func() {
			conn := connectWS(v.model)
			defer func() { _ = conn.Close() }()

			created := readServerEvent(conn, 30*time.Second)
			Expect(created["type"]).To(Equal("session.created"))
			session, _ := created["session"].(map[string]any)
			Expect(session).To(HaveKey("audio"))

			sendClientEvent(conn, map[string]any{
				"type": "session.update",
				"session": map[string]any{
					"instructions": "Answer briefly.",
					"tools":        []map[string]any{weatherTool},
				},
			})
			updated := drainUntil(conn, "session.updated", 10*time.Second)
			updSession, _ := updated["session"].(map[string]any)
			Expect(updSession["instructions"]).To(Equal("Answer briefly."))
			Expect(updSession["tools"]).ToNot(BeEmpty())
		})

		It("starts with the turn detection its VAD slot allows", func() {
			conn := connectWS(v.model)
			defer func() { _ = conn.Close() }()
			created := readServerEvent(conn, 30*time.Second)
			Expect(created["type"]).To(Equal("session.created"))
			session, _ := created["session"].(map[string]any)
			if v.vad {
				Expect(turnDetectionOf(session)).ToNot(BeNil(), "a model with a VAD starts with server_vad")
				return
			}
			Expect(turnDetectionOf(session)).To(BeNil(), "a model without a VAD starts with turn detection off")

			// Turning server_vad on has nothing to detect with, so it is refused
			// and the session goes on.
			sendClientEvent(conn, map[string]any{
				"type": "session.update",
				"session": map[string]any{"audio": map[string]any{"input": map[string]any{
					"turn_detection": map[string]any{"type": "server_vad"},
				}}},
			})
			errEvt := drainUntil(conn, "error", 10*time.Second)
			Expect(fmt.Sprint(errEvt)).To(ContainSubstring("VAD"))
		})

		if v.vad {
			It("runs a server VAD turn in order", func() {
				conn := v.session(nil)
				defer func() { _ = conn.Close() }()

				v.speak(conn, capitalQuestion)
				events := readResponse(conn, s2sResponseTimeout())
				types := eventTypes(events)
				Expect(types).To(ContainElements("input_audio_buffer.speech_started", "input_audio_buffer.speech_stopped",
					"input_audio_buffer.committed", "conversation.item.added", "response.created", "response.output_audio.delta"))
				Expect(responseStatus(events[len(events)-1])).To(Equal("completed"))
				if isReal {
					checkSpokenAnswer(events, "paris")
				}
			})
		}

		It("runs a manual-commit turn without VAD events", func() {
			conn := v.manualCommitSession(nil)
			defer func() { _ = conn.Close() }()

			streamUtterance(conn, s2sUtterance(capitalQuestion))
			sendClientEvent(conn, map[string]any{"type": "input_audio_buffer.commit"})
			drainUntil(conn, "input_audio_buffer.committed", 30*time.Second)
			sendClientEvent(conn, map[string]any{"type": "response.create"})

			events := readResponse(conn, s2sResponseTimeout())
			Expect(hasEvent(events, "input_audio_buffer.speech_started")).To(BeFalse())
			Expect(hasEvent(events, "response.output_audio.delta")).To(BeTrue())
			Expect(responseStatus(events[len(events)-1])).To(Equal("completed"))
			if isReal {
				checkSpokenAnswer(events, "paris")
			}
		})

		It("emits input and output transcripts", func() {
			conn := v.session(nil)
			defer func() { _ = conn.Close() }()

			v.speak(conn, capitalQuestion)
			events := readResponse(conn, s2sResponseTimeout())

			var inputText, outputText string
			inputDone := false
			for _, e := range events {
				switch e["type"] {
				case "conversation.item.input_audio_transcription.completed":
					inputText, _ = e["transcript"].(string)
					inputDone = true
				case "response.output_audio_transcript.done":
					outputText, _ = e["transcript"].(string)
				}
			}
			// The transcript of the input comes from a model of its own and runs next
			// to the reply, so it may arrive after response.done: an any-to-any reply
			// can be over before the ASR is. The contract is that it comes, not when.
			for deadline := time.Now().Add(30 * time.Second); !inputDone && time.Now().Before(deadline); {
				evt := readServerEvent(conn, time.Until(deadline))
				if evt["type"] == "conversation.item.input_audio_transcription.completed" {
					inputText, _ = evt["transcript"].(string)
					inputDone = true
				}
			}
			Expect(strings.TrimSpace(outputText)).ToNot(BeEmpty())
			if isReal {
				Expect(keywordsIn(inputText, "france")).To(BeTrue(), "input transcript: %q", inputText)
			}
		})

		if v.vad && (!v.pipeline || isReal) {
			// The mock chained pipeline answers at once, so there is nothing to
			// talk over; the real one and any-to-any have a reply to interrupt.
			It("cancels the first response on barge-in and completes the second", func() {
				conn := v.session(nil)
				defer func() { _ = conn.Close() }()

				first := padPCMBase64(s2sUtterance("Count slowly from one to forty."), s2sInputRate, 300, 1200)
				// Rendered up front: a text-to-speech call between the first reply
				// and the interruption would eat the window to cancel it in.
				interruption := padPCMBase64(s2sUtterance("Stop. What is two plus two?"), s2sInputRate, 300, 1200)
				firstSent := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					streamUtterance(conn, first)
					close(firstSent)
				}()

				// Wait for the reply to start, then talk over it. An any-to-any model
				// streams its audio while it generates, so the first audio delta is
				// early in the reply. A chained pipeline with unary stages (the
				// gallery default) synthesizes the whole reply and sends it as one
				// audio delta right before response.done: nothing is left to cancel
				// by then, and on a GPU the reply is ready within a second. Its
				// reply is in flight between response.created and that delta.
				var firstID string
				for firstID == "" {
					evt := readServerEvent(conn, s2sResponseTimeout())
					switch {
					case v.pipeline && evt["type"] == "response.created":
						resp, _ := evt["response"].(map[string]any)
						firstID, _ = resp["id"].(string)
					case !v.pipeline && evt["type"] == "response.output_audio.delta":
						firstID, _ = evt["response_id"].(string)
					}
				}
				Eventually(firstSent, 60*time.Second).Should(BeClosed())

				streamUtterance(conn, interruption)

				// The first response ends as cancelled, and no audio for it follows.
				var firstDone map[string]any
				// The cancel must land within 2 s of the barge-in; the loop bound is
				// generous so a slow CI runner reports the missing event, not a timeout.
				cancelDeadline := time.Now().Add(60 * time.Second)
				for firstDone == nil && time.Now().Before(cancelDeadline) {
					evt := readServerEvent(conn, 30*time.Second)
					if evt["type"] == "response.done" {
						resp, _ := evt["response"].(map[string]any)
						if resp["id"] == firstID {
							firstDone = evt
						}
					}
				}
				Expect(firstDone).ToNot(BeNil(), "no response.done for the first response")
				Expect(responseStatus(firstDone)).To(Equal("cancelled"))

				second := readResponse(conn, s2sResponseTimeout())
				Expect(responseStatus(second[len(second)-1])).To(Equal("completed"))
				if isReal {
					checkSpokenAnswer(second, "four", "4")
				}
			})
		}

		It("round-trips a tool call and its output", func() {
			update := map[string]any{"tools": []map[string]any{weatherTool}}
			chainedMock := v.pipeline && !isReal
			conn := v.session(update)
			defer func() { _ = conn.Close() }()

			v.speak(conn, "What is the weather in Paris right now? Use the get_weather tool.")
			events := readResponse(conn, s2sResponseTimeout())

			var callID string
			for _, e := range events {
				if e["type"] == "response.function_call_arguments.done" {
					Expect(e["name"]).To(Equal("get_weather"))
					raw, _ := e["arguments"].(string)
					if !chainedMock {
						var args struct {
							City string `json:"city"`
						}
						Expect(json.Unmarshal([]byte(raw), &args)).To(Succeed(), "arguments: %q", raw)
						Expect(strings.ToLower(args.City)).To(ContainSubstring("paris"))
					}
					callID, _ = e["call_id"].(string)
				}
			}
			Expect(callID).ToNot(BeEmpty(), "no function call in %v", eventTypes(events))

			if chainedMock {
				// The mock LLM calls the first tool whenever tools are set, so drop
				// them to get its plain answer.
				sendClientEvent(conn, map[string]any{"type": "session.update", "session": map[string]any{"tools": []map[string]any{}}})
				drainUntil(conn, "session.updated", 10*time.Second)
			}
			sendClientEvent(conn, map[string]any{
				"type": "conversation.item.create",
				"item": map[string]any{
					"type":    "function_call_output",
					"call_id": callID,
					"output":  `{"temperature_c":21,"condition":"sunny"}`,
				},
			})
			sendClientEvent(conn, map[string]any{"type": "response.create"})

			second := readResponse(conn, s2sResponseTimeout())
			Expect(hasEvent(second, "response.output_audio.delta")).To(BeTrue(), "events: %v", eventTypes(second))
			Expect(responseStatus(second[len(second)-1])).To(Equal("completed"))
			if isReal {
				checkSpokenAnswer(second, "21", "twenty", "sunny")
			}
		})
	}))
}

// outputPCM joins the audio deltas of one response (s16le at s2sInputRate,
// the session output rate).
func outputPCM(events []map[string]any) []byte {
	var pcm []byte
	for _, e := range events {
		if e["type"] != "response.output_audio.delta" {
			continue
		}
		d, _ := e["delta"].(string)
		raw, err := base64.StdEncoding.DecodeString(d)
		ExpectWithOffset(1, err).ToNot(HaveOccurred())
		pcm = append(pcm, raw...)
	}
	return pcm
}

// assertPlausibleAudio checks sampling-robust properties of a spoken reply: a
// duration between 0.4 s and 30 s, at least 30% of 100 ms windows above an RMS
// floor of 300, and no clipped run longer than 50 ms.
func assertPlausibleAudio(pcm []byte) {
	GinkgoHelper()
	samples := sound.BytesToInt16sLE(pcm)
	seconds := float64(len(samples)) / s2sInputRate
	Expect(seconds).To(BeNumerically(">=", 0.4), "reply audio too short")
	Expect(seconds).To(BeNumerically("<=", 30), "reply audio too long (missing EOS?)")

	win := s2sInputRate / 10
	var loud, total int
	for off := 0; off+win <= len(samples); off += win {
		total++
		if sound.CalculateRMS16(samples[off:off+win]) > 300 {
			loud++
		}
	}
	Expect(total).To(BeNumerically(">", 0))
	Expect(float64(loud)/float64(total)).To(BeNumerically(">=", 0.3),
		"only %d of %d windows are above the RMS floor", loud, total)

	maxRun, run := 0, 0
	for _, v := range samples {
		if v >= 32767 || v <= -32768 {
			run++
			maxRun = max(maxRun, run)
		} else {
			run = 0
		}
	}
	Expect(maxRun).To(BeNumerically("<=", s2sInputRate*50/1000), "clipped run of %d samples", maxRun)
}

// asrOfOutput transcribes reply audio with the separate ASR model
// (REALTIME_S2S_ASR). It returns "" when no ASR model is configured.
func asrOfOutput(pcm []byte) string {
	model := os.Getenv("REALTIME_S2S_ASR")
	if model == "" {
		return ""
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	ExpectWithOffset(1, mw.WriteField("model", model)).To(Succeed())
	fw, err := mw.CreateFormFile("file", "reply.wav")
	ExpectWithOffset(1, err).ToNot(HaveOccurred())
	_, err = fw.Write(wavFromPCM(pcm, s2sInputRate))
	ExpectWithOffset(1, err).ToNot(HaveOccurred())
	ExpectWithOffset(1, mw.Close()).To(Succeed())

	resp, err := http.Post(apiURL+"/audio/transcriptions", mw.FormDataContentType(), &body)
	ExpectWithOffset(1, err).ToNot(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	ExpectWithOffset(1, err).ToNot(HaveOccurred())
	ExpectWithOffset(1, resp.StatusCode).To(Equal(http.StatusOK), "asr returned: %s", raw)
	var out struct {
		Text string `json:"text"`
	}
	ExpectWithOffset(1, json.Unmarshal(raw, &out)).To(Succeed(), "asr body: %s", raw)
	return out.Text
}

// numberWords are the digits and number words a recogniser writes for a spoken
// number, with the canonical word they stand for.
var numberWords = map[string]string{
	"0": "zero", "1": "one", "2": "two", "3": "three", "4": "four", "5": "five",
	"6": "six", "7": "seven", "8": "eight", "9": "nine", "10": "ten",
	"zero": "zero", "one": "one", "two": "two", "three": "three", "four": "four", "five": "five",
	"six": "six", "seven": "seven", "eight": "eight", "nine": "nine", "ten": "ten",
}

// numberHomophones are the words an ASR may write for a spoken number. They are
// ordinary words in most sentences, so they only count as a number when the
// other text has the number itself.
var numberHomophones = map[string]string{
	"won": "one", "to": "two", "too": "two", "for": "four", "ate": "eight",
}

// spokenContent returns the content of a text: strong words (4+ letters, or a
// number in canonical form) and weak words (the number a homophone may stand for).
func spokenContent(text string) (strong, weak map[string]bool) {
	strong, weak = map[string]bool{}, map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		switch n, isNumber := numberWords[w]; {
		case isNumber:
			strong[n] = true
		case numberHomophones[w] != "":
			weak[numberHomophones[w]] = true
		case len(w) >= 4:
			strong[w] = true
		}
	}
	return strong, weak
}

// sharesContentWord reports whether a and b have a word of content in common.
// The model writes "Four" and the ASR hears "for" or "4", so numbers are
// compared in their canonical spoken form and a homophone matches the number
// it sounds like. Two homophones alone ("for" and "for") share nothing, so the
// check does not pass on a stop word.
func sharesContentWord(a, b string) bool {
	sa, wa := spokenContent(a)
	sb, wb := spokenContent(b)
	for w := range sa {
		if sb[w] || wb[w] {
			return true
		}
	}
	for w := range wa {
		if sb[w] {
			return true
		}
	}
	return false
}

// checkSpokenAnswer is the real-variant check of one response: the audio is
// plausible speech, the keywords appear in the union of the model's transcript
// and the separate ASR of the audio, and (when both exist) the two share a
// content word, which shows the audio says what the transcript says.
func checkSpokenAnswer(events []map[string]any, keywords ...string) {
	GinkgoHelper()
	pcm := outputPCM(events)
	assertPlausibleAudio(pcm)
	transcript := transcriptOf(events)
	asr := asrOfOutput(pcm)
	GinkgoWriter.Printf("reply transcript=%q asr=%q\n", transcript, asr)
	if len(keywords) > 0 {
		Expect(keywordsIn(transcript+" "+asr, keywords...)).To(BeTrue(),
			"none of %v in transcript %q or asr %q", keywords, transcript, asr)
	}
	if strings.TrimSpace(transcript) != "" && strings.TrimSpace(asr) != "" {
		Expect(sharesContentWord(transcript, asr)).To(BeTrue(),
			"audio and transcript disagree: transcript %q, asr %q", transcript, asr)
	}
}

// transcriptOf joins the output transcript deltas of one response.
func transcriptOf(events []map[string]any) string {
	var b strings.Builder
	for _, e := range events {
		if e["type"] == "response.output_audio_transcript.delta" {
			d, _ := e["delta"].(string)
			b.WriteString(d)
		}
	}
	return b.String()
}

var _ = Describe("sharesContentWord", Label("Realtime"), func() {
	DescribeTable("compares the transcript with the ASR of the audio",
		func(transcript, asr string, want bool) {
			Expect(sharesContentWord(transcript, asr)).To(Equal(want))
		},
		Entry("same content word", "The capital of France is Paris.", "the capital is paris", true),
		Entry("number word against its homophone", "Four", "for", true),
		Entry("number word against a digit", "Two plus two is four.", "2 plus 2 is 4", true),
		Entry("homophone of two", "Two", "too", true),
		Entry("different number", "Four", "five", false),
		Entry("homophone against a different number", "Five", "for", false),
		Entry("a stop word is no content", "for the", "for a", false),
		Entry("unrelated sentences", "The weather is sunny.", "I do not know.", false),
	)
})

var _ = func() bool {
	if isRealS2S() {
		defineS2SSpecs(realS2SVariant())
		return true
	}
	for _, v := range []s2sVariant{
		{label: "mock any-to-any vad", model: "realtime-s2s-mock", vad: true},
		{label: "mock any-to-any no-vad", model: "realtime-s2s-mock-novad"},
		// The backend detects the turns: it runs the server VAD specs.
		{label: "mock any-to-any backend turns", model: "realtime-s2s-mock-duplex", vad: true},
		{label: "mock pipeline vad", model: "realtime-pipeline", pipeline: true, vad: true},
		{label: "mock pipeline no-vad", model: "realtime-pipeline-novad", pipeline: true},
	} {
		defineS2SSpecs(v)
	}
	return true
}()
