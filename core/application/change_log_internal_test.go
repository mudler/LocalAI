package application

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/testutil"
)

var _ = Describe("Change log wiring", func() {
	It("keeps the changes of a single server over a restart and closes what was interrupted", func() {
		dir := GinkgoT().TempDir()
		start := func() *Application {
			a := runApp(context.Background(), dir, "")
			a.startChangeLog()
			DeferCleanup(a.stopChangeLog)
			return a
		}
		a := start()
		Expect(filepath.Join(dir, changeLogDBFile)).To(BeAnExistingFile())
		Expect(a.galleryService.RecordChange(galleryop.Change{Kind: galleryop.ChangeModel, Action: galleryop.ActionRemove, Element: "piper"},
			func() error { return nil })).To(Succeed())
		a.galleryService.StartChange(galleryop.Change{JobID: "cut", Kind: galleryop.ChangeModel, Action: galleryop.ActionInstall, Element: "qwen"})
		a.stopChangeLog()
		a.stopChangeLog()

		recs := galleryop.NewOpCache(start().galleryService).History()
		Expect(recs).To(HaveLen(2))
		Expect(recs[0].Name).To(Equal("qwen"))
		Expect(recs[0].ErrorKey).To(Equal(distributed.ChangeKeyInterrupted))
		Expect(recs[1].Name).To(Equal("piper"))
	})

	It("leaves the running changes of the other frontends alone in a cluster", func() {
		db := testutil.SetupTestDB()
		store, err := distributed.NewChangeLogStore(db)
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Add(distributed.ChangeRecord{ID: "x", JobID: "peer", Kind: "model", Action: "install", State: distributed.ChangeRunning})).To(Succeed())
		a := runApp(context.Background(), "", "frontend-b")
		a.distributed = &DistributedServices{DistStores: &distributed.Stores{Changes: store}}
		a.startChangeLog()
		a.stopChangeLog()
		recs, err := store.Finished()
		Expect(err).NotTo(HaveOccurred())
		Expect(recs).To(BeEmpty())
	})

	It("does without a store when there is nowhere to keep it", func() {
		a := runApp(context.Background(), "", "")
		a.startChangeLog()
		Expect(galleryop.NewOpCache(a.galleryService).History()).To(BeEmpty())
		a.stopChangeLog()
		_, err := os.Stat(changeLogDBFile)
		Expect(os.IsNotExist(err)).To(BeTrue())
	})
})
