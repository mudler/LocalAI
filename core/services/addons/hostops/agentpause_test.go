// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("agent.run of a paused agent", func() {
	var (
		f  *delegatedFixture
		fr *fakeRunner
		id string
	)
	BeforeEach(func() {
		f = newDelegatedFixture()
		fr = &fakeRunner{states: map[string]fakeState{}}
		f.host.Agents = fr
		f.host.Addon = func(_ context.Context, addonID string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Notes", Roles: []string{"worker"}}, addonID == "notes", nil
		}
		f.host.RunLimits = func() (int, int) { return 1, 10 }
		id = f.delegate("ann", "notes", "", "")
		_, err := f.store.SetAgents(context.Background(), "ann", "notes",
			[]delegations.DelegatedAgent{{Agent: "ag1", Roles: []string{"worker"}}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
	})

	DescribeTable("answers the code agent_paused and counts nothing", func(args map[string]any) {
		args["delegation"], args["input"] = id, "x"
		fr.startErr = ErrAgentPaused
		// The add-on asks again and again, past the one start an hour.
		for _, op := range []string{"p1", "p2", "p3"} {
			code, out := f.call("notes", op, contract.AgentRunOp, args)
			refusedWith(code, out, http.StatusConflict, contract.HostAgentPaused)
		}
		fr.startErr = nil
		code, out := f.call("notes", "p4", contract.AgentRunOp, args)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
	},
		Entry("for an agent named by ID", map[string]any{"agentId": "ag1"}),
		Entry("for an agent named by role", map[string]any{"agentRole": "worker"}),
	)
})
