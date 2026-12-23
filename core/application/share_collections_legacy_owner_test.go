// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/collections"
	"github.com/mudler/LocalAI/core/services/studio"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The legacy owner (LOCALAI_AUTH_LEGACY_OWNER) keeps its collections in the
// root storage area but acts in the sharing policy as its own account. It
// shares the root collections like any owner, and a person they are shared
// with reads and writes them in the root area.
var _ = Describe("sharing the collections of the legacy owner", func() {
	const (
		owner = "55555555-5555-4555-8555-555555555555"
		alice = "11111111-1111-4111-8111-111111111111"
		bob   = "22222222-2222-4222-8222-222222222222"
	)
	ctx := context.Background()
	var (
		a   *Application
		p   *policy.Policy
		svc *collections.Service
		col studioCollections
	)
	BeforeEach(func() {
		requireAddonRuntime()
		a = &Application{applicationConfig: &config.ApplicationConfig{Context: context.Background()}}
		a.applicationConfig.Auth.LegacyOwnerEmail = "owner@example.test"
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		a.authDB = db
		for id, role := range map[string]string{owner: auth.RoleAdmin, alice: auth.RoleUser, bob: auth.RoleUser} {
			email := id[:4] + "@example.test"
			if id == owner {
				email = "Owner@Example.test"
			}
			Expect(db.Create(&auth.User{ID: id, Name: "user-" + id[:4], Email: email, Role: role, Status: auth.StatusActive, Provider: auth.ProviderLocal}).Error).To(Succeed())
			Expect(db.Create(&auth.UserPermission{ID: "perm-" + id, UserID: id, Permissions: auth.PermissionMap{auth.FeatureCollections: true}}).Error).To(Succeed())
		}
		a.applicationConfig.Addons = config.AddonConfig{Enabled: true, InstanceID: "owner", OwnerID: "owner", OwnerAddress: "https://owner.example", StorageID: "local",
			Root: filepath.Join(realTempDir(), "addons"), ListenAddress: "127.0.0.1:0", Transport: ownerTransport()}
		Expect(a.startAddons()).To(Succeed())
		DeferCleanup(a.Shutdown)
		p = a.AddonPolicy()
		Expect(p).NotTo(BeNil())

		cfg := config.NewApplicationConfig()
		cfg.DataPath = GinkgoT().TempDir()
		cfg.Collections.VectorEngine = "chromem"
		cfg.Collections.EmbeddingModel = "embed"
		svc, err = collections.New(cfg, nil, collections.WithHTTPClient(embeddingClient()))
		Expect(err).NotTo(HaveOccurred())
		a.collectionsService.Store(svc)
		col = studioCollections{a: a}
		// Made while auth was off: the root storage area.
		Expect(svc.CreateForUser("", "handbook")).To(Succeed())
		Expect(col.Add(ctx, owner, "handbook", "reset.txt", "hold the reset button for ten seconds")).To(Succeed())
	})

	entries := func(area, name string) []string {
		list, err := svc.ListEntriesForUser(area, name)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	share := func() policy.Ref {
		id, err := a.EnsureCollectionShare(ctx, owner, "handbook")
		Expect(err).NotTo(HaveOccurred(), "the legacy owner shares a collection of the root area")
		return policy.Ref{Kind: KindCollection, ResourceID: id}
	}

	It("shares a root collection under the owner's account, and a viewer searches it in the root area", func() {
		Expect(entries("", "handbook")).To(HaveLen(1), "the owner's chat wrote into the root area")
		ref := share()
		Expect(a.CollectionShares(ctx, owner, []string{"handbook"})).To(HaveKeyWithValue("handbook", CollectionShare{ID: ref.ResourceID, SharedWith: 0}))
		Expect(p.SetGrantRef(ctx, hostActor(owner), ref, bob, policy.RoleViewer)).To(Succeed())
		Expect(a.CollectionShares(ctx, owner, []string{"handbook"})["handbook"].SharedWith).To(Equal(1))

		shared := a.SharedCollections(ctx, bob, nil)
		Expect(shared).To(HaveLen(1))
		Expect(shared[0].Name).To(Equal("handbook"))
		Expect(shared[0].owner).To(Equal(owner), "the share belongs to the owner's account, not to an empty one")
		Expect(shared[0].OwnerName).To(Equal("user-5555"))

		names, err := col.List(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(names).To(Equal([]string{"handbook"}))
		hits, err := col.Search(ctx, bob, "handbook", "how do I reset it", 3)
		Expect(err).NotTo(HaveOccurred())
		Expect(hits).NotTo(BeEmpty())
		Expect(hits[0].Content).To(ContainSubstring("reset button"))
		Expect(col.Add(ctx, bob, "handbook", "mine.txt", "a note")).To(MatchError(studio.ErrNoCollection), "a viewer does not write")
	})

	It("lets an editor add and remove entries of the root collection, and makes nothing in another area", func() {
		ref := share()
		Expect(p.SetGrantRef(ctx, hostActor(owner), ref, bob, policy.RoleEditor)).To(Succeed())
		Expect(col.Add(ctx, bob, "handbook", "mine.txt", "a note")).To(Succeed())
		Expect(entries("", "handbook")).To(HaveLen(2), "the entry is stored in the root collection")
		Expect(col.Remove(ctx, bob, "handbook", "mine.txt")).To(Succeed())
		Expect(entries("", "handbook")).To(HaveLen(1))
		for _, area := range []string{owner, bob} {
			names, err := svc.ListForUser(area)
			Expect(err).NotTo(HaveOccurred())
			Expect(names).To(BeEmpty(), "nothing was made in the area %s", area)
		}
	})

	It("forgets the share when the legacy owner deletes the collection", func() {
		ref := share()
		Expect(p.SetGrantRef(ctx, hostActor(owner), ref, bob, policy.RoleEditor)).To(Succeed())
		Expect(a.DeleteCollection(ctx, bob, "handbook")).To(MatchError(ErrCollectionRole))
		Expect(a.DeleteCollection(ctx, owner, "handbook")).To(Succeed())
		names, err := svc.ListForUser("")
		Expect(err).NotTo(HaveOccurred())
		Expect(names).NotTo(ContainElement("handbook"))
		Expect(a.SharedCollections(ctx, bob, nil)).To(BeEmpty(), "the grant went with the collection")

		Expect(svc.CreateForUser("", "handbook")).To(Succeed())
		Expect(a.SharedCollections(ctx, bob, nil)).To(BeEmpty(), "a new collection of that name is not shared")
	})

	It("lists and searches in the owner's chats a collection another account shares with the owner", func() {
		Expect(svc.CreateForUser(alice, "recipes")).To(Succeed())
		Expect(col.Add(ctx, alice, "recipes", "bread.txt", "knead the dough for ten minutes")).To(Succeed())
		id, err := a.EnsureCollectionShare(ctx, alice, "recipes")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.SetGrantRef(ctx, hostActor(alice), policy.Ref{Kind: KindCollection, ResourceID: id}, owner, policy.RoleViewer)).To(Succeed())

		names, err := col.List(ctx, owner)
		Expect(err).NotTo(HaveOccurred())
		Expect(names).To(ConsistOf("handbook", "recipes"))
		hits, err := col.Search(ctx, owner, "recipes", "how long to knead", 3)
		Expect(err).NotTo(HaveOccurred())
		Expect(hits).NotTo(BeEmpty())
	})

	It("keeps a normal account in its own area: it shares only its own collections", func() {
		_, err := a.EnsureCollectionShare(ctx, alice, "handbook")
		Expect(err).To(MatchError(ErrCollectionNotFound), "the root collection is not another account's")
		Expect(svc.CreateForUser(alice, "manuals")).To(Succeed())
		id, err := a.EnsureCollectionShare(ctx, alice, "manuals")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.SetGrantRef(ctx, hostActor(alice), policy.Ref{Kind: KindCollection, ResourceID: id}, bob, policy.RoleEditor)).To(Succeed())
		Expect(col.Add(ctx, bob, "manuals", "n.txt", "a note")).To(Succeed())
		Expect(entries(alice, "manuals")).To(HaveLen(1), "the entry is stored in alice's area")
		Expect(entries("", "handbook")).To(HaveLen(1), "the root area is untouched")
	})

	It("keeps the owner account in its own area when no legacy owner is configured", func() {
		a.applicationConfig.Auth.LegacyOwnerEmail = ""
		_, err := a.EnsureCollectionShare(ctx, owner, "handbook")
		Expect(err).To(MatchError(ErrCollectionNotFound))
	})
})
