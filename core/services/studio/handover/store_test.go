package handover_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/handover/handovertest"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

func TestHandover(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Handover Suite")
}

func openSQLiteFile(path string) *gorm.DB {
	db, err := sqlitedb.Open("file:"+path+"?_busy_timeout=5000&_txlock=immediate", &gorm.Config{})
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

var _ = Describe("Handover stores", func() {
	Describe("JSON in memory", func() {
		handovertest.RunStoreSuite(func() handover.Store {
			s, err := handover.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			return s
		})
	})

	Describe("JSON on disk", func() {
		handovertest.RunStoreSuite(func() handover.Store {
			s, err := handover.NewJSON(GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			return s
		})

		It("reads back what it wrote after a restart", func() {
			ctx := GinkgoT().Context()
			dir := GinkgoT().TempDir()
			s, err := handover.NewJSON(dir)
			Expect(err).NotTo(HaveOccurred())
			j := handover.Job{ID: "a", Owner: "u1", ParentChat: "p1", State: handover.StateRunning,
				Task: "build it", Created: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
			Expect(s.Add(ctx, j, 4)).To(Succeed())
			Expect(filepath.Join(dir, "handovers.json")).To(BeAnExistingFile())

			again, err := handover.NewJSON(dir)
			Expect(err).NotTo(HaveOccurred())
			got, err := again.Get(ctx, "a")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(j))
		})

		It("starts empty from a file that holds null", func() {
			ctx := GinkgoT().Context()
			dir := GinkgoT().TempDir()
			Expect(os.WriteFile(filepath.Join(dir, "handovers.json"), []byte("null"), 0o600)).To(Succeed())
			s, err := handover.NewJSON(dir)
			Expect(err).NotTo(HaveOccurred())
			j := handover.Job{ID: "a", Owner: "u1", ParentChat: "p1", State: handover.StateRunning,
				Created: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
			Expect(s.Add(ctx, j, 4)).To(Succeed())
			got, err := s.Get(ctx, "a")
			Expect(err).NotTo(HaveOccurred())
			Expect(got.ID).To(Equal("a"))
		})

		It("refuses a file it cannot read", func() {
			dir := GinkgoT().TempDir()
			Expect(os.WriteFile(filepath.Join(dir, "handovers.json"), []byte("{"), 0o600)).To(Succeed())
			_, err := handover.NewJSON(dir)
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("JSON on disk with a record that cannot be read", func() {
		handovertest.RunUnreadableSuite(func(good handover.Job) handover.Store {
			ctx := GinkgoT().Context()
			dir := GinkgoT().TempDir()
			s, err := handover.NewJSON(dir)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Add(ctx, good, 4)).To(Succeed())
			path := filepath.Join(dir, "handovers.json")
			raw, err := os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			var all map[string]json.RawMessage
			Expect(json.Unmarshal(raw, &all)).To(Succeed())
			all["b"] = json.RawMessage(`"not a job"`)
			raw, err = json.Marshal(all)
			Expect(err).NotTo(HaveOccurred())
			Expect(os.WriteFile(path, raw, 0o600)).To(Succeed())
			again, err := handover.NewJSON(dir)
			Expect(err).NotTo(HaveOccurred())
			return again
		})
	})

	Describe("GORM on SQLite with a record that cannot be read", func() {
		handovertest.RunUnreadableSuite(func(good handover.Job) handover.Store {
			db := openSQLiteFile(filepath.Join(GinkgoT().TempDir(), "h.db"))
			s, err := handover.NewGORM(db)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Add(GinkgoT().Context(), good, 4)).To(Succeed())
			bad := handovertest.BrokenJob()
			Expect(db.Exec("INSERT INTO studio_handovers (id, owner, parent_chat, worker_chat, binding, chat, open, created, data, rev) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)",
				bad.ID, bad.Owner, bad.ParentChat, bad.WorkerChat, bad.Route.Binding, bad.Route.Chat, true, bad.Created, "not json").Error).To(Succeed())
			return s
		})
	})

	Describe("GORM on SQLite", func() {
		handovertest.RunStoreSuite(func() handover.Store {
			s, err := handover.NewGORM(openSQLiteFile(filepath.Join(GinkgoT().TempDir(), "h.db")))
			Expect(err).NotTo(HaveOccurred())
			return s
		})
	})

	// The PostgreSQL run needs a database that tests may wipe. Set
	// LOCALAI_TEST_POSTGRES_URL to enable it.
	Describe("GORM on PostgreSQL", func() {
		url := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
		if url == "" {
			It("needs LOCALAI_TEST_POSTGRES_URL", func() {
				Skip("LOCALAI_TEST_POSTGRES_URL is not set")
			})
			return
		}
		handovertest.RunStoreSuite(func() handover.Store {
			db, err := gorm.Open(postgres.Open(url), &gorm.Config{})
			Expect(err).NotTo(HaveOccurred())
			sqlDB, _ := db.DB()
			DeferCleanup(func() { _ = sqlDB.Close() })
			s, err := handover.NewGORM(db)
			Expect(err).NotTo(HaveOccurred())
			for _, tbl := range []string{"studio_handovers", "studio_handover_owners"} {
				Expect(db.Exec("DELETE FROM " + tbl).Error).To(Succeed())
			}
			return s
		})
	})
})
