package previousversions_test

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/previousversions"
)

type keptBackends struct {
	galleryop.BackendManager
	kept    []galleryop.KeptVersion
	cluster bool
	fail    error
	forgot  []string
	away    []string
}

func (m *keptBackends) IsDistributed() bool { return m.cluster }
func (m *keptBackends) PreviousBackends(context.Context) ([]galleryop.KeptVersion, error) {
	return append([]galleryop.KeptVersion(nil), m.kept...), m.fail
}
func (m *keptBackends) RollBackBackend(context.Context, *galleryop.ManagementOp[gallery.GalleryBackend, any]) ([]string, error) {
	return nil, nil
}
func (m *keptBackends) ForgetPreviousBackend(_ context.Context, name string) error {
	if name == "stuck" {
		return errors.New("disk error")
	}
	m.forgot = append(m.forgot, name)
	if len(m.away) > 0 {
		return &galleryop.NodesAwayError{Nodes: m.away}
	}
	return nil
}
func (m *keptBackends) ReleaseBackendHold(context.Context, string) error { return nil }

// plainBackends keeps no previous builds.
type plainBackends struct{ galleryop.BackendManager }

var _ = Describe("Service", func() {
	var (
		ctx context.Context
		cfg *config.ApplicationConfig
		mgr *keptBackends
		svc *previousversions.Service
	)
	kept := func(name string, nodes ...galleryop.KeptNode) galleryop.KeptVersion {
		return galleryop.KeptVersion{Kind: galleryop.ChangeBackend, PreviousVersion: gallery.PreviousVersion{Name: name, Size: 5}, Nodes: nodes}
	}
	person := galleryop.Origin{Source: galleryop.SourcePerson}

	BeforeEach(func() {
		ctx = context.Background()
		cfg = &config.ApplicationConfig{KeepPreviousVersions: true}
		mgr = &keptBackends{kept: []galleryop.KeptVersion{kept("a"), kept("b")}}
		g := galleryop.NewGalleryService(cfg, nil)
		g.SetBackendManager(mgr)
		svc = &previousversions.Service{Gallery: g, Config: cfg}
	})

	It("lists what is kept with the total size and the setting", func() {
		l := svc.List(ctx)
		Expect(l.Keep).To(BeTrue())
		Expect(l.TotalSize).To(BeEquivalentTo(10))
		Expect(l.Items).To(HaveLen(2))
		Expect(l.Items[0].Available).To(BeTrue())
	})

	It("reports a list that failed, without the raw error", func() {
		mgr.kept, mgr.fail = nil, errors.New("dial 10.1.2.3")
		l := svc.List(ctx)
		Expect(l.Items).To(BeEmpty())
		Expect(l.Errors).To(ConsistOf(Not(ContainSubstring("10.1.2.3"))))
	})

	It("offers nothing that cannot work, and refuses it with the reason", func() {
		var refused *previousversions.ErrUnavailable
		cfg.DisableBackendInstall = true
		Expect(svc.List(ctx).Items[0].Available).To(BeFalse())
		_, err := svc.RollBack(ctx, galleryop.ChangeBackend, "a", person)
		Expect(errors.As(err, &refused)).To(BeTrue())
		Expect(refused.Reason).To(Equal("installs_disabled"))

		cfg.DisableBackendInstall = false
		mgr.cluster = true
		mgr.kept = []galleryop.KeptVersion{kept("a", galleryop.KeptNode{State: galleryop.KeptUnreachable})}
		_, err = svc.RollBack(ctx, galleryop.ChangeBackend, "a", person)
		Expect(errors.As(err, &refused)).To(BeTrue())
		Expect(refused.Reason).To(Equal("no_node"))

		_, err = svc.RollBack(ctx, galleryop.ChangeBackend, "other", person)
		Expect(err).To(MatchError(gallery.ErrNoPreviousVersion))
		_, err = svc.RollBack(ctx, galleryop.ChangeModel, "m", person)
		Expect(err).To(MatchError(gallery.ErrNoPreviousVersion))
		_, err = svc.RollBack(ctx, "addon", "a", person)
		Expect(err).To(MatchError(previousversions.ErrBadKind))
	})

	It("refuses while an upgrade run runs, else queues and tells the operation", func() {
		busy := errors.New("a run runs")
		svc.RefuseIfActive = func() error { return busy }
		_, err := svc.RollBack(ctx, galleryop.ChangeBackend, "a", person)
		Expect(err).To(MatchError(busy))

		svc.RefuseIfActive = nil
		var told []string
		svc.OpStarted = func(kind, name, id string) { told = []string{kind, name, id} }
		id, err := svc.RollBack(ctx, galleryop.ChangeBackend, "a", person)
		Expect(err).NotTo(HaveOccurred())
		Expect(told).To(Equal([]string{galleryop.ChangeBackend, "a", id}))
	})

	It("deletes one, and all but what fails", func() {
		Expect(svc.Delete(ctx, galleryop.ChangeBackend, "a")).To(Succeed())
		Expect(mgr.forgot).To(Equal([]string{"a"}))
		mgr.kept = append(mgr.kept, kept("stuck"))
		n, err := svc.DeleteAll(ctx)
		Expect(n).To(Equal(2))
		Expect(err).To(MatchError(ContainSubstring("stuck")))
	})

	It("deletes all, and names once each node that did not answer", func() {
		mgr.away = []string{"node-b"}
		n, err := svc.DeleteAll(ctx)
		Expect(n).To(Equal(2))
		var away *galleryop.NodesAwayError
		Expect(errors.As(err, &away)).To(BeTrue())
		Expect(away.Nodes).To(Equal([]string{"node-b"}))
	})

	It("lists nothing on a server that keeps nothing", func() {
		svc.Gallery.SetBackendManager(plainBackends{})
		l := svc.List(ctx)
		Expect(l.Items).To(BeEmpty())
		Expect(l.Errors).To(BeEmpty())
	})
})
