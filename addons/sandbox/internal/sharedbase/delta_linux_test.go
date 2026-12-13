// SPDX-License-Identifier: MIT

//go:build linux

package sharedbase_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	"github.com/mudler/LocalAI/core/services/studio/sandbox"
)

// merged is what an overlay of delta above base shows, by the rules of
// overlayfs without opaque folders: a whiteout hides the entry below, a folder
// over a folder merges, anything else replaces what is below.
func merged(base, delta string) map[string]string {
	out := listing(base)
	upper := listing(delta)
	hide := func(p string) {
		maps.DeleteFunc(out, func(q, _ string) bool { return q == p || strings.HasPrefix(q, p+"/") })
	}
	for p, what := range upper {
		switch {
		case what == "whiteout":
			hide(p)
		case what == "d" && out[p] == "d":
		default:
			if out[p] != "" {
				hide(p)
			}
		}
	}
	for p, what := range upper {
		if what != "whiteout" {
			out[p] = what
		}
	}
	return out
}

var _ = Describe("BuildDelta", func() {
	build := func(p proj, base string, rev int64) (string, sharedbase.Delta) {
		dir := GinkgoT().TempDir()
		delta := filepath.Join(dir, "delta")
		Expect(os.Mkdir(delta, 0o755)).To(Succeed())
		res, err := sharedbase.BuildDelta(bg(), p.st, p.v, rev, base, delta, filepath.Join(dir, "scratch"))
		Expect(err).ToNot(HaveOccurred())
		left, err := filepath.Glob(filepath.Join(dir, "scratch*"))
		Expect(err).ToNot(HaveOccurred())
		Expect(left).To(BeEmpty())
		return delta, res
	}

	DescribeTable("shows with the base what a new copy holds",
		func(change func(proj)) {
			p := newProj("a.txt", "b.txt", "dir/one.txt", "dir/two.txt", "dir/sub/three.txt", "dir/sub/deep/four.txt", "other/five.txt")
			base, rev := p.materialize()
			before := listing(base)
			change(p)
			delta, res := build(p, base, rev)
			now, _ := p.materialize()
			Expect(merged(base, delta)).To(Equal(listing(now)))
			Expect(listing(base)).To(Equal(before), "the base is never written")
			Expect(res.Rev).To(BeNumerically(">", rev))
		},
		Entry("a changed file", func(p proj) { p.put("dir/sub/three.txt", "new content") }),
		Entry("a new file in new folders", func(p proj) { p.put("n/m/new.txt", "new") }),
		Entry("a deleted file", func(p proj) { p.rm("dir/one.txt") }),
		Entry("a removed folder", func(p proj) { p.rm("dir/sub") }),
		Entry("a removed top folder", func(p proj) { p.rm("dir") }),
		Entry("a renamed file", func(p proj) { p.mv("a.txt", "dir/a-moved.txt") }),
		Entry("a renamed folder", func(p proj) { p.mv("dir/sub", "other/sub2") }),
		Entry("a file that became a folder", func(p proj) { p.rm("a.txt"); p.put("a.txt/inside.txt", "x") }),
		Entry("a folder that became a file", func(p proj) { p.rm("dir/sub"); p.put("dir/sub", "now a file") }),
		Entry("a folder made again with less in it", func(p proj) { p.rm("dir"); p.put("dir/two.txt", "again") }),
		Entry("a folder made again with a kept subfolder", func(p proj) { p.rm("dir"); p.put("dir/sub/other.txt", "again") }),
		Entry("a folder swapped for another of its name", func(p proj) { p.mv("dir", "gone"); p.mv("other", "dir") }),
		Entry("a file added and removed again", func(p proj) { p.put("t/tmp.txt", "x"); p.rm("t"); p.put("b.txt", "y") }),
		Entry("many at once", func(p proj) {
			p.rm("other")
			p.put("dir/one.txt", "1")
			p.mv("dir/two.txt", "two.txt")
			p.put("other", "a file now")
		}),
	)

	It("is empty when nothing changed", func() {
		p := newProj("a.txt")
		base, rev := p.materialize()
		delta, res := build(p, base, rev)
		Expect(listing(delta)).To(BeEmpty())
		Expect(res).To(Equal(sharedbase.Delta{Rev: rev}))
	})

	It("is computed from the base again after further changes", func() {
		p := newProj("a.txt", "dir/one.txt")
		base, rev := p.materialize()
		p.rm("dir/one.txt")
		build(p, base, rev)
		p.put("dir/one.txt", "back")
		delta, res := build(p, base, rev)
		now, _ := p.materialize()
		Expect(merged(base, delta)).To(Equal(listing(now)))
		Expect(res.Whiteouts).To(BeZero())
		Expect(res.Files).To(Equal(1))
		Expect(res.Bytes).To(Equal(int64(len("back"))))
	})

	It("gives the folders above a change the mode they have in the base", func() {
		p := newProj("dir/sub/one.txt", "dir/sub/two.txt")
		base, rev := p.materialize()
		Expect(os.Chmod(filepath.Join(base, "proj", "dir"), 0o710)).To(Succeed())
		p.put("dir/sub/one.txt", "changed")
		delta, _ := build(p, base, rev)
		fi, err := os.Stat(filepath.Join(delta, "proj", "dir"))
		Expect(err).ToNot(HaveOccurred())
		Expect(fi.Mode().Perm()).To(Equal(fs.FileMode(0o710)))
	})

	It("never looks behind a link in the base", func() {
		p := newProj("dir/one.txt")
		base, rev := p.materialize()
		outside := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(outside, "one.txt"), []byte("outside"), 0o600)).To(Succeed())
		Expect(os.RemoveAll(filepath.Join(base, "proj", "dir"))).To(Succeed())
		Expect(os.Symlink(outside, filepath.Join(base, "proj", "dir"))).To(Succeed())
		p.rm("dir/one.txt")
		delta, res := build(p, base, rev)
		Expect(res.Whiteouts).To(BeZero())
		Expect(listing(delta)).To(BeEmpty())
		Expect(filepath.Join(outside, "one.txt")).To(BeAnExistingFile())
	})

	It("replaces a link of the base with what is there now", func() {
		p := newProj("a.txt")
		base, rev := p.materialize()
		Expect(os.Remove(filepath.Join(base, "proj", "a.txt"))).To(Succeed())
		Expect(os.Symlink("/etc/passwd", filepath.Join(base, "proj", "a.txt"))).To(Succeed())
		p.put("a.txt", "new")
		delta, _ := build(p, base, rev)
		Expect(merged(base, delta)).To(HaveKeyWithValue("proj/a.txt", "f new"))
	})

	It("asks for a new base when too many paths changed", func() {
		p := newProj("a.txt")
		base, rev := p.materialize()
		p.put("b.txt", "x")
		dir := GinkgoT().TempDir()
		_, err := sharedbase.BuildDelta(bg(), plainStore{p.st.DeltaStore}, p.v, rev, base, dir, filepath.Join(dir, "scratch"))
		Expect(err).To(MatchError(sandbox.ErrFullSync))
	})
})
