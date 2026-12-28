package application

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The worker pool in auto mode", func() {
	var (
		cfg  *config.ApplicationConfig
		app  *Application
		data string
	)

	dbFile := func() string { return filepath.Join(data, workerPoolDBFile) }
	secretFile := func() string { return filepath.Join(data, workerPoolSecretFile) }

	// newApp makes an application that has only what the pool needs.
	newApp := func(cfg *config.ApplicationConfig) *Application {
		dir := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(dir), system.WithBackendPath(dir))
		Expect(err).ToNot(HaveOccurred())
		a := &Application{applicationConfig: cfg, modelLoader: model.NewModelLoader(state)}
		DeferCleanup(func() { a.shutdownWorkers() })
		return a
	}

	BeforeEach(func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		data = filepath.Join(GinkgoT().TempDir(), "data")
		cfg = &config.ApplicationConfig{Context: ctx, DataPath: data}
		config.WithAcceptWorkersAuto(cfg)
		app = newApp(cfg)
	})

	It("builds nothing at start and makes no file, no directory and no secret", func() {
		Expect(app.startWorkerPool()).To(Succeed())
		Expect(app.Workers()).To(BeNil())
		Expect(app.WorkerRegistry()).To(BeNil())
		Expect(data).ToNot(BeADirectory())
		Expect(cfg.Distributed.RegistrationToken).To(BeEmpty())
		state, reason := app.WorkerPoolStatus()
		Expect(state).To(Equal(config.WorkerPoolAuto))
		Expect(reason).To(BeEmpty())
		// Shutdown of an instance whose pool was never built.
		app.shutdownWorkers()
		app.shutdownWorkers()
	})

	It("builds the pool at the first call that needs it, and creates its registry then", func() {
		Expect(app.startWorkerPool()).To(Succeed())
		pool, err := app.EnsureWorkers()
		Expect(err).ToNot(HaveOccurred())
		Expect(pool).ToNot(BeNil())
		Expect(app.Workers()).To(BeIdenticalTo(pool))
		Expect(app.WorkerRegistry()).To(BeIdenticalTo(pool.Registry))
		Expect(dbFile()).To(BeAnExistingFile())
		Expect(secretFile()).To(BeAnExistingFile())

		_, _, err = pool.JoinTokens.Mint(GinkgoT().Context(), cluster.JoinTokenRequest{CreatedBy: "spec"})
		Expect(err).ToNot(HaveOccurred())

		again, err := app.EnsureWorkers()
		Expect(err).ToNot(HaveOccurred())
		Expect(again).To(BeIdenticalTo(pool))
	})

	It("builds once when the first calls come together", func() {
		const callers = 16
		var (
			wg    sync.WaitGroup
			start = make(chan struct{})
			pools = make([]*WorkerPool, callers)
			errs  = make([]error, callers)
		)
		for i := range callers {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				<-start
				pools[i], errs[i] = app.EnsureWorkers()
			}()
		}
		close(start)
		wg.Wait()
		for i := range callers {
			Expect(errs[i]).ToNot(HaveOccurred())
			Expect(pools[i]).ToNot(BeNil())
			Expect(pools[i]).To(BeIdenticalTo(pools[0]))
		}
		Expect(app.Workers()).To(BeIdenticalTo(pools[0]))
	})

	It("does not keep a failed build, so a cause that goes away needs no restart", func() {
		// A directory where the registry file goes: the open fails.
		Expect(os.MkdirAll(dbFile(), 0o750)).To(Succeed())
		_, err := app.EnsureWorkers()
		Expect(err).To(HaveOccurred())
		Expect(app.Workers()).To(BeNil())
		state, reason := app.WorkerPoolStatus()
		Expect(state).To(Equal(config.WorkerPoolAuto))
		Expect(reason).To(ContainSubstring("failed"))
		// The reason is for the UI: it names no path.
		Expect(reason).ToNot(ContainSubstring(data))

		Expect(os.Remove(dbFile())).To(Succeed())
		pool, err := app.EnsureWorkers()
		Expect(err).ToNot(HaveOccurred())
		Expect(pool).ToNot(BeNil())
		_, reason = app.WorkerPoolStatus()
		Expect(reason).To(BeEmpty())
	})

	It("takes up the registry of an earlier run at start", func() {
		first, err := app.EnsureWorkers()
		Expect(err).ToNot(HaveOccurred())
		secret := cfg.Distributed.RegistrationToken
		Expect(secret).ToNot(BeEmpty())
		app.shutdownWorkers()
		Expect(first).ToNot(BeNil())

		again := &config.ApplicationConfig{Context: cfg.Context, DataPath: data}
		config.WithAcceptWorkersAuto(again)
		restarted := newApp(again)
		Expect(restarted.startWorkerPool()).To(Succeed())
		Expect(restarted.Workers()).ToNot(BeNil())
		Expect(again.Distributed.RegistrationToken).To(Equal(secret))
	})

	It("builds no pool after shutdown", func() {
		app.shutdownWorkers()
		_, err := app.EnsureWorkers()
		Expect(err).To(HaveOccurred())
		Expect(dbFile()).ToNot(BeAnExistingFile())
	})

	Describe("when it cannot start", func() {
		It("stays off in distributed mode, and makes no file", func() {
			cfg.Distributed.Enabled = true
			_, err := app.EnsureWorkers()
			Expect(err).To(MatchError(ErrWorkerPoolOff))
			state, reason := app.WorkerPoolStatus()
			Expect(state).To(Equal(config.WorkerPoolOff))
			Expect(reason).To(Equal(config.WorkerPoolReasonDistributed))
			Expect(data).ToNot(BeADirectory())
		})

		It("stays off with no data path", func() {
			cfg.DataPath = ""
			_, err := app.EnsureWorkers()
			Expect(err).To(MatchError(ErrWorkerPoolOff))
			state, reason := app.WorkerPoolStatus()
			Expect(state).To(Equal(config.WorkerPoolOff))
			Expect(reason).To(Equal(config.WorkerPoolReasonNoDataPath))
		})
	})

	Describe("true and false", func() {
		It("builds the pool at start with true", func() {
			on := &config.ApplicationConfig{Context: cfg.Context, DataPath: data}
			config.WithAcceptWorkers(on)
			a := newApp(on)
			Expect(a.startWorkerPool()).To(Succeed())
			Expect(a.Workers()).ToNot(BeNil())
			Expect(dbFile()).To(BeAnExistingFile())
			state, _ := a.WorkerPoolStatus()
			Expect(state).To(Equal(config.WorkerPoolOn))
		})

		It("fails the start with true and distributed mode, as before", func() {
			on := &config.ApplicationConfig{Context: cfg.Context, DataPath: data}
			config.WithAcceptWorkers(on)
			on.Distributed.Enabled = true
			Expect(newApp(on).startWorkerPool()).To(MatchError(config.ErrAcceptWorkersWithDistributed))
		})

		It("builds nothing with false, and no call builds it", func() {
			off := &config.ApplicationConfig{Context: cfg.Context, DataPath: data}
			a := newApp(off)
			Expect(a.startWorkerPool()).To(Succeed())
			_, err := a.EnsureWorkers()
			Expect(err).To(MatchError(ErrWorkerPoolOff))
			Expect(a.Workers()).To(BeNil())
			Expect(data).ToNot(BeADirectory())
			state, _ := a.WorkerPoolStatus()
			Expect(state).To(Equal(config.WorkerPoolOff))
		})
	})
})
