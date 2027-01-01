package inproc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/backendupdates"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/galleryop"
	localaitools "github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/core/services/modelupdates"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"github.com/mudler/LocalAI/pkg/system"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Regression spec for the bug we fixed when channel sends were
// unconditional: with a never-read gallery channel and a pre-cancelled
// ctx, InstallModel must surface ctx.Err() instead of blocking forever.
// The same guarantee covers ImportModelURI, DeleteModel, InstallBackend,
// UpgradeBackend — they all share queueModelOp / queueBackendOp.
var _ = Describe("inproc.Client cancellation", func() {
	It("InstallModel returns context.Canceled when the gallery channel is never drained", func() {
		gs := &galleryop.GalleryService{
			// Unbuffered. Nothing reads from it in this spec, so a naive
			// send would block the goroutine indefinitely.
			ModelGalleryChannel: make(chan galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]),
		}
		c := &Client{
			AppConfig:   &config.ApplicationConfig{SystemState: &system.SystemState{Model: system.Model{ModelsPath: GinkgoT().TempDir()}}},
			SystemState: &system.SystemState{Model: system.Model{ModelsPath: GinkgoT().TempDir()}},
			Gallery:     gs,
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // pre-cancel: the select must take the ctx.Done branch immediately.

		done := make(chan error, 1)
		go func() {
			_, err := c.InstallModel(ctx, localaitools.InstallModelRequest{ModelName: "x"})
			done <- err
		}()

		var err error
		Eventually(done, time.Second).Should(Receive(&err))
		Expect(errors.Is(err, context.Canceled)).To(BeTrue(), "got: %v", err)
	})
})

var _ = Describe("inproc.Client gallery operations", func() {
	It("records the Assistant as the source and lists the operation", func() {
		dir := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).NotTo(HaveOccurred())
		cfg := &config.ApplicationConfig{SystemState: state}
		db, err := sqlitedb.Open(filepath.Join(dir, "log.db"), &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			if raw, err := db.DB(); err == nil {
				_ = raw.Close()
			}
		})
		store, err := distributed.NewChangeLogStore(db)
		Expect(err).NotTo(HaveOccurred())
		gs := galleryop.NewGalleryService(cfg, nil)
		gs.SetChangeLog(store)
		listed := map[string]string{}
		c := &Client{AppConfig: cfg, SystemState: state, Gallery: gs, ConfigLoader: config.NewModelConfigLoader(dir),
			GalleryJobs: func(element, jobID string, _ bool) { listed[element] = jobID }}

		ctx := localaitools.WithUser(context.Background(), &auth.User{ID: "u1"})
		id, err := c.InstallModel(ctx, localaitools.InstallModelRequest{ModelName: "qwen"})
		Expect(err).NotTo(HaveOccurred())
		Expect(gs.GetStatus(id).IsQueued()).To(BeTrue())
		_, err = c.InstallBackend(ctx, localaitools.InstallBackendRequest{BackendName: "piper"})
		Expect(err).NotTo(HaveOccurred())
		Expect(c.DeleteModel(ctx, "old")).To(Succeed())
		Expect(listed).To(HaveLen(3))
		for _, job := range listed {
			Expect(gs.CancelOperation(job)).To(Succeed())
		}
		recs, err := store.Finished()
		Expect(err).NotTo(HaveOccurred())
		Expect(recs).To(HaveLen(3))
		for _, r := range recs {
			Expect(r.Source).To(BeEquivalentTo(galleryop.SourceAssistant))
			Expect(r.UserID).To(Equal("u1"))
		}
	})
})

