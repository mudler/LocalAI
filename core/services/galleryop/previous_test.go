package galleryop_test

import (
	"context"
	"errors"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"github.com/mudler/LocalAI/pkg/system"
)

// keepingBackends is a backend manager that keeps one previous build.
type keepingBackends struct {
	galleryop.BackendManager
	installed gallery.SystemBackends
	rolled    []string
	upgraded  []string
	fail      error
	// nodes is what the nodes have after a roll back.
	nodes []gallery.NodeBackendRef
}

func (m *keepingBackends) IsDistributed() bool                           { return true }
func (m *keepingBackends) ListBackends() (gallery.SystemBackends, error) { return m.installed, nil }
func (m *keepingBackends) UpgradeBackend(_ context.Context, op *galleryop.ManagementOp[gallery.GalleryBackend, any], _ galleryop.ProgressCallback) error {
	m.upgraded = append(m.upgraded, op.GalleryElementName)
	return nil
}
func (m *keepingBackends) PreviousBackends(context.Context) ([]galleryop.KeptVersion, error) {
	return nil, nil
}
func (m *keepingBackends) RollBackBackend(_ context.Context, op *galleryop.ManagementOp[gallery.GalleryBackend, any]) ([]string, error) {
	m.rolled = append(m.rolled, op.ID)
	if m.fail == nil {
		m.installed[op.GalleryElementName] = gallery.SystemBackend{Name: op.GalleryElementName, Nodes: m.nodes, Metadata: &gallery.BackendMetadata{Version: "1.0", Held: true}}
	}
	return []string{"node-b: not rolled back, the node did not answer"}, m.fail
}
func (m *keepingBackends) ForgetPreviousBackend(context.Context, string) error { return nil }
func (m *keepingBackends) ReleaseBackendHold(context.Context, string) error    { return nil }

var _ = Describe("Backend roll back operation", func() {
	var (
		svc *galleryop.GalleryService
		mgr *keepingBackends
	)
	person := galleryop.Origin{Source: galleryop.SourcePerson, UserID: "u1"}

	BeforeEach(func() {
		state, err := system.GetSystemState(system.WithBackendPath(GinkgoT().TempDir()), system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		mgr = &keepingBackends{installed: gallery.SystemBackends{"b": {Name: "b", Metadata: &gallery.BackendMetadata{Version: "2.0"}}}}
		svc = galleryop.NewGalleryService(&config.ApplicationConfig{SystemState: state}, nil)
		svc.SetBackendManager(mgr)
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		Expect(svc.Start(ctx, config.NewModelConfigLoader(state.Model.ModelsPath), state)).To(Succeed())
	})
	end := func(id string) *galleryop.OpStatus {
		GinkgoHelper()
		Eventually(func() bool { st := svc.GetStatus(id); return st != nil && st.Processed }, "5s", "20ms").Should(BeTrue())
		return svc.GetStatus(id)
	}

	It("ends as a roll back, with a warning for each node it left", func() {
		id := svc.EnqueueBackendRollback("b", "1.0.0", person)
		st := end(id)
		Expect(st.Error).NotTo(HaveOccurred())
		Expect(st.Rollback).To(BeTrue())
		Expect(st.Warnings).To(ContainElement(ContainSubstring("node-b")))
		Expect(mgr.rolled).To(Equal([]string{id}))
		Expect(mgr.upgraded).To(BeEmpty())
	})

	It("records the version it goes back to when the nodes end on different ones", func() {
		db, err := sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "log.db")+"?_busy_timeout=5000&_txlock=immediate", &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		store, err := distributed.NewChangeLogStore(db)
		Expect(err).NotTo(HaveOccurred())
		svc.SetChangeLog(store)
		mgr.nodes = []gallery.NodeBackendRef{{NodeID: "a", Version: "1.0"}, {NodeID: "b", Version: "2.0"}}
		end(svc.EnqueueBackendRollback("b", "1.0", person))
		history := galleryop.NewOpCache(svc).History()
		Expect(history).To(HaveLen(1))
		Expect(history[0].TaskType).To(Equal("rollback"))
		Expect(history[0].FromVersion).To(Equal("2.0"))
		Expect(history[0].ToVersion).To(Equal("1.0"))
		Expect(history[0].UserID).To(Equal("u1"))
	})

	It("ends failed with the code of the step", func() {
		mgr.fail = gallery.WithUpgradeCode(gallery.UpgradeFailureNoPrevious, errors.New("gone"))
		st := end(svc.EnqueueBackendRollback("b", "1.0.0", person))
		Expect(st.Error).To(HaveOccurred())
		Expect(st.ErrorKey).To(Equal("no_previous"))
	})

	It("keeps the automatic update off a held backend, and lets a person update it", func() {
		end(svc.EnqueueBackendRollback("b", "1.0.0", person))
		Expect(svc.HeldBackend("b")).To(BeTrue())
		svc.EnqueueBackendOp(galleryop.ManagementOp[gallery.GalleryBackend, any]{ID: "auto", GalleryElementName: "b", Upgrade: true, Origin: galleryop.Origin{Source: galleryop.SourceAuto}})
		Expect(end("auto").Error).To(HaveOccurred())
		Expect(mgr.upgraded).To(BeEmpty())
		svc.EnqueueBackendOp(galleryop.ManagementOp[gallery.GalleryBackend, any]{ID: "hand", GalleryElementName: "b", Upgrade: true, Origin: person})
		Expect(end("hand").Error).NotTo(HaveOccurred())
		Expect(mgr.upgraded).To(Equal([]string{"b"}))
	})
})
