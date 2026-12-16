package nodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/core/services/workerctl"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	ggrpc "google.golang.org/grpc"
	"gorm.io/gorm"
)

// spinBackend is a backend whose LoadModel never returns on its own: the
// production incident, where a 37 GB model read its weights in minutes and then
// one thread spun on CPU inside LoadModel. It returns only when its context
// ends, after an optional successful duration.
type spinBackend struct {
	grpc.Backend

	finishAfter time.Duration // zero: never finish

	mu    sync.Mutex
	calls int
}

func (b *spinBackend) HealthCheck(_ context.Context) (bool, error) { return true, nil }
func (b *spinBackend) IsBusy() bool                                { return false }

func (b *spinBackend) LoadModel(ctx context.Context, _ *pb.ModelOptions, _ ...ggrpc.CallOption) (*pb.Result, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	var finish <-chan time.Time
	if b.finishAfter > 0 {
		finish = time.After(b.finishAfter)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-finish:
		return &pb.Result{Success: true}, nil
	}
}

type spinFactory struct{ client grpc.Backend }

func (f *spinFactory) NewClient(_, _ string, _ bool) grpc.Backend { return f.client }

var _ = Describe("phase-based load deadline in the router", func() {
	var (
		reg      *fakeModelRouter
		unloader *fakeUnloader
	)

	BeforeEach(func() {
		reg = &fakeModelRouter{findAndLockErr: errors.New("not loaded")}
		reg.findIdleNode = &BackendNode{ID: "n1", Name: "worker", Address: "10.0.0.1:50051"}
		unloader = &fakeUnloader{installReply: &workerctl.BackendInstallReply{Success: true, Address: "10.0.0.1:9001"}}
	})

	route := func(router *SmartRouter, opts *pb.ModelOptions) error {
		_, err := router.Route(context.Background(), "spin-model", "models/spin.gguf", "llama-cpp", "", opts, false)
		return err
	}

	It("fails a LoadModel that stops making progress at the load phase budget, naming the phase", func() {
		backend := &spinBackend{}
		router := NewSmartRouter(reg, SmartRouterOptions{
			Unloader:         unloader,
			ClientFactory:    &spinFactory{client: backend},
			ModelLoadTimeout: 300 * time.Millisecond,
			// A ceiling far above the phase budget: the phase must be what
			// ends the load, not a whole-load countdown.
			ModelLoadCeiling: time.Hour,
		})

		start := time.Now()
		err := route(router, &pb.ModelOptions{Model: "models/spin.gguf"})
		Expect(err).To(HaveOccurred())
		Expect(time.Since(start)).To(BeNumerically("<", 10*time.Second))
		Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue(), err.Error())
		Expect(err.Error()).To(ContainSubstring("loading phase"))
		Expect(err.Error()).To(ContainSubstring("300ms"))
		Expect(err.Error()).To(ContainSubstring("load_timeout"))
		// The phase is named once: the budget explanation wraps the phase
		// error instead of copying its text.
		Expect(strings.Count(err.Error(), "loading phase")).To(Equal(1), err.Error())
		Expect(err.Error()).To(ContainSubstring("the loading phase did not finish within its budget of 300ms (budget from LOCALAI_NATS_MODEL_LOAD_TIMEOUT); raise it with load_timeout"))

		var pe *LoadPhaseTimeoutError
		Expect(errors.As(err, &pe)).To(BeTrue())
		Expect(pe.Phase).To(Equal(LoadJobStateLoading))

		// The abandoned load is stopped on the worker.
		Expect(unloader.stopCalls).To(ContainElement("n1:spin-model#0"))
	})

	It("does not count the staging time against the load phase budget", func() {
		dir := GinkgoT().TempDir()
		modelFile := filepath.Join(dir, "spin.gguf")
		Expect(os.WriteFile(modelFile, []byte("weights"), 0o644)).To(Succeed())

		// Staging moves bytes for 600ms, then LoadModel takes 250ms. A single
		// countdown of 400ms would fail; per-phase budgets do not.
		stager := &progressingStager{tick: 20 * time.Millisecond, progressFor: 600 * time.Millisecond, finishAfterProgress: true}
		backend := &spinBackend{finishAfter: 250 * time.Millisecond}
		router := NewSmartRouter(reg, SmartRouterOptions{
			Unloader:           unloader,
			ClientFactory:      &spinFactory{client: backend},
			FileStager:         stager,
			ModelLoadTimeout:   400 * time.Millisecond,
			ModelLoadCeiling:   400 * time.Millisecond,
			StagingStallWindow: 200 * time.Millisecond,
		})

		Expect(route(router, &pb.ModelOptions{Model: "models/spin.gguf", ModelFile: modelFile})).To(Succeed())
	})

	It("names the installing phase when a worker never answers the install", func() {
		block := make(chan struct{})
		defer close(block)
		unloader.installHook = func() { <-block }
		router := NewSmartRouter(reg, SmartRouterOptions{
			Unloader:      unloader,
			ClientFactory: &spinFactory{client: &spinBackend{}},
			// The pending phase before the install (node selection) gets the
			// same budget, so it must leave room for that step.
			ModelLoadCeiling: 2 * time.Second,
		})

		err := route(router, &pb.ModelOptions{Model: "models/spin.gguf"})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("installing phase"))
		Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
	})
})

