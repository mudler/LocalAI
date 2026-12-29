// SPDX-License-Identifier: MIT
package contract_test

import (
	. "github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the thread context options of a connector kind", func() {
	kind := ConnectorKind{ID: "x", Options: []ConnectorOption{
		{ID: HistoryMessagesOption, Default: "m30", Values: []ConnectorOptionValue{{ID: "m30"}, {ID: "unlimited"}}},
		{ID: HistoryBytesOption, Default: "k8", Values: []ConnectorOptionValue{{ID: "k8"}, {ID: "unlimited"}}},
	}}

	It("means no choice when the binding chose nothing", func() {
		m, b := kind.ThreadContextLimits(nil)
		Expect([]int{m, b}).To(Equal([]int{0, 0}))
	})

	It("reads a count and a size in KiB", func() {
		m, b := kind.ThreadContextLimits(map[string]string{"threadMessages": "m100", "threadBytes": "k32"})
		Expect([]int{m, b}).To(Equal([]int{100, 32 << 10}))
	})

	It("reads unlimited as HistoryUnlimited", func() {
		m, b := kind.ThreadContextLimits(map[string]string{"threadMessages": "unlimited", "threadBytes": "unlimited"})
		Expect([]int{m, b}).To(Equal([]int{HistoryUnlimited, HistoryUnlimited}))
	})

	It("treats a value that does not parse or is out of range as no choice", func() {
		for _, v := range []string{"", "m", "m0", "m201", "x30", "30", "m-1", "k8"} {
			m, _ := kind.ThreadContextLimits(map[string]string{"threadMessages": v})
			Expect(m).To(BeZero(), v)
		}
		_, b := kind.ThreadContextLimits(map[string]string{"threadBytes": "k257"})
		Expect(b).To(BeZero())
	})

	It("ignores options that the kind does not declare", func() {
		m, b := ConnectorKind{ID: "y"}.ThreadContextLimits(map[string]string{"threadMessages": "unlimited", "threadBytes": "unlimited"})
		Expect([]int{m, b}).To(Equal([]int{0, 0}))
	})
})
