// SPDX-License-Identifier: MIT
package contract

import (
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("setup page of a UI", func() {
	manifest := func(level uint64, setup string) []byte {
		return []byte(`{"schemaVersion":1,"id":"fixture-distro","version":"1.0.0","executable":"bin/x","os":"linux","arch":"amd64","host":{"min":1,"max":1},"api":{"min":2,"max":2},"protocol":{"min":1,"max":1},"dataFormat":{"min":1,"max":1},"featureLevel":` +
			strconv.FormatUint(level, 10) + `,"capabilities":{"service":true,"ui":{"entry":"ui.js","sdk":{"min":1,"max":1},"pages":["home","welcome"],"setup":"` + setup + `"}}}`)
	}

	It("names one of the pages and needs feature level 18", func() {
		m, err := ParseManifest(manifest(18, "welcome"))
		Expect(err).NotTo(HaveOccurred())
		Expect(m.Capabilities.UI.Setup).To(Equal("welcome"))
		Expect(m.usedFeatureLevel()).To(Equal(uint64(18)))
		_, err = ParseManifest(manifest(17, "welcome"))
		Expect(err).To(MatchError(ContainSubstring("feature level 18")))
		Expect(HostFeatureLevel).To(BeNumerically(">=", 18))
	})

	DescribeTable("refuses anything that is not a declared page",
		func(setup string) {
			_, err := ParseManifest(manifest(18, setup))
			Expect(err).To(MatchError(ContainSubstring("ui.setup")))
		},
		Entry("an unknown page", "other"),
		Entry("a path", "../welcome"),
		Entry("another add-on", "../../other/welcome"),
		Entry("an address", "https://elsewhere.example/"),
		Entry("a scheme-relative address", "//elsewhere.example"),
	)
})
