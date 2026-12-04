package application

import (
	"context"
	"path/filepath"

	sqlite "github.com/glebarez/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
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
		Expect(s.Claim(ctx, "peer", "a")).To(Succeed())
		Expect(holder("peer")).To(Equal("a"))
		Expect(s.Claim(ctx, "peer", "b")).To(Succeed())
		Expect(holder("peer")).To(Equal("b"))
	})

	It("keeps the row of a released identity, held by nobody", func() {
		Expect(s.Claim(ctx, "peer", "a")).To(Succeed())
		released, err := s.Release(ctx, "peer", "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(released).To(BeTrue())
		Expect(holder("peer")).To(BeEmpty())
	})

	It("ignores a release by a frontend that no longer holds the identity", func() {
		Expect(s.Claim(ctx, "peer", "a")).To(Succeed())
		Expect(s.Claim(ctx, "peer", "b")).To(Succeed())
		released, err := s.Release(ctx, "peer", "a")
		Expect(err).ToNot(HaveOccurred())
		Expect(released).To(BeFalse())
		Expect(holder("peer")).To(Equal("b"))
	})
})
