package agents

import (
	"context"
	"errors"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
)

var _ = Describe("name collision detection", func() {
	It("only a collision on the name is a name taken", func() {
		for msg, want := range map[string]bool{
			"UNIQUE constraint failed: studio_agents.principal, studio_agents.name_key":                       true,
			`ERROR: duplicate key value violates unique constraint "idx_studio_agents_name" (SQLSTATE 23505)`: true,
			"UNIQUE constraint failed: studio_agents.id":                                                      false,
			`ERROR: duplicate key value violates unique constraint "studio_agents_pkey" (SQLSTATE 23505)`:     false,
			"database is locked": false,
		} {
			Expect(isNameTaken(errors.New(msg))).To(Equal(want), msg)
		}
	})
})

// A pause that arrives while an edit is being written must stay: the edit does
// not write the column at all.
var _ = Describe("an edit of an agent in the GORM store", func() {
	It("does not write the paused column", func() {
		db, err := auth.OpenSQLiteFile(filepath.Join(GinkgoT().TempDir(), "studio.db"))
		Expect(err).NotTo(HaveOccurred())
		s, err := NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		ctx := context.Background()
		a := Agent{ID: "a1", Principal: "alice", Name: "One", Model: "m"}
		Expect(s.Put(ctx, a)).To(Succeed())
		var updates []string
		Expect(db.Callback().Update().After("gorm:update").Register("spec:capture", func(tx *gorm.DB) {
			updates = append(updates, tx.Statement.SQL.String())
		})).To(Succeed())
		a.Description = "new"
		Expect(s.Put(ctx, a)).To(Succeed())
		Expect(updates).NotTo(BeEmpty())
		Expect(updates).NotTo(ContainElement(ContainSubstring("`paused`")))
	})
})
