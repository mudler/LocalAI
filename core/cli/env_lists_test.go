package cli

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("comma-separated list values", func() {
	It("drops the spaces around each entry", func() {
		Expect(trimList([]string{"sk-a", " sk-b", "sk-c ", ""})).To(Equal([]string{"sk-a", "sk-b", "sk-c"}))
	})

	It("keeps a list that has only blank entries, so a set API key list does not turn authentication off", func() {
		Expect(trimList([]string{" ", ""})).To(Equal([]string{" ", ""}))
		Expect(trimList(nil)).To(BeEmpty())
	})

	It("parses external gRPC backends", func() {
		Expect(parseExternalGRPCBackends([]string{"a:127.0.0.1:50051", " b : /srv/run.sh", ""})).To(Equal(map[string]string{
			"a": "127.0.0.1:50051",
			"b": "/srv/run.sh",
		}))
	})

	DescribeTable("reports a malformed external gRPC backend instead of panicking",
		func(value string) {
			_, err := parseExternalGRPCBackends([]string{value})
			Expect(err).To(MatchError(ContainSubstring("name:uri")))
		},
		Entry("no colon", "my-backend"),
		Entry("no name", ":127.0.0.1:50051"),
		Entry("no uri", "my-backend:"),
	)
})
