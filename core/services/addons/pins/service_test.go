// SPDX-License-Identifier: MIT
package pins

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func vis(ids ...string) map[string]bool {
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func newService() *Service {
	s, err := NewFileStore("")
	Expect(err).ToNot(HaveOccurred())
	return &Service{Store: s}
}

var _ = Describe("Service", func() {
	var (
		ctx context.Context
		svc *Service
	)

	BeforeEach(func() {
		ctx = context.Background()
		svc = newService()
	})

	It("starts a new account with no pins", func() {
		Expect(svc.Store.Replace(ctx, "old", []string{"studio", "talk"})).To(Succeed())
		got, err := svc.List(ctx, "created-after-the-upgrade", vis("studio", "talk"))
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeEmpty(), "a new account must start with no pins")
		_, err = svc.Put(ctx, "created-after-the-upgrade", []string{"talk"}, vis("studio", "talk"))
		Expect(err).ToNot(HaveOccurred())
		got, _ = svc.List(ctx, "created-after-the-upgrade", vis("studio", "talk"))
		Expect(slices.Equal(got, []string{"talk"})).To(BeTrue(), "a read or a save must never add a pin of its own: %v", got)
	})

	It("keeps explicit pins and unpins on repeated reads", func() {
		Expect(svc.Store.Replace(ctx, "u1", []string{"studio", "talk"})).To(Succeed())
		Expect(svc.List(ctx, "u1", vis("studio", "talk"))).To(Equal([]string{"studio", "talk"}))
		Expect(svc.Put(ctx, "u1", []string{"talk"}, vis("studio", "talk"))).To(Equal([]string{"talk"}))
		Expect(svc.List(ctx, "u1", vis("studio", "talk"))).To(Equal([]string{"talk"}))
	})

	It("keeps pins the caller cannot see on Put", func() {
		_ = svc.Store.Replace(ctx, "u1", []string{"a", "hidden", "b", "c"})
		got, err := svc.Put(ctx, "u1", []string{"c", "a", "b"}, vis("a", "b", "c"))
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]string{"c", "a", "b"}))
		stored, _ := svc.Store.List(ctx, "u1")
		Expect(idsOf(stored)).To(Equal([]string{"c", "a", "b", "hidden"}), "the hidden pin was lost or the order is wrong")
	})

	It("drops unknown and duplicate ids on Put", func() {
		got, err := svc.Put(ctx, "u1", []string{"a", "nope", "a", "b"}, vis("a", "b"))
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]string{"a", "b"}))
	})

	It("rejects a list over the hard limit", func() {
		long := make([]string, HardLimit+1)
		for i := range long {
			long[i] = "a"
		}
		_, err := svc.Put(context.Background(), "u1", long, vis("a"))
		Expect(err).To(MatchError(ErrTooMany))
	})

	It("never reveals a hidden id on List", func() {
		_ = svc.Store.Replace(ctx, "u1", []string{"secret", "studio"})
		got, _ := svc.List(ctx, "u1", vis("studio"))
		Expect(got).To(Equal([]string{"studio"}), "a hidden id leaked")
	})

	// A corrupt pins file must stop startup with an error. Falling back to memory
	// would lose every unpin at the next restart.
	It("makes the constructor fail on a corrupt pins file", func() {
		path := filepath.Join(GinkgoT().TempDir(), "addon-pins.json")
		Expect(os.WriteFile(path, []byte("{not json"), 0o600)).To(Succeed())
		s, err := NewFileStore(path)
		Expect(err).To(HaveOccurred())
		Expect(s).To(BeNil())
	})

	It("accepts exactly the hard limit", func() {
		at := make([]string, HardLimit)
		over := make([]string, HardLimit+1)
		for i := range over {
			over[i] = "a"
			if i < HardLimit {
				at[i] = "a"
			}
		}
		_, err := svc.Put(context.Background(), "u1", at, vis("a"))
		Expect(err).ToNot(HaveOccurred(), "%d ids must be accepted", HardLimit)
		_, err = svc.Put(context.Background(), "u1", over, vis("a"))
		Expect(err).To(MatchError(ErrTooMany), "%d ids must be refused with ErrTooMany", HardLimit+1)
	})
})

