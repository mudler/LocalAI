package studio_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/pages"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("page_grant proposals", func() {
	ctx := context.Background()
	const author = `{"title":"Helper","grants":[{"kind":"model","id":"m1","mode":"author","limits":{"rate_per_minute":5,"daily_tokens":1000}},{"kind":"model","id":"m2"},{"kind":"agent","id":"gone","mode":"author"}]}`
	const content = `{"kind":"model","id":"m1","limits":{"rate_per_minute":4,"daily_tokens":900}}`
	var (
		r  *trigRig
		ag agents.Agent
	)
	BeforeEach(func() {
		r = changeShared(nil).rig(func(workspace.Actor, string) []studiotest.ToolStep { return nil }, studio.TriggerOptions{})
		var err error
		ag, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Maker", Model: "m", Builtins: []string{"pages.write"}})
		Expect(err).NotTo(HaveOccurred())
		write := func(rel, text string) {
			_, err := r.sh.files.WriteHome(ctx, alice, rel, text, "seed", 1<<20)
			Expect(err).NotTo(HaveOccurred())
		}
		write("pages/helper/index.html", "<h1>x</h1>")
		write("pages/helper/page.json", author)
	})
	propose := func(agent, target, scope, body string) (contract.ChangeProposal, error) {
		return r.svc.Changes().Propose(ctx, studio.ProposeInput{User: alice, Agent: agent, Kind: "page_grant", Scope: scope, Target: target, Content: body, Summary: "Let viewers use m1"})
	}
	published := func() []pages.PublishedView {
		st, err := r.svc.PageGrants().State(ctx, alice, "helper")
		Expect(err).NotTo(HaveOccurred())
		return st.Published
	}

	It("publishes only after the owner confirms, and one undo takes it back", func() {
		p, err := propose(ag.ID, "helper", "user", content)
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Target).To(Equal("pages/helper"))
		Expect(published()).To(BeEmpty(), "a proposal publishes nothing")
		_, err = r.svc.Changes().Confirm(ctx, alice, p.ID)
		Expect(err).NotTo(HaveOccurred())
		got := published()
		Expect(got).To(HaveLen(1))
		Expect(got[0].Limits).To(Equal(pages.GrantLimits{RatePerMinute: 4, DailyTokens: 900}))
		Expect(got[0].Stale).To(BeFalse())
		_, err = r.svc.Changes().Revert(ctx, alice, p.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(published()).To(BeEmpty())
	})

	It("takes the limits the page declares when it names none, and undo finds a renamed page by its node ID", func() {
		p, err := propose(ag.ID, "helper", "user", `{"kind":"model","id":"m1"}`)
		Expect(err).NotTo(HaveOccurred())
		_, err = r.svc.Changes().Confirm(ctx, alice, p.ID)
		Expect(err).NotTo(HaveOccurred())
		got := published()
		Expect(got).To(HaveLen(1))
		Expect(got[0].Limits).To(Equal(pages.GrantLimits{RatePerMinute: 5, DailyTokens: 1000}))
		moved, err := r.sh.files.MoveHome(ctx, alice, "pages/helper", "pages/helper-two")
		Expect(err).NotTo(HaveOccurred())
		Expect(moved).To(BeTrue())
		_, err = r.svc.Changes().Revert(ctx, alice, p.ID)
		Expect(err).NotTo(HaveOccurred())
		st, err := r.svc.PageGrants().State(ctx, alice, "helper-two")
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Published).To(BeEmpty(), "the grant of the renamed page is taken back")
	})

	It("is stale when the page changed after the proposal", func() {
		p, err := propose(ag.ID, "helper", "user", content)
		Expect(err).NotTo(HaveOccurred())
		_, err = r.sh.files.WriteHome(ctx, alice, "pages/helper/index.html", "<h1>changed</h1>", "edit", 1<<20)
		Expect(err).NotTo(HaveOccurred())
		_, err = r.svc.Changes().Confirm(ctx, alice, p.ID)
		Expect(err).To(MatchError(studio.ErrTargetChanged))
		Expect(published()).To(BeEmpty())
		got, err := r.svc.Changes().Get(ctx, alice, p.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Status).To(Equal(contract.ProposalStale))
	})

	It("is not confirmed by anyone else", func() {
		p, err := propose(ag.ID, "helper", "user", content)
		Expect(err).NotTo(HaveOccurred())
		_, err = r.svc.Changes().Confirm(ctx, "bob", p.ID)
		Expect(err).To(HaveOccurred())
		Expect(published()).To(BeEmpty())
	})

	DescribeTable("refuses a proposal that is not valid",
		func(target, scope, body string) {
			_, err := propose(ag.ID, target, scope, body)
			Expect(err).To(MatchError(studio.ErrBadChange))
			list, _ := r.svc.Changes().List(ctx, alice)
			Expect(list).To(BeEmpty())
		},
		Entry("a model the page declares for the viewer", "helper", "user", `{"kind":"model","id":"m2"}`),
		Entry("a model the page does not declare", "helper", "user", `{"kind":"model","id":"zz"}`),
		Entry("a page that does not exist", "nothing", "user", content),
		Entry("a bad page name", "Helper", "user", content),
		Entry("the agent scope", "helper", "agent", content),
		Entry("a chat", "helper", "user", `{"kind":"chat"}`),
		Entry("limits over the bound", "helper", "user", `{"kind":"model","id":"m1","limits":{"rate_per_minute":100000,"daily_tokens":1}}`),
		Entry("a field it does not know", "helper", "user", `{"kind":"model","id":"m1","mode":"viewer"}`),
		Entry("text that is not JSON", "helper", "user", `let them`),
		Entry("an agent that does not exist", "helper", "user", `{"kind":"agent","id":"gone"}`),
	)

	It("needs the grant to write pages", func() {
		weak, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Reader", Model: "m", Builtins: []string{"memory.write"}})
		Expect(err).NotTo(HaveOccurred())
		_, err = propose(weak.ID, "helper", "user", content)
		Expect(err).To(HaveOccurred())
		Expect(published()).To(BeEmpty())
	})

	It("is the owner's page: another account's page of the same name is not touched", func() {
		_, err := propose(ag.ID, "helper", "user", content)
		Expect(err).NotTo(HaveOccurred())
		st, err := r.svc.PageGrants().State(ctx, "bob", "helper")
		Expect(err).To(HaveOccurred(), "bob has no such page: %+v", st)
	})
})
