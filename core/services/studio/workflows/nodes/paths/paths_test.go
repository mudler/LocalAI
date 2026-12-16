package paths_test

import (
	"context"
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/paths"
)

func TestPaths(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Paths step")
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, paths.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(paths.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

var _ = Describe("Paths", func() {
	Describe("conformance", func() {
		nodetest.RunKindSuite(registry(), paths.Kind, func() node.Env { return node.Env{} }, func() []nodetest.Sample {
			return nodetest.LoadSamples("testdata")
		})
	})

	It("takes its inputs from the first segment of each condition path", func() {
		c := load(`{"paths":[
			{"id":"a","when":[{"path":"message.subject","op":"exists"},{"path":"size","type":"number","op":"gt","value":"1"}]},
			{"id":"b","when":[{"path":"message","type":"record","op":"exists"},{"path":"size","op":"exists"}]}],
			"else":true}`)
		in, out := c.Ports(node.Env{})
		Expect(in).To(Equal([]fields.Field{{Path: "message", Type: fields.Any}, {Path: "size", Type: fields.Number}}), "read by its fields: any value, a record or a list of them")
		Expect(out).To(Equal([]fields.Field{{Path: "a", Type: fields.Record}, {Path: "b", Type: fields.Record}, {Path: paths.Else, Type: fields.Record}}))
	})

	It("tests a field of the items of a list, any item or every item", func() {
		c := load(`{"paths":[{"id":"ours","when":[{"path":"people.address","type":"list","items":"text","op":"contains","value":"@example.com"}]},
			{"id":"all","when":[{"path":"people.address","type":"list","items":"text","op":"contains","value":"@","every":true}]},
			{"id":"none","when":[{"path":"people.address","type":"list","items":"text","op":"contains","value":"@example.com","every":true}]}],"every":true}`)
		in, _ := c.Ports(node.Env{})
		Expect(in).To(Equal([]fields.Field{{Path: "people", Type: fields.Any}}))
		res, err := c.Run(context.Background(), node.Env{}, node.Values{"people": []any{
			map[string]any{"address": "a@example.com"}, map[string]any{"address": "b@other.org"}}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Skip).To(ConsistOf("none"), "an item matches, every item has an @, not every item is ours")
	})

	It("has no effects", func() {
		Expect(load(`{"paths":[{"id":"a","when":[{"path":"x","op":"exists"}]}]}`).Effects(node.Env{})).To(Equal(node.Effects{}))
	})

	DescribeTable("reports problems",
		func(raw, code string) {
			Expect(load(raw).Validate(node.Env{})).To(ContainElement(HaveField("Code", code)))
		},
		Entry("no paths", `{"paths":[]}`, "paths.none"),
		Entry("no id", `{"paths":[{"when":[{"path":"x","op":"exists"}]}]}`, "paths.bad_id"),
		Entry("dotted id", `{"paths":[{"id":"a.b","when":[{"path":"x","op":"exists"}]}]}`, "paths.bad_id"),
		Entry("reserved id", `{"paths":[{"id":"else","when":[{"path":"x","op":"exists"}]}]}`, "paths.reserved_id"),
		Entry("same id twice", `{"paths":[{"id":"a","when":[{"path":"x","op":"exists"}]},{"id":"a","when":[{"path":"x","op":"exists"}]}]}`, "paths.duplicate_id"),
		Entry("no condition", `{"paths":[{"id":"a","when":[]}]}`, "paths.no_condition"),
		Entry("bad pattern", `{"paths":[{"id":"a","when":[{"path":"x","op":"matches","value":"("}]}]}`, "paths.bad_condition"),
	)

	It("refuses more paths than the limit", func() {
		var c paths.Config
		for i := range paths.MaxPaths + 1 {
			c.Paths = append(c.Paths, paths.Path{ID: string(rune('a' + i)), When: []fields.Condition{{Path: "x", Op: fields.Exists}}})
		}
		raw, _ := json.Marshal(c)
		Expect(load(string(raw)).Validate(node.Env{})).To(ContainElement(HaveField("Code", "paths.too_many")))
	})

	It("fails a run whose condition does not compile", func() {
		_, err := load(`{"paths":[{"id":"a","when":[{"path":"x","op":"matches","value":"("}]}]}`).Run(context.Background(), node.Env{}, node.Values{"x": "y"})
		Expect(err).To(MatchError(ContainSubstring(`path "a"`)))
	})
})
