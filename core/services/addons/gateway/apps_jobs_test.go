// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The apps list between replicas", func() {
	It("carries the owner's current tool decision without hiding the app from administration", func() {
		actor := contract.Actor{UserID: "alice", CredentialID: "key:alice", Mode: "named-user"}
		allow := func(context.Context, contract.Actor) error { return nil }
		owner := &Gateway{Manager: ownerManager(actor, true), Revalidate: allow}
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, err := c.OwnerHandler(owner)
			Expect(err).NotTo(HaveOccurred())
			return h
		})
		front := &Gateway{Forward: cs["front-a"], Revalidate: allow}
		var granted, offline atomic.Bool
		owner.AllowAppTools = func(_ context.Context, a contract.Actor, id string) (bool, error) {
			if offline.Load() {
				return false, context.DeadlineExceeded
			}
			return granted.Load() && a == actor && id == "sample", nil
		}
		for _, want := range []bool{false, true, false} {
			granted.Store(want)
			list, err := front.Apps(context.Background(), actor)
			Expect(err).NotTo(HaveOccurred())
			Expect(list.Apps).To(HaveLen(1))
			Expect(list.Apps[0].Admin).NotTo(BeNil())
			Expect(list.ToolAccess["sample"]).To(Equal(want))
			public, err := json.Marshal(list)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(public)).NotTo(ContainSubstring("toolAccess"))
		}
		offline.Store(true)
		for _, g := range []*Gateway{owner, front} {
			list, err := g.Apps(context.Background(), actor)
			Expect(err).To(MatchError(ErrUnavailable))
			Expect(list).To(Equal(apps.List{}))
		}

	})
	It("carries the jobs tool of an app, which the public apps API leaves out", func() {
		list := apps.List{Apps: []apps.App{{ID: "sandbox", JobsTool: "job"}, {ID: "notes"}}}
		pub, err := json.Marshal(list)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(pub)).NotTo(ContainSubstring(`"job"`))
		raw, err := json.Marshal(newAppsWire(list))
		Expect(err).NotTo(HaveOccurred())
		var w appsWire
		Expect(json.Unmarshal(raw, &w)).To(Succeed())
		got := w.list()
		Expect(got.Apps[0].JobsTool).To(Equal("job"))
		Expect(got.Apps[1].JobsTool).To(BeEmpty())
	})

	It("carries the provider slots and the model-search source of an app, which the public apps API leaves out", func() {
		slots := []contract.ProviderDeclaration{{Slot: contract.SlotModelSearch, SlotVersion: 1, Roles: map[string]contract.ProviderTools{contract.RoleSearch: {"search"}}}}
		search := &contract.ModelSearch{Source: contract.ModelSearchSource{ID: "pirateface", Title: "Pirate Face"}, Sorts: []string{"latest"}}
		list := apps.List{Apps: []apps.App{{ID: "pirateface-search", Provides: slots, ModelSearch: search}, {ID: "notes"}}}
		pub, err := json.Marshal(list)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(pub)).NotTo(ContainSubstring("pirateface\""))
		Expect(string(pub)).NotTo(ContainSubstring(contract.SlotModelSearch))
		raw, err := json.Marshal(newAppsWire(list))
		Expect(err).NotTo(HaveOccurred())
		var w appsWire
		Expect(json.Unmarshal(raw, &w)).To(Succeed())
		got := w.list()
		Expect(got.Apps[0].Provides).To(Equal(slots))
		Expect(got.Apps[0].ModelSearch).To(Equal(search))
		Expect(got.Apps[1].Provides).To(BeEmpty())
		Expect(got.Apps[1].ModelSearch).To(BeNil())
	})

	It("carries the credential-slot words and the translated resource nouns of an app", func() {
		texts := map[string]contract.ResourceText{"it": {Noun: "tabella", NounPlural: "tabelle"}}
		list := apps.List{Apps: []apps.App{{ID: "mail", ResourceArgument: "account", ResourceLabel: "account", ResourceTexts: texts}, {ID: "notes"}}}
		raw, err := json.Marshal(newAppsWire(list))
		Expect(err).NotTo(HaveOccurred())
		var w appsWire
		Expect(json.Unmarshal(raw, &w)).To(Succeed())
		got := w.list()
		Expect(got.Apps[0].ResourceArgument).To(Equal("account"))
		Expect(got.Apps[0].ResourceLabel).To(Equal("account"))
		Expect(got.Apps[0].ResourceTexts).To(Equal(texts))
		Expect(got.Apps[1].ResourceArgument).To(BeEmpty())
		Expect(got.Apps[1].ResourceTexts).To(BeEmpty())
	})
})

var _ = Describe("The blocked shares of the apps list", func() {
	It("reach a frontend with the list", func() {
		blocked := []apps.BlockedShare{{AddonID: "tables", Title: "Tables", Count: 2, Owners: []string{"Alice"}}}
		raw, err := json.Marshal(newAppsWire(apps.List{BlockedShares: blocked}))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"blockedShares"`))
		var w appsWire
		Expect(json.Unmarshal(raw, &w)).To(Succeed())
		Expect(w.list().BlockedShares).To(Equal(blocked))
	})
})

var _ = Describe("Who computes the blocked shares", func() {
	ctx := context.Background()
	alice := contract.Actor{UserID: "alice", CredentialID: "session:a", Mode: "named-user"}
	allow := func(context.Context, contract.Actor) error { return nil }

	It("does so only for the caller that asks for them, on the owner and through a frontend", func() {
		var calls atomic.Int32
		down := &atomic.Bool{}
		blocked := []apps.BlockedShare{{AddonID: "tables", Title: "Tables", Count: 1}}
		owner := &Gateway{Manager: ownerManager(alice, true), Revalidate: allow, BlockedShares: func(context.Context, contract.Actor) ([]apps.BlockedShare, error) {
			calls.Add(1)
			if down.Load() {
				return nil, ErrUnavailable
			}
			return blocked, nil
		}}
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(owner)
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		front := &Gateway{Forward: cs["front-a"], Revalidate: allow}
		for _, g := range []*Gateway{owner, front} {
			before := calls.Load()
			down.Store(false)
			list, e := g.Apps(ctx, alice)
			Expect(e).NotTo(HaveOccurred())
			Expect(list.BlockedShares).To(BeEmpty())
			Expect(calls.Load()).To(Equal(before))
			list, e = g.AppsWithShares(ctx, alice)
			Expect(e).NotTo(HaveOccurred())
			Expect(list.BlockedShares).To(Equal(blocked))
			Expect(calls.Load()).To(Equal(before + 1))
			// A failure to compute them leaves the other callers alone.
			down.Store(true)
			_, e = g.Apps(ctx, alice)
			Expect(e).NotTo(HaveOccurred())
			_, e = g.AppsWithShares(ctx, alice)
			Expect(e).To(MatchError(ErrUnavailable))
		}
	})
})
