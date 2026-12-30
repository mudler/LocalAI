//go:build linux || darwin

// SPDX-License-Identifier: MIT

package runtime

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// These specs check that an add-on survives a stall of the host: a late
// health answer does not kill it, and one that went down comes back however
// many restarts failed in between.
var _ = Describe("Recovery of an add-on", func() {
	recovering := func(adjust func(*Config)) *Supervisor {
		l := contract.DefaultLimits()
		l.ReadTimeout = 300 * time.Millisecond
		l.ShutdownTimeout = shutdownBudget
		l.BackoffInitial = 10 * time.Millisecond
		l.BackoffMax = 20 * time.Millisecond
		l.BackoffAttempts = 2
		c := Config{
			StateRoot: realTempDir(), Limits: l, ReadyTimeout: startBudget, StableHealth: time.Minute,
			HealthInterval: 20 * time.Millisecond, HealthTimeout: 100 * time.Millisecond, HealthGrace: 2 * time.Second,
			RetryInterval: 300 * time.Millisecond,
		}
		adjust(&c)
		s, e := NewSupervisor(c)
		Expect(e).NotTo(HaveOccurred())
		specMode(s)
		DeferCleanup(func() { Expect(s.Close(context.Background())).To(Succeed()) })
		return s
	}
	// breakLaunches makes every launch of the package fail until the returned
	// function is called.
	breakLaunches := func(p packages.PackageReceipt) (mend func()) {
		receipt := filepath.Join(p.Directory, "receipt.json")
		Expect(os.Rename(receipt, receipt+".away")).To(Succeed())
		return func() { Expect(os.Rename(receipt+".away", receipt)).To(Succeed()) }
	}
	state := func(s *Supervisor) func() string { return func() string { return s.State("sample", 1) } }
	attempts := func(s *Supervisor) func() int { return func() int { return s.Attempts("sample") } }

	It("starts again after more failed restarts than the quick attempts", func() {
		s := recovering(func(*Config) {})
		p := fixture("normal", service)
		i, e := s.Start(context.Background(), p, 1)
		Expect(e).NotTo(HaveOccurred())
		mend := breakLaunches(p)
		Expect(i.process.cmd.Process.Kill()).To(Succeed())
		Eventually(attempts(s), 5*time.Second).Should(BeNumerically(">", 3), "the supervisor gave up")
		Expect(s.State("sample", 1)).NotTo(Equal(StateRunning))
		mend()
		Eventually(state(s), 5*time.Second).Should(Equal(StateRunning))
	})
	It("waits the retry interval once the quick attempts are spent", func() {
		s := recovering(func(c *Config) { c.RetryInterval = time.Hour })
		p := fixture("normal", service)
		i, e := s.Start(context.Background(), p, 1)
		Expect(e).NotTo(HaveOccurred())
		breakLaunches(p)
		Expect(i.process.cmd.Process.Kill()).To(Succeed())
		Eventually(attempts(s), 5*time.Second).Should(Equal(3))
		Consistently(attempts(s), 300*time.Millisecond).Should(Equal(3), "the retries are a tight loop")
		Expect(s.State("sample", 1)).To(Equal(StateFailed))
		By("stopping at once during the wait, with nothing left behind")
		began := time.Now()
		Expect(s.Stop(context.Background(), i)).To(Succeed())
		Expect(time.Since(began)).To(BeNumerically("<", shutdownBudget))
		Expect(i.slot.workerDone).To(BeClosed())
		Expect(s.State("sample", 1)).To(Equal(StateStopped))
	})
	It("closes at once during the wait", func() {
		s := recovering(func(c *Config) { c.RetryInterval = time.Hour })
		p := fixture("normal", service)
		i, e := s.Start(context.Background(), p, 1)
		Expect(e).NotTo(HaveOccurred())
		breakLaunches(p)
		Expect(i.process.cmd.Process.Kill()).To(Succeed())
		Eventually(attempts(s), 5*time.Second).Should(Equal(3))
		began := time.Now()
		Expect(s.Close(context.Background())).To(Succeed())
		Expect(time.Since(began)).To(BeNumerically("<", shutdownBudget))
		Expect(i.slot.workerDone).To(BeClosed())
	})
	It("starts at once when it is asked to retry during the wait", func() {
		s := recovering(func(c *Config) { c.RetryInterval = time.Hour })
		p := fixture("normal", service)
		i, e := s.Start(context.Background(), p, 1)
		Expect(e).NotTo(HaveOccurred())
		mend := breakLaunches(p)
		Expect(i.process.cmd.Process.Kill()).To(Succeed())
		Eventually(attempts(s), 5*time.Second).Should(Equal(3))
		s.Retry("sample", 1)
		Eventually(attempts(s), 5*time.Second).Should(Equal(4), "the retry did not launch")
		Consistently(attempts(s), 200*time.Millisecond).Should(Equal(4), "one retry is one launch")
		mend()
		s.Retry("other", 1)
		s.Retry("sample", 2)
		Consistently(state(s), 200*time.Millisecond).Should(Equal(StateFailed), "a retry of something else started it")
		s.Retry("sample", 1)
		Eventually(state(s), 5*time.Second).Should(Equal(StateRunning))
	})
	It("ignores a retry of an add-on that runs", func() {
		s := recovering(func(*Config) {})
		i, e := s.Start(context.Background(), fixture("normal", service), 1)
		Expect(e).NotTo(HaveOccurred())
		s.Retry("sample", 1)
		Expect(i.slot.retry).To(BeEmpty())
		Expect(s.State("sample", 1)).To(Equal(StateRunning))
	})
	It("keeps a process that does not answer for less than the grace period", func() {
		s := recovering(func(c *Config) { c.HealthGrace = 30 * time.Second })
		i, e := s.Start(context.Background(), fixture("normal", service), 1)
		Expect(e).NotTo(HaveOccurred())
		if s.wslSpec != nil {
			Skip("the process of the supervisor is wsl.exe, not the add-on")
		}
		Expect(syscall.Kill(i.PID, syscall.SIGSTOP)).To(Succeed())
		Consistently(i.process.done, 1500*time.Millisecond).ShouldNot(BeClosed(), "a stall killed the add-on")
		Expect(syscall.Kill(i.PID, syscall.SIGCONT)).To(Succeed())
		Consistently(state(s), 300*time.Millisecond).Should(Equal(StateRunning))
		now, e := s.Current(context.Background(), "sample", 1)
		Expect(e).NotTo(HaveOccurred())
		Expect(now.Incarnation).To(Equal(i.Incarnation))
		Expect(s.Attempts("sample")).To(BeZero())
	})
	It("kills and restarts a process that does not answer for the whole grace period", func() {
		s := recovering(func(c *Config) { c.HealthGrace = 500 * time.Millisecond })
		i, e := s.Start(context.Background(), fixture("normal", service), 1)
		Expect(e).NotTo(HaveOccurred())
		if s.wslSpec != nil {
			Skip("the process of the supervisor is wsl.exe, not the add-on")
		}
		began := time.Now()
		Expect(syscall.Kill(i.PID, syscall.SIGSTOP)).To(Succeed())
		Eventually(i.process.done, 5*time.Second).Should(BeClosed())
		Expect(time.Since(began)).To(BeNumerically(">=", 500*time.Millisecond))
		Eventually(state(s), 5*time.Second).Should(Equal(StateRunning))
		now, e := s.Current(context.Background(), "sample", 1)
		Expect(e).NotTo(HaveOccurred())
		Expect(now.Incarnation).NotTo(Equal(i.Incarnation))
	})
	It("sees an exit at once while a health probe is pending", func() {
		s := recovering(func(c *Config) { c.HealthTimeout = time.Minute; c.HealthGrace = time.Hour })
		i, e := s.Start(context.Background(), fixture("normal", service), 1)
		Expect(e).NotTo(HaveOccurred())
		if s.wslSpec != nil {
			Skip("the process of the supervisor is wsl.exe, not the add-on")
		}
		Expect(syscall.Kill(i.PID, syscall.SIGSTOP)).To(Succeed())
		time.Sleep(100 * time.Millisecond) // let a probe start and hang
		Expect(i.process.cmd.Process.Kill()).To(Succeed())
		Eventually(attempts(s), 2*time.Second).Should(Equal(1))
		Eventually(state(s), 5*time.Second).Should(Equal(StateRunning))
	})
	It("selects the defaults for times that are not set and refuses negative ones", func() {
		c := Config{StateRoot: realTempDir(), Limits: contract.DefaultLimits(), ReadyTimeout: time.Second, StableHealth: time.Second}
		s, e := NewSupervisor(c)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close(context.Background())).To(Succeed()) })
		Expect(s.config.HealthTimeout).To(Equal(5 * time.Second))
		Expect(s.config.HealthGrace).To(Equal(30 * time.Second))
		Expect(s.config.RetryInterval).To(Equal(3 * time.Minute))
		c.StateRoot, c.RetryInterval = realTempDir(), -time.Second
		_, e = NewSupervisor(c)
		Expect(e).To(MatchError(ErrRuntime))
	})
})
