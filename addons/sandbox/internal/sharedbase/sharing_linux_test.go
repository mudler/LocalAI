// SPDX-License-Identifier: MIT

//go:build linux

package sharedbase_test

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("Layer", func() {
	It("keeps the base for a small change and takes a new one for a large change", func() {
		p := newProj("a.txt")
		c, err := sharedbase.Open(filepath.Join(GinkgoT().TempDir(), "bases"), sharedbase.Options{})
		Expect(err).ToNot(HaveOccurred())
		layer := func() sharedbase.Layered {
			holder := GinkgoT().TempDir()
			delta := filepath.Join(holder, "delta")
			Expect(os.Mkdir(delta, 0o755)).To(Succeed())
			l, err := c.Layer(bg(), p.st, p.v, holder, delta, filepath.Join(holder, "scratch"), nil)
			Expect(err).ToNot(HaveOccurred())
			return l
		}
		first := layer()
		p.put("small.txt", "x")
		small := layer()
		Expect(small.Base).To(Equal(first.Base))
		Expect(small.Delta.Files).To(Equal(1))
		p.put("large.bin", strings.Repeat("x", 33<<20))
		large := layer()
		Expect(large.Base.Dir).ToNot(Equal(first.Base.Dir))
		Expect(large.Delta.Files).To(BeZero())
		Expect(large.Base.Rev).To(Equal(large.Delta.Rev))
		// The next one finds the new base.
		Expect(layer().Base).To(Equal(large.Base))
		Expect(first.Base.Tree).To(BeADirectory())
	})

	// A refresh runs under a time limit: it must not build a base in it.
	Context("over the base that a sandbox already has", func() {
		var (
			p      proj
			c      *sharedbase.Cache
			holder string
			first  sharedbase.Layered
		)
		over := func() (sharedbase.Layered, error) {
			delta := filepath.Join(holder, "delta")
			Expect(os.RemoveAll(delta)).To(Succeed())
			Expect(os.Mkdir(delta, 0o755)).To(Succeed())
			return c.Layer(bg(), p.st, p.v, holder, delta, filepath.Join(holder, "scratch"), &first.Base)
		}
		BeforeEach(func() {
			p = newProj("a.txt", "b.txt")
			var err error
			c, err = sharedbase.Open(filepath.Join(GinkgoT().TempDir(), "bases"), sharedbase.Options{})
			Expect(err).ToNot(HaveOccurred())
			holder = GinkgoT().TempDir()
			Expect(os.Mkdir(filepath.Join(holder, "delta"), 0o755)).To(Succeed())
			first, err = c.Layer(bg(), p.st, p.v, holder, filepath.Join(holder, "delta"), filepath.Join(holder, "scratch"), nil)
			Expect(err).ToNot(HaveOccurred())
		})

		It("keeps the base under a delta that has grown large", func() {
			p.put("large.bin", strings.Repeat("x", 33<<20))
			l, err := over()
			Expect(err).ToNot(HaveOccurred())
			Expect(l.Base).To(Equal(first.Base))
			Expect(l.Delta.Files).To(Equal(1))
		})

		It("takes a newer base that another sandbox has built", func() {
			p.put("large.bin", strings.Repeat("x", 33<<20))
			newer, err := c.Acquire(bg(), p.st, p.v, GinkgoT().TempDir(), first.Base.Rev)
			Expect(err).ToNot(HaveOccurred())
			l, err := over()
			Expect(err).ToNot(HaveOccurred())
			Expect(l.Base).To(Equal(newer))
			Expect(l.Delta.Files).To(BeZero())
		})

		It("asks for a new base when the files were purged", func() {
			p.rm("a.txt")
			_, err := p.st.DeltaStore.(workspace.Purger).PurgeAll(bg(), sbtest.Admin, "/proj", false)
			Expect(err).ToNot(HaveOccurred())
			_, err = over()
			Expect(err).To(MatchError(sharedbase.ErrNeedBase))
		})
	})

	It("decides by paths and by the size against the base", func() {
		Expect(sharedbase.TooLarge(sharedbase.MaxDeltaPaths, 0, 0)).To(BeFalse())
		Expect(sharedbase.TooLarge(sharedbase.MaxDeltaPaths+1, 0, 1<<40)).To(BeTrue())
		Expect(sharedbase.TooLarge(1, 32<<20, 0)).To(BeFalse())
		Expect(sharedbase.TooLarge(1, 33<<20, 0)).To(BeTrue())
		Expect(sharedbase.TooLarge(1, 33<<20, 1<<30)).To(BeFalse())
		Expect(sharedbase.TooLarge(1, 1<<30, 1<<30)).To(BeTrue())
	})
})
