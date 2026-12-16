// SPDX-License-Identifier: MIT
package main

import (
	"strings"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/ociimage"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The choice the runner gets", func() {
	It("hides the errors of a custom image behind a text without a reference", func() {
		image := ociimage.OverlayRef("reg.example/base@sha256:1", "registry.internal/team@sha256:2")
		c := runnerChoice(profiles.Choice{ID: "tools", Image: image, CPUs: 2, Notice: "n"})
		Expect(c.FailText).To(Equal(customStartFailed))
		Expect(strings.ToLower(c.FailText)).NotTo(ContainSubstring("sha256"))
		Expect(c.Image).To(Equal(image))
		Expect(c.CPUs).To(Equal(2))
		Expect(c.Notice).To(Equal("n"))
	})

	It("keeps the errors of a release image", func() {
		Expect(runnerChoice(profiles.Choice{ID: "base", Image: "reg.example/base@sha256:1"}).FailText).To(BeEmpty())
	})
})
