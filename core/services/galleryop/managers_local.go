package galleryop

import (
	"context"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/xlog"
)

// LocalModelManager handles model install/delete on the local instance.
type LocalModelManager struct {
	systemState                 *system.SystemState
	modelLoader                 *model.ModelLoader
	enforcePredownloadScans     bool
	automaticallyInstallBackend bool
	requireBackendIntegrity     bool
	artifactMaterializer        config.ArtifactMaterializer
	// instance names this frontend in the install journal of a gallery file.
	instance string
}

// NewLocalModelManager creates a LocalModelManager from the application config.
func NewLocalModelManager(appConfig *config.ApplicationConfig, ml *model.ModelLoader) *LocalModelManager {
	return &LocalModelManager{
		systemState:                 appConfig.SystemState,
		modelLoader:                 ml,
		enforcePredownloadScans:     appConfig.EnforcePredownloadScans,
		automaticallyInstallBackend: appConfig.AutoloadBackendGalleries,
		requireBackendIntegrity:     appConfig.RequireBackendIntegrity,
		artifactMaterializer:        appConfig.ModelArtifactMaterializer,
		instance:                    appConfig.Distributed.InstanceID,
	}
}

// SetAutoInstallBackend controls whether backend binaries are automatically
// installed when a model is installed. In distributed mode the frontend node
// disables this because backends only run on workers.
func (m *LocalModelManager) SetAutoInstallBackend(v bool) {
	m.automaticallyInstallBackend = v
}

func (m *LocalModelManager) DeleteModel(name string) error {
	if err := m.modelLoader.ShutdownModel(name); err != nil {
		xlog.Warn("Failed to unload model during deletion", "model", name, "error", err)
	}
	err := gallery.DeleteModelFromSystem(m.systemState, name)
	// Also after a partial delete: the configuration is removed first, so the
	// model is gone even when a later file failed, and a stale record would
	// only keep a dead name in the usage file.
	m.modelLoader.ForgetModelUsage(name)
	return err
}

func (m *LocalModelManager) InstallModel(ctx context.Context, op *ManagementOp[gallery.GalleryModel, gallery.ModelConfig], progressCb ProgressCallback) error {
	switch {
	case op.GalleryElement != nil:
		installedModel, err := gallery.InstallModel(ctx, m.systemState, op.GalleryElement.Name,
			op.GalleryElement, op.Req.Overrides, progressCb, m.enforcePredownloadScans,
			gallery.WithArtifactMaterializer(m.artifactMaterializer),
			gallery.WithBackendAvailability(op.BackendAvailability),
			gallery.WithSpaceReserver(op.SpaceReserver),
			gallery.WithSpaceReserverGate(op.SpaceReserverGate),
			gallery.WithInstance(m.instance),
			gallery.WithModelLock(op.ModelLock))
		if err != nil {
			return err
		}
		if m.automaticallyInstallBackend && installedModel.Backend != "" {
			xlog.Debug("Installing backend", "backend", installedModel.Backend)
			return gallery.InstallBackendFromGallery(ctx, op.BackendGalleries, m.systemState,
				m.modelLoader, installedModel.Backend, progressCb, false, m.requireBackendIntegrity)
		}
		return nil
	case op.GalleryElementName != "":
		opts := []gallery.InstallOption{
			gallery.WithArtifactMaterializer(m.artifactMaterializer),
			gallery.WithBackendAvailability(op.BackendAvailability),
			gallery.WithSpaceReserver(op.SpaceReserver),
			gallery.WithSpaceReserverGate(op.SpaceReserverGate),
			gallery.WithInstance(m.instance),
			gallery.WithModelLock(op.ModelLock),
		}
		if op.Variant != "" {
			opts = append(opts, gallery.WithVariant(op.Variant))
		}
		return gallery.InstallModelFromGallery(ctx, op.Galleries, op.BackendGalleries,
			m.systemState, m.modelLoader, op.GalleryElementName, op.Req, progressCb,
			m.enforcePredownloadScans, m.automaticallyInstallBackend, m.requireBackendIntegrity,
			opts...)
	default:
		return installModelFromRemoteConfig(ctx, m.systemState, m.modelLoader, op.Req,
			progressCb, m.enforcePredownloadScans, m.automaticallyInstallBackend, op.BackendGalleries, m.requireBackendIntegrity,
			gallery.WithArtifactMaterializer(m.artifactMaterializer),
			gallery.WithBackendAvailability(op.BackendAvailability),
			gallery.WithSpaceReserver(op.SpaceReserver),
			gallery.WithSpaceReserverGate(op.SpaceReserverGate),
			gallery.WithModelLock(op.ModelLock))
	}
}

