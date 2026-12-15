//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var _ = Describe("Runtime lifecycle", func() {
	It("distinguishes healthy empty connector discovery from loss of runtime ownership", func() {
		cfg, c, installer := fixture()
		m := open(cfg, c, installer)
		s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: time.Second, StableHealth: time.Second})
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close(ctx)).To(Succeed()) })
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		kinds, e := m.ConnectorKinds(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(kinds).To(BeEmpty())
		Expect(m.Close()).To(Succeed())
		// Close releases the real owner guard. The empty registry must not
		// turn loss of ownership into successful empty discovery.
		_, e = m.ConnectorKinds(ctx)
		Expect(e).To(MatchError(ErrNotOwner))
	})

	It("turns on an add-on that waits for its next restart at once", func() {
		cfg, c, installer := fixture()
		dir := GinkgoT().TempDir()
		out, e := exec.Command("go", "build", "-o", filepath.Join(dir, "fixture"), "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(out))
		data, e := os.ReadFile("../../../tests/addons/fixtures/contracts/service.json")
		Expect(e).NotTo(HaveOccurred())
		manifest, e := contract.ParseManifest(data)
		Expect(e).NotTo(HaveOccurred())
		manifest.Executable = "fixture"
		data, e = json.Marshal(packages.PackageReceipt{Directory: dir, Manifest: manifest})
		Expect(e).NotTo(HaveOccurred())
		file := filepath.Join(dir, "receipt.json")
		Expect(os.WriteFile(file, data, 0400)).To(Succeed())
		m, e := NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		m.journal.Addons["sample"] = Status{AddonID: "sample", Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: packages.PackageReceipt{Directory: dir, Manifest: manifest}}}}
		Expect(m.persist("test")).To(Succeed())
		limits := contract.DefaultLimits()
		limits.BackoffInitial, limits.BackoffMax, limits.BackoffAttempts = 10*time.Millisecond, 10*time.Millisecond, 1
		s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: limits, ReadyTimeout: 5 * time.Second, StableHealth: time.Minute, RetryInterval: time.Hour})
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close(ctx)).To(Succeed()) })
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		running, e := m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())

		// The process dies and cannot be launched, as on a stalled host.
		Expect(os.Rename(file, file+".away")).To(Succeed())
		process, e := os.FindProcess(running.PID)
		Expect(e).NotTo(HaveOccurred())
		Expect(process.Kill()).To(Succeed())
		Eventually(func() int { return s.Attempts("sample") }, 5*time.Second).Should(Equal(2))
		Expect(os.Rename(file+".away", file)).To(Succeed())
		list, e := m.Installed(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].State).To(Equal(addonruntime.StateFailed))
		Expect(list[0].Restarts).To(Equal(2))

		_, e = m.Submit(ctx, actor, LifecycleCommand{OperationID: "retry", AddonID: "sample", Action: "enable", Generation: 1})
		Expect(e).NotTo(HaveOccurred())
		Eventually(func() string { return s.State("sample", 1) }, 5*time.Second).Should(Equal(addonruntime.StateRunning))
	})

	It("executes enabled owner intent on startup and stops on disable and close without forwarder execution", func() {
		cfg, c, installer := fixture()
		dir := GinkgoT().TempDir()
		binary := filepath.Join(dir, "fixture")
		out, e := exec.Command("go", "build", "-o", binary, "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(out))
		data, e := os.ReadFile("../../../tests/addons/fixtures/contracts/service.json")
		Expect(e).NotTo(HaveOccurred())
		manifest, e := contract.ParseManifest(data)
		Expect(e).NotTo(HaveOccurred())
		manifest.Executable = "fixture"
		receipt := packages.PackageReceipt{Directory: dir, Manifest: manifest}
		data, e = json.Marshal(receipt)
		Expect(e).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "receipt.json"), data, 0400)).To(Succeed())
		m, e := NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		m.journal.Addons["sample"] = Status{AddonID: "sample", Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: receipt}}}
		Expect(m.persist("test")).To(Succeed())
		makeRuntime := func() *addonruntime.Supervisor {
			s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: time.Second, StableHealth: time.Second})
			Expect(e).NotTo(HaveOccurred())
			DeferCleanup(func() { Expect(s.Close(ctx)).To(Succeed()) })
			return s
		}
		s := makeRuntime()
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		r, e := s.Registry.Snapshot(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(r).To(HaveLen(1))
		kinds, e := m.ConnectorKinds(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(kinds).To(BeEmpty())
		// A real rename failure during applied persistence closes the runtime.
		journalPath := filepath.Join(cfg.Root, "journal.json")
		m.boundary = func(phase string) error {
			if phase == "prepared" {
				Expect(os.Rename(journalPath, journalPath+".saved")).To(Succeed())
				Expect(os.Mkdir(journalPath, 0700)).To(Succeed())
			}
			return nil
		}
		_, fault := m.Submit(ctx, actor, LifecycleCommand{OperationID: "persistence-fault", AddonID: "sample", Action: "enable"})
		Expect(fault).To(HaveOccurred())
		// The owner guard remains held, but the persistence failure fences
		// its runtime. Discovery must not report an empty healthy registry.
		Expect(m.check(ctx)).To(Succeed())
		_, fault = m.ConnectorKinds(ctx)
		Expect(fault).To(MatchError(addonruntime.ErrRuntime))
		m.boundary = nil
		Expect(os.Remove(journalPath)).To(Succeed())
		Expect(os.Rename(journalPath+".saved", journalPath)).To(Succeed())
		Expect(m.Reconcile(ctx)).To(Equal(ErrRecoveryRequired))
		_, fault = m.Runtime(ctx, "sample")
		Expect(fault).To(HaveOccurred())
		Expect(m.Close()).To(Succeed())
		m, e = NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		Expect(m.Reconcile(ctx)).To(Succeed())
		s = makeRuntime()
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		kinds, e = m.ConnectorKinds(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(kinds).To(BeEmpty())
		old, e := m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(syscall.Kill(old.PID, syscall.SIGKILL)).To(Succeed())
		var current addonruntime.Instance
		Eventually(func() string {
			current, e = m.Runtime(ctx, "sample")
			if e != nil {
				return ""
			}
			return current.Incarnation
		}, 3*time.Second).Should(And(Not(BeEmpty()), Not(Equal(old.Incarnation))))
		env := contract.Envelope{Request: contract.Request{AddonID: "sample", Generation: 1, OperationID: "after-restart", Action: "read", Arguments: json.RawMessage(`{}`)}, Authority: contract.Authority{Actor: actor, Scope: "read", ExpiresAt: time.Now().Add(time.Minute)}}
		_, e = current.Client.Read(ctx, env)
		Expect(e).NotTo(HaveOccurred())
		_, e = old.Client.Read(ctx, env)
		Expect(e).To(HaveOccurred())
		_, e = m.Submit(ctx, actor, LifecycleCommand{OperationID: "disable-runtime", AddonID: "sample", Action: "disable"})
		Expect(e).NotTo(HaveOccurred())
		r, e = s.Registry.Snapshot(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(r).To(BeEmpty())
		_, e = m.Submit(ctx, actor, LifecycleCommand{OperationID: "enable-runtime", AddonID: "sample", Action: "enable"})
		Expect(e).NotTo(HaveOccurred())
		r, e = s.Registry.Snapshot(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(r).To(HaveLen(1))
		Expect(m.Close()).To(Succeed())
		r, e = s.Registry.Snapshot(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(r).To(BeEmpty())
		m, e = NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		s = makeRuntime()
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		r, e = s.Registry.Snapshot(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(r).To(HaveLen(1))
		cfg.InstanceID = "forwarder"
		forwarder, e := NewManager(ctx, cfg, c, nil, nil)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(forwarder.Close)
		local, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: GinkgoT().TempDir(), Limits: contract.DefaultLimits(), ReadyTimeout: time.Second, StableHealth: time.Second})
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(local.Close(ctx)).To(Succeed()) })
		Expect(forwarder.AttachRuntime(ctx, local)).To(Equal(ErrNotOwner))
		r, e = local.Registry.Snapshot(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(r).To(BeEmpty())
	})
})

