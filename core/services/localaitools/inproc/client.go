// Package inproc provides an in-process LocalAIClient that calls LocalAI
// services directly. Used by the chat handler when a chat session opts into
// the LocalAI Assistant modality, avoiding an HTTP loopback to the same
// process and the synthetic admin-credential dance that would entail.
package inproc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/pkg/enginesettings"
	"github.com/mudler/LocalAI/pkg/enginesettings/builtin"
	"gorm.io/gorm"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/gallery/importers"
	"github.com/mudler/LocalAI/core/gallery/remotemodel"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/backendupdates"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	localaitools "github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/core/services/modelupdates"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/nodes/prefixcache"
	"github.com/mudler/LocalAI/core/services/plugins"
	"github.com/mudler/LocalAI/core/services/previousversions"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/remotes"
	"github.com/mudler/LocalAI/core/services/routing/billing"
	"github.com/mudler/LocalAI/core/services/routing/corpus"
	"github.com/mudler/LocalAI/core/services/routing/pii"
	"github.com/mudler/LocalAI/core/services/routing/router"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/egress/audit"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/sharedfolders"
	"github.com/mudler/LocalAI/core/services/upgraderun"
	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/modelsearch"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/utils"
	"github.com/mudler/LocalAI/pkg/vram"
	"github.com/mudler/xlog"
	"gopkg.in/yaml.v3"
)

// Client implements localaitools.LocalAIClient by calling LocalAI services
// directly. It is intentionally a thin shim — distribution and persistence
// concerns are handled by the underlying services (GalleryService is already
// distributed-aware, ModelConfigLoader manages on-disk YAML, etc.), so this
// layer just translates between MCP DTOs and service signatures.
type Client struct {
	AppConfig    *config.ApplicationConfig
	SystemState  *system.SystemState
	ConfigLoader *config.ModelConfigLoader
	ModelLoader  *model.ModelLoader
	// Chains resolves a failover chain named to LoadModel; nil without failover.
	Chains       *failover.Manager
	Gallery      *galleryop.GalleryService
	NodeRegistry *nodes.NodeRegistry
	// WorkerHistory reads the history of this machine in single mode.
	WorkerHistory func() *hosthistory.Service
	// LoadStopper stops the remote work of a cancelled load. It is the same
	// stopper the HTTP endpoint uses, so both paths stop work the same way.
	LoadStopper nodes.LoadAttemptStopper
	// BackendLibrary backs install_library_backend. nil when the add-on
	// library is off; the tool then reports it is not enabled.
	BackendLibrary LibraryBackendInstaller
	// UpdatesChecker returns the backend update checker, or nil when there is
	// none. It is read at each call because the checker starts after the
	// client is built.
	UpdatesChecker func() BackendUpdatesSource
	// ModelUpdatesService and ModelUpgrader return the model update check and the
	// runner of model upgrades, or nil when no model gallery is configured.
	// They are read at each call: both start after the client is built.
	ModelUpdatesService func() *modelupdates.Service
	ModelUpgrader       func() *modelupdates.Upgrader
	// PreviousVersions returns the service of the kept versions. Read at each
	// call.
	PreviousVersions func() *previousversions.Service
	// UpgradeRunService returns the service of the upgrade runs, or nil when the
	// server keeps none. Read at each call: it starts after the client.
	UpgradeRunService func() *upgraderun.Service
	// BackendUpgradeGuard returns the early refusal of a backend upgrade that
	// the REST routes use (not installed, no update), or nil for none. Read at
	// each call: the update checker starts after the client.
	BackendUpgradeGuard func() *backendupdates.UpgradeGuard
	// MemorySettings stores and applies memory settings like POST
	// /api/settings does: to the cluster store in distributed mode, to
	// runtime_settings.json otherwise. nil makes set_model_memory_policy
	// report it unavailable.
	MemorySettings func(ctx context.Context, patch config.RuntimeSettings, by string) error
	// RuntimeSettings stores and applies other runtime settings the same
	// way: the cluster-wide ones to the cluster store in distributed mode,
	// the rest to runtime_settings.json. nil: the tools write the file and
	// the config of this process themselves.
	RuntimeSettings func(ctx context.Context, patch config.RuntimeSettings, by string) error

	// FallbackUser is the identity of a call whose context carries no user
	// (see localaitools.WithUser), and only when SingleUser is set. With
	// authentication on there is no such identity: a call without a user
	// fails, it never runs as the local administrator. StatsRecorder and
	// FallbackUser are optional — they back the get_usage_stats tool. nil
	// StatsRecorder makes the tool return an "unavailable" error, which
	// keeps the assistant responsive on deployments that ran with
	// --disable-stats or where startup wired the inproc client before stats
	// were ready.
	StatsRecorder *billing.Recorder
	FallbackUser  *auth.User
	// SingleUser is true when authentication is off, so nobody is logged in
	// and every call is the one local user (FallbackUser). It is set by the
	// application from its configuration, never inferred. The zero value is
	// the safe one: no fallback.
	SingleUser bool

	// PIIRedactor and PIIEvents back the list_pii_patterns,
	// get_pii_events, and test_pii_redaction tools. nil values cause
	// the tools to return a "filter disabled" error.
	PIIRedactor *pii.Redactor
	PIIEvents   pii.EventStore

	// RouterDecisions backs the get_router_decisions tool. nil makes
	// the tool return an empty list — same shape the REST endpoint
	// returns when stats are disabled.
	RouterDecisions router.DecisionStore

	// PromptCache backs get_prompt_cache and clear_prompt_cache. nil makes
	// them report a cache that is off.
	PromptCache PromptCacheSource

	// Reclaim backs storage_status and reclaim_storage. nil makes them fail
	// with a clear error.
	Reclaim reclaim.Reclaimer

	// NodeStorage backs the storage tools of worker nodes; nil outside
	// distributed mode.
	NodeStorage *nodes.WorkerStorage

	// RouterCorpus + the two factories back the corpus tools
	// (seed_router_corpus / get_router_corpus_stats /
	// clear_router_corpus). nil RouterCorpus makes them return an
	// "unavailable" error. The factories mirror the middleware's
	// ClassifierDeps so the tools and the request path resolve models
	// and store namespaces identically.
	RouterCorpus              *corpus.Manager
	RouterEmbedder            func(modelName string) backend.Embedder
	RouterEmbedderFingerprint func(modelName string) (string, error)
	RouterVectorStore         func(storeName string) backend.VectorStore

	// Failover backs list_failover_chains / pin_failover_target /
	// unpin_failover_target. nil makes the tools report "failover is not
	// running" — the same as a deployment with no failover chains
	// configured.
	Failover *failover.Manager

	// CarrierWeights backs get_carrier_weights and set_carrier_weights. nil on a
	// frontend that is not distributed, where the tools report distributed=false.
	// *cluster.SettingsStore is one.
	CarrierWeights CarrierWeightsStore

	// P2P backs the P2P tools. nil makes them report that P2P is not
	// available.
	P2P p2papi.Service

	// Federation backs list_federation and manage_federation_group. nil
	// makes them report that federation is not available.
	Federation remotes.Federation
	// P2PSplit backs the model-split worker tools. nil makes them report
	// that P2P is not available.
	P2PSplit p2papi.SplitService
	// SplitDetacher detaches the split workers of a node whose split server
	// declaration was cleared. nil leaves it to the next reload.
	SplitDetacher interface {
		DetachSplitWorkers(ctx context.Context, nodeID string) (int, error)
	}

	// SharedFolders backs the shared folder tools. It is read at each call,
	// because the chats start after the assistant; nil or a nil service makes
	// the tools report that the chats are off.
	SharedFolders func() *sharedfolders.Service
	// AuthDB returns the account database, or nil when authentication is off.
	// It backs the user add-on access tools. AddonMetas names the installed
	// add-ons for them, read as the acting administrator.
	AuthDB     func() *gorm.DB
	AddonMetas auth.ListAddonMetas
	// SaveUserAddons saves a user's add-ons and takes the removed ones away,
	// as the REST route does. Nil only saves.
	SaveUserAddons auth.SaveAddonAccess
	// Chats backs the built-in chat tools (list_chat_tools,
	// list_host_exec_events). It is read at each call, like SharedFolders.
	Chats func() *studio.Service

	// Transport answers the client tools' requests in memory, as the acting
	// user. It is read at each call, because the chats start after the
	// assistant. Nil, or a nil transport, makes the client tools report that
	// inference is unavailable.
	Transport func() *provider.Transport
	// Models chooses the model of a client tool when the caller names none.
	// Nil: the first installed model with the use case.
	Models localaitools.ModelChooser
	// VisionModel chooses the model of describe_image when the caller names
	// none; guess is true for a model that may not take images. Nil: the first
	// installed model that can look at images.
	VisionModel func(ctx context.Context) (model string, guess bool)
	// Files reads the input files of the client tools and stores their
	// results. Nil: the home folder of the acting user in the chats' workspace.
	Files localaitools.FileStore

	// Plugins returns the service of the plugins in the Claude Code plugin
	// format, or nil when it is off. Read at each call: it starts after the
	// assistant.
	Plugins func() *plugins.Service
	// PluginJobs shows a queued plugin install in /api/operations. Nil
	// leaves it out of that list; get_job_status still reads it.
	PluginJobs func(pluginID, jobID string)
	// GalleryJobs shows a queued model or backend operation in
	// /api/operations. Nil leaves it out of the list.
	GalleryJobs func(element, jobID string, backend bool)

	// ModelSearch is the search host: the shared Searcher with the add-on
	// sources and the enabled set of each person. It is read at each call,
	// because the add-on gateway starts after the assistant. Nil: the shared
	// Searcher with the built-in source only.
	ModelSearch func() *modelsearch.Host

	// ModelRevisionLifecycle returns what applies a config change to a model
	// that runs, the same as for the REST routes. In a cluster it publishes the
	// new config revision to the node registry: without that the router rejects
	// every request for the model, because this process already serves the new
	// config. Read at each call: the cluster starts after the assistant. Nil
	// changes the config only.
	ModelRevisionLifecycle func() modeladmin.ModelRevisionLifecycle

	modelAdmin *modeladmin.ConfigService
}

// New builds a Client wired to the given services. All fields are required
// except ModelLoader (used only for SystemInfo's loaded-models report and
// best-effort ShutdownModel calls during config edits) and the stats
// fields (StatsRecorder, FallbackUser) which gate get_usage_stats.
func New(appConfig *config.ApplicationConfig, systemState *system.SystemState, cl *config.ModelConfigLoader, ml *model.ModelLoader, gs *galleryop.GalleryService, registries ...*nodes.NodeRegistry) *Client {
	var registry *nodes.NodeRegistry
	if len(registries) > 0 {
		registry = registries[0]
	}
	return &Client{
		AppConfig:    appConfig,
		SystemState:  systemState,
		ConfigLoader: cl,
		ModelLoader:  ml,
		Gallery:      gs,
		NodeRegistry: registry,
		modelAdmin:   modeladmin.NewConfigService(cl, appConfig),
	}
}

// modelConfigs returns the service that changes model configs, with the current
// lifecycle.
func (c *Client) modelConfigs() *modeladmin.ConfigService {
	if c.ModelRevisionLifecycle == nil {
		return c.modelAdmin
	}
	return modeladmin.NewConfigService(c.ConfigLoader, c.AppConfig, c.ModelRevisionLifecycle())
}

// broadcastModelChange tells the other frontends to read the config of a model
// again. It does nothing on a single machine.
func (c *Client) broadcastModelChange(name, revision string) {
	if c.Gallery != nil {
		c.Gallery.BroadcastModelsChangedRevision(name, "install", revision)
	}
}

// Compile-time assertion that *Client satisfies localaitools.LocalAIClient.
var _ localaitools.LocalAIClient = (*Client)(nil)

// ---- Models / gallery (read) ----

// SearchModels uses the process-wide search host, the one behind
// GET /api/models/search, so both share one cache and one set of sources. With
// no providers named it searches the enabled set of the acting user, so a
// source that an add-on provides reaches the assistant with no change here.
// What a source returns is data from outside: the tool wraps it as untrusted.
func (c *Client) SearchModels(ctx context.Context, req localaitools.ModelSearchRequest) (*localaitools.ModelSearchResponse, error) {
	h := c.searchHost()
	user := ""
	if u := c.actingUser(ctx); u != nil {
		user = u.ID
	}
	names := modelsearch.ParseNames(req.Providers)
	visible := h.Visible(ctx, user)
	for _, n := range names {
		if !slices.Contains(visible, n) {
			return nil, fmt.Errorf("unknown provider %q; available: %s", n, strings.Join(visible, ", "))
		}
	}
	resp := h.Search(ctx, user, modelsearch.Query{Text: req.Query, Limit: req.Limit, Format: req.Format, Sort: req.Sort}, names)
	remotemodel.EnrichSearch(&resp, c.installedIndex())
	return &resp, nil
}

