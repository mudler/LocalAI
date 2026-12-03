package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store/storetest"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

func TestStore(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workflow stores")
}

func openSQLite(path string) *gorm.DB {
	db, err := sqlitedb.Open("file:"+path+"?_busy_timeout=5000&_txlock=immediate", &gorm.Config{})
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

var _ = Describe("Workflow stores", func() {
	Describe("JSON in memory", func() {
		storetest.RunStoreSuite(func() store.Store {
			s, err := store.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			return s
		})
	})

	Describe("JSON on disk", func() {
		storetest.RunStoreSuite(func() store.Store {
			s, err := store.NewJSON(GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			return s
		})
	})

	Describe("GORM on SQLite", func() {
		storetest.RunStoreSuite(func() store.Store {
			s, err := store.NewGORM(openSQLite(filepath.Join(GinkgoT().TempDir(), "w.db")))
			Expect(err).NotTo(HaveOccurred())
			return s
		})
	})

	// The PostgreSQL run needs a database that tests may wipe. Set
	// LOCALAI_TEST_POSTGRES_URL to enable it. Without it, one spec skips.
	Describe("GORM on PostgreSQL", func() {
		url := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
		if url == "" {
			It("needs LOCALAI_TEST_POSTGRES_URL", func() {
				Skip("LOCALAI_TEST_POSTGRES_URL is not set")
			})
			return
		}
		storetest.RunStoreSuite(func() store.Store {
			db, err := gorm.Open(postgres.Open(url), &gorm.Config{})
			Expect(err).NotTo(HaveOccurred())
			sqlDB, _ := db.DB()
			DeferCleanup(func() { _ = sqlDB.Close() })
			s, err := store.NewGORM(db)
			Expect(err).NotTo(HaveOccurred())
			for _, tbl := range []string{"studio_workflow_approvals", "studio_workflow_events", "studio_workflow_steps",
				"studio_workflow_runs", "studio_workflow_versions", "studio_workflows"} {
				Expect(db.Exec("DELETE FROM " + tbl).Error).To(Succeed())
			}
			return s
		}, storetest.WithResolution(time.Microsecond))
	})

	It("keeps the JSON store across a reopen", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		s, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		_, err = s.SaveWorkflow(ctx, workflows.Workflow{ID: "w1", Owner: "u1", Name: "Mail"})
		Expect(err).NotTo(HaveOccurred())
		Expect(s.SetEnabled(ctx, "w1", true)).To(Succeed())
		Expect(s.CreateRun(ctx, workflows.Run{ID: "r1", WorkflowID: "w1", Status: workflows.StatusWaiting})).To(Succeed())
		e, err := s.AppendEvent(ctx, workflows.RunEvent{RunID: "r1", Type: "x"})
		Expect(err).NotTo(HaveOccurred())

		again, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		w, err := again.GetWorkflow(ctx, "w1")
		Expect(err).NotTo(HaveOccurred())
		Expect(w.Enabled).To(BeTrue())
		Expect(w.Version).To(Equal(1))
		runs, _ := again.RunsWithStatus(ctx, workflows.StatusWaiting)
		Expect(runs).To(HaveLen(1))
		next, err := again.AppendEvent(ctx, workflows.RunEvent{RunID: "r1", Type: "y"})
		Expect(err).NotTo(HaveOccurred())
		Expect(next.Seq).To(BeNumerically(">", e.Seq), "the seq goes on after a reopen")
	})

	It("refuses a broken JSON file", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "workflows.json"), []byte("{"), 0o600)).To(Succeed())
		_, err := store.NewJSON(dir)
		Expect(err).To(HaveOccurred())
	})

	It("refuses a nil database", func() {
		_, err := store.NewGORM(nil)
		Expect(err).To(HaveOccurred())
	})
})
