package studio_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/functions"
)

// slowAddons is the add-on broker with a delay and a count on the listing of
// tools, the part of a build that reaches the add-ons.
type slowAddons struct {
	*fakeAddons
	delay time.Duration
	lists atomic.Int64
}

func (s *slowAddons) Tools(ctx context.Context, user string) ([]studio.AddonTool, error) {
	s.lists.Add(1)
	time.Sleep(s.delay)
	return s.fakeAddons.Tools(ctx, user)
}

func median(n int, f func()) time.Duration {
	ds := make([]time.Duration, 0, n)
	for range n {
		t := time.Now()
		f()
		ds = append(ds, time.Since(t))
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[n/2]
}

// The reads of a delegation keep the list of an agent's tools for a short time.
var _ = Describe("the kept list of the tools of a delegated agent", func() {
	ctx := context.Background()
	const dlg = "dlg_aaaaaaaaaaaaaaaaaaaa"
	const find = "addon__crm__op1"

	var (
		fa  *slowAddons
		x   *mcpConnRig
		ag  agents.Agent
		mu  sync.Mutex
		pol studio.AddonRunPolicy
	)
	setPolicy := func(p studio.AddonRunPolicy) {
		mu.Lock()
		defer mu.Unlock()
		pol = p
	}
	names := func(c studio.AddonRunChoices) []string {
		var out []string
		for _, t := range c.Tools {
			out = append(out, t.Name)
		}
		return out
	}
	setTools := func(user string, tools ...studio.AddonTool) {
		fa.mu.Lock()
		defer fa.mu.Unlock()
		fa.tools[user] = tools
	}
	many := func(desc string) []studio.AddonTool {
		var out []studio.AddonTool
		for i := range 30 {
			t := addonTool("crm", fmt.Sprintf("op%d", i))
			t.Description = desc
			out = append(out, t)
		}
		return out
	}
	// choose ticks one tool as the person does: from a fresh list.
	choose := func(name string) {
		GinkgoHelper()
		c, err := x.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		p := studio.AddonRunPolicy{AddonID: "notes", AgentID: ag.ID, Acts: c.Acts}
		for _, t := range c.Tools {
			if t.Name == name {
				p.Tools = append(p.Tools, t)
			}
		}
		Expect(p.Tools).To(HaveLen(1))
		setPolicy(p)
	}

	BeforeEach(func() {
		fa = &slowAddons{fakeAddons: &fakeAddons{tools: map[string][]studio.AddonTool{alice: many("v1"), "bob": many("bobs")}}}
		var fns []functions.Function
		for i := range 20 {
			f := lookupFn()
			f.Name = fmt.Sprintf("crm_lookup%d", i)
			fns = append(fns, f)
		}
		x = newMCPConnRigWith(func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} },
			newFakeMCPConnectors(), func(d *studio.Deps) {
				d.AddonTools = fa
				d.AddonRunPolicy = func(_ context.Context, owner, id, _ string) (studio.AddonRunPolicy, bool, error) {
					mu.Lock()
					defer mu.Unlock()
					return pol, owner == alice && id == dlg, nil
				}
			}, fns...)
		var err error
		ag, err = x.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Reader", Model: "m", MCPServers: []string{"crm", "connector:c1", "connector:c2"},
			Addons: []string{"crm"}, Builtins: []string{"act.spend"}})
		Expect(err).NotTo(HaveOccurred())
		setPolicy(studio.AddonRunPolicy{})
	})

	It("answers a repeated read from the kept list, and the answer is the one a fresh build gives", func() {
		first, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		builds := fa.lists.Load()
		Expect(builds).To(BeNumerically(">", 0))
		second, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(fa.lists.Load()).To(Equal(builds), "a hit does not build")
		fresh, err := x.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(fa.lists.Load()).To(BeNumerically(">", builds), "a read that stores a choice builds")
		Expect(second).To(Equal(first))
		Expect(second).To(Equal(fresh))
		Expect(names(second)).To(ContainElement(find))

		// The caller owns what it got: changing it does not change the next read.
		second.Tools[0].Name, second.Acts = "mutated", append(second.Acts, "x")
		third, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(third).To(Equal(fresh))
	})

	It("builds once for readers who ask together", func() {
		fa.delay = 50 * time.Millisecond
		_, err := x.svc.AddonRunTools(ctx, alice, ag.ID) // how many listings one build makes
		Expect(err).NotTo(HaveOccurred())
		perBuild := fa.lists.Load()
		x.svc.InvalidateAddonRunTools()
		fa.lists.Store(0)
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				defer GinkgoRecover()
				got, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
				Expect(err).NotTo(HaveOccurred())
				Expect(names(got)).To(ContainElement(find))
			})
		}
		wg.Wait()
		Expect(fa.lists.Load()).To(Equal(perBuild), "twenty readers, one build")
	})

	It("shows a changed tool after the agent is saved again", func() {
		before, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		time.Sleep(2 * time.Millisecond) // the revision is a time
		ag.Addons = nil
		_, err = x.svc.SaveAgent(ctx, alice, ag)
		Expect(err).NotTo(HaveOccurred())
		after, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(names(before)).To(ContainElement(find))
		Expect(names(after)).NotTo(ContainElement(find), "the save is seen by the next read, with no wait")
	})

	It("shows a changed tool after an explicit invalidation", func() {
		before, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		setTools(alice, many("v2")...)
		x.svc.InvalidateAddonRunTools()
		after, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Tools).NotTo(Equal(before.Tools), "the definition changed, so the hash did")
	})

	It("shows a changed tool at once after a read that stores a choice", func() {
		before, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		setTools(alice, many("v3")...)
		_, err = x.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		after, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(after.Tools).NotTo(Equal(before.Tools))
	})

	It("never answers one person with the list of another", func() {
		_, err := x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		_, err = x.svc.AddonRunToolsRead(ctx, "bob", ag.ID)
		Expect(err).To(HaveOccurred(), "bob has no such agent, however warm alice's list is")
		bobs, err := x.svc.SaveAgent(ctx, "bob", agents.Agent{Name: "Mine", Model: "m", Addons: []string{"crm"}})
		Expect(err).NotTo(HaveOccurred())
		got, err := x.svc.AddonRunToolsRead(ctx, "bob", bobs.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Tools).NotTo(BeEmpty())
		_, err = x.svc.AddonRunToolsRead(ctx, alice, bobs.ID)
		Expect(err).To(HaveOccurred(), "alice cannot read the list of bob's agent")
	})

	It("does not keep a read that failed", func() {
		_, err := x.svc.AddonRunToolsRead(ctx, alice, "missing")
		Expect(err).To(HaveOccurred())
		_, err = x.svc.AddonRunToolsRead(ctx, alice, "missing")
		Expect(err).To(HaveOccurred())
	})

	It("applies a policy that changed to the next call of a tool and the next list of effective tools", func() {
		choose(find)
		Expect(func() ([]studio.AddonRunEffectiveTool, error) {
			return x.svc.AddonRunEffectiveTools(ctx, alice, dlg, ag.ID)
		}()).To(HaveLen(1))
		_, _, err := x.svc.CallAddonTool(ctx, alice, dlg, ag.ID, find, json.RawMessage(`{}`))
		Expect(err).NotTo(HaveOccurred())
		builds := fa.lists.Load()
		again, err := x.svc.AddonRunEffectiveTools(ctx, alice, dlg, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(again).To(HaveLen(1))
		_ = builds

		// The person takes the tool away: the kept list holds it, the policy does not.
		p := pol
		p.Tools = nil
		setPolicy(p)
		none, err := x.svc.AddonRunEffectiveTools(ctx, alice, dlg, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(none).To(BeEmpty())
		_, _, err = x.svc.CallAddonTool(ctx, alice, dlg, ag.ID, find, json.RawMessage(`{}`))
		Expect(err).To(MatchError(studio.ErrAddonToolNotAllowed))

		// And a tool whose definition changed after the person ticked it is off,
		// although the kept list still has the old one.
		choose(find)
		_, err = x.svc.AddonRunEffectiveTools(ctx, alice, dlg, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		setTools(alice, many("v4")...)
		x.svc.InvalidateAddonRunTools()
		changed, err := x.svc.AddonRunEffectiveTools(ctx, alice, dlg, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(changed).To(BeEmpty())
		_, _, err = x.svc.CallAddonTool(ctx, alice, dlg, ag.ID, find, json.RawMessage(`{}`))
		Expect(err).To(MatchError(studio.ErrAddonToolNotAllowed))
	})

	It("is much cheaper than a build when the broker is slow", Label("timing"), func() {
		fa.delay = 20 * time.Millisecond // stands in for a broker that is busy
		fresh := median(20, func() { _, _ = x.svc.AddonRunTools(ctx, alice, ag.ID) })
		_, _ = x.svc.AddonRunToolsRead(ctx, alice, ag.ID)
		hit := median(200, func() { _, _ = x.svc.AddonRunToolsRead(ctx, alice, ag.ID) })
		fmt.Fprintf(GinkgoWriter, "TIMING simulated 20ms broker: build median=%v, kept read median=%v\n", fresh, hit)
		AddReportEntry("timing", fmt.Sprintf("build %v, kept read %v", fresh, hit))
		Expect(hit * 10).To(BeNumerically("<", fresh))
	})
})
