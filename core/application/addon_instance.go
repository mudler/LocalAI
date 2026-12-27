// SPDX-License-Identifier: MIT
package application

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	"github.com/mudler/LocalAI/core/services/backendupdates"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/upgraderun"
	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/sanitize"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
)

// addonInstance serves the instance operations of add-ons. The ones that act
// on one node (the node-bound operations) are refused where there is no single
// node (addonSystemRefusal); the others run on every add-on owner.
type addonInstance struct{ a *Application }

// addonRunJob marks the job ID of an upgrade that an upgrade run accepted and
// has not given an operation yet: "run:<run>:<item key>".
const addonRunJob = "run:"

var (
	errAddonStarting = errors.New("LocalAI is still starting")

	errAddonGalleryOff        = hostops.Refuse("the gallery endpoints are disabled on this server")
	errAddonBackendInstallOff = hostops.Refuse("backend installation is disabled on this server")
)

// gallery is the gallery service once LocalAI has started: add-on processes
// run before it exists.
func (h addonInstance) gallery() (*galleryop.GalleryService, error) {
	if !h.a.startupComplete.Load() || h.a.galleryService == nil {
		return nil, errAddonStarting
	}
	if h.a.applicationConfig.DisableGalleryEndpoint {
		return nil, errAddonGalleryOff
	}
	return h.a.galleryService, nil
}

func (h addonInstance) backendInstallOff() bool {
	c := h.a.applicationConfig
	return c.DisableBackendInstall || c.SystemState.DisableBackendInstall
}

// SystemInfo copies the figures one by one: what the detection knows of a
// device also holds its bus address.
func (h addonInstance) SystemInfo(context.Context) (hostops.SystemInfo, error) {
	info := hostops.SystemInfo{
		Version: internal.PrintableVersion(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(),
		Capability: h.a.applicationConfig.SystemState.DetectedCapability(),
	}
	if ram, err := xsysinfo.GetSystemRAMInfo(); err == nil && ram != nil {
		info.RAMBytes = ram.Total
	}
	for _, g := range xsysinfo.GetGPUMemoryUsage() {
		info.GPUs = append(info.GPUs, hostops.SystemGPU{Vendor: g.Vendor, Name: sanitize.Text(g.Name, 120), VRAMBytes: g.TotalVRAM})
	}
	if vram, err := xsysinfo.TotalAvailableVRAM(); err == nil {
		info.VRAMBytes = vram
	}
	return info, nil
}

// Recommend answers with the recommendation of the HTTP route, which the HTTP
// setup hands over (SetAddonRecommendations).
func (h addonInstance) Recommend(ctx context.Context) (hostops.ModelRecommendations, error) {
	if _, err := h.gallery(); err != nil {
		return hostops.ModelRecommendations{}, err
	}
	recommend := h.a.addonRecommend.Load()
	if recommend == nil {
		return hostops.ModelRecommendations{}, errAddonStarting
	}
	return (*recommend)(ctx)
}

// SetAddonRecommendations gives models.recommend its source.
func (a *Application) SetAddonRecommendations(f func(context.Context) (hostops.ModelRecommendations, error)) {
	a.addonRecommend.Store(&f)
}

// InstallModel queues the install that POST /models/apply queues, with the
// name alone: no URL, override or file of the add-on.
func (h addonInstance) InstallModel(ctx context.Context, addonID, name string) (string, error) {
	gs, err := h.gallery()
	if err != nil {
		return "", err
	}
	c := h.a.applicationConfig
	models, _, err := gallery.AvailableGalleryModels(c.Galleries, c.SystemState)
	if err != nil {
		return "", err
	}
	model := gallery.FindGalleryElement(models, name)
	if model == nil {
		return "", hostops.ErrNotFound
	}
	if h.backendInstallOff() {
		// A model whose backend cannot be acquired is not installed, as through
		// the route. A resolution error is left to the install to report.
		_, installed, err := gallery.RequiredBackendInstalled(ctx, c.Galleries, c.SystemState, name, "", gs.BackendManager().BackendAvailable)
		if err == nil && !installed {
			return "", errAddonBackendInstallOff
		}
	}
	h.a.addonInstallMu.Lock()
	defer h.a.addonInstallMu.Unlock()
	if err := h.installTaken(gs, model); err != nil {
		return "", err
	}
	id := uuid.NewString()
	opCtx, cancel, pause := galleryop.NewUserCancellableContext(context.Background())
	gs.StoreCancellationActions(id, cancel, pause)
	gs.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
		// The name of the catalogue, not what the add-on wrote.
		ID: id, GalleryElementName: model.ID(), Galleries: c.Galleries, BackendGalleries: c.BackendGalleries,
		Origin:  galleryop.Origin{Source: galleryop.SourceAddon, UserID: addonID},
		Context: opCtx, CancelFunc: cancel, PauseFunc: pause,
	})
	return id, nil
}

