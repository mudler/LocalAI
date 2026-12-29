package anthropic

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("anthropicProtocolHeaders", func() {
	It("forwards the protocol headers and nothing else", func() {
		h := http.Header{}
		h.Set("Anthropic-Version", "2023-06-01")
		h.Add("Anthropic-Beta", "a")
		h.Add("Anthropic-Beta", "b,c")
		h.Set("Authorization", "Bearer client")
		h.Set("X-Api-Key", "client")
		h.Set("Cookie", "session")
		var got []string
		for _, f := range anthropicProtocolHeaders(h) {
			got = append(got, f.GetName()+"="+f.GetValue())
		}
		Expect(got).To(Equal([]string{"anthropic-version=2023-06-01", "anthropic-beta=a", "anthropic-beta=b,c"}))
	})
})