func (c *Client) searchHost() *modelsearch.Host {
	if c.ModelSearch != nil {
		if h := c.ModelSearch(); h != nil {
			return h
		}
	}
	return modelsearch.NewHost(modelsearch.Shared(), nil, nil)
}

func (c *Client) installedIndex() *remotemodel.InstalledIndex {
	if c.ConfigLoader == nil {
		return remotemodel.NewInstalledIndex(nil)
	}
	return remotemodel.NewInstalledIndex(c.ConfigLoader.GetAllModelsConfigs())
}

// InspectRemoteModel uses the process-wide Inspector, the one behind
// GET /api/models/remote/files and /estimate, so both share one cache and
// one upstream budget.
func (c *Client) InspectRemoteModel(ctx context.Context, req localaitools.RemoteModelRequest) (*localaitools.RemoteModelInfo, error) {
	in := remotemodel.Shared()
	files, err := in.Files(ctx, req.URI)
	if err != nil {
		return nil, err
	}
	info := &localaitools.RemoteModelInfo{RepoFiles: remotemodel.PreviewFiles(files, c.installedIndex(), "")}
	if req.Estimate || req.File != "" {
		contexts := []uint32{config.DefaultEstimateContextSize}
		if strings.TrimSpace(req.Contexts) != "" {
			contexts = contexts[:0]
			for _, f := range strings.Split(req.Contexts, ",") {
				n, err := strconv.ParseUint(strings.TrimSpace(f), 10, 32)
				if err != nil || n < 128 || n > 4<<20 || len(contexts) >= 8 {
					return nil, fmt.Errorf("contexts must be at most 8 comma separated sizes between 128 and 4194304")
				}
				contexts = append(contexts, uint32(n))
			}
		}
		est, err := in.Estimate(ctx, req.URI, req.File, contexts)
		if err != nil {
			return nil, err
		}
		info.Estimate = est
	}
	return info, nil
}

func (c *Client) GallerySearch(_ context.Context, q localaitools.GallerySearchQuery) ([]gallery.Metadata, error) {
	galleries := c.AppConfig.Galleries
	if q.Gallery != "" {
		galleries = filterGalleries(galleries, q.Gallery)
	}
	models, _, err := gallery.AvailableGalleryModels(galleries, c.SystemState)
	if err != nil {
		return nil, fmt.Errorf("list gallery models: %w", err)
	}

	if q.Query != "" {
		models = models.Search(q.Query)
	}
	if q.Tag != "" {
		models = models.FilterByTag(q.Tag)
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}

	// Surface gallery.Metadata directly — same wire shape as gallery.AvailableGalleryModels
	// returns and the same shape REST /models/available emits, so REST and MCP stay aligned.
	out := make([]gallery.Metadata, 0, min(len(models), limit))
	for i, m := range models {
		if i >= limit {
			break
		}
		out = append(out, m.Metadata)
	}
	return out, nil
}

func (c *Client) ListInstalledModels(_ context.Context, capability localaitools.Capability) ([]localaitools.InstalledModel, error) {
	wantFlag, hasFlag := capabilityToFlag(capability)
	configs := c.ConfigLoader.GetModelConfigsByFilter(func(_ string, m *config.ModelConfig) bool {
		if !hasFlag {
			return true
		}
		return m.HasUsecases(wantFlag)
	})

	out := make([]localaitools.InstalledModel, 0, len(configs))
	for _, m := range configs {
		out = append(out, localaitools.InstalledModel{
			Name:         m.Name,
			Backend:      m.Backend,
			Capabilities: capabilityFlagsOf(&m),
		})
	}
	return out, nil
}

func (c *Client) ListGalleries(_ context.Context) ([]config.Gallery, error) {
	// AppConfig.Galleries is already []config.Gallery; the JSON shape
	// matches what REST /models/galleries emits.
	return c.AppConfig.Galleries, nil
}

func (c *Client) GetJobStatus(_ context.Context, jobID string) (*localaitools.JobStatus, error) {
	if jobID == "" {
		return nil, errors.New("job id is required")
	}
	st := c.Gallery.GetStatus(jobID)
	if st == nil {
		return nil, nil
	}
	out := &localaitools.JobStatus{
		ID:                 jobID,
		Processed:          st.Processed,
		Cancelled:          st.Cancelled,
		Progress:           st.Progress,
		TotalFileSize:      st.TotalFileSize,
		DownloadedFileSize: st.DownloadedFileSize,
		Message:            st.Message,
	}
	if st.Error != nil {
		out.ErrorMessage = st.Error.Error()
	}
	return out, nil
}

func (c *Client) GetModelConfig(ctx context.Context, name string) (*localaitools.ModelConfigView, error) {
	view, err := c.modelAdmin.GetConfig(ctx, name)
	if err != nil {
		return nil, err
	}
	return &localaitools.ModelConfigView{Name: view.Name, YAML: view.YAML, JSON: view.JSON}, nil
}

// ---- Models / gallery (write) ----

func (c *Client) InstallModel(ctx context.Context, req localaitools.InstallModelRequest) (string, error) {
	if req.ModelName == "" {
		return "", errors.New("model_name is required")
	}
	id, err := uuid.NewUUID()
	if err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	galleries := c.AppConfig.Galleries
	if req.GalleryName != "" {
		galleries = filterGalleries(galleries, req.GalleryName)
	}
	op := galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
		ID:                 id.String(),
		GalleryElementName: req.ModelName,
		Req: gallery.GalleryModel{
			Metadata: gallery.Metadata{Name: req.ModelName},
		},
		Variant:          req.Variant,
		Galleries:        galleries,
		BackendGalleries: c.AppConfig.BackendGalleries,
	}
	if err := c.queueModelOp(ctx, op); err != nil {
		return "", err
	}
	return id.String(), nil
}

func (c *Client) ImportModelURI(ctx context.Context, req localaitools.ImportModelURIRequest) (*localaitools.ImportModelURIResponse, error) {
	if req.URI == "" {
		return nil, errors.New("uri is required")
	}
	// Build the preferences JSON expected by importers.DiscoverModelConfig.
	// Today only `backend` is meaningful; future fields can be added without
	// changing the MCP DTO.
	var prefs json.RawMessage
	if req.BackendPreference != "" || req.Quantization != "" {
		pm := map[string]string{}
		if req.BackendPreference != "" {
			pm["backend"] = req.BackendPreference
		}
		if req.Quantization != "" {
			pm["quantizations"] = req.Quantization
		}
		raw, err := json.Marshal(pm)
		if err != nil {
			return nil, fmt.Errorf("marshal preferences: %w", err)
		}
		prefs = raw
	}

	modelConfig, err := importers.DiscoverModelConfig(req.URI, prefs)
	if err != nil {
		var amb *importers.AmbiguousImportError
		if errors.As(err, &amb) {
			candidates := amb.Candidates
			if candidates == nil {
				candidates = []string{}
			}
			return &localaitools.ImportModelURIResponse{
				AmbiguousBackend:  true,
				Modality:          amb.Modality,
				BackendCandidates: candidates,
				Hint:              "call import_model_uri again with backend_preference set to one of backend_candidates",
			}, nil
		}
		if errors.Is(err, importers.ErrAmbiguousImport) {
			return &localaitools.ImportModelURIResponse{
				AmbiguousBackend:  true,
				BackendCandidates: []string{},
				Hint:              "call import_model_uri again with backend_preference set",
			}, nil
		}
		return nil, fmt.Errorf("discover model config: %w", err)
	}

	id, err := uuid.NewUUID()
	if err != nil {
		return nil, fmt.Errorf("generate job id: %w", err)
	}
	galleryID := req.URI
	if modelConfig.Name != "" {
		galleryID = modelConfig.Name
	}
	overrides := req.Overrides
	if overrides == nil {
		overrides = map[string]any{}
	}
	op := galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
		Req:                gallery.GalleryModel{Overrides: overrides},
		ID:                 id.String(),
		GalleryElementName: galleryID,
		GalleryElement:     &modelConfig,
		BackendGalleries:   c.AppConfig.BackendGalleries,
	}
	if err := c.queueModelOp(ctx, op); err != nil {
		return nil, err
	}
	return &localaitools.ImportModelURIResponse{
		JobID:               id.String(),
		DiscoveredModelName: modelConfig.Name,
	}, nil
}

// ListModelFiles reads the models directory. The same code serves GET
// /api/models/files.
func (c *Client) ListModelFiles(ctx context.Context, req localaitools.ListModelFilesRequest) (*localaitools.ListModelFilesResponse, error) {
	if c.SystemState == nil {
		return nil, errors.New("system state not available")
	}
	res, err := modeladmin.ListModelFiles(ctx, c.SystemState.Model.ModelsPath, modeladmin.ModelFileListRequest{
		Folder: req.Folder, Extension: req.Extension, Name: req.Name, LoRA: modeladmin.LoRAStatus(req.LoRA), Offset: req.Offset, Limit: req.Limit,
	})
	if err != nil {
		return nil, err
	}
	out := &localaitools.ListModelFilesResponse{Folder: res.Folder, Truncated: res.Truncated, NextOffset: res.NextOffset, Files: make([]localaitools.ModelFile, 0, len(res.Files))}
	for _, f := range res.Files {
		out.Files = append(out.Files, localaitools.ModelFile{Path: f.Path, Bytes: f.Bytes, LoRA: string(f.LoRA)})
	}
	return out, nil
}

// InstallModelFile downloads one weight file into the models directory. The
// same code serves POST /api/models/files.
func (c *Client) InstallModelFile(ctx context.Context, req localaitools.InstallModelFileRequest) (*localaitools.InstallModelFileResponse, error) {
	if c.SystemState == nil {
		return nil, errors.New("system state not available")
	}
	res, err := modeladmin.InstallModelFile(ctx, c.SystemState.Model.ModelsPath, modeladmin.ModelFileRequest{
		URI: req.URI, Path: req.Path, SHA256: req.SHA256, MaxBytes: req.MaxBytes, Overwrite: req.Overwrite,
	}, modeladmin.ModelFileFetcher{})
	if err != nil {
		return nil, err
	}
	return &localaitools.InstallModelFileResponse{Path: res.Path, Bytes: res.Bytes, SHA256: res.SHA256}, nil
}

func (c *Client) DeleteModel(ctx context.Context, name string) error {
	if name == "" {
		return errors.New("name is required")
	}
	op := galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
		ID:                 uuid.NewString(),
		Delete:             true,
		GalleryElementName: name,
	}
	if err := c.queueModelOp(ctx, op); err != nil {
		return err
	}
	c.ConfigLoader.RemoveModelConfig(name)
	return nil
}

func (c *Client) EditModelConfig(ctx context.Context, name string, patch map[string]any) error {
	res, err := c.modelConfigs().PatchConfig(ctx, name, patch)
	if err != nil {
		return err
	}
	c.broadcastModelChange(name, res.ConfigRevision)
	return nil
}

func (c *Client) ReloadModels(_ context.Context) error {
	if c.SystemState == nil {
		return errors.New("system state not available")
	}
	return c.ConfigLoader.LoadModelConfigsFromPath(c.SystemState.Model.ModelsPath)
}

func (c *Client) LoadModel(ctx context.Context, model string) ([]string, error) {
	if c.ConfigLoader == nil || c.ModelLoader == nil {
		return nil, errors.New("model loader not available")
	}
	// Reuse the same preload path the REST /backend/load endpoint uses, so a
	// pipeline model loads all its sub-models and the behaviour stays identical
	// across the in-process and HTTP clients.
	return backend.PreloadModelByName(ctx, c.ConfigLoader, c.ModelLoader, c.AppConfig, c.Chains, model)
}

// ---- Model aliases ----