var _ = Describe("inproc.Client model aliases", func() {
	var (
		ctx       context.Context
		tempDir   string
		cl        *config.ModelConfigLoader
		c         *Client
		seedModel func(name, body string)
	)

	BeforeEach(func() {
		ctx = context.Background()
		tempDir = GinkgoT().TempDir()
		systemState, err := system.GetSystemState(system.WithModelPath(tempDir))
		Expect(err).ToNot(HaveOccurred())
		appConfig := config.NewApplicationConfig(config.WithSystemState(systemState))
		cl = config.NewModelConfigLoader(tempDir)
		// Gallery/model loaders are unused by the alias methods, so nil is fine.
		c = New(appConfig, systemState, cl, nil, nil)

		seedModel = func(name, body string) {
			Expect(os.WriteFile(filepath.Join(tempDir, name+".yaml"), []byte(body), 0644)).To(Succeed())
			Expect(cl.LoadModelConfigsFromPath(tempDir)).To(Succeed())
		}
	})

	Describe("ListAliases", func() {
		It("returns only configs whose alias field is set", func() {
			seedModel("real", "name: real\nbackend: llama-cpp\n")
			seedModel("gpt-4", "name: gpt-4\nalias: real\n")

			out, err := c.ListAliases(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(ConsistOf(localaitools.AliasInfo{Name: "gpt-4", Target: "real"}))
		})

		It("returns an empty slice when there are no aliases", func() {
			seedModel("real", "name: real\nbackend: llama-cpp\n")
			out, err := c.ListAliases(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(BeEmpty())
		})
	})

	Describe("SetAlias", func() {
		It("creates a new alias config on disk when the name is unused", func() {
			seedModel("real", "name: real\nbackend: llama-cpp\n")

			Expect(c.SetAlias(ctx, "gpt-4", "real")).To(Succeed())

			Expect(filepath.Join(tempDir, "gpt-4.yaml")).To(BeAnExistingFile())
			out, err := c.ListAliases(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(ConsistOf(localaitools.AliasInfo{Name: "gpt-4", Target: "real"}))
		})

		It("swaps an existing alias's target in place", func() {
			seedModel("real", "name: real\nbackend: llama-cpp\n")
			seedModel("other", "name: other\nbackend: llama-cpp\n")
			seedModel("gpt-4", "name: gpt-4\nalias: real\n")

			Expect(c.SetAlias(ctx, "gpt-4", "other")).To(Succeed())

			out, err := c.ListAliases(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(out).To(ConsistOf(localaitools.AliasInfo{Name: "gpt-4", Target: "other"}))
		})

		It("rejects an alias whose target does not exist", func() {
			err := c.SetAlias(ctx, "gpt-4", "missing")
			Expect(err).To(HaveOccurred())
			Expect(filepath.Join(tempDir, "gpt-4.yaml")).ToNot(BeAnExistingFile())
		})
	})
})

// fakeFailoverSource is a minimal failover.ConfigSource over an in-memory
// map, so these specs don't need a real ModelConfigLoader + on-disk YAML.
type fakeFailoverSource struct {
	cfgs map[string]config.ModelConfig
}

func (s *fakeFailoverSource) GetModelConfig(name string) (config.ModelConfig, bool) {
	c, ok := s.cfgs[name]
	return c, ok
}

func (s *fakeFailoverSource) GetAllModelsConfigs() []config.ModelConfig {
	out := make([]config.ModelConfig, 0, len(s.cfgs))
	for _, c := range s.cfgs {
		out = append(out, c)
	}
	return out
}

var _ = Describe("inproc.Client failover chains", func() {
	var (
		ctx context.Context
		c   *Client
		fm  *failover.Manager
	)

	BeforeEach(func() {
		ctx = context.Background()
		src := &fakeFailoverSource{cfgs: map[string]config.ModelConfig{
			"a": {Name: "a", Backend: "llama-cpp"},
			"b": {Name: "b", Backend: "llama-cpp"},
			"chain": {Name: "chain", Failover: &config.FailoverConfig{
				Targets: []config.FailoverTarget{{Model: "a"}, {Model: "b"}},
			}},
		}}
		fm = failover.New(src)
		c = &Client{Failover: fm}
	})

	It("ListFailoverChains reports the chain, its active target, and target health", func() {
		out, err := c.ListFailoverChains(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(HaveLen(1))
		Expect(out[0].Name).To(Equal("chain"))
		Expect(out[0].Active).To(Equal("a"))
		Expect(out[0].Pinned).To(BeEmpty())
		Expect(out[0].Targets).To(HaveLen(2))
		Expect(out[0].Targets[0].Model).To(Equal("a"))
		Expect(out[0].Targets[0].Kind).To(Equal("local"))
		Expect(out[0].Targets[0].State).To(Equal("healthy"))
	})

	It("returns an empty slice, not an error, when no failover manager is wired", func() {
		c = &Client{}
		out, err := c.ListFailoverChains(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(BeEmpty())
	})

	It("PinFailoverTarget pins the chain and ListFailoverChains reflects it", func() {
		Expect(c.PinFailoverTarget(ctx, "chain", "b")).To(Succeed())

		out, err := c.ListFailoverChains(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(out[0].Pinned).To(Equal("b"))
	})

	It("PinFailoverTarget errors when the failover manager is unavailable", func() {
		c = &Client{}
		err := c.PinFailoverTarget(ctx, "chain", "b")
		Expect(err).To(HaveOccurred())
	})

	It("UnpinFailoverTarget clears a pin", func() {
		Expect(c.PinFailoverTarget(ctx, "chain", "b")).To(Succeed())
		Expect(c.UnpinFailoverTarget(ctx, "chain")).To(Succeed())

		out, err := c.ListFailoverChains(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(out[0].Pinned).To(BeEmpty())
	})

	It("UnpinFailoverTarget errors when the failover manager is unavailable", func() {
		c = &Client{}
		err := c.UnpinFailoverTarget(ctx, "chain")
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("inproc.Client model scheduling", func() {
	var (
		ctx      context.Context
		registry *nodes.NodeRegistry
		c        *Client
		stringp  = func(s string) *string { return &s }
		floatp   = func(f float64) *float64 { return &f }
	)

	BeforeEach(func() {
		ctx = context.Background()
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())

		tempDir := GinkgoT().TempDir()
		systemState, err := system.GetSystemState(system.WithModelPath(tempDir))
		Expect(err).ToNot(HaveOccurred())
		appConfig := config.NewApplicationConfig(config.WithSystemState(systemState))
		c = New(appConfig, systemState, config.NewModelConfigLoader(tempDir), nil, nil, registry)
	})

	It("sets, lists, gets, merges, and deletes scheduling configs through the registry", func() {
		created, err := c.SetScheduling(ctx, localaitools.SetSchedulingRequest{
			ModelName:      "qwen",
			NodeSelector:   map[string]string{"gpu": "nvidia"},
			MinReplicas:    1,
			MaxReplicas:    2,
			RoutePolicy:    stringp("prefix_cache"),
			MinPrefixMatch: floatp(0.4),
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(created.ModelName).To(Equal("qwen"))
		Expect(created.NodeSelector).To(Equal(`{"gpu":"nvidia"}`))
		Expect(created.RoutePolicy).To(Equal("prefix_cache"))
		Expect(created.MinPrefixMatch).To(Equal(0.4))
		Expect(created.UpgradeStrategy).To(Equal(nodes.UpgradeStrategyStopAndStart), "no strategy reads as the default")
		Expect(schedulingJSONKeys(created)).ToNot(Or(
			HaveKey("id"),
			HaveKey("unsatisfiable_until"),
			HaveKey("unsatisfiable_ticks"),
			HaveKey("created_at"),
			HaveKey("updated_at"),
		))

		listed, err := c.ListScheduling(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(listed).To(HaveLen(1))
		Expect(listed[0].ModelName).To(Equal("qwen"))

		canary, err := c.SetScheduling(ctx, localaitools.SetSchedulingRequest{
			ModelName: "qwen", MinReplicas: 1, MaxReplicas: 2, UpgradeStrategy: stringp(nodes.UpgradeStrategyCanary),
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(canary.UpgradeStrategy).To(Equal(nodes.UpgradeStrategyCanary))
		_, err = c.SetScheduling(ctx, localaitools.SetSchedulingRequest{ModelName: "qwen", UpgradeStrategy: stringp("rolling")})
		Expect(err).To(MatchError(ContainSubstring("upgrade_strategy")))

		updated, err := c.SetScheduling(ctx, localaitools.SetSchedulingRequest{
			ModelName:   "qwen",
			MinReplicas: 2,
			MaxReplicas: 3,
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(updated.UpgradeStrategy).To(Equal(nodes.UpgradeStrategyCanary), "an omitted strategy is kept")
		Expect(updated.MinReplicas).To(Equal(2))
		Expect(updated.MaxReplicas).To(Equal(3))
		Expect(updated.RoutePolicy).To(Equal("prefix_cache"))
		Expect(updated.MinPrefixMatch).To(Equal(0.4))

		got, err := c.GetScheduling(ctx, "qwen")
		Expect(err).ToNot(HaveOccurred())
		Expect(got).ToNot(BeNil())
		Expect(got.MaxReplicas).To(Equal(3))

		Expect(c.DeleteScheduling(ctx, "qwen")).To(Succeed())
		missing, err := c.GetScheduling(ctx, "qwen")
		Expect(err).ToNot(HaveOccurred())
		Expect(missing).To(BeNil())
	})
})

func schedulingJSONKeys(config *localaitools.ModelSchedulingConfig) map[string]any {
	var out map[string]any
	Expect(json.Unmarshal([]byte(mustMarshal(config)), &out)).To(Succeed())
	return out
}

func mustMarshal(v any) string {
	b, err := json.Marshal(v)
	Expect(err).ToNot(HaveOccurred())
	return string(b)
}

var _ = Describe("Backend updates", func() {
	It("reads and checks through the update checker, and says so when there is none", func() {
		c := &Client{}
		_, err := c.BackendUpdates(context.Background())
		Expect(err).To(HaveOccurred())
		_, err = c.CheckBackendUpdates(context.Background())
		Expect(err).To(HaveOccurred())

		src := &stubUpdates{}
		c.UpdatesChecker = func() BackendUpdatesSource { return src }
		got, err := c.BackendUpdates(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Items).To(BeEmpty())
		_, err = c.CheckBackendUpdates(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(src.listed).To(Equal(1))
		Expect(src.checked).To(Equal(1))
	})
})

type stubUpdates struct{ listed, checked int }

func (s *stubUpdates) UpdatesSnapshot(context.Context) backendupdates.Snapshot {
	s.listed++
	return backendupdates.Snapshot{Items: []backendupdates.Item{}}
}

func (s *stubUpdates) CheckNow(context.Context) backendupdates.Snapshot {
	s.checked++
	return backendupdates.Snapshot{Items: []backendupdates.Item{}}
}

var _ = Describe("Model updates", func() {
	It("says that model upgrades are off without a model gallery", func() {
		c := &Client{}
		_, err := c.ModelUpdates(context.Background())
		Expect(err).To(MatchError(ContainSubstring("not available")))
		_, err = c.UpgradeModel(context.Background(), "tiny", false, nil)
		Expect(err).To(MatchError(ContainSubstring("not available")))
		_, err = c.SetModelHold(context.Background(), "tiny", true)
		Expect(err).To(MatchError(ContainSubstring("not available")))
		_, err = c.RemoveOldModelVersion(context.Background(), "tiny")
		Expect(err).To(MatchError(ContainSubstring("not available")))
		_, err = c.AdoptModel(context.Background(), "tiny", "", "")
		Expect(err).To(MatchError(ContainSubstring("not available")))
	})

	It("refuses what the REST route refuses, before anything is queued", func() {
		dir := GinkgoT().TempDir()
		systemState, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		up := &modelupdates.Upgrader{SystemState: systemState}
		svc := modelupdates.New(modelupdates.Options{SystemState: systemState})
		c := &Client{
			Gallery:             &galleryop.GalleryService{},
			ModelUpgrader:       func() *modelupdates.Upgrader { return up },
			ModelUpdatesService: func() *modelupdates.Service { return svc },
		}
		ctx := context.Background()

		_, err = c.UpgradeModel(ctx, "missing", false, nil)
		Expect(err).To(MatchError(modelupdates.ErrNotFound))
		_, err = c.UpgradeModel(ctx, "missing", false, map[string]string{"k": "theirs"})
		Expect(err).To(MatchError(modelupdates.ErrBadChoice))
		_, err = c.RetryModelUpgrade(ctx, "missing")
		Expect(err).To(MatchError(modelupdates.ErrNotFound))
		_, err = c.SetModelHold(ctx, "missing", true)
		Expect(err).To(MatchError(modelupdates.ErrNotFound))
		_, err = c.AdoptModel(ctx, "missing", "", "")
		Expect(err).To(MatchError(modelupdates.ErrNotFound))
		_, err = c.UpgradeModel(ctx, "", false, nil)
		Expect(err).To(MatchError(ContainSubstring("name is required")))

		snap, err := c.ModelUpdates(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(snap.Items).To(BeEmpty())

		By("refusing a held model, as the REST route does")
		Expect(os.WriteFile(filepath.Join(dir, "held.yaml"), []byte("name: held\n"), 0600)).To(Succeed())
		Expect(gallery.WriteSidecar(dir, "held", &gallery.ModelConfig{Name: "held", Version: gallery.SidecarVersion, Hold: true,
			Origin: &gallery.Origin{Gallery: "g", EntryName: "held", EntryDigest: "sha256:a"}})).To(Succeed())
		_, err = c.UpgradeModel(ctx, "held", false, nil)
		Expect(err).To(MatchError(modelupdates.ErrHeld))
	})
})

var _ = Describe("inproc.Client load cancel", func() {
	It("cancels the load of the target when asked by an alias", func() {
		ctx := context.Background()
		registry, err := nodes.NewNodeRegistry(testutil.SetupTestDB())
		Expect(err).ToNot(HaveOccurred())
		dir := GinkgoT().TempDir()
		for name, yaml := range map[string]string{
			"big-model": "name: big-model\nbackend: llama-cpp\n",
			"big-alias": "name: big-alias\nalias: big-model\n",
		} {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(yaml), 0o600)).To(Succeed())
		}
		loader := config.NewModelConfigLoader(dir)
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())
		job, claimed, err := registry.ClaimLoadJobOn(ctx, "big-model", "", "frontend-a")
		Expect(err).ToNot(HaveOccurred())
		Expect(claimed).To(BeTrue())
		c := &Client{ConfigLoader: loader, NodeRegistry: registry}

		out, err := c.CancelModelLoad(ctx, "big-alias", job.Generation)

		Expect(err).ToNot(HaveOccurred())
		Expect(out.State).ToNot(Equal(string(nodes.LoadCancelGone)))
		current, err := registry.GetLoadJob(ctx, "big-model")
		Expect(err).ToNot(HaveOccurred())
		Expect(current.CancelRequested).To(BeTrue())
	})
})

type stubReclaimer struct {
	dry []bool
}

func (*stubReclaimer) Registered() []reclaim.Category {
	return []reclaim.Category{reclaim.CategoryModels}
}
func (s *stubReclaimer) Plan(_ context.Context, cat reclaim.Category, _ int64) (reclaim.Report, error) {
	s.dry = append(s.dry, true)
	return reclaim.Report{Category: cat, Enabled: true, Used: 10, Plan: reclaim.Plan{Sufficient: true}}, nil
}

func (s *stubReclaimer) Reclaim(_ context.Context, cat reclaim.Category, _ int64) (reclaim.Result, error) {
	s.dry = append(s.dry, false)
	return reclaim.Result{Report: reclaim.Report{Category: cat, Enabled: true, Plan: reclaim.Plan{Sufficient: true}}}, nil
}
func (*stubReclaimer) Recent() []reclaim.Event { return nil }

var _ = Describe("Storage reclaim", func() {
	It("fails clearly when no enforcer is wired", func() {
		c := &Client{}
		_, err := c.StorageStatus(context.Background())
		Expect(err).To(HaveOccurred())
		_, err = c.StorageReclaim(context.Background(), "models", true, 0)
		Expect(err).To(HaveOccurred())
	})

	It("reads the status and plans or runs through the enforcer", func() {
		src := &stubReclaimer{}
		c := &Client{Reclaim: src}
		st, err := c.StorageStatus(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Categories).To(HaveLen(3))
		Expect(st.Categories[0].UsedBytes).To(Equal(int64(10)))

		plan, err := c.StorageReclaim(context.Background(), "models", true, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(plan.DryRun).To(BeTrue())
		plan, err = c.StorageReclaim(context.Background(), "models", false, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(plan.DryRun).To(BeFalse())
		Expect(src.dry).To(Equal([]bool{true, true, false}))

		_, err = c.StorageReclaim(context.Background(), "cache", true, 0)
		Expect(err).To(HaveOccurred())
	})
})

// revisionBus records what the client tells the other frontends.
type revisionBus struct {
	messaging.MessagingClient
	events []messaging.CacheInvalidateEvent
}

func (b *revisionBus) Publish(subject string, data any) error {
	if evt, ok := data.(messaging.CacheInvalidateEvent); ok && subject == messaging.SubjectCacheInvalidateModels {
		b.events = append(b.events, evt)
	}
	return nil
}

type noReplicaCleanup struct{}

func (noReplicaCleanup) Cleanup(context.Context, []nodes.NodeModel, bool) int { return 0 }

// A chat can change the config of the model it runs on through the assistant's
// tools. The next request of that chat carries the new revision, so the change
// must reach the node registry, as it does through the REST routes.
var _ = Describe("inproc.Client model config changes in a cluster", func() {
	var (
		ctx      context.Context
		registry *nodes.NodeRegistry
		bus      *revisionBus
		c        *Client
	)

	// request does what the router does first with the revision of a request.
	request := func() error {
		cfg, err := c.ConfigLoader.LoadModelConfigFileByNameDefaultOptions("chat", c.AppConfig)
		if err != nil {
			return err
		}
		return registry.EstablishModelConfigRevision(ctx, "chat", cfg.PersistedConfigRevision())
	}

	BeforeEach(func() {
		ctx = context.Background()
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())

		dir := GinkgoT().TempDir()
		systemState, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		appConfig := config.NewApplicationConfig(config.WithSystemState(systemState))
		Expect(os.WriteFile(filepath.Join(dir, "chat.yaml"), []byte("name: chat\nbackend: llama-cpp\ncontext_size: 4096\n"), 0o600)).To(Succeed())
		loader := config.NewModelConfigLoader(dir)
		Expect(loader.LoadModelConfigsFromPath(dir, appConfig.ToConfigLoaderOptions()...)).To(Succeed())

		bus = &revisionBus{}
		gs := galleryop.NewGalleryService(appConfig, nil)
		gs.SetNATSClient(bus)
		c = New(appConfig, systemState, loader, nil, gs, registry)
		c.ModelRevisionLifecycle = func() modeladmin.ModelRevisionLifecycle {
			return modeladmin.NewDistributedModelRevisionLifecycle(registry, noReplicaCleanup{})
		}
		Expect(request()).To(Succeed(), "precondition: the chat works before the change")
	})

	expectPublished := func() {
		Expect(request()).To(Succeed(), "the next request of the chat")
		revision, err := registry.GetModelConfigRevision(ctx, "chat")
		Expect(err).ToNot(HaveOccurred())
		Expect(bus.events).To(ConsistOf(messaging.CacheInvalidateEvent{Element: "chat", Op: "install", ConfigRevision: revision}))
	}

	It("publishes the revision of an edited config", func() {
		Expect(c.EditModelConfig(ctx, "chat", map[string]any{"context_size": 8192})).To(Succeed())
		expectPublished()
	})

	It("publishes the revision of a disabled model", func() {
		Expect(c.ToggleModelState(ctx, "chat", modeladmin.ActionDisable)).To(Succeed())
		expectPublished()
	})
})

var _ = Describe("inproc.Client model files", func() {
	It("lists the files of the models directory", func() {
		dir := GinkgoT().TempDir()
		Expect(os.Mkdir(filepath.Join(dir, "loras"), 0o750)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "loras", "a.safetensors"), []byte("abc"), 0o600)).To(Succeed())
		c := &Client{SystemState: &system.SystemState{Model: system.Model{ModelsPath: dir}}}

		Expect(os.WriteFile(filepath.Join(dir, "loras", "b.safetensors"), []byte("abc"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "loras", "a.txt"), nil, 0o600)).To(Succeed())

		out, err := c.ListModelFiles(context.Background(), localaitools.ListModelFilesRequest{
			Folder: "loras", Extension: "safetensors", Name: "safe", LoRA: "unknown", Limit: 1,
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal(&localaitools.ListModelFilesResponse{
			Folder: "loras", Truncated: true, NextOffset: 1,
			Files: []localaitools.ModelFile{{Path: "loras/a.safetensors", Bytes: 3, LoRA: "unknown"}},
		}))
		out, err = c.ListModelFiles(context.Background(), localaitools.ListModelFilesRequest{Folder: "loras", Extension: "safetensors", Offset: 1})
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Files).To(Equal([]localaitools.ModelFile{{Path: "loras/b.safetensors", Bytes: 3, LoRA: "unknown"}}))
	})
})
