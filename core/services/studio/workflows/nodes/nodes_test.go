package nodes_test

import (
	"context"
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes"
)

type model struct {
	extract string
	choice  string
	score   float64
	seen    []*schema.SystemOneRequest
}

func (m *model) Extract(context.Context, node.ExtractRequest) (string, error) { return m.extract, nil }

func (m *model) Decide(_ context.Context, _ string, req *schema.SystemOneRequest) (*schema.SystemOneResponse, error) {
	m.seen = append(m.seen, req)
	return &schema.SystemOneResponse{Answers: map[string]schema.SystemOneAnswer{
		"route":   {Type: "choice", Choice: &m.choice},
		"urgency": {Type: "score", Score: &m.score},
	}}, nil
}

func TestNodes(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workflow kinds")
}

var _ = Describe("Registry", func() {
	It("holds every kind once, with a translation key", func() {
		kinds := nodes.Registry().Kinds()
		ids := make([]string, len(kinds))
		for i, k := range kinds {
			ids[i] = k.Kind
			Expect(k.Label).To(HavePrefix("automations.kinds."))
		}
		Expect(ids).To(Equal([]string{"addon", "agent", "decision", "extractor", "filter", "inbox", "paths", "send", "start"}))
	})
})

var _ = Describe("Agent output through the Decision into a Filter", func() {
	ctx := context.Background()
	const decide = `{"model":"d","questions":[
		{"id":"route","type":"choice","instructions":"where","options":[{"key":"bug"},{"key":"feature"}]},
		{"id":"urgency","type":"score","instructions":"how urgent","levels":["low","high"]}]}`
	const gate = `{"when":[{"path":"route","type":"text","op":"is","value":"bug"},{"path":"urgency","type":"number","op":"gt","value":"0.5"}]}`

	cfg := func(kind, raw string) node.Config {
		c, err := nodes.Registry().Load(kind, 0, json.RawMessage(raw))
		Expect(err).NotTo(HaveOccurred())
		return c
	}
	// flow runs the agent's plain text through the Decision and its answers
	// through the Filter, as the engine links the ports.
	flow := func(m *model, text string) node.Result {
		env := node.Env{Decider: m, Extractor: m}
		d, err := cfg("decision", decide).Run(ctx, env, node.Values{"input": text})
		Expect(err).NotTo(HaveOccurred())
		f, err := cfg("filter", gate).Run(ctx, env, node.Values{"route": d.Out["route"], "urgency": d.Out["urgency"]})
		Expect(err).NotTo(HaveOccurred())
		return f
	}

	It("lets a bug above the threshold through", func() {
		m := &model{choice: "bug", score: 0.8}
		Expect(flow(m, "The app crashes on save.").Skip).To(BeEmpty())
		Expect(string(m.seen[0].State)).To(Equal(`{"input":"The app crashes on save."}`))
	})

	It("stops a mismatch on each field separately, including a score just below the threshold", func() {
		Expect(flow(&model{choice: "feature", score: 0.9}, "x").Skip).To(ConsistOf("passed"))
		Expect(flow(&model{choice: "bug", score: 0.49}, "x").Skip).To(ConsistOf("passed"))
	})

	It("reads the record of a JSON Extractor in the same way", func() {
		m := &model{extract: `{"title":"Crash","type":"bug"}`, choice: "bug", score: 0.9}
		env := node.Env{Decider: m, Extractor: m}
		x, err := cfg("extractor", `{"model":"e","force":true,"schema":[{"name":"title","type":"text","required":true},{"name":"type","type":"text","enum":["bug","feature"]}]}`).
			Run(ctx, env, node.Values{"text": "Crash on save"})
		Expect(err).NotTo(HaveOccurred())
		_, err = cfg("decision", decide).Run(ctx, env, node.Values{"input": x.Out["record"]})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(m.seen[0].State)).To(MatchJSON(`{"title":"Crash","type":"bug"}`))
	})
})