// SetAlias is swap-first to match the httpapi client: PatchConfig swaps an
// existing alias's target (validating it and preserving other fields) and
// returns ErrNotFound when the config doesn't exist yet, which is the signal
// to create it. createAlias mirrors the create path of ImportModelEndpoint.
func (c *Client) SetAlias(ctx context.Context, name, target string) error {
	if name == "" {
		return errors.New("name is required")
	}
	if target == "" {
		return errors.New("target is required")
	}
	res, err := c.modelConfigs().PatchConfig(ctx, name, map[string]any{"alias": target})
	if err == nil {
		c.broadcastModelChange(name, res.ConfigRevision)
		return nil
	}
	if !errors.Is(err, modeladmin.ErrNotFound) {
		return err
	}
	return c.createAlias(name, target)
}

// createAlias writes a fresh `{name, alias}` config to disk and reloads,
// mirroring localai.ImportModelEndpoint's create path: validate, validate the
// alias target, verify the path is trusted, write, reload, best-effort preload.
func (c *Client) createAlias(name, target string) error {
	if c.SystemState == nil {
		return errors.New("system state not available")
	}
	cfg := config.ModelConfig{Name: name, Alias: target}
	if valid, vErr := cfg.Validate(); !valid {
		if vErr != nil {
			return vErr
		}
		return errors.New("invalid alias configuration")
	}
	if err := c.ConfigLoader.ValidateAliasTarget(&cfg); err != nil {
		return err
	}
	modelsPath := c.SystemState.Model.ModelsPath
	if err := utils.VerifyPath(name+".yaml", modelsPath); err != nil {
		return fmt.Errorf("model path not trusted: %w", err)
	}
	// Marshal only the user-provided fields (not the full struct with Go
	// zero values), matching what the import endpoint persists for an alias.
	yamlData, err := yaml.Marshal(map[string]any{"name": name, "alias": target})
	if err != nil {
		return fmt.Errorf("marshal alias config: %w", err)
	}
	// 0600: the LocalAI process is the sole reader/writer of model configs,
	// and a tighter mode keeps the gosec G306 scan clean for this new write.
	if err := os.WriteFile(filepath.Join(modelsPath, name+".yaml"), yamlData, 0600); err != nil {
		return fmt.Errorf("write alias config: %w", err)
	}
	if err := c.ConfigLoader.LoadModelConfigsFromPath(modelsPath, c.AppConfig.ToConfigLoaderOptions()...); err != nil {
		return fmt.Errorf("reload configs: %w", err)
	}
	// Preload is best-effort - a failure here doesn't undo the create.
	_ = c.ConfigLoader.Preload(modelsPath)
	return nil
}

func (c *Client) ListAliases(_ context.Context) ([]localaitools.AliasInfo, error) {
	// Mirror localai.ListAliasesEndpoint: every config whose Alias is set.
	out := []localaitools.AliasInfo{}
	for _, cfg := range c.ConfigLoader.GetAllModelsConfigs() {
		if cfg.IsAlias() {
			out = append(out, localaitools.AliasInfo{Name: cfg.Name, Target: cfg.Alias})
		}
	}
	return out, nil
}

// ---- Backends ----

func (c *Client) ListBackends(_ context.Context) ([]localaitools.Backend, error) {
	systemBackends, err := c.Gallery.ListBackends()
	if err != nil {
		return nil, fmt.Errorf("list backends: %w", err)
	}
	out := make([]localaitools.Backend, 0, len(systemBackends))
	for name := range systemBackends {
		out = append(out, localaitools.Backend{Name: name, Installed: true})
	}
	return out, nil
}

func (c *Client) ListKnownBackends(_ context.Context) ([]schema.KnownBackend, error) {
	available, _, err := gallery.AvailableBackends(c.AppConfig.BackendGalleries, c.SystemState)
	if err != nil {
		return nil, fmt.Errorf("list known backends: %w", err)
	}
	// Match the wire shape of REST /backends/known so the tool output is
	// identical regardless of which client served it.
	out := make([]schema.KnownBackend, 0, len(available))
	for _, b := range available {
		out = append(out, schema.KnownBackend{
			Name:        b.GetName(),
			Description: b.GetDescription(),
			Installed:   b.GetInstalled(),
		})
	}
	return out, nil
}

func (c *Client) InstallBackend(ctx context.Context, req localaitools.InstallBackendRequest) (string, error) {
	if req.BackendName == "" {
		return "", errors.New("backend_name is required")
	}
	req.BackendName = model.ResolveBrandName(req.BackendName)
	if c.AppConfig.DisableBackendInstall {
		return "", fmt.Errorf("%w: %s", gallery.ErrBackendInstallDisabled, req.BackendName)
	}
	id, err := uuid.NewUUID()
	if err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	galleries := c.AppConfig.BackendGalleries
	if req.GalleryName != "" {
		galleries = filterGalleries(galleries, req.GalleryName)
	}
	op := galleryop.ManagementOp[gallery.GalleryBackend, any]{
		ID:                 id.String(),
		GalleryElementName: req.BackendName,
		Galleries:          galleries,
	}
	if err := c.queueBackendOp(ctx, op); err != nil {
		return "", err
	}
	return id.String(), nil
}

// LibraryBackendInstaller installs a backend from a library entry. It is the
// installer the REST route uses, so both paths share one code path.
type LibraryBackendInstaller interface {
	Install(ctx context.Context, sourceID, backend, version string) error
	Updates(ctx context.Context) ([]localaitools.BackendLibraryUpdate, error)
}

func (c *Client) ListBackendLibraryUpdates(ctx context.Context) ([]localaitools.BackendLibraryUpdate, error) {
	if c.BackendLibrary == nil {
		return nil, errors.New("the backend library is not enabled on this instance")
	}
	return c.BackendLibrary.Updates(ctx)
}

// BackendUpdatesSource is the checker that serves the update read model. It is
// the one the REST routes use.
type BackendUpdatesSource interface {
	UpdatesSnapshot(ctx context.Context) backendupdates.Snapshot
	CheckNow(ctx context.Context) backendupdates.Snapshot
}

// updatesSource returns the checker, or a nil-safe disabled answer when the
// instance has none (installs off, no backend gallery).
func (c *Client) updatesSource() BackendUpdatesSource {
	if c.UpdatesChecker == nil {
		return nil
	}
	return c.UpdatesChecker()
}

func (c *Client) BackendUpdates(ctx context.Context) (*backendupdates.Snapshot, error) {
	src := c.updatesSource()
	if src == nil {
		return nil, errBackendUpdatesOff
	}
	snap := src.UpdatesSnapshot(ctx)
	return &snap, nil
}

func (c *Client) CheckBackendUpdates(ctx context.Context) (*backendupdates.Snapshot, error) {
	src := c.updatesSource()
	if src == nil {
		return nil, errBackendUpdatesOff
	}
	snap := src.CheckNow(ctx)
	return &snap, nil
}

var errBackendUpdatesOff = errors.New("backend updates are not checked on this instance")

func (c *Client) InstallLibraryBackend(ctx context.Context, req localaitools.InstallLibraryBackendRequest) (*localaitools.InstallLibraryBackendResult, error) {
	if req.SourceID == "" || req.Name == "" || req.Version == "" {
		return nil, errors.New("source_id, name and version are required")
	}
	if c.BackendLibrary == nil {
		return nil, errors.New("the backend library is not enabled on this instance")
	}
	if c.AppConfig.DisableBackendInstall {
		return nil, fmt.Errorf("%w: %s", gallery.ErrBackendInstallDisabled, req.Name)
	}
	// No install beside an upgrade run, as POST /backends/library/install.
	if err := c.refuseIfRunActive(); err != nil {
		return nil, err
	}
	if err := c.BackendLibrary.Install(galleryop.WithOrigin(ctx, c.origin(ctx)), req.SourceID, req.Name, req.Version); err != nil {
		return nil, err
	}
	return &localaitools.InstallLibraryBackendResult{Status: "installed", Name: req.Name, SourceID: req.SourceID}, nil
}

func (c *Client) UpgradeBackend(ctx context.Context, name string) (string, error) {
	name = model.ResolveBrandName(name)
	if name == "" {
		return "", errors.New("name is required")
	}
	if c.AppConfig.DisableBackendInstall {
		return "", fmt.Errorf("%w: %s", gallery.ErrBackendInstallDisabled, name)
	}
	// The same early refusal as the REST routes, before a run is admitted.
	if refusal := c.backendGuard().Check(ctx, name, "", ""); refusal != nil {
		return "", refusal
	}
	if jobID, handled, err := c.upgradeOneViaRun(ctx, upgraderun.KindGallery, name); handled {
		return jobID, err
	}
	id, err := uuid.NewUUID()
	if err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	op := galleryop.ManagementOp[gallery.GalleryBackend, any]{
		ID:                 id.String(),
		GalleryElementName: name,
		Galleries:          c.AppConfig.BackendGalleries,
		Upgrade:            true,
	}
	if err := c.queueBackendOp(ctx, op); err != nil {
		return "", err
	}
	return id.String(), nil
}

// ---- Model updates ----

var errModelUpgradesOff = errors.New("model upgrades are not available: no model gallery is configured")

func (c *Client) modelUpdates() *modelupdates.Service {
	if c.ModelUpdatesService == nil {
		return nil
	}
	return c.ModelUpdatesService()
}

func (c *Client) modelUpgrader() *modelupdates.Upgrader {
	if c.ModelUpgrader == nil {
		return nil
	}
	return c.ModelUpgrader()
}

func (c *Client) ModelUpdates(ctx context.Context) (*modelupdates.Snapshot, error) {
	svc := c.modelUpdates()
	if svc == nil {
		return nil, errModelUpgradesOff
	}
	snap := svc.Snapshot(ctx)
	return &snap, nil
}

func (c *Client) CheckModelUpdates(ctx context.Context) (*modelupdates.Snapshot, error) {
	svc := c.modelUpdates()
	if svc == nil {
		return nil, errModelUpgradesOff
	}
	snap := svc.CheckNow(ctx)
	return &snap, nil
}

// queueModelUpgrade refuses what the REST route refuses (the same
// modelupdates.CheckRequest) and queues the operation the same way.
func (c *Client) queueModelUpgrade(ctx context.Context, name string, opts galleryop.ModelUpgradeOptions) (string, error) {
	if name == "" {
		return "", errors.New("name is required")
	}
	up := c.modelUpgrader()
	if up == nil || c.Gallery == nil {
		return "", errModelUpgradesOff
	}
	if err := modelupdates.CheckRequest(up, c.modelUpdates(), modelupdates.Request{Name: name, Retry: opts.Retry, Choices: opts.Choices}); err != nil {
		return "", err
	}
	opts.Origin = c.origin(ctx)
	return c.Gallery.EnqueueModelUpgrade(name, opts)
}

func (c *Client) UpgradeModel(ctx context.Context, name string, configOnly bool, choices map[string]string) (string, error) {
	// An upgrade with options stays direct: a run makes no such choice. The
	// checks of the route run first, so a refusal reads as before.
	if name != "" && !configOnly && len(choices) == 0 && c.upgradeRuns() != nil {
		up := c.modelUpgrader()
		if up == nil || c.Gallery == nil {
			return "", errModelUpgradesOff
		}
		if err := modelupdates.CheckRequest(up, c.modelUpdates(), modelupdates.Request{Name: name}); err != nil {
			return "", err
		}
		if jobID, handled, err := c.upgradeOneViaRun(ctx, upgraderun.KindModel, name); handled {
			return jobID, err
		}
	}
	if err := c.refuseIfRunActive(); err != nil {
		return "", err
	}
	return c.queueModelUpgrade(ctx, name, galleryop.ModelUpgradeOptions{ConfigOnly: configOnly, Choices: choices})
}

func (c *Client) RetryModelUpgrade(ctx context.Context, name string) (string, error) {
	if err := c.refuseIfRunActive(); err != nil {
		return "", err
	}
	return c.queueModelUpgrade(ctx, name, galleryop.ModelUpgradeOptions{Retry: true})
}

func (c *Client) RemoveOldModelVersion(ctx context.Context, name string) (*localaitools.ModelRemoveOldResult, error) {
	if name == "" {
		return nil, errors.New("name is required")
	}
	up := c.modelUpgrader()
	if up == nil {
		return nil, errModelUpgradesOff
	}
	res, err := up.RemoveOldVersion(ctx, name)
	if err != nil {
		return nil, err
	}
	// Some files removed and some kept (shared): report both, as the REST
	// route does.
	return &localaitools.ModelRemoveOldResult{Name: name, Removed: res.Removed, Kept: res.Kept, Errors: res.Errors}, nil
}

