// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the delegation routes", func() {
	var (
		store delegations.Store
		e     *echo.Echo
		deps  DelegationDeps
		// ag1 is what the tools and the grants of the agent "ag1" are now.
		ag1 AgentToolChoices
		// broken is an agent whose tools cannot be read.
		broken string
	)
	owner := auth.AddonLocalOwnerID
	build := func() {
		e = echo.New()
		mode := WithOwnership(auth.AddonModeLocalOwner)
		e.GET("/api/addons/:id/delegation", GetDelegation(deps, nil, mode))
		e.PUT("/api/addons/:id/delegation", PutDelegation(deps, nil, mode))
		e.DELETE("/api/addons/:id/delegation", DeleteDelegation(deps, nil, mode))
	}
	BeforeEach(func() {
		s, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		store = s
		broken = ""
		deps = DelegationDeps{
			Asks: func(_ context.Context, _ contract.Actor, id string) (DelegationAsks, bool, error) {
				asks := func(several bool, ops ...string) (DelegationAsks, bool, error) {
					return DelegationAsks{Ops: ops, SeveralAgents: several}, true, nil
				}
				switch id {
				case "notes":
					return asks(false, contract.ConnectorNotifyOp, contract.ConnectorActionsOp, contract.ModelChatOp)
				case "quiet":
					return asks(false)
				case "chatonly":
					return asks(false, contract.ModelChatOp)
				case "runner":
					return asks(true, contract.AgentRunOp, contract.AgentResultOp)
				case "oldrunner":
					return asks(false, contract.AgentRunOp, contract.AgentResultOp)
				case "poster":
					return asks(false, contract.ConversationGetOp, contract.ConversationPostOp)
				case "reader":
					return asks(false, contract.ToolCallOp)
				case "teller":
					return asks(false, contract.InboxPostOp)
				}
				return DelegationAsks{}, false, nil
			},
			Store: store,
			Owner: func(string) string { return owner },
			Bindings: func(_ context.Context, o string) ([]DelegationBindingOption, error) {
				if o != owner {
					return nil, nil
				}
				return []DelegationBindingOption{{ID: "mine", Kind: "telegram", Name: "Bot", Enabled: true, NotifyChat: true, Buttons: true}}, nil
			},
			ModelAllowed: func(_ context.Context, _, m string) bool { return m == "m1" },
			Agents: func(_ context.Context, o string) ([]DelegationAgentOption, error) {
				if o != owner {
					return nil, nil
				}
				return []DelegationAgentOption{{ID: "ag1", Name: "Researcher"}, {ID: "ag2", Name: "Writer"}}, nil
			},
			AgentTools: func(_ context.Context, o, ag string) (AgentToolChoices, error) {
				switch {
				case o != owner:
					return AgentToolChoices{}, ErrNoAgent
				case ag == broken:
					return AgentToolChoices{}, errors.New("studio: a folder of the agent is missing")
				case ag == "ag1":
					return ag1, nil
				case ag == "ag2":
					return AgentToolChoices{Tools: []DelegationToolOption{{Name: "write_file", Writes: true, Source: "host", Hash: "w"}}}, nil
				}
				return AgentToolChoices{}, ErrNoAgent
			},
		}
		ag1 = AgentToolChoices{Acts: []string{"act.spend"}, Tools: []DelegationToolOption{
			{Name: "crm_lookup", Writes: true, Source: "mcp:m:crm:d1", Hash: "c1"},
			{Name: "web_search", Source: "host", Hash: "s1"},
		}}
		build()
	})
	req := func(method, id, body string, mod ...func(*http.Request)) (int, DelegationResponse, string) {
		r := httptest.NewRequest(method, "/api/addons/"+id+"/delegation", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set(ConfirmHeader, id)
		for _, m := range mod {
			m(r)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		var out DelegationResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}

	It("shows what the add-on asks for and the caller's connections, with nothing chosen", func() {
		code, out, _ := req(http.MethodGet, "notes", "")
		Expect(code).To(Equal(200))
		Expect(out.Asks).To(ContainElement(contract.ConnectorNotifyOp))
		Expect(out.Delegation).To(BeEmpty())
		Expect(out.Bindings).To(HaveLen(1))
		Expect(out.Bindings[0].Buttons).To(BeTrue())
	})

	It("stores a choice, keeps its ID across changes, and clears it", func() {
		code, out, body := req(http.MethodPut, "notes", `{"binding":"mine","model":"m1"}`)
		Expect(code).To(Equal(200), body)
		Expect(contract.ValidDelegationID(out.Delegation)).To(BeTrue())
		id := out.Delegation
		Expect(out.Binding).To(Equal("mine"))
		Expect(out.Model).To(Equal("m1"))

		_, out, _ = req(http.MethodPut, "notes", `{"binding":"mine"}`)
		Expect(out.Delegation).To(Equal(id))
		Expect(out.Model).To(BeEmpty())

		code, out, _ = req(http.MethodDelete, "notes", "")
		Expect(code).To(Equal(200))
		Expect(out.Delegation).To(BeEmpty())
		_, found, _ := store.Get(context.Background(), owner, "notes")
		Expect(found).To(BeFalse())
	})

	DescribeTable("refuses a choice that is not the caller's to give, and stores nothing",
		func(id, body string) {
			code, _, b := req(http.MethodPut, id, body)
			Expect(code).To(Equal(400), b)
			_, found, _ := store.Get(context.Background(), owner, id)
			Expect(found).To(BeFalse())
		},
		Entry("another person's or a missing connection", "notes", `{"binding":"theirs"}`),
		Entry("a model the caller may not use", "notes", `{"model":"m2"}`),
		Entry("a connection to an add-on that asks for none", "chatonly", `{"binding":"mine"}`),
		Entry("an extra field", "notes", `{"binding":"mine","owner":"bob"}`),
		Entry("not JSON", "notes", `mine`),
	)

	It("lets the caller choose one of their own agents and some of its tools", func() {
		code, out, body := req(http.MethodGet, "runner", "")
		Expect(code).To(Equal(200), body)
		Expect(out.Agents).To(HaveLen(2))
		Expect(out.ToolChoices).To(BeEmpty())
		r := httptest.NewRequest(http.MethodGet, "/api/addons/runner/delegation?agent=ag1", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		Expect(out.ToolChoices).To(Equal([]DelegationToolOption{{Name: "crm_lookup", Writes: true, Hash: "c1"}, {Name: "web_search", Hash: "s1"}}), "the source stays on the server")
		Expect(out.ToolActs).To(Equal([]string{"act.spend"}))
		Expect(rec.Body.String()).NotTo(ContainSubstring("mcp:m:crm"))

		code, out, body = req(http.MethodPut, "runner", `{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s1"},"agentActs":["act.spend"]}`)
		Expect(code).To(Equal(200), body)
		Expect(out.Agent).To(Equal("ag1"))
		Expect(out.AgentTools).To(Equal([]string{"web_search"}))
		Expect(out.ToolChoices).To(HaveLen(2))
		Expect(out.Reconfirm).To(BeFalse())
		Expect(contract.ValidDelegationID(out.Delegation)).To(BeTrue())
		d, _, _ := store.Get(context.Background(), owner, "runner")
		Expect(d.AgentTools).To(Equal([]delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "s1"}}))
		Expect(d.AgentActs).To(Equal([]string{"act.spend"}))

		// An agent that was deleted shows as gone.
		deps.Agents = func(context.Context, string) ([]DelegationAgentOption, error) {
			return []DelegationAgentOption{{ID: "ag2", Name: "Writer"}}, nil
		}
		build()
		_, out, _ = req(http.MethodGet, "runner", "")
		Expect(out.AgentGone).To(BeTrue())

		code, out, _ = req(http.MethodPut, "runner", `{}`)
		Expect(code).To(Equal(200))
		Expect(out.Delegation).To(BeEmpty(), "taking the agent back takes back the delegation")
	})

	It("asks the caller to confirm again when an allowed tool changed or the agent gained a grant", func() {
		code, _, body := req(http.MethodPut, "runner", `{"agent":"ag1","agentTools":["crm_lookup","web_search"],"agentToolHashes":{"crm_lookup":"c1","web_search":"s1"},"agentActs":["act.spend"]}`)
		Expect(code).To(Equal(200), body)

		// Another server now serves crm_lookup: it is a different tool.
		ag1.Tools[0].Source = "mcp:m:crm,other:d1"
		_, out, _ := req(http.MethodGet, "runner", "")
		Expect(out.AgentTools).To(Equal([]string{"web_search"}))
		Expect(out.ToolsChanged).To(Equal([]string{"crm_lookup"}))
		Expect(out.Reconfirm).To(BeTrue())
		ag1.Tools[0].Source = "mcp:m:crm:d1"

		// The definition of web_search changed.
		ag1.Tools[1].Hash = "s2"
		_, out, _ = req(http.MethodGet, "runner", "")
		Expect(out.ToolsChanged).To(Equal([]string{"web_search"}))
		Expect(out.Reconfirm).To(BeTrue())

		// Saving again takes the tool as the caller sees it now.
		code, out, body = req(http.MethodPut, "runner", `{"agent":"ag1","agentTools":["crm_lookup","web_search"],"agentToolHashes":{"crm_lookup":"c1","web_search":"s2"},"agentActs":["act.spend"]}`)
		Expect(code).To(Equal(200), body)
		Expect(out.Reconfirm).To(BeFalse())
		Expect(out.ToolsChanged).To(BeEmpty())

		// A grant the agent gains later.
		ag1.Acts = append(ag1.Acts, "act.send")
		_, out, _ = req(http.MethodGet, "runner", "")
		Expect(out.Reconfirm).To(BeTrue())
		Expect(out.AgentTools).To(HaveLen(2))
		d, _, _ := store.Get(context.Background(), owner, "runner")
		Expect(d.AgentActs).To(Equal([]string{"act.spend"}), "until the caller saves again")
	})

	DescribeTable("refuses a save of tools or grants other than those the agent has now, and keeps the choice",
		func(body string) {
			code, _, b := req(http.MethodPut, "runner", `{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s1"},"agentActs":["act.spend"]}`)
			Expect(code).To(Equal(200), b)
			// The agent is edited while the page is open.
			ag1.Tools[1].Hash = "s2"
			ag1.Tools[0].Hash = "c2"
			ag1.Acts = []string{"act.spend", "act.send"}
			code, _, b = req(http.MethodPut, "runner", body)
			Expect(code).To(Equal(409), b)
			Expect(b).To(ContainSubstring(ChoiceChanged))
			d, _, _ := store.Get(context.Background(), owner, "runner")
			Expect(d.AgentTools).To(Equal([]delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "s1"}}))
			Expect(d.AgentActs).To(Equal([]string{"act.spend"}))
		},
		Entry("a tool whose definition the caller did not see", `{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s1"},"agentActs":["act.spend","act.send"]}`),
		Entry("a tool with no hash of what the caller saw", `{"agent":"ag1","agentTools":["crm_lookup"],"agentActs":["act.spend","act.send"]}`),
		Entry("grants the caller did not see", `{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s2"},"agentActs":["act.spend"]}`),
		Entry("no grants seen at all", `{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s2"}}`),
	)

	DescribeTable("refuses an agent or a tool that is not the caller's to give, and stores nothing",
		func(id, body string) {
			code, _, b := req(http.MethodPut, id, body)
			Expect(code).To(Equal(400), b)
			_, found, _ := store.Get(context.Background(), owner, id)
			Expect(found).To(BeFalse())
		},
		Entry("an agent that is not the caller's", "runner", `{"agent":"theirs"}`),
		Entry("a tool the agent does not have", "runner", `{"agent":"ag2","agentTools":["crm_lookup"]}`),
		Entry("tools with no agent", "runner", `{"agentTools":["web_search"]}`),
		Entry("an agent to an add-on that does not ask for agent.run", "notes", `{"agent":"ag1"}`),
	)

	two := `{"delegatedAgents":[` +
		`{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s1"},"agentActs":["act.spend"]},` +
		`{"agent":"ag2","agentTools":["write_file"],"agentToolHashes":{"write_file":"w"}}]}`

	It("lets the caller choose several agents, each with its own tools and grants", func() {
		code, out, body := req(http.MethodPut, "runner", two)
		Expect(code).To(Equal(200), body)
		Expect(out.DelegatedAgents).To(Equal([]DelegatedAgentState{
			{Agent: "ag1", AgentTools: []string{"web_search"}, ToolsChanged: []string{}},
			{Agent: "ag2", AgentTools: []string{"write_file"}, ToolsChanged: []string{}},
		}))
		Expect(out.Agent).To(Equal("ag1"), "a client of one agent reads the first")
		Expect(out.AgentTools).To(Equal([]string{"web_search"}))
		Expect(body).NotTo(ContainSubstring("mcp:"))
		d, _, _ := store.Get(context.Background(), owner, "runner")
		Expect(d.Agents()).To(Equal([]delegations.DelegatedAgent{
			{Agent: "ag1", Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "s1"}}, Acts: []string{"act.spend"}},
			{Agent: "ag2", Tools: []delegations.AgentTool{{Name: "write_file", Source: "host", Hash: "w"}}, Acts: []string{}},
		}))

		// A change of one agent asks again for that one only.
		ag1.Tools[1].Hash = "s2"
		_, out, _ = req(http.MethodGet, "runner", "")
		Expect(out.DelegatedAgents[0].Reconfirm).To(BeTrue())
		Expect(out.DelegatedAgents[0].ToolsChanged).To(Equal([]string{"web_search"}))
		Expect(out.DelegatedAgents[1].Reconfirm).To(BeFalse())
		Expect(out.Reconfirm).To(BeTrue())

		// A deleted agent shows as gone; the other stays.
		deps.Agents = func(context.Context, string) ([]DelegationAgentOption, error) {
			return []DelegationAgentOption{{ID: "ag1", Name: "Researcher"}}, nil
		}
		build()
		_, out, _ = req(http.MethodGet, "runner", "")
		Expect(out.DelegatedAgents[1].AgentGone).To(BeTrue())
		Expect(out.DelegatedAgents[0].AgentGone).To(BeFalse())
		Expect(out.AgentGone).To(BeFalse())
	})

	DescribeTable("refuses several agents when one of them is not the caller's to give, and keeps the choice",
		func(want int, body string) {
			code, _, b := req(http.MethodPut, "runner", `{"agent":"ag2"}`)
			Expect(code).To(Equal(200), b)
			code, _, b = req(http.MethodPut, "runner", body)
			Expect(code).To(Equal(want), b)
			d, _, _ := store.Get(context.Background(), owner, "runner")
			Expect(d.Agents()).To(Equal([]delegations.DelegatedAgent{{Agent: "ag2", Tools: []delegations.AgentTool{}, Acts: []string{}}}))
		},
		Entry("somebody else's agent", 400, `{"delegatedAgents":[{"agent":"ag2"},{"agent":"theirs"}]}`),
		Entry("a tool of another of the agents", 400, `{"delegatedAgents":[{"agent":"ag1","agentActs":["act.spend"]},{"agent":"ag2","agentTools":["web_search"],"agentToolHashes":{"web_search":"s1"}}]}`),
		Entry("grants the caller did not see", 409, `{"delegatedAgents":[{"agent":"ag2"},{"agent":"ag1"}]}`),
		Entry("a tool the caller did not see", 409, `{"delegatedAgents":[{"agent":"ag2"},{"agent":"ag1","agentTools":["web_search"],"agentActs":["act.spend"]}]}`),
		Entry("an agent twice", 400, `{"delegatedAgents":[{"agent":"ag2"},{"agent":"ag2"}]}`),
		Entry("both forms", 400, `{"agent":"ag2","delegatedAgents":[{"agent":"ag2"}]}`),
		Entry("an unknown field in an agent", 400, `{"delegatedAgents":[{"agent":"ag2","owner":"bob"}]}`),
		Entry("too many agents", 400, `{"delegatedAgents":[`+strings.Repeat(`{"agent":"ag2"},`, contract.MaxDelegatedAgents)+`{"agent":"ag2"}]}`),
	)

	It("gives an add-on built before several agents only one", func() {
		code, out, body := req(http.MethodPut, "oldrunner", `{"agent":"ag2"}`)
		Expect(code).To(Equal(200), body)
		Expect(out.SeveralAgents).To(BeFalse())
		code, _, body = req(http.MethodPut, "oldrunner", two)
		Expect(code).To(Equal(400), body)
		d, _, err := store.Get(context.Background(), owner, "oldrunner")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Agents()).To(HaveLen(1))
		// The list form of one agent is still one agent.
		code, _, body = req(http.MethodPut, "oldrunner", `{"delegatedAgents":[{"agent":"ag2"}]}`)
		Expect(code).To(Equal(200), body)

		_, out, _ = req(http.MethodGet, "runner", "")
		Expect(out.SeveralAgents).To(BeTrue())
	})

	It("keeps the page, the other agents and stop when one agent cannot be read", func() {
		code, _, body := req(http.MethodPut, "runner", two)
		Expect(code).To(Equal(200), body)
		broken = "ag1"

		code, out, body := req(http.MethodGet, "runner", "")
		Expect(code).To(Equal(200), body)
		Expect(out.ToolChoicesUnavailable).To(BeTrue())
		Expect(out.ToolChoices).To(BeEmpty())
		Expect(out.DelegatedAgents).To(HaveLen(2))
		Expect(out.DelegatedAgents[0]).To(Equal(DelegatedAgentState{Agent: "ag1", AgentTools: []string{"web_search"}, ToolsChanged: []string{}, ToolsUnavailable: true}))
		Expect(out.DelegatedAgents[1].ToolsUnavailable).To(BeFalse())
		Expect(out.DelegatedAgents[1].AgentTools).To(Equal([]string{"write_file"}))

		// The other agent changes; the broken one is kept as it was.
		keep := `{"delegatedAgents":[{"agent":"ag1","agentTools":["web_search"]},{"agent":"ag2"}]}`
		code, _, body = req(http.MethodPut, "runner", keep)
		Expect(code).To(Equal(200), body)
		d, _, err := store.Get(context.Background(), owner, "runner")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Agents()).To(Equal([]delegations.DelegatedAgent{
			{Agent: "ag1", Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "s1"}}, Acts: []string{"act.spend"}},
			{Agent: "ag2", Tools: []delegations.AgentTool{}, Acts: []string{}},
		}))

		// Nothing can be added to it, and no new definition is approved.
		for _, more := range []string{
			`{"agent":"ag1","agentTools":["web_search","crm_lookup"]}`,
			`{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s2"}}`,
		} {
			code, _, body = req(http.MethodPut, "runner", more)
			Expect(code).To(Equal(400), body)
		}
		// An agent that was never chosen cannot be chosen while unreadable.
		broken = "ag2"
		code, _, body = req(http.MethodPut, "oldrunner", `{"agent":"ag2"}`)
		Expect(code).To(Equal(400), body)

		broken = "ag1"
		code, out, body = req(http.MethodDelete, "runner", "")
		Expect(code).To(Equal(200), body)
		Expect(out.Delegation).To(BeEmpty())
	})

	It("keeps whether the caller agreed that the add-on sees the tool names", func() {
		code, out, body := req(http.MethodPut, "runner", `{"agent":"ag2","agentTools":["write_file"],"agentToolHashes":{"write_file":"w"}}`)
		Expect(code).To(Equal(200), body)
		Expect(out.ToolNamesShown).To(BeFalse(), "a client that did not say so")
		code, out, body = req(http.MethodPut, "runner", `{"agent":"ag2","showToolNames":true}`)
		Expect(code).To(Equal(200), body)
		Expect(out.ToolNamesShown).To(BeTrue())
		d, _, _ := store.Get(context.Background(), owner, "runner")
		Expect(d.ToolNamesShown()).To(BeTrue())
	})

	It("keeps whether the caller allows direct tool calls, only for an add-on that asks", func() {
		choice := `"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s1"},"agentActs":["act.spend"]`
		code, out, body := req(http.MethodPut, "reader", `{`+choice+`}`)
		Expect(code).To(Equal(200), body)
		Expect(out.Agents).To(HaveLen(2), "the agents are offered to an add-on that asks for tool.call alone")
		Expect(out.ToolCalls).To(BeFalse())
		code, out, body = req(http.MethodPut, "reader", `{`+choice+`,"toolCalls":true}`)
		Expect(code).To(Equal(200), body)
		Expect(out.ToolCalls).To(BeTrue())
		d, _, _ := store.Get(context.Background(), owner, "reader")
		Expect(d.ToolCallsAllowed()).To(BeTrue())
		code, out, body = req(http.MethodPut, "reader", `{`+choice+`}`)
		Expect(code).To(Equal(200), body)
		Expect(out.ToolCalls).To(BeFalse(), "a write replaces the whole delegation")

		code, _, body = req(http.MethodPut, "runner", `{`+choice+`,"toolCalls":true}`)
		Expect(code).To(Equal(400), body)
		_, found, _ := store.Get(context.Background(), owner, "runner")
		Expect(found).To(BeFalse())
		code, _, body = req(http.MethodPut, "reader", `{"toolCalls":true}`)
		Expect(code).To(Equal(400), body)
	})

	It("keeps and withdraws the agreement to post into conversations", func() {
		ctx := context.Background()
		code, out, body := req(http.MethodGet, "poster", "")
		Expect(code).To(Equal(200), body)
		Expect(out.Conversations).To(BeFalse())

		code, out, body = req(http.MethodPut, "poster", `{"conversations":true}`)
		Expect(code).To(Equal(200), body)
		Expect(out.Conversations).To(BeTrue())
		d, found, err := store.Get(ctx, owner, "poster")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue(), "the agreement alone is a delegation")
		Expect(d.ConversationsAllowed()).To(BeTrue())
		conv, err := store.Conversation(ctx, d, "chat-1", time.Now())
		Expect(err).NotTo(HaveOccurred())

		// Saving nothing takes it back, with the conversations.
		code, out, body = req(http.MethodPut, "poster", `{}`)
		Expect(code).To(Equal(200), body)
		Expect(out.Conversations).To(BeFalse())
		_, found, err = store.ConversationByHandle(ctx, conv.Handle)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())

		code, _, body = req(http.MethodPut, "runner", `{"conversations":true}`)
		Expect(code).To(Equal(400), body)
		_, found, _ = store.Get(ctx, owner, "runner")
		Expect(found).To(BeFalse())
	})

	It("keeps and withdraws the agreement to notify, off until given", func() {
		code, out, body := req(http.MethodGet, "teller", "")
		Expect(code).To(Equal(200), body)
		Expect(out.Asks).To(Equal([]string{contract.InboxPostOp}))
		Expect(out.Inbox).To(BeFalse())

		code, out, body = req(http.MethodPut, "teller", `{"inbox":true}`)
		Expect(code).To(Equal(200), body)
		Expect(out.Inbox).To(BeTrue())
		Expect(out.Delegation).NotTo(BeEmpty(), "the agreement alone is a delegation")

		code, out, body = req(http.MethodPut, "teller", `{}`)
		Expect(code).To(Equal(200), body)
		Expect(out.Inbox).To(BeFalse())
		Expect(out.Delegation).To(BeEmpty())

		// An add-on that does not ask for it cannot be given it.
		code, _, body = req(http.MethodPut, "poster", `{"inbox":true}`)
		Expect(code).To(Equal(400), body)
		_, found, _ := store.Get(context.Background(), owner, "poster")
		Expect(found).To(BeFalse())
	})

	It("takes the agreement to notify only from the person's own browser session", func() {
		code, _, body := req(http.MethodPut, "teller", `{"inbox":true}`, func(r *http.Request) { r.Header.Del(ConfirmHeader) })
		Expect(code).To(Equal(403), body)
	})

	It("forgets the conversations when the agreement is taken back and something else stays", func() {
		ctx := context.Background()
		code, _, body := req(http.MethodPut, "notes", `{"model":"m1"}`)
		Expect(code).To(Equal(200), body)
		d, _, _ := store.Get(ctx, owner, "notes")
		conv, err := store.Conversation(ctx, d, "chat-1", time.Now())
		Expect(err).NotTo(HaveOccurred())
		code, _, body = req(http.MethodPut, "notes", `{"model":"m1"}`)
		Expect(code).To(Equal(200), body)
		_, found, err := store.ConversationByHandle(ctx, conv.Handle)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("refuses an agent where the caller may not use saved agents", func() {
		deps.Agents, deps.AgentTools = nil, nil
		build()
		code, out, _ := req(http.MethodGet, "runner", "")
		Expect(code).To(Equal(200))
		Expect(out.Agents).To(BeEmpty())
		code, _, _ = req(http.MethodPut, "runner", `{"agent":"ag1"}`)
		Expect(code).To(Equal(400))
	})

	It("takes an agent only from the person's own browser session", func() {
		code, _, body := req(http.MethodPut, "runner", `{"agent":"ag1","agentTools":["web_search"]}`, func(r *http.Request) { r.Header.Set("Authorization", "Bearer sk-x") })
		Expect(code).To(Equal(403), body)
		_, found, _ := store.Get(context.Background(), owner, "runner")
		Expect(found).To(BeFalse())
	})

	It("answers 404 for an add-on that asks for nothing or is not there", func() {
		for _, id := range []string{"quiet", "nothing", "Bad..Name"} {
			code, _, _ := req(http.MethodGet, id, "")
			Expect(code).To(Equal(404), id)
			code, _, _ = req(http.MethodPut, id, `{"model":"m1"}`)
			Expect(code).To(Equal(404), id)
		}
	})

	DescribeTable("takes a change only from the person's own browser session",
		func(method string, mod func(*http.Request)) {
			_, err := store.Put(context.Background(), owner, "notes", "mine", "", timeNow())
			Expect(err).NotTo(HaveOccurred())
			code, _, body := req(method, "notes", `{"model":"m1"}`, mod)
			Expect(code).To(Equal(403), body)
			Expect(body).To(ContainSubstring("not_human_surface"))
			d, found, _ := store.Get(context.Background(), owner, "notes")
			Expect(found).To(BeTrue())
			Expect(d.Model).To(BeEmpty())
		},
		Entry("an API key on a write", http.MethodPut, func(r *http.Request) { r.Header.Set("Authorization", "Bearer sk-x") }),
		Entry("no confirmation on a write", http.MethodPut, func(r *http.Request) { r.Header.Del(ConfirmHeader) }),
		Entry("the confirmation of another add-on", http.MethodPut, func(r *http.Request) { r.Header.Set(ConfirmHeader, "other") }),
		Entry("a tool call", http.MethodPut, func(r *http.Request) { r.Header.Set("X-LocalAI-Tool-Call", "1") }),
		Entry("an API key on a delete", http.MethodDelete, func(r *http.Request) { r.Header.Set("Authorization", "Bearer sk-x") }),
		Entry("a cross-site delete", http.MethodDelete, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }),
	)

	It("answers 503 when the owner cannot say what the add-on asks for", func() {
		deps.Asks = func(context.Context, contract.Actor, string) (DelegationAsks, bool, error) {
			return DelegationAsks{}, false, errors.New("down")
		}
		build()
		code, _, _ := req(http.MethodGet, "notes", "")
		Expect(code).To(Equal(503))
	})
})

func timeNow() time.Time { return time.Now() }
