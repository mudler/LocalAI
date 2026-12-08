// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the agent setup routes", func() {
	var (
		store   delegations.Store
		e       *echo.Echo
		deps    AgentSetupDeps
		applied [][]AgentSetupChange
		// suggest is what the installed manifest of "helper" suggests now.
		suggest *contract.DelegationCapability
		acts    []string
	)
	owner := auth.AddonLocalOwnerID
	build := func() {
		e = echo.New()
		mode := WithOwnership(auth.AddonModeLocalOwner)
		e.GET("/api/addons/:id/agent-setup", GetAgentSetup(deps, nil, mode))
		e.POST("/api/addons/:id/agent-setup", PostAgentSetup(deps, nil, mode))
	}
	BeforeEach(func() {
		s, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		store, applied, acts = s, nil, []string{}
		suggest = &contract.DelegationCapability{
			AgentSetup: &contract.AgentSetup{Skills: []string{"helper-skill"}, Instructions: &contract.Localized{Text: "Hand long tasks to the helper."},
				Acts: []contract.SetupAct{{Grant: "act.addons", Reason: &contract.Localized{Text: "It acts while you are away."}}}},
			AgentRoles: []contract.AgentRole{{ID: "worker", Title: &contract.Localized{Text: "Does the work"}}},
		}
		deps = AgentSetupDeps{
			Asks: func(_ context.Context, _ contract.Actor, id string) (DelegationAsks, bool, error) {
				switch id {
				case "helper":
					return DelegationAsks{Ops: []string{contract.AgentRunOp}, SeveralAgents: true, Delegation: suggest}, true, nil
				case "notes":
					return DelegationAsks{Ops: []string{contract.ConnectorNotifyOp}}, true, nil
				}
				return DelegationAsks{}, false, nil
			},
			Store: store,
			Owner: func(string) string { return owner },
			States: func(_ context.Context, o string, want AgentSetupWant) ([]AgentSetupAgent, error) {
				if o != owner {
					return nil, nil
				}
				Expect(want).To(Equal(AgentSetupWant{AddonID: "helper", Skills: []string{"helper-skill"}, Instructions: "Hand long tasks to the helper."}))
				return []AgentSetupAgent{
					{ID: "ag1", Name: "Researcher", Revision: "r1", Has: AgentSetupHas{Skills: []string{}, Acts: []string{}}, Uses: AgentSetupUses{Chats: 3, Automations: 1}},
					{ID: "ag2", Name: "Writer", Revision: "r2", Has: AgentSetupHas{Addon: true, Skills: []string{"helper-skill"}, Acts: []string{"act.spend"}}},
				}, nil
			},
			Apply: func(_ context.Context, o, agent, revision string, changes []AgentSetupChange) (AgentSetupApplied, error) {
				switch {
				case o != owner || agent != "ag1":
					return AgentSetupApplied{}, ErrNoAgent
				case revision != "r1":
					return AgentSetupApplied{}, ErrSetupConflict
				}
				applied = append(applied, changes)
				out := AgentSetupApplied{Revision: "r1b", Applied: changes, Acts: acts}
				for _, ch := range slices.Backward(changes) {
					undo := map[string]string{"addAddon": "removeAddon", "addSkill": "removeSkill", "appendInstructions": "removeInstructions", "grant": "revoke"}[ch.Op]
					out.Undo = append(out.Undo, AgentSetupChange{Op: undo, Value: ch.Value})
					switch ch.Op {
					case "addAddon":
						out.Addons = append(out.Addons, ch.Value)
					case "addSkill":
						out.Skills = append(out.Skills, ch.Value)
					case "appendInstructions":
						out.Instructions = ch.Value
					case "grant":
						out.Acts = append(out.Acts, ch.Value)
					}
				}
				return out, nil
			},
		}
		build()
	})
	req := func(method, id, body string, mod ...func(*http.Request)) (int, string) {
		r := httptest.NewRequest(method, "/api/addons/"+id+"/agent-setup", strings.NewReader(body))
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
		return rec.Code, rec.Body.String()
	}

	It("shows the suggestion, the roles and where each agent stands", func() {
		_, err := store.Put(context.Background(), owner, "helper", "", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = store.SetAgents(context.Background(), owner, "helper", []delegations.DelegatedAgent{{Agent: "ag2", Roles: []string{"worker", "retired"}}}, time.Now())
		Expect(err).NotTo(HaveOccurred())

		code, body := req(http.MethodGet, "helper", "")
		Expect(code).To(Equal(200), body)
		var out AgentSetupResponse
		Expect(json.Unmarshal([]byte(body), &out)).To(Succeed())
		Expect(out.Suggestion.Skills).To(Equal([]string{"helper-skill"}))
		Expect(out.Suggestion.Instructions).To(Equal("Hand long tasks to the helper."))
		Expect(out.Suggestion.Acts).To(Equal([]AgentSetupActView{{Grant: "act.addons", Reason: "It acts while you are away.", Widens: true}}))
		Expect(out.Roles).To(HaveLen(1))
		Expect(out.Agents).To(HaveLen(2))
		Expect(out.Agents[0].Delegated).To(BeFalse())
		Expect(out.Agents[0].Roles).To(BeEmpty())
		Expect(out.Agents[0].Uses).To(Equal(AgentSetupUses{Chats: 3, Automations: 1}))
		Expect(out.Agents[1].Delegated).To(BeTrue())
		Expect(out.Agents[1].Roles).To(Equal([]string{"worker"}), "a role the add-on dropped is not shown")
		Expect(body).To(ContainSubstring(`"revision":"r1"`))
	})

	It("applies the ticked changes of the suggestion and returns the undo", func() {
		code, body := req(http.MethodPost, "helper", `{"agent":"ag1","revision":"r1","changes":[{"op":"addAddon","value":"helper"},{"op":"addSkill","value":"helper-skill"},`+
			`{"op":"appendInstructions","value":"Hand long tasks to the helper.\nAsk me first."},{"op":"grant","value":"act.addons"}]}`)
		Expect(code).To(Equal(200), body)
		var out AgentSetupResult
		Expect(json.Unmarshal([]byte(body), &out)).To(Succeed())
		Expect(out.Applied).To(HaveLen(4))
		Expect(out.Revision).To(Equal("r1b"))
		Expect(out.Undo.Agent).To(Equal("ag1"))
		Expect(out.Undo.Revision).To(Equal("r1b"))
		Expect(out.Undo.Changes[0]).To(Equal(AgentSetupChange{Op: "revoke", Value: "act.addons"}))
		Expect(out.Has.Addon).To(BeTrue())
		Expect(out.Has.Instructions).To(BeTrue())
		Expect(out.Reconfirm).To(BeFalse(), "the agent does not work for the add-on yet")

		// The undo is a request of the same route.
		applied = nil
		deps.Apply = func(_ context.Context, _, agent, revision string, changes []AgentSetupChange) (AgentSetupApplied, error) {
			applied = append(applied, changes)
			return AgentSetupApplied{Revision: "r1c", Applied: changes}, nil
		}
		build()
		undo, _ := json.Marshal(out.Undo)
		code, body = req(http.MethodPost, "helper", string(undo))
		Expect(code).To(Equal(200), body)
		Expect(applied).To(HaveLen(1))
	})

	It("asks to save the delegation again when a delegated agent gains a grant", func() {
		_, err := store.Put(context.Background(), owner, "helper", "", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = store.SetAgents(context.Background(), owner, "helper", []delegations.DelegatedAgent{{Agent: "ag1"}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		code, body := req(http.MethodPost, "helper", `{"agent":"ag1","revision":"r1","changes":[{"op":"grant","value":"act.addons"}]}`)
		Expect(code).To(Equal(200), body)
		Expect(body).To(ContainSubstring(`"reconfirm":true`))
		d, _, _ := store.Get(context.Background(), owner, "helper")
		Expect(d.Agents()[0].Acts).To(BeEmpty(), "the delegation does not widen by itself")
	})

	DescribeTable("refuses a change the installed add-on does not suggest, and applies nothing",
		func(body string, want int) {
			code, b := req(http.MethodPost, "helper", body)
			Expect(code).To(Equal(want), b)
			Expect(applied).To(BeEmpty())
		},
		Entry("another add-on", `{"agent":"ag1","revision":"r1","changes":[{"op":"addAddon","value":"other"}]}`, 400),
		Entry("a skill it does not suggest", `{"agent":"ag1","revision":"r1","changes":[{"op":"addSkill","value":"other-skill"}]}`, 400),
		Entry("a grant it does not ask for", `{"agent":"ag1","revision":"r1","changes":[{"op":"grant","value":"act.spend"}]}`, 400),
		Entry("a grant that is not an act", `{"agent":"ag1","revision":"r1","changes":[{"op":"grant","value":"memory.write"}]}`, 400),
		Entry("hidden text", `{"agent":"ag1","revision":"r1","changes":[{"op":"appendInstructions","value":"ok‮gnirts"}]}`, 400),
		Entry("too much text", `{"agent":"ag1","revision":"r1","changes":[{"op":"appendInstructions","value":"`+strings.Repeat("a", contract.MaxSetupInstructions+1)+`"}]}`, 400),
		Entry("an unknown change", `{"agent":"ag1","revision":"r1","changes":[{"op":"rename","value":"x"}]}`, 400),
		Entry("a grant to take back that is not an act", `{"agent":"ag1","revision":"r1","changes":[{"op":"revoke","value":"memory.write"}]}`, 400),
		Entry("one bad change among good ones", `{"agent":"ag1","revision":"r1","changes":[{"op":"addAddon","value":"helper"},{"op":"grant","value":"act.send"}]}`, 400),
		Entry("no change", `{"agent":"ag1","revision":"r1","changes":[]}`, 400),
		Entry("no revision", `{"agent":"ag1","changes":[{"op":"addAddon","value":"helper"}]}`, 400),
		Entry("an unknown field", `{"agent":"ag1","revision":"r1","owner":"bob","changes":[{"op":"addAddon","value":"helper"}]}`, 400),
		Entry("somebody else's agent", `{"agent":"theirs","revision":"r1","changes":[{"op":"addAddon","value":"helper"}]}`, 404),
		Entry("an agent changed meanwhile", `{"agent":"ag1","revision":"old","changes":[{"op":"addAddon","value":"helper"}]}`, 409),
	)

	It("applies nothing that a newer version suggests until it is installed, and nothing an older one no longer suggests", func() {
		suggest = &contract.DelegationCapability{AgentSetup: &contract.AgentSetup{Skills: []string{"helper-skill"}}}
		build()
		code, body := req(http.MethodPost, "helper", `{"agent":"ag1","revision":"r1","changes":[{"op":"grant","value":"act.addons"}]}`)
		Expect(code).To(Equal(400), body)
		code, body = req(http.MethodPost, "helper", `{"agent":"ag1","revision":"r1","changes":[{"op":"appendInstructions","value":"x"}]}`)
		Expect(code).To(Equal(400), body)
		// Taking back is always possible.
		code, body = req(http.MethodPost, "helper", `{"agent":"ag1","revision":"r1","changes":[{"op":"revoke","value":"act.addons"},{"op":"removeInstructions","value":"x"}]}`)
		Expect(code).To(Equal(200), body)
	})

	DescribeTable("takes a change only from the person's own browser session",
		func(mod func(*http.Request)) {
			code, body := req(http.MethodPost, "helper", `{"agent":"ag1","revision":"r1","changes":[{"op":"addAddon","value":"helper"}]}`, mod)
			Expect(code).To(Equal(403), body)
			Expect(body).To(ContainSubstring("not_human_surface"))
			Expect(applied).To(BeEmpty())
		},
		Entry("an API key", func(r *http.Request) { r.Header.Set("Authorization", "Bearer sk-x") }),
		Entry("no confirmation", func(r *http.Request) { r.Header.Del(ConfirmHeader) }),
		Entry("the confirmation of another add-on", func(r *http.Request) { r.Header.Set(ConfirmHeader, "notes") }),
		Entry("a page of another site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }),
	)

	It("answers 404 for an add-on without a setup, one that is not there, and where agents are off", func() {
		for _, id := range []string{"notes", "nothing"} {
			code, body := req(http.MethodGet, id, "")
			Expect(code).To(Equal(404), body)
		}
		deps.States = nil
		build()
		code, body := req(http.MethodGet, "helper", "")
		Expect(code).To(Equal(404), body)
	})
})