func (c *Client) AdoptModel(ctx context.Context, name, galleryName, entry string) (*localaitools.ModelAdoptResult, error) {
	if name == "" {
		return nil, errors.New("name is required")
	}
	up := c.modelUpgrader()
	if up == nil {
		return nil, errModelUpgradesOff
	}
	res, err := up.Adopt(ctx, modelupdates.AdoptRequest{Name: name, Gallery: galleryName, Entry: entry})
	if err != nil {
		return nil, err
	}
	return &localaitools.ModelAdoptResult{Name: res.Name, Gallery: res.Gallery, Entry: res.Entry, FilesMatch: res.FilesMatch}, nil
}

func (c *Client) SetModelHold(ctx context.Context, name string, hold bool) (*localaitools.ModelHoldResult, error) {
	if name == "" {
		return nil, errors.New("name is required")
	}
	up := c.modelUpgrader()
	if up == nil {
		return nil, errModelUpgradesOff
	}
	if err := up.SetHold(ctx, name, hold); err != nil {
		return nil, err
	}
	return &localaitools.ModelHoldResult{Name: name, Hold: hold}, nil
}

// ---- Previous versions ----

func (c *Client) previousVersions() (*previousversions.Service, error) {
	if c.PreviousVersions == nil {
		return nil, errors.New("previous versions are not available on this server")
	}
	return c.PreviousVersions(), nil
}

func (c *Client) ListPreviousVersions(ctx context.Context) (*previousversions.List, error) {
	s, err := c.previousVersions()
	if err != nil {
		return nil, err
	}
	list := s.List(ctx)
	return &list, nil
}

func (c *Client) RollBack(ctx context.Context, kind, name string) (string, error) {
	s, err := c.previousVersions()
	if err != nil {
		return "", err
	}
	return s.RollBack(ctx, kind, name, c.origin(ctx))
}

func (c *Client) DeletePreviousVersion(ctx context.Context, kind, name string) error {
	s, err := c.previousVersions()
	if err != nil {
		return err
	}
	return s.Delete(ctx, kind, name)
}

func (c *Client) ReleaseBackendHold(ctx context.Context, name string) error {
	s, err := c.previousVersions()
	if err != nil {
		return err
	}
	return s.ReleaseBackendHold(ctx, name)
}

// ---- System ----

func (c *Client) SystemInfo(_ context.Context) (*localaitools.SystemInfo, error) {
	info := &localaitools.SystemInfo{
		Version:     internal.PrintableVersion(),
		Distributed: c.AppConfig != nil && c.AppConfig.Distributed.Enabled,
	}
	if c.SystemState != nil {
		info.BackendsPath = c.SystemState.Backend.BackendsPath
		info.ModelsPath = c.SystemState.Model.ModelsPath
	}
	if c.ModelLoader != nil {
		for _, m := range c.ModelLoader.ListLoadedModels() {
			info.LoadedModels = append(info.LoadedModels, m.ID)
		}
	}
	if c.Gallery != nil {
		if backends, err := c.Gallery.ListBackends(); err == nil {
			for name := range backends {
				info.InstalledBackends = append(info.InstalledBackends, name)
			}
		}
	}
	return info, nil
}

// ListNodes lists the nodes of the registry in the shape the HTTP client
// gives for GET /api/nodes, so that the assistant reads the same node IDs,
// status and drain (deadline, leaving replicas) in both modes. The live
// state of each route is filled by the HTTP endpoint only. Without a
// registry (single-process mode) the list is empty.
func (c *Client) GetWorkerHistory(ctx context.Context, q localaitools.WorkerHistoryQuery) (*localaitools.WorkerHistory, error) {
	if c.NodeRegistry == nil {
		if q.NodeID != "" {
			return nil, errors.New("node_id applies to distributed mode only; leave it empty for this machine")
		}
		if c.WorkerHistory == nil {
			return localaitools.NewWorkerHistory(hosthistory.Daily{}, nil), nil
		}
		daily, err := c.WorkerHistory().Daily(ctx, hosttelemetry.LocalID, q.Days)
		if err != nil {
			return nil, err
		}
		return localaitools.NewWorkerHistory(daily, nil), nil
	}
	history := c.NodeRegistry.History()
	if q.NodeID != "" {
		if _, err := c.NodeRegistry.Get(ctx, q.NodeID); err != nil {
			return nil, fmt.Errorf("node %q: %w", q.NodeID, err)
		}
		daily, err := history.Daily(ctx, q.NodeID, q.Days)
		if err != nil {
			return nil, err
		}
		return localaitools.NewWorkerHistory(daily, nil), nil
	}
	workers, err := c.NodeRegistry.HistoryWorkers(ctx)
	if err != nil {
		return nil, err
	}
	cluster, err := history.Cluster(ctx, workers, q.Days)
	if err != nil {
		return nil, err
	}
	return localaitools.NewWorkerHistory(cluster.Daily, cluster.Workers), nil
}

func (c *Client) ListNodes(ctx context.Context) ([]localaitools.Node, error) {
	if c.NodeRegistry == nil {
		return []localaitools.Node{}, nil
	}
	list, err := c.NodeRegistry.ListWithExtras(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.Node, 0, len(list))
	for _, n := range list {
		node := localaitools.Node{
			ID:              n.ID,
			Address:         n.Address,
			HTTPAddress:     n.HTTPAddress,
			Healthy:         n.Status == nodes.StatusHealthy,
			Route:           localaitools.NodeRoute(strings.Split(n.Attached, ","), n.PeerID),
			PeerID:          n.PeerID,
			SplitServer:     n.SplitServer,
			Status:          n.Status,
			LeavingReplicas: n.LeavingReplicas,
		}
		if n.DrainDeadline != nil {
			// encoding/json writes a time in this layout, so the HTTP client
			// reads the same string.
			node.DrainDeadline = n.DrainDeadline.Format(time.RFC3339Nano)
		}
		out = append(out, node)
	}
	return out, nil
}

func (c *Client) ListScheduling(ctx context.Context) ([]localaitools.ModelSchedulingConfig, error) {
	if c.NodeRegistry == nil {
		return []localaitools.ModelSchedulingConfig{}, nil
	}
	configs, err := c.NodeRegistry.ListModelSchedulings(ctx)
	if err != nil {
		return nil, err
	}
	return localaitools.SchedulingConfigsFromNodes(configs), nil
}

func (c *Client) GetScheduling(ctx context.Context, modelName string) (*localaitools.ModelSchedulingConfig, error) {
	if modelName == "" {
		return nil, errors.New("model_name is required")
	}
	if c.NodeRegistry == nil {
		return nil, errors.New("model scheduling is only available in distributed mode")
	}
	config, err := c.NodeRegistry.GetModelScheduling(ctx, modelName)
	if err != nil {
		return nil, err
	}
	if config == nil {
		return nil, nil
	}
	out := localaitools.SchedulingConfigFromNode(*config)
	return &out, nil
}

func (c *Client) SetScheduling(ctx context.Context, req localaitools.SetSchedulingRequest) (*localaitools.ModelSchedulingConfig, error) {
	if req.ModelName == "" {
		return nil, errors.New("model_name is required")
	}
	if c.NodeRegistry == nil {
		return nil, errors.New("model scheduling is only available in distributed mode")
	}

	existing, err := c.NodeRegistry.GetModelScheduling(ctx, req.ModelName)
	if err != nil {
		return nil, fmt.Errorf("load existing scheduling config: %w", err)
	}
	routePolicy := ""
	absThr := 0
	relThr := 0.0
	minMatch := 0.0
	var scorerWeights map[string]float64
	upgradeStrategy := ""
	if existing != nil {
		routePolicy = existing.RoutePolicy
		absThr = existing.BalanceAbsThreshold
		relThr = existing.BalanceRelThreshold
		minMatch = existing.MinPrefixMatch
		scorerWeights = existing.ScorerWeights
		upgradeStrategy = existing.UpgradeStrategy
	}
	if req.UpgradeStrategy != nil {
		upgradeStrategy = *req.UpgradeStrategy
	}
	if !nodes.ValidUpgradeStrategy(upgradeStrategy) {
		return nil, fmt.Errorf("upgrade_strategy must be %q or %q", nodes.UpgradeStrategyStopAndStart, nodes.UpgradeStrategyCanary)
	}
	if req.RoutePolicy != nil {
		routePolicy = *req.RoutePolicy
	}
	if req.BalanceAbsThreshold != nil {
		absThr = *req.BalanceAbsThreshold
	}
	if req.BalanceRelThreshold != nil {
		relThr = *req.BalanceRelThreshold
	}
	if req.MinPrefixMatch != nil {
		minMatch = *req.MinPrefixMatch
	}
	if req.SpreadAll && (req.MinReplicas != 0 || req.MaxReplicas != 0) {
		return nil, errors.New("spread_all and min_replicas/max_replicas are mutually exclusive")
	}
	if req.MinReplicas < 0 {
		return nil, errors.New("min_replicas must be >= 0")
	}
	if req.MaxReplicas < 0 {
		return nil, errors.New("max_replicas must be >= 0")
	}
	if req.MaxReplicas > 0 && req.MinReplicas > req.MaxReplicas {
		return nil, errors.New("min_replicas must be <= max_replicas")
	}
	if err := prefixcache.ValidateThresholds(routePolicy, absThr, relThr, minMatch); err != nil {
		return nil, err
	}

	// Same alias rules as POST /api/nodes/scheduling: a rule may be keyed by an
	// alias and then follows it, an alias that resolves to nothing is refused,
	// and a model already governed by another rule cannot take a second one.
	target, err := c.NodeRegistry.ValidateSchedulingTarget(ctx, req.ModelName)
	if err != nil {
		return nil, err
	}

	var selectorJSON string
	if len(req.NodeSelector) > 0 {
		b, err := json.Marshal(req.NodeSelector)
		if err != nil {
			return nil, fmt.Errorf("invalid node_selector: %w", err)
		}
		selectorJSON = string(b)
	}
	config := &nodes.ModelSchedulingConfig{
		ModelName:           req.ModelName,
		TargetModel:         target,
		NodeSelector:        selectorJSON,
		MinReplicas:         req.MinReplicas,
		MaxReplicas:         req.MaxReplicas,
		SpreadAll:           req.SpreadAll,
		RoutePolicy:         routePolicy,
		BalanceAbsThreshold: absThr,
		BalanceRelThreshold: relThr,
		MinPrefixMatch:      minMatch,
		ScorerWeights:       scorerWeights,
		UpgradeStrategy:     upgradeStrategy,
	}
	if err := c.NodeRegistry.SetModelScheduling(ctx, config); err != nil {
		return nil, err
	}
	out := localaitools.SchedulingConfigFromNode(*config)
	return &out, nil
}

func (c *Client) DeleteScheduling(ctx context.Context, modelName string) error {
	if modelName == "" {
		return errors.New("model_name is required")
	}
	if c.NodeRegistry == nil {
		return errors.New("model scheduling is only available in distributed mode")
	}
	return c.NodeRegistry.DeleteModelScheduling(ctx, modelName)
}

// DrainNode drains a node or resumes it, as POST /api/nodes/:id/drain and
// /resume do. The loads that run on the node are cancelled first; their stop
// is retried by the reconciler, since this client holds no command sender.
func (c *Client) DrainNode(ctx context.Context, req localaitools.DrainNodeRequest) (*localaitools.NodeDrain, error) {
	if req.NodeID == "" {
		return nil, errors.New("node_id is required")
	}
	if c.NodeRegistry == nil {
		return nil, errors.New("draining a node is only available in distributed mode")
	}
	out := &localaitools.NodeDrain{NodeID: req.NodeID}
	switch req.Action {
	case localaitools.DrainActionResume:
		if err := c.NodeRegistry.ResumeNode(ctx, req.NodeID); err != nil {
			return nil, err
		}
		out.Status = nodes.StatusHealthy
		return out, nil
	case localaitools.DrainActionDrain:
	default:
		return nil, errors.New("action must be drain or resume")
	}
	timeout, err := nodes.ParseDrainTimeout(req.Timeout)
	if err != nil {
		return nil, err
	}
	opts := nodes.DrainOptions{Force: req.Force, Timeout: timeout}
	cancels := nodes.LoadCancelService{Registry: c.NodeRegistry}
	if err := cancels.CancelNodeLoads(ctx, req.NodeID); err != nil {
		xlog.Warn("Failed to cancel the loads placed on a node", "node", req.NodeID, "error", err)
	}
	res, err := c.NodeRegistry.DrainNode(ctx, req.NodeID, opts)
	if err != nil {
		return nil, err
	}
	out.Status = nodes.StatusDraining
	out.Immediate = res.Immediate
	if res.Deadline != nil {
		out.DrainDeadline = res.Deadline.UTC().Format(time.RFC3339)
	}
	if n, err := c.NodeRegistry.GetWithExtras(ctx, req.NodeID); err == nil {
		out.LeavingReplicas = n.LeavingReplicas
	}
	return out, nil
}

