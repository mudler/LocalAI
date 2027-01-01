package lineengine_test

// The batch stub speaks the slot protocol of batch.go:
//
//	INFO batch_slots=<STUB_SLOTS> text_prompt=1, then READY 128 stop
//	GEN/GENT <max_new> ...           a solo request: PT (GENT), the tokens, DONE
//	BGEN/BGENT <slot> <max_new> ...  an admission on the shared lines (PP, the
//	                                 first token, DONE, BADM), then the rest of
//	                                 the tokens in the slot, two per BT window,
//	                                 STUB_TICK ms apart, and BDONE
//	BSTOP <slot>                     ends the slot at its next window
//
// The tokens of a request are tag*10+1, tag*10+2, ... (STUB_N of them), where
// tag comes from a tag=N word in the request line, so two requests in flight
// can be told apart. A request line with logprobs= gets a P line before each
// T line and a BP line before each slot token. A text request (GENT, BGENT)
// reads its payload and its first token is the payload's length. A line with
// "bad" gets a request ERR. STUB_BWAIT=N sends the Nth admission back with
// BWAIT. STUB_BWAIT_END=1 makes the other slots end right after that BWAIT, as
// when a slot finishes while an admission is refused. STUB_DIE=1 makes the
// engine exit after a request's first window.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/lineengine"
)

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

func runBatchStub() {
	var mu sync.Mutex
	out := bufio.NewWriter(os.Stdout)
	say := func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = fmt.Fprintf(out, f+"\n", a...)
		_ = out.Flush()
	}
	slots := envInt("STUB_SLOTS", 2)
	n := envInt("STUB_N", 5)
	tick := time.Duration(envInt("STUB_TICK", 5)) * time.Millisecond
	bwait := envInt("STUB_BWAIT", 0)
	admissions := 0
	die := os.Getenv("STUB_DIE") == "1"
	bwaitEnd := os.Getenv("STUB_BWAIT_END") == "1"
	stops := make([]atomic.Bool, slots)
	// running and ended guard a slot's BDONE, so a slot ended early by
	// STUB_BWAIT_END sends no second one.
	running := make([]bool, slots)
	endSlot := func(slot, produced int, finish string) {
		mu.Lock()
		was := running[slot]
		running[slot] = false
		mu.Unlock()
		if was {
			say("BDONE %d %d %s 12.5 0 0 2", slot, produced, finish)
		}
	}

	say("INFO engine=stub batch_slots=%d text_prompt=1", slots)
	say("READY 128 stop")
	in := bufio.NewReader(os.Stdin)
	for {
		l, err := in.ReadString('\n')
		if err != nil {
			return
		}
		l = strings.TrimRight(l, "\n")
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		cmd := f[0]
		text := strings.HasSuffix(cmd, "T") && cmd != "BT"
		// The words after the slot (batch) and max_new.
		lead := 2
		if strings.HasPrefix(cmd, "B") {
			lead = 3
		}
		tag, lp := 0, false
		payloadLen := -1
		for _, w := range f[min(lead, len(f)):] {
			if v, ok := strings.CutPrefix(w, "tag="); ok {
				tag, _ = strconv.Atoi(v)
			}
			if strings.HasPrefix(w, "logprobs=") {
				lp = true
			}
			if text && payloadLen < 0 && !strings.Contains(w, "=") {
				payloadLen, _ = strconv.Atoi(w)
			}
		}
		if text && payloadLen >= 0 {
			buf := make([]byte, payloadLen)
			if _, err := io.ReadFull(in, buf); err != nil {
				return
			}
		}
		tokens := make([]int, n)
		for i := range tokens {
			tokens[i] = tag*10 + i + 1
		}
		if text {
			tokens[0] = payloadLen
		}
		switch cmd {
		case "QUIT":
			return
		case "STOP":
			continue
		case "BSTOP":
			if s, err := strconv.Atoi(f[1]); err == nil && s >= 0 && s < slots {
				stops[s].Store(true)
			}
			continue
		}
		if strings.Contains(l, "bad") {
			say("ERR context_overflow prompt=9 context=8: the prompt does not fit")
			continue
		}
		emit := func(id int) {
			if lp {
				say("P %d -0.5 %d:-0.5 3:-2", id, id)
			}
			say("T %d", id)
		}
		switch cmd {
		case "GEN", "GENT":
			if text {
				say("PT %d %s", payloadLen, f[1])
			}
			say("PP 1 1")
			for _, t := range tokens {
				emit(t)
			}
			say("DONE %d 7 1.5 2.5 stop 0 0 0", len(tokens))
		case "BGEN", "BGENT":
			slot, _ := strconv.Atoi(f[1])
			maxNew, _ := strconv.Atoi(f[2])
			admissions++
			if admissions == bwait {
				say("BWAIT %d", slot)
				if bwaitEnd {
					for other := range slots {
						if other != slot {
							endSlot(other, 1, "stop")
						}
					}
				}
				continue
			}
			stops[slot].Store(false)
			if text {
				say("PT %d %d", payloadLen, maxNew)
			}
			say("PP 7 7")
			emit(tokens[0])
			say("DONE 1 7 1.5 0.0 length 0 0 3")
			if maxNew <= 1 || len(tokens) == 1 {
				say("BADM %d 0", slot)
				continue
			}
			mu.Lock()
			running[slot] = true
			mu.Unlock()
			say("BADM %d 1", slot)
			go func(slot int, rest []int) {
				produced, finish := 1, "stop"
				for i := 0; i < len(rest); i += 2 {
					time.Sleep(tick)
					mu.Lock()
					live := running[slot]
					mu.Unlock()
					if !live {
						return
					}
					if stops[slot].Load() {
						finish = "cancel"
						break
					}
					w := rest[i:min(i+2, len(rest))]
					words := make([]string, len(w))
					for k, t := range w {
						if lp {
							say("BP %d %d -0.25 %d:-0.25", slot, t, t)
						}
						words[k] = strconv.Itoa(t)
					}
					say("BT %d %s", slot, strings.Join(words, " "))
					produced += len(w)
					if die {
						os.Exit(3)
					}
				}
				endSlot(slot, produced, finish)
			}(slot, append([]int(nil), tokens[1:]...))
		}
	}
}