var _ = Describe("phase-based load deadline on the load job", func() {
	var (
		db       *gorm.DB
		registry *NodeRegistry
		unloader *fakeUnloader
	)

	BeforeEach(func() {
		if runtime.GOOS == "darwin" {
			Skip("testcontainers requires Docker, not available on macOS CI")
		}
		db = testutil.SetupTestDB()
		var err error
		registry, err = NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		node := &BackendNode{
			Name: "worker-1", NodeType: NodeTypeBackend, Address: "10.0.0.1:50051",
			TotalVRAM: 64_000_000_000, AvailableVRAM: 64_000_000_000,
		}
		Expect(registry.Register(context.Background(), node, true)).To(Succeed())
		unloader = &fakeUnloader{installReply: &workerctl.BackendInstallReply{Success: true, Address: "10.0.0.1:9001"}}
	})

	It("records the phase and its budget, then fails and releases the job with the phase named", func() {
		backend := &spinBackend{}
		router := NewSmartRouter(registry, SmartRouterOptions{
			Unloader:         unloader,
			ClientFactory:    &spinFactory{client: backend},
			DB:               db,
			ModelLoadTimeout: 3 * time.Second,
			ModelLoadWait:    200 * time.Millisecond,
		})

		_, err := router.Route(context.Background(), "spin-model", "models/spin.gguf", "llama-cpp", "",
			&pb.ModelOptions{Model: "models/spin.gguf"}, false)
		Expect(err).To(HaveOccurred())

		// While LoadModel runs, the job row reports the loading phase and its
		// budget.
		Eventually(func(g Gomega) {
			job, gerr := registry.GetLoadJob(context.Background(), "spin-model")
			g.Expect(gerr).ToNot(HaveOccurred())
			g.Expect(job).ToNot(BeNil())
			g.Expect(job.State).To(Equal(LoadJobStateLoading))
			g.Expect(job.PhaseBudgetSeconds).To(Equal(int64(3)))
			g.Expect(job.PhaseStartedAt).ToNot(BeNil())

			status := LoadingStatus(job)
			g.Expect(status.PhaseBudgetSeconds).To(Equal(int64(3)))
			g.Expect(status.PhaseStartedAt).ToNot(BeNil())
		}, 5*time.Second, 100*time.Millisecond).Should(Succeed())

		// Then the phase budget runs out: the job fails with the phase named.
		Eventually(func(g Gomega) {
			job, gerr := registry.GetLoadJob(context.Background(), "spin-model")
			g.Expect(gerr).ToNot(HaveOccurred())
			g.Expect(job).ToNot(BeNil())
			g.Expect(job.State).To(Equal(LoadJobStateFailed))
			g.Expect(job.LastError).To(ContainSubstring("loading phase"))
			g.Expect(job.LastError).To(ContainSubstring("3s"))
			g.Expect(strings.Count(job.LastError, "loading phase")).To(Equal(1), job.LastError)
			// The 503 a waiting caller gets carries the same text once.
			g.Expect(strings.Count((&ModelLoadingError{Status: LoadingStatus(job)}).Error(), "loading phase")).To(Equal(1))
		}, 15*time.Second, 100*time.Millisecond).Should(Succeed())
	})

	It("shows the worker's weights-read hint on the job without extending the deadline", func() {
		unloader.opProgress = func(string) (workerctl.OperationProgress, bool) {
			return workerctl.OperationProgress{ReadBytes: 37 << 30, WeightsRead: true}, true
		}
		router := NewSmartRouter(registry, SmartRouterOptions{
			Unloader:      unloader,
			ClientFactory: &spinFactory{client: &spinBackend{}},
			DB:            db,
			// Long enough for a renew and a heartbeat to carry the hint
			// to the row before the phase ends.
			ModelLoadTimeout: 4 * time.Second,
			ModelLoadWait:    100 * time.Millisecond,
		})
		router.opRenewEvery = 1

		start := time.Now()
		_, _ = router.Route(context.Background(), "spin-model", "models/spin.gguf", "llama-cpp", "",
			&pb.ModelOptions{Model: "models/spin.gguf"}, false)

		Eventually(func(g Gomega) {
			job, gerr := registry.GetLoadJob(context.Background(), "spin-model")
			g.Expect(gerr).ToNot(HaveOccurred())
			g.Expect(job).ToNot(BeNil())
			g.Expect(job.State).To(Equal(LoadJobStateLoading))
			g.Expect(job.WeightsRead).To(BeTrue())
			g.Expect(LoadingStatus(job).WeightsRead).To(BeTrue())
		}, 5*time.Second, 100*time.Millisecond).Should(Succeed())

		// The hint is no progress: the phase still ends at its budget.
		Eventually(func(g Gomega) {
			job, gerr := registry.GetLoadJob(context.Background(), "spin-model")
			g.Expect(gerr).ToNot(HaveOccurred())
			g.Expect(job).ToNot(BeNil())
			g.Expect(job.State).To(Equal(LoadJobStateFailed))
		}, 15*time.Second, 100*time.Millisecond).Should(Succeed())
		Expect(time.Since(start)).To(BeNumerically("<", 10*time.Second))
	})

	It("extends the loading phase while the backend's load progress advances", func() {
		var mu sync.Mutex
		var step float64
		unloader.opProgress = func(string) (workerctl.OperationProgress, bool) {
			mu.Lock()
			defer mu.Unlock()
			step += 0.05
			v := step
			return workerctl.OperationProgress{LoadProgress: &v}, true
		}
		// LoadModel takes twice the phase budget, and reports progress all
		// the way through.
		backend := &spinBackend{finishAfter: 5 * time.Second}
		router := NewSmartRouter(registry, SmartRouterOptions{
			Unloader:         unloader,
			ClientFactory:    &spinFactory{client: backend},
			DB:               db,
			ModelLoadTimeout: 2500 * time.Millisecond,
			ModelLoadWait:    100 * time.Millisecond,
		})
		router.opRenewEvery = 1

		_, _ = router.Route(context.Background(), "spin-model", "models/spin.gguf", "llama-cpp", "",
			&pb.ModelOptions{Model: "models/spin.gguf"}, false)

		Eventually(func(g Gomega) {
			job, gerr := registry.GetLoadJob(context.Background(), "spin-model")
			g.Expect(gerr).ToNot(HaveOccurred())
			g.Expect(job).ToNot(BeNil())
			g.Expect(job.LoadProgress).ToNot(BeNil())
			g.Expect(*job.LoadProgress).To(BeNumerically(">", 0))
			g.Expect(LoadingStatus(job).LoadProgress).ToNot(BeNil())
		}, 5*time.Second, 100*time.Millisecond).Should(Succeed())

		// A failed job keeps its row for the stop window, so a job that is
		// gone finished.
		Eventually(func(g Gomega) {
			job, gerr := registry.GetLoadJob(context.Background(), "spin-model")
			g.Expect(gerr).ToNot(HaveOccurred())
			if job != nil {
				g.Expect(job.State).ToNot(Equal(LoadJobStateFailed), job.LastError)
			}
			g.Expect(job).To(BeNil())
		}, 15*time.Second, 100*time.Millisecond).Should(Succeed())
	})

	It("still times out when the backend's load progress stops advancing", func() {
		unloader.opProgress = func(string) (workerctl.OperationProgress, bool) {
			v := 0.4
			return workerctl.OperationProgress{LoadProgress: &v}, true
		}
		router := NewSmartRouter(registry, SmartRouterOptions{
			Unloader:         unloader,
			ClientFactory:    &spinFactory{client: &spinBackend{}},
			DB:               db,
			ModelLoadTimeout: 2 * time.Second,
			ModelLoadWait:    100 * time.Millisecond,
		})
		router.opRenewEvery = 1

		start := time.Now()
		_, _ = router.Route(context.Background(), "spin-model", "models/spin.gguf", "llama-cpp", "",
			&pb.ModelOptions{Model: "models/spin.gguf"}, false)

		Eventually(func(g Gomega) {
			job, gerr := registry.GetLoadJob(context.Background(), "spin-model")
			g.Expect(gerr).ToNot(HaveOccurred())
			g.Expect(job).ToNot(BeNil())
			g.Expect(job.State).To(Equal(LoadJobStateFailed))
			g.Expect(job.LastError).To(ContainSubstring("loading phase made no progress"))
		}, 15*time.Second, 100*time.Millisecond).Should(Succeed())
		Expect(time.Since(start)).To(BeNumerically("<", 10*time.Second))
	})
})
