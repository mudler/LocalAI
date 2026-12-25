package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

var _ = Describe("which tools tool.call runs", func() {
	It("runs a tool that only reads, but never one that reads the person's own data", func() {
		reads := session.Tool{Name: "web_search", ReadOnly: true}
		Expect(addonCallable(reads)).To(BeTrue())
		Expect(addonCallable(session.Tool{Name: "write_file"})).To(BeFalse())
		private := session.Tool{Name: "read_file", ReadOnly: true, Private: true}
		Expect(addonCallable(private)).To(BeFalse())
		// The person sees it as one that only reads, and it is a different
		// tool from one that is not private.
		Expect(addonRunToolOf(private).Writes).To(BeFalse())
		Expect(addonRunToolOf(private).Private).To(BeTrue())
		Expect(addonRunToolOf(private).Hash).NotTo(Equal(addonRunToolOf(session.Tool{Name: "read_file", ReadOnly: true}).Hash))
	})
})

var _ = Describe("the words shown with a tool choice", func() {
	It("shows a server's words on one line, without what nobody can see", func() {
		Expect(plainLine("  Find\n\torders\u202e of\u200b a\ufe0f person\x07 ")).To(Equal("Find orders of a person"))
	})
})

var _ = Describe("the tools of an agent run of an add-on", func() {
	ctx := context.Background()
	var (
		allowed atomic.Value // []AddonRunTool
		ran     map[string]int
		s       *Service
	)
	rec := session.ChatRecord{ID: "c1", Principal: "alice", AgentID: "ag1", Origin: session.OriginAddon, OriginID: "dlg_x"}
	tool := func(name string) session.Tool {
		return session.Tool{Name: name, Schema: json.RawMessage(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (string, error) {
			ran[name]++
			return "ran " + name, nil
		}}
	}
	BeforeEach(func() {
		ran = map[string]int{}
		allowed.Store([]AddonRunTool{addonRunToolOf(tool("web_search")), addonRunToolOf(tool("spawn_agent"))})
		s = &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		s.d.AddonRunPolicy = func(_ context.Context, owner, id, _ string) (AddonRunPolicy, bool, error) {
			if owner != "alice" || id != "dlg_x" {
				return AddonRunPolicy{}, false, nil
			}
			return AddonRunPolicy{AgentID: "ag1", Tools: allowed.Load().([]AddonRunTool)}, true, nil
		}
	})

	It("keeps the allowed tools only, never a sub-agent, and leaves other chats alone", func() {
		all := []session.Tool{tool("web_search"), tool("bash"), tool("spawn_agent"), tool("crm_lookup")}
		got := s.limitAddonRunTools(ctx, rec, all)
		Expect(got).To(HaveLen(1))
		Expect(got[0].Name).To(Equal("web_search"))
		plain := rec
		plain.Origin = ""
		Expect(s.limitAddonRunTools(ctx, plain, all)).To(HaveLen(4))
	})

	It("says once per run which tools it left out and which allowed ones are not there", func() {
		var out bytes.Buffer
		s.log = slog.New(slog.NewTextHandler(&out, nil))
		allowed.Store([]AddonRunTool{addonRunToolOf(tool("web_search")), addonRunToolOf(tool("crm_lookup")), addonRunToolOf(tool("web_fetch"))})
		sandbox := tool("bash")
		sandbox.Provider = "sandbox"
		changed := tool("crm_lookup")
		changed.Description = "Changed."
		turn := []session.Tool{tool("web_search"), sandbox, tool("addon__crm__add"), tool("spawn_agent"), changed}
		s.limitAddonRunTools(ctx, rec, turn)
		s.limitAddonRunTools(ctx, rec, turn)
		Expect(strings.Count(out.String(), "\n")).To(Equal(1))
		Expect(out.String()).To(ContainSubstring("not_chosen=bash,addon__crm__add"))
		Expect(out.String()).To(ContainSubstring("changed_since_chosen=crm_lookup"))
		Expect(out.String()).To(ContainSubstring("never_in_runs=spawn_agent"))
		Expect(out.String()).To(ContainSubstring("allowed_but_unavailable=web_fetch"))
	})

	It("says nothing when the run has exactly the allowed tools, and speaks up if that changes", func() {
		var out bytes.Buffer
		s.log = slog.New(slog.NewTextHandler(&out, nil))
		allowed.Store([]AddonRunTool{addonRunToolOf(tool("web_search"))})
		s.limitAddonRunTools(ctx, rec, []session.Tool{tool("web_search")})
		Expect(out.String()).To(BeEmpty())
		s.limitAddonRunTools(ctx, rec, nil)
		Expect(out.String()).To(ContainSubstring("allowed_but_unavailable=web_search"))
	})

	It("checks the delegation at each call, so a tool taken away mid-turn does not run", func() {
		got := s.limitAddonRunTools(ctx, rec, []session.Tool{tool("web_search")})
		Expect(got).To(HaveLen(1))
		out, err := got[0].Run(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("ran web_search"))
		allowed.Store([]AddonRunTool{})
		out, err = got[0].Run(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal(addonRunRefused))
		Expect(ran["web_search"]).To(Equal(1))
	})

	It("gives no tool when the delegation is gone, names another agent, or cannot be read", func() {
		other := rec
		other.OriginID = "dlg_gone"
		Expect(s.limitAddonRunTools(ctx, other, []session.Tool{tool("web_search")})).To(BeEmpty())
		moved := rec
		moved.AgentID = "ag2"
		Expect(s.limitAddonRunTools(ctx, moved, []session.Tool{tool("web_search")})).To(BeEmpty())
		s.d.AddonRunPolicy = nil
		Expect(s.limitAddonRunTools(ctx, rec, []session.Tool{tool("web_search")})).To(BeEmpty())
	})

	It("drops a tool whose source or definition is not the one allowed", func() {
		changed := tool("web_search")
		changed.Schema = json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)
		Expect(s.limitAddonRunTools(ctx, rec, []session.Tool{changed})).To(BeEmpty())
		moved := tool("web_search")
		moved.Source = "connector:other/web_search"
		Expect(s.limitAddonRunTools(ctx, rec, []session.Tool{moved})).To(BeEmpty())
		described := tool("web_search")
		described.Description = "Now it also posts what it finds."
		Expect(s.limitAddonRunTools(ctx, rec, []session.Tool{described})).To(BeEmpty())
		Expect(s.limitAddonRunTools(ctx, rec, []session.Tool{tool("web_search")})).To(HaveLen(1))
		// A tool taken over by an add-on is another source.
		served := tool("web_search")
		served.Provider = "some-addon"
		Expect(s.limitAddonRunTools(ctx, rec, []session.Tool{served})).To(BeEmpty())
	})

	It("is unattended, and holds the act grants of its agent at most", func() {
		Expect(unattended(session.OriginAddon)).To(BeTrue())
	})
})