var _ = Describe("Restart lifecycle cancellation", func() {
	It("retries runtime synchronization after canceled disable and generation upgrade", func() {
		for _, upgrade := range []bool{false, true} {
			cfg, c, installer := fixture()
			dir := GinkgoT().TempDir()
			out, e := exec.Command("go", "build", "-o", filepath.Join(dir, "fixture"), "../../../tests/addons/fixture/cmd").CombinedOutput()
			Expect(e).NotTo(HaveOccurred(), string(out))
			b, e := os.ReadFile("../../../tests/addons/fixtures/contracts/service.json")
			Expect(e).NotTo(HaveOccurred())
			manifest, e := contract.ParseManifest(b)
			Expect(e).NotTo(HaveOccurred())
			manifest.Executable = "fixture"
			receipt := packages.PackageReceipt{Directory: dir, Manifest: manifest}
			b, e = json.Marshal(receipt)
			Expect(e).NotTo(HaveOccurred())
			Expect(os.WriteFile(filepath.Join(dir, "receipt.json"), b, 0400)).To(Succeed())
			m, e := NewManager(ctx, cfg, c, installer, admin)
			Expect(e).NotTo(HaveOccurred())
			DeferCleanup(m.Close)
			m.journal.Addons["sample"] = Status{AddonID: "sample", Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: receipt}}}
			s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: time.Second, StableHealth: time.Second})
			Expect(e).NotTo(HaveOccurred())
			Expect(m.AttachRuntime(ctx, s)).To(Succeed())
			old, e := m.Runtime(ctx, "sample")
			Expect(e).NotTo(HaveOccurred())
			Expect(os.WriteFile(filepath.Join(dir, "fixture.json"), []byte(`{"mode":"never-ready"}`), 0600)).To(Succeed())
			Expect(syscall.Kill(old.PID, syscall.SIGKILL)).To(Succeed())
			var pid int
			Eventually(func() int {
				b, _ := os.ReadFile(filepath.Join(dir, "fixture.pid"))
				pid, _ = strconv.Atoi(string(b))
				return pid
			}, 3*time.Second).Should(And(BeNumerically(">", 0), Not(Equal(old.PID))))
			// Pausing the real replacement ensures cooperative EOF cannot hide overlap.
			Expect(syscall.Kill(pid, syscall.SIGSTOP)).To(Succeed())
			operationCtx, cancelOperation := context.WithCancel(ctx)
			// Cancel only after the durable transition, before runtime cleanup.
			m.boundary = func(phase string) error {
				if phase == "completed" {
					cancelOperation()
				}
				return nil
			}
			var command LifecycleCommand
			if upgrade {
				// Publish a genuine verified package through the catalog and
				// installer, then exercise Submit rather than editing the journal.
				executable, e := os.ReadFile(filepath.Join(dir, "fixture"))
				Expect(e).NotTo(HaveOccurred())
				manifest.Version = "2.0.0"
				manifestBytes, e := json.Marshal(manifest)
				Expect(e).NotTo(HaveOccurred())
				var archive bytes.Buffer
				tw := tar.NewWriter(&archive)
				for name, data := range map[string][]byte{"manifest.json": manifestBytes, "fixture": executable} {
					Expect(tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data))})).To(Succeed())
					_, e = tw.Write(data)
					Expect(e).NotTo(HaveOccurred())
				}
				Expect(tw.Close()).To(Succeed())
				artifact := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive.Bytes()) }))
				DeferCleanup(artifact.Close)
				release := catalog.Release{ID: "sample", Name: "Sample", Version: "2.0.0", Artifact: artifact.URL + "/package.tar", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(archive.Bytes())), OS: manifest.OS, Arch: manifest.Arch}
				library := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_ = catalog.WriteIndex(w, []catalog.Release{release})
				}))
				DeferCleanup(library.Close)
				// Two sources of the owner may not list the same add-on, so the
				// library the fixture started with goes before the new one comes.
				Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "test", Removed: true})).To(Succeed())
				Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "upgrade", Name: "Upgrade", URL: library.URL, Enabled: true, AllowLoopbackHTTP: true})).To(Succeed())
				_, e = c.Sources.Refresh(ctx, "upgrade")
				Expect(e).NotTo(HaveOccurred())
				command = LifecycleCommand{OperationID: "upgrade-starting", AddonID: "sample", Action: "upgrade", SourceID: "upgrade", Version: "2.0.0"}
				// The new generation is proven before the journal moves, so
				// no runtime work is left after the durable transition and the
				// canceled context may find nothing to stop. Either outcome
				// must be repeatable under the same operation ID.
				_, _ = m.Submit(operationCtx, actor, command)
				m.boundary = nil
				_, e = m.Submit(ctx, actor, command)
				Expect(e).NotTo(HaveOccurred())
				next, e := m.Runtime(ctx, "sample")
				Expect(e).NotTo(HaveOccurred())
				Expect(next.Generation).To(Equal(uint64(2)))
			} else {
				command = LifecycleCommand{OperationID: "disable-starting", AddonID: "sample", Action: "disable"}
				_, e = m.Submit(operationCtx, actor, command)
				Expect(e).To(HaveOccurred())
				m.boundary = nil
				_, e = m.Submit(ctx, actor, command)
				Expect(e).NotTo(HaveOccurred())
			}
			cancelOperation()
			if !upgrade {
				Expect(m.instances).To(BeEmpty())
			}
			b, e = os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
			if e == nil {
				fields := strings.Fields(string(b)[strings.LastIndex(string(b), ")")+1:])
				Expect(fields[0]).To(Or(Equal("Z"), Equal("X")))
			} else {
				Expect(os.IsNotExist(e)).To(BeTrue())
			}
			Expect(m.Close()).To(Succeed())
		}
	})
})

