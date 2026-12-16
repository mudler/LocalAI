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

var _ = Describe("Trash migration", func() {
	It("resumes a checkpoint after mixed-version and concurrent mutations", func() {
		ctx := context.Background()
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
		s := open()
		a := wstest.AdminActor
		for _, p := range []string{"/home/first", "/home/second", "/other/private", "/home/late"} {
			wstest.MustPut(s, a, p, "")
		}
		for _, p := range []string{"/home/first", "/home/second", "/other/private"} {
			Expect(s.Delete(ctx, a, p)).To(Succeed())
		}
		original, err := s.TrashEntries(ctx, a, "/home", 0, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(original).To(HaveLen(2))
		// Strip derived state, then simulate a legacy writer that advanced the
		// revision without touching the checkpoint (history gaps are legal).
		for _, q := range []string{`DELETE FROM studio_ws_trash`, `UPDATE studio_ws_meta SET value='0' WHERE key='trash_rev'`, `WITH RECURSIVE n(i) AS (VALUES(8) UNION ALL SELECT i+1 FROM n WHERE i<1100) INSERT INTO studio_ws_changesets(rev,actor,title,kind,created_at) SELECT i,'old','Edit','user',i FROM n`, `INSERT INTO studio_ws_journal(rev,node_id,op,new_path) SELECT rev, (SELECT id FROM studio_ws_nodes WHERE name='late'),'write','/home/late' FROM studio_ws_changesets WHERE rev BETWEEN 8 AND 1100`, `UPDATE studio_ws_meta SET value='1100' WHERE key='rev'`} {
			_, err := raw.Exec(q)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(s.trashBatch(ctx, original[1].Rev)).To(BeFalse())
		// Model a paused worker while mutations commit at a later watermark.
		Expect(s.trashRepair.CompareAndSwap(false, true)).To(BeTrue())
		_, err = s.TrashCount(ctx, a, "/home")
		Expect(err).To(MatchError(workspace.ErrTrashIndexNotReady))
		_, _, err = s.Undo(ctx, a, original[1].Rev, workspace.UndoOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Delete(ctx, a, "/home/late")).To(Succeed())
		_, err = s.TrashEntries(ctx, a, "/home", 0, 10)
		Expect(err).To(MatchError(workspace.ErrTrashIndexNotReady))
		Expect(s.Close()).To(Succeed())
		s = open()
		Eventually(func() (int64, error) { return s.TrashCount(ctx, a, "/home") }).Should(Equal(int64(2)))
		page, err := s.TrashEntries(ctx, a, "/home", 0, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(HaveLen(1))
		Expect(page[0].Ops[0].OldPath).To(Equal("/home/late"))
		Expect(s.TrashEntries(ctx, a, "/home", page[0].Rev, 1)).To(Equal(original[:1]))
		Expect(s.TrashCount(ctx, a, "/other")).To(Equal(int64(1)))
		// Compare a second build from scratch, including cursor and metadata.
		all, err := s.TrashEntries(ctx, a, "/home", 0, 10)
		Expect(err).NotTo(HaveOccurred())
		_, err = raw.Exec(`DELETE FROM studio_ws_trash`)
		Expect(err).NotTo(HaveOccurred())
		_, err = raw.Exec(`UPDATE studio_ws_meta SET value='0' WHERE key='trash_rev'`)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.trashBatch(ctx, 2000)).To(BeTrue())
		Expect(s.TrashEntries(ctx, a, "/home", 0, 10)).To(Equal(all))
	})
	It("repairs an old writer after head and purges with foreign keys disabled", func() {
		ctx := context.Background()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "ws.db")+"?_foreign_keys=off", &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		raw, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(raw.Close)
		var enabled int
		Expect(raw.QueryRow(`PRAGMA foreign_keys`).Scan(&enabled)).To(Succeed())
		Expect(enabled).To(BeZero())
		blobs, err := blob.NewFS(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		s, err := New(db, blobs, Options{Admin: wstest.Admin})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(s.Close)
		a := wstest.AdminActor
		wstest.MustPut(s, a, "/old", "")
		wstest.MustPut(s, a, "/new", "")
		Expect(s.Delete(ctx, a, "/new")).To(Succeed())
		page, err := s.TrashEntries(ctx, a, "/", 0, 1)
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Purge(ctx, a, "/", []int64{page[0].Rev}, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.TrashCount(ctx, a, "/")).To(BeZero())
		w, err := s.beginWrite(ctx, a, "Delete /old", workspace.ChangeUser)
		Expect(err).NotTo(HaveOccurred())
		defer w.rollback()
		Expect(w.delete("/old")).To(Succeed())
		_, err = w.tx.ExecContext(ctx, `UPDATE studio_ws_meta SET value=? WHERE key='rev'`, fmt.Sprint(w.rev))
		Expect(err).NotTo(HaveOccurred())
		Expect(w.tx.Commit()).To(Succeed())
		_, err = s.TrashCount(ctx, a, "/")
		Expect(err).To(MatchError(workspace.ErrTrashIndexNotReady))
		Eventually(func() (int64, error) { return s.TrashCount(ctx, a, "/") }, 5*time.Second).Should(Equal(int64(1)))
		page, err = s.TrashEntries(ctx, a, "/", 0, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(page[0].Ops[0].OldPath).To(Equal("/old"))
	})

	It("reads committed Trash before the PostgreSQL writer releases the lock", func() {
		s, b, _, _ := sharedPG()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		a := wstest.AdminActor
		wstest.MustPut(s, a, "/committed", "")
		wstest.MustPut(s, a, "/pending", "")
		Expect(s.Delete(ctx, a, "/committed")).To(Succeed())
		w, err := s.beginWrite(ctx, a, "pending", workspace.ChangeUser)
		Expect(err).NotTo(HaveOccurred())
		defer w.rollback()
		Expect(w.delete("/pending")).To(Succeed())
		Expect(maintainTrash(ctx, w.tx, w.rev)).To(Succeed())
		Expect(b.TrashCount(ctx, a, "/")).To(Equal(int64(1)))
		page, err := b.TrashEntries(ctx, a, "/", 0, 5)
		Expect(err).NotTo(HaveOccurred())
		Expect(page).To(HaveLen(1))
		Expect(page[0].Ops[0].OldPath).To(Equal("/committed"))
		done := make(chan error, 1)
		go func() { _, err := b.Purge(ctx, a, "/", []int64{page[0].Rev}, false); done <- err }()
		waitSharedLock(s.db.DB)
		w.rollback()
		Expect(<-done).To(Succeed())
	})
})
