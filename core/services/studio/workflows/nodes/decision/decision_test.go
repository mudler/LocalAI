package decision_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/decision"
)

func TestDecision(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Decision step")
}

func ptr[T any](v T) *T { return &v }

// fake is the native runner: it gives the answers it holds and records the
// model and the request of each call.
type fake struct {
	answers map[string]schema.SystemOneAnswer
	err     error
	models  []string
	reqs    []*schema.SystemOneRequest
}

func (f *fake) Decide(ctx context.Context, model string, req *schema.SystemOneRequest) (*schema.SystemOneResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.models, f.reqs = append(f.models, model), append(f.reqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return &schema.SystemOneResponse{Model: model, Answers: f.answers}, nil
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, decision.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(decision.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

const triage = `{"model":"decide-model","questions":[
  {"id":"route","type":"choice","instructions":"Where does this go?","options":[{"key":"bug","description":"a defect"},{"key":"feature"}]},
  {"id":"urgency","type":"score","instructions":"How urgent?","levels":["not urgent","urgent","on fire"]}]}`

func good() map[string]schema.SystemOneAnswer {
	return map[string]schema.SystemOneAnswer{
		"route":   {Type: "choice", Choice: ptr("bug"), Confidence: ptr(0.9)},
		"urgency": {Type: "score", Score: ptr(0.0), Confidence: ptr(0.0)},
	}
}

var _ = Describe("Decision", func() {
	ctx := context.Background()

	Describe("conformance", func() {
		nodetest.RunKindSuite(registry(), decision.Kind, func() node.Env { return node.Env{Decider: &fake{answers: good()}} },
			func() []nodetest.Sample { return nodetest.LoadSamples("testdata") })
	})

	run := func(f *fake, cfg string, in any) (node.Result, error) {
		return load(cfg).Run(ctx, node.Env{Decider: f}, node.Values{decision.Input: in})
	}

	Describe("State", func() {
		It("wraps a text as JSON state", func() {
			s, err := decision.State("The app crashes.")
			Expect(err).NotTo(HaveOccurred())
			Expect(s).To(Equal(map[string]any{"input": "The app crashes."}))
		})
		It("uses a record as it is", func() {
			rec := map[string]any{"type": "bug", "title": "T"}
			s, err := decision.State(rec)
			Expect(err).NotTo(HaveOccurred())
			Expect(s).To(Equal(rec))
		})
		It("wraps other values, and refuses nothing to read", func() {
			s, err := decision.State([]any{"a"})
			Expect(err).NotTo(HaveOccurred())
			Expect(s).To(Equal(map[string]any{"input": []any{"a"}}))
			for _, v := range []any{nil, "", "  ", map[string]any{}} {
				_, err := decision.State(v)
				Expect(err).To(HaveOccurred())
			}
		})
	})

	Describe("the native request", func() {
		It("carries the text as JSON state, the model and the questions by id", func() {
			f := &fake{answers: good()}
			_, err := run(f, triage, "The app crashes.")
			Expect(err).NotTo(HaveOccurred())
			Expect(f.models).To(Equal([]string{"decide-model"}))
			req := f.reqs[0]
			Expect(req.State).To(MatchJSON(`{"input":"The app crashes."}`))
			Expect(req.Questions).To(HaveLen(2))
			route := req.Questions["route"]
			Expect(route.Type).To(Equal("choice"))
			Expect(route.Instructions).To(MatchJSON(`"Where does this go?"`))
			Expect(route.Criteria).To(MatchJSON(`{"bug":"a defect","feature":""}`))
			urgency := req.Questions["urgency"]
			Expect(urgency.Type).To(Equal("score"))
			Expect(urgency.Criteria).To(MatchJSON(`["not urgent","urgent","on fire"]`))
		})

		It("carries an extractor record as it is", func() {
			f := &fake{answers: good()}
			_, err := run(f, triage, map[string]any{"title": "Crash", "type": "bug"})
			Expect(err).NotTo(HaveOccurred())
			Expect(f.reqs[0].State).To(MatchJSON(`{"title":"Crash","type":"bug"}`))
		})

		It("asks an extraction as a native noul question", func() {
			f := &fake{answers: map[string]schema.SystemOneAnswer{"who": {Type: "noul", Noul: ptr(0.8), Entities: []schema.SystemOneEntity{{Text: "Sam", Confidence: 0.7}}}}}
			_, err := run(f, `{"model":"m","questions":[{"id":"who","type":"extract","instructions":"the reporter"}]}`, "Sam reports a crash")
			Expect(err).NotTo(HaveOccurred())
			Expect(f.reqs[0].Questions["who"].Type).To(Equal("noul"))
			Expect(f.reqs[0].Questions["who"].Criteria).To(BeEmpty())
		})
	})

	Describe("the outputs", func() {
		It("merges the answers into a copy of a text state, and gives each answer and the details", func() {
			res, err := run(&fake{answers: good()}, triage, "The app crashes.")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Out["route"]).To(Equal("bug"))
			Expect(res.Out["urgency"]).To(Equal(0.0)) // zero is a score
			Expect(res.Out["json"]).To(Equal(map[string]any{"input": "The app crashes.", "route": "bug", "urgency": 0.0}))
			details := res.Out["details"].(map[string]any)
			Expect(details["route"]).To(Equal(map[string]any{"confidence": 0.9}))
			Expect(details["urgency"]).To(HaveKeyWithValue("confidence", 0.0)) // zero confidence is kept
		})

		It("merges into a copy of a record without changing the record", func() {
			rec := map[string]any{"title": "Crash", "type": "bug"}
			res, err := run(&fake{answers: good()}, triage, rec)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Out["json"]).To(Equal(map[string]any{"title": "Crash", "type": "bug", "route": "bug", "urgency": 0.0}))
			Expect(rec).To(Equal(map[string]any{"title": "Crash", "type": "bug"}))
		})

		It("keeps an absent confidence apart from zero", func() {
			a := good()
			a["route"] = schema.SystemOneAnswer{Type: "choice", Choice: ptr("feature")}
			res, err := run(&fake{answers: a}, triage, "x")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Out["details"].(map[string]any)["route"]).To(BeEmpty())
		})

		It("gives typed ports for the questions, the merged json and the details", func() {
			_, out := load(triage).Ports(node.Env{})
			Expect(fields.CheckPorts(out)).To(Succeed())
			types := map[string]fields.Type{}
			for _, f := range out {
				types[f.Path] = f.Type
			}
			Expect(types).To(Equal(map[string]fields.Type{"route": fields.Text, "urgency": fields.Number, "json": fields.Record, "details": fields.Record}))
			f, ok := fields.Resolve(out, "details.urgency.confidence")
			Expect(ok).To(BeTrue())
			Expect(f.Type).To(Equal(fields.Number))
		})
	})

	Describe("extraction", func() {
		cfg := `{"model":"m","questions":[{"id":"who","type":"extract","instructions":"the reporter","required":true}]}`
		optional := `{"model":"m","questions":[{"id":"who","type":"extract","instructions":"the reporter"}]}`

		It("takes the text of the highest-confidence span and keeps every span", func() {
			a := map[string]schema.SystemOneAnswer{"who": {Type: "noul", Entities: []schema.SystemOneEntity{
				{Text: "Ann", Start: 0, End: 3, Confidence: 0.4}, {Text: "Sam", Start: 10, End: 13, Confidence: 0.9}, {Text: "Bob", Start: 20, End: 23, Confidence: 0.6}}}}
			res, err := run(&fake{answers: a}, cfg, "Ann Sam Bob")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Out["who"]).To(Equal("Sam"))
			d := res.Out["details"].(map[string]any)["who"].(map[string]any)
			Expect(d["entities"]).To(HaveLen(3))
			Expect(d["confidence"]).To(BeNumerically("~", 0.9, 1e-6))
		})

		It("omits an optional extraction that found nothing, and fails a required one", func() {
			none := map[string]schema.SystemOneAnswer{"who": {Type: "noul"}}
			res, err := run(&fake{answers: none}, optional, "x")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Out).NotTo(HaveKey("who"))
			Expect(res.Out["json"]).NotTo(HaveKey("who"))
			_, err = run(&fake{answers: none}, cfg, "x")
			Expect(err).To(MatchError(ContainSubstring("found no text")))
		})

		It("does not take a probability alone for text", func() {
			prob := map[string]schema.SystemOneAnswer{"who": {Type: "noul", Noul: ptr(0.97)}}
			_, err := run(&fake{answers: prob}, cfg, "x")
			Expect(err).To(MatchError(ContainSubstring("only a probability")))
			res, err := run(&fake{answers: prob}, optional, "x")
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Out).NotTo(HaveKey("who"))
		})
	})

	Describe("a bad answer never reaches a Filter", func() {
		It("fails on a missing answer, a missing choice, an unknown option and a missing score", func() {
			a := good()
			delete(a, "urgency")
			_, err := run(&fake{answers: a}, triage, "x")
			Expect(err).To(MatchError(ContainSubstring(`no answer to "urgency"`)))

			a = good()
			a["route"] = schema.SystemOneAnswer{Type: "choice"}
			_, err = run(&fake{answers: a}, triage, "x")
			Expect(err).To(MatchError(ContainSubstring("not a choice")))

			a = good()
			a["route"] = schema.SystemOneAnswer{Type: "choice", Choice: ptr("chore")}
			_, err = run(&fake{answers: a}, triage, "x")
			Expect(err).To(MatchError(ContainSubstring("not one of its options")))

			a = good()
			a["urgency"] = schema.SystemOneAnswer{Type: "score"}
			_, err = run(&fake{answers: a}, triage, "x")
			Expect(err).To(MatchError(ContainSubstring("no score")))

			a = good()
			a["urgency"] = schema.SystemOneAnswer{Type: "score", Score: ptr(math.NaN())}
			_, err = run(&fake{answers: a}, triage, "x")
			Expect(err).To(HaveOccurred())
		})

		It("passes on the error of the runner, such as a removed model", func() {
			boom := errors.New(`decision model "decide-model" no longer available`)
			_, err := run(&fake{err: boom}, triage, "x")
			Expect(err).To(MatchError(boom))
		})

		It("fails without a host that runs decisions, and on an empty input", func() {
			_, err := load(triage).Run(ctx, node.Env{}, node.Values{"input": "x"})
			Expect(err).To(MatchError(decision.ErrNoDecider))
			f := &fake{answers: good()}
			_, err = run(f, triage, "")
			Expect(err).To(HaveOccurred())
			Expect(f.reqs).To(BeEmpty())
		})

		It("stops when the run is cancelled", func() {
			c, cancel := context.WithCancel(ctx)
			cancel()
			_, err := load(triage).Run(c, node.Env{Decider: &fake{answers: good()}}, node.Values{"input": "x"})
			Expect(err).To(MatchError(context.Canceled))
		})
	})

	Describe("validation", func() {
		codes := func(cfg string) []string {
			var out []string
			for _, p := range load(cfg).Validate(node.Env{}) {
				out = append(out, p.Code)
			}
			return out
		}
		q := func(extra string) string {
			return `{"model":"m","questions":[` + extra + `]}`
		}

		It("accepts the triage config", func() { Expect(codes(triage)).To(BeEmpty()) })
		It("needs a model and a question", func() {
			Expect(codes(`{"questions":[]}`)).To(ConsistOf("decision.no_model", "decision.no_question"))
		})
		It("rejects a duplicate, a reserved and a blank id", func() {
			c := `{"id":"a","type":"extract","instructions":"x"}`
			Expect(codes(q(c + "," + c))).To(ConsistOf("decision.duplicate"))
			Expect(codes(q(`{"id":"json","type":"extract","instructions":"x"}`))).To(ConsistOf("decision.reserved"))
			Expect(codes(q(`{"id":"details","type":"extract","instructions":"x"}`))).To(ConsistOf("decision.reserved"))
			Expect(codes(q(`{"id":"","type":"extract","instructions":"x"}`))).To(ConsistOf("decision.bad_id"))
		})
		It("needs two options, two levels and instructions", func() {
			Expect(codes(q(`{"id":"a","type":"choice","instructions":"x","options":[{"key":"one"}]}`))).To(ConsistOf("decision.few_options"))
			Expect(codes(q(`{"id":"a","type":"choice","instructions":"x","options":[{"key":"one"},{"key":"one"}]}`))).To(ConsistOf("decision.bad_option"))
			Expect(codes(q(`{"id":"a","type":"score","instructions":"x","levels":["low"]}`))).To(ConsistOf("decision.few_levels"))
			Expect(codes(q(`{"id":"a","type":"extract"}`))).To(ConsistOf("decision.no_instructions"))
		})
		It("rejects the literal text type that the native model has no answer for", func() {
			Expect(codes(q(`{"id":"a","type":"text","instructions":"x"}`))).To(ConsistOf("decision.bad_type"))
		})
		It("does not run an invalid config", func() {
			f := &fake{answers: good()}
			_, err := run(f, q(`{"id":"a","type":"text","instructions":"x"}`), "x")
			Expect(err).To(HaveOccurred())
			Expect(f.reqs).To(BeEmpty())
		})
	})
})
