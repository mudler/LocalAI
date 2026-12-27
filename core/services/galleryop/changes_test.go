package galleryop_test

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"github.com/mudler/LocalAI/pkg/system"
)

// versionedBackends is a backend manager whose backends have versions.
type versionedBackends struct {
	galleryop.BackendManager
	installed gallery.SystemBackends
	fail      error
}

func (m *versionedBackends) ListBackends() (gallery.SystemBackends, error) { return m.installed, nil }

func (m *versionedBackends) InstallBackend(_ context.Context, op *galleryop.ManagementOp[gallery.GalleryBackend, any], _ galleryop.ProgressCallback) error {
	if m.fail != nil {
		return m.fail
	}
	m.installed[op.GalleryElementName] = gallery.SystemBackend{Name: op.GalleryElementName, Metadata: &gallery.BackendMetadata{Version: "2.0"}}
	return nil
}

func (m *versionedBackends) DeleteBackend(name string) error {
	delete(m.installed, name)
	return nil
}

// waitingModels is a model manager whose installs run until they are stopped
// or released.
type waitingModels struct {
	galleryop.ModelManager
	started chan *galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]
	release chan struct{}
}

func (m *waitingModels) InstallModel(ctx context.Context, op *galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig], progress galleryop.ProgressCallback) error {
	progress("model.gguf", "42 B", "100 B", 42)
	m.started <- op
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.release:
		return nil
	}
}

