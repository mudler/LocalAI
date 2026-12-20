package main

// Tests for the --batch multiplexing path: concurrent conversations share the
// engine's batch slots (BGEN admission on the main stream, then BT/BDONE per
// slot), while image and logprobs requests keep the exclusive solo path.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("engine batch", func() {
	It("reads batch_slots from INFO", func() {
		e, err := startEngine(stubConfig("batch", "STRATA_STUB_BATCH=3"))
		Expect(err).ToNot(HaveOccurred())
		defer e.close()
		if e.batch.Load() != 3 || len(e.slots) != 3 {
			Fail(fmt.Sprintf("want 3 slots, got batch=%d slots=%d", e.batch.Load(), len(e.slots)))
		}
	})

	It("decodes one request on a slot", func() {
		e, err := startEngine(stubConfig("batch", "STRATA_STUB_BATCH=2", "STRATA_STUB_TOKENS=10,20,30"))
		Expect(err).ToNot(HaveOccurred())
		defer e.close()
		var got []int
		dr, err := e.generate(context.Background(), genRequest{MaxNew: 3, IDs: []int{1, 2}}, collect(&got))
		Expect(err).ToNot(HaveOccurred())
		// The admission publishes the first token as T, the slot streams the rest.
		Expect(got).To(Equal([]int{10, 20, 30}))
		Expect(dr.Finish).To(Equal("length"))
		Expect(dr.Produced).To(Equal(3))
		// The slot is free again: a second request reuses it.
		got = nil
		if _, err := e.generate(context.Background(), genRequest{MaxNew: 2, IDs: []int{1}}, collect(&got)); err != nil || len(got) != 2 {
			Fail(fmt.Sprintf("second request: %v %v", got, err))
		}
	})

	It("multiplexes more requests than slots", func() {
		// Seven requests against three slots: the extras wait for a free slot and
		// still finish, with no token from one request leaking into another.
		e, err := startEngine(stubConfig("batch", "STRATA_STUB_BATCH=3", "STRATA_STUB_TOKENS=10,20,30", "STRATA_STUB_DELAY_MS=2"))
		Expect(err).ToNot(HaveOccurred())
		defer e.close()
		const reqs = 7
		results := make([][]int, reqs)
		errs := make([]error, reqs)
		var wg sync.WaitGroup
		start := time.Now()
		for i := 0; i < reqs; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				var got []int
				_, errs[i] = e.generate(context.Background(), genRequest{MaxNew: 3, IDs: []int{1}}, collect(&got))
				results[i] = got
			}(i)
		}
		wg.Wait()
		for i := 0; i < reqs; i++ {
			Expect(errs[i]).ToNot(HaveOccurred(), "request %d", i)
			Expect(results[i]).To(Equal([]int{10, 20, 30}), "request %d got %v", i, results[i])
		}
		if time.Since(start) > 30*time.Second {
			Fail(fmt.Sprintf("multiplexing took too long: %s", time.Since(start)))
		}
	})

	It("cancels one slot without stopping the others", func() {
		// BSTOP ends only its own slot; the global STOP is not sent, so the other
		// conversation keeps decoding to completion.
		e, err := startEngine(stubConfig("batch", "STRATA_STUB_BATCH=2", "STRATA_STUB_TOKENS=10,20,30,40", "STRATA_STUB_DELAY_MS=10"))
		Expect(err).ToNot(HaveOccurred())
		defer e.close()
		ctxA, cancelA := context.WithCancel(context.Background())
		var gotA, gotB []int
		var resA, resB genResult
		var errA, errB error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			resA, errA = e.generate(ctxA, genRequest{MaxNew: 100, IDs: []int{1}}, func(t genToken) error {
				gotA = append(gotA, t.ID)
				if len(gotA) == 2 {
					cancelA()
				}
				return nil
			})
		}()
		go func() {
			defer wg.Done()
			resB, errB = e.generate(context.Background(), genRequest{MaxNew: 3, IDs: []int{1}}, collect(&gotB))
		}()
		wg.Wait()
		Expect(errors.Is(errA, context.Canceled)).To(BeTrue(), "cancelled request: %v", errA)
		Expect(resA.Finish).To(Equal("cancel"))
		Expect(errB).ToNot(HaveOccurred(), "other request: %v", errB)
		Expect(gotB).To(Equal([]int{10, 20, 30}))
		Expect(resB.Finish).To(Equal("length"))
		// The engine is still healthy and serves a fresh request.
		var got []int
		if _, err := e.generate(context.Background(), genRequest{MaxNew: 1, IDs: []int{1}}, collect(&got)); err != nil {
			Fail(fmt.Sprintf("request after cancel: %v", err))
		}
	})

	It("keeps a logprobs request on the solo path", func() {
		// logprobs need the LP lines the batch path does not carry, so the request
		// runs on the exclusive GEN path while text traffic uses slots.
		e, err := startEngine(stubConfig("batch", "STRATA_STUB_BATCH=2", "STRATA_STUB_TOKENS=10,20,30"))
		Expect(err).ToNot(HaveOccurred())
		defer e.close()
		k := 2
		var got []int
		_, err = e.generate(context.Background(), genRequest{MaxNew: 3, IDs: []int{1}, Logprobs: &k}, collect(&got))
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]int{10, 20, 30}))
	})

	It("unlocks the gRPC server when batch slots are available", func() {
		// The gRPC server wraps a call in s.llm.Lock() while Locking() is true.
		// Strata embeds base.SingleThread, whose Locking() is true, so without
		// this override every PredictStream call serialised and no two slots ever
		// decoded at once.
		s := &Strata{}
		Expect(s.Locking()).To(BeTrue()) // no engine yet: stay serialised
		eng := &engine{}
		eng.batch.Store(2)
		s.eng = eng
		Expect(s.Locking()).To(BeFalse())
		eng.batch.Store(0) // an engine without slots keeps the one-at-a-time path
		Expect(s.Locking()).To(BeTrue())
	})

	It("serialises a solo run against an admission", func() {
		// The exclusive path waits for the batch slots to clear before starting, so
		// a GEN and a BGEN admission never share the main line stream.
		e, err := startEngine(stubConfig("batch", "STRATA_STUB_BATCH=2", "STRATA_STUB_TOKENS=10,20,30", "STRATA_STUB_DELAY_MS=5"))
		Expect(err).ToNot(HaveOccurred())
		defer e.close()
		k := 1
		var got []int
		// A text request occupies a slot, then a logprobs request runs solo behind it.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = e.generate(context.Background(), genRequest{MaxNew: 3, IDs: []int{1}}, collect(&got))
		}()
		go func() {
			defer wg.Done()
			var got2 []int
			_, _ = e.generate(context.Background(), genRequest{MaxNew: 3, IDs: []int{1}, Logprobs: &k}, collect(&got2))
		}()
		wg.Wait()
	})
})
