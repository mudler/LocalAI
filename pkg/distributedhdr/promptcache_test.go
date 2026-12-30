package distributedhdr_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/distributedhdr"
)

var _ = Describe("the prompt cache hint", func() {
	It("travels with the context", func() {
		want := distributedhdr.PromptCacheHint{NSID: "0123456789abcdef", PromptTokens: 42}
		got, ok := distributedhdr.PromptCacheHintFrom(distributedhdr.WithPromptCacheHint(context.Background(), want))
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(want))
	})

	It("is absent from a context without one", func() {
		_, ok := distributedhdr.PromptCacheHintFrom(context.Background())
		Expect(ok).To(BeFalse())
	})
})
