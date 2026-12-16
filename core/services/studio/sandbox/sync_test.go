//go:build linux || darwin

package sandbox_test

import (
	"context"
	"fmt"
	"io/fs"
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

	// The default file system of macOS takes "a.txt" and "A.txt" for one name.
	// These specs tell the two apart there; elsewhere they always did.
	DescribeTable("keeps a file or folder whose name changed only in case",
		func(from, to string, want []string) {
			put("/w/"+from, "content")
			base, err := st.Materialize(ctx, view, GinkgoT().TempDir())
			Expect(err).NotTo(HaveOccurred())
			Expect(os.RemoveAll(lower)).To(Succeed())
			_, err = st.Materialize(ctx, view, lower)
			Expect(err).NotTo(HaveOccurred())
			work2 := filepath.Join(GinkgoT().TempDir(), "work")
			Expect(os.CopyFS(work2, os.DirFS(lower))).To(Succeed())

			first, _, _ := strings.Cut(from, "/")
			newFirst, _, _ := strings.Cut(to, "/")
			_, err = st.Move(ctx, sbtest.Admin, "/w/"+first, "/w/"+newFirst)
			Expect(err).NotTo(HaveOccurred())
			res, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
			Expect(err).NotTo(HaveOccurred())
			Expect(sandbox.CopyPaths(lower, work2, res.Applied)).To(Succeed())
			for _, tree := range []string{lower, work2} {
				var names []string
				Expect(fs.WalkDir(os.DirFS(filepath.Join(tree, "home")), ".", func(p string, _ fs.DirEntry, err error) error {
					if p != "." && !strings.HasPrefix(p, "dir") && p != "keep.txt" && p != "edit.txt" && p != "gone.txt" {
						names = append(names, p)
					}
					return err
				})).To(Succeed())
				Expect(names).To(Equal(want))
				b, err := os.ReadFile(filepath.Join(tree, "home", filepath.FromSlash(to)))
				Expect(err).NotTo(HaveOccurred())
				Expect(string(b)).To(Equal("content"))
			}
		},
		Entry("a file, to upper case", "a.txt", "A.txt", []string{"A.txt"}),
		Entry("a file, to lower case", "B.txt", "b.txt", []string{"b.txt"}),
		Entry("a folder, to upper case", "f/x.txt", "F/x.txt", []string{"F", "F/x.txt"}),
		Entry("a folder, to lower case", "G/x.txt", "g/x.txt", []string{"g", "g/x.txt"}),
	)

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
		Expect(res.Applied).To(ConsistOf("home/edit.txt", "home/added", "home/gone.txt", "home/dir", "home/moved"))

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

	It("keeps a file under a folder that was replaced when a sibling sorts between them", func() {
		// "dir-x.txt" sorts between "dir" and "dir/new.txt" as plain strings.
		Expect(st.Delete(ctx, sbtest.Admin, "/w/dir")).To(Succeed())
		put("/w/dir-x.txt", "sibling")
		put("/w/dir/new.txt", "new")
		res, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied).To(Equal([]string{"home/dir", "home/dir-x.txt"}))
		Expect(read("home/dir/new.txt")).To(Equal("new"))
		Expect(read("home/dir-x.txt")).To(Equal("sibling"))
		_, err = read("home/dir/inner.txt")
		Expect(os.IsNotExist(err)).To(BeTrue(), "the old content of the folder is gone")
	})

	It("replaces a file by a folder of the same name", func() {
		Expect(st.Delete(ctx, sbtest.Admin, "/w/edit.txt")).To(Succeed())
		put("/w/edit.txt/in.txt", "inside")
		put("/w/edit.txt.bak", "bak")
		_, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(read("home/edit.txt/in.txt")).To(Equal("inside"))
		Expect(read("home/edit.txt.bak")).To(Equal("bak"))
	})

	It("lists a folder once when a store names it in a later set too", func() {
		put("/w/dir/new.txt", "new")
		put("/w/dir-x.txt", "sibling")
		res, err := sandbox.SyncLower(ctx, nested{Store: st}, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied).To(Equal([]string{"home/dir", "home/dir-x.txt"}))
		Expect(read("home/dir/new.txt")).To(Equal("new"))
	})

	It("finishes applying what it read when the context ends after the read", func() {
		put("/w/edit.txt", "new")
		put("/w/added/deep/file.txt", "added")
		Expect(st.Delete(ctx, sbtest.Admin, "/w/gone.txt")).To(Succeed())
		put("/w/zlast.txt", "last")
		// The store reads with a live context; the sync itself sees one that
		// ends after its first check.
		cctx := &endsAfter{Context: ctx, left: 1}
		_, err := sandbox.SyncLower(cctx, readsAlive{Store: st}, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred(), "past the read there is nothing to wait for")
		Expect(read("home/edit.txt")).To(Equal("new"))
		Expect(read("home/added/deep/file.txt")).To(Equal("added"))
		Expect(read("home/zlast.txt")).To(Equal("last"))
		_, err = read("home/gone.txt")
		Expect(os.IsNotExist(err)).To(BeTrue())
	})

	It("leaves the tree as it was when the context ends during the read", func() {
		put("/w/edit.txt", "new")
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := sandbox.SyncLower(cctx, st, view, base, lower, work)
		Expect(err).To(HaveOccurred())
		Expect(read("home/edit.txt")).To(Equal("old"))
	})

	It("refuses a path that leaves the tree", func() {
		victim := filepath.Join(filepath.Dir(lower), "victim.txt")
		Expect(os.WriteFile(victim, []byte("safe"), 0o644)).To(Succeed()) // #nosec G306 -- a test writes its own temp folder
		for _, bad := range []string{"../victim.txt", "/etc/passwd", "home/../../victim.txt", "home//x", "home/./x"} {
			put("/w/edit.txt", "new-"+bad)
			_, err := sandbox.SyncLower(ctx, badPaths{Store: st, paths: []string{bad}}, view, base, lower, work)
			Expect(err).To(MatchError(workspace.ErrInvalid), bad)
			Expect(sandbox.CopyPaths(lower, filepath.Join(filepath.Dir(lower), "to"), []string{bad})).To(MatchError(workspace.ErrInvalid), bad)
		}
		b, err := os.ReadFile(victim) // #nosec G304 -- a test reads its own temp folder
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(Equal("safe"))
		Expect(read("home/edit.txt")).To(Equal("old"))
	})

	It("does not write through a link planted in the second tree", func() {
		to := filepath.Join(GinkgoT().TempDir(), "to")
		Expect(os.CopyFS(to, os.DirFS(lower))).To(Succeed())
		outside := GinkgoT().TempDir()
		Expect(os.RemoveAll(filepath.Join(to, "home", "dir"))).To(Succeed())
		Expect(os.Symlink(outside, filepath.Join(to, "home", "dir"))).To(Succeed())
		err := sandbox.CopyPaths(lower, to, []string{"home/dir/inner.txt"})
		Expect(err).To(HaveOccurred())
		entries, rerr := os.ReadDir(outside)
		Expect(rerr).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty(), "nothing was written through the link")
	})

	It("copies a whole tree for the path dot", func() {
		to := filepath.Join(GinkgoT().TempDir(), "to")
		Expect(sandbox.CopyPaths(lower, to, []string{"."})).To(Succeed())
		b, err := os.ReadFile(filepath.Join(to, "home", "keep.txt")) // #nosec G304 -- a test reads its own temp folder
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(Equal("keep"))
	})

	It("reads past change sets that touch nothing of the view", func() {
		for i := range 250 {
			put(fmt.Sprintf("/elsewhere/n%d.txt", i), "n")
		}
		put("/w/edit.txt", "new")
		res, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred(), "250 unrelated sets are not a reason to read the whole view")
		Expect(res.Applied).To(Equal([]string{"home/edit.txt"}))
		Expect(read("home/edit.txt")).To(Equal("new"))
	})

	It("syncs by path after many change sets that touch the same file", func() {
		for i := range 250 {
			put("/w/edit.txt", fmt.Sprint(i))
		}
		put("/w/added.txt", "added")
		res, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred(), "the paths are few, however many sets name them")
		Expect(res.Applied).To(Equal([]string{"home/added.txt", "home/edit.txt"}))
		Expect(read("home/edit.txt")).To(Equal("249"))
	})

	It("reads each sync into a folder of its own and removes only that one", func() {
		rec := &recordsDirs{Store: st}
		put("/w/edit.txt", "one")
		_, err := sandbox.SyncLower(ctx, rec, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		put("/w/edit.txt", "two")
		_, err = sandbox.SyncLower(ctx, rec, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.dirs).To(HaveLen(2))
		Expect(rec.dirs[0]).NotTo(Equal(rec.dirs[1]), "a late write of the first read cannot reach the second")
		for _, d := range rec.dirs {
			Expect(d).NotTo(Equal(work))
			_, err := os.Stat(d)
			Expect(os.IsNotExist(err)).To(BeTrue(), "removed at the end")
		}
		// What lies at the scratch path itself is not the sync's to remove.
		Expect(os.MkdirAll(work, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(work, "keep"), []byte("x"), 0o644)).To(Succeed()) // #nosec G306 -- a test writes its own temp folder
		put("/w/edit.txt", "three")
		_, err = sandbox.SyncLower(ctx, rec, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		_, err = os.Stat(filepath.Join(work, "keep"))
		Expect(err).NotTo(HaveOccurred())
	})

	It("tells a store wrapper which revision the tree is current to", func() {
		put("/w/edit.txt", "new")
		w := &syncedStore{Store: st}
		res, err := sandbox.SyncLower(ctx, w, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.rev).To(Equal(res.Rev))
	})

	It("copies the applied paths to a second tree", func() {
		put("/w/edit.txt", "new")
		Expect(st.Delete(ctx, sbtest.Admin, "/w/gone.txt")).To(Succeed())
		second := filepath.Join(GinkgoT().TempDir(), "second")
		Expect(os.CopyFS(second, os.DirFS(lower))).To(Succeed())
		res, err := sandbox.SyncLower(ctx, st, view, base, lower, work)
		Expect(err).NotTo(HaveOccurred())
		Expect(sandbox.CopyPaths(lower, second, res.Applied)).To(Succeed())
		b, err := os.ReadFile(filepath.Join(second, "home", "edit.txt")) // #nosec G304 -- a test reads its own temp folder
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(Equal("new"))
		_, err = os.Stat(filepath.Join(second, "home", "gone.txt"))
		Expect(os.IsNotExist(err)).To(BeTrue())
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

// syncedStore records the revision SyncLower reports.
type syncedStore struct {
	workspace.Store
	rev int64
}

func (s *syncedStore) Synced(rev int64) { s.rev = rev }

func (s *syncedStore) ViewDelta(ctx context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	return s.Store.(workspace.DeltaStore).ViewDelta(ctx, v, since, limit)
}

func (s *syncedStore) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	return s.Store.(workspace.DeltaStore).MaterializePaths(ctx, v, dir, paths)
}

// nested is a store whose delta lists a folder, a sibling and a path under the
// folder, in that order, as a store with no care for nesting may.
type nested struct{ workspace.Store }

func (n nested) ViewDelta(ctx context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	d, err := n.Store.(workspace.DeltaStore).ViewDelta(ctx, v, since, limit)
	if err != nil {
		return d, err
	}
	d.Sets = append(d.Sets, workspace.DeltaSet{Rev: d.Rev(), Paths: []string{"home/dir"}})
	return d, nil
}

func (n nested) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	return n.Store.(workspace.DeltaStore).MaterializePaths(ctx, v, dir, paths)
}

// endsAfter is a context whose Err reports Canceled after left calls.
type endsAfter struct {
	context.Context
	left int
}

func (c *endsAfter) Err() error {
	if c.left > 0 {
		c.left--
		return nil
	}
	return context.Canceled
}

// readsAlive reads the delta and the paths with a live context.
type readsAlive struct{ workspace.Store }

func (r readsAlive) ViewDelta(_ context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	return r.Store.(workspace.DeltaStore).ViewDelta(context.Background(), v, since, limit)
}

func (r readsAlive) MaterializePaths(_ context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	return r.Store.(workspace.DeltaStore).MaterializePaths(context.Background(), v, dir, paths)
}

// badPaths is a store whose delta names paths it should not.
type badPaths struct {
	workspace.Store
	paths []string
}

func (b badPaths) ViewDelta(ctx context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	d, err := b.Store.(workspace.DeltaStore).ViewDelta(ctx, v, since, limit)
	d.Sets = []workspace.DeltaSet{{Rev: d.Rev(), Paths: b.paths}}
	return d, err
}

func (b badPaths) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	return b.Store.(workspace.DeltaStore).MaterializePaths(ctx, v, dir, paths)
}

// recordsDirs notes the folder each MaterializePaths builds in.
type recordsDirs struct {
	workspace.Store
	dirs []string
}

func (r *recordsDirs) ViewDelta(ctx context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	return r.Store.(workspace.DeltaStore).ViewDelta(ctx, v, since, limit)
}

func (r *recordsDirs) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	r.dirs = append(r.dirs, dir)
	return r.Store.(workspace.DeltaStore).MaterializePaths(ctx, v, dir, paths)
}
