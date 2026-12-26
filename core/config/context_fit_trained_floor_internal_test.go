package config

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A model trained on a window smaller than DefaultContextSize keeps that
// window when it does not fit the host: the floor never goes above the
// trained context.
var _ = Describe("Auto context of a model trained on a small window", func() {
	const gib = uint64(1) << 30
	tooBig := func(int) uint64 { return 64 * gib }

	It("does not exceed the trained window when it does not fit VRAM", func() {
		Expect(autoContextSizeFor(4*gib, 16*gib, tooBig, tooBig, 2048, 32768)).To(Equal(2048))
	})

	It("does not exceed the trained window when it does not fit system memory", func() {
		Expect(autoContextSizeFor(0, 16*gib, tooBig, tooBig, 2048, 32768)).To(Equal(2048))
	})
})
