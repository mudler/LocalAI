package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mudler/LocalAI/core/schema"
	compressionservice "github.com/mudler/LocalAI/core/services/compression"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A failover chain works wherever a model name, or an alias, works. Every
// chain here has a first target whose backend cannot load, so a spec passes
// only when the call reaches the second target through the failover plan.
var _ = Describe("Failover chains used by name", Label("failover"), Ordered, ContinueOnFailure, func() {
	chainOf := func(name string, targets ...string) map[string]any {
		list := make([]map[string]any, len(targets))
		for i, t := range targets {
			list[i] = map[string]any{"model": t}
		}
		return map[string]any{"name": name, "failover": map[string]any{"targets": list}}
	}
	// broken is a copy of a target's usecases over weights that cannot load.
	broken := func(name string, usecases ...string) map[string]any {
		cfg := map[string]any{
			"name":       name,
			"backend":    "mock-backend",
			"parameters": map[string]any{"model": "fail-load-" + name},
		}
		if len(usecases) > 0 {
			cfg["known_usecases"] = usecases
		}
		return cfg
	}
	real := func(name string, usecases ...string) map[string]any {
		return map[string]any{
			"name":           name,
			"backend":        "mock-backend",
			"known_usecases": usecases,
			"parameters":     map[string]any{"model": name + ".bin"},
		}
	}
	router := func(name, classifierModel, candidate, fallback string) map[string]any {
		return map[string]any{
			"name":           name,
			"known_usecases": []string{"chat"},
			"router": map[string]any{
				"classifier":           "score",
				"classifier_model":     classifierModel,
				"activation_threshold": 0.40,
				"fallback":             fallback,
				"policies": []map[string]any{
					{"label": "casual-chat", "description": "small talk and general conversation"},
					{"label": "code-generation", "description": "writing or debugging code"},
				},
				"candidates": []map[string]any{
					{"model": candidate, "labels": []string{"code-generation"}},
					{"model": "mock-cand-casual", "labels": []string{"casual-chat"}},
				},
			},
		}
	}
	pipeline := func(name string, extra map[string]any) map[string]any {
		p := map[string]any{"vad": "mock-vad", "transcription": "mock-stt", "llm": "mock-llm", "tts": "mock-tts"}
		for k, v := range extra {
			p[k] = v
		}
		return map[string]any{"name": name, "pipeline": p}
	}
	chat := func(model, text string) *http.Response {
		return postJSONTo("/chat/completions", map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": text}}})
	}
	// postRoot posts to a route outside /v1.
	postRoot := func(path string, body map[string]any) *http.Response {
		data, err := json.Marshal(body)
		ExpectWithOffset(1, err).ToNot(HaveOccurred())
		resp, err := http.Post(anthropicBaseURL+path, "application/json", bytes.NewReader(data))
		ExpectWithOffset(1, err).ToNot(HaveOccurred())
		return resp
	}
	expectOK := func(resp *http.Response) string {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		ExpectWithOffset(1, resp.StatusCode).To(Equal(http.StatusOK), "%s", body)
		return string(body)
	}

	BeforeAll(func() {
		scorer := real("any-scorer", "score")
		scorer["context_size"] = 4096
		scorer["stopwords"] = []string{"<|im_end|>"}
		scorer["template"] = map[string]any{
			"chat":         "{{.Input -}}\n<|im_start|>assistant\n",
			"chat_message": "<|im_start|>{{ .RoleName }}\n{{ if .Content }}{{ .Content }}{{ end }}<|im_end|>",
		}
		// Each spec has chains of its own: chain health is shared, and a
		// tripped target would let a later spec pass without a retry.
		// The targets of a classifier chain share the chat template.
		brokenScorer := broken("any-broken-scorer", "score")
		brokenScorer["template"], brokenScorer["stopwords"] = scorer["template"], scorer["stopwords"]
		cfgs := []map[string]any{
			broken("any-broken-chat", "chat"), real("any-chat", "chat"),
			brokenScorer, scorer,
			broken("any-broken-ner", "token_classify"), real("any-ner", "token_classify"),
			broken("any-broken-transform", "audio_transform"), real("any-transform", "audio_transform"),

			chainOf("any-candidate", "any-broken-chat", "any-chat"),
			chainOf("any-fallback", "any-broken-chat", "any-chat"),
			router("any-router-candidate", "mock-classifier", "any-candidate", "mock-cand-casual"),
			router("any-router-fallback", "mock-classifier", "mock-cand-code", "any-fallback"),
			chainOf("any-classifier", "any-broken-scorer", "any-scorer"),
			router("any-router-classifier", "any-classifier", "mock-cand-code", "mock-cand-casual"),
			chainOf("any-score", "any-broken-scorer", "any-scorer"),
			chainOf("any-scorer-direct", "any-broken-scorer", "any-scorer"),
			chainOf("any-pii", "any-broken-ner", "any-ner"),
			chainOf("any-responses", "any-broken-chat", "any-chat"),
			chainOf("any-compressor", "any-broken-chat", "any-chat"),
			chainOf("any-transforms", "any-broken-transform", "any-transform"),
			chainOf("any-rerank", "fail-rerank", "mock-model"),
			chainOf("any-embed", "fail-embeddings", "mock-model"),
			chainOf("any-preload", "any-broken-chat", "any-chat"),
			chainOf("any-assistant", "any-broken-chat", "any-chat"),
			pipeline("any-pipeline-a", nil), pipeline("any-pipeline-b", nil),
			chainOf("any-pipeline", "any-pipeline-a", "any-pipeline-b"),
			chainOf("any-pipeline-scorer", "any-broken-scorer", "mock-classifier"),
			pipeline("any-pipeline-classified", map[string]any{"classifier": map[string]any{
				"enabled": true, "model": "any-pipeline-scorer", "threshold": 0.6,
				"fallback": map[string]any{"mode": "reply", "reply": "Say again?"},
				"options": []map[string]any{
					{"id": "up", "description": "the user asks the drone to fly up", "reply": "Going up."},
					{"id": "greeting", "description": "the user greets the assistant", "reply": "Hello."},
				},
			}}),
		}
		for _, name := range []string{"any-systemone", "any-decider"} {
			broke := broken("any-broken-"+name, "decisions")
			broke["backend"] = "llama-cpp"
			cfgs = append(cfgs, broke, chainOf(name, "any-broken-"+name, "mm-decision"))
		}
		speaker := real("any-speaker", "speaker_recognition")
		cfgs = append(cfgs,
			decisionRouterConfig("any-decision-router", "decisions", "any-decider"),
			broken("any-broken-voice", "speaker_recognition"), speaker,
			chainOf("any-voice", "any-broken-voice", "any-speaker"),
			pipeline("any-pipeline-gated", map[string]any{"voice_recognition": map[string]any{
				"model": "any-voice", "mode": "verify", "threshold": 0.25, "when": "every", "on_reject": "drop_event",
				"references": []map[string]any{{"name": "e2e-speaker", "audio": filepath.Join(modelsPath, "e2e-voice-ref.wav")}},
			}}),
		)
		registerModelConfigs(cfgs...)
		Eventually(func() string { return chainActive("any-candidate") }, 10*time.Second, 200*time.Millisecond).
			Should(Equal("any-broken-chat"))
	})

	It("serves a router candidate that is a chain", func() {
		resp := chat("any-router-candidate", "ROUTE_HINT=code-generation write a loop")
		Expect(resp.Header.Get("X-LocalAI-Served-Model")).To(Equal("any-chat"))
		expectOK(resp)
	})

	It("serves a router fallback that is a chain", func() {
		resp := chat("any-router-fallback", "hello there")
		Expect(resp.Header.Get("X-LocalAI-Served-Model")).To(Equal("any-chat"))
		expectOK(resp)
	})

	It("classifies with a classifier_model that is a chain", func() {
		body := expectOK(chat("any-router-classifier", "ROUTE_HINT=code-generation write a loop"))
		Expect(body).To(ContainSubstring("mock"))
		Expect(chainActive("any-classifier")).To(Equal("any-scorer"))
	})

	It("answers the router decision endpoint for a chain classifier", func() {
		expectOK(postRoot("/api/router/decide", map[string]any{"router": "any-router-classifier", "input": "ROUTE_HINT=code-generation go"}))
	})

	It("scores with a chain", func() {
		expectOK(postRoot("/api/score", map[string]any{"model": "any-score", "prompt": "p", "candidates": []string{"a", "b"}}))
		Expect(chainActive("any-score")).To(Equal("any-scorer"))
	})

	It("binds a scorer, a reranker, an embedder and a token counter to chains", func() {
		ctx := context.Background()
		scored, err := localAIApp.Scorer("any-scorer-direct").Score(ctx, "p", 0, []string{"a"})
		Expect(err).ToNot(HaveOccurred())
		Expect(scored).To(HaveLen(1))
		ranked, err := localAIApp.Reranker("any-rerank").Rerank(ctx, "q", []string{"a", "b"})
		Expect(err).ToNot(HaveOccurred())
		Expect(ranked).ToNot(BeEmpty())
		vec, err := localAIApp.Embedder("any-embed").Embed(ctx, "hi")
		Expect(err).ToNot(HaveOccurred())
		Expect(vec).ToNot(BeEmpty())
		tokens, err := localAIApp.TokenCounter("any-scorer-direct")(ctx, "hello world")
		Expect(err).ToNot(HaveOccurred())
		Expect(tokens).To(BeNumerically(">", 0))
		Expect(chainActive("any-scorer-direct")).To(Equal("any-scorer"))
		Expect(chainActive("any-rerank")).To(Equal("mock-model"))
		Expect(chainActive("any-embed")).To(Equal("mock-model"))
		fp, err := localAIApp.EmbedderFingerprint("any-embed")
		Expect(err).ToNot(HaveOccurred())
		Expect(fp).ToNot(BeEmpty())
	})

	It("redacts with a PII detector that is a chain", func() {
		body := expectOK(postRoot("/api/pii/redact", map[string]any{"text": "the SECRET is here", "detectors": []string{"any-pii"}}))
		Expect(body).ToNot(ContainSubstring("the SECRET is"))
		Expect(chainActive("any-pii")).To(Equal("any-ner"))
	})

	It("serves a chain over the Responses websocket", func() {
		conn, err := dialWS()
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = conn.Close() }()
		Expect(conn.WriteJSON(map[string]any{
			"type":  "response.create",
			"model": "any-responses",
			"input": []map[string]any{{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "Hello"}}}},
		})).To(Succeed())
		events := readAllEvents(conn)
		Expect(events).ToNot(BeEmpty())
		types := make([]string, len(events))
		for i, ev := range events {
			types[i] = ev.Type
		}
		Expect(types).To(ContainElement("response.output_text.delta"))
		Expect(types[len(types)-1]).To(Equal("response.completed"), "%v", types)
		for i := 1; i < len(events); i++ {
			Expect(events[i].SequenceNumber).To(BeNumerically(">", events[i-1].SequenceNumber))
		}
	})

	It("compresses a chat history with a chain", func() {
		summarizer := compressionservice.NewInferenceSummarizer(localAIApp.ModelConfigLoader(), localAIApp.ModelLoader(), localAIApp.ApplicationConfig(), localAIApp.FailoverManager())
		summary, _, err := summarizer.Summarize(context.Background(), "any-compressor", []schema.Message{{Role: "user", Content: "hi"}}, 64)
		Expect(err).ToNot(HaveOccurred())
		Expect(summary).ToNot(BeEmpty())
		Expect(chainActive("any-compressor")).To(Equal("any-chat"))
	})

	It("transforms audio over the websocket with a chain", func() {
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+anthropicBaseURL[len("http"):]+"/audio/transformations/stream", nil)
		Expect(err).ToNot(HaveOccurred())
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		defer func() { _ = conn.Close() }()
		Expect(conn.WriteJSON(map[string]any{"type": "session.update", "model": "any-transforms"})).To(Succeed())
		Expect(conn.WriteMessage(websocket.BinaryMessage, make([]byte, 2048))).To(Succeed())
		Expect(conn.SetReadDeadline(time.Now().Add(30 * time.Second))).To(Succeed())
		mt, payload, err := conn.ReadMessage()
		Expect(err).ToNot(HaveOccurred())
		Expect(mt).To(Equal(websocket.BinaryMessage), string(payload))
		Expect(chainActive("any-transforms")).To(Equal("any-transform"))
	})

	It("preloads a chain through its failover plan", func() {
		body := expectOK(postRoot("/backend/load", map[string]any{"model": "any-preload"}))
		Expect(body).To(ContainSubstring("any-chat"))
	})

	It("answers systemone with a chain", func() {
		expectOK(postJSONTo("/systemone", map[string]any{"model": "any-systemone", "state": map[string]any{}, "questions": map[string]any{"q": map[string]any{"type": "noul"}}}))
		Expect(chainActive("any-systemone")).To(Equal("mm-decision"))
	})

	It("routes with a decision classifier that is a chain", func() {
		expectOK(postRoot("/api/router/decide", map[string]any{"router": "any-decision-router", "input": "red"}))
		Expect(chainActive("any-decider")).To(Equal("mm-decision"))
	})

	It("gates a realtime session with a voice recognition chain", func() {
		conn := connectWS("any-pipeline-gated")
		defer func() { _ = conn.Close() }()
		evt := readServerEvent(conn, 30*time.Second)
		Expect(evt["type"]).To(Equal("session.created"), "%v", evt)
		Expect(chainActive("any-voice")).To(Equal("any-speaker"))
	})

	It("loads a chain for the assistant", func() {
		out, err := localAIApp.LocalAIAssistant().Executor().ExecuteTool(context.Background(), "load_model", `{"model":"any-assistant"}`)
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(ContainSubstring("any-chat"))
	})

	It("starts a realtime session on a chain of pipelines", func() {
		conn := connectWS("any-pipeline")
		defer func() { _ = conn.Close() }()
		evt := readServerEvent(conn, 30*time.Second)
		Expect(evt["type"]).To(Equal("session.created"), "%v", evt)
	})

	It("classifies a realtime turn with a scoring model that is a chain", func() {
		conn := connectWS("any-pipeline-classified")
		defer func() { _ = conn.Close() }()
		drainUntil(conn, "session.created", 30*time.Second)
		sendClientEvent(conn, map[string]any{"type": "conversation.item.create", "item": map[string]any{
			"type": "message", "role": "user",
			"content": []map[string]any{{"type": "input_text", "text": "ROUTE_HINT=up fly up"}},
		}})
		sendClientEvent(conn, map[string]any{"type": "response.create", "response": map[string]any{"output_modalities": []string{"text"}}})
		result := drainUntil(conn, "localai.classifier.result", 30*time.Second)
		Expect(result["chosen_id"]).To(Equal("up"), "%v", result)
		Expect(chainActive("any-pipeline-scorer")).To(Equal("mock-classifier"))
	})
})
