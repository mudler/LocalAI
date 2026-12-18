package model_test

import (
	. "github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ParsePlacement", func() {
	DescribeTable("known values",
		func(in string, want Placement) {
			got, err := ParsePlacement(in)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal(want))
		},
		Entry("empty is auto", "", PlacementAuto),
		Entry("trimmed and case-folded", " Auto ", PlacementAuto),
		Entry("disabled", "disabled", PlacementDisabled),
		Entry("preferred upper-case", "PREFERRED", PlacementPreferred),
	)

	It("rejects an unknown value", func() {
		_, err := ParsePlacement("nope")
		Expect(err).To(HaveOccurred())
	})
})
