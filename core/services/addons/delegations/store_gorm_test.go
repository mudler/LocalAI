//go:build auth

// SPDX-License-Identifier: MIT
package delegations_test

import (
	"context"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("database store", func() {
	registerStoreContract(func() delegations.Store {
		db, err := auth.InitDB(":memory:")
		Expect(err).ToNot(HaveOccurred())
		s, err := delegations.NewGormStore(db)
		Expect(err).ToNot(HaveOccurred())
		return s
	})

	// The add-on owner and the frontends share the database: a choice made
	// through one frontend is read where the add-on runs.
	It("is read through a second process", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).ToNot(HaveOccurred())
		a, _ := delegations.NewGormStore(db)
		b, _ := delegations.NewGormStore(db)
		d, err := a.Put(context.Background(), "u1", "notes", "b1", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		got, ok, err := b.ByID(context.Background(), d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got.Binding).To(Equal("b1"))
	})
})