func (c *Client) SetNodeSplitServer(ctx context.Context, nodeID string, on bool) (*localaitools.NodeSplitServer, error) {
	if c.NodeRegistry == nil {
		return nil, errors.New("split servers are only available in distributed mode")
	}
	n, err := c.NodeRegistry.Get(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	if n.NodeType == nodes.NodeTypeAgent {
		return nil, errors.New("an agent node runs no models, so it cannot be a split server")
	}
	if err := c.NodeRegistry.SetSplitServer(ctx, nodeID, on); err != nil {
		return nil, err
	}
	out := &localaitools.NodeSplitServer{NodeID: nodeID, SplitServer: on}
	if !on && c.SplitDetacher != nil {
		if out.Detached, err = c.SplitDetacher.DetachSplitWorkers(ctx, nodeID); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (c *Client) SetNodeVRAMBudget(_ context.Context, _, _ string) error {
	// The node registry is a distributed-mode concern owned by the Application
	// layer and is not wired into the in-process client (which also returns an
	// empty node list from ListNodes). Report it as unavailable rather than
	// silently succeeding so the assistant tells the admin the truth.
	return errors.New("per-node VRAM budgets are only available in distributed mode")
}

func (c *Client) SetNodeLimits(ctx context.Context, req localaitools.SetNodeLimitsRequest) (*localaitools.NodeLimits, error) {
	if c.NodeRegistry == nil {
		return nil, errors.New("per-node limits are only available in distributed mode")
	}
	var err error
	if req.Reset {
		err = c.NodeRegistry.ResetNodeLimits(ctx, req.NodeID)
	} else {
		err = c.NodeRegistry.SetNodeLimits(ctx, req.NodeID, nodes.NodeLimits{
			MaxActiveBackends:        req.MaxActiveBackends,
			VRAMBudget:               req.VRAMBudget,
			MemoryReclaimerThreshold: req.MemoryReclaimerThreshold,
			ModelSwap:                req.ModelSwap,

			DistributedMemoryEviction: req.DistributedMemoryEviction,
		})
	}
	if err != nil {
		return nil, err
	}
	n, err := c.NodeRegistry.Get(ctx, req.NodeID)
	if err != nil {
		return nil, err
	}
	l := c.NodeRegistry.NodePolicy(n).Limits()
	return &localaitools.NodeLimits{
		NodeID: req.NodeID, MaxActiveBackends: l.MaxActiveBackends, VRAMBudget: l.VRAMBudget,
		MemoryReclaimerEnabled: l.MemoryReclaimerEnabled, MemoryReclaimerThreshold: l.MemoryReclaimerThreshold,
		ModelSwap: l.ModelSwap, DistributedMemoryEviction: l.DistributedMemoryEviction, Sources: l.Sources,
	}, nil
}

func (c *Client) SetModelMemoryPolicy(ctx context.Context, req localaitools.ModelMemoryPolicy) error {
	if c.MemorySettings == nil {
		return errors.New("the memory settings are unavailable")
	}
	// The DTO uses the setting names, so it maps onto the runtime settings.
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	var patch config.RuntimeSettings
	if err := json.Unmarshal(b, &patch); err != nil {
		return err
	}
	by := "assistant"
	if u := localaitools.UserFromContext(ctx); u != nil && u.Email != "" {
		by = u.Email
	}
	return c.MemorySettings(ctx, patch, by)
}

func (c *Client) ParseEngineCommand(_ context.Context, engine, command string) (*enginesettings.ParseResult, error) {
	e, ok := builtin.Registry().Get(engine)
	if !ok {
		return nil, fmt.Errorf("unknown engine %q", engine)
	}
	res, err := e.ParseCommand(command)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) PreviewEngineCommand(_ context.Context, engine string, config enginesettings.Config) (*enginesettings.BuildResult, error) {
	e, ok := builtin.Registry().Get(engine)
	if !ok {
		return nil, fmt.Errorf("unknown engine %q", engine)
	}
	res, err := e.BuildCommand(config)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) VRAMEstimate(ctx context.Context, req localaitools.VRAMEstimateRequest) (*vram.EstimateResult, error) {
	resp, err := modeladmin.EstimateVRAM(ctx, modeladmin.VRAMRequest{
		Model:       req.ModelName,
		ContextSize: uint32(req.ContextSize),
		GPULayers:   req.GPULayers,
		KVQuantBits: req.KVQuantBits,
		CacheTypeK:  req.CacheTypeK,
		CacheTypeV:  req.CacheTypeV,
		Batch:       req.Batch,
		UBatch:      req.UBatch,
	}, c.ConfigLoader, c.SystemState)
	if err != nil {
		return nil, err
	}
	// Forward vram.EstimateResult unchanged so the LLM sees the same
	// shape (size_bytes / size_display / vram_bytes / vram_display) that
	// REST /api/models/vram-estimate returns.
	return &resp.EstimateResult, nil
}

// ---- State ----

func (c *Client) ToggleModelState(ctx context.Context, name string, action modeladmin.Action) error {
	res, err := c.modelConfigs().ToggleState(ctx, name, action)
	if err != nil {
		return err
	}
	c.broadcastModelChange(name, res.ConfigRevision)
	return nil
}

func (c *Client) ToggleModelPinned(ctx context.Context, name string, action modeladmin.Action) error {
	// No syncPinned callback wired here; the watchdog refresh callback is
	// owned by the HTTP handler today. The MCP-driven path skips it; the
	// next idle tick or manual reload picks the new pinned set up.
	_, err := c.modelAdmin.TogglePinned(ctx, name, action, nil)
	return err
}

// ---- Branding ----

func (c *Client) currentBranding() *localaitools.Branding {
	b := c.AppConfig.EffectiveBranding()
	return &localaitools.Branding{
		InstanceName:      b.InstanceName,
		InstanceTagline:   b.InstanceTagline,
		LogoURL:           b.LogoURL,
		LogoHorizontalURL: b.LogoHorizontalURL,
		FaviconURL:        b.FaviconURL,
		AccentLight:       b.AccentLight,
		AccentDark:        b.AccentDark,
	}
}

func (c *Client) GetBranding(_ context.Context) (*localaitools.Branding, error) {
	return c.currentBranding(), nil
}

func (c *Client) SetBranding(ctx context.Context, req localaitools.SetBrandingRequest) (*localaitools.Branding, error) {
	if c.RuntimeSettings != nil {
		if err := c.RuntimeSettings(ctx, config.RuntimeSettings{InstanceName: req.InstanceName, InstanceTagline: req.InstanceTagline}, "assistant"); err != nil {
			return nil, err
		}
		return c.currentBranding(), nil
	}
	settings, err := c.AppConfig.ReadPersistedSettings()
	if err != nil {
		return nil, err
	}
	if req.InstanceName != nil {
		c.AppConfig.Branding.InstanceName = *req.InstanceName
		settings.InstanceName = req.InstanceName
	}
	if req.InstanceTagline != nil {
		c.AppConfig.Branding.InstanceTagline = *req.InstanceTagline
		settings.InstanceTagline = req.InstanceTagline
	}
	if err := c.AppConfig.WritePersistedSettings(settings); err != nil {
		return nil, err
	}
	return c.currentBranding(), nil
}

// ---- helpers ----

// origin is who the change log names for a change a tool made: the Assistant,
// for the account it acts for. A server without accounts has none to name.
func (c *Client) origin(ctx context.Context) galleryop.Origin {
	o := galleryop.Origin{Source: galleryop.SourceAssistant}
	if u := localaitools.UserFromContext(ctx); u != nil && !c.SingleUser && u.ID != promptcache.LegacyAPIKeyUserID {
		o.UserID = u.ID
	}
	return o
}

// queueModelOp admits op as the REST routes do: it has a status, can be
// cancelled and shows in /api/operations. A call that was already cancelled
// queues nothing.
func (c *Client) queueModelOp(ctx context.Context, op galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	op.Origin = c.origin(ctx)
	if c.GalleryJobs != nil {
		c.GalleryJobs(op.GalleryElementName, op.ID, false)
	}
	c.Gallery.EnqueueModelOp(op)
	return nil
}

// queueBackendOp is the backend sibling of queueModelOp.
func (c *Client) queueBackendOp(ctx context.Context, op galleryop.ManagementOp[gallery.GalleryBackend, any]) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	op.Origin = c.origin(ctx)
	if c.GalleryJobs != nil {
		c.GalleryJobs(op.GalleryElementName, op.ID, true)
	}
	c.Gallery.EnqueueBackendOp(op)
	return nil
}

func filterGalleries(galleries []config.Gallery, name string) []config.Gallery {
	for _, g := range galleries {
		if g.Name == name {
			return []config.Gallery{g}
		}
	}
	return nil
}

// capabilityToFlag maps the public Capability constants to the loader's
// usecase bitflag. CapabilityAny (the empty value) selects all models.
func capabilityToFlag(capability localaitools.Capability) (config.ModelConfigUsecase, bool) {
	switch capability {
	case localaitools.CapabilityAny:
		return 0, false
	case localaitools.CapabilityChat:
		return config.FLAG_CHAT, true
	case localaitools.CapabilityCompletion:
		return config.FLAG_COMPLETION, true
	case localaitools.CapabilityEmbeddings:
		return config.FLAG_EMBEDDINGS, true
	case localaitools.CapabilityImage:
		return config.FLAG_IMAGE, true
	case localaitools.CapabilityTTS:
		return config.FLAG_TTS, true
	case localaitools.CapabilityTranscript:
		return config.FLAG_TRANSCRIPT, true
	case localaitools.CapabilityRerank:
		return config.FLAG_RERANK, true
	case localaitools.CapabilityVAD:
		return config.FLAG_VAD, true
	}
	return 0, false
}

// actingUser returns the user a call acts for: the user of the context when
// the caller supplied one, otherwise the FallbackUser when the server is
// single-user (SingleUser), otherwise nil. The context wins so that two users
// sharing one client never see each other's identity. With authentication on,
// a call without a user has no identity, and a caller that needs one must
// refuse (see requireActingUser).
func (c *Client) actingUser(ctx context.Context) *auth.User {
	if u := localaitools.UserFromContext(ctx); u != nil {
		return u
	}
	if c.SingleUser {
		return c.FallbackUser
	}
	return nil
}

// errNoActingUser is the refusal of a call that should act for a user but has
// none, with authentication on.
var errNoActingUser = errors.New("this call has no acting user: the account could not be identified, so nothing was run")

// requireActingUser returns the acting user, or errNoActingUser when
// authentication is on and the call carries none. Without authentication the
// user may be nil (single-user mode with no stats).
func (c *Client) requireActingUser(ctx context.Context) (*auth.User, error) {
	u := c.actingUser(ctx)
	if u == nil && !c.SingleUser {
		return nil, errNoActingUser
	}
	return u, nil
}

// ---- Usage / billing ----

func (c *Client) GetUsageStats(ctx context.Context, q localaitools.UsageStatsQuery) (*localaitools.UsageStats, error) {
	if c.StatsRecorder == nil {
		return nil, errors.New("usage tracking is not available on this server")
	}
	period := q.Period
	if period == "" {
		period = "month"
	}

	// Resolve which user this is: the user of the call's context when there
	// is one, otherwise the FallbackUser (single-user no-auth mode, where
	// nobody is logged in). An explicit q.UserID names another user and is
	// the admin's to ask; the assistant itself is admin-gated.
	var viewerID, viewerName, viewerRole string
	who := c.actingUser(ctx)
	if who != nil && who.Role != auth.RoleAdmin && (q.All || (q.UserID != "" && q.UserID != who.ID)) {
		return nil, errors.New("only an administrator can read the usage of other users")
	}
	switch {
	case q.UserID != "":
		viewerID = q.UserID
	case who != nil:
		viewerID = who.ID
		viewerName = who.Name
		viewerRole = who.Role
	default:
		return nil, errors.New("no user context for usage query (auth is on but no user id was provided)")
	}

	queryUser := viewerID
	if q.All {
		// /api/usage/all: cluster-wide by default, but honour the
		// optional UserID filter so admins can scope to one user —
		// matches the REST endpoint's ?user_id=… query param. Empty
		// q.UserID falls through to the cluster-wide aggregate.
		queryUser = q.UserID
	}

	rows, err := c.StatsRecorder.Aggregate(ctx, billing.AggregateQuery{
		UserID: queryUser,
		Period: period,
	})
	if err != nil {
		return nil, fmt.Errorf("aggregate usage: %w", err)
	}

	totals := localaitools.UsageTotals{}
	buckets := make([]localaitools.UsageBucket, 0, len(rows))
	for _, r := range rows {
		buckets = append(buckets, localaitools.UsageBucket{
			Bucket:           r.Bucket,
			Model:            r.Model,
			UserID:           r.UserID,
			UserName:         r.UserName,
			PromptTokens:     r.PromptTokens,
			CompletionTokens: r.CompletionTokens,
			TotalTokens:      r.TotalTokens,
			RequestCount:     r.RequestCount,
		})
		totals.PromptTokens += r.PromptTokens
		totals.CompletionTokens += r.CompletionTokens
		totals.TotalTokens += r.TotalTokens
		totals.RequestCount += r.RequestCount
	}

	return &localaitools.UsageStats{
		Viewer:  localaitools.UsageViewer{ID: viewerID, Name: viewerName, Role: viewerRole},
		Period:  period,
		Totals:  totals,
		Buckets: buckets,
	}, nil
}

// ---- PII filter ----

func (c *Client) GetPIIEvents(ctx context.Context, q localaitools.PIIEventsQuery) ([]localaitools.PIIEvent, error) {
	if c.PIIEvents == nil {
		return nil, errors.New("PII filter is disabled")
	}
	events, err := c.PIIEvents.List(ctx, pii.ListQuery{
		CorrelationID: q.CorrelationID,
		UserID:        q.UserID,
		PatternID:     q.PatternID,
		Kind:          pii.KindPII,
		Limit:         q.Limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list pii events: %w", err)
	}
	out := make([]localaitools.PIIEvent, 0, len(events))
	for _, e := range events {
		out = append(out, localaitools.PIIEvent{
			ID:            e.ID,
			CorrelationID: e.CorrelationID,
			UserID:        e.UserID,
			Direction:     string(e.Direction),
			PatternID:     e.PatternID,
			ByteOffset:    e.ByteOffset,
			Length:        e.Length,
			HashPrefix:    e.HashPrefix,
			Action:        string(e.Action),
			CreatedAt:     e.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		})
	}
	return out, nil
}

func (c *Client) GetRouterDecisions(ctx context.Context, q localaitools.RouterDecisionsQuery) ([]localaitools.RouterDecision, error) {
	if c.RouterDecisions == nil {
		return []localaitools.RouterDecision{}, nil
	}
	rows, err := c.RouterDecisions.List(ctx, router.DecisionListQuery{
		CorrelationID: q.CorrelationID,
		UserID:        q.UserID,
		RouterModel:   q.RouterModel,
		Limit:         q.Limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list router decisions: %w", err)
	}
	out := make([]localaitools.RouterDecision, 0, len(rows))
	for _, r := range rows {
		out = append(out, localaitools.RouterDecision{
			ID:             r.ID,
			CorrelationID:  r.CorrelationID,
			UserID:         r.UserID,
			RouterModel:    r.RouterModel,
			RequestedModel: r.RequestedModel,
			ServedModel:    r.ServedModel,
			Classifier:     r.Classifier,
			Label:          r.Label,
			Score:          r.Score,
			LatencyMs:      r.LatencyMs,
			Cached:         r.Cached,
			CreatedAt:      r.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		})
	}
	return out, nil
}

func (c *Client) GetMiddlewareStatus(ctx context.Context) (*localaitools.MiddlewareStatus, error) {
	router := localaitools.MiddlewareRouterStatus{
		Configured: false,
		Models:     []string{},
		Note:       "Intelligent routing is not yet implemented.",
	}
	piiSection := localaitools.MiddlewarePIIStatus{
		EnabledGlobally: c.PIIEvents != nil,
		Models:          []localaitools.MiddlewarePIIModel{},
	}
	piiSection.DefaultEnabledForBackends = config.PIIDefaultBackends()
	if c.ConfigLoader != nil {
		for _, cfg := range c.ConfigLoader.GetAllModelsConfigs() {
			cfg := cfg
			piiSection.Models = append(piiSection.Models, localaitools.MiddlewarePIIModel{
				Name:              cfg.Name,
				Backend:           cfg.Backend,
				Enabled:           cfg.PIIIsEnabled(),
				Explicit:          cfg.PII.Enabled != nil,
				DefaultForBackend: config.PIIDefaultFor(cfg.Backend),
				Detectors:         cfg.PIIDetectors(),
			})
		}
	}
	if c.PIIEvents != nil {
		if n, err := c.PIIEvents.Count(ctx); err == nil {
			piiSection.RecentEventCount = n
		}
	}
	return &localaitools.MiddlewareStatus{PII: piiSection, Router: router}, nil
}

func capabilityFlagsOf(m *config.ModelConfig) []string {
	var out []string
	for label, flag := range config.GetAllModelConfigUsecases() {
		if flag == 0 {
			continue
		}
		if m.HasUsecases(flag) {
			// Trim "FLAG_" prefix for prettier output.
			out = append(out, label[len("FLAG_"):])
		}
	}
	return out
}

func (c *Client) GetRouterCorpusStats(_ context.Context, routerModel string) (*localaitools.RouterCorpusStats, error) {
	if c.RouterCorpus == nil {
		return nil, errors.New("router corpus manager unavailable")
	}
	cfg, storeName, err := corpus.ResolveKNNRouter(c.ConfigLoader, c.AppConfig, routerModel)
	if err != nil {
		return nil, err
	}
	stats, err := c.RouterCorpus.Stats(storeName)
	if err != nil {
		return nil, err
	}
	return &localaitools.RouterCorpusStats{
		Router:          cfg.Name,
		StoreName:       storeName,
		EmbeddingModel:  cfg.Router.KNN.EmbeddingModel,
		Total:           stats.Total,
		LabelCounts:     stats.LabelCounts,
		EmbeddingModels: stats.EmbeddingModels,
	}, nil
}

func (c *Client) SeedRouterCorpus(ctx context.Context, req localaitools.RouterCorpusSeedRequest) (*localaitools.RouterCorpusSeedResult, error) {
	if c.RouterCorpus == nil || c.RouterEmbedder == nil || c.RouterEmbedderFingerprint == nil || c.RouterVectorStore == nil {
		return nil, errors.New("router corpus manager unavailable")
	}
	cfg, storeName, err := corpus.ResolveKNNRouter(c.ConfigLoader, c.AppConfig, req.Router)
	if err != nil {
		return nil, err
	}
	entries := make([]corpus.Entry, 0, len(req.Entries))
	for _, e := range req.Entries {
		entries = append(entries, corpus.Entry{Text: e.Text, Labels: e.Labels})
	}
	added, skipped, stats, err := corpus.Seed(ctx, c.RouterCorpus, cfg, storeName,
		c.RouterEmbedder, c.RouterEmbedderFingerprint, c.RouterVectorStore, entries)
	if err != nil {
		return nil, err
	}
	return &localaitools.RouterCorpusSeedResult{
		Router:      cfg.Name,
		Added:       added,
		Skipped:     skipped,
		Total:       stats.Total,
		LabelCounts: stats.LabelCounts,
	}, nil
}

func (c *Client) ClearRouterCorpus(ctx context.Context, routerModel string) (*localaitools.RouterCorpusClearResult, error) {
	if c.RouterCorpus == nil {
		return nil, errors.New("router corpus manager unavailable")
	}
	cfg, storeName, err := corpus.ResolveKNNRouter(c.ConfigLoader, c.AppConfig, routerModel)
	if err != nil {
		return nil, err
	}
	var store backend.VectorStore
	if c.RouterVectorStore != nil {
		store = c.RouterVectorStore(storeName)
	}
	cleared, err := c.RouterCorpus.Clear(ctx, storeName, store)
	if err != nil {
		return nil, err
	}
	return &localaitools.RouterCorpusClearResult{Router: cfg.Name, Cleared: cleared}, nil
}

// ---- Cluster carrier ----

// CarrierWeightsStore is where the carrier weights live. *cluster.SettingsStore is one.
type CarrierWeightsStore interface {
	CarrierWeights(ctx context.Context) (cluster.CarrierWeights, error)
	Apply(ctx context.Context, changes []cluster.SettingChange, by string) error
}

func carrierWeightsInfo(w cluster.CarrierWeights) *localaitools.CarrierWeightsInfo {
	view := func(w cluster.CarrierWeights) *localaitools.CarrierWeightValues {
		return &localaitools.CarrierWeightValues{NATS: w.NATS, WebSocket: w.WebSocket, P2P: w.P2P}
	}
	return &localaitools.CarrierWeightsInfo{Distributed: true, Weights: view(w), Defaults: view(cluster.DefaultCarrierWeights)}
}

func (c *Client) GetCarrierWeights(ctx context.Context) (*localaitools.CarrierWeightsInfo, error) {
	if c.CarrierWeights == nil {
		return &localaitools.CarrierWeightsInfo{Distributed: false}, nil
	}
	w, err := c.CarrierWeights.CarrierWeights(ctx)
	if err != nil {
		return nil, err
	}
	return carrierWeightsInfo(w), nil
}

func (c *Client) SetCarrierWeights(ctx context.Context, req localaitools.SetCarrierWeightsRequest) (*localaitools.CarrierWeightsInfo, error) {
	if c.CarrierWeights == nil {
		return nil, errors.New("this server is not distributed: there are no carrier weights to set")
	}
	var batch []cluster.SettingChange
	for _, p := range []struct {
		key string
		val *int
	}{
		{cluster.SettingCarrierWeightNATS, req.NATS},
		{cluster.SettingCarrierWeightWebSocket, req.WebSocket},
		{cluster.SettingCarrierWeightP2P, req.P2P},
	} {
		if p.val != nil {
			batch = append(batch, cluster.SettingChange{Key: p.key, Value: strconv.Itoa(*p.val)})
		}
	}
	if len(batch) == 0 {
		return nil, errors.New("give at least one of nats, websocket or p2p")
	}
	by := "assistant"
	if u := c.actingUser(ctx); u != nil {
		by = u.Email
		if by == "" {
			by = u.ID
		}
	}
	if err := c.CarrierWeights.Apply(ctx, batch, by); err != nil {
		return nil, err
	}
	return c.GetCarrierWeights(ctx)
}

// ---- P2P ----

var errNoP2P = errors.New("P2P is not available on this server")

func (c *Client) GetP2PStatus(ctx context.Context) (*localaitools.P2PStatusInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	st, err := c.P2P.Status(ctx)
	if err != nil {
		return nil, err
	}
	return &localaitools.P2PStatusInfo{
		Mode: st.Mode, Running: st.Running, Error: st.Error, PeerID: st.PeerID, Addrs: st.Addrs,
		Reachability: st.Reachability, RelayService: st.RelayService.Running,
		PendingInvites: st.PendingInvites, Devices: st.Devices,
	}, nil
}

func (c *Client) ListP2PDevices(ctx context.Context) ([]localaitools.P2PDeviceInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	devs, err := c.P2P.ListDevices(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.P2PDeviceInfo, 0, len(devs))
	for _, d := range devs {
		out = append(out, localaitools.P2PDeviceInfo{
			ID: d.ID, Kind: d.Kind, Label: d.Label, PeerID: d.PeerID, Status: d.Status, Online: d.Online,
			Path: d.Path.Kind, RelayLabel: d.Path.RelayLabel, LastSeenAt: d.LastSeenAt,
			Models: d.Models, AllModels: d.AllModels, OwnerName: d.OwnerName, SignIn: d.SignIn,
		})
	}
	return out, nil
}

func (c *Client) ListP2PInvites(ctx context.Context) ([]localaitools.P2PInviteInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	invs, err := c.P2P.ListInvites(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.P2PInviteInfo, 0, len(invs))
	for _, i := range invs {
		out = append(out, localaitools.P2PInviteInfo{
			ID: i.ID, Kind: i.Kind, Label: i.Label, Status: i.Status, ExpiresAt: i.ExpiresAt, DeviceID: i.DeviceID,
			Phrase: i.Phrase, RelayPass: i.RelayPass, Models: i.Models, AllModels: i.AllModels,
		})
	}
	return out, nil
}

func (c *Client) ListP2PRelays(ctx context.Context) ([]localaitools.P2PRelayInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	rs, err := c.P2P.ListRelays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.P2PRelayInfo, 0, len(rs))
	for _, r := range rs {
		out = append(out, localaitools.P2PRelayInfo{
			ID: r.ID, Label: r.Label, Addr: r.Addr, Mode: r.Mode, State: r.State, Health: r.Health, Members: r.Members,
		})
	}
	return out, nil
}

func (c *Client) GetP2PRelayLimits(ctx context.Context, id string) (*localaitools.P2PRelayLimitsInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	info, err := c.P2P.RelayLimits(ctx, id)
	if err != nil {
		return nil, err
	}
	return relayLimitsInfo(info), nil
}

func (c *Client) SetP2PRelayLimits(ctx context.Context, id string, req localaitools.SetP2PRelayLimitsRequest) (*localaitools.P2PRelayLimitsInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	info, err := c.P2P.SetRelayLimits(ctx, id, p2papi.SetRelayLimitsRequest{
		CircuitBytes: req.CircuitBytes, CircuitSeconds: req.CircuitSeconds, RateBPS: req.RateBPS,
	})
	if err != nil {
		return nil, err
	}
	return relayLimitsInfo(info), nil
}

func (c *Client) GetP2PUserPairing(ctx context.Context) (*localaitools.P2PUserPairingInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	st, err := c.P2P.UserPairing(ctx)
	if err != nil {
		return nil, err
	}
	return userPairingInfo(st), nil
}

func (c *Client) SetP2PUserPairing(ctx context.Context, req localaitools.SetP2PUserPairingRequest) (*localaitools.P2PUserPairingInfo, error) {
	if c.P2P == nil {
		return nil, errNoP2P
	}
	by := ""
	if u := localaitools.UserFromContext(ctx); u != nil {
		by = u.ID
	}
	st, err := c.P2P.SetUserPairing(ctx, by, p2papi.SetUserPairingRequest{
		Relays: req.Relays, AllowOpenRelay: req.AllowOpenRelay, OmitLANAddrs: req.OmitLANAddrs,
		MaxDevices: req.MaxDevices, MaxPending: req.MaxPending, MaxTTLSeconds: req.MaxTTLSeconds,
	})
	if err != nil {
		return nil, err
	}
	return userPairingInfo(st), nil
}

func userPairingInfo(s p2papi.UserPairingSettings) *localaitools.P2PUserPairingInfo {
	return &localaitools.P2PUserPairingInfo{
		Relays: s.Relays, AllowOpenRelay: s.AllowOpenRelay, OmitLANAddrs: s.OmitLANAddrs,
		MaxDevices: s.MaxDevices, MaxPending: s.MaxPending, MaxTTLSeconds: s.MaxTTLSeconds,
	}
}

func relayLimitsInfo(i p2papi.RelayLimitsInfo) *localaitools.P2PRelayLimitsInfo {
	return &localaitools.P2PRelayLimitsInfo{
		CircuitBytes: i.Limits.CircuitBytes, CircuitSeconds: i.Limits.CircuitSeconds, RateBPS: i.Limits.RateBPS,
		Ceiling:   localaitools.P2PRelayCeiling{CircuitBytes: i.Ceiling.CircuitBytes, CircuitSeconds: i.Ceiling.CircuitSeconds, RateBPS: i.Ceiling.RateBPS},
		CanChange: i.CanChange, Restarted: i.Restarted,
	}
}

func (c *Client) RevokeP2PDevice(ctx context.Context, id string) error {
	if c.P2P == nil {
		return errNoP2P
	}
	// The assistant acts for the administrator of the chat.
	by := ""
	if u := localaitools.UserFromContext(ctx); u != nil {
		by = u.ID
	}
	return c.P2P.RevokeDevice(ctx, id, by)
}

func (c *Client) CancelP2PInvite(ctx context.Context, id string) error {
	if c.P2P == nil {
		return errNoP2P
	}
	return c.P2P.CancelInvite(ctx, id)
}

// ---- Failover chains ----

func (c *Client) ListFailoverChains(_ context.Context) ([]localaitools.FailoverChainInfo, error) {
	out := []localaitools.FailoverChainInfo{}
	if c.Failover == nil {
		return out, nil
	}
	for _, ch := range c.Failover.Status() {
		info := localaitools.FailoverChainInfo{Name: ch.Name, State: string(ch.State), Active: ch.Active}
		if ch.Pinned != nil {
			info.Pinned = *ch.Pinned
		}
		for _, t := range ch.Targets {
			info.Targets = append(info.Targets, localaitools.FailoverTargetInfo{
				Model: t.Model, Kind: string(t.Kind), Warm: t.Warm, State: string(t.State), LastError: t.LastError,
			})
		}
		out = append(out, info)
	}
	return out, nil
}

func (c *Client) PinFailoverTarget(_ context.Context, chain, target string) error {
	if c.Failover == nil {
		return errors.New("failover is not running")
	}
	return c.Failover.Pin(chain, target)
}

func (c *Client) UnpinFailoverTarget(_ context.Context, chain string) error {
	if c.Failover == nil {
		return errors.New("failover is not running")
	}
	return c.Failover.Unpin(chain)
}

// CancelModelLoad cancels one distributed load attempt through the same service
// the load-cancel endpoint uses, with the same stopper.
func (c *Client) CancelModelLoad(ctx context.Context, model, jobID string) (localaitools.LoadCancelResult, error) {
	result := localaitools.LoadCancelResult{Model: model, JobID: jobID}
	if model == "" || jobID == "" {
		return result, errors.New("model and job_id are required")
	}
	if c.NodeRegistry == nil {
		return result, errors.New("load cancellation is only available in distributed mode")
	}
	svc := &nodes.LoadCancelService{Registry: c.NodeRegistry, Stopper: c.LoadStopper}
	// Jobs are listed under the model that serves the request, as for the
	// endpoint.
	out, err := svc.CancelListed(ctx, append(c.ConfigLoader.ServingModelNames(model), model), jobID)
	if errors.Is(err, nodes.ErrLoadCancelConflict) {
		return result, fmt.Errorf("a different load attempt is current (job_id %s); read load-status again", out.CurrentJobID)
	}
	if err != nil {
		return result, err
	}
	result.State = string(out.State)
	result.RetryAfter = int(out.RetryAfter.Seconds())
	return result, nil
}

// ---- Shared folders ----

// errChatsOff is the answer of the shared folder tools on a server without
// chats: the folders live in the chats' workspace.
var errChatsOff = errors.New("the chats are off on this server, so there are no shared folders")

func (c *Client) folders() (*sharedfolders.Service, error) {
	if c.SharedFolders == nil {
		return nil, errChatsOff
	}
	svc := c.SharedFolders()
	if svc == nil {
		return nil, errChatsOff
	}
	return svc, nil
}

// folderResult turns a service folder into the tool's answer.
func folderResult(f sharedfolders.Folder, err error) (*localaitools.SharedFolder, error) {
	if err != nil {
		return nil, err
	}
	out := sharedfolders.ToSchema(f, true)
	return &out, nil
}

// The assistant has no user of its own: its changes are audited as
// sharedfolders.ActorAssistant, and creating a folder adds no member.

func (c *Client) ListSharedFolders(ctx context.Context) ([]localaitools.SharedFolder, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	list, err := svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.SharedFolder, 0, len(list))
	for _, f := range list {
		out = append(out, sharedfolders.ToSchema(f, true))
	}
	return out, nil
}

func (c *Client) CreateSharedFolder(ctx context.Context, name string) (*localaitools.SharedFolder, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	return folderResult(svc.Create(ctx, "", name))
}

func (c *Client) RenameSharedFolder(ctx context.Context, id int64, name string) (*localaitools.SharedFolder, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	return folderResult(svc.Rename(ctx, "", id, name))
}

func (c *Client) DeleteSharedFolder(ctx context.Context, id int64) (*localaitools.SharedFolderRemoved, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	f, rev, err := svc.Delete(ctx, "", id)
	if err != nil {
		return nil, err
	}
	return &localaitools.SharedFolderRemoved{Folder: sharedfolders.ToSchema(f, true), UndoRev: rev}, nil
}

func (c *Client) RestoreSharedFolder(ctx context.Context, rev int64) (*localaitools.SharedFolder, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	return folderResult(svc.Restore(ctx, "", rev))
}

func (c *Client) SetSharedFolderMember(ctx context.Context, id int64, member, mode string) (*localaitools.SharedFolder, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	return folderResult(svc.SetMember(ctx, "", id, member, sharedfolders.ParseMode(mode)))
}

func (c *Client) RemoveSharedFolderMember(ctx context.Context, id int64, member string) (*localaitools.SharedFolder, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	return folderResult(svc.RemoveMember(ctx, "", id, member))
}

func (c *Client) ListSharedFolderEvents(ctx context.Context, limit int) ([]localaitools.SharedFolderEvent, error) {
	svc, err := c.folders()
	if err != nil {
		return nil, err
	}
	evs, err := svc.Events(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.SharedFolderEvent, 0, len(evs))
	for _, e := range evs {
		out = append(out, sharedfolders.EventToSchema(e, nil))
	}
	return out, nil
}

func (c *Client) chats() (*studio.Service, error) {
	if c.Chats == nil {
		return nil, errChatsOff
	}
	svc := c.Chats()
	if svc == nil {
		return nil, errChatsOff
	}
	return svc, nil
}

func (c *Client) ListChatTools(ctx context.Context) (localaitools.ChatBuiltinToolList, error) {
	svc, err := c.chats()
	if err != nil {
		return localaitools.ChatBuiltinToolList{}, err
	}
	// The assistant has no user of its own: the add-ons that replace a tool
	// are the ones the local owner sees.
	list, err := svc.AdminBuiltinTools(ctx, "")
	if err != nil {
		return localaitools.ChatBuiltinToolList{}, err
	}
	out := make([]localaitools.ChatBuiltinTool, 0, len(list))
	for _, t := range list {
		cands := t.Candidates
		if cands == nil {
			cands = []string{}
		}
		opts := t.Options
		if opts == nil {
			opts = []string{}
		}
		out = append(out, localaitools.ChatBuiltinTool{ID: t.ID, Label: t.Label, Description: t.Description, Group: t.Group, Setting: t.Setting,
			Options: opts, ReadOnly: t.ReadOnly, Replaceable: t.Replaceable, Enabled: t.Enabled, Provider: t.Provider, Candidates: cands, Default: t.Default, Pinned: t.Pinned, InstalledAt: t.InstalledAt, Mode: t.Mode, Unavailable: t.Unavailable})
	}
	builtinSkills, err := svc.AdminBuiltinSkills(ctx, "")
	if err != nil {
		return localaitools.ChatBuiltinToolList{}, err
	}
	skills := []schema.ChatsBuiltinSkill{}
	for _, sk := range builtinSkills {
		skills = append(skills, schema.ChatsBuiltinSkill{ID: sk.ID, Provider: sk.Provider, Candidates: sk.Candidates, Default: sk.Default, Titles: sk.Titles, Pinned: sk.Pinned, InstalledAt: sk.InstalledAt, Note: sk.Note})
	}
	return localaitools.ChatBuiltinToolList{Tools: out, Skills: skills}, nil
}

func (c *Client) ListHostExecEvents(ctx context.Context, limit int) ([]localaitools.HostExecEvent, error) {
	svc, err := c.chats()
	if err != nil {
		return nil, err
	}
	evs, err := svc.HostExecEvents(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.HostExecEvent, 0, len(evs))
	for _, e := range evs {
		out = append(out, localaitools.HostExecEvent{User: e.User, Chat: e.Chat, Command: e.Command, Exit: e.Exit,
			DurationMS: e.DurationMS, TimedOut: e.TimedOut, At: e.At})
	}
	return out, nil
}

// ---- Sandbox network ----

func (c *Client) GetChatEgress(ctx context.Context) (*localaitools.ChatEgress, error) {
	svc, err := c.chats()
	if err != nil {
		return nil, err
	}
	v, err := svc.AdminEgress(ctx, "")
	if err != nil {
		return nil, err
	}
	out := v.JSON()
	return &out, nil
}

func (c *Client) ListEgressEvents(ctx context.Context, q localaitools.EgressEventsQuery) ([]localaitools.EgressEvent, error) {
	svc, err := c.chats()
	if err != nil {
		return nil, err
	}
	evs, err := svc.EgressEvents(ctx, audit.Query{Limit: q.Limit, User: q.User, Chat: q.Chat, Verdict: q.Verdict, Host: q.Host})
	if err != nil {
		return nil, err
	}
	return svc.EgressEventsJSON(ctx, evs).Events, nil
}

// SetChatEgressCeiling changes the runtime setting as POST /api/settings
// does: the value in force and the persisted file.
func (c *Client) SetChatEgressCeiling(ctx context.Context, ceiling string) (*localaitools.ChatEgress, error) {
	ceiling = strings.TrimSpace(ceiling)
	if ceiling == "" || !config.ValidEgressPreset(ceiling) {
		return nil, fmt.Errorf("the ceiling must be off, registries or all")
	}
	if c.AppConfig == nil {
		return nil, errors.New("settings are unavailable")
	}
	if c.RuntimeSettings != nil {
		if err := c.RuntimeSettings(ctx, config.RuntimeSettings{ChatsEgressCeiling: &ceiling}, "assistant"); err != nil {
			return nil, err
		}
		return c.GetChatEgress(ctx)
	}
	settings, err := c.AppConfig.ReadPersistedSettings()
	if err != nil {
		return nil, err
	}
	settings.ChatsEgressCeiling = &ceiling
	if err := c.AppConfig.WritePersistedSettings(settings); err != nil {
		return nil, err
	}
	c.AppConfig.ChatsEgressCeiling = ceiling
	return c.GetChatEgress(ctx)
}

func splitInfo(w p2papi.SplitWorkerView) localaitools.P2PSplitWorkerInfo {
	info := localaitools.P2PSplitWorkerInfo{
		ID: w.ID, Label: w.Label, Engine: w.Engine, State: w.State, Error: w.Error,
		AllowSlowPath: w.AllowSlowPath, Path: w.Path.Kind, RelayLabel: w.Path.RelayLabel, RelayID: w.RelayID,
		OwnRelay: w.OwnRelay, MemoryBytes: w.MemoryBytes, NodeID: w.NodeID, NodeName: w.NodeName,
		NodeOffline: w.NodeOffline, NodeNote: w.NodeNote,
	}
	if w.NodeRelay != nil {
		info.NodeRelay, info.NodeRelayReason = w.NodeRelay.State, w.NodeRelay.Reason
	}
	return info
}

func (c *Client) ListP2PSplitWorkers(ctx context.Context) ([]localaitools.P2PSplitWorkerInfo, error) {
	if c.P2PSplit == nil {
		return nil, errNoP2P
	}
	list, err := c.P2PSplit.ListSplitWorkers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]localaitools.P2PSplitWorkerInfo, 0, len(list.Workers))
	for _, w := range list.Workers {
		out = append(out, splitInfo(w))
	}
	return out, nil
}

