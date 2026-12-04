package gormstore

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

// countingQ counts the queries a check runs.
type countingQ struct {
	querier
	n int
}

func (c *countingQ) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	c.n++
	return c.querier.ExecContext(ctx, q, args...)
}

func (c *countingQ) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	c.n++
	return c.querier.QueryContext(ctx, q, args...)
}

func (c *countingQ) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	c.n++
	return c.querier.QueryRowContext(ctx, q, args...)
}

// The gate costs nothing for a node outside the gated folder: the gated child
// comes from the walk up the tree that the grant check makes anyway.
var _ = Describe("the cost of the gate in an access check", func() {
	It("adds no query, and asks the gate only below the gated folder", func() {
		ctx := context.Background()
		var asked atomic.Int64
		open := func(gate bool) *Workspace {
			db, err := auth.OpenSQLiteFile(filepath.Join(GinkgoT().TempDir(), "ws.db"))
			Expect(err).NotTo(HaveOccurred())
			blobs, err := blob.NewFS(GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			o := Options{Admin: "admin"}
			if gate {
				o.Gate = &workspace.ChildGate{Folder: "/addon-skills", Allow: func(context.Context, string, string) (bool, error) {
					asked.Add(1)
					return true, nil
				}}
			}
			s, err := New(db, blobs, o)
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { _ = s.Close() })
			return s
		}
		admin, alice := workspace.Actor{Principal: "admin"}, workspace.Actor{Principal: "alice"}
		for _, gate := range []bool{false, true} {
			s := open(gate)
			ids := map[string]int64{}
			for _, p := range []string{"/home/alice/deep/er/x.txt", "/addon-skills/a/s/SKILL.md"} {
				n, err := s.Put(ctx, admin, p, strings.NewReader("x"), workspace.PutOptions{})
				Expect(err).NotTo(HaveOccurred())
				ids[p] = n.ID
			}
			Expect(s.Grant(ctx, admin, "alice", "/home/alice", workspace.ModeWrite)).To(Succeed())
			Expect(s.Grant(ctx, admin, "alice", "/addon-skills", workspace.ModeRead)).To(Succeed())
			for p, id := range ids {
				asked.Store(0)
				q := &countingQ{querier: s.db}
				m, err := s.access(ctx, q, alice, id)
				Expect(err).NotTo(HaveOccurred())
				Expect(m).To(BeNumerically(">=", workspace.ModeRead), p)
				Expect(q.n).To(Equal(1), "queries of an access check of %s (gate %v)", p, gate)
				want := int64(0)
				if gate && strings.HasPrefix(p, "/addon-skills/") {
					want = 1
				}
				Expect(asked.Load()).To(Equal(want), p)
			}
		}
	})
})
