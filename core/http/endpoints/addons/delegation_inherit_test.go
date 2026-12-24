// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("delegated agents that follow their tools", func() {
	var (
		store  delegations.Store
		e      *echo.Echo
		ag     AgentToolChoices
		opted  bool
		broken bool
		since  uint64
	)
	owner := auth.AddonLocalOwnerID
	bash := DelegationToolOption{Name: "bash", Writes: true, Origin: "provider:sandbox", Hash: "b", Title: "Bash", Source: "Sandbox", SourceKind: "addon"}
	search := DelegationToolOption{Name: "web_search", Origin: "host", Hash: "s", Title: "Web search", Source: "Web", SourceKind: "builtin"}
	mail := DelegationToolOption{Name: "send_mail", Writes: true, Origin: "host", Hash: "m", Title: "Send mail", Source: "Mail", SourceKind: "builtin"}
	standIn := DelegationToolOption{Name: "addon__sandbox__unavailable", Writes: true, Origin: "host", Hash: "u", Title: "Unavailable", Source: "Sandbox", SourceKind: "addon", StandIn: true}

	BeforeEach(func() {
		s, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		store, opted, broken, since = s, true, false, 1
		ag = AgentToolChoices{Acts: []string{"act.spend"}, Tools: []DelegationToolOption{bash, mail, search}}
		deps := DelegationDeps{
			Asks: func(context.Context, contract.Actor, string) (DelegationAsks, bool, error) {
				asks := DelegationAsks{Ops: []string{contract.AgentRunOp, contract.ToolCallOp}}
				if opted {
					asks.Delegation = &contract.DelegationCapability{RunTools: contract.RunToolsAgent}
					asks.RunToolsSince = since
				}
				return asks, true, nil
			},
			Store: store,
			Owner: func(string) string { return owner },
			Agents: func(context.Context, string) ([]DelegationAgentOption, error) {
				return []DelegationAgentOption{{ID: "ag1", Name: "Worker"}}, nil
			},
			AgentTools: func(context.Context, string, string) (AgentToolChoices, error) {
				if broken {
					return AgentToolChoices{}, errors.New("studio: a folder of the agent is missing")
				}
				return ag, nil
			},
		}
		e = echo.New()
		mode := WithOwnership(auth.AddonModeLocalOwner)
		e.GET("/api/addons/:id/delegation", GetDelegation(deps, nil, mode))
		e.PUT("/api/addons/:id/delegation", PutDelegation(deps, nil, mode))
	})
	req := func(method, body string) (int, DelegationResponse, string) {
		r := httptest.NewRequest(method, "/api/addons/runner/delegation", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set(ConfirmHeader, "runner")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		var out DelegationResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	put := func(body string) DelegationResponse {
		code, out, raw := req(http.MethodPut, body)
		Expect(code).To(Equal(200), raw)
		return out
	}
	stored := func() delegations.DelegatedAgent {
		d, _, err := store.Get(context.Background(), owner, "runner")
		Expect(err).NotTo(HaveOccurred())
		a, ok := d.AgentByID("ag1")
		Expect(ok).To(BeTrue())
		return a
	}
	names := func(tools []delegations.AgentTool) []string {
		out := []string{}
		for _, t := range tools {
			out = append(out, t.Name)
		}
		return out
	}
	const inherit = `{"agent":"ag1","toolMode":"inherit","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"],"excludedTools":["send_mail"]}`
	const list = `{"agent":"ag1","agentTools":["bash","web_search"],"agentToolHashes":{"bash":"b","web_search":"s"},"agentActs":["act.spend"]}`

	It("stores the mode and the tools switched off, and says that the add-on takes it", func() {
		out := put(inherit)
		Expect(out.InheritTools).To(BeTrue())
		Expect(out.DelegatedAgents[0].ToolMode).To(Equal("inherit"))
		Expect(out.DelegatedAgents[0].ExcludedTools).To(Equal([]string{"send_mail"}))
		Expect(stored().Inherits()).To(BeTrue())
		Expect(names(stored().Tools)).To(Equal([]string{"web_search"}))
	})

	It("never lists an excluded tool for tool.call", func() {
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"],"excludedTools":["web_search"]}`)
		Expect(stored().Tools).To(BeEmpty())
	})

	It("keeps a choice made before as a list, also on a save of a client that knows no mode", func() {
		out := put(list)
		Expect(out.DelegatedAgents[0].ToolMode).To(BeEmpty())
		put(list)
		Expect(stored().Inherits()).To(BeFalse())
	})

	It("keeps the mode on a save of a client that knows none, and switches off what that client unticked", func() {
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":["bash","web_search"],"agentToolHashes":{"bash":"b","web_search":"s"},"agentActs":["act.spend"],"excludedTools":["send_mail"]}`)
		put(`{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"]}`)
		Expect(stored().Inherits()).To(BeTrue())
		Expect(offNames(stored().Excluded)).To(Equal([]string{"bash", "send_mail"}))
		// Ticking it there switches it on again.
		put(list)
		Expect(offNames(stored().Excluded)).To(Equal([]string{"send_mail"}))
	})

	It("goes back to a list when the client says so", func() {
		put(inherit)
		put(`{"agent":"ag1","toolMode":"list","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"]}`)
		Expect(stored().Inherits()).To(BeFalse())
		// What was switched off stays for when the mode is chosen again.
		Expect(offNames(stored().Excluded)).To(Equal([]string{"send_mail"}))
	})

	It("refuses the mode for an add-on that does not take it, and reads a stored one as a list", func() {
		put(inherit)
		opted = false
		_, out, _ := req(http.MethodGet, "")
		Expect(out.InheritTools).To(BeFalse())
		Expect(out.DelegatedAgents[0].ToolMode).To(BeEmpty())
		code, _, body := req(http.MethodPut, inherit)
		Expect(code).To(Equal(400), body)
		put(`{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"]}`)
		Expect(stored().Inherits()).To(BeFalse())
	})

	It("still checks the act grants of an inheriting choice", func() {
		code, _, body := req(http.MethodPut, `{"agent":"ag1","toolMode":"inherit","agentActs":[]}`)
		Expect(code).To(Equal(409), body)
	})

	Describe("a tool that is unavailable now", func() {
		BeforeEach(func() {
			put(list)
			ag.Tools = []DelegationToolOption{mail, search, standIn}
		})

		It("stays allowed, is offered as a choice marked unavailable, and asks for no new confirmation", func() {
			_, out, _ := req(http.MethodGet, "")
			st := out.DelegatedAgents[0]
			Expect(st.AgentTools).To(Equal([]string{"bash", "web_search"}))
			Expect(st.UnavailableTools).To(Equal([]string{"bash"}))
			Expect(st.ToolsChanged).To(BeEmpty())
			Expect(st.Reconfirm).To(BeFalse())
			var rows []DelegationToolOption
			for _, c := range out.ToolChoices {
				if c.Unavailable {
					rows = append(rows, c)
				}
			}
			Expect(rows).To(HaveLen(1))
			Expect(rows[0].Name).To(Equal("bash"))
			Expect(rows[0].Hash).To(Equal("b"))
		})

		It("survives a save that sends it, and a save of a client that does not see it", func() {
			put(`{"agent":"ag1","toolMode":"list","agentTools":["bash","web_search"],"agentToolHashes":{"bash":"b","web_search":"s"},"agentActs":["act.spend"]}`)
			Expect(names(stored().Tools)).To(Equal([]string{"bash", "web_search"}))
			put(`{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"]}`)
			Expect(names(stored().Tools)).To(Equal([]string{"bash", "web_search"}))
			Expect(stored().Tools[0].Hash).To(Equal("b"))
		})

		It("goes when the person switches it off", func() {
			put(`{"agent":"ag1","toolMode":"list","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"]}`)
			Expect(names(stored().Tools)).To(Equal([]string{"web_search"}))
		})

		It("stays switched off in an inheriting choice", func() {
			put(`{"agent":"ag1","toolMode":"inherit","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"],"excludedTools":["bash"]}`)
			Expect(offNames(stored().Excluded)).To(Equal([]string{"bash"}))
			Expect(names(stored().Tools)).To(Equal([]string{"web_search"}))
			_, out, _ := req(http.MethodGet, "")
			Expect(out.DelegatedAgents[0].UnavailableTools).To(BeEmpty())
		})

		It("is not added by a save when it was never allowed", func() {
			code, _, body := req(http.MethodPut, `{"agent":"ag1","toolMode":"list","agentTools":["ghost"],"agentActs":["act.spend"]}`)
			Expect(code).To(Equal(400), body)
		})
	})

	It("asks again for the mode after a version of the add-on dropped it", func() {
		put(inherit)
		// Version B drops runTools, C restores it: the count starts anew.
		since = 3
		_, out, _ := req(http.MethodGet, "")
		Expect(out.DelegatedAgents[0].ToolMode).To(BeEmpty())
		Expect(out.DelegatedAgents[0].ExcludedTools).To(Equal([]string{"send_mail"}))

		// Saving something else is no confirmation, and keeps what was
		// switched off.
		put(`{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"]}`)
		Expect(stored().RunToolsSince).To(Equal(uint64(1)))
		out = put(`{"agent":"ag1","toolMode":"list","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"},"agentActs":["act.spend"]}`)
		Expect(out.DelegatedAgents[0].ToolMode).To(BeEmpty())
		Expect(offNames(stored().Excluded)).To(Equal([]string{"send_mail"}))

		out = put(inherit)
		Expect(out.DelegatedAgents[0].ToolMode).To(Equal("inherit"))
		Expect(stored().RunToolsSince).To(Equal(uint64(3)))
	})

	It("keeps a switch off on the tool when its connector renames it", func() {
		sendA := DelegationToolOption{Name: "send_email", ID: "connector:a/send_email", Writes: true, Origin: "connector:a/send_email", Hash: "a"}
		ag.Tools = []DelegationToolOption{sendA, search}
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"agentActs":["act.spend"],"excludedTools":["send_email"]}`)
		Expect(stored().Excluded).To(Equal([]delegations.ExcludedTool{{Name: "send_email", ID: "connector:a/send_email"}}))

		// A second connector brings the same name: both take a prefix.
		sendA.Name = "work__send_email"
		ag.Tools = []DelegationToolOption{sendA, {Name: "home__send_email", ID: "connector:b/send_email", Writes: true, Origin: "connector:b/send_email", Hash: "h"}, search}
		_, out, _ := req(http.MethodGet, "")
		Expect(out.DelegatedAgents[0].ExcludedTools).To(Equal([]string{"work__send_email"}))
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"agentActs":["act.spend"],"excludedTools":["work__send_email"]}`)
		Expect(stored().Excluded).To(Equal([]delegations.ExcludedTool{{Name: "work__send_email", ID: "connector:a/send_email"}}))
	})

	It("does not allow the switched off tool when another of its name is allowed", func() {
		ag.Tools = []DelegationToolOption{{Name: "send_email", ID: "connector:a/send_email", Origin: "connector:a/send_email", Hash: "a"}}
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"agentActs":["act.spend"],"excludedTools":["send_email"]}`)
		ag.Tools = []DelegationToolOption{{Name: "send_email", ID: "connector:b/send_email", Origin: "connector:b/send_email", Hash: "h"}}
		_, out, _ := req(http.MethodGet, "")
		Expect(out.DelegatedAgents[0].ExcludedTools).To(Equal([]string{"send_email"}))
		out = put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"agentActs":["act.spend"],"excludedTools":[]}`)
		Expect(out.DelegatedAgents[0].ExcludedTools).To(BeEmpty())
		Expect(stored().Excluded).To(Equal([]delegations.ExcludedTool{{ID: "connector:a/send_email"}}))
	})

	It("only narrows an agent that cannot be read", func() {
		put(list)
		broken = true
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":["bash","web_search"]}`)
		Expect(stored().Inherits()).To(BeFalse())
		broken = false
		put(inherit)
		broken = true
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"excludedTools":["bash"]}`)
		Expect(offNames(stored().Excluded)).To(Equal([]string{"bash", "send_mail", "web_search"}))
	})
})

// offNames are the names of the stored switched-off tools.
func offNames(list []delegations.ExcludedTool) []string {
	var out []string
	for _, e := range list {
		out = append(out, e.Name)
	}
	return out
}
