// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// scopingRunner adds the resource limit of each agent, by add-on, to the fake
// runner.
type scopingRunner struct {
	*fakeRunner
	limits map[string]map[string]*contract.AgentLimit // agent -> add-on -> limit
}

func (r scopingRunner) AgentLimit(_ context.Context, _, agentID, addonID string) (*contract.AgentLimit, error) {
	return r.limits[agentID][addonID], nil
}

// failingScoper cannot say the limit of any agent.
type failingScoper struct{ scopingRunner }

func (failingScoper) AgentLimit(context.Context, string, string, string) (*contract.AgentLimit, error) {
	return nil, errors.New("cannot read the agent")
}

func limitOf(entries ...string) *contract.AgentLimit {
	l := &contract.AgentLimit{Resources: []contract.AgentLimitEntry{}}
	for i := 0; i+1 < len(entries); i += 2 {
		l.Resources = append(l.Resources, contract.AgentLimitEntry{ResourceID: entries[i], Mode: entries[i+1]})
	}
	return l
}

var _ = Describe("the resource limit of a delegated agent", func() {
	var (
		f  *delegatedFixture
		fr *fakeRunner
	)
	ctx := context.Background()
	atLevel := func(level uint64) {
		f.host.Addon = func(_ context.Context, addonID string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Helper", FeatureLevel: level}, addonID == "notes", nil
		}
	}
	BeforeEach(func() {
		f = newDelegatedFixture()
		fr = &fakeRunner{states: map[string]fakeState{}}
		atLevel(contract.AgentScopeFeatureLevel)
	})

	view := func(op string) map[string]json.RawMessage {
		GinkgoHelper()
		f.live("notes", op, "ann")
		code, out := f.call("notes", op, contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var v struct {
			Agents []map[string]json.RawMessage `json:"agents"`
		}
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		Expect(v.Agents).To(HaveLen(2))
		return map[string]json.RawMessage{"ag1": mustJSON(v.Agents[0]), "ag2": mustJSON(v.Agents[1])}
	}
	delegateTwoAgents := func() {
		f.delegate("ann", "notes", "", "")
		_, err := f.store.SetAgents(ctx, "ann", "notes", []delegations.DelegatedAgent{{Agent: "ag1"}, {Agent: "ag2"}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
	}

	It("shows the limit of the calling add-on only, and nothing for an agent with none", func() {
		f.host.Agents = scopingRunner{fr, map[string]map[string]*contract.AgentLimit{
			"ag1": {"notes": limitOf("r1", "write", "r2", "read"), "other": limitOf("x1", "write")},
		}}
		delegateTwoAgents()
		agents := view("g1")
		Expect(string(agents["ag1"])).To(ContainSubstring(`"limit":{"resources":[{"resourceId":"r1","mode":"write"},{"resourceId":"r2","mode":"read"}]}`))
		Expect(string(agents["ag1"])).NotTo(ContainSubstring("x1"), "another add-on's limit is never shown")
		Expect(string(agents["ag2"])).NotTo(ContainSubstring("limit"))
	})

	It("shows a limit to nothing as an empty list", func() {
		f.host.Agents = scopingRunner{fr, map[string]map[string]*contract.AgentLimit{"ag1": {"notes": limitOf()}}}
		delegateTwoAgents()
		Expect(string(view("g2")["ag1"])).To(ContainSubstring(`"limit":{"resources":[]}`))
	})

	It("shows no limit, and does not ask, for an add-on below level 33", func() {
		atLevel(contract.AgentScopeFeatureLevel - 1)
		f.host.Agents = failingScoper{scopingRunner{fr, map[string]map[string]*contract.AgentLimit{"ag1": {"notes": limitOf("r1", "write")}}}}
		delegateTwoAgents()
		for _, a := range view("g4") {
			Expect(string(a)).NotTo(ContainSubstring("limit"))
		}
	})

	It("is an error, not an agent with no limit, when the limit of an agent is too long to be one", func() {
		var pairs []string
		for i := 0; i <= contract.MaxAgentLimitEntries; i++ {
			pairs = append(pairs, fmt.Sprintf("r%03d", i), "read")
		}
		f.host.Agents = scopingRunner{fr, map[string]map[string]*contract.AgentLimit{"ag1": {"notes": limitOf(pairs...)}}}
		delegateTwoAgents()
		f.live("notes", "g6", "ann")
		code, _ := f.call("notes", "g6", contract.DelegationGetOp, map[string]any{})
		Expect(code).NotTo(Equal(http.StatusOK))
	})

	It("is an error when the host cannot say the limit of an add-on of level 33", func() {
		f.host.Agents = failingScoper{scopingRunner{fr, nil}}
		delegateTwoAgents()
		f.live("notes", "g5", "ann")
		code, _ := f.call("notes", "g5", contract.DelegationGetOp, map[string]any{})
		Expect(code).NotTo(Equal(http.StatusOK))
	})

	It("leaves the limit out when the runner cannot say it", func() {
		f.host.Agents = fr
		delegateTwoAgents()
		for _, a := range view("g3") {
			Expect(string(a)).NotTo(ContainSubstring("limit"))
		}
	})
})

var _ = Describe("connections chosen by the resource of a notification", func() {
	var f *delegatedFixture
	ctx := context.Background()
	BeforeEach(func() {
		f = newDelegatedFixture()
		f.host.Addon = func(_ context.Context, addonID string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Helper", Purposes: []string{"questions"}}, addonID == "notes", nil
		}
		for id, agent := range map[string]string{"b-ann": "agA", "b-sms": "agB", "b-down2": "agC", "b-none": ""} {
			f.bindings[id] = NotifyBinding{ID: id, Owner: "ann", Kind: "telegram", Name: id, NotifyChat: "1", Enabled: true, AgentID: agent}
		}
		f.bindings["b-ann"] = NotifyBinding{ID: "b-ann", Owner: "ann", Kind: "telegram", Name: "A", NotifyChat: "100", Enabled: true, Buttons: true, AgentID: "agA"}
		f.bindings["b-sms"] = NotifyBinding{ID: "b-sms", Owner: "ann", Kind: "sms", Name: "B", NotifyChat: "+1", Enabled: true, AgentID: "agB"}
		f.host.Agents = scopingRunner{&fakeRunner{states: map[string]fakeState{}}, map[string]map[string]*contract.AgentLimit{
			"agA": {"notes": limitOf("r1", "write")},
			"agB": {"notes": limitOf("r2", "read")},
			"agC": {"notes": limitOf("r1", "read")},
			"agD": {"notes": limitOf("r1", "write"), "other": limitOf("r5", "write")},
		}}
	})
	choose := func(conns ...delegations.Connection) string {
		d, err := f.store.Put(ctx, "ann", "notes", conns[0].Binding, "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = f.store.SetAgents(ctx, "ann", "notes", nil, time.Now(), delegations.WithConnections(conns))
		Expect(err).NotTo(HaveOccurred())
		return d.ID
	}
	three := func() string {
		return choose(
			delegations.Connection{Binding: "b-none", Purposes: []string{"questions"}},
			delegations.Connection{Binding: "b-ann", Purposes: []string{"questions"}},
			delegations.Connection{Binding: "b-sms", Purposes: []string{"questions"}},
		)
	}
	send := func(id string, extra map[string]any) []string {
		GinkgoHelper()
		f.posts = nil
		args := map[string]any{"delegation": id, "text": "hi"}
		for k, v := range extra {
			args[k] = v
		}
		code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, args)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var got []string
		for _, p := range f.posts {
			got = append(got, p.Binding.ID)
		}
		return got
	}

	It("filters defaults before agent matching and checks resource visibility before disclosure, posting and retry", func() {
		f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
			return AddonFacts{FeatureLevel: contract.AgentScopeFeatureLevel, Purposes: []string{"questions"}}, true, nil
		}
		f.host.ResourceAllowed = func(owner, addonID, id string) bool { return owner == "ann" && addonID == "notes" && id == "r1" }
		id := three()
		f.live("notes", "list", "ann")
		code, out := f.call("notes", "list", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK))
		var view contract.DelegationView
		Expect(json.Unmarshal(out.Result, &view)).To(Succeed())
		Expect(view.Connections[1].DefaultResources).To(Equal([]string{"r1"}))
		Expect(view.Connections[2].DefaultResources).To(BeEmpty())
		choose(delegations.Connection{Binding: "b-ann", Default: new(false), Purposes: []string{"questions"}}, delegations.Connection{Binding: "b-none", Purposes: []string{"questions"}})
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r1"})).To(Equal([]string{"b-none"}))
		Expect(f.posts[0].Check(ctx)).To(BeTrue())
		f.host.ResourceAllowed = func(string, string, string) bool { return false }
		Expect(f.posts[0].Check(ctx)).To(BeFalse())
		code, _ = f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "purpose": "questions", "resourceId": "r1", "text": "Hi"})
		Expect(code).To(Equal(http.StatusForbidden))
	})
	It("reaches only the connection whose agent lists the resource", func() {
		id := three()
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r1"})).To(Equal([]string{"b-ann"}))
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r2"})).To(Equal([]string{"b-sms"}))
	})
	It("picks a connection that is not the first when no purpose is given", func() {
		id := three()
		Expect(send(id, map[string]any{"resourceId": "r2"})).To(Equal([]string{"b-sms"}))
	})
	It("falls back to the choice without a resource when no agent lists it", func() {
		id := three()
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r3"})).To(Equal([]string{"b-none", "b-ann", "b-sms"}))
		Expect(send(id, map[string]any{"resourceId": "r3"})).To(Equal([]string{"b-none"}))
	})
	It("behaves as before without a resource", func() {
		id := three()
		Expect(send(id, map[string]any{"purpose": "questions"})).To(HaveLen(3))
		Expect(send(id, nil)).To(Equal([]string{"b-none"}))
	})
	It("reaches every connection whose agent lists the resource", func() {
		f.bindings["b-down2"] = NotifyBinding{ID: "b-down2", Owner: "ann", Kind: "telegram", Name: "C", NotifyChat: "1", Enabled: true, AgentID: "agC"}
		id := choose(
			delegations.Connection{Binding: "b-ann", Purposes: []string{"questions"}},
			delegations.Connection{Binding: "b-down2", Purposes: []string{"questions"}},
			delegations.Connection{Binding: "b-sms", Purposes: []string{"questions"}},
		)
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r1"})).To(Equal([]string{"b-ann", "b-down2"}))
	})
	It("skips a connection that is turned off and falls back when it was the only one listing", func() {
		f.bindings["b-ann"] = NotifyBinding{ID: "b-ann", Owner: "ann", Kind: "telegram", Name: "A", NotifyChat: "100", AgentID: "agA"} // not enabled
		id := three()
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r1"})).To(Equal([]string{"b-none", "b-sms"}))
	})
	It("counts the copies that were sent against the hourly limit", func() {
		id := three()
		for range NotifyPerHour {
			Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r1"})).To(HaveLen(1))
		}
		code, _ := f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi", "purpose": "questions", "resourceId": "r1"})
		Expect(code).NotTo(Equal(http.StatusOK))
	})
	It("refuses text that is not a resource ID", func() {
		id := three()
		code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi", "resourceId": "x y"})
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
	})
	It("ignores the resource when the runner cannot say what an agent may use", func() {
		f.host.Agents = &fakeRunner{states: map[string]fakeState{}}
		id := three()
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r1"})).To(HaveLen(3))
	})
	It("does not count an agent with no limit, or the limit of another add-on, as listing", func() {
		f.bindings["b-sms"] = NotifyBinding{ID: "b-sms", Owner: "ann", Kind: "sms", Name: "B", NotifyChat: "+1", Enabled: true, AgentID: "agNone"}
		id := three()
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r1"})).To(Equal([]string{"b-ann"}))
		Expect(send(id, map[string]any{"purpose": "questions", "resourceId": "r5"})).To(HaveLen(3), "r5 is listed only for another add-on")
	})
})

func mustJSON(m map[string]json.RawMessage) json.RawMessage {
	b, _ := json.Marshal(m)
	return b
}
