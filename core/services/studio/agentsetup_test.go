// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
)

var _ = Describe("the setup of an add-on with a saved agent", func() {
	ctx := context.Background()
	var r *agentRig
	want := studio.AgentSetupWant{AddonID: "office", Skills: []string{"review"}, Instructions: "Hand long tasks to the office add-on."}
	BeforeEach(func() {
		r = newAgentRig(sayOK)
	})
	save := func(a agents.Agent) agents.Agent {
		got, err := r.svc.SaveAgent(ctx, alice, a)
		Expect(err).NotTo(HaveOccurred())
		return got
	}

	It("lists the person's own agents with what each has and where it is used", func() {
		ag := save(agents.Agent{Name: "Helper", Model: "m", Instructions: "Be brief.", Addons: []string{"office"}, Builtins: []string{"act.spend", "memory.write"}})
		save(agents.Agent{Name: "Other", Model: "m"})
		r.chatWith(ag.ID)
		r.chatWith(ag.ID)
		list, err := r.svc.AgentSetupStates(ctx, alice, want)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(2))
		Expect(list[0].Name).To(Equal("Helper"))
		Expect(list[0].Revision).To(Equal(studio.AgentRevision(ag)))
		Expect(list[0].Has).To(Equal(studio.AgentSetupHas{Addon: true, Skills: []string{}, Acts: []string{"act.spend"}}))
		Expect(list[0].Uses.Chats).To(Equal(2))
		Expect(list[1].Has.Addon).To(BeFalse())
		Expect(list[1].Uses.Chats).To(BeZero())

		other, err := r.svc.AgentSetupStates(ctx, "bob", want)
		Expect(err).NotTo(HaveOccurred())
		Expect(other).To(BeEmpty(), "another person's agents are not listed")
	})

	It("applies every change in one save, says what took effect, and undoes it", func() {
		ag := save(agents.Agent{Name: "Helper", Model: "m", Instructions: "Be brief.", Skills: []string{"house-style"}})
		res, err := r.svc.ApplyAgentSetup(ctx, alice, ag.ID, studio.AgentRevision(ag), []studio.AgentSetupChange{
			{Op: studio.SetupAddAddon, Value: "office"}, {Op: studio.SetupAddSkill, Value: "review"},
			{Op: studio.SetupAppendInstructions, Value: want.Instructions}, {Op: studio.SetupGrant, Value: "act.addons"},
			{Op: studio.SetupAddSkill, Value: "house-style"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Agent.Addons).To(Equal([]string{"office"}))
		Expect(res.Agent.Skills).To(ConsistOf("house-style", "review"))
		Expect(res.Agent.Instructions).To(Equal("Be brief.\n\n" + want.Instructions))
		Expect(res.Agent.Builtins).To(ContainElement("act.addons"))
		Expect(res.Applied).To(HaveLen(4), "a skill it had already is not a change")
		Expect(res.Undo).To(Equal([]studio.AgentSetupChange{
			{Op: studio.SetupRevoke, Value: "act.addons"}, {Op: studio.SetupRemoveInstructions, Value: want.Instructions},
			{Op: studio.SetupRemoveSkill, Value: "review"}, {Op: studio.SetupRemoveAddon, Value: "office"},
		}))

		// The revision read before is stale now.
		_, err = r.svc.ApplyAgentSetup(ctx, alice, ag.ID, studio.AgentRevision(ag), res.Undo)
		Expect(err).To(MatchError(studio.ErrAgentChanged))

		back, err := r.svc.ApplyAgentSetup(ctx, alice, ag.ID, res.Revision, res.Undo)
		Expect(err).NotTo(HaveOccurred())
		Expect(back.Agent.Addons).To(BeEmpty())
		Expect(back.Agent.Skills).To(Equal([]string{"house-style"}))
		Expect(back.Agent.Instructions).To(Equal("Be brief."))
		Expect(back.Agent.Builtins).NotTo(ContainElement("act.addons"))
	})

	It("removes text that stands on lines of its own, never a part of the person's sentence", func() {
		ag := save(agents.Agent{Name: "Helper", Model: "m", Instructions: "Never send without asking me.\n\nSend the report."})
		res, err := r.svc.ApplyAgentSetup(ctx, alice, ag.ID, studio.AgentRevision(ag), []studio.AgentSetupChange{{Op: studio.SetupRemoveInstructions, Value: "send"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied).To(BeEmpty())
		Expect(res.Agent.Instructions).To(Equal(ag.Instructions))
		res, err = r.svc.ApplyAgentSetup(ctx, alice, ag.ID, res.Revision, []studio.AgentSetupChange{{Op: studio.SetupRemoveInstructions, Value: "Send the report."}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Agent.Instructions).To(Equal("Never send without asking me."))
	})

	It("changes nothing when one change is invalid, and never another person's agent", func() {
		ag := save(agents.Agent{Name: "Helper", Model: "m", Instructions: "Be brief."})
		for _, bad := range [][]studio.AgentSetupChange{
			{{Op: studio.SetupAddAddon, Value: "office"}, {Op: studio.SetupGrant, Value: "memory.write"}},
			{{Op: studio.SetupAddAddon, Value: "office"}, {Op: studio.SetupAppendInstructions, Value: "Hidden​text"}},
			{{Op: studio.SetupAddAddon, Value: "office"}, {Op: "rename", Value: "x"}},
			{{Op: studio.SetupAddAddon, Value: ""}},
			{},
		} {
			_, err := r.svc.ApplyAgentSetup(ctx, alice, ag.ID, studio.AgentRevision(ag), bad)
			Expect(err).To(HaveOccurred())
		}
		got, err := r.svc.Agent(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Addons).To(BeEmpty())
		Expect(studio.AgentRevision(got)).To(Equal(studio.AgentRevision(ag)))

		_, err = r.svc.ApplyAgentSetup(ctx, "bob", ag.ID, studio.AgentRevision(ag), []studio.AgentSetupChange{{Op: studio.SetupAddAddon, Value: "office"}})
		Expect(err).To(MatchError(agents.ErrNotFound))
	})
})
