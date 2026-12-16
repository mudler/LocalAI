package start_test

import (
	"context"
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/start"
)

func TestStart(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Start step")
}

type fakeStart struct {
	fs []fields.Field
	ok bool
}

func (f fakeStart) Fields(string, string) ([]fields.Field, bool) { return f.fs, f.ok }

var mailFields = []fields.Field{
	{Path: "message.subject", Type: fields.Text},
	{Path: "message.from", Type: fields.Record, Fields: []fields.Field{{Path: "address", Type: fields.Text}}},
	{Path: "message.size", Type: fields.Number},
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, start.New())
	return r
}

func env(ev node.Values) node.Env {
	return node.Env{Workflow: "w1", Start: fakeStart{fs: mailFields, ok: true}, Event: ev}
}

var _ = Describe("Start", func() {
	event := node.Values{"message": map[string]any{"subject": "Hi", "from": map[string]any{"address": "a@example.com"}}}

	nodetest.RunKindSuite(registry(), start.Kind, func() node.Env { return env(event) },
		func() []nodetest.Sample { return nodetest.LoadSamples("testdata") })

	It("gives the fields of the start, and leaves out those the data lacks", func() {
		c, err := registry().Load(start.Kind, 0, json.RawMessage(`{}`))
		Expect(err).NotTo(HaveOccurred())
		in, out := c.Ports(env(event))
		Expect(in).To(BeEmpty())
		Expect(out).To(Equal(mailFields))
		res, err := c.Run(context.Background(), env(event), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out).To(HaveKeyWithValue("message.subject", "Hi"))
		Expect(res.Out).To(HaveKeyWithValue("message.from", map[string]any{"address": "a@example.com"}))
		Expect(res.Out).NotTo(HaveKey("message.size"))
	})

	It("is a problem when the start is not available", func() {
		c, err := registry().Load(start.Kind, 0, nil)
		Expect(err).NotTo(HaveOccurred())
		ps := c.Validate(node.Env{Start: fakeStart{}})
		Expect(ps).To(HaveLen(1))
		Expect(ps[0].Code).To(Equal("start.unavailable"))
		Expect(c.Validate(node.Env{})[0].Code).To(Equal("start.unknown"))
		_, err = c.Run(context.Background(), node.Env{}, nil)
		Expect(err).To(MatchError(start.ErrNoStart))
	})
})
