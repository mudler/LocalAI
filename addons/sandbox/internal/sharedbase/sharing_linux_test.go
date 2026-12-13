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

	It("decides by paths and by the size against the base", func() {
		Expect(sharedbase.TooLarge(sharedbase.MaxDeltaPaths, 0, 0)).To(BeFalse())
		Expect(sharedbase.TooLarge(sharedbase.MaxDeltaPaths+1, 0, 1<<40)).To(BeTrue())
		Expect(sharedbase.TooLarge(1, 32<<20, 0)).To(BeFalse())
		Expect(sharedbase.TooLarge(1, 33<<20, 0)).To(BeTrue())
		Expect(sharedbase.TooLarge(1, 33<<20, 1<<30)).To(BeFalse())
		Expect(sharedbase.TooLarge(1, 1<<30, 1<<30)).To(BeTrue())
	})
})