// ListBackends lists the backends that run on this machine and the installed
// ones. It carries names and versions only: the listings also hold paths.
func (h addonInstance) ListBackends(ctx context.Context) (hostops.BackendList, error) {
	if _, err := h.gallery(); err != nil {
		return hostops.BackendList{}, err
	}
	c := h.a.applicationConfig
	available, _, err := gallery.AvailableBackends(c.BackendGalleries, c.SystemState)
	if err != nil {
		return hostops.BackendList{}, err
	}
	installed, err := gallery.ListSystemBackends(c.SystemState)
	if err != nil {
		return hostops.BackendList{}, err
	}
	entries := map[string]hostops.BackendEntry{}
	for _, b := range available {
		entries[b.GetName()] = hostops.BackendEntry{Name: b.GetName()}
	}
	for key, b := range installed {
		// A key that differs from the name of the metadata is an alias.
		version := ""
		if b.Metadata != nil {
			if b.Metadata.Name != "" && b.Metadata.Name != key {
				continue
			}
			version = b.Metadata.Version
		}
		entries[key] = hostops.BackendEntry{Name: key, Installed: true, Version: version}
	}
	var upgrades map[string]gallery.UpgradeInfo
	if uc := h.a.upgradeChecker; uc != nil {
		upgrades = uc.GetAvailableUpgrades()
	} else if !h.backendInstallOff() {
		if upgrades, err = gallery.CheckBackendUpgrades(ctx, c.BackendGalleries, c.SystemState); err != nil {
			return hostops.BackendList{}, err
		}
	}
	for name, u := range upgrades {
		if e, ok := entries[name]; ok && e.Installed {
			e.Available = cmp.Or(u.AvailableVersion, u.AvailableDigest, "newer")
			entries[name] = e
		}
	}
	out := hostops.BackendList{InstallDisabled: h.backendInstallOff()}
	for _, e := range entries {
		out.Backends = append(out.Backends, e)
	}
	slices.SortFunc(out.Backends, func(a, b hostops.BackendEntry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// installTaken refuses a model install that would write over something: an
// install rewrites the model config and its gallery file, which hold the edits
// and the hold flag of the administrator. The caller holds addonInstallMu.
func (h addonInstance) installTaken(gs *galleryop.GalleryService, model *gallery.GalleryModel) error {
	name := model.GetName()
	if gs.HasUnfinished(func(element string) bool {
		if _, bare, ok := strings.Cut(element, "@"); ok {
			element = bare
		}
		// The catalogue lookup ignores case, so another case is this model.
		return strings.EqualFold(strings.ReplaceAll(element, "/", "__"), name)
	}) {
		return hostops.Refuse("an operation on this model is already queued or running")
	}
	installed := model.Installed
	path := h.a.applicationConfig.SystemState.Model.ModelsPath
	for _, file := range []string{filepath.Join(path, name+".yaml"), filepath.Join(path, name+".yml"), gallery.SidecarPath(path, name)} {
		switch _, err := os.Lstat(file); {
		case err == nil:
			installed = true
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
	}
	// A config in a file of another name still owns the name.
	if loader := h.a.backendLoader; loader != nil {
		if _, ok := loader.GetModelConfig(name); ok {
			installed = true
		}
	}
	if installed {
		return hostops.Refuse("this model is already installed")
	}
	return nil
}

// backendTaken refuses a backend install that would replace or shadow what is
// there. A meta backend installs a concrete one too, replacing its directory.
func (h addonInstance) backendTaken(name string, backend *gallery.GalleryBackend, available gallery.GalleryElements[*gallery.GalleryBackend]) error {
	c := h.a.applicationConfig
	installed, err := gallery.ListSystemBackends(c.SystemState)
	if err != nil {
		return err
	}
	names := []string{backend.GetName(), name}
	if backend.IsMeta() {
		if best := backend.FindBestBackendFromMeta(c.SystemState, available); best != nil {
			names = append(names, best.GetName())
		}
	}
	for _, n := range names {
		_, external := c.ExternalGRPCBackends[n]
		_, err := os.Lstat(filepath.Join(c.SystemState.Backend.BackendsPath, n))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if external || err == nil || installed.Exists(n) {
			return hostops.Refuse("this backend, or the one it would install, is already present")
		}
	}
	return nil
}

// refuseWhileRun refuses a direct operation beside an upgrade run, as the
// library install route does.
func (h addonInstance) refuseWhileRun() error {
	runs := h.runs()
	if runs == nil {
		return nil
	}
	err := runs.RefuseIfActive()
	if upgraderun.CodeOf(err) == upgraderun.CodeRunActive {
		return hostops.Refuse("another upgrade run is active")
	}
	return err
}

// InstallBackend queues the install of a backend of the configured galleries.
func (h addonInstance) InstallBackend(_ context.Context, addonID, name string) (string, error) {
	name = model.ResolveBrandName(name)
	gs, err := h.gallery()
	if err != nil {
		return "", err
	}
	if h.backendInstallOff() {
		return "", errAddonBackendInstallOff
	}
	c := h.a.applicationConfig
	available, _, err := gallery.AvailableBackends(c.BackendGalleries, c.SystemState)
	if err != nil {
		return "", err
	}
	backend := gallery.FindGalleryElement(available, name)
	if backend == nil {
		return "", hostops.ErrNotFound
	}
	if err := h.refuseWhileRun(); err != nil {
		return "", err
	}
	if err := h.backendTaken(name, backend, available); err != nil {
		return "", err
	}
	return h.queueBackend(gs, addonID, name, false), nil
}

func (h addonInstance) queueBackend(gs *galleryop.GalleryService, addonID, name string, upgrade bool) string {
	id := uuid.NewString()
	opCtx, cancel, pause := galleryop.NewUserCancellableContext(context.Background())
	gs.StoreCancellationActions(id, cancel, pause)
	gs.EnqueueBackendOp(galleryop.ManagementOp[gallery.GalleryBackend, any]{
		ID: id, GalleryElementName: name, Galleries: h.a.applicationConfig.BackendGalleries, Upgrade: upgrade,
		Origin:  galleryop.Origin{Source: galleryop.SourceAddon, UserID: addonID},
		Context: opCtx, CancelFunc: cancel, PauseFunc: pause,
	})
	return id
}

// addonRuns is the part of the upgrade run service these operations use.
type addonRuns interface {
	RefuseIfActive() error
	StartOne(context.Context, string, upgraderun.StartItem, upgraderun.Source, time.Duration) (upgraderun.Run, upgraderun.Item, error)
	Get(context.Context, string) (upgraderun.Run, error)
}

// runs is the upgrade run service, or nil without one.
func (h addonInstance) runs() addonRuns {
	if h.a.addonRunService != nil {
		return h.a.addonRunService
	}
	if s := h.a.UpgradeRuns(); s != nil {
		return s
	}
	return nil
}

// UpgradeBackend upgrades as the assistant does: the same early refusal, then
// a run of one, or a direct operation when the run's check does not list it.
func (h addonInstance) UpgradeBackend(ctx context.Context, addonID, name string) (string, error) {
	name = model.ResolveBrandName(name)
	gs, err := h.gallery()
	if err != nil {
		return "", err
	}
	if h.backendInstallOff() {
		return "", errAddonBackendInstallOff
	}
	// An installed backend has no gallery in its name.
	if strings.Contains(name, "@") {
		return "", hostops.Refuse("name the installed backend without the gallery")
	}
	c := h.a.applicationConfig
	list := func() (gallery.SystemBackends, error) { return gallery.ListSystemBackends(c.SystemState) }
	installed, err := list()
	if err != nil {
		return "", err
	}
	if b, ok := installed.Get(name); !ok {
		return "", hostops.ErrNotFound
	} else if b.IsSystem {
		return "", hostops.Refuse("a system backend is not upgraded from a gallery")
	} else if !fromGallery(installed, b) {
		// The upgrade replaces the directory with the gallery build of the
		// same name.
		return "", hostops.Refuse("this backend was not installed from a gallery")
	}
	var source backendupdates.UpgradeInfoSource
	if h.a.upgradeChecker != nil {
		source = h.a.upgradeChecker
	}
	if refusal := backendupdates.NewUpgradeGuard(list, source).Check(ctx, name, "", ""); refusal != nil {
		return "", hostops.Refuse("there is nothing to upgrade: " + string(refusal.Code))
	}
	if runs := h.runs(); runs != nil {
		run, item, err := runs.StartOne(ctx, "addon:"+addonID, upgraderun.StartItem{Kind: upgraderun.KindGallery, Name: name}, upgraderun.SourceManual, 0)
		switch upgraderun.CodeOf(err) {
		case "":
			if err != nil {
				return "", err
			}
			out := upgraderun.SingleOutcome(run, item)
			switch out.State {
			case upgraderun.SingleStarted:
				return out.JobID, nil
			case upgraderun.SingleRefused:
				return "", hostops.Refuse("the upgrade run refused this upgrade")
			}
			return addonRunJob + run.ID + ":" + item.Key, nil
		case upgraderun.CodeNoUpdate, upgraderun.CodeSourceUnchecked, upgraderun.CodeStale:
		case upgraderun.CodeRunActive:
			return "", hostops.Refuse("another upgrade run is active")
		default:
			return "", err
		}
	}
	return h.queueBackend(gs, addonID, name, true), nil
}

// fromGallery reports whether the directory an upgrade of b would replace
// was written by a gallery install.
func fromGallery(installed gallery.SystemBackends, b gallery.SystemBackend) bool {
	if b.Metadata != nil && b.Metadata.MetaBackendFor != "" {
		b = installed[b.Metadata.MetaBackendFor]
	}
	return b.Metadata != nil && b.Metadata.GalleryURL != "" && b.Metadata.Library == ""
}

// JobStatus reads a gallery operation, or the item of an upgrade run. The
// error text it returns is cleaned by the operation.
func (h addonInstance) JobStatus(id string) (hostops.JobStatus, bool) {
	if !h.a.startupComplete.Load() || h.a.galleryService == nil {
		return hostops.JobStatus{}, false
	}
	if rest, ok := strings.CutPrefix(id, addonRunJob); ok {
		runID, key, _ := strings.Cut(rest, ":")
		runs := h.runs()
		if runs == nil {
			return hostops.JobStatus{}, false
		}
		run, err := runs.Get(context.Background(), runID)
		if err != nil {
			return hostops.JobStatus{}, false
		}
		item := run.Item(key)
		switch {
		case item == nil:
			return hostops.JobStatus{}, false
		case item.JobID != "" && h.a.galleryService.GetStatus(item.JobID) != nil:
			id = item.JobID
		case item.Phase.Terminal() && item.Error != "":
			return hostops.JobStatus{State: hostops.JobFailed, Error: item.Error}, true
		case item.Phase.Terminal():
			return hostops.JobStatus{State: hostops.JobDone, Progress: 100}, true
		case item.Phase == upgraderun.PhaseUnconfirmed || item.JobID != "" || run.State != upgraderun.RunRunning:
			// Nothing will report on this item again; "queued" would last forever.
			return hostops.JobStatus{State: hostops.JobFailed, Error: "the outcome of this upgrade is not known"}, true
		default:
			return hostops.JobStatus{State: hostops.JobQueued}, true
		}
	}
	s := h.a.galleryService.GetStatus(id)
	if s == nil {
		return hostops.JobStatus{}, false
	}
	out := hostops.JobStatus{State: hostops.JobRunning, Progress: min(max(s.Progress, 0), 100)}
	switch {
	case s.IsQueued():
		out.State = hostops.JobQueued
	case !s.Processed:
	case s.Cancelled:
		out.State = hostops.JobCancelled
	case s.Error != nil:
		out.State, out.Error = hostops.JobFailed, s.Error.Error()
	default:
		out.State, out.Progress = hostops.JobDone, 100
	}
	return out, true
}

// backendSwitchLocked reports whether the deployment decides the backend
// switch: a value from the environment or a flag wins over the settings file
// at every start, and without runtime settings there is nothing to change.
func (a *Application) backendSwitchLocked() bool {
	c, start := a.applicationConfig, a.startupConfig
	return c.DisableRuntimeSettings || c.DynamicConfigsDir == "" || start != nil && start.AutoUpgradeBackends
}

// UpdateSettings reads the two switches where the automatic passes read them.
func (h addonInstance) UpdateSettings(ctx context.Context) (hostops.UpdateSettings, error) {
	addons, err := h.a.addonUpgradePolicy(ctx)
	if err != nil {
		return hostops.UpdateSettings{}, err
	}
	return hostops.UpdateSettings{
		AutoUpgradeBackends: h.a.applicationConfig.AutoUpgradeBackends, AutoUpgradeAddons: addons,
		AutoUpgradeBackendsLocked: h.a.backendSwitchLocked(),
	}, nil
}

// SetUpdateSettings writes the add-on switch to the owner policy and the
// backend switch to the runtime settings, as their own pages do. A failure
// leaves both as they were.
func (h addonInstance) SetUpdateSettings(ctx context.Context, p hostops.UpdateSettingsPatch) (hostops.UpdateSettings, error) {
	none := hostops.UpdateSettings{}
	if p.AutoUpgradeBackends != nil && h.a.backendSwitchLocked() {
		return none, hostops.Refuse("autoUpgradeBackends is set by the deployment")
	}
	c := h.a.applicationConfig
	undo := func() error { return nil }
	if p.AutoUpgradeBackends != nil && h.a.ClusterSettingsPending() {
		return none, ErrClusterSettingsUnavailable
	}
	if p.AutoUpgradeBackends != nil && h.a.ClusterSettings() != nil {
		// A cluster-wide setting: stored once for every frontend.
		running, value := c.AutoUpgradeBackends, *p.AutoUpgradeBackends
		if _, err := h.a.UpdateClusterSettings(ctx, config.RuntimeSettings{AutoUpgradeBackends: &value}, nil, "addon host"); err != nil {
			return none, err
		}
		undo = func() error {
			_, err := h.a.UpdateClusterSettings(context.Background(), config.RuntimeSettings{AutoUpgradeBackends: &running}, nil, "addon host")
			return err
		}
	} else if p.AutoUpgradeBackends != nil {
		// An unreadable file must not be written over.
		settings, err := c.ReadPersistedSettings()
		if err != nil {
			return none, err
		}
		before, running := settings.AutoUpgradeBackends, c.AutoUpgradeBackends
		value := *p.AutoUpgradeBackends
		settings.AutoUpgradeBackends = &value
		if err := c.WritePersistedSettings(settings); err != nil {
			return none, err
		}
		c.AutoUpgradeBackends = value
		undo = func() error {
			c.AutoUpgradeBackends = running
			// An absent value and the running one mean the same at the next
			// start; writing it keeps the file explicit either way.
			if before == nil {
				before = &running
			}
			settings.AutoUpgradeBackends = before
			return c.WritePersistedSettings(settings)
		}
	}
	if p.AutoUpgradeAddons != nil {
		if err := h.setAddonUpgrades(ctx, *p.AutoUpgradeAddons); err != nil {
			return none, errors.Join(err, undo())
		}
	}
	return h.UpdateSettings(ctx)
}

func (h addonInstance) setAddonUpgrades(ctx context.Context, value bool) error {
	store := h.a.addonHostSettings
	if store == nil {
		return errors.New("the add-on owner policy is not open")
	}
	var err error
	// Another writer can move the revision between the read and the write.
	for range 3 {
		var s hostsettings.Snapshot
		if s, err = store.Snapshot(ctx); err != nil {
			return err
		}
		_, err = store.Update(ctx, hostsettings.Patch{AutoUpgradeAddons: &value}, s.Revision, uuid.NewString())
		if !errors.Is(err, hostsettings.ErrConflict) {
			return err
		}
	}
	return err
}

// registerAddonInstanceOps registers the system, model, backend, update
// setting, branding, setup, user limit and resource registration operations.
func (a *Application) registerAddonInstanceOps(b *hostops.Broker) error {
	var audit hostops.InstanceAudit
	if g := a.addonGrants; g != nil && g.audit != nil {
		audit = func(op, addonID, target, operationID, outcome string) error {
			events := map[string]string{
				hostops.OpModelsInstall: hostgrants.AuditModelInstall, hostops.OpBackendsInstall: hostgrants.AuditBackendInstall,
				hostops.OpBackendsUpgrade: hostgrants.AuditBackendUpgrade, hostops.OpUpdateSettingsSet: hostgrants.AuditUpdateSettings,
				hostops.OpBrandingSet: hostgrants.AuditBrandingSet, hostops.OpBrandingClear: hostgrants.AuditBrandingClear,
				hostops.OpUsersLimitSet: hostgrants.AuditUserLimitSet, hostops.OpUsersLimitClear: hostgrants.AuditUserLimitClear,
				hostops.OpSetupComplete: hostgrants.AuditSetupComplete, hostops.OpSetupReopen: hostgrants.AuditSetupReopen,
				hostops.OpResourcesRegister: hostgrants.AuditResourceRegister, hostops.OpResourcesRelease: hostgrants.AuditResourceRelease,
			}
			// No By: a System operation is recorded with a zero actor.
			return g.audit.Append(hostgrants.AuditEntry{Event: events[op], AddonID: addonID, Ops: []string{op}, Target: target, OperationID: operationID, Reason: outcome})
		}
	}
	host := addonInstance{a}
	jobs := hostops.NewInstanceJobs()
	var branding hostops.BrandingStore
	if a.addonBranding != nil {
		branding = a.addonBranding
	}
	var setup hostops.SetupStore
	if a.addonSetup != nil {
		setup = a.addonSetup
	}
	var userLimit hostops.UserLimitStore
	if a.addonUserLimit != nil {
		userLimit = a.addonUserLimit
	}
	return errors.Join(
		hostops.RegisterSystemInfo(b, host),
		hostops.RegisterModels(b, host, audit, jobs),
		hostops.RegisterBackends(b, host, audit, jobs),
		hostops.RegisterUpdateSettings(b, host, audit),
		hostops.RegisterBranding(b, branding, audit),
		hostops.RegisterSetup(b, setup, audit),
		hostops.RegisterUserLimit(b, userLimit, audit),
		hostops.RegisterResources(b, &hostops.ResourceHost{Registry: addonResourceRegistry{a}, Audit: audit}),
	)
}
