// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// accessSwitch is a per-user add-on access check (TriggerOptions.Access) that
// a spec turns: allowed, refused, or a store that cannot answer.
type accessSwitch struct {
	state atomic.Int32 // 0 allowed, 1 refused, 2 unavailable
	asked atomic.Int32
}

var errAccessStore = errors.New("the permissions store is down")

func (a *accessSwitch) check(_ context.Context, user, _ string) error {
	a.asked.Add(1)
	if user != alice {
		return nil
	}
	switch a.state.Load() {
	case 1:
		return connectors.ErrForbidden
	case 2:
		return errAccessStore
	}
	return nil
}

func (a *accessSwitch) refuse()      { a.state.Store(1) }
func (a *accessSwitch) unavailable() { a.state.Store(2) }

var _ = Describe("automations and the per-user add-on access", func() {
	ctx := context.Background()
	var (
		f      *feed
		access *accessSwitch
		r      *trigRig
	)
	describedDecl := feedDecl
	describedDecl.Type = "feed.item.described"
	describedDecl.DynamicFields = true
	BeforeEach(func() {
		f, access = newFeed(), &accessSwitch{}
		o := f.options()
		o.Catalog = func(context.Context) ([]studio.CatalogSource, error) {
			return []studio.CatalogSource{{ID: "feed", Events: []contract.EventDeclaration{feedDecl, describedDecl},
				Tools: []contract.ToolDefinition{{Name: "search", Kind: contract.ToolKindRead}}}}, nil
		}
		o.Describe = func(context.Context, string, contract.EventsRequest) (contract.EventsResponse, error) {
			return contract.EventsResponse{}, nil
		}
		o.Access = access.check
		r = newShared().rig(saySummary, o)
	})

	It("leaves a refused add-on out of the catalog, and fails the catalog when the check cannot answer", func() {
		cat, err := r.host.AutomationCatalog(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(cat.Sources).To(HaveLen(1))
		access.refuse()
		cat, err = r.host.AutomationCatalog(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(cat.Sources).To(BeEmpty())
		cat, err = r.host.AutomationCatalog(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(cat.Sources).To(HaveLen(1), "another user keeps the add-on")
		access.unavailable()
		_, err = r.host.AutomationCatalog(ctx, alice)
		Expect(err).To(MatchError(errAccessStore))
	})

	It("answers a describe of a refused add-on as one of an add-on that is not installed", func() {
		_, unknown := r.host.DescribeEvent(ctx, alice, "nope", describedDecl.Type, nil, "en")
		Expect(unknown).To(MatchError(studio.ErrBadTrigger))
		access.refuse()
		_, refused := r.host.DescribeEvent(ctx, alice, "feed", describedDecl.Type, nil, "en")
		Expect(refused).To(MatchError(studio.ErrBadTrigger))
		Expect(strings.ReplaceAll(refused.Error(), `"feed"`, `"nope"`)).To(Equal(unknown.Error()))
		access.unavailable()
		_, err := r.host.DescribeEvent(ctx, alice, "feed", describedDecl.Type, nil, "en")
		Expect(err).To(MatchError(errAccessStore))
		Expect(err).NotTo(MatchError(studio.ErrBadTrigger))
	})

	It("does not poll the add-on for an owner it refuses or cannot check, and asks at every poll", func() {
		r.schedule(studio.TriggerInput{Kind: triggers.KindEvent, Name: "Items", Source: "feed", EventType: feedType,
			Setup: map[string]string{"box": "a"}})
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		Expect(f.calls()).To(Equal(1))
		access.refuse()
		r.sh.clock.Advance(2 * time.Minute)
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		Expect(f.calls()).To(Equal(1), "the add-on is not asked for a refused owner")
		access.unavailable()
		r.sh.clock.Advance(2 * time.Minute)
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		Expect(f.calls()).To(Equal(1), "the add-on is not asked while the check cannot answer")
		access.state.Store(0)
		r.sh.clock.Advance(time.Hour)
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		Expect(f.calls()).To(Equal(2), "access is asked again, not remembered")
	})

	Context("a workflow", func() {
		var w *studio.Workflows
		BeforeEach(func() {
			st, err := wfstore.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			w, err = studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			r.svc.SetWorkflows(w)
			DeferCleanup(w.Close)
		})

		It("has no tool of a refused add-on, nor while the check cannot answer", func() {
			wf := workflows.Workflow{Name: "Search", Steps: oneStep("addon", map[string]any{"addon": "feed", "tool": "search"})}
			_, ps, err := w.CheckWorkflow(ctx, alice, wf)
			Expect(err).NotTo(HaveOccurred())
			Expect(ps).To(BeEmpty())
			for _, turn := range []func(){access.refuse, access.unavailable} {
				turn()
				_, ps, err = w.CheckWorkflow(ctx, alice, wf)
				Expect(err).NotTo(HaveOccurred())
				Expect(ps).To(ContainElement(HaveField("Code", "addon.unknown_tool")))
			}
		})

		It("gets no declared field from the event of a refused add-on", func() {
			t, err := r.host.CreateTrigger(ctx, alice, studio.TriggerInput{Kind: triggers.KindEvent, Name: "Items", Prompt: "p", Model: "m",
				Source: "feed", EventType: feedType, Setup: map[string]string{"box": "a"}})
			Expect(err).NotTo(HaveOccurred())
			wf := workflows.Workflow{Name: "On item", Start: workflows.Start{TriggerID: t.ID},
				Steps: []workflows.Step{{ID: "start", Kind: "start", ConfigVersion: 1, Config: json.RawMessage(`{}`)},
					{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: json.RawMessage(`{"title":"Got one"}`)}},
				Links: []workflows.Link{{From: "start", Field: "item.title", To: "n", Input: "body"}},
			}
			codes := func() []string {
				_, ps, err := w.CheckWorkflow(ctx, alice, wf)
				Expect(err).NotTo(HaveOccurred())
				var out []string
				for _, p := range ps {
					out = append(out, p.Code)
				}
				return out
			}
			Expect(codes()).NotTo(ContainElement("link.unknown_field"))
			access.refuse()
			Expect(codes()).To(ContainElement("link.unknown_field"), "the start gives only the fields the owner set")
			access.unavailable()
			Expect(codes()).To(ContainElement("start.unavailable"))
		})
	})
})