func (c *Client) SetP2PSplitSlowPath(ctx context.Context, id string, allow bool) (*localaitools.P2PSplitWorkerInfo, error) {
	if c.P2PSplit == nil {
		return nil, errNoP2P
	}
	w, err := c.P2PSplit.SetSplitWorker(ctx, id, p2papi.SplitWorkerUpdate{AllowSlowPath: &allow})
	if err != nil {
		return nil, err
	}
	info := splitInfo(w)
	return &info, nil
}

func (c *Client) SetP2PSplitNode(ctx context.Context, id, nodeID string) (*localaitools.P2PSplitWorkerInfo, error) {
	if c.P2PSplit == nil {
		return nil, errNoP2P
	}
	w, err := c.P2PSplit.SetSplitWorker(ctx, id, p2papi.SplitWorkerUpdate{NodeID: &nodeID})
	if err != nil {
		return nil, err
	}
	info := splitInfo(w)
	return &info, nil
}

// ---- Federation ----

var errNoFederation = errors.New("federation is not available on this server: the remote store could not be opened")

func (c *Client) GetFederation(ctx context.Context) (*localaitools.FederationInfo, error) {
	if c.Federation == nil {
		return nil, errNoFederation
	}
	v, err := c.Federation.View(ctx)
	if err != nil {
		return nil, err
	}
	out := &localaitools.FederationInfo{Instances: []localaitools.FederationInstanceInfo{}, Groups: []localaitools.FederationGroupInfo{}}
	for _, in := range v.Instances {
		info := localaitools.FederationInstanceInfo{
			ID: in.ID, Name: in.Name, Local: in.Local, Transport: string(in.Transport), Status: string(in.Status),
			InFlight: in.InFlight, Models: []localaitools.FederationModelInfo{},
		}
		if in.P2P != nil {
			info.P2P = &localaitools.FederationP2PInfo{PeerID: in.P2P.PeerID, State: string(in.P2P.State), Path: in.P2P.Path, Limited: in.P2P.Limited}
		}
		for _, m := range in.Models {
			info.Models = append(info.Models, localaitools.FederationModelInfo{Model: m.Model, UpstreamID: m.UpstreamID})
		}
		out.Instances = append(out.Instances, info)
	}
	for _, g := range v.Groups {
		out.Groups = append(out.Groups, federationGroupInfo(g))
	}
	return out, nil
}

