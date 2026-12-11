// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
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
	BeforeEach(func() {
		f = newDelegatedFixture()
		fr = &fakeRunner{states: map[string]fakeState{}}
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

	It("leaves the limit out when the runner cannot say it", func() {
		f.host.Agents = fr
		delegateTwoAgents()
		for _, a := range view("g3") {
			Expect(string(a)).NotTo(ContainSubstring("limit"))
		}
	})
})

func mustJSON(m map[string]json.RawMessage) json.RawMessage {
	b, _ := json.Marshal(m)
	return b
}
