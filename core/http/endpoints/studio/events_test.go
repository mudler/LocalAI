package studio

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

var _ = Describe("eventJSON", func() {
	It("keeps inference IDs call-scoped and sends a false result explicitly", func() {
		ok := false
		for _, tc := range []struct {
			ev      session.Event
			payload string
		}{
			{session.Event{Kind: session.KindInferenceStarted}, `{"kind":"inference_started","run_id":"r","call_id":"c"}`},
			{session.Event{Kind: session.KindInferenceRouted, Node: "worker"}, `{"kind":"inference_routed","run_id":"r","call_id":"c","node":"worker"}`},
			{session.Event{Kind: session.KindInferenceRouted, Node: "worker", NodeName: "gpu-box"}, `{"kind":"inference_routed","run_id":"r","call_id":"c","node":"worker","node_name":"gpu-box"}`},
			{session.Event{Kind: session.KindInferenceFinished, Success: &ok}, `{"kind":"inference_finished","run_id":"r","call_id":"c","success":false}`},
		} {
			tc.ev.RunID, tc.ev.CallID = "r", "c"
			raw, err := json.Marshal(eventJSON(tc.ev))
			Expect(err).NotTo(HaveOccurred())
			Expect(raw).To(MatchJSON(tc.payload))
		}
	})

	It("carries the model, the node and the prompt time of a usage event", func() {
		raw, err := json.Marshal(eventJSON(session.Event{Kind: session.KindUsage, Usage: &session.UsageEvent{
			Used: 1200, Limit: 8192, Completion: 40, TokensPerSecond: 32.5,
			Model: "qwen3-8b", Node: "worker-2", NodeName: "gpu-box", PromptMillis: 180,
		}}))
		Expect(err).ToNot(HaveOccurred())
		var got struct {
			Usage map[string]any `json:"usage"`
		}
		Expect(json.Unmarshal(raw, &got)).To(Succeed())
		Expect(got.Usage).To(HaveKeyWithValue("model", "qwen3-8b"))
		Expect(got.Usage).To(HaveKeyWithValue("node", "worker-2"))
		Expect(got.Usage).To(HaveKeyWithValue("node_name", "gpu-box"))
		Expect(got.Usage).To(HaveKeyWithValue("prompt_ms", BeNumerically("==", 180)))
		Expect(got.Usage).To(HaveKeyWithValue("tokens_per_second", BeNumerically("==", 32.5)))
	})

	It("leaves the new fields out when they are not known", func() {
		raw, err := json.Marshal(eventJSON(session.Event{Kind: session.KindUsage, Usage: &session.UsageEvent{Used: 10, Completion: 2}}))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(raw)).ToNot(ContainSubstring(`"node"`))
		Expect(string(raw)).ToNot(ContainSubstring(`"prompt_ms"`))
		Expect(string(raw)).ToNot(ContainSubstring(`"model"`))
	})
})

var _ = Describe("tool progress eventJSON", func() {
	It("preserves identity and distinguishes zero, unknown, and clear from an ordinary tool event", func() {
		pct := 0
		for _, tc := range []struct {
			event session.Event
			tool  string
		}{
			{session.Event{Kind: session.KindToolStart, IDs: []string{"op"}, Tool: &session.ToolEvent{Name: "search"}}, `{"name":"search","call_id":"op"}`},
			{session.NewToolProgress("op", &session.ToolProgress{Message: "Indexing documents", Percent: &pct}), `{"name":"","call_id":"op","progress":{"message":"Indexing documents","percent":0}}`},
			{session.NewToolProgress("op", &session.ToolProgress{Message: "Indexing documents"}), `{"name":"","call_id":"op","progress":{"message":"Indexing documents"}}`},
			{session.NewToolProgress("op", nil), `{"name":"","call_id":"op","progress":null}`},
			{session.Event{Kind: session.KindToolEnd, IDs: []string{"op"}, Tool: &session.ToolEvent{Name: "search", OK: true}}, `{"name":"search","call_id":"op","ok":true}`},
		} {
			wire := eventJSON(tc.event)
			Expect(wire.IDs).To(BeEmpty())
			Expect(json.Marshal(wire.Tool)).To(MatchJSON(tc.tool))
		}
	})
})
