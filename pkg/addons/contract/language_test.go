// SPDX-License-Identifier: MIT
package contract_test

import (
	"context"
	"strings"

	. "github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the language of a request", func() {
	It("writes a tag in its canonical case and refuses what is not a tag", func() {
		for in, want := range map[string]string{"it": "it", "IT": "it", "pt_br": "pt-BR", "zh-hans-cn": "zh-Hans-CN", " de ": "de"} {
			got, ok := CleanLanguage(in)
			Expect(ok).To(BeTrue(), in)
			Expect(got).To(Equal(want), in)
		}
		for _, bad := range []string{"", "x", "*", "it\nx", "it IT", strings.Repeat("a", 40)} {
			_, ok := CleanLanguage(bad)
			Expect(ok).To(BeFalse(), bad)
		}
	})

	It("prefers the explicit tag, then Accept-Language by quality, and takes no wildcard", func() {
		Expect(RequestLanguage("it", "de")).To(Equal("it"))
		Expect(RequestLanguage("", "en;q=0.4, it-IT;q=0.9, de;q=0.5")).To(Equal("it-IT"))
		Expect(RequestLanguage("garbage!", "fr")).To(Equal("fr"))
		Expect(RequestLanguage("", "*")).To(BeEmpty())
		Expect(RequestLanguage("", "it;q=0")).To(BeEmpty())
		Expect(RequestLanguage("", "it;x=1")).To(BeEmpty())
		Expect(RequestLanguage("", strings.Repeat("it,", 600))).To(BeEmpty())
		Expect(RequestLanguage("", "")).To(BeEmpty())
	})

	It("travels in the context, and an invalid tag is not stored", func() {
		ctx := WithLanguage(context.Background(), "pt_br")
		Expect(LanguageFrom(ctx)).To(Equal("pt-BR"))
		Expect(LanguageFrom(WithLanguage(ctx, "bad tag"))).To(Equal("pt-BR"))
		Expect(LanguageFrom(context.Background())).To(BeEmpty())
	})

	It("has a feature level above the one that added the requester", func() {
		Expect(LanguageFeatureLevel).To(BeNumerically(">", RequesterFeatureLevel))
		Expect(HostFeatureLevel).To(BeNumerically(">=", LanguageFeatureLevel))
	})
})