var _ = Describe("Runtime startup of many add-ons", func() {
	It("starts the enabled add-ons side by side, so the start takes the slowest ones and not the sum", func() {
		cfg, c, installer := fixture()
		dir := GinkgoT().TempDir()
		real := filepath.Join(dir, "fixture-real")
		out, e := exec.Command("go", "build", "-o", real, "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(out))
		data, e := os.ReadFile("../../../tests/addons/fixtures/contracts/service.json")
		Expect(e).NotTo(HaveOccurred())
		base, e := contract.ParseManifest(data)
		Expect(e).NotTo(HaveOccurred())
		m, e := NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		// Each add-on takes a second to be ready, as a real one that opens a
		// database or probes the host does.
		// The supervisor starts fixtures with a restricted PATH. On NixOS,
		// sleep is only available via the test process's PATH.
		sleep, err := exec.LookPath("sleep")
		Expect(err).NotTo(HaveOccurred())
		const count, boot = 8, time.Second
		for i := range count {
			id := fmt.Sprintf("slow%d", i)
			pkg := filepath.Join(dir, id)
			Expect(os.Mkdir(pkg, 0o700)).To(Succeed())
			script := fmt.Sprintf("#!/bin/sh\n%q %d\nexec %q \"$@\"\n", sleep, int(boot.Seconds()), real)
			Expect(os.WriteFile(filepath.Join(pkg, "fixture"), []byte(script), 0o700)).To(Succeed())
			manifest := base
			manifest.ID, manifest.Executable = id, "fixture"
			receipt := packages.PackageReceipt{Directory: pkg, Manifest: manifest}
			raw, e := json.Marshal(receipt)
			Expect(e).NotTo(HaveOccurred())
			Expect(os.WriteFile(filepath.Join(pkg, "receipt.json"), raw, 0o400)).To(Succeed())
			m.journal.Addons[id] = Status{AddonID: id, Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: receipt}}}
		}
		Expect(m.persist("test")).To(Succeed())
		s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: 10 * time.Second, StableHealth: time.Second})
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close(ctx)).To(Succeed()) })
		began := time.Now()
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		took := time.Since(began)
		r, e := s.Registry.Snapshot(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(r).To(HaveLen(count))
		// Serial start takes count*boot (8s). Four at a time takes two waves.
		Expect(took).To(BeNumerically("<", 5*time.Second), "started %d add-ons in %s", count, took)
		GinkgoWriter.Printf("started %d add-ons of %s boot each in %s\n", count, boot, took)
	})
})