type slotReq struct {
	tag     int
	lp      bool
	text    string
	extra   string
	maxNew  int
	payload bool
}

func (r slotReq) words() string {
	s := fmt.Sprintf("%d tag=%d", max(r.maxNew, 1), r.tag)
	if r.maxNew == 0 {
		s = fmt.Sprintf("64 tag=%d", r.tag)
	}
	if r.lp {
		s += " logprobs=2"
	}
	if r.extra != "" {
		s += " " + r.extra
	}
	return s
}

func (r slotReq) Line() string {
	if r.payload {
		return fmt.Sprintf("GENT %s %d", r.words(), len(r.text))
	}
	return "GEN " + r.words() + " 1,2,3"
}

func (r slotReq) SlotLine(slot int) string {
	if r.payload {
		return fmt.Sprintf("BGENT %d %s %d", slot, r.words(), len(r.text))
	}
	return fmt.Sprintf("BGEN %d %s 1,2,3", slot, r.words())
}

func (r slotReq) WantsLogprobs() bool { return r.lp }
func (r slotReq) Payload() string     { return r.text }

var basaltProto = lineengine.Protocol{
	LogprobPrefix: "P",
	LogprobFirst:  true,
	ParseLogprob:  lineengine.ParseIDLogprob,
	ParseDone: func(l string) lineengine.Result {
		f := strings.Fields(l)
		n, _ := strconv.Atoi(f[2])
		return lineengine.Result{PromptTokens: n, Finish: f[5]}
	},
}

func batchEngine(env ...string) *lineengine.Engine {
	cfg := config("batch", env...)
	cfg.Batch = true
	cfg.StopResend = 50 * time.Millisecond
	return start(cfg, basaltProto)
}

func ids(ts []lineengine.Token) []int {
	out := make([]int, len(ts))
	for i, t := range ts {
		out[i] = t.ID
	}
	return out
}

