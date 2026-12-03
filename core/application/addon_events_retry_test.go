package application

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
)

var _ = Describe("the attempts of a delivery", func() {
	BeforeEach(func() {
		saved := deliveryBackoff
		DeferCleanup(func() { deliveryBackoff = saved })
		deliveryBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	})

	It("end at once when the add-on cannot take the event", func() {
		for _, permanent := range []error{
			addonruntime.ErrUndeliverable,
			addonruntime.ErrDenied,
			&addonruntime.Refusal{Status: 400, Reason: "no"},
		} {
			m := &fakeEventAddons{deliver: func(context.Context) error { return fmt.Errorf("deliver: %w", permanent) }}
			Expect(emitHarness(m, &fakeEventTriggers{}).Emit(context.Background(), emitCall())).To(Succeed())
			Eventually(m.count).Should(Equal(1))
			Consistently(m.count, 50*time.Millisecond).Should(Equal(1), "%v", permanent)
		}
	})

	It("go on while the request was not sent", func() {
		m := &fakeEventAddons{deliver: func(context.Context) error { return addonruntime.ErrNotSent }}
		Expect(emitHarness(m, &fakeEventTriggers{}).Emit(context.Background(), emitCall())).To(Succeed())
		Eventually(m.count).Should(Equal(4))
	})

	It("stop with the application, which waits for the one that runs", func() {
		deliveryBackoff = []time.Duration{time.Hour}
		running := make(chan struct{})
		ended := make(chan struct{})
		m := &fakeEventAddons{deliver: func(ctx context.Context) error {
			close(running)
			<-ctx.Done()
			time.Sleep(20 * time.Millisecond)
			close(ended)
			return ctx.Err()
		}}
		h := emitHarness(m, &fakeEventTriggers{})
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Eventually(running).Should(BeClosed())
		stopped := make(chan struct{})
		go func() { h.runs.stop(); close(stopped) }()
		Eventually(stopped).Should(BeClosed())
		Expect(ended).To(BeClosed(), "stop returned before the delivery ended")
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Consistently(m.count, 50*time.Millisecond).Should(Equal(1), "a delivery started after the stop")
	})

	It("stop when the context of the application ends", func() {
		deliveryBackoff = []time.Duration{time.Hour}
		base, cancel := context.WithCancel(context.Background())
		m := &fakeEventAddons{deliver: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
		h := emitHarness(m, &fakeEventTriggers{})
		h.base = base
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Eventually(m.count).Should(Equal(1))
		cancel()
		waited := make(chan struct{})
		go func() { h.runs.wg.Wait(); close(waited) }()
		Eventually(waited).Should(BeClosed())
	})
})
