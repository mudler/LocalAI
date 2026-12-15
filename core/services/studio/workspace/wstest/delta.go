package wstest

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

func describeDelta(newStore NewStore) {
	Describe("ViewDelta and MaterializePaths", func() {
		var (
			ds   workspace.DeltaStore
			view workspace.View
		)
		BeforeEach(func() {
			s := newStore()
			var ok bool
			ds, ok = s.(workspace.DeltaStore)
			Expect(ok).To(BeTrue(), "the store is a DeltaStore")
			MustPut(s, AdminActor, "/w/a.txt", "a")
			MustPut(s, AdminActor, "/w/sub/b.txt", "b")
			MustPut(s, AdminActor, "/other/o.txt", "o")
			var err error
			view, err = s.View(Ctx(), AdminActor, []workspace.MountRequest{{Path: "/w", At: "work", Mode: workspace.ModeRead}})
			Expect(err).ToNot(HaveOccurred())
		})

		It("names the paths of a change in the terms of the view", func() {
			base := latestRev(ds)
			MustPut(ds, AdminActor, "/w/sub/c.txt", "c")
			d, err := ds.ViewDelta(Ctx(), view, base, 100)
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Truncated).To(BeFalse())
			Expect(d.Paths()).To(ConsistOf("work/sub/c.txt"))
			Expect(d.Rev()).To(Equal(latestRev(ds)))
		})

		It("leaves out a change outside every mount", func() {
			base := latestRev(ds)
			MustPut(ds, AdminActor, "/other/o2.txt", "o")
			d, err := ds.ViewDelta(Ctx(), view, base, 100)
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Sets).To(BeEmpty())
		})

		It("names both ends of a move and the path of a delete", func() {
			base := latestRev(ds)
			_, err := ds.Move(Ctx(), AdminActor, "/w/sub", "/w/moved")
			Expect(err).ToNot(HaveOccurred())
			Expect(ds.Delete(Ctx(), AdminActor, "/w/a.txt")).To(Succeed())
			d, err := ds.ViewDelta(Ctx(), view, base, 100)
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Paths()).To(ConsistOf("work/a.txt", "work/moved", "work/sub"))
		})

		It("says when it stopped at the limit", func() {
			base := latestRev(ds)
			MustPut(ds, AdminActor, "/w/x1.txt", "1")
			MustPut(ds, AdminActor, "/w/x2.txt", "2")
			d, err := ds.ViewDelta(Ctx(), view, base, 1)
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Truncated).To(BeTrue())
		})

		It("builds only the paths asked for, with the folders above them", func() {
			MustPut(ds, AdminActor, "/w/sub/deep/d.txt", "d")
			dir := filepath.Join(GinkgoT().TempDir(), "delta")
			rev, err := ds.MaterializePaths(Ctx(), view, dir, []string{"work/sub/deep", "work/gone.txt"})
			Expect(err).ToNot(HaveOccurred())
			Expect(rev).To(Equal(latestRev(ds)))
			got, err := os.ReadFile(filepath.Join(dir, "work", "sub", "deep", "d.txt")) // #nosec G304 -- a test reads a file it made in its own temp directory
			Expect(err).ToNot(HaveOccurred())
			Expect(string(got)).To(Equal("d"))
			for _, p := range []string{"work/a.txt", "work/sub/b.txt", "work/gone.txt"} {
				_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p)))
				Expect(os.IsNotExist(err)).To(BeTrue(), "%s is built: %v", p, err)
			}
		})
	})
}