var _ = Describe("lineengine batch mode", func() {
	It("reads the slots and INFO facts before READY", func() {
		e := batchEngine()
		Expect(e.Slots()).To(Equal(2))
		Expect(e.Ready().Slots).To(Equal(2))
		Expect(e.Ready().Info).To(HaveKeyWithValue("text_prompt", "1"))
		Expect(e.Ready().Info).To(HaveKeyWithValue("engine", "stub"))
	})

	It("stays solo without Config.Batch", func() {
		e := start(config("batch"), basaltProto)
		Expect(e.Slots()).To(BeZero())
		Expect(e.Ready().Slots).To(Equal(2))
		var got []lineengine.Token
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 1}, func(t lineengine.Token) error {
			got = append(got, t)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(ids(got)).To(Equal([]int{11, 12, 13, 14, 15}))
	})

	It("runs requests in slots at the same time and keeps their tokens apart", func() {
		e := batchEngine("STUB_N=9", "STUB_TICK=20")
		var wg sync.WaitGroup
		got := make([][]int, 2)
		res := make([]lineengine.Result, 2)
		errs := make([]error, 2)
		t0 := time.Now()
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				res[i], errs[i] = e.GenerateBatch(context.Background(), slotReq{tag: i + 1}, func(t lineengine.Token) error {
					got[i] = append(got[i], t.ID)
					return nil
				})
			}()
		}
		wg.Wait()
		// Four windows of 20 ms each: run one after the other they take 160 ms.
		Expect(time.Since(t0)).To(BeNumerically("<", 150*time.Millisecond))
		for i := range 2 {
			Expect(errs[i]).ToNot(HaveOccurred())
			want := make([]int, 9)
			for k := range want {
				want[k] = (i+1)*10 + k + 1
			}
			Expect(got[i]).To(Equal(want))
			Expect(res[i].Finish).To(Equal("stop"))
			Expect(res[i].Produced).To(Equal(9))
			Expect(res[i].PromptTokens).To(Equal(7))
			Expect(res[i].DecodeMS).To(Equal(12.5))
			Expect(res[i].Fields[0]).To(Equal("BDONE"))
		}
		Expect(e.Busy()).To(BeFalse())
	})

	It("queues requests beyond the slot count", func() {
		e := batchEngine("STUB_N=4")
		var wg sync.WaitGroup
		var okN atomic.Int32
		for i := range 5 {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				var got []int
				_, err := e.GenerateBatch(context.Background(), slotReq{tag: i + 1}, func(t lineengine.Token) error {
					got = append(got, t.ID)
					return nil
				})
				Expect(err).ToNot(HaveOccurred())
				Expect(got).To(HaveLen(4))
				Expect(got[0]).To(Equal((i+1)*10 + 1))
				okN.Add(1)
			}()
		}
		wg.Wait()
		Expect(okN.Load()).To(Equal(int32(5)))
	})

	It("ends a request with its admission", func() {
		e := batchEngine()
		var got []int
		res, err := e.GenerateBatch(context.Background(), slotReq{tag: 3, maxNew: 1}, func(t lineengine.Token) error {
			got = append(got, t.ID)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]int{31}))
		Expect(res.Finish).To(Equal("length"))
		Expect(res.PromptTokens).To(Equal(7))
	})

	It("pairs logprob lines that come before their tokens, solo and in slots", func() {
		e := batchEngine("STUB_N=3")
		var got []lineengine.Token
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 2, lp: true}, func(t lineengine.Token) error {
			got = append(got, t)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(ids(got)).To(Equal([]int{21, 22, 23}))
		// The admission's token: a P line.
		Expect(got[0].HasLP).To(BeTrue())
		Expect(got[0].LP).To(Equal(-0.5))
		Expect(got[0].Top).To(Equal([]lineengine.Alt{{ID: 21, LP: -0.5}, {ID: 3, LP: -2}}))
		// The slot's tokens: BP lines.
		for _, t := range got[1:] {
			Expect(t.HasLP).To(BeTrue())
			Expect(t.LP).To(Equal(-0.25))
			Expect(t.Top).To(Equal([]lineengine.Alt{{ID: t.ID, LP: -0.25}}))
		}

		solo := start(config("batch", "STUB_N=2"), basaltProto)
		got = nil
		_, err = solo.Generate(context.Background(), slotReq{tag: 4, lp: true}, func(t lineengine.Token) error {
			got = append(got, t)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(ids(got)).To(Equal([]int{41, 42}))
		Expect(got[1].HasLP).To(BeTrue())
		Expect(got[1].Top[0].ID).To(Equal(42))
	})

	It("drops logprobs that name another token", func() {
		p := basaltProto
		p.ParseLogprob = func(l string, t *lineengine.Token) {
			lineengine.ParseIDLogprob(l, t)
			t.ID = 999
		}
		e := start(config("batch", "STUB_N=2"), p)
		var got []lineengine.Token
		_, err := e.Generate(context.Background(), slotReq{tag: 1, lp: true}, func(t lineengine.Token) error {
			got = append(got, t)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(ids(got)).To(Equal([]int{11, 12}))
		Expect(got[0].HasLP).To(BeFalse())
	})

	It("sends a text prompt after the request line", func() {
		e := batchEngine("STUB_N=3")
		var got []int
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 1, payload: true, text: "héllo\nworld"},
			func(t lineengine.Token) error {
				got = append(got, t.ID)
				return nil
			})
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]int{len("héllo\nworld"), 12, 13}))

		solo := start(config("batch", "STUB_N=2"), basaltProto)
		got = nil
		_, err = solo.Generate(context.Background(), slotReq{tag: 1, payload: true, text: "abc"}, func(t lineengine.Token) error {
			got = append(got, t.ID)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]int{3, 12}))
		// The stream is in step after the payload.
		got = nil
		_, err = solo.Generate(context.Background(), slotReq{tag: 2}, func(t lineengine.Token) error {
			got = append(got, t.ID)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]int{21, 22}))
	})

	It("stops one slot and lets the other finish", func() {
		e := batchEngine("STUB_N=11", "STUB_TICK=15")
		boom := errors.New("enough")
		var wg sync.WaitGroup
		var stoppedErr error
		var stoppedN int
		var full []int
		wg.Add(2)
		go func() {
			defer GinkgoRecover()
			defer wg.Done()
			_, stoppedErr = e.GenerateBatch(context.Background(), slotReq{tag: 1}, func(t lineengine.Token) error {
				stoppedN++
				if stoppedN == 2 {
					return boom
				}
				return nil
			})
		}()
		go func() {
			defer GinkgoRecover()
			defer wg.Done()
			_, err := e.GenerateBatch(context.Background(), slotReq{tag: 2}, func(t lineengine.Token) error {
				full = append(full, t.ID)
				return nil
			})
			Expect(err).ToNot(HaveOccurred())
		}()
		wg.Wait()
		Expect(errors.Is(stoppedErr, boom)).To(BeTrue())
		Expect(stoppedN).To(Equal(2))
		Expect(full).To(HaveLen(11))

		// The stopped slot serves the next request.
		var got []int
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 3}, func(t lineengine.Token) error {
			got = append(got, t.ID)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(HaveLen(11))
	})

	It("stops a cancelled request in its slot", func() {
		e := batchEngine("STUB_N=21", "STUB_TICK=10")
		ctx, cancel := context.WithCancel(context.Background())
		n := 0
		res, err := e.GenerateBatch(ctx, slotReq{tag: 1}, func(t lineengine.Token) error {
			n++
			if n == 3 {
				cancel()
			}
			return nil
		})
		Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		Expect(res.Finish).To(Equal("cancel"))
		Expect(n).To(BeNumerically("<", 21))
		Expect(e.Alive()).To(BeTrue())
		_, err = e.GenerateBatch(context.Background(), slotReq{tag: 2}, noop)
		Expect(err).ToNot(HaveOccurred())
	})

	It("never sends a request cancelled while it waits for a slot", func() {
		e := batchEngine("STUB_SLOTS=1", "STUB_N=9", "STUB_TICK=20")
		go func() {
			defer GinkgoRecover()
			_, _ = e.GenerateBatch(context.Background(), slotReq{tag: 1}, noop)
		}()
		Eventually(e.Busy).Should(BeTrue())
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := e.GenerateBatch(ctx, slotReq{tag: 2}, noop)
		Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
	})

	It("returns a request error and keeps serving", func() {
		e := batchEngine()
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 1, extra: "bad"}, noop)
		var re *lineengine.RequestError
		Expect(errors.As(err, &re)).To(BeTrue())
		Expect(re.Msg).To(HavePrefix("context_overflow prompt=9"))
		Expect(err).To(MatchError(HavePrefix("stub engine: context_overflow")))
		Expect(e.Alive()).To(BeTrue())
		_, err = e.GenerateBatch(context.Background(), slotReq{tag: 1}, noop)
		Expect(err).ToNot(HaveOccurred())

		_, err = e.Generate(context.Background(), slotReq{tag: 1, extra: "bad"}, noop)
		Expect(errors.As(err, &re)).To(BeTrue())
	})

	It("refuses a request the engine has no room for while nothing else runs", func() {
		e := batchEngine("STUB_BWAIT=1", "STUB_N=7", "STUB_TICK=15")
		// Alone, a request the engine has no room for cannot wait for room.
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 1}, noop)
		Expect(errors.Is(err, lineengine.ErrNoRoom)).To(BeTrue())
	})

	It("waits for a slot to end after BWAIT", func() {
		e := batchEngine("STUB_BWAIT=2", "STUB_N=7", "STUB_TICK=15")
		started := make(chan struct{})
		var firstEnd time.Time
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer GinkgoRecover()
			defer wg.Done()
			once := sync.Once{}
			_, err := e.GenerateBatch(context.Background(), slotReq{tag: 1}, func(lineengine.Token) error {
				once.Do(func() { close(started) })
				return nil
			})
			firstEnd = time.Now()
			Expect(err).ToNot(HaveOccurred())
		}()
		<-started
		var got []int
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 2}, func(t lineengine.Token) error {
			got = append(got, t.ID)
			return nil
		})
		admitted := time.Now()
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]int{21, 22, 23, 24, 25, 26, 27}))
		wg.Wait()
		// The second request ran only after the first one ended.
		Expect(admitted.After(firstEnd)).To(BeTrue())
	})

	It("admits a request again when a slot ends right after its BWAIT", func() {
		// The slot may end while the refused admission is still on its way
		// back. That end is the room the request waits for, so it must not
		// be missed: the request is admitted again at once.
		for i := range 30 {
			e := batchEngine("STUB_BWAIT=2", "STUB_BWAIT_END=1", "STUB_N=41", "STUB_TICK=5")
			started := make(chan struct{})
			firstDone := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				once := sync.Once{}
				_, err := e.GenerateBatch(context.Background(), slotReq{tag: 1}, func(lineengine.Token) error {
					once.Do(func() { close(started) })
					return nil
				})
				firstDone <- err
			}()
			<-started
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			var got []int
			_, err := e.GenerateBatch(ctx, slotReq{tag: 2}, func(t lineengine.Token) error {
				got = append(got, t.ID)
				return nil
			})
			cancel()
			Expect(err).ToNot(HaveOccurred(), "iteration %d", i)
			Expect(got).To(HaveLen(41), "iteration %d", i)
			Expect(<-firstDone).ToNot(HaveOccurred())
			e.Close()
		}
	})

	It("fails every request when the engine dies in a slot", func() {
		e := batchEngine("STUB_DIE=1", "STUB_N=5")
		_, err := e.GenerateBatch(context.Background(), slotReq{tag: 1}, noop)
		Expect(errors.Is(err, lineengine.ErrEngineDied)).To(BeTrue())
		_, err = e.GenerateBatch(context.Background(), slotReq{tag: 2}, noop)
		Expect(errors.Is(err, lineengine.ErrEngineDied)).To(BeTrue())
	})

	It("parses slot DONE lines", func() {
		r := lineengine.ParseSlotDone("BDONE 1 9 length 33.5 2 3 4")
		Expect(r.Produced).To(Equal(9))
		Expect(r.Finish).To(Equal("length"))
		Expect(r.DecodeMS).To(Equal(33.5))
		Expect(lineengine.ParseSlotDone("BDONE")).To(Equal(lineengine.Result{}))
	})

	It("parses id logprob lines", func() {
		var t lineengine.Token
		lineengine.ParseIDLogprob("P 5 -1.5 5:-1.5 7:-2 junk", &t)
		Expect(t.ID).To(Equal(5))
		Expect(t.HasLP).To(BeTrue())
		Expect(t.Top).To(Equal([]lineengine.Alt{{ID: 5, LP: -1.5}, {ID: 7, LP: -2}}))
		lineengine.ParseIDLogprob("P 5 nan", &t)
		Expect(t.HasLP).To(BeFalse())
		Expect(t.Top).To(BeNil())
	})
})