var _ = Describe("Change log", func() {
	var (
		db       *gorm.DB
		store    *distributed.ChangeLogStore
		svc      *galleryop.GalleryService
		cfg      *config.ApplicationConfig
		backends *versionedBackends
		models   *waitingModels
	)
	person := galleryop.Origin{Source: galleryop.SourcePerson, UserID: "u1"}

	// server is one frontend on the database.
	server := func() *galleryop.GalleryService {
		GinkgoHelper()
		s, err := distributed.NewChangeLogStore(db)
		Expect(err).NotTo(HaveOccurred())
		store = s
		g := galleryop.NewGalleryService(cfg, nil)
		g.SetBackendManager(backends)
		g.SetModelManager(models)
		g.SetChangeLog(s)
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		Expect(g.Start(ctx, config.NewModelConfigLoader(cfg.SystemState.Model.ModelsPath), cfg.SystemState)).To(Succeed())
		return g
	}

	BeforeEach(func() {
		var err error
		db, err = sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "log.db")+"?_busy_timeout=5000&_txlock=immediate", &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()), system.WithBackendPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		cfg = &config.ApplicationConfig{SystemState: state, Galleries: []config.Gallery{{Name: "g", URL: "https://new.test"}, {Name: "other"}}}
		backends = &versionedBackends{installed: gallery.SystemBackends{}}
		models = &waitingModels{started: make(chan *galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig], 4), release: make(chan struct{})}
		svc = server()
	})

	history := func() []galleryop.OpRecord { return galleryop.NewOpCache(svc).History() }
	install := func(id, name string) {
		svc.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
			ID: id, GalleryElementName: name, Variant: "q8", Origin: person,
			Req:       gallery.GalleryModel{Overrides: map[string]any{"context_size": 4096}},
			Galleries: []config.Gallery{{Name: "g", URL: "https://user:secret@old.test"}},
		})
	}
	paused := func() []galleryop.PausedOperation {
		GinkgoHelper()
		p, err := svc.PausedOperations()
		Expect(err).NotTo(HaveOccurred())
		return p
	}

	It("records who installed a backend and the version it got, also after a restart", func() {
		svc.EnqueueBackendOp(galleryop.ManagementOp[gallery.GalleryBackend, any]{ID: "job", GalleryElementName: "piper", Origin: person})
		Eventually(history, "5s").Should(HaveLen(1))
		svc = server()
		rec := history()[0]
		Expect(rec.Name).To(Equal("piper"))
		Expect(rec.IsBackend).To(BeTrue())
		Expect(rec.TaskType).To(Equal("installation"))
		Expect(rec.Outcome).To(Equal("completed"))
		Expect(rec.ToVersion).To(Equal("2.0"))
		Expect(rec.FromVersion).To(BeEmpty())
		Expect(rec.Source).To(Equal(galleryop.SourcePerson))
		Expect(rec.UserID).To(Equal("u1"))
	})

	It("has the change in the history before the operation counts as done", func() {
		svc.EnqueueBackendOp(galleryop.ManagementOp[gallery.GalleryBackend, any]{ID: "job", GalleryElementName: "piper"})
		Eventually(func() bool { st := svc.GetStatus("job"); return st != nil && st.Processed }, "5s", "1ms").Should(BeTrue())
		Expect(history()).To(HaveLen(1))
	})

	It("records the version a removal took away, and a removal without an operation", func() {
		backends.installed["piper"] = gallery.SystemBackend{Name: "piper", Metadata: &gallery.BackendMetadata{Version: "1.5"}}
		Expect(svc.RecordChange(galleryop.Change{Kind: galleryop.ChangeBackend, Action: galleryop.ActionRemove, Element: "piper", Origin: person},
			func() error { return svc.DeleteBackend("piper") })).To(Succeed())
		Expect(svc.RecordChange(galleryop.Change{Kind: galleryop.ChangeBackend, Action: galleryop.ActionRemove, Element: "gone"},
			func() error { return errors.New("no such backend") })).NotTo(Succeed())
		recs := history()
		Expect(recs).To(HaveLen(2))
		Expect(recs[0].Outcome).To(Equal("failed"))
		Expect(recs[0].Error).To(ContainSubstring("no such backend"))
		Expect(recs[0].Source).To(BeEmpty(), "not known is not a person")
		Expect(recs[1].TaskType).To(Equal("deletion"))
		Expect(recs[1].FromVersion).To(Equal("1.5"))
		Expect(recs[1].ToVersion).To(BeEmpty())
	})

	It("leaves the version out when the nodes of a cluster run different builds", func() {
		node := func(id, version string) gallery.NodeBackendRef {
			return gallery.NodeBackendRef{NodeID: id, Version: version}
		}
		backends.installed["piper"] = gallery.SystemBackend{Name: "piper", Nodes: []gallery.NodeBackendRef{node("a", "1.0"), node("b", "1.1")}}
		for _, nodeID := range []string{"", "b"} {
			Expect(svc.RecordChange(galleryop.Change{Kind: galleryop.ChangeBackend, Action: galleryop.ActionRemove, Element: "piper", NodeID: nodeID},
				func() error { return nil })).To(Succeed())
		}
		recs := history()
		Expect(recs[0].NodeID).To(Equal("b"))
		Expect(recs[0].FromVersion).To(Equal("1.1"))
		Expect(recs[1].FromVersion).To(BeEmpty())
	})

	It("stores a failure without the credential in its text or its URL", func() {
		backends.fail = errors.New("GET https://user:hunter2@host.test/x: denied")
		svc.EnqueueBackendOp(galleryop.ManagementOp[gallery.GalleryBackend, any]{ID: "job", ExternalURI: "oci://user:hunter2@host.test/b"})
		Eventually(history, "5s").Should(HaveLen(1))
		recs, err := store.Finished()
		Expect(err).NotTo(HaveOccurred())
		for _, text := range []string{recs[0].Error, recs[0].Element, recs[0].Name} {
			Expect(text).NotTo(ContainSubstring("hunter2"))
			Expect(text).NotTo(BeEmpty())
		}
	})

	Describe("a paused install", func() {
		BeforeEach(func() {
			install("job", "g@qwen")
			Eventually(models.started, "5s").Should(Receive())
			Eventually(func() float64 { return svc.GetStatus("job").Progress }, "5s").Should(BeEquivalentTo(42))
			Expect(svc.GetStatus("job").Pausable).To(BeTrue())
			Expect(svc.PauseOperation("job")).To(Succeed())
		})

		It("stays listed over a restart and goes on with the request it had", func() {
			Expect(history()).To(BeEmpty())
			svc = server()
			_, err := store.Interrupt(0)
			Expect(err).NotTo(HaveOccurred())
			Expect(paused()).To(HaveLen(1))
			Expect(paused()[0].Name).To(Equal("qwen"))
			Expect(paused()[0].Progress).To(Equal(42))

			id, element, err := svc.ResumeOperation("job")
			Expect(err).NotTo(HaveOccurred())
			Expect(element).To(Equal("g@qwen"))
			var op *galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]
			Eventually(models.started, "5s").Should(Receive(&op))
			Expect(op.Variant).To(Equal("q8"))
			Expect(op.Req.Overrides).To(HaveKeyWithValue("context_size", 4096))
			Expect(op.Galleries).To(Equal([]config.Gallery{{Name: "g", URL: "https://new.test"}}), "the gallery as it is configured now")
			Expect(paused()).To(BeEmpty())
			_, _, err = svc.ResumeOperation("job")
			Expect(err).To(MatchError(distributed.ErrChangeNotPaused))

			// It can be paused again, and ends as one entry.
			Expect(svc.PauseOperation(id)).To(Succeed())
			id, _, err = svc.ResumeOperation(id)
			Expect(err).NotTo(HaveOccurred())
			Eventually(models.started, "5s").Should(Receive())
			Expect(id).NotTo(BeEmpty())
			close(models.release)
			Eventually(history, "5s").Should(HaveLen(1))
			Expect(history()[0].WasPaused).To(BeTrue())
			Expect(history()[0].UserID).To(Equal("u1"))
		})

		It("keeps no gallery address and no credential of one", func() {
			recs, err := store.Paused()
			Expect(err).NotTo(HaveOccurred())
			Expect(recs[0].Request).To(ContainSubstring("- g"))
			Expect(recs[0].Request).NotTo(ContainSubstring("secret"))
		})

		It("ends as cancelled when it is dropped", func() {
			Expect(svc.DropPaused("job")).To(Succeed())
			Expect(paused()).To(BeEmpty())
			Expect(history()[0].Outcome).To(Equal("cancelled"))
			Expect(history()[0].WasPaused).To(BeTrue())
		})

		It("ends when the same model is asked for again", func() {
			install("again", "g@qwen")
			Expect(paused()).To(BeEmpty())
		})
	})

	It("refuses to pause what could not go on, and lets it run", func() {
		svc.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "job", GalleryElementName: "m", InRun: true})
		Eventually(models.started, "5s").Should(Receive())
		Expect(svc.PauseOperation("job")).To(MatchError(galleryop.ErrNotPausable))
		Expect(svc.GetStatus("job").Processed).To(BeFalse())
		Expect(svc.CancelOperation("job")).To(Succeed())
		Expect(history()[0].Outcome).To(Equal("cancelled"))
		Expect(history()[0].InRun).To(BeTrue())
	})

	It("ends a paused model upgrade as cancelled, with nothing to resume", func() {
		svc.SetModelUpgrader(newGatedUpgrader())
		svc.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "job", GalleryElementName: "m", Upgrade: true, ModelUpgrade: &galleryop.ModelUpgradeOptions{}})
		Expect(svc.GetStatus("job").Pausable).To(BeFalse())
		Expect(svc.PauseOperation("job")).To(Succeed())
		Expect(paused()).To(BeEmpty())
		Expect(history()[0].Outcome).To(Equal("cancelled"))
	})

	It("marks an install that no gallery lists", func() {
		svc.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{ID: "job", GalleryElementName: "m", GalleryElement: &gallery.ModelConfig{Name: "m"}})
		Eventually(models.started, "5s").Should(Receive())
		Expect(svc.CancelOperation("job")).To(Succeed())
		Expect(history()[0].Imported).To(BeTrue())
	})

	It("pauses an install that another frontend runs", func() {
		bus := testutil.NewFakeBus()
		peer := server()
		for _, g := range []*galleryop.GalleryService{svc, peer} {
			g.SetNATSClient(bus)
			Expect(g.SubscribeBroadcasts()).To(Succeed())
		}
		install("job", "g@qwen")
		Eventually(models.started, "5s").Should(Receive())
		Eventually(func() bool { st := peer.GetStatus("job"); return st != nil && st.Pausable }, "5s").Should(BeTrue())
		Expect(peer.PauseOperation("job")).To(Succeed())
		Eventually(paused, "5s").Should(HaveLen(1))
		_, _, err := peer.ResumeOperation("job")
		Expect(err).NotTo(HaveOccurred())
		Eventually(models.started, "5s").Should(Receive())
		close(models.release)
	})

	It("gives an add-on operation the versions of its owner, and records a change without one", func() {
		release := make(chan struct{})
		svc.EnqueueAddonOp(galleryop.AddonOp{ID: "job", AddonID: "notes", Upgrade: true, Origin: person,
			Run: func(context.Context, func(*galleryop.OpStatus)) error { <-release; return nil }})
		svc.NoteAddonChange("notes", galleryop.ActionUpgrade, "1.0", "1.1", galleryop.Origin{Source: galleryop.SourceAuto})
		close(release)
		Eventually(history, "5s").Should(HaveLen(1))
		Expect(history()[0].FromVersion).To(Equal("1.0"))
		Expect(history()[0].ToVersion).To(Equal("1.1"))
		Expect(history()[0].Source).To(Equal(galleryop.SourcePerson), "the person who asked for the operation")

		svc.NoteAddonChange("notes", galleryop.ActionRemove, "1.1", "", person)
		Expect(history()).To(HaveLen(2))
		Expect(history()[0].TaskType).To(Equal("deletion"))
		Expect(history()[0].IsAddon).To(BeTrue())
	})

	It("copies the operations of a cluster from before the change log once, without a person", func() {
		ops, err := distributed.NewGalleryStore(db)
		Expect(err).NotTo(HaveOccurred())
		for id, typ := range map[string]string{"m": "model_install", "b": "backend_delete", "a": "addon_install"} {
			Expect(ops.Create(&distributed.GalleryOperationRecord{ID: id, GalleryElementName: id + "-name", OpType: typ, Status: "completed"})).To(Succeed())
		}
		Expect(galleryop.ImportGalleryOperations(ops, store, time.Hour)).To(Succeed())
		Expect(galleryop.ImportGalleryOperations(ops, store, time.Hour)).To(Succeed())
		recs := history()
		Expect(recs).To(HaveLen(3))
		for _, r := range recs {
			Expect(r.Source).To(BeEmpty())
			Expect(r.UserID).To(BeEmpty())
			switch r.JobID {
			case "b":
				Expect(r.IsBackend).To(BeTrue())
				Expect(r.TaskType).To(Equal("deletion"))
			case "a":
				Expect(r.IsAddon).To(BeTrue())
			}
		}
	})
})
