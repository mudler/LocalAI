package galleryop

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// PreviousBackends is a BackendManager that keeps the build an update
// replaces, one of each backend, and can put it back.
type PreviousBackends interface {
	// PreviousBackends lists the kept builds.
	PreviousBackends(ctx context.Context) ([]KeptVersion, error)
	// RollBackBackend puts the kept build of op.GalleryElementName back. The
	// warnings are what the roll back left as it is, for the operation.
	RollBackBackend(ctx context.Context, op *ManagementOp[gallery.GalleryBackend, any]) (warnings []string, err error)
	// ForgetPreviousBackend removes the kept build of a backend. It returns a
	// NodesAwayError when it did, except on nodes that do not answer.
	ForgetPreviousBackend(ctx context.Context, name string) error
	// ReleaseBackendHold lets the automatic updates move a backend again that
	// a roll back holds.
	ReleaseBackendHold(ctx context.Context, name string) error
}

// ErrNoPreviousVersions is returned when this server keeps no previous
// versions.
var ErrNoPreviousVersions = errors.New("this server does not keep previous versions")

// NodesAwayError names the nodes that did not answer, so work done on the
// others was not done there.
type NodesAwayError struct{ Nodes []string }

func (e *NodesAwayError) Error() string {
	return strings.Join(e.Nodes, ", ") + ": no answer, so a previous version may still be kept there"
}

// KeptVersion is the previous version kept of a backend or a model. On a
// cluster the sizes of a backend add up over the nodes.
type KeptVersion struct {
	// Kind is model or backend.
	Kind string `json:"kind"`
	gallery.PreviousVersion
	// Available is true when the server can roll back to it now. Reason says
	// why not: busy, files_missing, files_shared, backend_missing, no_record,
	// installs_disabled or no_node.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty" enums:"busy,files_missing,files_shared,backend_missing,no_record,installs_disabled,no_node"`
	// Download is true when files of a model must be downloaded again.
	// DownloadSize is their size in bytes.
	Download     bool  `json:"download,omitempty"`
	DownloadSize int64 `json:"download_size,omitempty"`
	// ConfigEdited is true when the model config was edited after the change:
	// the roll back undoes these edits.
	ConfigEdited bool `json:"config_edited,omitempty"`
	// Nodes is what each node of a cluster keeps, for a backend. Empty on a
	// single server.
	Nodes []KeptNode `json:"nodes,omitempty"`
}

// Merge adds what one more node keeps. Versions that differ between the nodes
// are left out: the nodes say theirs.
func (k *KeptVersion) Merge(v gallery.PreviousVersion) {
	if k.Current != v.Current {
		k.Current = ""
	}
	if k.Version != v.Version {
		k.Version = ""
	}
	if v.ReplacedAt.After(k.ReplacedAt) {
		k.ReplacedAt, k.ChangeID, k.Newer = v.ReplacedAt, v.ChangeID, v.Newer
	}
	k.Size += v.Size
	k.Held = k.Held || v.Held
}

// Ready reports whether a node of the cluster keeps the version.
func (k KeptVersion) Ready() bool {
	return slices.ContainsFunc(k.Nodes, func(n KeptNode) bool { return n.State == KeptReady })
}

// The states of a node in a KeptVersion.
const (
	// KeptReady: the node keeps a previous version and can go back to it.
	KeptReady = "ready"
	// KeptNone: the node has the backend, and keeps no previous version.
	KeptNone = "none"
	// KeptOlderWorker: the node has the backend, and its worker is older than
	// roll backs.
	KeptOlderWorker = "older_worker"
	// KeptUnreachable: the node did not answer, so what it has is not known.
	KeptUnreachable = "unreachable"
)

