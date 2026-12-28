package model

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("How a backend process ended", func() {
	signaled := func(name string) exitInfo { return exitInfo{known: true, code: -1, signaled: true, signal: name} }

	DescribeTable("classifyExit",
		func(asked StopReason, shuttingDown bool, exit exitInfo, status RunStatus, reason StopReason) {
			gotStatus, gotReason := classifyExit(asked, shuttingDown, exit)
			Expect(gotStatus).To(Equal(status))
			Expect(gotReason).To(Equal(reason))
		},
		Entry("a stop that was asked for is never a crash", StopIdle, false, signaled("SIGKILL"), RunStopped, StopIdle),
		Entry("an error code is a crash", StopReason(""), false, exitInfo{known: true, code: 3}, RunCrashed, StopReason("")),
		Entry("a kill from outside is a crash", StopReason(""), false, signaled("SIGKILL"), RunCrashed, StopReason("")),
		Entry("a signal without a name is a crash", StopReason(""), false, signaled(""), RunCrashed, StopReason("")),
		Entry("an exit without an error is no crash", StopReason(""), false, exitInfo{known: true}, RunExited, StopReason("")),
		Entry("a request to end from outside is no crash", StopReason(""), false, signaled("SIGTERM"), RunExited, StopReason("")),
		Entry("a request to end during the shutdown belongs to it", StopReason(""), true, signaled("SIGTERM"), RunStopped, StopShutdown),
		Entry("an error during the shutdown is still a crash", StopReason(""), true, signaled("SIGSEGV"), RunCrashed, StopReason("")),
		Entry("an unread exit is unknown", StopReason(""), false, exitInfo{}, RunUnknown, StopReason("")),
	)

	Describe("the record of a process", func() {
		var (
			ml  *ModelLoader
			dir string
		)
		BeforeEach(func() {
			if runtime.GOOS == "windows" {
				Skip("starts a shell script")
			}
			dir = GinkgoT().TempDir()
			ml = NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: dir}})
			ml.SetBackendLoggingEnabled(true)
		})
		start := func(script string) string {
			path := filepath.Join(dir, "my-backend", "run.sh")
			Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
			Expect(os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700)).To(Succeed())
			return path
		}
		latest := func() BackendRun {
			runs := ml.BackendLogs().Runs()
			Expect(runs).NotTo(BeEmpty())
			return runs[0]
		}
		status := func() RunStatus { return latest().Status }

		It("holds the exit code of a crash, after its last line", func() {
			_, err := ml.StartProcess(start("echo one >&2; printf 'the last words' >&2; exit 42"), "m", "127.0.0.1:1", nil)
			Expect(err).NotTo(HaveOccurred())
			Eventually(status, "10s").Should(Equal(RunCrashed))
			run := latest()
			Expect(run.ExitCode).To(HaveValue(Equal(42)))
			Expect(run.Signaled).To(BeFalse())
			Expect(run.EndedAt).NotTo(BeNil())
			Expect(run.Model).To(Equal("m"))
			Expect(run.Backend).To(Equal("my-backend"))
			lines := ml.BackendLogs().GetLines("m")
			Expect(lines).To(HaveLen(2))
			Expect(lines[1].Text).To(Equal("the last words"))
			Expect(lines[1].Run).To(Equal(run.ID))
		})

		It("tells a kill from outside from a stop of LocalAI", func() {
			p, err := ml.StartProcess(start("exec sleep 300"), "m", "127.0.0.1:1", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(status()).To(Equal(RunRunning))
			victim, err := os.FindProcess(latest().PID)
			Expect(err).NotTo(HaveOccurred())
			Expect(victim.Kill()).To(Succeed())
			Eventually(status, "10s").Should(Equal(RunCrashed))
			Expect(latest().Signaled).To(BeTrue())
			Expect(latest().ExitCode).To(BeNil())
			// Only some kernels tell the signal. Another name would be wrong.
			Expect(latest().Signal).To(BeElementOf("", "SIGKILL"))
			Expect(ProcessAlive(p)).To(BeFalse())

			p, err = ml.StartProcess(start("exec sleep 300"), "m", "127.0.0.1:1", nil)
			Expect(err).NotTo(HaveOccurred())
			ml.NoteStop(p, StopLimit)
			Expect(p.Stop()).To(Succeed())
			Eventually(status, "10s").Should(Equal(RunStopped))
			Expect(latest().StopReason).To(Equal(StopLimit))
		})

		It("keeps a crash that ended the process before the cleanup of the load", func() {
			p, err := ml.StartProcess(start("exit 7"), "m", "127.0.0.1:1", nil)
			Expect(err).NotTo(HaveOccurred())
			ml.NoteFailedLoad(p)
			Eventually(status, "10s").Should(Equal(RunCrashed))
		})

		It("has none for the check of a backend build", func() {
			p, err := ml.StartCheckProcess(start("exit 7"), "m#upgrade-check", "127.0.0.1:1", nil)
			Expect(err).NotTo(HaveOccurred())
			Eventually(p.Done(), "10s").Should(BeClosed())
			Expect(ml.BackendLogs().Runs()).To(BeEmpty())
		})
	})

	It("keeps a bounded number of records and never drops one that runs", func() {
		s := NewBackendLogStore(10)
		first := s.StartRun("m", "b", 1)
		for range maxRunsPerKey + 5 {
			s.endRun(s.StartRun("m", "b", 2), RunCrashed, "", exitInfo{known: true, code: 1})
		}
		for i := range maxRuns + 10 {
			s.endRun(s.StartRun(fmt.Sprintf("m%d", i), "b", 2), RunStopped, StopIdle, exitInfo{})
		}
		runs := s.Runs()
		Expect(len(runs)).To(BeNumerically("<=", maxRuns+1))
		Expect(runs[len(runs)-1].ID).To(Equal(first))
	})

	It("dismisses crashes only", func() {
		s := NewBackendLogStore(10)
		id := s.StartRun("m", "b", 1)
		Expect(s.DismissRun(id)).To(MatchError(ErrRunNotFound))
		s.endRun(id, RunCrashed, "", exitInfo{known: true, code: 1})
		Expect(s.DismissRun(id)).To(Succeed())
		Expect(s.Runs()[0].Dismissed).To(BeTrue())
	})
})

