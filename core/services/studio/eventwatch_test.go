// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const feedType = "feed.item.received"

var feedDecl = contract.EventDeclaration{
	Type: feedType, Lifecycle: contract.EventOccurred, Label: contract.Localized{Text: "An item arrives"},
	FieldsVersion: 1, Detect: contract.DetectWatch,
	Fields: []contract.EventField{{Path: "item.title", Type: contract.FieldText, Label: contract.Localized{Text: "Title"}}},
	Setup:  []contract.EventSetup{{Name: "box", Type: contract.SetupText, Label: contract.Localized{Text: "Box"}}},
}

// feed is a made-up outside source with boxes of titles, served by the SDK
// watcher as an add-on serves it.
type feed struct {
	mu      sync.Mutex
	items   map[string][]string
	asked   []contract.EventsRequest
	fail    error
	lost    bool
	watcher *events.Watcher
}

func newFeed() *feed {
	f := &feed{items: map[string][]string{}, watcher: events.NewWatcher([]contract.EventDeclaration{feedDecl})}
	Expect(f.watcher.Handle(feedType, events.Source{
		Current: func(_ context.Context, req contract.EventsRequest) (string, error) {
			return strconv.Itoa(len(f.items[req.Setup["box"]])), nil
		},
		Poll: func(_ context.Context, req contract.EventsRequest, cursor string) (events.Batch, error) {
			list := f.items[req.Setup["box"]]
			if f.lost {
				f.lost = false
				return events.Batch{Cursor: strconv.Itoa(len(list)), Reset: true}, nil
			}
			seen, err := strconv.Atoi(cursor)
			if err != nil {
				return events.Batch{}, err
			}
			b := events.Batch{Cursor: strconv.Itoa(len(list))}
			for i := seen; i < len(list); i++ {
				b.Events = append(b.Events, events.Event{Payload: map[string]any{"item": map[string]any{"title": list[i]}},
					DedupeKey: strconv.Itoa(i), Cursor: strconv.Itoa(i + 1)})
			}
			return b, nil
		},
	})).To(Succeed())
	return f
}

func (f *feed) add(box string, titles ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[box] = append(f.items[box], titles...)
}

func (f *feed) poll(ctx context.Context, _ string, req contract.EventsRequest) (contract.EventsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, req)
	if f.fail != nil {
		return contract.EventsResponse{}, f.fail
	}
	return f.watcher.Events(ctx, req)
}

func (f *feed) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

func (f *feed) options() studio.TriggerOptions {
	return studio.TriggerOptions{
		Catalog: func(context.Context) ([]studio.CatalogSource, error) {
			return []studio.CatalogSource{{ID: "feed", Events: []contract.EventDeclaration{feedDecl}}}, nil
		},
		Poll: f.poll,
	}
}

