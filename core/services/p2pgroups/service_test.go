package p2pgroups_test

import (
	"context"
	"errors"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/services/p2pgroups"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

type fakeResolver struct {
	kind p2pgroups.Kind
	list []p2pgroups.Resource
	err  error
}

func (f *fakeResolver) Kind() p2pgroups.Kind { return f.kind }
func (f *fakeResolver) List(context.Context) ([]p2pgroups.Resource, error) {
	return f.list, f.err
}

func openSQLite() *gorm.DB {
	path := filepath.Join(GinkgoT().TempDir(), "g.db")
	db, err := sqlitedb.Open("file:"+path+"?_busy_timeout=5000&_txlock=immediate", &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// contract is what the Service must do over any store.
func contract(newStore func() p2pgroups.Store) {
	var (
		svc     *p2pgroups.Service
		remotes *fakeResolver
		peers   []p2pgroups.Peer
		ctx     = context.Background()
	)
	BeforeEach(func() {
		peers = []p2pgroups.Peer{{PeerID: "peer-anna", Label: "Anna's laptop"}, {PeerID: "peer-luca", Label: "Luca's PC"}, {PeerID: "peer-zia", Label: "Zia"}}
		remotes = &fakeResolver{kind: p2pgroups.KindRemote, list: []p2pgroups.Resource{
			{ID: "r1", Name: "Home GPU"}, {ID: "r2", Name: "Cloud"},
		}}
		svc = p2pgroups.New(newStore(), p2pgroups.Directory{
			Peers: func(context.Context) ([]p2pgroups.Peer, error) { return peers, nil },
			Accounts: func(_ context.Context, ids []string) (map[string]string, error) {
				known := map[string]string{"u1": "Ettore", "u2": "Maria"}
				out := map[string]string{}
				for _, id := range ids {
					if n, ok := known[id]; ok {
						out[id] = n
					}
				}
				return out, nil
			},
		})
		svc.RegisterKind(remotes)
		svc.RegisterKind(&fakeResolver{kind: p2pgroups.KindFederation, list: []p2pgroups.Resource{{ID: "llama", Name: "llama"}}})
	})

	Describe("CRUD", func() {
		It("creates, reads, renames and deletes a group", func() {
			g, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "  Famiglia ", Members: []string{"peer-anna", "peer-anna", "peer-luca"}, People: []string{"u1"}})
			Expect(err).NotTo(HaveOccurred())
			Expect(g.ID).NotTo(BeEmpty())
			Expect(g.Name).To(Equal("Famiglia"))
			Expect(g.Members).To(HaveLen(2))
			Expect(g.Members[0]).To(Equal(p2pgroups.MemberView{PeerID: "peer-anna", Label: "Anna's laptop", Paired: true}))
			Expect(g.People).To(ConsistOf(p2pgroups.PersonView{ID: "u1", Name: "Ettore"}))

			got, err := svc.Get(ctx, g.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Name).To(Equal("Famiglia"))

			name := "Casa"
			upd, err := svc.Update(ctx, g.ID, p2pgroups.UpdateRequest{Name: &name})
			Expect(err).NotTo(HaveOccurred())
			Expect(upd.Name).To(Equal("Casa"))
			Expect(upd.Members).To(HaveLen(2), "a nil field is left as it is")

			list, err := svc.List(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(HaveLen(1))

			Expect(svc.Delete(ctx, g.ID)).To(Succeed())
			_, err = svc.Get(ctx, g.ID)
			Expect(errors.Is(err, p2pgroups.ErrNotFound)).To(BeTrue())
			Expect(errors.Is(svc.Delete(ctx, g.ID), p2pgroups.ErrNotFound)).To(BeTrue())
		})

		It("refuses a bad or repeated name", func() {
			_, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "  "})
			Expect(errors.Is(err, p2pgroups.ErrInvalid)).To(BeTrue())
			_, err = svc.Create(ctx, p2pgroups.CreateRequest{Name: "Famiglia"})
			Expect(err).NotTo(HaveOccurred())
			_, err = svc.Create(ctx, p2pgroups.CreateRequest{Name: "famiglia"})
			Expect(errors.Is(err, p2pgroups.ErrConflict)).To(BeTrue())
			other, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Amici"})
			Expect(err).NotTo(HaveOccurred())
			dup := "FAMIGLIA"
			_, err = svc.Update(ctx, other.ID, p2pgroups.UpdateRequest{Name: &dup})
			Expect(errors.Is(err, p2pgroups.ErrConflict)).To(BeTrue())
		})

		It("accepts only paired peers and known accounts", func() {
			_, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "A", Members: []string{"stranger"}})
			Expect(errors.Is(err, p2pgroups.ErrInvalid)).To(BeTrue())
			_, err = svc.Create(ctx, p2pgroups.CreateRequest{Name: "A", People: []string{"ghost"}})
			Expect(errors.Is(err, p2pgroups.ErrInvalid)).To(BeTrue())
		})

		It("keeps a member that was unpaired, marks it, and lets the admin remove it", func() {
			g, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "A", Members: []string{"peer-anna", "peer-luca"}})
			Expect(err).NotTo(HaveOccurred())
			peers = peers[1:] // Anna is revoked
			g, err = svc.Get(ctx, g.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Members[0].Paired).To(BeFalse())
			Expect(g.Members[1].Paired).To(BeTrue())
			name := "B"
			_, err = svc.Update(ctx, g.ID, p2pgroups.UpdateRequest{Name: &name})
			Expect(err).NotTo(HaveOccurred())
			keep := []string{"peer-luca"}
			g, err = svc.Update(ctx, g.ID, p2pgroups.UpdateRequest{Members: &keep})
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Members).To(HaveLen(1))
		})

		It("limits the number of groups", func() {
			for i := range p2pgroups.MaxGroups {
				_, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "g" + string(rune('A'+i/26)) + string(rune('a'+i%26))})
				Expect(err).NotTo(HaveOccurred())
			}
			_, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "one more"})
			Expect(errors.Is(err, p2pgroups.ErrInvalid)).To(BeTrue())
		})
	})

	Describe("assigning shares", func() {
		var fam, amici p2pgroups.GroupView
		BeforeEach(func() {
			var err error
			fam, err = svc.Create(ctx, p2pgroups.CreateRequest{Name: "Famiglia", Members: []string{"peer-anna", "peer-luca"}})
			Expect(err).NotTo(HaveOccurred())
			amici, err = svc.Create(ctx, p2pgroups.CreateRequest{Name: "Amici", Members: []string{"peer-luca", "peer-zia"}})
			Expect(err).NotTo(HaveOccurred())
		})

		It("assigns one resource to zero or more groups", func() {
			ref := p2pgroups.ShareRef{Kind: p2pgroups.KindRemote, ID: "r1"}
			g, err := svc.Assign(ctx, fam.ID, ref)
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Shares).To(ConsistOf(p2pgroups.Resource{Kind: p2pgroups.KindRemote, ID: "r1", Name: "Home GPU"}))
			_, err = svc.Assign(ctx, fam.ID, ref)
			Expect(err).NotTo(HaveOccurred(), "assigning twice changes nothing")
			_, err = svc.Assign(ctx, amici.ID, ref)
			Expect(err).NotTo(HaveOccurred())

			m, err := svc.Matrix(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(m.Groups).To(ConsistOf(p2pgroups.GroupRef{ID: fam.ID, Name: "Famiglia"}, p2pgroups.GroupRef{ID: amici.ID, Name: "Amici"}))
			Expect(m.Kinds).To(ConsistOf(p2pgroups.KindFederation, p2pgroups.KindRemote))
			Expect(m.Rows).To(HaveLen(3))
			byID := map[string]p2pgroups.MatrixRow{}
			for _, r := range m.Rows {
				byID[r.ID] = r
			}
			Expect(byID["r1"].Groups).To(ConsistOf(fam.ID, amici.ID))
			Expect(byID["r2"].Groups).To(BeEmpty(), "a resource in no group is in zero groups")
			Expect(byID["llama"].Kind).To(Equal(p2pgroups.KindFederation))

			g, err = svc.Unassign(ctx, fam.ID, ref)
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Shares).To(BeEmpty())
			_, err = svc.Unassign(ctx, fam.ID, ref)
			Expect(err).NotTo(HaveOccurred(), "removing what is not there is not an error")
		})

		It("refuses a resource that does not exist and a kind with no resolver", func() {
			_, err := svc.Assign(ctx, fam.ID, p2pgroups.ShareRef{Kind: p2pgroups.KindRemote, ID: "nope"})
			Expect(errors.Is(err, p2pgroups.ErrInvalid)).To(BeTrue())
			_, err = svc.Assign(ctx, fam.ID, p2pgroups.ShareRef{Kind: p2pgroups.KindFolder, ID: "docs"})
			Expect(errors.Is(err, p2pgroups.ErrInvalid)).To(BeTrue())
			_, err = svc.Assign(ctx, "missing", p2pgroups.ShareRef{Kind: p2pgroups.KindRemote, ID: "r1"})
			Expect(errors.Is(err, p2pgroups.ErrNotFound)).To(BeTrue())
		})

		It("takes a new kind of share once it has a resolver", func() {
			svc.RegisterKind(&fakeResolver{kind: p2pgroups.KindFolder, list: []p2pgroups.Resource{{ID: "docs", Name: "Documents"}}})
			g, err := svc.Assign(ctx, fam.ID, p2pgroups.ShareRef{Kind: p2pgroups.KindFolder, ID: "docs"})
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Shares).To(HaveLen(1))
			shares, err := svc.VisibleTo(ctx, "peer-anna")
			Expect(err).NotTo(HaveOccurred())
			Expect(shares).To(HaveLen(1))
			Expect(shares[0].Kind).To(Equal(p2pgroups.KindFolder))
		})

		It("drops a resource that was deleted from the view and from what peers see", func() {
			_, err := svc.Assign(ctx, fam.ID, p2pgroups.ShareRef{Kind: p2pgroups.KindRemote, ID: "r2"})
			Expect(err).NotTo(HaveOccurred())
			remotes.list = remotes.list[:1]
			g, err := svc.Get(ctx, fam.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Shares).To(BeEmpty())
			shares, err := svc.VisibleTo(ctx, "peer-anna")
			Expect(err).NotTo(HaveOccurred())
			Expect(shares).To(BeEmpty())
		})

		It("creates a group with shares and replaces them", func() {
			g, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Con share", Shares: []p2pgroups.ShareRef{{Kind: p2pgroups.KindRemote, ID: "r2"}}})
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Shares).To(HaveLen(1))
			next := []p2pgroups.ShareRef{{Kind: p2pgroups.KindFederation, ID: "llama"}}
			g, err = svc.Update(ctx, g.ID, p2pgroups.UpdateRequest{Shares: &next})
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Shares).To(ConsistOf(p2pgroups.Resource{Kind: p2pgroups.KindFederation, ID: "llama", Name: "llama"}))
		})
	})

	Describe("member visibility", func() {
		It("shows a member the resources of the groups it belongs to, once each", func() {
			fam, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Famiglia", Members: []string{"peer-anna", "peer-luca"},
				Shares: []p2pgroups.ShareRef{{Kind: p2pgroups.KindRemote, ID: "r1"}, {Kind: p2pgroups.KindFederation, ID: "llama"}}})
			Expect(err).NotTo(HaveOccurred())
			amici, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Amici", Members: []string{"peer-luca", "peer-zia"},
				Shares: []p2pgroups.ShareRef{{Kind: p2pgroups.KindRemote, ID: "r1"}, {Kind: p2pgroups.KindRemote, ID: "r2"}}})
			Expect(err).NotTo(HaveOccurred())

			anna, err := svc.VisibleTo(ctx, "peer-anna")
			Expect(err).NotTo(HaveOccurred())
			Expect(anna).To(HaveLen(2))
			Expect(anna[0].Kind).To(Equal(p2pgroups.KindFederation))
			Expect(anna[1].ID).To(Equal("r1"))
			Expect(anna[1].Groups).To(ConsistOf(p2pgroups.GroupRef{ID: fam.ID, Name: "Famiglia"}))

			luca, err := svc.VisibleTo(ctx, "peer-luca")
			Expect(err).NotTo(HaveOccurred())
			Expect(luca).To(HaveLen(3), "r1 once, though two groups give it")
			for _, v := range luca {
				if v.ID == "r1" {
					Expect(v.Groups).To(ConsistOf(p2pgroups.GroupRef{ID: fam.ID, Name: "Famiglia"}, p2pgroups.GroupRef{ID: amici.ID, Name: "Amici"}))
				}
			}

			zia, err := svc.VisibleTo(ctx, "peer-zia")
			Expect(err).NotTo(HaveOccurred())
			Expect(zia).To(HaveLen(2))
			for _, v := range zia {
				Expect(v.Kind).To(Equal(p2pgroups.KindRemote))
			}
		})

		It("shows nothing to a peer in no group, to an unknown one, or to one that was unpaired", func() {
			_, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Famiglia", Members: []string{"peer-anna"},
				Shares: []p2pgroups.ShareRef{{Kind: p2pgroups.KindRemote, ID: "r1"}}})
			Expect(err).NotTo(HaveOccurred())
			for _, p := range []string{"peer-luca", "stranger", ""} {
				v, err := svc.VisibleTo(ctx, p)
				Expect(err).NotTo(HaveOccurred())
				Expect(v).To(BeEmpty(), p)
			}
			peers = peers[1:]
			v, err := svc.VisibleTo(ctx, "peer-anna")
			Expect(err).NotTo(HaveOccurred())
			Expect(v).To(BeEmpty())
		})

		It("follows a change at once and stops with a deleted group", func() {
			g, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Famiglia", Members: []string{"peer-anna"}})
			Expect(err).NotTo(HaveOccurred())
			v, _ := svc.VisibleTo(ctx, "peer-anna")
			Expect(v).To(BeEmpty())
			_, err = svc.Assign(ctx, g.ID, p2pgroups.ShareRef{Kind: p2pgroups.KindRemote, ID: "r1"})
			Expect(err).NotTo(HaveOccurred())
			v, _ = svc.VisibleTo(ctx, "peer-anna")
			Expect(v).To(HaveLen(1))
			Expect(svc.Delete(ctx, g.ID)).To(Succeed())
			v, _ = svc.VisibleTo(ctx, "peer-anna")
			Expect(v).To(BeEmpty())
		})

		It("lists the groups of a local account", func() {
			g, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Famiglia", People: []string{"u1"}})
			Expect(err).NotTo(HaveOccurred())
			refs, err := svc.GroupsOfPerson(ctx, "u1")
			Expect(err).NotTo(HaveOccurred())
			Expect(refs).To(ConsistOf(p2pgroups.GroupRef{ID: g.ID, Name: "Famiglia"}))
			refs, err = svc.GroupsOfPerson(ctx, "u2")
			Expect(err).NotTo(HaveOccurred())
			Expect(refs).To(BeEmpty())
		})
	})
}