var _ = Describe("Upgrade whose candidate does not start", func() {
	It("logs the start error as the cause and keeps the previous generation running", func() {
		var logged bytes.Buffer
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelWarn}), xlog.LogLevelWarn))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text")) })
		cfg, c, installer := fixture()
		dir := GinkgoT().TempDir()
		out, e := exec.Command("go", "build", "-o", filepath.Join(dir, "fixture"), "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(out))
		b, e := os.ReadFile("../../../tests/addons/fixtures/contracts/service.json")
		Expect(e).NotTo(HaveOccurred())
		manifest, e := contract.ParseManifest(b)
		Expect(e).NotTo(HaveOccurred())
		manifest.Executable = "fixture"
		receipt := packages.PackageReceipt{Directory: dir, Manifest: manifest}
		b, e = json.Marshal(receipt)
		Expect(e).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "receipt.json"), b, 0400)).To(Succeed())
		m, e := NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		m.journal.Addons["sample"] = Status{AddonID: "sample", Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: receipt}}}
		s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: 2 * time.Second, StableHealth: time.Second})
		Expect(e).NotTo(HaveOccurred())
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		old, e := m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(old.Generation).To(Equal(uint64(1)))

		// Version 2 is a genuine package whose executable exits at once and
		// never completes the handshake.
		manifest.Version = "2.0.0"
		manifestBytes, e := json.Marshal(manifest)
		Expect(e).NotTo(HaveOccurred())
		var archive bytes.Buffer
		tw := tar.NewWriter(&archive)
		for name, data := range map[string][]byte{"manifest.json": manifestBytes, "fixture": []byte("#!/bin/sh\necho candidate-boom >&2\nexit 3\n")} {
			Expect(tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data))})).To(Succeed())
			_, e = tw.Write(data)
			Expect(e).NotTo(HaveOccurred())
		}
		Expect(tw.Close()).To(Succeed())
		artifact := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive.Bytes()) }))
		DeferCleanup(artifact.Close)
		release := catalog.Release{ID: "sample", Name: "Sample", Version: "2.0.0", Artifact: artifact.URL + "/package.tar", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(archive.Bytes())), OS: manifest.OS, Arch: manifest.Arch}
		library := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = catalog.WriteIndex(w, []catalog.Release{release})
		}))
		DeferCleanup(library.Close)
		Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "test", Removed: true})).To(Succeed())
		Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "upgrade", Name: "Upgrade", URL: library.URL, Enabled: true, AllowLoopbackHTTP: true})).To(Succeed())
		_, e = c.Sources.Refresh(ctx, "upgrade")
		Expect(e).NotTo(HaveOccurred())

		status, e := m.Submit(ctx, actor, LifecycleCommand{OperationID: "upgrade-bad-candidate", AddonID: "sample", Action: "upgrade", SourceID: "upgrade", Version: "2.0.0"})
		Expect(e).To(MatchError(ErrOperationFailed))
		Expect(status.FailureCode).To(Equal("upgrade_failed"))
		// The error text of the client stays generic.
		Expect(e.Error()).NotTo(ContainSubstring("candidate"))

		line := logged.String()
		Expect(line).To(ContainSubstring("Addon operation failed"))
		Expect(line).To(ContainSubstring("the new generation did not start; the previous generation was kept: addon runtime unavailable or invalid protocol"))
		Expect(line).NotTo(ContainSubstring("no cause recorded"))
		// The cause says how the process ended and what it wrote last.
		Expect(line).To(ContainSubstring("process_exited_before_handshake"))
		Expect(line).To(ContainSubstring("exited 3"))
		Expect(line).To(ContainSubstring(`last output: \"candidate-boom\"`))

		// The previous generation is the journaled one and the running one.
		Expect(m.journal.Addons["sample"].Generation).To(Equal(uint64(1)))
		now, e := m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(now.Generation).To(Equal(uint64(1)))
	})
})

