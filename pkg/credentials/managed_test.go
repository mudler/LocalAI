package credentials_test

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/credentials"
)

var _ = Describe("managed rules", func() {
	sent := func(s *credentials.Store, url string) string {
		c, ok := s.Match(url)
		if !ok {
			return ""
		}
		h := http.Header{}
		Expect(c.ApplyHeaders(h)).To(Succeed())
		r := &http.Request{Header: h}
		u, _, _ := r.BasicAuth()
		return u
	}
	managed := func(host string) *credentials.Store {
		s, err := credentials.NewManaged([]credentials.ManagedRule{{Host: host, Username: "box", Password: "managed-secret"}})
		Expect(err).NotTo(HaveOccurred())
		return s
	}

	DescribeTable("the operator's rule wins",
		func(match string) {
			operator, err := credentials.Parse([]byte("- match: "+match+"\n  username: op\n  password: p\n"), nil)
			Expect(err).NotTo(HaveOccurred())
			s := credentials.Merge(operator, managed("registry.example"))
			Expect(sent(s, "https://registry.example/team/image")).To(Equal("op"))
		},
		Entry("host only", "registry.example"),
		Entry("with the scheme", "https://registry.example"),
		Entry("with the default port", "registry.example:443"),
		Entry("with a path", "registry.example/team"),
	)

	It("fills what the operator does not cover, over https and for that host only", func() {
		s := credentials.Merge(nil, managed("github.com"))
		Expect(sent(s, "https://github.com/a")).To(Equal("box"))
		Expect(sent(s, "http://github.com/a")).To(BeEmpty())
		Expect(sent(s, "https://raw.githubusercontent.com/a")).To(BeEmpty())
		Expect(sent(s, "https://github.com:8443/a")).To(BeEmpty())
		Expect(sent(s, "https://sub.github.com/a")).To(BeEmpty())
		Expect(s.String()).NotTo(ContainSubstring("managed-secret"))
		Expect(credentials.Merge(s, nil).Len()).To(Equal(0))
	})
})