var _ = Describe("The stored backend logs", func() {
	var dir string
	conf := func() LogPersistence { return LogPersistence{Enabled: true, Dir: dir} }
	open := func(c LogPersistence) *BackendLogStore {
		s := NewBackendLogStore(5)
		Expect(s.SetPersistence(c)).To(Succeed())
		DeferCleanup(s.Close)
		return s
	}
	texts := func(lines []BackendLogLine) []string {
		var out []string
		for _, l := range lines {
			out = append(out, l.Text)
		}
		return out
	}
	stored := func() string {
		var all strings.Builder
		Expect(filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			// The lock file is locked by the store: Windows refuses to read it.
			if err != nil || d.IsDir() || d.Name() == ".lock" {
				return err
			}
			data, err := os.ReadFile(path)
			all.Write(data)
			return err
		})).To(Succeed())
		return all.String()
	}
	BeforeEach(func() { dir = filepath.Join(GinkgoT().TempDir(), "backend-logs") })

	It("survive a restart, with the records of the processes", func() {
		s := open(conf())
		crashed := s.StartRun("m", "b", 1)
		for i := range 8 {
			s.AppendRunLine(crashed, "m", "stderr", fmt.Sprintf("line %d", i))
		}
		s.endRun(crashed, RunCrashed, "", exitInfo{known: true, code: 3})
		// Nobody sees the end of this one, as when LocalAI is killed.
		open2 := s.StartRun("other#1", "b", 2)
		s.disk.Swap(nil).close()

		next := open(conf())
		Expect(texts(next.GetLines("m"))).To(Equal([]string{"line 3", "line 4", "line 5", "line 6", "line 7"}))
		runs := next.Runs()
		Expect(runs).To(HaveLen(2))
		Expect(runs[0].ID).To(Equal(open2))
		Expect(runs[0].Status).To(Equal(RunUnknown))
		Expect(runs[0].EndedAt).To(BeNil())
		Expect(runs[0].Replica).To(Equal(1))
		Expect(runs[1].Status).To(Equal(RunCrashed))
		Expect(runs[1].Earlier).To(BeTrue())
	})

	It("read an earlier process that the memory no longer holds", func() {
		s := open(conf())
		old, now := s.StartRun("m#0", "b", 1), s.StartRun("m#0", "b", 2)
		s.AppendRunLine(old, "m#0", "stderr", "why it crashed")
		for range 9 {
			s.AppendRunLine(now, "m#0", "stderr", "noise")
		}
		Expect(texts(s.GetLines("m"))).NotTo(ContainElement("why it crashed"))
		Expect(texts(s.GetRunLines("m", old))).To(Equal([]string{"why it crashed"}))
	})

	It("are private to the user of the server", func() {
		if runtime.GOOS == "windows" {
			Skip("no permission bits")
		}
		s := open(conf())
		s.AppendRunLine(s.StartRun("m", "b", 1), "m", "stderr", "x")
		Expect(filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			Expect(err).NotTo(HaveOccurred())
			info, err := d.Info()
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Mode().Perm()&0o077).To(BeZero(), path)
			return nil
		})).To(Succeed())
	})

	It("stay under the size limit and keep the newest lines", func() {
		c := conf()
		c.MaxSizeMB = 1
		s := open(c)
		run := s.StartRun("m", "b", 1)
		text := strings.Repeat("x", 1000)
		for i := range 3000 {
			s.AppendRunLine(run, "m", "stdout", fmt.Sprintf("%d %s", i, text))
		}
		Expect(s.Storage().UsedBytes).To(BeNumerically("<=", 1<<20))
		Expect(len(stored())).To(BeNumerically("<=", 1<<20+64<<10))
		lines := s.GetRunLines("m", run)
		Expect(lines[len(lines)-1].Text).To(HavePrefix("2999 "))
	})

	It("cut a very long line on the disk only", func() {
		s := open(conf())
		run := s.StartRun("m", "b", 1)
		s.AppendRunLine(run, "m", "stdout", strings.Repeat("x", maxStoredLine*3))
		Expect(s.GetLines("m")[0].Text).To(HaveLen(maxStoredLine * 3))
		Expect(len(s.GetRunLines("m", run)[0].Text)).To(BeNumerically("<", maxStoredLine+10))
	})

	It("go after the age limit", func() {
		s := open(conf())
		s.AppendRunLine(s.StartRun("m", "b", 1), "m", "stdout", "old line")
		s.disk.Load().mu.Lock()
		s.disk.Load().prune(time.Now().Add(8 * 24 * time.Hour))
		s.disk.Load().mu.Unlock()
		Expect(stored()).NotTo(ContainSubstring("old line"))
		s.AppendRunLine(s.Runs()[0].ID, "m", "stdout", "a new file")
		Expect(stored()).To(ContainSubstring("a new file"))
	})

	It("go with a clear, and when persistence is turned off", func() {
		s := open(conf())
		run := s.StartRun("m", "b", 1)
		s.AppendRunLine(run, "m", "stdout", "secret one")
		s.AppendRunLine(run, "n", "stdout", "secret two")
		s.Clear("m")
		Expect(stored()).NotTo(ContainSubstring("secret one"))
		Expect(stored()).To(ContainSubstring("secret two"))

		off := conf()
		off.Enabled = false
		Expect(s.SetPersistence(off)).To(Succeed())
		Expect(stored()).To(BeEmpty())
		Expect(s.Storage().Persisted).To(BeFalse())
		s.AppendRunLine(run, "m", "stdout", "secret three")
		Expect(stored()).To(BeEmpty())
		Expect(s.GetLines("m")).To(HaveLen(1))
	})

	It("of two processes that share a directory stay apart", func() {
		a, b := open(conf()), open(conf())
		a.AppendRunLine(a.StartRun("m", "b", 1), "m", "stdout", "from a")
		b.AppendRunLine(b.StartRun("m", "b", 1), "m", "stdout", "from b")
		Expect(texts(a.GetRunLines("m", a.Runs()[0].ID))).To(Equal([]string{"from a"}))
		Expect(a.Runs()).To(HaveLen(1))
		Expect(b.Runs()).To(HaveLen(1))
	})

	It("skip a line that a power cut left unfinished", func() {
		s := open(conf())
		run := s.StartRun("m", "b", 1)
		s.AppendRunLine(run, "m", "stdout", "whole")
		s.disk.Swap(nil).close()
		segment := listSegments(filepath.Join(dir, "0"))[0].path
		f, err := os.OpenFile(segment, os.O_APPEND|os.O_WRONLY, 0o600)
		Expect(err).NotTo(HaveOccurred())
		_, err = f.WriteString(`{"t":"2026`)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.Close()).To(Succeed())
		Expect(texts(open(conf()).GetLines("m"))).To(Equal([]string{"whole"}))
	})
})