var _ = Describe("The text of a cause in the owner log", func() {
	It("is one bounded line without credentials", func() {
		text := boundCause("start: dial https://user:hunter2@example.test/x failed\nAPI_TOKEN=abc123 password: s3cret " + strings.Repeat("x", 1000))
		Expect(text).NotTo(ContainSubstring("hunter2"))
		Expect(text).NotTo(ContainSubstring("abc123"))
		Expect(text).NotTo(ContainSubstring("s3cret"))
		Expect(text).NotTo(ContainSubstring("\n"))
		Expect(len([]rune(text))).To(BeNumerically("<=", maxCauseText+3))
	})
})

var _ = Describe("The cause of a candidate that did not start", func() {
	It("carries the launch stage and reason in the log, bounded and without credentials", func() {
		cause := startCause(&addonruntime.LaunchFailure{Stage: addonruntime.StageProcessExited, Reason: "exited 3; last output: \"dial https://user:hunter2@example.test/x API_TOKEN=abc123\" " + strings.Repeat("y", 1000)})
		text := cause.Error()
		Expect(text).To(ContainSubstring("the new generation did not start; the previous generation was kept: addon runtime unavailable or invalid protocol: process_exited_before_handshake: exited 3"))
		Expect(text).NotTo(ContainSubstring("hunter2"))
		Expect(text).NotTo(ContainSubstring("abc123"))
		Expect(len([]rune(text))).To(BeNumerically("<", 600))
	})
})

