// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/upgraderun"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Instance operations for add-ons", func() {
	var (
		a    *Application
		host addonInstance
		dir  string
		ctx  = context.Background()
	)
	on, off := true, false

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		for _, d := range []string{"models", "backends"} {
			Expect(os.MkdirAll(filepath.Join(dir, d), 0700)).To(Succeed())
		}
		state, err := system.GetSystemState(system.WithModelPath(filepath.Join(dir, "models")), system.WithBackendPath(filepath.Join(dir, "backends")))
		Expect(err).NotTo(HaveOccurred())
		owner, err := hostsettings.Open(filepath.Join(dir, "policy.json"), &hostsettings.Migration{Mode: hostsettings.Standalone, Source: "test", Version: "1", Candidates: []hostsettings.Policy{{}}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(owner.Close)
		index := filepath.Join(dir, "models", "index.yaml")
		Expect(os.WriteFile(index, []byte("- name: needs-engine\n  backend: absent-engine\n- name: plain\n"+
			"- name: configured\n  config_file:\n    backend: engine\n  overrides:\n    context_size: 512\n"), 0600)).To(Succeed())
		backendIndex := filepath.Join(dir, "backends", "index.yaml")
		// A directory is a backend source, so the install needs no network.
		source := filepath.Join(dir, "backends", "source.backup")
		writeBackend(source, "")
		Expect(os.WriteFile(backendIndex, []byte("- name: engine\n  uri: "+source+"\n  version: \"2\"\n"+
			"- name: meta-engine\n  capabilities:\n    default: engine\n"), 0600)).To(Succeed())
		cfg := &config.ApplicationConfig{Context: ctx, SystemState: state, DynamicConfigsDir: dir,
			Addons:           config.AddonConfig{Enabled: true},
			Galleries:        []config.Gallery{{Name: "test", URL: "file://" + index}},
			BackendGalleries: []config.Gallery{{Name: "test", URL: "file://" + backendIndex}}}
		a = &Application{applicationConfig: cfg, startupConfig: &config.ApplicationConfig{},
			addonHostSettings: owner, addonGateway: &gateway.Gateway{HostSettings: owner}}
		a.galleryService = galleryop.NewGalleryService(cfg, nil)
		a.markStartupComplete()
		host = addonInstance{a}
	})

	It("changes what the next automatic pass reads, and persists it", func() {
		enabled, err := a.addonUpgradePolicy(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(enabled).To(BeFalse())

		got, err := host.SetUpdateSettings(ctx, hostops.UpdateSettingsPatch{AutoUpgradeAddons: &on, AutoUpgradeBackends: &on})
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(hostops.UpdateSettings{AutoUpgradeAddons: true, AutoUpgradeBackends: true}))
		Expect(a.addonUpgradePolicy(ctx)).To(BeTrue())
		// The backend checker reads this field at each pass.
		Expect(a.applicationConfig.AutoUpgradeBackends).To(BeTrue())
		persisted, err := a.applicationConfig.ReadPersistedSettings()
		Expect(err).NotTo(HaveOccurred())
		Expect(persisted.AutoUpgradeBackends).To(HaveValue(BeTrue()))
		Expect(persisted.AutoUpgradeAddons).To(BeNil(), "the owner policy holds the add-on switch")

		got, err = host.SetUpdateSettings(ctx, hostops.UpdateSettingsPatch{AutoUpgradeBackends: &off})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.AutoUpgradeBackends).To(BeFalse())
		Expect(got.AutoUpgradeAddons).To(BeTrue(), "the switch not named stays")
	})

	DescribeTable("changes nothing when the deployment decides the backend switch",
		func(lock func(*Application)) {
			lock(a)
			_, err := host.SetUpdateSettings(ctx, hostops.UpdateSettingsPatch{AutoUpgradeAddons: &on, AutoUpgradeBackends: &off})
			Expect(err).To(MatchError(hostops.ErrConflict))
			Expect(a.addonUpgradePolicy(ctx)).To(BeFalse())
			Expect(filepath.Join(dir, "runtime_settings.json")).NotTo(BeAnExistingFile())
			got, err := host.UpdateSettings(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(got.AutoUpgradeBackendsLocked).To(BeTrue())
		},
		Entry("set by the environment or a flag", func(a *Application) { a.startupConfig.AutoUpgradeBackends = true }),
		Entry("runtime settings off", func(a *Application) { a.applicationConfig.DisableRuntimeSettings = true }),
	)

	It("refuses installs that the deployment turned off", func() {
		a.applicationConfig.DisableBackendInstall = true
		_, err := host.InstallBackend(ctx, "some-addon", "any")
		Expect(err).To(MatchError(hostops.ErrConflict))
		_, err = host.UpgradeBackend(ctx, "fixture-distro", "any")
		Expect(err).To(MatchError(hostops.ErrConflict))
		_, err = host.InstallModel(ctx, "some-addon", "needs-engine")
		Expect(err).To(MatchError(hostops.ErrConflict))
		Expect(host.ListBackends(ctx)).To(HaveField("InstallDisabled", true))

		a.applicationConfig.DisableBackendInstall = false
		a.applicationConfig.DisableGalleryEndpoint = true
		for _, call := range []func() error{
			func() error { _, err := host.InstallModel(ctx, "some-addon", "plain"); return err },
			func() error { _, err := host.InstallBackend(ctx, "some-addon", "any"); return err },
			func() error { _, err := host.UpgradeBackend(ctx, "fixture-distro", "any"); return err },
			func() error { _, err := host.ListBackends(ctx); return err },
			func() error { _, err := host.Recommend(ctx); return err },
		} {
			Expect(call()).To(MatchError(hostops.ErrConflict))
		}
	})

	It("installs only what the configured galleries list", func() {
		_, err := host.InstallModel(ctx, "some-addon", "unlisted")
		Expect(err).To(MatchError(hostops.ErrNotFound))
		_, err = host.InstallBackend(ctx, "some-addon", "unlisted")
		Expect(err).To(MatchError(hostops.ErrNotFound))
		_, err = host.UpgradeBackend(ctx, "fixture-distro", "unlisted")
		Expect(err).To(MatchError(hostops.ErrNotFound))

		id, err := host.InstallModel(ctx, "some-addon", "plain")
		Expect(err).NotTo(HaveOccurred())
		// Nothing works the queue here.
		status, ok := host.JobStatus(id)
		Expect(ok).To(BeTrue())
		Expect(status.State).To(Equal(hostops.JobQueued))
		_, ok = host.JobStatus("unknown")
		Expect(ok).To(BeFalse())
	})

	DescribeTable("reads the state of a gallery operation",
		func(status galleryop.OpStatus, want hostops.JobStatus) {
			a.galleryService.UpdateStatus("j", &status)
			got, ok := host.JobStatus("j")
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(want))
		},
		Entry("running", galleryop.OpStatus{Progress: 40}, hostops.JobStatus{State: hostops.JobRunning, Progress: 40}),
		Entry("done", galleryop.OpStatus{Processed: true}, hostops.JobStatus{State: hostops.JobDone, Progress: 100}),
		Entry("failed", galleryop.OpStatus{Processed: true, Error: errors.New("boom")}, hostops.JobStatus{State: hostops.JobFailed, Error: "boom"}),
		Entry("cancelled", galleryop.OpStatus{Processed: true, Cancelled: true}, hostops.JobStatus{State: hostops.JobCancelled}),
	)

	It("answers nothing about installs before LocalAI has started", func() {
		a.startupComplete.Store(false)
		_, err := host.InstallModel(ctx, "some-addon", "plain")
		Expect(err).To(HaveOccurred())
		Expect(err).NotTo(MatchError(hostops.ErrConflict))
		_, ok := host.JobStatus("x")
		Expect(ok).To(BeFalse())
	})

	modelConfig := func() string { return filepath.Join(dir, "models", "configured.yaml") }
	backendDir := func(name string) string { return filepath.Join(dir, "backends", name) }
	refused := func(err error, text string) {
		GinkgoHelper()
		Expect(err).To(MatchError(hostops.ErrConflict))
		Expect(err.Error()).To(ContainSubstring(text))
	}

	It("keeps the edits of the administrator to an installed model", func() {
		// The worker reads the catalogue strictly.
		Expect(os.WriteFile(filepath.Join(dir, "models", "index.yaml"), []byte("- name: configured\n  overrides:\n    backend: engine\n    context_size: 512\n"), 0600)).To(Succeed())
		run, stop := context.WithCancel(ctx)
		DeferCleanup(stop)
		loader := config.NewModelConfigLoader(filepath.Join(dir, "models"))
		Expect(a.galleryService.Start(run, loader, a.applicationConfig.SystemState)).To(Succeed())
		finished := func(id string) {
			GinkgoHelper()
			Eventually(func() hostops.JobStatus { s, _ := host.JobStatus(id); return s }, "20s").Should(HaveField("State", hostops.JobDone))
		}
		id, err := host.InstallModel(ctx, "some-addon", "configured")
		Expect(err).NotTo(HaveOccurred())
		finished(id)

		edited := []byte("name: configured\nbackend: engine\ncontext_size: 4096\n")
		Expect(os.WriteFile(modelConfig(), edited, 0600)).To(Succeed())
		id, err = host.InstallModel(ctx, "some-addon", "configured")
		if err == nil {
			finished(id)
		}
		Expect(os.ReadFile(modelConfig())).To(Equal(edited))
		refused(err, "already installed")
		_, err = host.InstallModel(ctx, "some-addon", "test@configured")
		refused(err, "already installed")
	})

	DescribeTable("refuses to install a model whose name is taken",
		func(take func()) {
			take()
			_, err := host.InstallModel(ctx, "some-addon", "configured")
			refused(err, "already")
		},
		Entry("a hand-written .yml file", func() {
			Expect(os.WriteFile(filepath.Join(dir, "models", "configured.yml"), []byte("name: configured\n"), 0600)).To(Succeed())
		}),
		Entry("a gallery file without a config, which holds the hold flag", func() {
			Expect(os.WriteFile(gallery.SidecarPath(filepath.Join(dir, "models"), "configured"), []byte("hold: true\n"), 0600)).To(Succeed())
		}),
		Entry("a loaded config of that name in another file", func() {
			path := filepath.Join(dir, "models", "mine.yaml")
			Expect(os.WriteFile(path, []byte("name: configured\nbackend: engine\n"), 0600)).To(Succeed())
			a.backendLoader = config.NewModelConfigLoader(filepath.Join(dir, "models"))
			Expect(a.backendLoader.LoadModelConfigsFromPath(filepath.Join(dir, "models"))).To(Succeed())
		}),
		Entry("a queued install", func() {
			a.galleryService.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "other", GalleryElementName: "test@configured"})
		}),
		Entry("a queued install under another case", func() {
			a.galleryService.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "other", GalleryElementName: "Test@Configured"})
		}),
		Entry("a queued install from a URL that asks for the name", func() {
			a.galleryService.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "other", Req: gallery.GalleryModel{Metadata: gallery.Metadata{Name: "Configured"}}})
		}),
		Entry("a running install of another entry under the name", func() {
			a.galleryService.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "other", GalleryElementName: "test@plain",
				Req: gallery.GalleryModel{Metadata: gallery.Metadata{Name: "configured"}}})
			a.galleryService.UpdateStatus("other", &galleryop.OpStatus{Message: "processing"})
		}),
		Entry("a running install", func() {
			a.galleryService.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "other", GalleryElementName: "configured"})
			// A running operation reports progress without its name.
			a.galleryService.UpdateStatus("other", &galleryop.OpStatus{Message: "processing"})
		}),
	)

	It("queues the name of the catalogue, whatever case the add-on writes", func() {
		id, err := host.InstallModel(ctx, "some-addon", "Configured")
		Expect(err).NotTo(HaveOccurred())
		Expect(a.galleryService.GetStatus(id).GalleryElementName).To(Equal("test@configured"))
		_, err = host.InstallModel(ctx, "some-addon", "configured")
		refused(err, "already queued")
	})

	DescribeTable("refuses a backend install that would replace what is there",
		func(name string, take func()) {
			take()
			_, err := host.InstallBackend(ctx, "some-addon", name)
			refused(err, "already")
		},
		Entry("an installed backend of that name", "engine", func() { writeBackend(backendDir("engine"), "") }),
		Entry("a directory of that name", "engine", func() { Expect(os.MkdirAll(backendDir("engine"), 0700)).To(Succeed()) }),
		Entry("the concrete backend of a meta backend", "meta-engine", func() { Expect(os.MkdirAll(backendDir("engine"), 0700)).To(Succeed()) }),
		Entry("an external backend of that name", "engine", func() {
			a.applicationConfig.ExternalGRPCBackends = map[string]string{"engine": "localhost:1"}
		}),
	)

	It("refuses a backend install while an upgrade run is active", func() {
		_, err := host.InstallBackend(ctx, "some-addon", "engine")
		Expect(err).NotTo(HaveOccurred())
		a.addonRunService = &stubRuns{active: &upgraderun.Error{Code: upgraderun.CodeRunActive}}
		_, err = host.InstallBackend(ctx, "some-addon", "engine")
		refused(err, "upgrade run")
	})

	DescribeTable("refuses to upgrade a backend that did not come from a gallery",
		func(metadata string) {
			writeBackend(backendDir("engine"), metadata)
			_, err := host.UpgradeBackend(ctx, "fixture-distro", "engine")
			refused(err, "not installed from a gallery")
		},
		Entry("placed by hand", ""),
		Entry("installed from a library", `{"name":"engine","gallery_url":"https://example.invalid","library":"lib","version":"1"}`),
	)

	It("upgrades a backend installed from a gallery, named without the gallery", func() {
		writeBackend(backendDir("engine"), `{"name":"engine","gallery_url":"file://x","version":"1"}`)
		_, err := host.UpgradeBackend(ctx, "fixture-distro", "test@engine")
		refused(err, "without the gallery")
		_, err = host.UpgradeBackend(ctx, "fixture-distro", "engine")
		Expect(err).NotTo(HaveOccurred())
	})

	It("keeps both switches when one of them cannot be written", func() {
		a.applicationConfig.DynamicConfigsDir = filepath.Join(dir, "absent")
		_, err := host.SetUpdateSettings(ctx, hostops.UpdateSettingsPatch{AutoUpgradeAddons: &on, AutoUpgradeBackends: &on})
		Expect(err).To(HaveOccurred())
		Expect(a.addonUpgradePolicy(ctx)).To(BeFalse())
		Expect(a.applicationConfig.AutoUpgradeBackends).To(BeFalse())

		a.applicationConfig.DynamicConfigsDir = dir
		a.addonHostSettings = nil
		_, err = host.SetUpdateSettings(ctx, hostops.UpdateSettingsPatch{AutoUpgradeAddons: &on, AutoUpgradeBackends: &on})
		Expect(err).To(HaveOccurred())
		Expect(a.applicationConfig.AutoUpgradeBackends).To(BeFalse())
		persisted, err := a.applicationConfig.ReadPersistedSettings()
		Expect(err).NotTo(HaveOccurred())
		Expect(persisted.AutoUpgradeBackends).To(HaveValue(BeFalse()), "or the next start turns it on")
	})

	DescribeTable("ends the job of a run item whose outcome is lost",
		func(item upgraderun.Item, state upgraderun.RunState) {
			item.Key = "gallery:engine"
			a.addonRunService = &stubRuns{run: upgraderun.Run{ID: "r", State: state, Items: []upgraderun.Item{item}}}
			got, ok := host.JobStatus("run:r:gallery:engine")
			Expect(ok).To(BeTrue())
			Expect(got.State).To(Equal(hostops.JobFailed))
			Expect(got.Error).To(ContainSubstring("not known"))
		},
		Entry("an operation the gallery service forgot", upgraderun.Item{Phase: upgraderun.PhaseRunning, JobID: "gone"}, upgraderun.RunRunning),
		Entry("an unconfirmed item", upgraderun.Item{Phase: upgraderun.PhaseUnconfirmed}, upgraderun.RunRunning),
		Entry("an item left in a finished run", upgraderun.Item{Phase: upgraderun.PhaseQueued}, upgraderun.RunState("done")),
	)

	It("describes the machine", func() {
		info, err := host.SystemInfo(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.CPUs).To(BeNumerically(">", 0))
		Expect(info.RAMBytes).To(BeNumerically(">", 0))
		Expect(info.Capability).NotTo(BeEmpty())
		hostname, err := os.Hostname()
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Version + info.Capability).NotTo(ContainSubstring(hostname))
	})
})

// writeBackend makes a runnable backend directory, with metadata when given.
func writeBackend(dir, metadata string) {
	GinkgoHelper()
	Expect(os.MkdirAll(dir, 0700)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0700)).To(Succeed())
	if metadata != "" {
		Expect(os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(metadata), 0600)).To(Succeed())
	}
}

type stubRuns struct {
	active error
	run    upgraderun.Run
}

func (s *stubRuns) RefuseIfActive() error { return s.active }
func (s *stubRuns) StartOne(context.Context, string, upgraderun.StartItem, upgraderun.Source, time.Duration) (upgraderun.Run, upgraderun.Item, error) {
	return upgraderun.Run{}, upgraderun.Item{}, &upgraderun.Error{Code: upgraderun.CodeNoUpdate}
}
func (s *stubRuns) Get(context.Context, string) (upgraderun.Run, error) { return s.run, nil }