// KeptNode is what one node keeps of a backend.
type KeptNode struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	// State is ready, none, older_worker or unreachable. A roll back changes
	// only the ready nodes.
	State   string `json:"state" enums:"ready,none,older_worker,unreachable"`
	Current string `json:"current,omitempty"`
	Version string `json:"version,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Held    bool   `json:"held,omitempty"`
}

// ---- This server --------------------------------------------------------------

var _ PreviousBackends = (*LocalBackendManager)(nil)

func (b *LocalBackendManager) PreviousBackends(context.Context) ([]KeptVersion, error) {
	kept, err := gallery.ListPreviousBackends(b.systemState)
	if err != nil {
		return nil, err
	}
	out := make([]KeptVersion, 0, len(kept))
	for _, p := range kept {
		out = append(out, KeptVersion{Kind: ChangeBackend, PreviousVersion: p.Summary()})
	}
	return out, nil
}

func (b *LocalBackendManager) RollBackBackend(ctx context.Context, op *ManagementOp[gallery.GalleryBackend, any]) ([]string, error) {
	return nil, gallery.RollBackBackend(ctx, b.systemState, b.modelLoader, op.GalleryElementName, gallery.WithUpgradeOf(op.ID, true))
}

func (b *LocalBackendManager) ForgetPreviousBackend(ctx context.Context, name string) error {
	return gallery.ForgetPreviousBackend(ctx, b.systemState, name)
}

func (b *LocalBackendManager) ReleaseBackendHold(ctx context.Context, name string) error {
	return gallery.ReleaseBackendHold(ctx, b.systemState, name)
}

// ---- The operations -----------------------------------------------------------

// PreviousBackends returns the kept builds of the active backend manager, or
// ErrNoPreviousVersions.
func (g *GalleryService) PreviousBackends() (PreviousBackends, error) {
	g.Lock()
	defer g.Unlock()
	if p, ok := g.backendManager.(PreviousBackends); ok {
		return p, nil
	}
	return nil, ErrNoPreviousVersions
}

// EnqueueBackendRollback queues the roll back of a backend to the version to
// and returns its operation id. It cannot be cancelled once it runs: it takes seconds, and
// half of it is worse than either version.
func (g *GalleryService) EnqueueBackendRollback(name, to string, o Origin) string {
	id := uuid.NewString()
	ctx, cancel, pause := NewUserCancellableContext(context.Background())
	g.StoreCancellationActions(id, cancel, pause)
	g.EnqueueBackendOp(ManagementOp[gallery.GalleryBackend, any]{
		ID: id, GalleryElementName: name, Upgrade: true, Rollback: true, RollbackTo: to, Origin: o, Context: ctx, CancelFunc: cancel, PauseFunc: pause,
	})
	return id
}

// ClusterBackends reports whether the backends are on worker nodes.
func (g *GalleryService) ClusterBackends() bool {
	g.Lock()
	defer g.Unlock()
	return g.backendManager != nil && g.backendManager.IsDistributed()
}

// rollBackBackend runs a queued roll back.
func (g *GalleryService) rollBackBackend(ctx context.Context, op *ManagementOp[gallery.GalleryBackend, any]) error {
	p, err := g.PreviousBackends()
	if err != nil {
		return err
	}
	warnings, err := p.RollBackBackend(ctx, op)
	for _, w := range warnings {
		g.AddWarning(op.ID, w)
	}
	if err == nil && !g.ClusterBackends() {
		if err := g.stopModelsOn(op.GalleryElementName); err != nil {
			xlog.Warn("Could not stop the models of a backend after its roll back", "backend", op.GalleryElementName, "error", err)
			g.AddWarning(op.ID, "a loaded model still runs the version from before the roll back until it is stopped: "+err.Error())
		}
	}
	return err
}

// stopModelsOn stops the models that this server runs with a backend: they run
// the build that was replaced until they load again. A worker does the same
// for its own processes.
func (g *GalleryService) stopModelsOn(name string) error {
	g.Lock()
	configs, state := g.configLoader, g.systemState
	g.Unlock()
	if configs == nil || state == nil || g.modelLoader == nil {
		return nil
	}
	installed, err := gallery.ListSystemBackends(state)
	if err != nil {
		return err
	}
	target, ok := installed.Get(name)
	if !ok {
		return nil
	}
	var errs []error
	for _, m := range g.modelLoader.ListLoadedModels() {
		cfg, ok := configs.GetModelConfig(m.ID)
		if !ok || cfg.Backend == "" {
			continue
		}
		b, ok := installed.Get(model.ResolveModelBackend(cfg.Backend))
		if !ok || filepath.Clean(b.RunFile) != filepath.Clean(target.RunFile) {
			continue
		}
		if err := g.modelLoader.ShutdownModel(m.ID); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", m.ID, err))
		}
	}
	return errors.Join(errs...)
}

// HeldBackend reports whether a roll back holds a backend at its version.
func (g *GalleryService) HeldBackend(name string) bool {
	list, err := g.ListBackends()
	if err != nil {
		return false
	}
	for _, held := range gallery.HeldBackends(list) {
		if strings.EqualFold(held, name) {
			return true
		}
	}
	return false
}
