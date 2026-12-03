package application

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("an event that the triggers could not take", func() {
	// The add-on sees the error and reports the change again.
	It("reaches the subscribers once, with the attempt that succeeds", func() {
		m, t := &fakeEventAddons{}, &fakeEventTriggers{err: errors.New("the store is away")}
		h := emitHarness(m, t)
		Expect(h.Emit(context.Background(), emitCall())).NotTo(Succeed())
		Consistently(m.count, 50*time.Millisecond).Should(BeZero())
		t.err = nil
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Eventually(m.count).Should(Equal(1))
		Consistently(m.count, 50*time.Millisecond).Should(Equal(1))
	})
})