func federationGroupInfo(g remotes.Group) localaitools.FederationGroupInfo {
	info := localaitools.FederationGroupInfo{Name: g.Name, Policy: string(g.Policy), State: g.State, Members: []localaitools.FederationMemberInfo{}}
	for _, m := range g.Members {
		info.Members = append(info.Members, localaitools.FederationMemberInfo{
			Model: m.Model, Instance: m.Instance, InstanceName: m.InstanceName, Drained: m.Drained,
			State: m.State, InFlight: m.InFlight, Constrained: m.Constrained, LastError: m.LastError,
		})
	}
	return info
}

func (c *Client) ManageFederationGroup(ctx context.Context, req localaitools.FederationGroupAction) (*localaitools.FederationGroupInfo, error) {
	if c.Federation == nil {
		return nil, errNoFederation
	}
	var (
		g   remotes.Group
		err error
	)
	switch req.Action {
	case localaitools.FederationActionCreate:
		g, err = c.Federation.CreateGroup(ctx, remotes.GroupRequest{Name: req.Name, Policy: config.FailoverPolicy(req.Policy), Members: req.Members})
	case localaitools.FederationActionUpdate:
		up := remotes.GroupUpdate{}
		if req.Policy != "" {
			p := config.FailoverPolicy(req.Policy)
			up.Policy = &p
		}
		if req.Members != nil {
			m := req.Members
			up.Members = &m
		}
		g, err = c.Federation.UpdateGroup(ctx, req.Name, up)
	case localaitools.FederationActionDelete:
		return nil, c.Federation.DeleteGroup(ctx, req.Name)
	case localaitools.FederationActionDrain, localaitools.FederationActionUndrain:
		g, err = c.Federation.Drain(ctx, req.Name, req.Model, req.Action == localaitools.FederationActionDrain)
	default:
		return nil, fmt.Errorf("unknown federation action %q", req.Action)
	}
	if err != nil {
		return nil, err
	}
	info := federationGroupInfo(g)
	return &info, nil
}

