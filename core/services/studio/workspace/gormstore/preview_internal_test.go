// SPDX-License-Identifier: MIT
package gormstore

import (
	"context"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	ws "github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/wstest"
)

var _ = Describe("Trash preview", func() {
	ctx := context.Background()
	admin := wstest.AdminActor
	It("reads committed metadata while a PostgreSQL writer holds the revision lock; purge waits and rechecks", func() {
		a, b, _, _ := sharedPG()
		wstest.MustPut(a, admin, "/file", "old")
		Expect(a.Delete(ctx, admin, "/file")).To(Succeed())
		var rev int64
		Expect(a.db.QueryRowContext(ctx, `SELECT rev FROM studio_ws_nodes WHERE name='file'`).Scan(&rev)).To(Succeed())
		lock, err := a.db.BeginTx(ctx)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = lock.Rollback() }()
		var pid int
		Expect(lock.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid)).To(Succeed())
		_, err = lock.ExecContext(ctx, `UPDATE studio_ws_meta SET value=value WHERE key='rev'`)
		Expect(err).NotTo(HaveOccurred())
		_, err = lock.ExecContext(ctx, `UPDATE studio_ws_nodes SET size=9 WHERE name='file'`)
		Expect(err).NotTo(HaveOccurred())
		read, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		selected, err := b.Purge(read, admin, "/", []int64{rev}, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(selected.Bytes).To(Equal(int64(3)))
		all, err := b.PurgeAll(read, admin, "/", true)
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(Equal(selected))
		type outcome struct {
			r   ws.PurgeResult
			err error
		}
		done := make(chan outcome, 1)
		go func() { r, err := b.PurgeAll(ctx, admin, "/", false); done <- outcome{r, err} }()
		Eventually(func() (bool, error) {
			var waiting bool
			err := a.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)) AND query LIKE '%UPDATE studio_ws_meta%')`, pid).Scan(&waiting)
			return waiting, err
		}, 5*time.Second).Should(BeTrue())
		Expect(lock.Commit()).To(Succeed())
		var got outcome
		Eventually(done, 5*time.Second).Should(Receive(&got))
		Expect(got.err).NotTo(HaveOccurred())
		Expect(got.r.Bytes).To(Equal(int64(9)))
	})
	for _, engine := range []string{"SQLite", "PostgreSQL"} {
		It("matches a real purge on "+engine, func() {
			var s *Workspace
			if engine == "PostgreSQL" {
				s, _, _, _ = sharedPG()
			} else {
				db, err := auth.OpenSQLiteFile(filepath.Join(GinkgoT().TempDir(), "ws.db"))
				Expect(err).NotTo(HaveOccurred())
				fs, err := blob.NewFS(GinkgoT().TempDir())
				Expect(err).NotTo(HaveOccurred())
				s, err = New(db, fs, Options{Admin: wstest.Admin})
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(s.db.Close)
				DeferCleanup(s.Close)
			}
			for path, body := range map[string]string{"/home/d/zero": "", "/home/d/sub/data": "abc", "/other/secret": "private"} {
				wstest.MustPut(s, admin, path, body)
			}
			home, err := lookupPath(ctx, s.db, "/home")
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Grant(ctx, admin, "team", "/home", ws.ModeWrite)).To(Succeed())
			actor := ws.Actor{Principal: "user", Groups: []string{"team"}}.Fenced(ws.FenceRoot{Node: home.id, Mode: ws.ModeWrite})
			Expect(s.Delete(ctx, admin, "/home/d/zero")).To(Succeed())
			removeBoth := func() int64 {
				GinkgoHelper()
				t, err := s.Begin(ctx, admin, "delete both")
				Expect(err).NotTo(HaveOccurred())
				defer func() { _ = t.Rollback() }()
				Expect(t.Delete(ctx, "/home/d")).To(Succeed())
				Expect(t.Delete(ctx, "/other/secret")).To(Succeed())
				cs, err := t.Commit()
				Expect(err).NotTo(HaveOccurred())
				return cs.Rev
			}
			first := removeBoth()
			_, conflicts, err := s.Undo(ctx, admin, first, ws.UndoOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(conflicts).To(BeEmpty())
			rev := removeBoth()
			stale, err := s.Purge(ctx, admin, "/", []int64{first}, true)
			Expect(err).NotTo(HaveOccurred())
			Expect(stale.ByRev).To(BeEmpty())
			readOnly := actor.Fenced(ws.FenceRoot{Node: home.id, Mode: ws.ModeRead})
			denied, err := s.PurgeAll(ctx, readOnly, "/", true)
			Expect(err).NotTo(HaveOccurred())
			Expect(denied.ByRev).To(BeEmpty())
			sel, err := s.Purge(ctx, actor, "/home", []int64{rev, rev}, true)
			Expect(err).NotTo(HaveOccurred())
			all, err := s.PurgeAll(ctx, actor, "/", true)
			Expect(err).NotTo(HaveOccurred())
			Expect(sel).To(Equal(all))
			Expect(all.PurgeCount).To(Equal(ws.PurgeCount{Files: 2, Dirs: 2, Bytes: 3}))
			Expect(all.ByRev).To(HaveLen(2))
			actual, err := s.Purge(ctx, actor, "/home", []int64{rev}, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(actual).To(Equal(sel))
			empty, err := s.PurgeAll(ctx, actor, "/", true)
			Expect(err).NotTo(HaveOccurred())
			Expect(empty.ByRev).To(BeEmpty())
		})
	}
})
