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
		Entry("a distributed frontend defaults to disabled", "", true, LocalInferenceDisabled),
		Entry("a chosen value wins on a distributed frontend", "Auto", true, LocalInferenceAuto),
		Entry("without workers models run here", "", false, LocalInferenceAuto),
		Entry("an invalid value counts as not chosen", "bogus", true, LocalInferenceDisabled),
		Entry("preferred was removed and counts as not chosen", "preferred", true, LocalInferenceDisabled),
	)

	It("validates the setting", func() {
		Expect(ValidateLocalInference("bogus")).ToNot(Succeed())
		Expect(ValidateLocalInference("preferred")).ToNot(Succeed())
		Expect(ValidateLocalInference("")).To(Succeed())
		Expect(ValidateLocalInference("auto")).To(Succeed())
		Expect(ValidateLocalInference("disabled")).To(Succeed())
	})
})

var _ = Describe("WorkerRegistrationNeedsSecret", func() {
	It("asks for a secret when authentication is off", func() {
		o := &ApplicationConfig{}
		Expect(o.WorkerRegistrationNeedsSecret()).To(BeTrue())
		o.Distributed.RegistrationToken = "set"
		Expect(o.WorkerRegistrationNeedsSecret()).To(BeTrue(), "the token is one of the secrets, the floor stays")
	})

	It("leaves a frontend with authentication as it was", func() {
		o := &ApplicationConfig{}
		o.Auth.Enabled = true
		Expect(o.WorkerRegistrationNeedsSecret()).To(BeFalse())
	})
})
