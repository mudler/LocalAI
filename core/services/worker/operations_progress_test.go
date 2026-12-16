package worker

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeLoadProgress stands in for the backend's LoadProgress RPC.
type fakeLoadProgress struct {
	mu    sync.Mutex
	resp  *pb.LoadProgressResponse
	err   error
	calls int
}

func (f *fakeLoadProgress) set(resp *pb.LoadProgressResponse, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resp, f.err = resp, err
}

func (f *fakeLoadProgress) call(context.Context, string) (*pb.LoadProgressResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.resp, f.err
}

func (f *fakeLoadProgress) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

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
		Expect(p.LoadProgress).To(BeNil())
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

var _ = Describe("Load progress from the backend", func() {
	var (
		s    *backendSupervisor
		lp   *fakeLoadProgress
		base time.Time
	)

	BeforeEach(func() {
		s, _ = newOperationSupervisor(nil)
		s.readBytesFn = func(int) (int64, bool) { return 0, false }
		s.pidOf = func(*backendProcess) int { return 4242 }
		s.mu.Lock()
		s.processes["model#0"].serving = true
		s.mu.Unlock()
		lp = &fakeLoadProgress{}
		s.loadProgressFn = lp.call
		base = time.Now()
	})

	It("forwards the progress the backend reports in the renew reply", func() {
		lp.set(&pb.LoadProgressResponse{Reported: true, Progress: 0.25, Stage: "text_model"}, nil)
		s.sampleOperationProgress(context.Background(), base)
		p, _ := progressOf(s, "gen-1")
		Expect(p.LoadProgress).ToNot(BeNil())
		Expect(*p.LoadProgress).To(BeNumerically("~", 0.25, 1e-6))
		Expect(p.LoadStage).To(Equal("text_model"))

		lp.set(&pb.LoadProgressResponse{Reported: true, Progress: 0.5, Stage: "text_model"}, nil)
		s.sampleOperationProgress(context.Background(), base.Add(2*time.Second))
		p, _ = progressOf(s, "gen-1")
		Expect(*p.LoadProgress).To(BeNumerically("~", 0.5, 1e-6))
	})

	It("reports nothing while the backend has no progress to report", func() {
		lp.set(&pb.LoadProgressResponse{Reported: false}, nil)
		s.sampleOperationProgress(context.Background(), base)
		p, _ := progressOf(s, "gen-1")
		Expect(p.LoadProgress).To(BeNil())
	})

	It("stops asking a backend that does not implement the RPC", func() {
		lp.set(nil, status.Error(codes.Unimplemented, "method LoadProgress not implemented"))
		s.sampleOperationProgress(context.Background(), base)
		s.sampleOperationProgress(context.Background(), base.Add(2*time.Second))
		s.sampleOperationProgress(context.Background(), base.Add(4*time.Second))
		Expect(lp.count()).To(Equal(1))
		p, _ := progressOf(s, "gen-1")
		Expect(p.LoadProgress).To(BeNil())
	})

	It("keeps the last progress when one poll fails", func() {
		lp.set(&pb.LoadProgressResponse{Reported: true, Progress: 0.3}, nil)
		s.sampleOperationProgress(context.Background(), base)
		lp.set(nil, status.Error(codes.DeadlineExceeded, "slow"))
		s.sampleOperationProgress(context.Background(), base.Add(2*time.Second))
		p, _ := progressOf(s, "gen-1")
		Expect(*p.LoadProgress).To(BeNumerically("~", 0.3, 1e-6))
		Expect(lp.count()).To(Equal(2))
	})

	It("stops asking a backend that times out on several polls in a row", func() {
		// A backend with one gRPC worker thread (the Python backends) queues
		// every poll behind LoadModel, so each one times out.
		lp.set(nil, status.Error(codes.DeadlineExceeded, "context deadline exceeded"))
		for i := range loadProgressMaxTimeouts + 2 {
			s.sampleOperationProgress(context.Background(), base.Add(time.Duration(i)*2*time.Second))
		}
		Expect(lp.count()).To(Equal(loadProgressMaxTimeouts))
		p, _ := progressOf(s, "gen-1")
		Expect(p.LoadProgress).To(BeNil())
	})

	It("keeps asking when a timeout is followed by an answer", func() {
		for i := range 2 * loadProgressMaxTimeouts {
			if i%2 == 0 {
				lp.set(nil, status.Error(codes.DeadlineExceeded, "slow"))
			} else {
				lp.set(&pb.LoadProgressResponse{Reported: true, Progress: 0.1 * float32(i)}, nil)
			}
			s.sampleOperationProgress(context.Background(), base.Add(time.Duration(i)*2*time.Second))
		}
		lp.set(&pb.LoadProgressResponse{Reported: true, Progress: 0.9}, nil)
		s.sampleOperationProgress(context.Background(), base.Add(time.Minute))
		Expect(lp.count()).To(Equal(2*loadProgressMaxTimeouts + 1))
	})

	It("reads the pid of a backend without holding the supervisor lock", func() {
		// The pid comes from the process manager, which reads a file.
		var heldDuringRead bool
		s.pidOf = func(*backendProcess) int {
			if s.mu.TryLock() {
				s.mu.Unlock()
			} else {
				heldDuringRead = true
			}
			return 4242
		}
		lp.set(&pb.LoadProgressResponse{Reported: false}, nil)
		s.sampleOperationProgress(context.Background(), base)
		Expect(heldDuringRead).To(BeFalse())
	})

	It("does not dial a backend that does not answer health checks yet", func() {
		s.mu.Lock()
		s.processes["model#0"].serving = false
		s.mu.Unlock()
		s.sampleOperationProgress(context.Background(), base)
		Expect(lp.count()).To(BeZero())
	})
})