// ---- Prompt cache ----

// PromptCacheSource gives the disk prompt cache of this node and the seam
// purges and usage requests go through. *application.Application is one.
type PromptCacheSource interface {
	PromptCacheEnabled() bool
	PromptCacheNodes() promptcachesvc.Nodes
}

func (c *Client) GetPromptCache(ctx context.Context) (*localaitools.PromptCacheStatus, error) {
	if c.PromptCache == nil {
		return &localaitools.PromptCacheStatus{Nodes: []localaitools.PromptCacheNode{}}, nil
	}
	shared := c.AppConfig != nil && c.AppConfig.PromptCache.Shared
	rep, err := promptcachesvc.Report(ctx, c.PromptCache.PromptCacheNodes(), c.PromptCache.PromptCacheEnabled(),
		shared, promptcachesvc.ModelNames(c.ConfigLoader))
	if err != nil {
		return nil, err
	}
	// The DTO has the JSON shape of the REST answer.
	raw, err := json.Marshal(rep)
	if err != nil {
		return nil, err
	}
	var out localaitools.PromptCacheStatus
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ClearPromptCache(ctx context.Context, model string) (*localaitools.PromptCacheClearResult, error) {
	if c.PromptCache == nil {
		return &localaitools.PromptCacheClearResult{}, nil
	}
	scope := promptcachesvc.Scope{All: true}
	if model != "" {
		if c.ConfigLoader == nil {
			return nil, fmt.Errorf("model %q not found", model)
		}
		cfg, ok := c.ConfigLoader.GetModelConfig(model)
		if ok && cfg.IsFailover() {
			// A chain's prompts are cached under its targets' weights.
			total := &localaitools.PromptCacheClearResult{}
			for _, m := range c.ConfigLoader.ChainCacheModels(&cfg) {
				res, err := c.PromptCache.PromptCacheNodes().Purge(ctx, promptcachesvc.ModelScope(m))
				if err != nil {
					return nil, err
				}
				total.Files, total.Bytes = total.Files+res.Files, total.Bytes+res.Bytes
			}
			return total, nil
		}
		if !ok || cfg.Model == "" {
			return nil, fmt.Errorf("model %q not found", model)
		}
		scope = promptcachesvc.ModelScope(cfg.Model)
	}
	res, err := c.PromptCache.PromptCacheNodes().Purge(ctx, scope)
	if err != nil {
		return nil, err
	}
	return &localaitools.PromptCacheClearResult{Files: res.Files, Bytes: res.Bytes}, nil
}

// ---- Storage reclaim ----

func (c *Client) StorageStatus(ctx context.Context) (*localaitools.StorageStatus, error) {
	if c.Reclaim == nil {
		return nil, fmt.Errorf("storage reclaim is not available")
	}
	st := reclaim.BuildStatus(ctx, c.Reclaim)
	return &st, nil
}

func (c *Client) StorageReclaim(ctx context.Context, category string, dryRun bool, incoming int64) (*localaitools.StoragePlan, error) {
	if c.Reclaim == nil {
		return nil, fmt.Errorf("storage reclaim is not available")
	}
	cat, err := reclaim.ParseCategory(category)
	if err != nil {
		return nil, err
	}
	var view reclaim.PlanView
	if dryRun {
		if incoming < 0 || incoming > reclaim.MaxIncoming {
			return nil, fmt.Errorf("incoming_bytes is out of range")
		}
		view, err = reclaim.Preview(ctx, c.Reclaim, cat, reclaim.PreviewOptions{Incoming: incoming})
	} else {
		view, err = reclaim.Run(galleryop.WithOrigin(ctx, c.origin(ctx)), c.Reclaim, cat, false)
	}
	if err != nil {
		return nil, err
	}
	return &view, nil
}

func (c *Client) nodeStorage() (*nodes.WorkerStorage, error) {
	if c.NodeStorage == nil {
		return nil, fmt.Errorf("worker storage needs distributed mode")
	}
	return c.NodeStorage, nil
}

// NodeStorageStatus reports the storage reclaim of one worker node.
func (c *Client) NodeStorageStatus(ctx context.Context, nodeID string) (*localaitools.NodeStorage, error) {
	s, err := c.nodeStorage()
	if err != nil {
		return nil, err
	}
	return s.Status(ctx, nodeID)
}

// SetNodeStorageLimits sets or clears the override of a worker node.
func (c *Client) SetNodeStorageLimits(ctx context.Context, req localaitools.SetNodeStorageLimitsRequest) (*localaitools.NodeStorage, error) {
	s, err := c.nodeStorage()
	if err != nil {
		return nil, err
	}
	if req.Reset {
		return s.ClearSettings(ctx, req.NodeID, req.Category)
	}
	return s.SetSettings(ctx, req.NodeID, req.Models, req.Staging, req.PromptCache)
}

// ReclaimNodeStorage plans or runs a reclaim on a worker node.
func (c *Client) ReclaimNodeStorage(ctx context.Context, nodeID, category string, dryRun bool) (*localaitools.NodeStoragePlan, error) {
	s, err := c.nodeStorage()
	if err != nil {
		return nil, err
	}
	return s.Run(ctx, nodeID, category, dryRun)
}
