package application

import (
	"context"
	"path/filepath"

	sqlite "github.com/glebarez/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
)

var _ = Describe("P2P owner record", func() {
	ctx := context.Background()
	var s p2pOwnerStore

	BeforeEach(func() {
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "owners.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		Expect(migrateP2POwners(ctx, db)).To(Succeed())
		s = newP2POwnerStore(db)
	})

	holder := func(peer string) string {
		rec, found, err := s.Lookup(ctx, peer)
		Expect(err).ToNot(HaveOccurred())
		Expect(found).To(BeTrue())
		return rec.Instance
	}

	It("finds nothing for an identity nobody claimed", func() {
		_, found, err := s.Lookup(ctx, "peer")
		Expect(err).ToNot(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("names the last frontend that claimed the identity", func() {
		Expect(s.Claim(ctx, "peer", "a", nil, false)).To(Succeed())
		Expect(holder("peer")).To(Equal("a"))
		Expect(s.Claim(ctx, "peer", "b", nil, false)).To(Succeed())
		Expect(holder("peer")).To(Equal("b"))
	})

	It("keeps the row of a released identity, held by nobody", func() {
		Expect(s.Claim(ctx, "peer", "a", nil, false)).To(Succeed())
		released, err := s.Release(ctx, "peer", "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(released).To(BeTrue())
		Expect(holder("peer")).To(BeEmpty())
	})

	It("ignores a release by a frontend that no longer holds the identity", func() {
		Expect(s.Claim(ctx, "peer", "a", nil, false)).To(Succeed())
		Expect(s.Claim(ctx, "peer", "b", nil, false)).To(Succeed())
		released, err := s.Release(ctx, "peer", "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(released).To(BeFalse())
		Expect(holder("peer")).To(Equal("b"))
	})

	It("keeps the relays of the identity, which only its holder changes", func() {
		list := []config.P2PRelay{{ID: "r", Label: "mine", Addr: "/ip4/192.0.2.1/tcp/4001"}}
		get := func() p2pOwnerRecord {
			rec, _, err := s.Lookup(ctx, "peer")
			Expect(err).ToNot(HaveOccurred())
			return rec
		}
		Expect(s.Claim(ctx, "peer", "a", nil, false)).To(Succeed())
		Expect(get().HasRelays).To(BeFalse())
		Expect(s.SaveRelays(ctx, "peer", "a", list)).To(Succeed())
		Expect(s.SaveRelays(ctx, "peer", "b", nil)).To(Succeed())
		Expect(get().Relays).To(Equal(list))
		_, err := s.Release(ctx, "peer", "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(get().Holder).To(Equal("a"))
		Expect(s.Claim(ctx, "peer", "b", nil, false)).To(Succeed())
		Expect(get().Relays).To(Equal(list))
		Expect(s.Claim(ctx, "peer", "b", nil, true)).To(Succeed())
		Expect(get().HasRelays).To(BeTrue())
		Expect(get().Relays).To(BeEmpty())
	})
})