var _ = Describe("Upgrade of a running add-on whose manifest has an empty list", func() {
	It("starts the new generation", func() {
		// The manifest of a shipped add-on with "sorts": [], made runnable
		// here: the fixture binary stands in for its executable.
		shipped, e := os.ReadFile("../../../addons/pirateface-search/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		manifestFor := func(version string) []byte {
			var raw map[string]any
			Expect(json.Unmarshal(shipped, &raw)).To(Succeed())
			raw["id"], raw["version"], raw["executable"] = "sample", version, "fixture"
			raw["os"], raw["arch"] = goruntime.GOOS, goruntime.GOARCH
			b, e := json.Marshal(raw)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(b)).To(ContainSubstring(`"sorts":[]`))
			return b
		}
		cfg, c, installer := fixture()
		installer.Host = contract.HostCompatibility{Host: contract.HostVersion, API: contract.HostAPIVersion, Protocol: contract.HostProtocolVersion, SDK: contract.HostSDKVersion, DataFormat: contract.HostDataFormatVersion, FeatureLevel: contract.HostFeatureLevel, OS: goruntime.GOOS, Arch: goruntime.GOARCH}
		dir := GinkgoT().TempDir()
		binary, e := os.ReadFile(func() string {
			p := filepath.Join(GinkgoT().TempDir(), "fixture")
			out, e := exec.Command("go", "build", "-o", p, "../../../tests/addons/fixture/cmd").CombinedOutput()
			Expect(e).NotTo(HaveOccurred(), string(out))
			return p
		}())
		Expect(e).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "fixture"), binary, 0500)).To(Succeed())
		manifest, e := contract.ParseManifest(manifestFor("1.0.0"))
		Expect(e).NotTo(HaveOccurred())
		// Generation 1 is journaled as a restarted owner loads it: decoded
		// from JSON, so it matches its receipt.json either way. Only the
		// upgrade takes the receipt that Commit returns.
		b, e := json.Marshal(packages.PackageReceipt{Directory: dir, Manifest: manifest})
		Expect(e).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "receipt.json"), b, 0400)).To(Succeed())
		var receipt packages.PackageReceipt
		Expect(json.Unmarshal(b, &receipt)).To(Succeed())
		m, e := NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		m.journal.Addons["sample"] = Status{AddonID: "sample", Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: receipt}}}
		s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: 2 * time.Second, StableHealth: time.Second})
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close(ctx)).To(Succeed()) })
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		old, e := m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(old.Generation).To(Equal(uint64(1)))

		var archive bytes.Buffer
		tw := tar.NewWriter(&archive)
		for name, data := range map[string][]byte{"manifest.json": manifestFor("2.0.0"), "fixture": binary} {
			Expect(tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data))})).To(Succeed())
			_, e = tw.Write(data)
			Expect(e).NotTo(HaveOccurred())
		}
		Expect(tw.Close()).To(Succeed())
		artifact := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive.Bytes()) }))
		DeferCleanup(artifact.Close)
		release := catalog.Release{ID: "sample", Name: "Sample", Version: "2.0.0", Artifact: artifact.URL + "/package.tar", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(archive.Bytes())), OS: manifest.OS, Arch: manifest.Arch}
		library := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = catalog.WriteIndex(w, []catalog.Release{release})
		}))
		DeferCleanup(library.Close)
		Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "test", Removed: true})).To(Succeed())
		Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "upgrade", Name: "Upgrade", URL: library.URL, Enabled: true, AllowLoopbackHTTP: true})).To(Succeed())
		_, e = c.Sources.Refresh(ctx, "upgrade")
		Expect(e).NotTo(HaveOccurred())

		_, e = m.Submit(ctx, actor, LifecycleCommand{OperationID: "upgrade-empty-list", AddonID: "sample", Action: "upgrade", SourceID: "upgrade", Version: "2.0.0"})
		Expect(e).NotTo(HaveOccurred())
		Expect(m.journal.Addons["sample"].Generation).To(Equal(uint64(2)))
		now, e := m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(now.Generation).To(Equal(uint64(2)))
		Expect(now.PID).NotTo(Equal(old.PID))
	})
})

