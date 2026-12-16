package p2pagent_test

import (
	"context"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2pagent"
)

var _ = Describe("the agent share store", func() {
	ctx := context.Background()

	It("creates, lists, reads and deletes shares", func() {
		st, err := p2pagent.NewStore("")
		Expect(err).NotTo(HaveOccurred())
		a, err := st.Put(ctx, p2pagent.Share{AgentID: "a1", OwnerID: "u1", Name: "Writer"})
		Expect(err).NotTo(HaveOccurred())
		Expect(a.ID).NotTo(BeEmpty())
		Expect(a.CreatedAt).NotTo(BeZero())
		_, err = st.Put(ctx, p2pagent.Share{AgentID: "a2", OwnerID: "u1", Name: "Coder"})
		Expect(err).NotTo(HaveOccurred())

		list, err := st.List(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(2))
		Expect(list[0].Name).To(Equal("Coder"))

		got, err := st.Get(ctx, a.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.AgentID).To(Equal("a1"))

		Expect(st.Delete(ctx, a.ID)).To(Succeed())
		_, err = st.Get(ctx, a.ID)
		Expect(err).To(MatchError(p2pagent.ErrNotFound))
		Expect(st.Delete(ctx, a.ID)).To(MatchError(p2pagent.ErrNotFound))
	})

	It("keeps one share per agent and replaces its peers", func() {
		st, _ := p2pagent.NewStore("")
		a, err := st.Put(ctx, p2pagent.Share{AgentID: "a1", OwnerID: "u1", Name: "Writer"})
		Expect(err).NotTo(HaveOccurred())
		b, err := st.Put(ctx, p2pagent.Share{AgentID: "a1", OwnerID: "u1", Name: "Writer 2", Peers: []string{"p2", "p1", "p2"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(b.ID).To(Equal(a.ID))
		Expect(b.CreatedAt).To(Equal(a.CreatedAt))
		Expect(b.Peers).To(Equal([]string{"p1", "p2"}))
		list, _ := st.List(ctx)
		Expect(list).To(HaveLen(1))
	})

	It("refuses an invalid share", func() {
		st, _ := p2pagent.NewStore("")
		for _, s := range []p2pagent.Share{
			{OwnerID: "u", Name: "x"},
			{AgentID: "a", OwnerID: "u", Name: "  "},
			{AgentID: "a", OwnerID: "u", Name: "x", Peers: []string{""}},
		} {
			_, err := st.Put(ctx, s)
			Expect(err).To(MatchError(p2pagent.ErrInvalid))
		}
	})

	It("survives a restart", func() {
		path := filepath.Join(GinkgoT().TempDir(), "p2p", "agent-shares.json")
		st, err := p2pagent.NewStore(path)
		Expect(err).NotTo(HaveOccurred())
		a, err := st.Put(ctx, p2pagent.Share{AgentID: "a1", OwnerID: "u1", Name: "Writer", Peers: []string{"p1"}})
		Expect(err).NotTo(HaveOccurred())

		again, err := p2pagent.NewStore(path)
		Expect(err).NotTo(HaveOccurred())
		got, err := again.Get(ctx, a.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Peers).To(Equal([]string{"p1"}))

		Expect(again.Delete(ctx, a.ID)).To(Succeed())
		third, _ := p2pagent.NewStore(path)
		_, err = third.Get(ctx, a.ID)
		Expect(err).To(MatchError(p2pagent.ErrNotFound))
	})

	It("says which peers a share allows", func() {
		Expect(p2pagent.Share{}.Allows("p1")).To(BeTrue())
		Expect(p2pagent.Share{Peers: []string{"p1"}}.Allows("p1")).To(BeTrue())
		Expect(p2pagent.Share{Peers: []string{"p1"}}.Allows("p2")).To(BeFalse())
	})
})
