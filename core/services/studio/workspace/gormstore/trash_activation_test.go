// SPDX-License-Identifier: MIT
package gormstore

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/wstest"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

var _ = Describe("SQL Trash activation", func() {
	It("keeps an upgrade closed across overlap and restarts until confirmed", func() {
		ctx := context.Background()
		a := wstest.AdminActor
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "ws.db"), &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		raw, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(raw.Close)
		blobs, err := blob.NewFS(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		open := func() *Workspace {
			s, err := New(db, blobs, Options{Admin: wstest.Admin})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(s.Close)
			return s
		}
		exec := func(q string) { _, err := raw.Exec(q); Expect(err).NotTo(HaveOccurred()) }
		s := open()
		Expect(s.TrashCount(ctx, a, "/")).To(BeZero())
		wstest.MustPut(s, a, "/home/first", "")
		wstest.MustPut(s, a, "/home/old", "")
		Expect(s.Delete(ctx, a, "/home/first")).To(Succeed())
		Expect(s.Close()).To(Succeed())
		exec(`DROP TABLE studio_ws_trash`)
		exec(`DROP TRIGGER IF EXISTS studio_ws_trash_forget`)
		exec(`DELETE FROM studio_ws_meta WHERE key IN ('trash_rev','trash_enabled')`)
		s = open()
		atHead := func() {
			Eventually(func() (bool, error) {
				var eq bool
				err := raw.QueryRow(`SELECT (SELECT value FROM studio_ws_meta WHERE key='rev')=(SELECT value FROM studio_ws_meta WHERE key='trash_rev')`).Scan(&eq)
				return eq, err
			}, 5*time.Second).Should(BeTrue())
		}
		closed := func() {
			_, err := s.TrashCount(ctx, a, "/home")
			Expect(err).To(MatchError(workspace.ErrTrashIndexNotReady))
			_, err = s.TrashEntries(ctx, a, "/home", 0, 10)
			Expect(err).To(MatchError(workspace.ErrTrashIndexNotReady))
		}
		atHead()
		closed()
		Expect(s.History(ctx, a, workspace.HistoryQuery{Path: "/home"})).NotTo(BeEmpty())
		_, err = s.Stat(ctx, a, "/home/old")
		Expect(err).NotTo(HaveOccurred())
		w, err := s.beginWrite(ctx, a, "Delete /home/old", workspace.ChangeUser)
		Expect(err).NotTo(HaveOccurred())
		defer w.rollback()
		Expect(w.delete("/home/old")).To(Succeed())
		_, err = w.tx.ExecContext(ctx, `UPDATE studio_ws_meta SET value=? WHERE key='rev'`, fmt.Sprint(w.rev))
		Expect(err).NotTo(HaveOccurred())
		Expect(w.tx.Commit()).To(Succeed())
		closed()
		Expect(s.Close()).To(Succeed())
		s = open()
		atHead()
		closed()
		exec(`UPDATE studio_ws_meta SET value='1' WHERE key='trash_enabled'`)
		Expect(s.TrashCount(ctx, a, "/home")).To(Equal(int64(2)))
		Expect(s.Close()).To(Succeed())
		s = open()
		Expect(s.TrashEntries(ctx, a, "/home", 0, 10)).To(HaveLen(2))
		exec(`UPDATE studio_ws_meta SET value='0' WHERE key='trash_enabled'`)
		closed()
		Expect(s.Close()).To(Succeed())
		s = open()
		closed()
		Expect(s.History(ctx, a, workspace.HistoryQuery{Path: "/home"})).NotTo(BeEmpty())
	})
})
