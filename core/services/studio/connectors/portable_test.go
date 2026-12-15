// SPDX-License-Identifier: MIT
package connectors_test

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("portable bindings", func() {
	DescribeTable("keeps a staged batch invisible through a restart and publishes it only once", func(sql bool) {
		dir := GinkgoT().TempDir()
		open := func() connectors.Store {
			if sql {
				return expectStore(connectors.NewGORM(openSQLite(filepath.Join(dir, "store.db"))))
			}
			return expectStore(connectors.NewJSON(dir))
		}
		ctx := context.Background()
		s := open()
		one := connectors.Binding{ID: "first", Owner: "user", AgentID: "agent", Token: []byte("sealed"), Enabled: true}
		batch := []connectors.RestoredBinding{{Binding: one, Offset: 53}}
		Expect(s.StageRestore(ctx, "restore", batch)).To(Succeed())
		s = open()
		Expect(s.AllBindings(ctx)).To(BeEmpty())
		pending, ok, err := s.PendingRestore(ctx, "restore")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(pending).To(Equal(batch))
		Expect(s.PublishRestore(ctx, "restore")).To(Succeed())
		Expect(s.PublishRestore(ctx, "restore")).To(Succeed())
		one.AddonID = "chat"
		Expect(s.PutBinding(ctx, one)).To(Succeed())
		snapshot, err := s.SnapshotBindings(ctx, []string{"chat"})
		Expect(err).NotTo(HaveOccurred())
		Expect(snapshot).To(ConsistOf(connectors.RestoredBinding{Binding: one, Offset: 53}))
		Expect(s.EnabledBindings(ctx)).To(ConsistOf(one))
		offset, found, err := s.Offset(ctx, "first")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(offset).To(Equal(int64(53)))
		pending, ok, err = open().PendingRestore(ctx, "restore")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(pending).To(BeEmpty())
		Expect(s.StageRestore(ctx, "collision", []connectors.RestoredBinding{{Binding: connectors.Binding{ID: "second"}}, {Binding: one}})).To(Succeed())
		Expect(s.PublishRestore(ctx, "collision")).To(HaveOccurred())
		Expect(s.AllBindings(ctx)).To(ConsistOf(one))
	}, Entry("JSON", false), Entry("SQLite", true))
})

func expectStore(s connectors.Store, err error) connectors.Store {
	Expect(err).NotTo(HaveOccurred())
	return s
}