var _ = Describe("the watcher loop of watched events", func() {
	ctx := context.Background()
	var (
		f *feed
		r *trigRig
	)
	start := func(box string, extra func(*studio.TriggerInput)) triggers.Trigger {
		in := studio.TriggerInput{Kind: triggers.KindEvent, Name: "Items of " + box, Source: "feed", EventType: feedType,
			Setup: map[string]string{"box": box}}
		if extra != nil {
			extra(&in)
		}
		return r.schedule(in)
	}
	poll := func() {
		Expect(r.host.PollEvents(ctx)).To(Succeed())
	}
	later := func() {
		r.sh.clock.Advance(2 * time.Minute)
		poll()
	}
	runs := func(t triggers.Trigger) []triggers.Run {
		out, err := r.sh.trg.ListRuns(ctx, t.ID, 0)
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	titled := func(part string) int {
		n := 0
		for _, note := range r.notes() {
			if strings.Contains(note.Title, part) {
				n++
			}
		}
		return n
	}
	BeforeEach(func() {
		f = newFeed()
		r = newShared().rig(saySummary, f.options())
	})

	It("polls nothing, quietly, on a frontend whose add-ons run elsewhere", func() {
		opts := f.options()
		var elsewhere atomic.Bool
		catalog := opts.Catalog
		opts.Catalog = func(ctx context.Context) ([]studio.CatalogSource, error) {
			if elsewhere.Load() {
				return nil, studio.ErrAddonsElsewhere
			}
			return catalog(ctx)
		}
		r = newShared().rig(saySummary, opts)
		start("a", nil)
		elsewhere.Store(true)
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		Expect(f.calls()).To(BeZero())
	})

	It("replays no backlog, then fires a run for a new item once", func() {
		f.add("a", "old")
		t := start("a", nil)
		poll()
		Expect(runs(t)).To(BeEmpty())
		f.add("a", "new")
		poll()
		Expect(f.calls()).To(Equal(1), "not before the interval")
		later()
		Expect(runs(t)).To(HaveLen(1))
		run := r.waitEnded(t.ID)
		Expect(run.Payload).To(ContainSubstring(`"new"`))
		Expect(run.Payload).NotTo(ContainSubstring(`"old"`))
		later()
		Expect(runs(t)).To(HaveLen(1))
	})

	It("gives an item only to the starts of its setup whose conditions hold", func() {
		a := start("a", nil)
		b := start("b", nil)
		picky := start("a", func(in *studio.TriggerInput) {
			in.Name = "Only invoices"
			in.Conditions = []fields.Condition{{Path: "item.title", Op: "contains", Value: "invoice"}}
		})
		poll()
		Expect(f.calls()).To(Equal(2), "one poll for each source, not for each start")
		f.add("a", "hello")
		later()
		Expect(runs(a)).To(HaveLen(1))
		Expect(runs(b)).To(BeEmpty())
		Expect(runs(picky)).To(BeEmpty())
	})

	It("replays nothing when a start is switched off and on again", func() {
		t := start("a", nil)
		poll()
		_, err := r.host.SetTriggerEnabled(ctx, alice, t.ID, false)
		Expect(err).NotTo(HaveOccurred())
		poll()
		Expect(r.sh.trg.EventCursors(ctx)).To(BeEmpty())
		f.add("a", "while off")
		r.sh.clock.Advance(time.Minute)
		_, err = r.host.SetTriggerEnabled(ctx, alice, t.ID, true)
		Expect(err).NotTo(HaveOccurred())
		later()
		later()
		Expect(runs(t)).To(BeEmpty())
	})

	It("keeps its cursor for the next leader", func() {
		t := start("a", nil)
		poll()
		f.add("a", "one")
		r.sh.clock.Advance(2 * time.Minute)
		other := r.sh.rig(saySummary, f.options())
		Expect(other.host.PollEvents(ctx)).To(Succeed())
		Expect(runs(t)).To(HaveLen(1))
	})

	It("polls from the loop only while it leads", func() {
		o := f.options()
		var lead sync.Mutex
		leads := false
		o.Lead = func(context.Context) bool { lead.Lock(); defer lead.Unlock(); return leads }
		o.Tick = 10 * time.Millisecond
		r = newShared().rig(saySummary, o)
		start("a", nil)
		run, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		go r.host.Run(run)
		Consistently(f.calls, 100*time.Millisecond).Should(BeZero())
		lead.Lock()
		leads = true
		lead.Unlock()
		Eventually(f.calls).Should(Equal(1))
	})

	It("waits as long as the add-on or the service asks", func() {
		start("a", nil)
		poll()
		f.fail = contract.RateLimitedAfter(600)
		later()
		f.fail = nil
		later()
		Expect(f.calls()).To(Equal(2))
		r.sh.clock.Advance(10 * time.Minute)
		poll()
		Expect(f.calls()).To(Equal(3))
	})

	It("tells the owner once when polls keep failing, and again after a recovery", func() {
		start("a", nil)
		f.fail = errors.New("secret detail of the service")
		for range 5 {
			r.sh.clock.Advance(2 * time.Hour)
			poll()
		}
		Expect(titled("cannot check")).To(Equal(1))
		for _, n := range r.notes() {
			Expect(n.Body).NotTo(ContainSubstring("secret detail"))
		}
	})

	It("says that events may be missing after the source lost its place", func() {
		start("a", nil)
		poll()
		f.lost = true
		later()
		Expect(titled("may have been missed")).To(Equal(1))
	})

	It("takes at most its hourly cap and moves on, with one notice", func() {
		t := start("a", func(in *studio.TriggerInput) {
			in.Conditions = []fields.Condition{{Path: "item.title", Op: "contains", Value: "never"}}
		})
		poll()
		for i := range studio.MaxPolledPerHour + 70 {
			f.add("a", fmt.Sprintf("item %d", i))
		}
		for range 8 {
			later()
		}
		Expect(titled("were skipped")).To(Equal(1))
		cs, err := r.sh.trg.EventCursors(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(cs).To(HaveLen(1))
		Expect(cs[0].Cursor).To(Equal(strconv.Itoa(studio.MaxPolledPerHour + 70)))
		Expect(runs(t)).To(BeEmpty())
	})

	It("does not poll for an owner who may not use the add-on, and lists it to others only", func() {
		o := f.options()
		o.AddonAccess = func(_ context.Context, user string) (map[string]bool, error) {
			return map[string]bool{"feed": user == bob}, nil
		}
		r = newShared().rig(saySummary, o)
		cat, err := r.host.AutomationCatalog(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(cat.Sources).To(BeEmpty())
		cat, err = r.host.AutomationCatalog(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(cat.Sources).To(HaveLen(1))
		Expect(r.sh.trg.PutTrigger(ctx, triggers.Trigger{ID: "x", Owner: alice, Name: "x", Enabled: true, Kind: triggers.KindEvent,
			Source: "feed", EventType: feedType, Setup: map[string]string{"box": "a"}})).To(Succeed())
		poll()
		Expect(f.calls()).To(BeZero())
	})

	It("stops polling a resource that is no longer the owner's", func() {
		decl := feedDecl
		decl.Setup = []contract.EventSetup{{Name: "box", Type: contract.SetupResource, Label: contract.Localized{Text: "Box"}}}
		o := f.options()
		o.Catalog = func(context.Context) ([]studio.CatalogSource, error) {
			return []studio.CatalogSource{{ID: "feed", Events: []contract.EventDeclaration{decl}}}, nil
		}
		shared := &sharedBoxes{boxes: map[string][]string{alice: {"a"}}}
		sh := newShared()
		sh.deps = func(d *studio.Deps) { d.AddonTools = boxAddons{fakeAddons: sh.addons, boxes: shared} }
		r = sh.rig(saySummary, o)

		_, err := r.host.CreateTrigger(ctx, alice, studio.TriggerInput{Kind: triggers.KindEvent, Name: "Items of b", Prompt: "p", Model: "m",
			Source: "feed", EventType: feedType, Setup: map[string]string{"box": "b"}})
		Expect(err).To(MatchError(studio.ErrBadTrigger), "a box that is not alice's")

		t := start("a", nil)
		poll()
		f.add("a", "first")
		later()
		Expect(runs(t)).To(HaveLen(1))
		r.waitEnded(t.ID)

		shared.revoke(alice, "a")
		asked := f.calls()
		f.add("a", "after the share ended")
		later()
		later()
		Expect(f.calls()).To(Equal(asked), "the add-on is not asked for a box the owner lost")
		Expect(runs(t)).To(HaveLen(1))
	})

	It("requires the setup of a watched event and refuses an unknown one", func() {
		for _, setup := range []map[string]string{nil, {"box": "a", "other": "x"}} {
			_, err := r.host.CreateTrigger(ctx, alice, studio.TriggerInput{Kind: triggers.KindEvent, Name: "n", Prompt: "p", Model: "m",
				Source: "feed", EventType: feedType, Setup: setup})
			Expect(err).To(MatchError(studio.ErrBadTrigger))
		}
	})

	It("starts a workflow from a poll", func() {
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(w.Close)
		t := start("a", nil)
		cfg := json.RawMessage(`{}`)
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "On item", KeepDetails: 24 * time.Hour,
			Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: json.RawMessage(`{"title":"Got one"}`)}},
			Links: []workflows.Link{{From: "start", To: "n"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())
		poll()
		f.add("a", "go")
		later()
		var run triggers.Run
		until("the trigger run to start the workflow", func() bool {
			r.pass()
			run = r.lastRun(t.ID)
			return strings.HasPrefix(run.ChatID, studio.WorkflowRunPrefix)
		})
		until("the workflow to end", func() bool {
			Expect(w.Engine().Pass(ctx)).To(Succeed())
			w.Engine().Drain()
			got, _, err := w.WorkflowRun(ctx, alice, run.ChatID)
			Expect(err).NotTo(HaveOccurred())
			return got.Status == workflows.StatusDone
		})
		Expect(titled("Got one")).To(Equal(1))
	})
})

var _ = Describe("watched events that need a connection", func() {
	ctx := context.Background()
	decl := contract.EventDeclaration{
		Type: "telegram.item.received", Lifecycle: contract.EventOccurred, Label: contract.Localized{Text: "An item arrives"},
		Detect: contract.DetectWatch,
		Setup: []contract.EventSetup{
			{Name: "account", Type: contract.SetupConnection, Label: contract.Localized{Text: "Account"}},
			{Name: "box", Type: contract.SetupChoice, From: contract.SetupFromDescribe, Label: contract.Localized{Text: "Box"}},
		},
	}
	var (
		mu        sync.Mutex
		asked     []contract.EventsRequest
		r         *connRig
		binding   string
		revoked   atomic.Bool
		described func(user, lang string, setup map[string]string) (contract.EventsResponse, error)
	)
	requests := func() []contract.EventsRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]contract.EventsRequest(nil), asked...)
	}
	answer := func(_ context.Context, _ string, req contract.EventsRequest) (contract.EventsResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req)
		if req.Op == contract.EventsPollOp {
			return contract.EventsResponse{Cursor: "1"}, nil
		}
		return contract.EventsResponse{Choices: map[string][]contract.EventChoice{"box": {{ID: "in", Label: contract.Localized{Text: "In"}}}}}, nil
	}
	BeforeEach(func() {
		asked = nil
		revoked.Store(false)
		bot := newScriptedBot()
		addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		addon.Kind.AgentOptional = true
		sh := newShared()
		r = newConnRigWith(sh, connStore(), studiobot.NewTransport(addon), connSay("never"), nil)
		got, err := r.conns.CreateConnector(ctx, alice, studio.ConnectorInput{Kind: "telegram", Name: "Mine", Token: botToken, Resources: []string{"acme/box"}})
		Expect(err).NotTo(HaveOccurred())
		binding = got.ID
		// A second trigger host over the same service, with the events of the add-on.
		host, err := studio.NewTriggers(r.svc, studio.TriggerOptions{Store: sh.trg, Clock: sh.clock.Now, Tick: time.Hour, Poll: answer, Describe: answer,
			AddonAccess: func(context.Context, string) (map[string]bool, error) {
				return map[string]bool{"telegram": !revoked.Load()}, nil
			},
			Catalog: func(context.Context) ([]studio.CatalogSource, error) {
				return []studio.CatalogSource{{ID: "telegram", Events: []contract.EventDeclaration{decl}}}, nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(host.Close)
		described = func(user, lang string, setup map[string]string) (contract.EventsResponse, error) {
			return host.DescribeEvent(ctx, user, "telegram", decl.Type, setup, lang)
		}
		r.host = host
	})

	It("describes with the credential of the chosen connection, and keeps the answer a short time", func() {
		_, err := described(alice, "en", nil)
		Expect(err).To(MatchError(studio.ErrDescribeUnavailable))
		_, err = described(bob, "en", map[string]string{"account": binding})
		Expect(err).To(MatchError(studio.ErrDescribeUnavailable), "another person's connection")
		Expect(requests()).To(BeEmpty())
		for range 2 {
			out, err := described(alice, "en", map[string]string{"account": binding})
			Expect(err).NotTo(HaveOccurred())
			Expect(out.Choices["box"]).To(HaveLen(1))
		}
		Expect(requests()).To(HaveLen(1))
		req := requests()[0]
		Expect(req.Binding).To(Equal(binding))
		Expect(req.Credential).To(Equal(botToken))
		Expect(req.Resources).To(Equal([]string{"acme/box"}))
		Expect(req.Setup).To(BeEmpty())
		revoked.Store(true)
		_, err = described(alice, "en", map[string]string{"account": binding})
		Expect(err).To(MatchError(studio.ErrBadTrigger), "a previous describe must not grant access to its cached answer")
		Expect(requests()).To(HaveLen(1))
		revoked.Store(false)
		r.sh.clock.Advance(2 * time.Minute)
		_, err = described(alice, "en", map[string]string{"account": binding})
		Expect(err).NotTo(HaveOccurred())
		Expect(requests()).To(HaveLen(2))
	})

	It("offers the person's connections in the catalog and polls with the credential", func() {
		cat, err := r.host.AutomationCatalog(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(cat.Sources[0].Events[0].Setup[0].Choices).To(ConsistOf(contract.EventChoice{ID: binding, Label: contract.Localized{Text: "Mine"}}))
		cat, err = r.host.AutomationCatalog(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(cat.Sources[0].Events[0].Setup[0].Choices).To(BeEmpty())
		_, err = r.host.CreateTrigger(ctx, alice, studio.TriggerInput{Kind: triggers.KindEvent, Name: "Box", Prompt: "p", Model: "m", Enabled: true,
			Source: "telegram", EventType: decl.Type, Setup: map[string]string{"account": binding, "box": "in"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		Expect(requests()).To(HaveLen(1))
		Expect(requests()[0].Credential).To(Equal(botToken))
		Expect(requests()[0].Setup).To(Equal(map[string]string{"box": "in"}))
		cs, err := r.sh.trg.EventCursors(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(fmt.Sprintf("%+v", cs)).NotTo(ContainSubstring(botToken))
	})
})

// sharedBoxes are the boxes each person may use; a share can end.
type sharedBoxes struct {
	mu    sync.Mutex
	boxes map[string][]string
}

func (b *sharedBoxes) revoke(user, box string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.boxes[user] = slices.DeleteFunc(b.boxes[user], func(x string) bool { return x == box })
}

// boxAddons lists the boxes of a person as the resources of the feed add-on.
type boxAddons struct {
	*fakeAddons
	boxes *sharedBoxes
}

func (a boxAddons) ResourceChoices(_ context.Context, user, addon string) ([]studio.ResourceChoice, bool, error) {
	if addon != "feed" {
		return nil, false, studio.ErrNotScoped
	}
	a.boxes.mu.Lock()
	defer a.boxes.mu.Unlock()
	var out []studio.ResourceChoice
	for _, id := range a.boxes.boxes[user] {
		out = append(out, studio.ResourceChoice{ID: id, Name: id})
	}
	return out, false, nil
}
