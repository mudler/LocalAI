package carrier_test

import (
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/carrier"
	"github.com/mudler/LocalAI/core/services/messaging/messagingtest"
)

var _ = Describe("LocalBus", func() {
	messagingtest.RunBroadcasterConformance(func() messagingtest.Carrier {
		bus := carrier.NewLocalBus()
		return messagingtest.Carrier{Bus: bus, Peer: bus, Cleanup: bus.Close, Dropped: bus.Dropped}
	})

	It("is a valid floor of the broadcaster holder, alone", func() {
		bus := carrier.NewLocalBus()
		holder, err := carrier.NewBroadcaster(carrier.BroadcasterOptions{Floor: bus.Bus()})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(holder.Close)
		Expect(holder.Unready()).To(Succeed())

		got := make(chan []byte, 1)
		_, err = holder.Subscribe("staging.m1.progress", func(b []byte) { got <- b })
		Expect(err).ToNot(HaveOccurred())
		Expect(holder.Publish("staging.m1.progress", map[string]int{"n": 1})).To(Succeed())
		Eventually(got, 5*time.Second).Should(Receive(MatchJSON(`{"n":1}`)))
	})

	It("delivers to one subscriber in the order of the publishes", func() {
		bus := carrier.NewLocalBus()
		DeferCleanup(bus.Close)
		var (
			mu  sync.Mutex
			got []string
		)
		_, err := bus.Subscribe("state.s1", func(b []byte) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, string(b))
		})
		Expect(err).ToNot(HaveOccurred())
		want := make([]string, 0, 200)
		for i := range 200 {
			Expect(bus.Publish("state.s1", i)).To(Succeed())
			want = append(want, string(rune('0'+i/100))+string(rune('0'+i/10%10))+string(rune('0'+i%10)))
		}
		Eventually(func() int { mu.Lock(); defer mu.Unlock(); return len(got) }, 5*time.Second).Should(Equal(200))
		mu.Lock()
		defer mu.Unlock()
		for i, g := range got {
			Expect(g).To(Equal(trimZeros(want[i])), "position %d", i)
		}
	})

	It("lets a handler publish, and does not make a publisher wait for a slow subscriber", func() {
		bus := carrier.NewLocalBus()
		DeferCleanup(bus.Close)
		release := make(chan struct{})
		DeferCleanup(func() { close(release) })
		_, err := bus.Subscribe("state.slow", func([]byte) { <-release })
		Expect(err).ToNot(HaveOccurred())
		echoed := make(chan struct{}, 1)
		_, err = bus.Subscribe("state.echo", func([]byte) { echoed <- struct{}{} })
		Expect(err).ToNot(HaveOccurred())
		_, err = bus.Subscribe("state.ask", func([]byte) {
			defer GinkgoRecover()
			Expect(bus.Publish("state.echo", "x")).To(Succeed())
		})
		Expect(err).ToNot(HaveOccurred())

		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			for range 10 {
				Expect(bus.Publish("state.slow", "x")).To(Succeed())
			}
			Expect(bus.Publish("state.ask", "x")).To(Succeed())
		}()
		Eventually(done, 5*time.Second).Should(BeClosed())
		Eventually(echoed, 5*time.Second).Should(Receive())
		Expect(bus.Dropped()).To(BeZero())
	})

	It("drops for a subscriber that does not read, counts it, and keeps the others", func() {
		bus := carrier.NewLocalBus()
		DeferCleanup(bus.Close)
		release := make(chan struct{})
		DeferCleanup(func() { close(release) })
		_, err := bus.Subscribe("state.full", func([]byte) { <-release })
		Expect(err).ToNot(HaveOccurred())
		var (
			mu sync.Mutex
			n  int
		)
		_, err = bus.Subscribe("state.full", func([]byte) { mu.Lock(); n++; mu.Unlock() })
		Expect(err).ToNot(HaveOccurred())

		// One broadcast sits in the blocked handler and the queue holds the next
		// ones; what does not fit is dropped for that subscriber only.
		const sent = 1024 + 50
		for range sent {
			Expect(bus.Publish("state.full", "x")).To(Succeed())
			// The reading subscriber must keep up, so that only the blocked one drops.
			Eventually(func() bool { mu.Lock(); defer mu.Unlock(); return n > 0 }, 5*time.Second).Should(BeTrue())
		}
		Eventually(func() int { mu.Lock(); defer mu.Unlock(); return n }, 5*time.Second).Should(Equal(sent))
		Expect(bus.Dropped()).To(BeNumerically(">=", 49))
		Expect(bus.Dropped()).To(BeNumerically("<=", 50))
	})

	It("carries nothing after Close", func() {
		bus := carrier.NewLocalBus()
		got := make(chan struct{}, 1)
		_, err := bus.Subscribe("state.s2", func([]byte) { got <- struct{}{} })
		Expect(err).ToNot(HaveOccurred())
		bus.Close()
		Expect(bus.Publish("state.s2", "x")).To(Succeed())
		_, err = bus.Subscribe("state.s2", func([]byte) { got <- struct{}{} })
		Expect(err).ToNot(HaveOccurred())
		Expect(bus.Publish("state.s2", "x")).To(Succeed())
		Consistently(got, 300*time.Millisecond).ShouldNot(Receive())
	})
})

// trimZeros turns "007" into "7", the JSON of the number.
func trimZeros(s string) string {
	for len(s) > 1 && s[0] == '0' {
		s = s[1:]
	}
	return s
}