var _ = Describe("sharing groups", func() {
	Context("with the in-memory store", func() {
		contract(func() p2pgroups.Store {
			st, err := p2pgroups.NewJSONStore("")
			Expect(err).NotTo(HaveOccurred())
			return st
		})
	})
	Context("with the JSON file store", func() {
		contract(func() p2pgroups.Store {
			st, err := p2pgroups.NewJSONStore(GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			return st
		})
	})
	Context("with the GORM store", func() {
		contract(func() p2pgroups.Store {
			st, err := p2pgroups.NewGormStore(openSQLite())
			Expect(err).NotTo(HaveOccurred())
			return st
		})
	})

	It("keeps the groups in the JSON file across a restart", func() {
		dir := GinkgoT().TempDir()
		ctx := context.Background()
		st, err := p2pgroups.NewJSONStore(dir)
		Expect(err).NotTo(HaveOccurred())
		svc := p2pgroups.New(st, p2pgroups.Directory{})
		g, err := svc.Create(ctx, p2pgroups.CreateRequest{Name: "Famiglia", Members: []string{"p1"}})
		Expect(err).NotTo(HaveOccurred())

		st2, err := p2pgroups.NewJSONStore(dir)
		Expect(err).NotTo(HaveOccurred())
		got, err := p2pgroups.New(st2, p2pgroups.Directory{}).Get(ctx, g.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Name).To(Equal("Famiglia"))
		Expect(got.Members).To(ConsistOf(p2pgroups.MemberView{PeerID: "p1", Paired: true}))
	})
})
