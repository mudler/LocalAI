//go:build linux || darwin

package sandbox_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("SyncLower", func() {
	var (
		ctx   = context.Background()
		st    workspace.Store
		view  workspace.View
		lower string
		base  int64
		work  string
	)
	put := func(p, body string) {
		GinkgoHelper()
		_, err := st.Put(ctx, sbtest.Admin, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
		Expect(err).NotTo(HaveOccurred())
	}
	read := func(rel string) (string, error) {
		b, err := os.ReadFile(filepath.Join(lower, filepath.FromSlash(rel))) // #nosec G304 -- a test reads its own temp folder
		return string(b), err
	}
	BeforeEach(func() {
		st = sbtest.OpenStore()
		put("/w/keep.txt", "keep")
		put("/w/edit.txt", "old")
		put("/w/gone.txt", "gone")
		put("/w/dir/inner.txt", "inner")
		put("/elsewhere/x.txt", "x")
		var err error
		view, err = st.View(ctx, sbtest.Admin, []workspace.MountRequest{{Path: "/w", At: "home", Mode: workspace.ModeWrite}})
		Expect(err).NotTo(HaveOccurred())
		lower = filepath.Join(GinkgoT().TempDir(), "lower")
		work = filepath.Join(GinkgoT().TempDir(), "scratch")
		base, err = st.Materialize(ctx, view, lower)
		Expect(err).NotTo(HaveOccurred())
	})

	It("applies edits, deletes, moves and new files, and touches nothing else", func() {
		keepInfo, err := os.Stat(filepath.Join(lower, "home", "keep.txt"))
		Expect(err).NotTo(HaveOccurred())
		put("/w/edit.txt", "new")
		put("/w/added/deep/file.txt", "added")
		Expect(st.Delete(ctx, sbtest.Admin, "/w/gone.txt")).To(Succeed())
		_, err = st.Move(ctx, sbtest.Admin, "/w/dir", "/w/moved")
		Expect(err).NotTo(HaveOccurred())
		put("/elsewhere/y.txt", "y") // outside the view

		res, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Rev).To(BeNumerically(">", base))
		Expect(res.Files).To(Equal(3), "edit.txt, file.txt and inner.txt moved with its folder")

		for rel, want := range map[string]string{
			"home/keep.txt": "keep", "home/edit.txt": "new",
			"home/added/deep/file.txt": "added", "home/moved/inner.txt": "inner",
		} {
			Expect(read(rel)).To(Equal(want), rel)
		}
		for _, rel := range []string{"home/gone.txt", "home/dir"} {
			_, err := os.Stat(filepath.Join(lower, rel))
			Expect(os.IsNotExist(err)).To(BeTrue(), rel)
		}
		nowInfo, err := os.Stat(filepath.Join(lower, "home", "keep.txt"))
		Expect(err).NotTo(HaveOccurred())
		Expect(os.SameFile(keepInfo, nowInfo)).To(BeTrue(), "an unchanged file is left as it was")
		_, err = os.Stat(work)
		Expect(os.IsNotExist(err)).To(BeTrue(), "the scratch folder is removed")
	})

	It("does nothing, and keeps the base, when nothing in the view changed", func() {
		put("/elsewhere/y.txt", "y")
		res, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal(sandbox.SyncResult{Rev: base}))
	})

	It("asks for a full copy when the store cannot tell what changed", func() {
		_, err := sandbox.SyncLower(ctx, struct{ workspace.Store }{st}, view, base, lower, work)
		Expect(err).To(MatchError(sandbox.ErrFullSync))
	})

	It("asks for a full copy when there are more changes than the limit", func() {
		for _, n := range []string{"a", "b", "c"} {
			put("/w/"+n+".txt", n)
		}
		_, err := sandbox.SyncLowerLimit(ctx, st, view, base, lower, work, 2, 1000)
		Expect(err).To(MatchError(sandbox.ErrFullSync))
		_, err = sandbox.SyncLowerLimit(ctx, st, view, base, lower, work, 100, 2)
		Expect(err).To(MatchError(sandbox.ErrFullSync), "more paths than the limit")
	})
})
