package sandbox_test

import (
	"errors"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Stage", func() {
	BeforeEach(func() {
		oldTick, oldWarn, oldEvery := sandbox.StageTick, sandbox.StageWarnAfter, sandbox.StageWarnEvery
		sandbox.StageTick, sandbox.StageWarnAfter, sandbox.StageWarnEvery = 5*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond
		DeferCleanup(func() { sandbox.StageTick, sandbox.StageWarnAfter, sandbox.StageWarnEvery = oldTick, oldWarn, oldEvery })
	})

	It("calls tick while the stage runs and never after End returns", func() {
		var mu sync.Mutex
		var ticks []time.Duration
		st := sandbox.StartStage("copy", func(d time.Duration) {
			mu.Lock()
			ticks = append(ticks, d)
			mu.Unlock()
		})
		Eventually(func() int { mu.Lock(); defer mu.Unlock(); return len(ticks) }).Should(BeNumerically(">=", 2))
		took := st.End(nil)
		Expect(took).To(BeNumerically(">", 0))
		mu.Lock()
		n := len(ticks)
		mu.Unlock()
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		Expect(ticks).To(HaveLen(n))
		Expect(ticks[len(ticks)-1]).To(BeNumerically(">=", ticks[0]))
	})

	It("tells a slow stage while it is still running, and a quick one not at all", func() {
		var mu sync.Mutex
		var slow []string
		old := sandbox.OnSlowStage
		sandbox.OnSlowStage = func(name string, _ time.Duration) {
			mu.Lock()
			slow = append(slow, name)
			mu.Unlock()
		}
		DeferCleanup(func() { sandbox.OnSlowStage = old })
		quick := sandbox.StartStage("quick", nil)
		quick.End(nil)
		long := sandbox.StartStage("long", nil)
		Eventually(func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), slow...) }).Should(ContainElement("long"))
		long.End(errors.New("boom"))
		mu.Lock()
		defer mu.Unlock()
		Expect(slow).NotTo(ContainElement("quick"))
	})

	It("can be ended twice", func() {
		st := sandbox.StartStage("x", nil)
		st.End(nil)
		Expect(func() { st.End(nil) }).NotTo(Panic())
	})
})