var _ = Describe("admin pins and dismissals", func() {
	var (
		ctx context.Context
		svc *Service
	)

	BeforeEach(func() {
		ctx = context.Background()
		svc = newService()
	})

	It("keeps the lists of the server, a person and their dismissals apart", func() {
		all := vis("a", "b", "c")
		Expect(svc.PutGlobal(ctx, []string{"a"}, all)).To(Equal([]string{"a"}))
		Expect(svc.Put(ctx, "u1", []string{"b"}, all)).To(Equal([]string{"b"}))
		Expect(svc.Put(ctx, DismissedKey("u1"), []string{"c"}, all)).To(Equal([]string{"c"}))
		Expect(svc.List(ctx, GlobalKey, all)).To(Equal([]string{"a"}))
		Expect(svc.List(ctx, "u1", all)).To(Equal([]string{"b"}), "an own save must never copy admin pins")
		Expect(svc.List(ctx, DismissedKey("u1"), all)).To(Equal([]string{"c"}))
		Expect(svc.List(ctx, DismissedKey("u2"), all)).To(BeEmpty())
	})

	It("uses keys that no account ID can take and that fit the column", func() {
		id := "123e4567-e89b-12d3-a456-426614174000"
		Expect(GlobalKey).To(HavePrefix("@"))
		Expect(DismissedKey(id)).To(HavePrefix("@"))
		Expect(len(DismissedKey(id))).To(BeNumerically("<=", 64))
	})

	It("lets an administrator unpin when pins that were hidden for now push the list over the limit", func() {
		ids := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
		Expect(svc.PutGlobal(ctx, ids[:8], vis(ids...))).To(HaveLen(8))
		// Two of them are hidden for now, so two more fit and all ten are stored.
		Expect(svc.PutGlobal(ctx, append(append([]string{}, ids[:6]...), "i", "j"), vis("a", "b", "c", "d", "e", "f", "i", "j"))).To(HaveLen(8))
		Expect(svc.List(ctx, GlobalKey, vis(ids...))).To(HaveLen(10))

		rest := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}
		Expect(svc.PutGlobal(ctx, rest, vis(ids...))).To(Equal(rest), "nine stored pins, none new")
		_, err := svc.PutGlobal(ctx, append([]string{"j"}, rest...), vis(ids...))
		Expect(err).To(MatchError(ErrTooMany), "over the limit and adds one")
	})

	It("takes at most eight admin pins", func() {
		ids := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}
		Expect(svc.PutGlobal(ctx, ids[:GlobalLimit], vis(ids...))).To(HaveLen(8))
		_, err := svc.PutGlobal(ctx, ids, vis(ids...))
		Expect(err).To(MatchError(ErrTooMany))
		Expect(svc.List(ctx, GlobalKey, vis(ids...))).To(Equal(ids[:8]), "a refused save changes nothing")
	})

	It("keeps admin pins and dismissals that are only hidden for now", func() {
		all := vis("a", "gone")
		_, err := svc.PutGlobal(ctx, []string{"gone", "a"}, all)
		Expect(err).NotTo(HaveOccurred())
		_, err = svc.Put(ctx, DismissedKey("u1"), []string{"gone"}, all)
		Expect(err).NotTo(HaveOccurred())
		Expect(svc.PutGlobal(ctx, []string{}, vis("a"))).To(BeEmpty())
		Expect(svc.Put(ctx, DismissedKey("u1"), []string{}, vis("a"))).To(BeEmpty())
		Expect(svc.List(ctx, GlobalKey, all)).To(Equal([]string{"gone"}))
		Expect(svc.List(ctx, DismissedKey("u1"), all)).To(Equal([]string{"gone"}))
	})

	It("expires the admin pins and dismissals of a removed add-on", func() {
		all := vis("a", "gone")
		_, err := svc.PutGlobal(ctx, []string{"gone", "a"}, all)
		Expect(err).NotTo(HaveOccurred())
		_, err = svc.Put(ctx, DismissedKey("u1"), []string{"gone"}, all)
		Expect(err).NotTo(HaveOccurred())
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		Expect(Sweep(ctx, svc.Store, []string{"a"}, now)).To(BeZero())
		Expect(Sweep(ctx, svc.Store, []string{"a"}, now.Add(Retention+time.Second))).To(BeEquivalentTo(2))
		Expect(svc.List(ctx, GlobalKey, all)).To(Equal([]string{"a"}))
		Expect(svc.List(ctx, DismissedKey("u1"), all)).To(BeEmpty())
	})
})
