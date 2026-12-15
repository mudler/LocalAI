package studio_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// fakeCollections keeps collections per user, as the real backend does.
type fakeCollections struct {
	mine    map[string]map[string][]studio.CollectionHit
	blocked map[string]bool
	mu      sync.Mutex
	asked   []string
}

func (f *fakeCollections) Allowed(_ context.Context, user string) bool { return !f.blocked[user] }

func (f *fakeCollections) List(_ context.Context, user string) ([]string, error) {
	var out []string
	for n := range f.mine[user] {
		out = append(out, n)
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeCollections) Search(_ context.Context, user, collection, query string, limit int) ([]studio.CollectionHit, error) {
	f.mu.Lock()
	f.asked = append(f.asked, user+"|"+collection+"|"+query)
	f.mu.Unlock()
	hits, ok := f.mine[user][collection]
	if !ok {
		return nil, studio.ErrNoCollection
	}
	if limit > len(hits) {
		limit = len(hits)
	}
	return hits[:limit], nil
}

func collectionChat(fc *fakeCollections, script func(workspace.Actor, string) []studiotest.ToolStep) (*studio.Service, *studiotest.ToolHarness) {
	return newToolService(script, func(d *studio.Deps) { d.Collections = fc })
}

var _ = Describe("collections", func() {
	It("a user searches their own collections only", func() {
		fc := &fakeCollections{mine: map[string]map[string][]studio.CollectionHit{
			alice: {"notes": {{Content: "the plan is blue", Similarity: 0.9}}},
			"bob": {"secrets": {{Content: "bob's secret"}}},
		}}
		svc, h := collectionChat(fc, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{
				{Tool: "list_collections", Args: `{}`},
				{Tool: "search_collection", Args: `{"collection":"notes","query":"plan"}`},
				{Tool: "search_collection", Args: `{"collection":"secrets","query":"x"}`},
				{Say: "done"},
			}
		})
		id := create(svc, alice)
		sent(svc, alice, id, "go")
		idle(svc, alice, id)
		list := h.ResultsFor("list_collections")
		Expect(list).To(HaveLen(1), "list_collections = %+v, want notes only", list)
		Expect(list[0].Out).To(ContainSubstring("notes"), "list_collections = %+v, want notes only", list)
		Expect(list[0].Out).NotTo(ContainSubstring("secrets"), "list_collections = %+v, want notes only", list)
		found := h.ResultsFor("search_collection")
		Expect(found).To(HaveLen(2), "search results = %+v", found)
		Expect(found[0].Out).To(ContainSubstring("the plan is blue"), "search results = %+v", found)
		Expect(found[1].Err).NotTo(BeNil(), "another user's collection answered %q, %v, want a plain not found", found[1].Out, found[1].Err)
		Expect(found[1].Out).To(Equal(""), "another user's collection answered %q, %v, want a plain not found", found[1].Out, found[1].Err)
		Expect(found[1].Err.Error()).NotTo(ContainSubstring("bob"), "another user's collection answered %q, %v, want a plain not found", found[1].Out, found[1].Err)
		Expect(found[1].Err.Error()).To(ContainSubstring("not found"), "another user's collection answered %q, %v, want a plain not found", found[1].Out, found[1].Err)
		for _, a := range fc.asked {
			Expect(a).To(HavePrefix(alice+"|"), "the backend was asked as %q", a)
		}
	})

	It("a search without a collection searches every collection and merges the hits, best first", func() {
		fc := &fakeCollections{mine: map[string]map[string][]studio.CollectionHit{
			alice: {
				"contracts": {{Content: "household insurance terms", Similarity: 0.4, Metadata: map[string]string{"source": "terms.pdf"}}},
				"receipts":  {{Content: "household insurance premium 175.48 EUR", Similarity: 0.8}},
			},
			"bob": {"secrets": {{Content: "bob's premium", Similarity: 0.99}}},
		}}
		svc, h := collectionChat(fc, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{
				{Tool: "search_collection", Args: `{"query":"premium"}`},
				{Tool: "search_collection", Args: `{"collection":"contracts","query":"premium"}`},
				{Say: "done"},
			}
		})
		id := create(svc, alice)
		sent(svc, alice, id, "go")
		idle(svc, alice, id)
		found := h.ResultsFor("search_collection")
		Expect(found).To(HaveLen(2), "search results = %+v", found)
		Expect(found[0].Err).To(BeNil(), "search over all collections: %+v", found[0])
		var all struct {
			Results []struct {
				Content  string            `json:"content"`
				Metadata map[string]string `json:"metadata"`
			} `json:"results"`
		}
		Expect(json.Unmarshal([]byte(found[0].Out), &all)).To(Succeed(), "answer %q", found[0].Out)
		Expect(all.Results).To(HaveLen(2), "answer %q, want both of alice's collections", found[0].Out)
		Expect(all.Results[0].Content).To(ContainSubstring("175.48"), "the better hit comes first: %q", found[0].Out)
		Expect(all.Results[0].Metadata).To(HaveKeyWithValue("collection", "receipts"), "each hit names its collection: %q", found[0].Out)
		Expect(all.Results[1].Metadata).To(HaveKeyWithValue("collection", "contracts"), "each hit names its collection: %q", found[0].Out)
		Expect(all.Results[1].Metadata).To(HaveKeyWithValue("source", "terms.pdf"), "the hit keeps its own metadata: %q", found[0].Out)
		Expect(found[0].Out).NotTo(ContainSubstring("bob"), "another user's collection was searched: %q", found[0].Out)
		Expect(fc.mine[alice]["contracts"][0].Metadata).NotTo(HaveKey("collection"), "the backend's hit was changed in place")
		// Naming a collection still searches that one only.
		Expect(found[1].Out).To(ContainSubstring("terms"), "named search = %q", found[1].Out)
		Expect(found[1].Out).NotTo(ContainSubstring("175.48"), "named search = %q, want contracts only", found[1].Out)
		for _, a := range fc.asked {
			Expect(a).To(HavePrefix(alice+"|"), "the backend was asked as %q", a)
		}
	})

	It("a search without a collection ranks inside each collection, not by raw score across them", func() {
		// Two collections may use different embedding models, so 0.9 in one is not
		// better than 0.3 in the other. Every collection's best hit comes before
		// any collection's second hit.
		fc := &fakeCollections{mine: map[string]map[string][]studio.CollectionHit{
			alice: {
				"a": {{Content: "a1", Similarity: 0.95}, {Content: "a2", Similarity: 0.90}},
				"b": {{Content: "b1", Similarity: 0.30}, {Content: "b2", Similarity: 0.20}},
			},
		}}
		svc, h := collectionChat(fc, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{
				{Tool: "search_collection", Args: `{"query":"q"}`},
				{Say: "done"},
			}
		})
		id := create(svc, alice)
		sent(svc, alice, id, "go")
		idle(svc, alice, id)
		found := h.ResultsFor("search_collection")
		Expect(found).To(HaveLen(1))
		var all struct {
			Results []struct {
				Content string `json:"content"`
			} `json:"results"`
		}
		Expect(json.Unmarshal([]byte(found[0].Out), &all)).To(Succeed(), "answer %q", found[0].Out)
		var order []string
		for _, r := range all.Results {
			order = append(order, r.Content)
		}
		Expect(order).To(Equal([]string{"a1", "b1", "a2", "b2"}))
	})

	It("a search without a collection still needs a query, and fails only when every collection fails", func() {
		fc := &fakeCollections{mine: map[string]map[string][]studio.CollectionHit{alice: {"notes": {{Content: "kept", Similarity: 0.5}}}}}
		svc, h := collectionChat(fc, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{
				{Tool: "search_collection", Args: `{"query":"  "}`},
				{Say: "done"},
			}
		})
		id := create(svc, alice)
		sent(svc, alice, id, "go")
		idle(svc, alice, id)
		found := h.ResultsFor("search_collection")
		Expect(found).To(HaveLen(1))
		Expect(found[0].Err).NotTo(BeNil(), "an empty query answered %q", found[0].Out)
		Expect(found[0].Err.Error()).To(ContainSubstring("query is required"))
	})

	It("a collection answer is bounded", func() {
		var hits []studio.CollectionHit
		for range 100 {
			hits = append(hits, studio.CollectionHit{Content: strings.Repeat("x", 5000)})
		}
		fc := &fakeCollections{mine: map[string]map[string][]studio.CollectionHit{alice: {"big": hits}}}
		svc, h := collectionChat(fc, func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "search_collection", Args: `{"collection":"big","query":"q","limit":1000}`}, {Say: "done"}}
		})
		id := create(svc, alice)
		sent(svc, alice, id, "go")
		idle(svc, alice, id)
		out := h.ResultsFor("search_collection")[0].Out
		Expect(len(out)).To(BeNumerically("<=", 20*1024), "the answer is %d bytes, want at most 20 KiB", len(out))
		var parsed struct {
			Results []map[string]any `json:"results"`
		}
		err := json.Unmarshal([]byte(out), &parsed)
		Expect(err).NotTo(HaveOccurred(), "results = %d, err %v, want 1 to 20 valid hits", len(parsed.Results), err)
		Expect(parsed.Results).NotTo(BeEmpty(), "results = %d, err %v, want 1 to 20 valid hits", len(parsed.Results), err)
		Expect(len(parsed.Results)).To(BeNumerically("<=", 20), "results = %d, err %v, want 1 to 20 valid hits", len(parsed.Results), err)
	})

	It("without collections the tools are not offered", func() {
		plain, hp := newToolService(func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} })
		id := create(plain, alice)
		sent(plain, alice, id, "hi")
		idle(plain, alice, id)
		got := hp.ToolNames(id)
		Expect(got).NotTo(ContainElement("list_collections"), "tools without the service = %v", got)
		Expect(got).NotTo(ContainElement("search_collection"), "tools without the service = %v", got)
		fc := &fakeCollections{blocked: map[string]bool{alice: true}}
		svc, h := collectionChat(fc, func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} })
		id = create(svc, alice)
		sent(svc, alice, id, "hi")
		idle(svc, alice, id)
		got = h.ToolNames(id)
		Expect(got).NotTo(ContainElement("list_collections"), "a user without the feature got %v", got)
	})

	It("a sub agent gets collection tools only when named", func() {
		fc := &fakeCollections{mine: map[string]map[string][]studio.CollectionHit{alice: {"notes": nil}}}
		for _, tc := range []struct {
			args string
			want bool
		}{
			{`{"task":"job","wait":true}`, false},
			{`{"task":"job","wait":true,"tools":["search_collection"]}`, true},
		} {
			svc, h := collectionChat(fc, func(_ workspace.Actor, text string) []studiotest.ToolStep {
				if text == "go" {
					return []studiotest.ToolStep{{Tool: "spawn_agent", Args: tc.args}, {Say: "done"}}
				}
				return []studiotest.ToolStep{{Say: "child done"}}
			})
			id := create(svc, alice)
			sent(svc, alice, id, "go")
			idle(svc, alice, id)
			kids := childrenOf(svc, alice, id)
			Expect(kids).To(HaveLen(1), "children = %d", len(kids))
			Expect(slices.Contains(h.ToolNames(kids[0].ID), "search_collection")).To(Equal(tc.want))
		}
	})
})
