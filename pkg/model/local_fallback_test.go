package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/system"
	process "github.com/mudler/go-processmanager"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A distributed frontend whose router reports "no worker can serve this
// model" (ErrFallbackLocal) loads the model on this machine. These specs
// drive the real Load path with a backend that is a file on disk and never
// answers, so a local load starts a process and then fails.
var _ = Describe("Local fallback on a distributed frontend", func() {
	const backend = "filebackend"

	var (
		ml          *ModelLoader
		unloader    *countingUnloader
		localLoads  atomic.Int32
		errNoWorker = errors.New("no available nodes")
		routeMu     sync.Mutex
		route       func(id string) (*Model, error)
	)

	setRoute := func(f func(id string) (*Model, error)) {
		routeMu.Lock()
		defer routeMu.Unlock()
		route = f
	}
	noWorker := func(string) (*Model, error) {
		return nil, FallbackLocal(fmt.Errorf("routing: %w", errNoWorker))
	}

	load := func(id string, extra ...Option) error {
		opts := append([]Option{
			WithContext(context.Background()),
			WithModelID(id),
			WithModel(id + ".gguf"),
			WithBackendString(backend),
			WithGRPCAttempts(1),
			WithGRPCAttemptsDelay(0),
		}, extra...)
		_, err := ml.Load(opts...)
		return err
	}

	// localProcess is a running process that stands for a model this frontend
	// loaded itself.
	localProcess := func() *process.Process {
		sleepPath, err := exec.LookPath("sleep")
		Expect(err).NotTo(HaveOccurred())
		p := process.New(process.WithTemporaryStateDir(), process.WithName(sleepPath), process.WithArgs("300"))
		Expect(p.Run()).To(Succeed())
		DeferCleanup(func() {
			if p.IsAlive() {
				_ = p.Stop()
			}
		})
		return p
	}
	resident := func(id, address string, p *process.Process) *Model {
		m := NewModel(id, address, p)
		m.MarkHealthy()
		ml.mu.Lock()
		ml.store.Set(id, m)
		ml.mu.Unlock()
		return m
	}
	stored := func(id string) *Model {
		ml.mu.Lock()
		defer ml.mu.Unlock()
		m, _ := ml.store.Get(id)
		return m
	}

	BeforeEach(func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		dir := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		ml = NewModelLoader(state)
		ml.SetLRUEvictionRetrySettings(3, 5*time.Millisecond)

		backendPath := filepath.Join(dir, "file-backend")
		Expect(os.WriteFile(backendPath, []byte("#!/bin/sh\nexec sleep 300\n"), 0o700)).To(Succeed())
		ml.SetExternalBackend(backend, backendPath)

		unloader = &countingUnloader{}
		ml.SetRemoteUnloader(unloader)
		localLoads.Store(0)
		ml.SetLoadObserver(func(BackendLoadEvent) { localLoads.Add(1) })
		setRoute(noWorker)
		ml.SetModelRouter(func(_ context.Context, _, id, _, _, _ string, _ *pb.ModelOptions, _ bool) (*Model, error) {
			routeMu.Lock()
			f := route
			routeMu.Unlock()
			return f(id)
		})
	})

	It("starts a local load when the router asks for one", func() {
		err := load("m")

		Expect(err).To(HaveOccurred(), "the fixture backend never answers")
		Expect(errors.Is(err, errNoWorker)).To(BeFalse(), "got %v", err)
		Expect(localLoads.Load()).To(BeEquivalentTo(1))
	})

	It("never loads locally when the router does not ask for it", func() {
		setRoute(func(string) (*Model, error) { return nil, errNoWorker })

		err := load("m")

		Expect(errors.Is(err, errNoWorker)).To(BeTrue(), "got %v", err)
		Expect(localLoads.Load()).To(BeZero())
	})

	It("returns the router error when the backend is not installed here", func() {
		ml.DeleteExternalBackend(backend)

		err := load("m")

		Expect(errors.Is(err, errNoWorker)).To(BeTrue(), "the HTTP layer needs the router error for its 503: %v", err)
		Expect(errors.Is(err, ErrBackendNotFound)).To(BeFalse())
		Expect(localLoads.Load()).To(BeZero())
	})

	It("returns the router error when the backend is only an address", func() {
		ml.SetExternalBackend(backend, "127.0.0.1:1")

		err := load("m")

		Expect(errors.Is(err, errNoWorker)).To(BeTrue(), "got %v", err)
		Expect(localLoads.Load()).To(BeZero())
	})

	It("applies the failure cooldown to a local load", func() {
		ml.SetLoadFailureCooldown(time.Minute, time.Minute)

		Expect(load("m")).To(HaveOccurred())
		err := load("m")

		var cooldown *ModelLoadCooldownError
		Expect(errors.As(err, &cooldown)).To(BeTrue(), "got %v", err)
		Expect(localLoads.Load()).To(BeEquivalentTo(1), "the second request must not start a backend")
	})

	It("lets an explicit load through the failure cooldown", func() {
		ml.SetLoadFailureCooldown(time.Minute, time.Minute)
		runs := 0
		failing := func(string, string, string) (*Model, error) {
			runs++
			return nil, errors.New("boom")
		}
		_, err := ml.LoadModel("m", "m", failing)
		Expect(err).To(HaveOccurred())

		_, err = ml.loadModelWithFileContext(WithExplicitLoad(context.Background()), "m", "m", "m", failing, false)

		var cooldown *ModelLoadCooldownError
		Expect(err).To(HaveOccurred())
		Expect(errors.As(err, &cooldown)).To(BeFalse(), "got %v", err)
		Expect(runs).To(Equal(2))
	})

	Context("with a model limit of one and a local model loaded", func() {
		var (
			evic *storeEvicter
			wd   *WatchDog
		)

		BeforeEach(func() {
			evic = &storeEvicter{ml: ml}
			wd = NewWatchDog(WithProcessManager(evic), WithLRULimit(1))
			ml.SetWatchDog(wd)
			resident("resident", "127.0.0.1:65021", localProcess())
			wd.AddAddressModelMap("127.0.0.1:65021", "resident")
		})

		It("evicts the least recently used local model first", func() {
			_ = load("m")

			Expect(evic.names()).To(ConsistOf("resident"))
		})

		It("refuses the load with model swap off", func() {
			ml.SetModelSwap(false)

			err := load("m")

			Expect(errors.Is(err, ErrModelSwapDisabled)).To(BeTrue(), "got %v", err)
			Expect(evic.names()).To(BeEmpty())
			Expect(localLoads.Load()).To(BeZero())
		})

		It("evicts a local model of the same concurrency group", func() {
			wd.SetLRULimit(0)
			wd.ReplaceModelGroups(map[string][]string{"resident": {"gpu"}, "m": {"gpu"}})

			_ = load("m")

			Expect(evic.names()).To(ConsistOf("resident"))
		})
	})

	It("serves a model that already runs locally without a second load", func() {
		m := resident("m", "127.0.0.1:65022", localProcess())

		Expect(load("m")).To(Succeed())

		Expect(localLoads.Load()).To(BeZero())
		Expect(stored("m")).To(BeIdenticalTo(m))
	})

	It("does not take the stub of a worker that is gone for a loaded model", func() {
		resident("m", "10.0.0.5:50051", nil)

		err := load("m")

		Expect(err).To(HaveOccurred(), "the fixture backend never answers")
		Expect(localLoads.Load()).To(BeEquivalentTo(1))
	})

	It("runs one local load at a time for concurrent requests of one model", func() {
		var running, most atomic.Int32
		ml.SetLoadLifecycleObserver(func(BackendLoadEvent) (func(BackendLoadEvent), error) {
			if n := running.Add(1); n > most.Load() {
				most.Store(n)
			}
			return func(BackendLoadEvent) { running.Add(-1) }, nil
		})

		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				_ = load("m", WithGRPCAttempts(2), WithGRPCAttemptsDelay(1))
			}()
		}
		wg.Wait()

		// The fixture load fails, so each waiting request retries once after
		// the load it waited for: the loads follow each other, never overlap.
		Expect(most.Load()).To(BeEquivalentTo(1))
	})

	It("does not make a loaded model wait for the cold load of another", func() {
		resident("warm", "127.0.0.1:65023", localProcess())

		coldDone := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(coldDone)
			_ = load("cold", WithGRPCAttempts(4), WithGRPCAttemptsDelay(1))
		}()
		Eventually(ml.GetLoadingCount).Should(BeEquivalentTo(1))

		start := time.Now()
		Expect(load("warm")).To(Succeed())
		Expect(time.Since(start)).To(BeNumerically("<", time.Second))
		Expect(coldDone).NotTo(BeClosed(), "the cold load must still run for this spec to prove anything")
		<-coldDone
	})

	Context("when a worker serves a model that also runs locally", func() {
		var (
			local *Model
			proc  *process.Process
			stub  *Model
		)

		BeforeEach(func() {
			proc = localProcess()
			local = resident("m", "127.0.0.1:65024", proc)
			stub = NewModel("m", "10.0.0.5:50051", nil)
			stub.MarkHealthy()
			setRoute(func(string) (*Model, error) { return stub, nil })
		})

		It("never replaces the local entry with the stub while the process runs", func() {
			Expect(load("m")).To(Succeed())

			if proc.IsAlive() {
				Expect(stored("m")).NotTo(BeIdenticalTo(stub))
			}
		})

		It("stops the local process and only then stores the stub", func() {
			Expect(load("m")).To(Succeed())

			Eventually(proc.IsAlive, 10*time.Second).Should(BeFalse(), "the local process must not leak")
			Eventually(func() *Model { return stored("m") }, 10*time.Second).ShouldNot(BeIdenticalTo(local))

			Expect(load("m")).To(Succeed())
			Expect(stored("m")).To(BeIdenticalTo(stub))
			Expect(unloader.calls).To(BeEmpty(), "retiring the local copy must not unload the worker replica")
		})
	})

	Describe("StopLocalCopy", func() {
		It("stops the process of this frontend and unloads no worker replica", func() {
			proc := localProcess()
			resident("m", "127.0.0.1:65026", proc)

			Expect(ml.StopLocalCopy("m")).To(Succeed())

			Expect(proc.IsAlive()).To(BeFalse())
			Expect(stored("m")).To(BeNil())
			Expect(unloader.calls).To(BeEmpty(), "the worker replicas belong to the cluster")
		})

		It("leaves the stub of a worker replica alone", func() {
			stub := NewModel("m", "10.0.0.5:50051", nil)
			ml.mu.Lock()
			ml.store.Set("m", stub)
			ml.mu.Unlock()

			Expect(ml.StopLocalCopy("m")).To(Succeed())

			Expect(stored("m")).To(BeIdenticalTo(stub))
			Expect(unloader.calls).To(BeEmpty())
		})

		It("does nothing for a model that is not loaded", func() {
			Expect(ml.StopLocalCopy("absent")).To(Succeed())
			Expect(unloader.calls).To(BeEmpty())
		})
	})

	It("keeps a local entry when a late stub eviction fires", func() {
		proc := localProcess()
		local := resident("m", "127.0.0.1:65025", proc)

		ml.evictRemoteStub("m")

		Expect(stored("m")).To(BeIdenticalTo(local))
		Expect(proc.IsAlive()).To(BeTrue())
	})
})
