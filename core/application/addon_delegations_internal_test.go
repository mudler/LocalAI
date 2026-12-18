// SPDX-License-Identifier: MIT
package application

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the delegated host operations of the application", func() {
	build := func(dedicated bool) (*Application, *hostops.Broker) {
		b := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
		a := &Application{
			applicationConfig: &config.ApplicationConfig{DataPath: GinkgoT().TempDir(), Addons: config.AddonConfig{DedicatedOwner: dedicated}},
			addonHostOps:      &addonruntime.HostOps{Broker: b},
		}
		Expect(a.RegisterAddonDelegated()).To(Succeed())
		Expect(b.Ops()).To(ContainElements(contract.DelegatedOps))
		return a, b
	}
	call := func(b *hostops.Broker, op string, args any) (int, contract.HostResponse) {
		h := b.Handler("notes", "s", []string{"model.", "connector.", "delegation.", "agent.", "inbox."})
		raw, _ := json.Marshal(args)
		body, _ := json.Marshal(contract.HostRequest{OperationID: "bg", Op: op, Arguments: raw})
		req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(body))
		req.Header.Set(contract.HostCredentialHeader, "s")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out contract.HostResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	It("keeps a delegation of the one local owner under the owner name of the chats", func() {
		a, _ := build(false)
		Expect(a.AddonDelegationOwner("")).To(Equal(studio.AnonymousPrincipal))
		Expect(a.AddonDelegationOwner("u1")).To(Equal(studio.AnonymousPrincipal), "without accounts there is one owner")
	})

	It("writes inbox.post to the notification center of the one local owner, also on a dedicated owner", func() {
		ctx := context.Background()
		b := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
		a := &Application{
			applicationConfig: &config.ApplicationConfig{DataPath: GinkgoT().TempDir(), Addons: config.AddonConfig{DedicatedOwner: true}},
			addonHostOps:      &addonruntime.HostOps{Broker: b},
		}
		a.initNotifications()
		DeferCleanup(a.notifyPusher.Close)
		Expect(a.RegisterAddonDelegated()).To(Succeed())
		store, err := a.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		d, err := store.SetAgents(ctx, studio.AnonymousPrincipal, "notes", nil, time.Now(), delegations.AllowInbox())
		Expect(err).NotTo(HaveOccurred())
		// This process has no add-on manager, so the host has no record of the
		// add-on to name it by, and writes nothing.
		code, out := call(b, contract.InboxPostOp, map[string]any{"delegation": d.ID, "title": "x"})
		Expect(code).To(Equal(http.StatusForbidden), "%+v", out)
		Expect(a.addonOwnerMayUse(ctx, studio.AnonymousPrincipal, "notes")).To(Succeed())
		Expect(a.addonOwnerMayUse(ctx, "someone", "notes")).To(HaveOccurred())
	})

	It("removes an add-on's notifications with its delegations at uninstall", func() {
		ctx := context.Background()
		a, _ := build(false)
		a.initNotifications()
		DeferCleanup(a.notifyPusher.Close)
		store, err := a.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		records := addonRecords{Store: store, a: a}
		_, err = a.notifier.Add(ctx, notify.Notification{Principal: studio.AnonymousPrincipal, Origin: "gone", Source: notify.SourceAddon, Title: "x"})
		Expect(err).NotTo(HaveOccurred())
		Expect(records.Addons(ctx)).To(ContainElement("gone"), "also found when only rows are left")
		Expect(records.DeleteAddon(ctx, "gone")).To(Succeed())
		Expect(a.notifier.List(ctx, studio.AnonymousPrincipal, false, 0)).To(BeEmpty())
	})

	It("refuses model.chat on a dedicated add-on owner, which runs no models", func() {
		a, b := build(true)
		store, err := a.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		d, err := store.Put(context.Background(), studio.AnonymousPrincipal, "notes", "", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())
		code, out := call(b, contract.ModelChatOp, map[string]any{"delegation": d.ID, "messages": []any{map[string]string{"role": "user", "content": "hi"}}})
		Expect(code).To(Equal(http.StatusConflict))
		Expect(out.Error.Message).To(ContainSubstring("runs no models"))
	})

	It("refuses a message while connectors are off, as a delegation it cannot use", func() {
		a, b := build(false)
		store, _ := a.AddonDelegationsStore()
		d, err := store.Put(context.Background(), studio.AnonymousPrincipal, "notes", "b1", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		code, out := call(b, contract.ConnectorNotifyOp, map[string]any{"delegation": d.ID, "text": "hi"})
		Expect(code).To(Equal(http.StatusForbidden), "%+v", out)
		Expect(out.Error.Code).To(Equal(contract.HostScope))
	})

	It("refuses agent.run on a dedicated add-on owner, which runs no chats, and where the chats are off", func() {
		a, b := build(true)
		store, _ := a.AddonDelegationsStore()
		d, err := store.SetAgent(context.Background(), studio.AnonymousPrincipal, "notes", "ag1", delegations.AgentChoice{Tools: []delegations.AgentTool{{Name: "web_search"}}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		code, out := call(b, contract.AgentRunOp, map[string]any{"delegation": d.ID, "input": "x"})
		Expect(code).To(Equal(http.StatusConflict))
		Expect(out.Error.Message).To(ContainSubstring("runs no agents"))

		a, b = build(false)
		store, _ = a.AddonDelegationsStore()
		d, err = store.SetAgent(context.Background(), studio.AnonymousPrincipal, "notes", "ag1", delegations.AgentChoice{}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		code, out = call(b, contract.AgentRunOp, map[string]any{"delegation": d.ID, "input": "x"})
		Expect(code).To(Equal(http.StatusConflict), "%+v", out)
		Expect(out.Error.Code).To(Equal(contract.HostConflict))
	})

	It("reads the run policy of a delegation for its owner only", func() {
		a, _ := build(false)
		store, _ := a.AddonDelegationsStore()
		d, err := store.SetAgent(context.Background(), "u1", "notes", "ag1", delegations.AgentChoice{
			Tools: []delegations.AgentTool{{Name: "b", Source: "s", Hash: "h2"}, {Name: "a", Source: "s", Hash: "h1"}}, Acts: []string{"act.spend"}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		pol, ok, err := a.addonRunPolicy(context.Background(), "u1", d.ID, "ag1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(pol).To(Equal(studio.AddonRunPolicy{AddonID: "notes", AgentID: "ag1", Acts: []string{"act.spend"},
			Tools: []studio.AddonRunTool{{Name: "a", Source: "s", Hash: "h1"}, {Name: "b", Source: "s", Hash: "h2"}}}))
		_, ok, _ = a.addonRunPolicy(context.Background(), "u2", d.ID, "ag1")
		Expect(ok).To(BeFalse())

		// Each agent of a delegation has its own tools and grants, and an
		// agent that is not one of them gets none.
		_, err = store.SetAgents(context.Background(), "u1", "notes", []delegations.DelegatedAgent{
			{Agent: "ag1", Tools: []delegations.AgentTool{{Name: "a", Source: "s", Hash: "h1"}}, Acts: []string{"act.spend"}},
			{Agent: "ag2", Tools: []delegations.AgentTool{{Name: "b", Source: "s", Hash: "h2"}}},
		}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		pol, _, _ = a.addonRunPolicy(context.Background(), "u1", d.ID, "ag2")
		Expect(pol).To(Equal(studio.AddonRunPolicy{AddonID: "notes", AgentID: "ag2", Acts: []string{},
			Tools: []studio.AddonRunTool{{Name: "b", Source: "s", Hash: "h2"}}}))
		pol, ok, _ = a.addonRunPolicy(context.Background(), "u1", d.ID, "ag3")
		Expect(ok).To(BeTrue(), "the chat of the run is still the add-on's")
		Expect(pol).To(Equal(studio.AddonRunPolicy{AddonID: "notes"}))
		_, ok, _ = a.addonRunPolicy(context.Background(), "u1", "dlg_missing", "ag1")
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("the choice of an agent as its runs take it", func() {
	ag := delegations.DelegatedAgent{Agent: "ag1", Mode: delegations.ModeInherit, Excluded: []delegations.ExcludedTool{{Name: "bash"}},
		Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "s"}}}

	It("follows the agent's tools only for an add-on that takes the mode", func() {
		Expect(agentRunPolicy("notes", ag, true).Inherit).To(BeTrue())
		pol := agentRunPolicy("notes", ag, false)
		Expect(pol.Inherit).To(BeFalse())
		Expect(pol.Excluded).To(Equal([]delegations.ExcludedTool{{Name: "bash"}}))
		Expect(pol.Tools).To(HaveLen(1))
	})
})

var _ = Describe("the limits of the agent runs of add-ons", func() {
	It("gives the host operations the runtime settings as they are now, with the same defaults", func() {
		a := &Application{applicationConfig: &config.ApplicationConfig{}}
		perHour, atOnce := a.addonRunLimits()
		Expect([]int{perHour, atOnce}).To(Equal([]int{hostops.AgentRunsPerHour, hostops.AgentRunsAtOnce}))
		n, c := 7, 3
		a.applicationConfig.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsAddonRunsPerHour: &n, ChatsAddonRunsAtOnce: &c})
		perHour, atOnce = a.addonRunLimits()
		Expect([]int{perHour, atOnce}).To(Equal([]int{7, 3}))
	})
})

var _ = Describe("an inherit choice and the versions of the add-on", func() {
	It("waits for the person after a version dropped the mode", func() {
		ag := delegations.DelegatedAgent{Agent: "ag1", Mode: delegations.ModeInherit, RunToolsSince: 1}
		Expect(followsAgent(hostops.AddonFacts{RunTools: true, RunToolsSince: 1}, ag)).To(BeTrue())
		Expect(followsAgent(hostops.AddonFacts{}, ag)).To(BeFalse())
		Expect(followsAgent(hostops.AddonFacts{RunTools: true, RunToolsSince: 3}, ag)).To(BeFalse())
	})
})
