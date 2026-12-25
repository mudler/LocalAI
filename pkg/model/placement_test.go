package model_test

import (
	"errors"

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
		Entry("trimmed and case-folded", " Auto ", PlacementAuto),
		Entry("disabled", "disabled", PlacementDisabled),
	)

	DescribeTable("rejected values",
		func(in string) {
			_, err := ParsePlacement(in)
			Expect(err).To(HaveOccurred())
		},
		Entry("unknown", "nope"),
		Entry("empty", ""),
		Entry("preferred, which was removed", "preferred"),
	)
})

var _ = Describe("FallbackLocal", func() {
	cause := errors.New("no available nodes")

	It("matches ErrFallbackLocal and keeps the router error", func() {
		err := FallbackLocal(cause)
		Expect(errors.Is(err, ErrFallbackLocal)).To(BeTrue())
		Expect(errors.Is(err, cause)).To(BeTrue())
		Expect(err.Error()).To(Equal(cause.Error()))
	})

	It("is not matched by the router error alone", func() {
		Expect(errors.Is(cause, ErrFallbackLocal)).To(BeFalse())
	})
})