var _ = Describe("Restart after an upgrade whose candidate does not start", func() {
	It("removes the package of the failed candidate and keeps the running add-on", func() {
		cfg, c, installer := fixture()
		dir := filepath.Join(cfg.Root, "packages", "package-stage-1")
		Expect(os.MkdirAll(dir, 0700)).To(Succeed())
		out, e := exec.Command("go", "build", "-o", filepath.Join(dir, "fixture"), "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(out))
		b, e := os.ReadFile("../../../tests/addons/fixtures/contracts/service.json")
		Expect(e).NotTo(HaveOccurred())
		manifest, e := contract.ParseManifest(b)
		Expect(e).NotTo(HaveOccurred())
		manifest.Executable = "fixture"
		b, e = json.Marshal(packages.PackageReceipt{Directory: dir, Manifest: manifest})
		Expect(e).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "receipt.json"), b, 0400)).To(Succeed())
		var receipt packages.PackageReceipt
		Expect(json.Unmarshal(b, &receipt)).To(Succeed())
		m, e := NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		m.journal.Addons["sample"] = Status{AddonID: "sample", Installed: true, DesiredEnabled: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: receipt}}}
		runtimeConfig := addonruntime.Config{StateRoot: filepath.Join(cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: 2 * time.Second, StableHealth: time.Second}
		s, e := addonruntime.NewSupervisor(runtimeConfig)
		Expect(e).NotTo(HaveOccurred())
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())

		manifest.Version = "2.0.0"
		manifestBytes, e := json.Marshal(manifest)
		Expect(e).NotTo(HaveOccurred())
		var archive bytes.Buffer
		tw := tar.NewWriter(&archive)
		for name, data := range map[string][]byte{"manifest.json": manifestBytes, "fixture": []byte("#!/bin/sh\nexit 3\n")} {
			Expect(tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data))})).To(Succeed())
			_, e = tw.Write(data)
			Expect(e).NotTo(HaveOccurred())
		}
		Expect(tw.Close()).To(Succeed())
		artifact := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive.Bytes()) }))
		DeferCleanup(artifact.Close)
		release := catalog.Release{ID: "sample", Name: "Sample", Version: "2.0.0", Artifact: artifact.URL + "/package.tar", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(archive.Bytes())), OS: manifest.OS, Arch: manifest.Arch}
		library := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = catalog.WriteIndex(w, []catalog.Release{release})
		}))
		DeferCleanup(library.Close)
		Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "test", Removed: true})).To(Succeed())
		Expect(c.Sources.Save(ctx, actor, catalog.Source{ID: "upgrade", Name: "Upgrade", URL: library.URL, Enabled: true, AllowLoopbackHTTP: true})).To(Succeed())
		_, e = c.Sources.Refresh(ctx, "upgrade")
		Expect(e).NotTo(HaveOccurred())

		_, e = m.Submit(ctx, actor, LifecycleCommand{OperationID: "upgrade-bad-candidate", AddonID: "sample", Action: "upgrade", SourceID: "upgrade", Version: "2.0.0"})
		Expect(e).To(MatchError(ErrOperationFailed))
		candidates := func() []string {
			entries, e := os.ReadDir(filepath.Join(cfg.Root, "packages"))
			Expect(e).NotTo(HaveOccurred())
			var out []string
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "package-") && entry.Name() != "package-stage-1" {
					out = append(out, entry.Name())
				}
			}
			return out
		}
		Expect(candidates()).To(HaveLen(1))
		Expect(m.Close()).To(Succeed())

		m, e = NewManager(ctx, cfg, c, installer, admin)
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		Expect(m.Reconcile(ctx)).To(Succeed())
		Expect(candidates()).To(BeEmpty())
		s, e = addonruntime.NewSupervisor(runtimeConfig)
		Expect(e).NotTo(HaveOccurred())
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		now, e := m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(now.Generation).To(Equal(uint64(1)))
		Expect(filepath.Join(dir, "fixture")).To(BeAnExistingFile())
	})
})

