// SPDX-License-Identifier: MIT
package delegations_test

import (
	"context"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
)

var _ = Describe("granted places", func() {
	ctx := context.Background()
	stores := map[string]func() delegations.Store{
		"file": func() delegations.Store {
			s, err := delegations.NewFileStore(filepath.Join(GinkgoT().TempDir(), "d.json"))
			Expect(err).NotTo(HaveOccurred())
			return s
		},
		"database": func() delegations.Store {
			db, err := auth.InitDB(":memory:")
			Expect(err).NotTo(HaveOccurred())
			s, err := delegations.NewGormStore(db)
			Expect(err).NotTo(HaveOccurred())
			return s
		},
	}
	add := func(list []delegations.Connection) ([]delegations.Connection, error) {
		return append(list, delegations.Connection{Binding: "b2", Places: []delegations.GrantedPlace{{Chat: "C9", Label: "Ops", Answer: delegations.AnswerEveryone}}}), nil
	}
	clear := func([]delegations.Connection) ([]delegations.Connection, error) { return nil, nil }

	for name, open := range stores {
		It("are kept through every other write, apart from the connections ("+name+")", func() {
			s := open()
			now := time.Now()
			d, err := s.ChangePlaces(ctx, "u1", "notes", now, add)
			Expect(err).NotTo(HaveOccurred())
			Expect(d.ID).NotTo(BeEmpty())
			Expect(d.Connections()).To(BeEmpty())
			Expect(d.InboxAllowed()).To(BeFalse())

			_, err = s.Put(ctx, "u1", "notes", "b1", "m", now.Add(time.Second))
			Expect(err).NotTo(HaveOccurred())
			_, err = s.SetAgents(ctx, "u1", "notes", nil, now.Add(2*time.Second), delegations.AllowInbox(),
				delegations.WithConnections([]delegations.Connection{{Binding: "b1", Channels: []string{"C1"}}}))
			Expect(err).NotTo(HaveOccurred())
			got, _, err := s.ByID(ctx, d.ID)
			Expect(err).NotTo(HaveOccurred())
			nonce := d.Places()[0].Places[0].Nonce
			Expect(nonce).NotTo(BeEmpty())
			Expect(got.Places()).To(Equal([]delegations.Connection{{Binding: "b2", Places: []delegations.GrantedPlace{{Chat: "C9", Label: "Ops", Answer: delegations.AnswerEveryone, Nonce: nonce}}}}))
			Expect(got.Connections()).To(HaveLen(1))
			Expect(got.InboxAllowed()).To(BeTrue())

			_, err = s.ChangePlaces(ctx, "u1", "notes", now.Add(3*time.Second), clear)
			Expect(err).NotTo(HaveOccurred())
			got, _, err = s.ByID(ctx, d.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Places()).To(BeEmpty())
			Expect(got.Connections()).To(Equal([]delegations.Connection{{Binding: "b1", Channels: []string{"C1"}}}))
			Expect(got.InboxAllowed()).To(BeTrue())
			Expect(got.Model).To(Equal("m"))
		})

		It("make no delegation when there is nothing to add ("+name+")", func() {
			s := open()
			_, err := s.ChangePlaces(ctx, "u1", "notes", time.Now(), clear)
			Expect(err).NotTo(HaveOccurred())
			_, ok, err := s.Get(ctx, "u1", "notes")
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())
		})
	}

	for name, open := range stores {
		It("keep the last delivery of each granted place only ("+name+")", func() {
			s := open()
			now := time.Now().UTC().Truncate(time.Second)
			d, err := s.ChangePlaces(ctx, "u1", "notes", now, add)
			Expect(err).NotTo(HaveOccurred())
			_, dest := d.PlaceSelectors("b2", d.Places()[0].Places[0])

			Expect(s.RecordDelivery(ctx, "u1", "notes", dest, delegations.Delivery{At: now, Reason: "failed", Error: strings.Repeat("é", 2000)})).To(Succeed())
			Expect(s.RecordDelivery(ctx, "u1", "notes", "nothing", delegations.Delivery{At: now, OK: true})).To(Succeed())
			Expect(s.RecordDelivery(ctx, "u2", "notes", dest, delegations.Delivery{At: now, OK: true})).To(Succeed())
			got, err := s.Deliveries(ctx, "u1", "notes")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(1))
			Expect(utf8.RuneCountInString(got[dest].Error)).To(Equal(delegations.MaxDeliveryError))
			Expect(s.Deliveries(ctx, "u2", "notes")).To(BeEmpty())

			Expect(s.RecordDelivery(ctx, "u1", "notes", dest, delegations.Delivery{At: now.Add(time.Minute), OK: true})).To(Succeed())
			got, err = s.Deliveries(ctx, "u1", "notes")
			Expect(err).NotTo(HaveOccurred())
			Expect(got[dest].OK).To(BeTrue())
			Expect(got[dest].Error).To(BeEmpty())
			Expect(got[dest].At).To(BeTemporally("==", now.Add(time.Minute)))

			// Gone with the place, and with the delegation.
			_, err = s.ChangePlaces(ctx, "u1", "notes", now.Add(time.Second), clear)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Deliveries(ctx, "u1", "notes")).To(BeEmpty())
			for _, remove := range []func() error{
				func() error { return s.Delete(ctx, "u1", "notes") },
				func() error { return s.DeleteAddon(ctx, "notes") },
			} {
				d, err = s.ChangePlaces(ctx, "u1", "notes", now, add)
				Expect(err).NotTo(HaveOccurred())
				_, dest = d.PlaceSelectors("b2", d.Places()[0].Places[0])
				Expect(s.RecordDelivery(ctx, "u1", "notes", dest, delegations.Delivery{At: now, OK: true})).To(Succeed())
				Expect(remove()).To(Succeed())
				Expect(s.Deliveries(ctx, "u1", "notes")).To(BeEmpty())
			}
		})
	}

	It("tries the first write of a delegation again when another made the row", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		s, err := delegations.NewGormStore(db)
		Expect(err).NotTo(HaveOccurred())
		lose := 1
		Expect(db.Callback().Create().Before("gorm:create").Register("test:lose", func(tx *gorm.DB) {
			if lose > 0 && tx.Statement.Table == "addon_delegations" {
				lose--
				_ = tx.AddError(gorm.ErrDuplicatedKey)
			}
		})).To(Succeed())
		d, err := s.ChangePlaces(ctx, "u1", "notes", time.Now(), add)
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()).To(HaveLen(1))
		Expect(lose).To(BeZero())
	})

	It("names a place apart from its connection, and apart for each delegation", func() {
		a, b := delegations.Delegation{ID: "dlg_a"}, delegations.Delegation{ID: "dlg_b"}
		place := delegations.GrantedPlace{Chat: "C1", Nonce: "n1"}
		c1, d1 := a.PlaceSelectors("b1", place)
		c2, d2 := b.PlaceSelectors("b1", place)
		Expect(c1).To(HaveLen(32))
		Expect(c1).NotTo(Equal(c2))
		Expect(d1).NotTo(Equal(d2))
	})
})
