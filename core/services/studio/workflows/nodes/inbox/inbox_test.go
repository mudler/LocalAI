package inbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/inbox"
)

func TestInbox(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Send to Inbox step")
}

// fakeInbox keeps one row per key, as keyed Inbox rows do.
type fakeInbox struct {
	mu   sync.Mutex
	rows map[string]node.Note
	err  error
}

func (f *fakeInbox) Post(_ context.Context, n node.Note) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if f.rows == nil {
		f.rows = map[string]node.Note{}
	}
	f.rows[n.Key] = n
	return nil
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, inbox.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(inbox.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

var _ = Describe("Send to Inbox", func() {
	ctx := context.Background()

	Describe("conformance", func() {
		nodetest.RunKindSuite(registry(), inbox.Kind,
			func() node.Env { return node.Env{Owner: "u1", Key: "wf:r1:s1:0", Inbox: &fakeInbox{}} },
			func() []nodetest.Sample { return nodetest.LoadSamples("testdata") })
	})

	It("takes one text input per placeholder", func() {
		in, out := load(`{"title":"{a} and {b}","message":"{b}, {c} {not-one} {}"}`).Ports(node.Env{})
		Expect(in).To(Equal([]fields.Field{{Path: "a", Type: fields.Text}, {Path: "b", Type: fields.Text}, {Path: "c", Type: fields.Text}}))
		Expect(out).To(BeEmpty())
	})

	It("posts the filled row under the step's key, once for a retry", func() {
		box := &fakeInbox{}
		env := node.Env{Owner: "u1", Key: "wf:r1:s1:0", Inbox: box}
		c := load(`{"title":"{n} new mails","message":"From {who}: {list} {missing}","attention":true}`)
		in := node.Values{"n": json.Number("3"), "who": map[string]any{"name": "Sam"}, "list": []any{"a", "b"}}
		for range 2 {
			_, err := c.Run(ctx, env, in)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(box.rows).To(HaveLen(1))
		Expect(box.rows["wf:r1:s1:0"]).To(Equal(node.Note{Owner: "u1", Key: "wf:r1:s1:0", Title: "3 new mails",
			Body: `From {"name":"Sam"}: ["a","b"] `, Attention: true}))
	})

	It("cuts a long filled text to the Inbox limits", func() {
		box := &fakeInbox{}
		long := strings.Repeat("é", 1000)
		_, err := load(`{"title":"{x}","message":"{x}"}`).Run(ctx, node.Env{Key: "k", Inbox: box}, node.Values{"x": long})
		Expect(err).NotTo(HaveOccurred())
		Expect(utf8.RuneCountInString(box.rows["k"].Title)).To(Equal(inbox.MaxTitle))
		Expect(utf8.RuneCountInString(box.rows["k"].Body)).To(Equal(inbox.MaxMessage))
		Expect(box.rows["k"].Title).To(HaveSuffix("…"))
	})

	It("shows the row in a test run and writes nothing", func() {
		box := &fakeInbox{}
		res, err := load(`{"title":"Hi {x}"}`).Test(ctx, node.Env{Inbox: box}, node.Values{"x": true})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out).To(Equal(node.Values{"title": "Hi true", "message": ""}))
		Expect(box.rows).To(BeEmpty())
	})

	It("is a write that may be retried and needs no approval", func() {
		eff := load(`{"title":"x"}`).Effects(node.Env{})
		Expect(eff.Changes()).To(BeTrue())
		Expect(eff.Risky()).To(BeFalse())
		Expect(eff.Idempotent).To(BeTrue())
	})

	It("fails without an Inbox and passes on the Inbox's error", func() {
		c := load(`{"title":"x"}`)
		_, err := c.Run(ctx, node.Env{}, nil)
		Expect(err).To(MatchError(inbox.ErrNoInbox))
		boom := errors.New("boom")
		_, err = c.Run(ctx, node.Env{Inbox: &fakeInbox{err: boom}}, nil)
		Expect(err).To(MatchError(boom))
	})

	DescribeTable("reports problems",
		func(c inbox.Config, code string) {
			raw, _ := json.Marshal(c)
			Expect(load(string(raw)).Validate(node.Env{})).To(ContainElement(HaveField("Code", code)))
		},
		Entry("no title", inbox.Config{Title: "  "}, "inbox.no_title"),
		Entry("long title", inbox.Config{Title: strings.Repeat("a", inbox.MaxTitle+1)}, "inbox.long_title"),
		Entry("long message", inbox.Config{Title: "a", Message: strings.Repeat("a", inbox.MaxMessage+1)}, "inbox.long_message"),
	)
})
