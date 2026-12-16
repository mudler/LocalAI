package addon_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/addon"
)

func TestAddon(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Add-on step")
}

type call struct {
	addon, tool, key string
	args             map[string]any
}

type fakeAddons struct {
	mu    sync.Mutex
	calls []call
	err   error
}

var tools = map[string]node.AddonTool{
	"notes/search": {Addon: "notes", Name: "search", Kind: "read", Inputs: []fields.Field{{Path: "query", Type: fields.Text}, {Path: "limit", Type: fields.Number}}, Required: []string{"query"}},
	"notes/create": {Addon: "notes", Name: "create", Kind: "write", Inputs: []fields.Field{{Path: "title", Type: fields.Text}, {Path: "body", Type: fields.Text}}, Required: []string{"title"}},
	"notes/add": {Addon: "notes", Name: "add", Kind: "create", Effects: []string{"changes"}, Idempotent: true,
		Output: []fields.Field{{Path: "id", Type: fields.Text}}},
	"notes/share": {Addon: "notes", Name: "share", Kind: "action", Effects: []string{"changes", "sends"}},
}

func (f *fakeAddons) Tool(_, a, n string) (node.AddonTool, bool) {
	t, ok := tools[a+"/"+n]
	return t, ok
}

func (f *fakeAddons) Call(_ context.Context, _, a, n string, raw json.RawMessage, key string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var args map[string]any
	_ = json.Unmarshal(raw, &args)
	f.calls = append(f.calls, call{a, n, key, args})
	if n == "search" {
		return json.RawMessage(`{"hits":[{"title":"one"}]}`), nil
	}
	return json.RawMessage(`"created"`), nil
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, addon.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(addon.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

var _ = Describe("Add-on step", func() {
	ctx := context.Background()
	var (
		ad  *fakeAddons
		env func() node.Env
	)
	BeforeEach(func() {
		ad = &fakeAddons{}
		env = func() node.Env {
			return node.Env{Owner: "u1", Key: "wf:r:s:0", Addons: ad, Grants: []string{"act.addons:notes"}}
		}
	})

	Describe("the kind contract", func() {
		nodetest.RunKindSuite(registry(), addon.Kind, func() node.Env {
			return node.Env{Owner: "u1", Key: "wf:r:s:0", Addons: &fakeAddons{}, Grants: []string{"act.addons:notes"}}
		}, func() []nodetest.Sample { return nodetest.LoadSamples("testdata") })
	})

	It("takes the inputs of the tool and gives its result", func() {
		in, out := load(`{"addon":"notes","tool":"search"}`).Ports(env())
		Expect(in).To(Equal(tools["notes/search"].Inputs))
		Expect(out).To(Equal([]fields.Field{{Path: "result", Type: fields.Record}}))
	})

	It("calls the tool with the fixed arguments and the inputs, and the step's key", func() {
		res, err := load(`{"addon":"notes","tool":"search","args":{"limit":3}}`).Run(ctx, env(), node.Values{"query": "from a line"})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out).To(HaveKey("result"))
		Expect(ad.calls).To(HaveLen(1))
		Expect(ad.calls[0].args).To(HaveKeyWithValue("query", "from a line"))
		Expect(ad.calls[0].args).To(HaveKeyWithValue("limit", BeNumerically("==", 3)))
		Expect(ad.calls[0].key).To(Equal("wf:r:s:0"))

		res, err = load(`{"addon":"notes","tool":"create","args":{"title":"t"}}`).Run(ctx, env(), nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out["result"]).To(Equal(map[string]any{"value": "created"}))
	})

	It("takes no input for a fixed argument, and no input replaces one", func() {
		c := load(`{"addon":"notes","tool":"search","args":{"query":"fixed"}}`)
		in, _ := c.Ports(env())
		for _, f := range in {
			Expect(f.Path).NotTo(Equal("query"), "a fixed argument is no input")
		}
		// An input of that name, such as one an approver adds when editing
		// the inputs, does not change what the owner fixed.
		_, err := c.Run(ctx, env(), node.Values{"query": "from outside"})
		Expect(err).NotTo(HaveOccurred())
		Expect(ad.calls[0].args).To(HaveKeyWithValue("query", "fixed"))
	})

	It("fills the {placeholders} of a fixed text argument from inputs of their own, which the call does not get", func() {
		c := load(`{"addon":"notes","tool":"create","args":{"title":"Mail from {sender}: {subject}","body":"{subject}"}}`)
		in, _ := c.Ports(env())
		Expect(in).To(Equal([]fields.Field{{Path: "subject", Type: fields.Text}, {Path: "sender", Type: fields.Text}}),
			"the tool's inputs that no argument fixes, then one per placeholder, by argument name")
		_, err := c.Run(ctx, env(), node.Values{"sender": "ann@example.com", "subject": "Hi", "unknown": "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(ad.calls[0].args).To(Equal(map[string]any{"title": "Mail from ann@example.com: Hi", "body": "Hi"}))
		Expect(load(`{"addon":"notes","tool":"create","args":{"title":"{title} again"}}`).Validate(env())).To(BeEmpty())
	})

	It("refuses a call that misses a required argument", func() {
		_, err := load(`{"addon":"notes","tool":"search"}`).Run(ctx, env(), nil)
		Expect(err).To(MatchError(ContainSubstring("needs query")))
	})

	It("lists its problems", func() {
		codes := func(raw string, e node.Env) []string {
			var out []string
			for _, p := range load(raw).Validate(e) {
				out = append(out, p.Code)
			}
			return out
		}
		Expect(codes(`{}`, env())).To(Equal([]string{"addon.no_tool"}))
		Expect(codes(`{"addon":"notes","tool":"nope"}`, env())).To(Equal([]string{"addon.unknown_tool"}))
		Expect(codes(`{"addon":"notes","tool":"search","args":{"nope":1}}`, env())).To(Equal([]string{"addon.unknown_arg"}))
		bare := env()
		bare.Grants = nil
		Expect(codes(`{"addon":"notes","tool":"create"}`, bare)).To(Equal([]string{"addon.no_grant"}))
		Expect(codes(`{"addon":"notes","tool":"search"}`, bare)).To(BeEmpty(), "a read needs no grant")
		Expect(codes(`{"addon":"notes","tool":"create"}`, node.Env{Grants: []string{"act.addons"}, Addons: ad})).To(BeEmpty(), "act.addons covers every add-on")
	})

	It("counts a tool that changes things as one that may send or delete", func() {
		Expect(load(`{"addon":"notes","tool":"search"}`).Effects(env()).Changes()).To(BeFalse())
		e := load(`{"addon":"notes","tool":"create"}`).Effects(env())
		Expect(e.Risky()).To(BeTrue())
		Expect(e.Idempotent).To(BeFalse())
	})

	It("counts a tool it cannot look up as one that may send or delete", func() {
		for _, e := range []node.Env{env(), {Owner: "u1"}} {
			got := load(`{"addon":"notes","tool":"gone"}`).Effects(e)
			Expect(got.Writes && got.Sends && got.Deletes).To(BeTrue())
			Expect(got.Idempotent).To(BeFalse())
		}
	})

	It("follows the effects a tool declares, and gives its declared output", func() {
		e := load(`{"addon":"notes","tool":"add"}`).Effects(env())
		Expect(e.Changes()).To(BeTrue())
		Expect(e.Risky()).To(BeFalse(), "a tool that only changes needs no approval")
		Expect(e.Idempotent).To(BeTrue())
		e = load(`{"addon":"notes","tool":"share"}`).Effects(env())
		Expect(e.Sends).To(BeTrue())
		Expect(e.Deletes).To(BeFalse())
		_, out := load(`{"addon":"notes","tool":"add"}`).Ports(env())
		Expect(out).To(HaveLen(1))
		Expect(out[0].Fields).To(Equal([]fields.Field{{Path: "id", Type: fields.Text}}))
	})

	It("tests a write by showing the call, and calls nothing", func() {
		res, err := load(`{"addon":"notes","tool":"create"}`).Test(ctx, env(), node.Values{"title": "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out["result"]).To(HaveKeyWithValue("would_call", "notes/create"))
		Expect(ad.calls).To(BeEmpty())
	})

	It("passes an error of the add-on on", func() {
		ad.err = errors.New("boom")
		_, err := load(`{"addon":"notes","tool":"search"}`).Run(ctx, env(), node.Values{"query": "q"})
		Expect(err).To(MatchError("boom"))
	})
})

var _ = Describe("A addon step in a file", func() {
	It("records the add-on a file needs and scrubs the fixed arguments", func() {
		k, _ := registry().Kind(addon.Kind)
		var needed []string
		cfg := map[string]any{"addon": "mail", "tool": "list", "args": map[string]any{"token": "x"}}
		k.Port(cfg, node.Porting{
			NeedAddon: func(id string) { needed = append(needed, id) },
			Scrub:     func(any) any { return map[string]any{} },
		})
		Expect(needed).To(Equal([]string{"mail"}))
		Expect(cfg).To(Equal(map[string]any{"addon": "mail", "tool": "list", "args": map[string]any{}}))
	})
})
