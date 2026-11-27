package worker

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

// fakeReadBytes stands in for /proc/<pid>/io: the bytes the backend read from
// storage so far, set by the spec.
type fakeReadBytes struct {
	mu    sync.Mutex
	bytes int64
	ok    bool
}

func (f *fakeReadBytes) set(n int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bytes, f.ok = n, true
}

func (f *fakeReadBytes) read(int) (int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bytes, f.ok
}

func progressOf(s *backendSupervisor, id string) (workerctl.OperationProgress, bool) {
	reply := s.serveOperations(context.Background(), workerctl.OperationRequest{Renew: []string{id}})
	p, ok := reply.Progress[id]
	return p, ok
}

var _ = Describe("Load operation progress", func() {
	var (
		s    *backendSupervisor
		io   *fakeReadBytes
		base time.Time
	)

	BeforeEach(func() {
		s, _ = newOperationSupervisor(nil)
		io = &fakeReadBytes{}
		s.readBytesFn = io.read
		s.pidOf = func(*backendProcess) int { return 4242 }
		base = time.Now()
	})

	It("reports no hint before the backend read anything", func() {
		s.sampleOperationProgress(context.Background(), base)
		p, ok := progressOf(s, "gen-1")
		Expect(ok).To(BeTrue())
		Expect(p.WeightsRead).To(BeFalse())
	})

	It("hints that the weights are read when the reads grew and then went flat", func() {
		io.set(1 << 30)
		s.sampleOperationProgress(context.Background(), base)
		io.set(8 << 30)
		s.sampleOperationProgress(context.Background(), base.Add(2*time.Second))
		p, _ := progressOf(s, "gen-1")
		Expect(p.WeightsRead).To(BeFalse(), "still reading")
		Expect(p.ReadBytes).To(Equal(int64(8 << 30)))

		s.sampleOperationProgress(context.Background(), base.Add(2*time.Second+weightsReadQuiet))
		p, _ = progressOf(s, "gen-1")
		Expect(p.WeightsRead).To(BeTrue())

		// Reading again (a second shard, an mmproj) clears the hint.
		io.set(9 << 30)
		s.sampleOperationProgress(context.Background(), base.Add(4*time.Second+weightsReadQuiet))
		p, _ = progressOf(s, "gen-1")
		Expect(p.WeightsRead).To(BeFalse())
	})

	It("gives no hint where the I/O of the process cannot be read", func() {
		s.sampleOperationProgress(context.Background(), base)
		s.sampleOperationProgress(context.Background(), base.Add(time.Minute))
		p, _ := progressOf(s, "gen-1")
		Expect(p.WeightsRead).To(BeFalse())
		Expect(p.ReadBytes).To(BeZero())
	})

	It("reports progress only for operations it knows", func() {
		reply := s.serveOperations(context.Background(), workerctl.OperationRequest{Renew: []string{"other"}})
		Expect(reply.Progress).ToNot(HaveKey("other"))
		Expect(reply.Unknown).To(ConsistOf("other"))
	})
})