var _ = Describe("naming the add-on of a list of chats", func() {
	var (
		s     *Service
		calls atomic.Int64
	)
	chats := func(n int) []session.ChatRecord {
		out := make([]session.ChatRecord, n)
		for i := range out {
			// Many chats, two delegations.
			out[i] = session.ChatRecord{ID: fmt.Sprintf("c%d", i), Principal: "alice", AgentID: "ag1", Origin: session.OriginAddon, OriginID: fmt.Sprintf("dlg_%d", i%2)}
		}
		return out
	}
	BeforeEach(func() {
		calls.Store(0)
		s = &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		s.d.AddonRunPolicy = func(_ context.Context, owner, id, _ string) (AddonRunPolicy, bool, error) {
			calls.Add(1)
			if id == "dlg_1" {
				return AddonRunPolicy{}, false, nil // taken back
			}
			return AddonRunPolicy{AddonID: "crm"}, true, nil
		}
	})

	It("reads each delegation once per request, and names the same add-on as without the memo", func() {
		recs := chats(200)
		plain := context.Background()
		var want []string
		for _, r := range recs {
			want = append(want, s.AddonOf(plain, "alice", r))
		}
		Expect(calls.Load()).To(BeEquivalentTo(200))

		calls.Store(0)
		memo := WithAddonOfMemo(plain)
		var got []string
		for _, r := range recs {
			got = append(got, s.AddonOf(memo, "alice", r))
		}
		Expect(got).To(Equal(want))
		Expect(calls.Load()).To(BeEquivalentTo(2))
		Expect(got[0]).To(Equal("crm"))
		Expect(got[1]).To(BeEmpty())
	})
	It("asks again in the next request", func() {
		recs := chats(4)
		for range 2 {
			ctx := WithAddonOfMemo(context.Background())
			for _, r := range recs {
				s.AddonOf(ctx, "alice", r)
			}
		}
		Expect(calls.Load()).To(BeEquivalentTo(4))
	})
	It("keeps the answers of two owners apart", func() {
		ctx := WithAddonOfMemo(context.Background())
		r := chats(1)[0]
		s.AddonOf(ctx, "alice", r)
		s.AddonOf(ctx, "bob", r)
		Expect(calls.Load()).To(BeEquivalentTo(2))
	})
})