var _ = Describe("upgrade isolation", func() {
	DescribeTable("keeps a second service available", func(outcome string) {
		r := newUpdateRig(false)
		m := r.m
		dir := GinkgoT().TempDir()
		binary := filepath.Join(dir, "fixture")
		out, err := exec.Command("go", "build", "-o", binary, "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		launch := fmt.Sprintf("exec %q \"$@\"\n", binary)
		for _, id := range []string{"sample", "other"} {
			r.lib.publishAs(id, "1.2.3", "", "#!/bin/sh\n"+launch, catalog.Requirements{})
		}
		// The child signals before it reads the startup handshake. It cannot
		// become ready until the unrelated client has received a real reply.
		entered, release := filepath.Join(dir, "entered"), filepath.Join(dir, "release")
		sleep, err := exec.LookPath("sleep")
		Expect(err).NotTo(HaveOccurred())
		gate := fmt.Sprintf("#!/bin/sh\n: > %q\nwhile [ ! -f %q ]; do %q .01; done\n", entered, release, sleep)
		if outcome == "rollback" {
			launch = "exit 3\n"
		}
		r.lib.publish("2.0.0", "", gate+launch, catalog.Requirements{})
		r.lib.refresh()
		s, err := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(r.cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: 10 * time.Second, StableHealth: time.Second})
		Expect(err).NotTo(HaveOccurred())
		Expect(m.AttachRuntime(ctx, s)).To(Succeed())
		for _, id := range []string{"sample", "other"} {
			for _, action := range []string{"install", "enable"} {
				cmd := command(action+"-"+id, action)
				cmd.AddonID = id
				_, err = m.Submit(ctx, actor, cmd)
				Expect(err).NotTo(HaveOccurred())
			}
		}
		data := filepath.Join(r.cfg.Root, "data", "sample")
		if outcome != "plain" {
			Expect(os.MkdirAll(data, 0700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(data, "retained"), []byte("last good"), 0600)).To(Succeed())
		}
		backup, resume := make(chan struct{}), make(chan struct{})
		defer func() {
			select {
			case <-resume:
			default:
				close(resume)
			}
			_ = os.WriteFile(release, nil, 0600)
		}()
		var policy recovery.PolicyPort = &upgradePolicy{exporting: func() { close(backup); <-resume }}
		if outcome == "failed backup" {
			policy = &failingExport{}
		}
		rec, err := recovery.New(recovery.Config{Root: r.cfg.Root, Host: m.RecoveryHost(), Policy: policy, Admin: admin})
		Expect(err).NotTo(HaveOccurred())
		m.SetRecovery(rec)
		cmd := command("upgrade-a", "upgrade")
		cmd.Version = "2.0.0"
		_, err = m.SubmitUpgrade(ctx, actor, cmd)
		Expect(err).NotTo(HaveOccurred())
		check := func() {
			GinkgoHelper()
			done := make(chan error, 1)
			go func() {
				st, e := m.Status(ctx, "other")
				if e == nil {
					_, e = m.DeclaredCapabilities(ctx, "other", st.Generation)
				}
				if e == nil {
					var current addonruntime.Instance
					current, e = m.Runtime(ctx, "other")
					if e == nil {
						_, e = current.Client.Read(ctx, contract.Envelope{Request: contract.Request{AddonID: "other", Generation: 1, OperationID: "read", Action: "read", Arguments: json.RawMessage(`{}`)}, Authority: contract.Authority{Actor: actor, Scope: "read", ExpiresAt: time.Now().Add(time.Minute)}})
					}
				}
				done <- e
			}()
			Eventually(done, 2*time.Second).Should(Receive(BeNil()))
			_, err := rec.Backup(ctx, "sample")
			Expect(err).To(MatchError(recovery.ErrBusy))
			info, err := m.RecoveryHost().Info(ctx, "other")
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Running).To(BeTrue())
			replay, err := m.SubmitUpgrade(ctx, actor, cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(replay.Phase).To(Equal("running"))
			other := cmd
			other.OperationID = "conflicting"
			_, err = m.SubmitUpgrade(ctx, actor, other)
			Expect(err).To(MatchError(ErrConflict))
		}
		if outcome != "plain" && outcome != "failed backup" {
			Eventually(backup, 5*time.Second).Should(BeClosed())
			check()
			// A second durable queue write must survive A's publication.
			queued := command("queued-b", "upgrade")
			queued.AddonID = "other"
			queued.Approval = &HostApproval{Digest: "unpinned"}
			_, err = m.AcceptInstall(ctx, actor, queued)
			Expect(err).NotTo(HaveOccurred())
			close(resume)
		}
		if outcome != "failed backup" {
			Eventually(entered, 5*time.Second).Should(BeAnExistingFile())
			check()
			Expect(os.WriteFile(release, nil, 0600)).To(Succeed())
		}
		phase, want := "completed", uint64(2)
		if outcome == "rollback" || outcome == "failed backup" {
			phase, want = "failed", 1
		}
		Eventually(func() string { op, _ := m.OperationStatus(ctx, actor, cmd.OperationID); return op.Phase }, 5*time.Second).Should(Equal(phase))
		m.upgradeWG.Wait()
		current, err := m.Runtime(ctx, "sample")
		Expect(err).NotTo(HaveOccurred())
		Expect(current.Generation).To(Equal(want))
		if outcome != "plain" && outcome != "failed backup" {
			_, err = m.DropAccepted(ctx, actor, "queued-b")
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(m.Close()).To(Succeed())
		reopened := open(r.cfg, m.catalog, m.installer)
		Expect(reopened.Reconcile(ctx)).To(Succeed())
		for id, generation := range map[string]uint64{"sample": want, "other": 1} {
			st, err := reopened.Status(ctx, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(st.Generation).To(Equal(generation))
			Expect(st.DesiredEnabled).To(BeTrue())
		}
		if outcome != "plain" && outcome != "failed backup" {
			op, err := reopened.OperationStatus(ctx, actor, "queued-b")
			Expect(err).NotTo(HaveOccurred())
			Expect(op.FailureCode).To(Equal(FailureCancelled))
		}
	}, Entry("during verified backup and candidate startup", "success"), Entry("on startup failure and rollback", "rollback"), Entry("on failed backup", "failed backup"), Entry("during startup without recovery", "plain"))
})