// LocalBackendManager handles backend install/delete on the local instance.
type LocalBackendManager struct {
	systemState             *system.SystemState
	modelLoader             *model.ModelLoader
	backendGalleries        []config.Gallery
	requireBackendIntegrity bool
	// keepPrevious says whether an update keeps the build it replaces.
	keepPrevious func() bool
}

// NewLocalBackendManager creates a LocalBackendManager from the application config.
func NewLocalBackendManager(appConfig *config.ApplicationConfig, ml *model.ModelLoader) *LocalBackendManager {
	return &LocalBackendManager{
		systemState:             appConfig.SystemState,
		modelLoader:             ml,
		backendGalleries:        appConfig.BackendGalleries,
		requireBackendIntegrity: appConfig.RequireBackendIntegrity,
		keepPrevious:            func() bool { return appConfig.KeepPreviousVersions },
	}
}

func (b *LocalBackendManager) DeleteBackend(name string) error {
	err := gallery.DeleteBackendFromSystem(b.systemState, name)
	b.modelLoader.DeleteExternalBackend(name)
	return err
}

func (b *LocalBackendManager) ListBackends() (gallery.SystemBackends, error) {
	return gallery.ListSystemBackends(b.systemState)
}

// UpgradeBackend uses an empty op.ID to identify the UpgradeChecker's
// background operation, which backs off instead of waiting when the same
// backend is busy. A single-node upgrade reports progress through the local
// progressCb already, and TargetNodeID only matters for distributed per-node
// scoping.
func (b *LocalBackendManager) UpgradeBackend(ctx context.Context, op *ManagementOp[gallery.GalleryBackend, any], progressCb ProgressCallback) error {
	var opts []gallery.UpgradeOption
	if op.ID == "" {
		opts = append(opts, gallery.WithSkipIfBackendBusy())
	}
	if b.keepPrevious() {
		opts = append(opts, gallery.WithKeepReplaced(op.ID))
	}
	return gallery.UpgradeBackend(
		ctx, b.systemState, b.modelLoader, b.backendGalleries,
		op.GalleryElementName, progressCb, b.requireBackendIntegrity, opts...,
	)
}

func (b *LocalBackendManager) CheckUpgrades(ctx context.Context) (map[string]gallery.UpgradeInfo, error) {
	return gallery.CheckBackendUpgrades(ctx, b.backendGalleries, b.systemState)
}

func (b *LocalBackendManager) InstallBackend(ctx context.Context, op *ManagementOp[gallery.GalleryBackend, any], progressCb ProgressCallback) error {
	// A forced install replaces a build that works. Keep that build until the
	// new one starts, as an upgrade does. The check runs only when a build is
	// replaced, so a first install starts nothing.
	var opts []gallery.BackendInstallOption
	if op.Force {
		opts = append(opts, gallery.WithStartCheck(gallery.LoaderStartCheck(b.modelLoader, op.GalleryElementName)))
	}
	if op.ExternalURI != "" {
		return InstallExternalBackend(ctx, b.backendGalleries, b.systemState, b.modelLoader,
			progressCb, op.ExternalURI, op.ExternalName, op.ExternalAlias, op.Force, b.requireBackendIntegrity, opts...)
	}
	// op.Force distinguishes an explicit reinstall from an idempotent
	// "make sure it's installed" op; the latter must not re-download an
	// already-runnable backend (supervisors apply on every boot).
	return gallery.InstallBackendFromGallery(ctx, b.backendGalleries, b.systemState,
		b.modelLoader, op.GalleryElementName, progressCb, op.Force, b.requireBackendIntegrity, opts...)
}

func (b *LocalBackendManager) IsDistributed() bool { return false }

func (b *LocalBackendManager) BackendAvailable(name string) (bool, error) {
	return gallery.LocalBackendAvailability(b.systemState)(name)
}
