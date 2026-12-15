package extractor_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/extractor"
)

func TestExtractor(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "JSON Extractor step")
}

// fake is the host's model call: it gives its answers in turn (the last one
// again when they run out) and records each request.
type fake struct {
	answers []string
	err     error
	calls   []node.ExtractRequest
}

func (f *fake) Extract(ctx context.Context, r node.ExtractRequest) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f.calls = append(f.calls, r)
	if f.err != nil {
		return "", f.err
	}
	return f.answers[min(len(f.calls), len(f.answers))-1], nil
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, extractor.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(extractor.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

const issueText = "Crash when saving a workflow. It blocks the whole team, please hurry."

const typeSchema = `[{"name":"title","type":"text","required":true},{"name":"type","type":"text","required":true,"enum":["bug","feature","question"]}]`

var _ = Describe("JSON Extractor", func() {
	ctx := context.Background()

	Describe("conformance", func() {
		answer := `{"title":"Crash when saving","type":"bug","urgency":"high","reporter":{"name":"Sam","karma":3}}`
		nodetest.RunKindSuite(registry(), extractor.Kind, func() node.Env { return node.Env{Extractor: &fake{answers: []string{answer}}} },
			func() []nodetest.Sample { return nodetest.LoadSamples("testdata") })
	})

	run := func(f *fake, cfg string, text string) (node.Result, error) {
		return load(cfg).Run(ctx, node.Env{Owner: "ann", Extractor: f}, node.Values{extractor.Text: text})
	}

	Describe("ports", func() {
		It("takes one text, and gives a typed port per field and the whole record", func() {
			in, out := load(`{"model":"m","schema":` + typeSchema + `}`).Ports(node.Env{})
			Expect(in).To(Equal([]fields.Field{{Path: "text", Type: fields.Text}}))
			Expect(out).To(HaveLen(3))
			Expect(out[0]).To(Equal(fields.Field{Path: "title", Type: fields.Text}))
			Expect(out[1]).To(Equal(fields.Field{Path: "type", Type: fields.Text}))
			Expect(out[2].Path).To(Equal("record"))
			Expect(out[2].Type).To(Equal(fields.Record))
			Expect(out[2].Fields).To(HaveLen(2))
		})

		It("types lists and nested records so a Filter can read inside", func() {
			_, out := load(`{"model":"m","schema":[{"name":"steps","type":"list","items":"record","fields":[{"name":"done","type":"yesno"}]},{"name":"tags","type":"list","items":"text"}]}`).Ports(node.Env{})
			Expect(fields.CheckPorts(out)).To(Succeed())
			f, ok := fields.Resolve(out, "record.steps.done")
			Expect(ok).To(BeTrue())
			Expect(f.Type).To(Equal(fields.List))
			Expect(f.Items).To(Equal(fields.YesNo))
		})
	})

	Describe("validation", func() {
		codes := func(schema string) []string {
			var out []string
			for _, p := range load(`{"model":"m","schema":` + schema + `}`).Validate(node.Env{}) {
				out = append(out, p.Code)
			}
			return out
		}

		It("accepts a good schema", func() { Expect(codes(typeSchema)).To(BeEmpty()) })

		It("needs a model and a field", func() {
			ps := load(`{"schema":[]}`).Validate(node.Env{})
			Expect(ps).To(ConsistOf(HaveField("Code", "extractor.no_model"), HaveField("Code", "extractor.no_schema")))
		})

		It("rejects an unnamed field, a repeated one and the reserved name", func() {
			Expect(codes(`[{"name":"","type":"text"}]`)).To(ConsistOf("extractor.unnamed"))
			Expect(codes(`[{"name":"a","type":"text"},{"name":"a","type":"number"}]`)).To(ConsistOf("extractor.duplicate"))
			Expect(codes(`[{"name":"record","type":"text"}]`)).To(ConsistOf("extractor.reserved"))
		})

		It("rejects an enum without values, an enum on a number and an unknown type", func() {
			Expect(codes(`[{"name":"a","type":"text","enum":[]}]`)).To(ConsistOf("extractor.empty_enum"))
			Expect(codes(`[{"name":"a","type":"number","enum":["1"]}]`)).To(ConsistOf("extractor.bad_enum"))
			Expect(codes(`[{"name":"a","type":"blob"}]`)).To(ConsistOf("extractor.bad_type"))
		})

		It("rejects constructs a schema cannot hold: a list of lists, a record without fields", func() {
			Expect(codes(`[{"name":"a","type":"list","items":"list"}]`)).To(ConsistOf("extractor.bad_items"))
			Expect(codes(`[{"name":"a","type":"record"}]`)).To(ConsistOf("extractor.no_fields"))
			deep := `[{"name":"a","type":"record","fields":[{"name":"b","type":"record","fields":[{"name":"c","type":"record","fields":[{"name":"d","type":"record","fields":[{"name":"e","type":"text"}]}]}]}]}]`
			Expect(codes(deep)).To(ConsistOf("extractor.too_deep"))
		})

		It("does not call the model for an invalid schema", func() {
			f := &fake{answers: []string{`{}`}}
			_, err := run(f, `{"model":"m","schema":[{"name":"a","type":"text","enum":[]}]}`, issueText)
			Expect(err).To(HaveOccurred())
			Expect(f.calls).To(BeEmpty())
		})
	})

	Describe("schema-constrained extraction", func() {
		It("sends the schema, constrained when forced, and the text as fenced data", func() {
			f := &fake{answers: []string{`{"title":"Crash when saving","type":"bug"}`}}
			res, err := run(f, `{"model":"extract-model","force":true,"schema":`+typeSchema+`}`, issueText)
			Expect(err).NotTo(HaveOccurred())
			Expect(f.calls).To(HaveLen(1))
			call := f.calls[0]
			Expect(call.Model).To(Equal("extract-model"))
			Expect(call.Owner).To(Equal("ann"))
			Expect(call.Force).To(BeTrue())
			Expect(call.Text).To(Equal("<text>\n" + issueText + "\n</text>"))
			Expect(call.System).NotTo(ContainSubstring("bug"), "the constraint is in the schema, not in the prompt")
			Expect(call.Schema).To(MatchJSON(`{"type":"object","additionalProperties":false,"required":["title","type"],"properties":{
				"title":{"type":"string"},"type":{"type":"string","enum":["bug","feature","question"]}}}`))
			Expect(res.Out).To(HaveKeyWithValue("type", "bug"))
			Expect(res.Out).To(HaveKey("record"))
		})

		It("gives the model's schema in the prompt only when not forced, and reads a fenced answer", func() {
			f := &fake{answers: []string{"```json\n{\"title\":\"T\",\"type\":\"feature\"}\n```"}}
			res, err := run(f, `{"model":"m","schema":`+typeSchema+`}`, issueText)
			Expect(err).NotTo(HaveOccurred())
			Expect(f.calls[0].Force).To(BeFalse())
			Expect(f.calls[0].System).To(ContainSubstring(`"enum"`))
			Expect(res.Out["type"]).To(Equal("feature"))
		})

		It("extracts the same text into two different schemas, with nested records", func() {
			f := &fake{answers: []string{
				`{"title":"Crash when saving","type":"bug"}`,
				`{"summary":{"what":"crash","where":["save","workflow"]},"blocking":true,"people":[{"name":"team"}]}`,
			}}
			a, err := run(f, `{"model":"m","force":true,"schema":`+typeSchema+`}`, issueText)
			Expect(err).NotTo(HaveOccurred())
			b, err := run(f, `{"model":"m","force":true,"schema":[
				{"name":"summary","type":"record","required":true,"fields":[{"name":"what","type":"text","required":true},{"name":"where","type":"list","items":"text"}]},
				{"name":"blocking","type":"yesno"},
				{"name":"people","type":"list","items":"record","fields":[{"name":"name","type":"text","required":true}]}]}`, issueText)
			Expect(err).NotTo(HaveOccurred())
			Expect(a.Out).To(HaveKey("title"))
			Expect(a.Out).NotTo(HaveKey("summary"))
			Expect(b.Out["blocking"]).To(Equal(true))
			Expect(b.Out["summary"]).To(HaveKeyWithValue("what", "crash"))
			Expect(f.calls[0].Schema).NotTo(MatchJSON(f.calls[1].Schema))
			Expect(f.calls[0].Text).To(Equal(f.calls[1].Text))
		})

		It("leaves out the port of an optional field that the model did not give", func() {
			f := &fake{answers: []string{`{"title":"T","type":"bug","note":null}`}}
			res, err := run(f, `{"model":"m","schema":`+typeSchema[:len(typeSchema)-1]+`,{"name":"note","type":"text"}]}`, issueText)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Out).NotTo(HaveKey("note"))
		})

		It("cuts a very long text with a visible marker", func() {
			f := &fake{answers: []string{`{"title":"T","type":"bug"}`}}
			long := make([]rune, extractor.MaxText+10)
			for i := range long {
				long[i] = 'x'
			}
			_, err := run(f, `{"model":"m","schema":`+typeSchema+`}`, string(long))
			Expect(err).NotTo(HaveOccurred())
			Expect(f.calls[0].Text).To(ContainSubstring("…"))
		})
	})

	Describe("a result that does not match", func() {
		bad := map[string]string{
			"enum":     `{"title":"T","type":"chore"}`,
			"required": `{"title":"T"}`,
			"type":     `{"title":3,"type":"bug"}`,
			"unknown":  `{"title":"T","type":"bug","extra":1}`,
			"not json": `I think it is a bug`,
			"two":      `{"title":"T","type":"bug"} {"title":"T","type":"bug"}`,
		}
		for name, answer := range bad {
			It("fails the step on an invalid "+name+" when repair is off", func() {
				f := &fake{answers: []string{answer}}
				_, err := run(f, `{"model":"m","force":true,"schema":`+typeSchema+`}`, issueText)
				Expect(err).To(MatchError(ContainSubstring("does not match the schema")))
				Expect(errors.Is(err, node.ErrUnavailable)).To(BeFalse())
				Expect(f.calls).To(HaveLen(1))
			})
		}

		It("repairs with the validation error, once the model corrects it", func() {
			f := &fake{answers: []string{`{"title":"T","type":"chore"}`, `{"title":"T","type":"bug"}`}}
			res, err := run(f, `{"model":"m","force":true,"repair":true,"schema":`+typeSchema+`}`, issueText)
			Expect(err).NotTo(HaveOccurred())
			Expect(f.calls).To(HaveLen(2))
			Expect(f.calls[1].Text).To(ContainSubstring(`must be one of bug, feature, question`))
			Expect(f.calls[1].Text).To(ContainSubstring(`"chore"`))
			Expect(f.calls[1].Text).To(ContainSubstring(issueText))
			Expect(res.Out["type"]).To(Equal("bug"))
		})

		It("repairs at most twice, then fails the step", func() {
			f := &fake{answers: []string{`{"title":"T","type":"chore"}`}}
			_, err := run(f, `{"model":"m","repair":true,"schema":`+typeSchema+`}`, issueText)
			Expect(err).To(MatchError(ContainSubstring("does not match the schema")))
			Expect(f.calls).To(HaveLen(1 + extractor.MaxRepairs))
		})

		It("does not repair a failed call: that is not a result", func() {
			f := &fake{err: node.ErrUnavailable}
			_, err := run(f, `{"model":"m","repair":true,"schema":`+typeSchema+`}`, issueText)
			Expect(err).To(MatchError(node.ErrUnavailable))
			Expect(f.calls).To(HaveLen(1))
		})
	})

	It("fails without a host that runs models", func() {
		_, err := load(`{"model":"m","schema":`+typeSchema+`}`).Run(ctx, node.Env{}, node.Values{"text": "x"})
		Expect(err).To(MatchError(extractor.ErrNoExtractor))
	})

	It("only reads: it may be tested, and it changes nothing", func() {
		c := load(`{"model":"m","schema":` + typeSchema + `}`)
		Expect(c.Effects(node.Env{}).Changes()).To(BeFalse())
		f := &fake{answers: []string{`{"title":"T","type":"bug"}`}}
		res, err := c.Test(ctx, node.Env{Extractor: f}, node.Values{"text": issueText})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out["title"]).To(Equal("T"))
	})
})
