// SPDX-License-Identifier: MIT
package contract

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Data cache folders", func() {
	withCache := func(paths ...string) Manifest {
		m, e := ParseManifest(fixture())
		Expect(e).NotTo(HaveOccurred())
		m.FeatureLevel = 20
		m.Data = &DataSettings{Cache: paths}
		return m
	}

	It("accepts relative folders of the data directory and needs feature level 20", func() {
		m := withCache("images", "runsc", "bin/kvm")
		Expect(ValidateManifest(m, compatible())).To(Succeed())
		m.FeatureLevel = 12
		Expect(ValidateManifest(m, compatible())).To(MatchError(ContainSubstring("must declare featureLevel 20")))
		h := compatible()
		h.FeatureLevel = 12
		m.FeatureLevel = 20
		Expect(ValidateManifest(m, h)).To(MatchError("needs a newer LocalAI"))
	})

	It("parses the field from the manifest file, and accepts an empty list", func() {
		raw := strings.Replace(string(fixture()), `"schemaVersion"`, `"featureLevel":20,"data":{"cache":["images","kvm-bin"]},"schemaVersion"`, 1)
		m, e := ParseManifest([]byte(raw))
		Expect(e).NotTo(HaveOccurred())
		Expect(m.Data.CachePaths()).To(Equal([]string{"images", "kvm-bin"}))
		raw = strings.Replace(string(fixture()), `"schemaVersion"`, `"featureLevel":20,"data":{"cache":[]},"schemaVersion"`, 1)
		m, e = ParseManifest([]byte(raw))
		Expect(e).NotTo(HaveOccurred())
		Expect(m.Data.CachePaths()).To(BeEmpty())
		var none *DataSettings
		Expect(none.CachePaths()).To(BeNil())
	})

	It("refuses a path that is absolute, climbs out, is not clean or is not portable", func() {
		for _, p := range []string{"", ".", "..", "../images", "images/..", "a/../b", "/images", "/", "./images", "images/", "a//b",
			`a\b`, `C:\images`, "C:/images", "images/./kvm", "%2e%2e", "ima ges", strings.Repeat("a", MaxDataPathBytes+1)} {
			Expect(ValidDataPath(p)).To(BeFalse(), "%q", p)
			Expect(ValidateManifest(withCache(p), compatible())).To(MatchError(ContainSubstring("invalid data.cache")), "%q", p)
		}
	})

	It("refuses duplicate and nested folders and too many folders", func() {
		Expect(ValidateManifest(withCache("images", "images"), compatible())).To(MatchError(ContainSubstring("invalid data.cache")))
		Expect(ValidateManifest(withCache("images", "images/kvm"), compatible())).To(MatchError(ContainSubstring("invalid data.cache")))
		Expect(ValidateManifest(withCache("images/kvm", "images"), compatible())).To(MatchError(ContainSubstring("invalid data.cache")))
		Expect(ValidateManifest(withCache("images", "images-old"), compatible())).To(Succeed())
		many := make([]string, MaxCachePaths+1)
		for i := range many {
			many[i] = fmt.Sprintf("cache-%d", i)
		}
		Expect(ValidateManifest(withCache(many...), compatible())).To(MatchError(ContainSubstring("invalid data.cache")))
	})
})
