package filter_test

import (
	"context"
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/filter"
)

func TestFilter(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Filter step")
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, filter.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(filter.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

var _ = Describe("Filter", func() {
	ctx := context.Background()

	Describe("conformance", func() {
		nodetest.RunKindSuite(registry(), filter.Kind, func() node.Env { return node.Env{} }, func() []nodetest.Sample {
			return nodetest.LoadSamples("testdata")
		})
	})

	It("takes the first segment of each condition path and gives what came in", func() {
		in, out := load(`{"when":[{"path":"message.from.address","op":"exists"},{"path":"size","type":"number","op":"gt","value":"1"}]}`).Ports(node.Env{})
		Expect(in).To(Equal([]fields.Field{{Path: "message", Type: fields.Any}, {Path: "size", Type: fields.Number}}))
		Expect(out).To(Equal([]fields.Field{{Path: filter.Passed, Type: fields.Record}}))
	})

	It("on a list, takes the input that holds it and gives the kept items and their count", func() {
		in, out := load(`{"items":"result.messages","when":[{"path":"from.address","op":"exists"}]}`).Ports(node.Env{})
		Expect(in).To(Equal([]fields.Field{{Path: "result", Type: fields.Any}}))
		Expect(out).To(Equal([]fields.Field{{Path: filter.Items, Type: fields.List}, {Path: filter.Count, Type: fields.Number}}))
		in, _ = load(`{"items":"people","when":[{"path":"name","op":"exists"}]}`).Ports(node.Env{})
		Expect(in).To(Equal([]fields.Field{{Path: "people", Type: fields.List}}))
	})

	It("holds when any condition holds, with any", func() {
		c := load(`{"any":true,"when":[{"path":"from","op":"is","value":"ann@example.com"},{"path":"from","op":"is","value":"sam@example.com"}]}`)
		res, err := c.Run(ctx, node.Env{}, node.Values{"from": "sam@example.com"})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Skip).To(BeEmpty())
		res, err = c.Run(ctx, node.Env{}, node.Values{"from": "bob@example.com"})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Skip).To(ConsistOf(filter.Passed))
	})

	It("has no effects", func() {
		Expect(load(`{"when":[{"path":"x","op":"exists"}]}`).Effects(node.Env{})).To(Equal(node.Effects{}))
	})

	It("fails a run whose list is not a list", func() {
		_, err := load(`{"items":"x","when":[{"path":"a","op":"exists"}]}`).Run(ctx, node.Env{}, node.Values{"x": "text"})
		Expect(err).To(MatchError(ContainSubstring("not a list")))
	})

	It("gives an empty list for a list that is missing, and stops the run", func() {
		res, err := load(`{"items":"x","when":[{"path":"a","op":"exists"}]}`).Run(ctx, node.Env{}, node.Values{})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Skip).To(ConsistOf(filter.Items, filter.Count))
	})

	DescribeTable("reports problems",
		func(raw, code string) {
			Expect(load(raw).Validate(node.Env{})).To(ContainElement(HaveField("Code", code)))
		},
		Entry("no condition", `{"when":[]}`, "filter.no_condition"),
		Entry("bad pattern", `{"when":[{"path":"x","op":"matches","value":"("}]}`, "filter.bad_condition"),
		Entry("bad list path", `{"items":"a..b","when":[{"path":"x","op":"exists"}]}`, "filter.bad_items"),
	)

	It("refuses more conditions than the limit", func() {
		var c filter.Config
		for range filter.MaxConditions + 1 {
			c.When = append(c.When, fields.Condition{Path: "x", Op: fields.Exists})
		}
		raw, _ := json.Marshal(c)
		Expect(load(string(raw)).Validate(node.Env{})).To(ContainElement(HaveField("Code", "filter.too_many")))
	})
})
