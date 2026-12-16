// SPDX-License-Identifier: MIT
package gormstore

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/wstest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// LOCALAI_TRASH_SCALE=1 and LOCALAI_TEST_POSTGRES_URL opt into the reference
// fixture. Seed authoritative tables rather than timing mock index rows.
var _ = Describe("Trash reference fixture", func() {
	It("measures count and first page idle and during commits", func() {
		if os.Getenv("LOCALAI_TRASH_SCALE") != "1" {
			Skip("set LOCALAI_TRASH_SCALE=1")
		}
		s, b, _, _ := sharedPG()
		ctx := context.Background()
		a := workspace.Actor{Principal: "alice"}
		for _, q := range []string{
			`INSERT INTO studio_ws_changesets(rev,actor,title,kind,created_at) SELECT i,'seed','Delete','user',i FROM generate_series(1,101000) i`,
			`INSERT INTO studio_ws_nodes(id,parent_id,name,name_fold,kind,version,rev,deleted) VALUES(2,1,'users','users','dir',1,1,0),(3,2,'alice','alice','dir',1,1,0),(4,1,'other','other','file',1,100000,0),(5,3,'folder','folder','dir',1,101000,1)`,
			`INSERT INTO studio_ws_nodes(id,parent_id,name,name_fold,kind,version,rev,deleted) SELECT i+10,3,'f'||i,'f'||i,'file',1,i+100000,1 FROM generate_series(1,999) i`,
			`INSERT INTO studio_ws_nodes(id,parent_id,name,name_fold,kind,version,rev,deleted) SELECT i+2000,5,'n'||i,'n'||i,'file',1,101000,1 FROM generate_series(1,10000) i`,
			`SELECT setval(pg_get_serial_sequence('studio_ws_nodes','id'),12000)`,
			`INSERT INTO studio_ws_journal(rev,node_id,op,old_parent,new_parent,old_path,new_path,old_deleted) SELECT i,4,'write',1,1,'/other','/other',0 FROM generate_series(1,100000) i`,
			`INSERT INTO studio_ws_journal(rev,node_id,op,old_parent,new_parent,old_path,new_path,old_deleted,new_deleted) SELECT rev,id,'delete',parent_id,parent_id,CASE parent_id WHEN 3 THEN '/users/alice/' ELSE '/users/alice/folder/' END||name,CASE parent_id WHEN 3 THEN '/users/alice/' ELSE '/users/alice/folder/' END||name,0,1 FROM studio_ws_nodes WHERE deleted=1`,
			`UPDATE studio_ws_meta SET value='101000' WHERE key='rev'`, `ANALYZE studio_ws_nodes`, `ANALYZE studio_ws_journal`, `ANALYZE studio_ws_changesets`} {
			_, err := s.db.ExecContext(ctx, q)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(s.Grant(ctx, wstest.AdminActor, a.Principal, "/users/alice", workspace.ModeWrite)).To(Succeed())
		for {
			done, err := s.trashBatch(ctx, 1024)
			Expect(err).NotTo(HaveOccurred())
			if done {
				break
			}
		}
		_, err := s.db.ExecContext(ctx, `VACUUM ANALYZE studio_ws_trash`)
		Expect(err).NotTo(HaveOccurred())
		home := "/users/alice"
		measure := func(f func()) {
			f()
			ds := make([]time.Duration, 100)
			for i := range ds {
				start := time.Now()
				f()
				ds[i] = time.Since(start)
			}
			slices.Sort(ds)
			fmt.Fprintf(GinkgoWriter, "p50 %s p95 %s\n", ds[49], ds[94])
			Expect(ds[94]).To(BeNumerically("<", 100*time.Millisecond))
		}
		run := func() {
			fmt.Fprint(GinkgoWriter, "count ")
			measure(func() { Expect(s.TrashCount(ctx, a, home)).To(Equal(int64(1000))) })
			fmt.Fprint(GinkgoWriter, "page ")
			measure(func() { Expect(s.TrashEntries(ctx, a, home, 0, 50)).To(HaveLen(50)) })
		}
		for _, q := range []string{`SELECT COUNT(DISTINCT rev) FROM studio_ws_trash WHERE scope_id=?`, trashPageQuery(trashWhere(a), "")} {
			args := []any{3}
			if strings.Contains(q, "WITH page") {
				args = append(args, 50, 3)
			}
			// Match the production repeatable-read snapshot; log the full plan.
			raw, err := s.db.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
			Expect(err).NotTo(HaveOccurred())
			t := &tx{Tx: raw, d: s.db.d}
			rs, err := t.QueryContext(ctx, "EXPLAIN (ANALYZE,BUFFERS) "+q, args...)
			Expect(err).NotTo(HaveOccurred())
			for rs.Next() {
				var line string
				Expect(rs.Scan(&line)).To(Succeed())
				fmt.Fprintln(GinkgoWriter, line)
				Expect(line).NotTo(ContainSubstring("studio_ws_journal"))
				Expect(line).NotTo(ContainSubstring("Recursive"))
			}
			Expect(rs.Err()).To(Succeed())
			Expect(rs.Close()).To(Succeed())
			Expect(t.Rollback()).To(Succeed())
		}
		run()
		writer, stop := context.WithCancel(ctx)
		started := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			for i := 0; ; i++ {
				if writer.Err() != nil {
					done <- nil
					return
				}
				_, err := b.Put(ctx, wstest.AdminActor, "/writer", strings.NewReader(fmt.Sprint(i)), workspace.PutOptions{Overwrite: true})
				if err != nil {
					done <- err
					return
				}
				if i == 0 {
					close(started)
				}
			}
		}()
		defer func() { stop(); Expect(<-done).To(Succeed()) }()
		Eventually(started).Should(BeClosed())
		run()
	})
})
