package nodes

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("fetchEphemeralKey", func() {
	It("uses a request-scoped id and the remote basename", func() {
		key := fetchEphemeralKey("/cache/staging-tmp/localai-staging-123.tmp")

		parts := strings.Split(key, "/")
		Expect(parts).To(HaveLen(4))
		Expect(parts[0]).To(Equal("ephemeral"))
		Expect(parts[1]).To(Equal("fetch"))
		Expect(parts[2]).NotTo(BeEmpty())
		Expect(parts[2]).NotTo(ContainSubstring("cache"))
		Expect(parts[3]).To(Equal("localai-staging-123.tmp"))
	})

	It("does not reuse the same key across fetches", func() {
		Expect(fetchEphemeralKey("/cache/out.tmp")).NotTo(Equal(fetchEphemeralKey("/cache/out.tmp")))
	})

	It("handles a path from a Windows worker", func() {
		key := fetchEphemeralKey(`C:\cache\staging-tmp\out.tmp`)

		Expect(strings.Split(key, "/")).To(HaveLen(4))
		Expect(strings.HasSuffix(key, "/out.tmp")).To(BeTrue())
	})

	It("falls back to output when the path has no usable basename", func() {
		Expect(strings.HasSuffix(fetchEphemeralKey("/"), "/output")).To(BeTrue())
		Expect(strings.HasSuffix(fetchEphemeralKey("/cache/.."), "/output")).To(BeTrue())
		Expect(validateEphemeralReleaseKey(fetchEphemeralKey(`C:\..`))).To(Succeed())
	})
})
