package instancejoin_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/cli/workerregistry"
	"github.com/mudler/LocalAI/core/services/instancejoin"
	"github.com/mudler/LocalAI/core/services/worker"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeWorker stands in for worker.Serve. Each run reports the phases a spec
// gives, then waits for its context, or ends with the error the spec gives.
type fakeWorker struct {
	mu      sync.Mutex
	configs []*worker.Config
	phases  []worker.Phase
	// ends, when it has an error, ends the run with it after the phases.
	ends chan error
}

func newFakeWorker(phases ...worker.Phase) *fakeWorker {
	return &fakeWorker{phases: phases, ends: make(chan error, 4)}
}

func (f *fakeWorker) serve(ctx context.Context, cfg *worker.Config, opts worker.ServeOptions) error {
	f.mu.Lock()
	f.configs = append(f.configs, cfg)
	phases := f.phases
	f.mu.Unlock()
	for _, p := range phases {
		opts.Status(p, nil)
	}
	select {
	case <-ctx.Done():
		opts.Status(worker.PhaseStopping, nil)
		return nil
	case err := <-f.ends:
		return err
	}
}

func (f *fakeWorker) runs() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.configs)
}

func (f *fakeWorker) last() *worker.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.configs[len(f.configs)-1]
}

var _ = Describe("The join of an instance to another one", func() {
	var (
		dataPath string
		self     string
		fake     *fakeWorker
		workers  map[string]bool
		ctx      context.Context
		cancel   context.CancelFunc
	)
	newManager := func() *instancejoin.Manager {
		m := instancejoin.New(instancejoin.Options{
			DataPath: dataPath,
			Self:     self,
			Base:     worker.EmbeddedSettings{BackendsPath: filepath.Join(dataPath, "backends")},
			IsWorker: func(_ context.Context, id string) bool { return workers[id] },
			Serve:    fake.serve,
			RetryMin: 10 * time.Millisecond,
			RetryMax: 20 * time.Millisecond,
		})
		Expect(m.Start(ctx)).To(Succeed())
		DeferCleanup(m.Close)
		return m
	}
	linkTo := func(instance string, expires time.Time) string {
		return instancejoin.Link{
			URL: "http://host-a.example:8080", Token: "ljt_0123456789abcdef.secret",
			Expires: expires, Instance: instance, Name: "a",
		}.String()
	}
	offer := instancejoin.Offer{Enabled: true, MaxLoads: 2, MemoryPercent: 70}
	state := func(m *instancejoin.Manager) func() instancejoin.State {
		return func() instancejoin.State { return m.Status().State }
	}
	joinFile := func() map[string]any {
		GinkgoHelper()
		raw, err := os.ReadFile(filepath.Join(dataPath, "joined", "join.json"))
		Expect(err).ToNot(HaveOccurred())
		var out map[string]any
		Expect(json.Unmarshal(raw, &out)).To(Succeed())
		return out
	}

	BeforeEach(func() {
		dataPath = GinkgoT().TempDir()
		self = uuid.NewString()
		fake = newFakeWorker(worker.PhaseRegistering, worker.PhaseConnected)
		workers = map[string]bool{}
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
	})

	It("runs the worker with the link and the offer, and drops the token once registered", func() {
		m := newManager()
		a := uuid.NewString()
		st, err := m.Join(ctx, linkTo(a, time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Instance).To(Equal(a))
		Eventually(state(m)).Should(Equal(instancejoin.StateConnected))

		cfg := fake.last()
		Expect(cfg.RegisterTo).To(Equal("http://host-a.example:8080"))
		Expect(cfg.JoinToken).To(Equal("ljt_0123456789abcdef.secret"))
		Expect(cfg.NodeName).To(Equal("b"))
		Expect(cfg.NodeLabels).To(Equal(instancejoin.LabelInstance + "=" + self))
		Expect(cfg.MaxActiveBackends).To(Equal("2"))
		Expect(cfg.VRAMBudget).To(Equal("70%"))
		Expect(cfg.BackendsPath).To(Equal(filepath.Join(dataPath, "backends")))
		Expect(cfg.ModelsPath).To(Equal(filepath.Join(dataPath, "joined", "models")))

		Expect(joinFile()).ToNot(HaveKey("token"), "the token stays on disk after the registration")
		info, err := os.Stat(filepath.Join(dataPath, "joined", "join.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
		st = m.Status()
		Expect(st.Offer).To(Equal(&offer))
		raw, err := json.Marshal(st)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(raw)).ToNot(ContainSubstring("ljt_"), "the status shows the token")
	})

	It("joins again after a restart, with the credential of the worker and no token", func() {
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		Eventually(state(m)).Should(Equal(instancejoin.StateConnected))
		m.Close()
		Expect(fake.runs()).To(Equal(1))

		again := newManager()
		Eventually(state(again)).Should(Equal(instancejoin.StateConnected))
		Expect(fake.runs()).To(Equal(2))
		Expect(fake.last().JoinToken).To(BeEmpty())
		Expect(fake.last().NodeName).To(Equal("b"))
	})

	It("refuses a link that expired, to itself or to a worker of this instance", func() {
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(-time.Second)), "b", offer)
		Expect(err).To(MatchError(instancejoin.ErrExpired))

		_, err = m.Join(ctx, linkTo(self, time.Now().Add(time.Minute)), "b", offer)
		Expect(errors.Is(err, instancejoin.ErrLoop)).To(BeTrue(), "%v", err)

		mine := uuid.NewString()
		workers[mine] = true
		_, err = m.Join(ctx, linkTo(mine, time.Now().Add(time.Minute)), "b", offer)
		Expect(errors.Is(err, instancejoin.ErrLoop)).To(BeTrue(), "%v", err)
		Expect(err.Error()).To(ContainSubstring("is a worker of this instance"))

		Expect(fake.runs()).To(BeZero())
		Expect(m.Status().State).To(Equal(instancejoin.StateNone))
	})

	It("refuses as a worker this instance and the instance it joined", func() {
		m := newManager()
		Expect(m.RefuseWorker(uuid.NewString())).To(Succeed())
		Expect(m.RefuseWorker("")).To(Succeed())
		Expect(errors.Is(m.RefuseWorker(self), instancejoin.ErrLoop)).To(BeTrue())

		a := uuid.NewString()
		_, err := m.Join(ctx, linkTo(a, time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		err = m.RefuseWorker(a)
		Expect(errors.Is(err, instancejoin.ErrLoop)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("this instance is a worker of the instance that asks to join it"))
	})

	It("joins one instance at a time", func() {
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		_, err = m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).To(MatchError(instancejoin.ErrAlreadyJoined))
	})

	It("leaves: stops the worker and removes the join and its files", func() {
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		Eventually(state(m)).Should(Equal(instancejoin.StateConnected))
		st, err := m.Leave()
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(instancejoin.StateLeft))
		Expect(filepath.Join(dataPath, "joined")).ToNot(BeADirectory())
		Expect(m.HostInstance()).To(BeEmpty())
		_, err = m.Leave()
		Expect(err).To(MatchError(instancejoin.ErrNotJoined))

		again := newManager()
		Expect(again.Status().State).To(Equal(instancejoin.StateNone))
		Expect(fake.runs()).To(Equal(1))
	})

	It("pauses and resumes the offer, and starts again with new limits", func() {
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		Eventually(state(m)).Should(Equal(instancejoin.StateConnected))

		paused := offer
		paused.Enabled = false
		st, err := m.SetOffer(paused)
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(instancejoin.StatePaused))
		Expect(fake.runs()).To(Equal(1))

		more := instancejoin.Offer{Enabled: true, MaxLoads: 4}
		_, err = m.SetOffer(more)
		Expect(err).ToNot(HaveOccurred())
		Eventually(state(m)).Should(Equal(instancejoin.StateConnected))
		Expect(fake.runs()).To(Equal(2))
		Expect(fake.last().MaxActiveBackends).To(Equal("4"))
		Expect(fake.last().VRAMBudget).To(BeEmpty())

		_, err = m.SetOffer(instancejoin.Offer{Enabled: true, MemoryPercent: 101})
		Expect(err).To(HaveOccurred())
	})

	It("keeps a paused join paused across a restart", func() {
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", instancejoin.Offer{})
		Expect(err).ToNot(HaveOccurred())
		Expect(m.Status().State).To(Equal(instancejoin.StatePaused))
		m.Close()
		Expect(newManager().Status().State).To(Equal(instancejoin.StatePaused))
		Expect(fake.runs()).To(BeZero())
	})

	It("tries again after an error that may go away, and says why", func() {
		fake.ends <- errors.New("posting to the instance: connection refused")
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		Eventually(fake.runs).Should(BeNumerically(">=", 2))
		Eventually(state(m)).Should(Equal(instancejoin.StateConnected))
	})

	It("ends the join when the other instance refuses this machine, and does not try again", func() {
		fake = newFakeWorker(worker.PhaseRegistering)
		fake.ends <- &workerregistry.RegistrationRefused{Status: http.StatusUnauthorized, Message: "invalid or used join token"}
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		Eventually(state(m)).Should(Equal(instancejoin.StateEnded))
		Expect(m.Status().LastError).To(ContainSubstring("invalid or used join token"))
		Consistently(fake.runs, 100*time.Millisecond).Should(Equal(1))
		Expect(joinFile()).ToNot(HaveKey("token"))

		m.Close()
		again := newManager()
		Expect(again.Status().State).To(Equal(instancejoin.StateEnded))
		Expect(fake.runs()).To(Equal(1))
		_, err = again.Leave()
		Expect(err).ToNot(HaveOccurred())
	})

	It("ends the join when the other instance asks this machine to stop", func() {
		fake.ends <- worker.ErrStoppedByFrontend
		m := newManager()
		_, err := m.Join(ctx, linkTo(uuid.NewString(), time.Now().Add(time.Minute)), "b", offer)
		Expect(err).ToNot(HaveOccurred())
		Eventually(state(m)).Should(Equal(instancejoin.StateEnded))
		Expect(m.Status().LastError).To(Equal(worker.ErrStoppedByFrontend.Error()))
	})
})
