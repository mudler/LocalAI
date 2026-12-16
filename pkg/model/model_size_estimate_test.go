// SPDX-License-Identifier: MIT
package model

import (
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Model size estimate", func() {
	It("is not computed for a model that is already loaded", func() {
		ml := NewModelLoader(&system.SystemState{})
		cached := NewModelWithClient("cached", "unused", &diagnosticsHealthyBackend{})
		cached.MarkHealthy()
		ml.store.Set("cached", cached)

		calls := 0
		estimate := func() int64 {
			calls++
			return 1 << 30
		}
		for range 3 {
			got, err := ml.Load(WithModelID("cached"), WithModelSizeEstimate(estimate))
			Expect(err).NotTo(HaveOccurred())
			Expect(got).NotTo(BeNil())
		}
		Expect(calls).To(BeZero())
	})

	It("keeps WithModelSizeBytes as a fixed estimate", func() {
		o := NewOptions(WithModelSizeBytes(42))
		Expect(o.modelSize).NotTo(BeNil())
		Expect(o.modelSize()).To(Equal(int64(42)))
	})
})
