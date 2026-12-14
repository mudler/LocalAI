// SPDX-License-Identifier: MIT

package hosttelemetry

import (
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Live inference observer", func() {
	It("counts buffered output without changing TTFT, usage, or prompt accounting", func() {
		h, c := newHub()
		start := c.now()
		o := h.ObserveRequest("n", "m", start, true)
		o.Reply(&pb.Reply{PromptTokens: 100}, true, c.now())
		c.add(time.Second)
		Expect(h.Live("n", "m").Generating).To(HaveValue(BeZero()))
		for _, n := range []int32{1, 1, 5, 3, 8} {
			o.Reply(&pb.Reply{ProgressTokens: n, ProgressOnly: true}, true, c.now())
			c.add(time.Second)
		}
		c.add(4 * time.Second)
		point := h.Live("n", "m")
		Expect(point.OutputTPS).To(HaveValue(Equal(0.8)))
		Expect(point.Generating).To(HaveValue(Equal(1)))
		o.Reply(&pb.Reply{ProgressTokens: 8, ChatDeltas: []*pb.ChatDelta{{ReasoningContent: "x"}}}, true, c.now())
		o.Reply(&pb.Reply{Tokens: 8, CachedTokens: 10, TimingPromptProcessing: 100, TimingTokenGeneration: 9000}, true, c.now())
		s, ok := o.Finish(c.now())
		Expect(ok).To(BeTrue())
		Expect(s.CompletionTokens).To(Equal(8))
		Expect(s.PromptTokens).To(Equal(90))
		Expect(s.TTFT).To(Equal(10 * time.Second))
		Expect(h.Live("n", "").Generating).To(HaveValue(BeZero()))
		c.add(time.Second)
		Expect(h.Live("n", "").OutputTPS).To(HaveValue(Equal(0.8)))
	})

	It("reconciles final usage before applying the historical first-token adjustment", func() {
		h, c := newHub()
		o := h.ObserveRequest("n", "m", c.now(), true)
		o.Reply(&pb.Reply{ProgressTokens: 4, Message: []byte("a")}, true, c.now())
		c.add(time.Second)
		o.Reply(&pb.Reply{Tokens: 6}, true, c.now())
		s, ok := o.Finish(c.now())
		Expect(ok).To(BeTrue())
		Expect(s.CompletionTokens).To(Equal(5))
		c.add(9 * time.Second)
		Expect(h.Live("n", "m").OutputTPS).To(HaveValue(Equal(0.6)))
	})

	It("leaves the count unknown until a non-streaming request finishes", func() {
		h, c := newHub()
		o := h.ObserveRequest("n", "m", c.now(), false)
		c.add(10 * time.Second)
		p := h.Live("n", "m")
		Expect(p.InFlight).To(HaveValue(Equal(1)))
		Expect(p.Generating).To(BeNil())
		Expect(p.OutputTPS).To(BeNil())
		o.Reply(&pb.Reply{Tokens: 50, TimingTokenGeneration: 1000}, false, c.now())
		s, ok := o.Finish(c.now())
		Expect(ok).To(BeTrue())
		Expect(s.CompletionTokens).To(Equal(50))
		c.add(time.Second)
		p = h.Live("n", "m")
		Expect(p.Generating).To(HaveValue(BeZero()))
		Expect(p.OutputTPS).To(BeNil())
	})

	It("retains buffered tokens after cancellation without adding a historical sample", func() {
		h, c := newHub()
		o := h.ObserveRequest("n", "m", c.now(), true)
		o.Reply(&pb.Reply{ProgressTokens: 4, ProgressOnly: true}, true, c.now())
		c.add(time.Second)
		_, ok := o.Abandon(c.now())
		Expect(ok).To(BeFalse())
		c.add(9 * time.Second)
		point := h.Live("n", "m")
		Expect(point.Generating).To(HaveValue(BeZero()))
		Expect(point.InFlight).To(HaveValue(BeZero()))
		Expect(point.OutputTPS).To(HaveValue(Equal(0.4)))
	})
})
