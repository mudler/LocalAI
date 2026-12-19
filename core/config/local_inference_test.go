package config_test

import (
	. "github.com/mudler/LocalAI/core/config"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("EffectiveLocalInference", func() {
	DescribeTable("resolution",
		func(set string, distributed bool, want string) {
			o := &ApplicationConfig{LocalInference: set}
			o.Distributed.Enabled = distributed
			Expect(o.EffectiveLocalInference()).To(Equal(want))
		},
		Entry("default is auto", "", false, LocalInferenceAuto),
		Entry("deprecated --distributed pins disabled", "", true, LocalInferenceDisabled),
		Entry("a chosen value wins over --distributed", LocalInferenceAuto, true, LocalInferenceAuto),
		Entry("preferred", "Preferred", false, LocalInferencePreferred),
		Entry("invalid falls back", "bogus", false, LocalInferenceAuto),
	)

	It("validates the setting", func() {
		Expect(ValidateLocalInference("bogus")).ToNot(Succeed())
		Expect(ValidateLocalInference("")).To(Succeed())
	})
})
