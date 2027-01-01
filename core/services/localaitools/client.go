package localaitools

import (
	"context"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/backendupdates"
	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/core/services/modelupdates"
	"github.com/mudler/LocalAI/core/services/previousversions"
	"github.com/mudler/LocalAI/pkg/enginesettings"
	"github.com/mudler/LocalAI/pkg/vram"
)

// LocalAIClient is the surface tools depend on. It has two implementations:
//
//   - inproc.Client (in-process; calls LocalAI services directly)
//   - httpapi.Client (out-of-process; calls the LocalAI REST API)
//
// Tool handlers and the embedded skill prompts are agnostic to which
// implementation backs the client.
//
// Where the same shape already exists elsewhere in the codebase
// (config.Gallery, gallery.Metadata, schema.KnownBackend, vram.EstimateResult,
// modeladmin.Action/Capability) we surface it directly rather than maintain
// a parallel DTO — keeping the LLM-visible wire format aligned with the
// rest of LocalAI by construction.
type LocalAIClient interface {
	// ---- Models / gallery (read) ----
	GallerySearch(ctx context.Context, q GallerySearchQuery) ([]gallery.Metadata, error)
	// SearchModels asks the model sources of the person (Hugging Face and the sources of add-ons) for
	// models that are not in a configured gallery. A result's URI goes to
	// ImportModelURI.
	SearchModels(ctx context.Context, req ModelSearchRequest) (*ModelSearchResponse, error)
	// InspectRemoteModel reads one search result: its weight files grouped by
	// quantization with sizes, licence, gated flag, the backend an import
	// would pick, and optionally a memory estimate. Nothing is downloaded.
	InspectRemoteModel(ctx context.Context, req RemoteModelRequest) (*RemoteModelInfo, error)
	ListInstalledModels(ctx context.Context, capability Capability) ([]InstalledModel, error)
	ListGalleries(ctx context.Context) ([]config.Gallery, error)
	GetJobStatus(ctx context.Context, jobID string) (*JobStatus, error)
	GetModelConfig(ctx context.Context, name string) (*ModelConfigView, error)
	// ListModelFiles returns the files under the models directory. It tells
	// which weights and adapters are installed, which no config shows.
	ListModelFiles(ctx context.Context, req ListModelFilesRequest) (*ListModelFilesResponse, error)

	// ---- Models / gallery (write) ----
	InstallModel(ctx context.Context, req InstallModelRequest) (jobID string, err error)
	DeleteModel(ctx context.Context, name string) error
	EditModelConfig(ctx context.Context, name string, patch map[string]any) error
	ReloadModels(ctx context.Context) error
	// LoadModel pre-loads a model into memory by name (the inverse of shutting
	// it down). For a realtime pipeline model every configured sub-model is
	// loaded; it returns the model names that became resident.
	LoadModel(ctx context.Context, model string) ([]string, error)
	// CancelModelLoad cancels one distributed load attempt, named by the job id
	// that load-status reports. It never cancels a replacement attempt.
	CancelModelLoad(ctx context.Context, model, jobID string) (LoadCancelResult, error)
	ImportModelURI(ctx context.Context, req ImportModelURIRequest) (*ImportModelURIResponse, error)
	// InstallModelFile fetches one weight file (for example a LoRA adapter)
	// from an https URL into a relative path under the models directory. It
	// runs to completion before it returns.
	InstallModelFile(ctx context.Context, req InstallModelFileRequest) (*InstallModelFileResponse, error)

	// ---- Model aliases ----
	// SetAlias creates the alias `name` pointing at `target`, or swaps an
	// existing alias's target. The server validates that `target` is an
	// existing, non-alias, enabled model. Deletion reuses DeleteModel.
	SetAlias(ctx context.Context, name, target string) error
	// ListAliases returns every configured alias and its target.
	ListAliases(ctx context.Context) ([]AliasInfo, error)

	// ---- Backends ----
	// ListBackends returns installed backends. The shape stays a thin
	// localaitools.Backend rather than gallery.SystemBackend because the
	// latter carries filesystem paths (RunFile, Metadata) the LLM
	// shouldn't see.
	ListBackends(ctx context.Context) ([]Backend, error)
	// ListKnownBackends returns the same shape as REST /backends/known.
	ListKnownBackends(ctx context.Context) ([]schema.KnownBackend, error)
	// ListBackendLibraryUpdates returns the installed library backends that
	// have a newer build in their library. It reads the cached index and
	// installs nothing.
	ListBackendLibraryUpdates(ctx context.Context) ([]BackendLibraryUpdate, error)
	// BackendUpdates returns the gallery and library backends that have a
	// newer build, with the freshness of each source. It answers from the
	// cache of the instance and contacts no registry.
	BackendUpdates(ctx context.Context) (*backendupdates.Snapshot, error)
	// CheckBackendUpdates checks the registries now, waits for the check and
	// returns the new data. It installs nothing.
	CheckBackendUpdates(ctx context.Context) (*backendupdates.Snapshot, error)
	InstallBackend(ctx context.Context, req InstallBackendRequest) (jobID string, err error)
	// InstallLibraryBackend installs a backend from a library entry. It
	// returns when the install is done.
	InstallLibraryBackend(ctx context.Context, req InstallLibraryBackendRequest) (*InstallLibraryBackendResult, error)
	UpgradeBackend(ctx context.Context, name string) (jobID string, err error)

	// ---- Upgrade runs ----
	// StartUpgradeRun starts one server-owned run of backend and model
	// updates. Add-on items are refused: their upgrade needs the
	// administrator's own browser session.
	StartUpgradeRun(ctx context.Context, req UpgradeRunStartRequest) (*UpgradeRun, error)
	// UpgradeRuns returns one run by id, or the running run and the recent
	// ones when id is empty.
	UpgradeRuns(ctx context.Context, id string) ([]UpgradeRun, error)
	// CancelUpgradeRun cancels a run, or one item of it when key is set.
	CancelUpgradeRun(ctx context.Context, id, key string) (*UpgradeRun, error)

	// ---- Model updates ----
	// ModelUpdates returns the installed gallery models with their update
	// state, as of the last check. It contacts no gallery.
	ModelUpdates(ctx context.Context) (*modelupdates.Snapshot, error)
	// CheckModelUpdates reads the galleries now, waits for the check and
	// returns the new data. It installs nothing.
	CheckModelUpdates(ctx context.Context) (*modelupdates.Snapshot, error)
	// UpgradeModel queues the upgrade of an installed gallery model. With
	// configOnly it applies the config and templates only. choices give mine
	// or gallery for each edited key the update changes.
	UpgradeModel(ctx context.Context, name string, configOnly bool, choices map[string]string) (jobID string, err error)
	// RetryModelUpgrade queues the last, failed upgrade of a model again.
	RetryModelUpgrade(ctx context.Context, name string) (jobID string, err error)
	// RemoveOldModelVersion deletes the files the last confirmed upgrade kept.
	RemoveOldModelVersion(ctx context.Context, name string) (*ModelRemoveOldResult, error)
	// SetModelHold holds a model at its version, or releases it.
	SetModelHold(ctx context.Context, name string, hold bool) (*ModelHoldResult, error)
	// AdoptModel records the gallery origin of a model installed by an
	// earlier release (state unknown, reason legacy). galleryName and entry
	// are optional; a refusal lists the candidates.
	AdoptModel(ctx context.Context, name, galleryName, entry string) (*ModelAdoptResult, error)

	// ---- Previous versions ----
	// ListPreviousVersions lists the previous version kept of each backend
	// and model, and whether the server can go back to it.
	ListPreviousVersions(ctx context.Context) (*previousversions.List, error)
	// RollBack queues the roll back of a backend or a model (kind).
	RollBack(ctx context.Context, kind, name string) (jobID string, err error)
	// DeletePreviousVersion deletes the kept version of a backend or a model.
	DeletePreviousVersion(ctx context.Context, kind, name string) error
	// ReleaseBackendHold lets the automatic updates move a rolled-back
	// backend again. SetModelHold does it for a model.
	ReleaseBackendHold(ctx context.Context, name string) error

	// ---- System ----
	SystemInfo(ctx context.Context) (*SystemInfo, error)
	ListNodes(ctx context.Context) ([]Node, error)
	ListScheduling(ctx context.Context) ([]ModelSchedulingConfig, error)
	GetScheduling(ctx context.Context, modelName string) (*ModelSchedulingConfig, error)
	SetScheduling(ctx context.Context, req SetSchedulingRequest) (*ModelSchedulingConfig, error)
	DeleteScheduling(ctx context.Context, modelName string) error
	// SetNodeVRAMBudget sets (or, with an empty budget, clears) a federated
	// node's VRAM allocation cap as a sticky admin override. Only meaningful
	// in distributed mode; single-process clients report it as unavailable.
	SetNodeVRAMBudget(ctx context.Context, nodeID, budget string) error
	// SetNodeLimits sets the per-node overrides of the memory settings, or
	// with Reset clears all of them, and returns the effective limits.
	// Only meaningful in distributed mode.
	SetNodeLimits(ctx context.Context, req SetNodeLimitsRequest) (*NodeLimits, error)
	// DrainNode drains a node (action drain) or resumes a draining one
	// (action resume). A drain keeps the node's replicas serving until
	// replacements load elsewhere, unless Force.
	DrainNode(ctx context.Context, req DrainNodeRequest) (*NodeDrain, error)
	// SetModelMemoryPolicy changes the memory settings (Settings > Models in
	// memory). In distributed mode they apply to every frontend and node.
	SetModelMemoryPolicy(ctx context.Context, req ModelMemoryPolicy) error
	VRAMEstimate(ctx context.Context, req VRAMEstimateRequest) (*vram.EstimateResult, error)
	// ParseEngineCommand reads a pasted command line of an engine (for
	// example llama-cpp) into model config keys. It only tokenises the text;
	// nothing is run.
	ParseEngineCommand(ctx context.Context, engine, command string) (*enginesettings.ParseResult, error)
	// PreviewEngineCommand writes the command line of an engine for a
	// partial model config. The text is for display only.
	PreviewEngineCommand(ctx context.Context, engine string, config enginesettings.Config) (*enginesettings.BuildResult, error)

	// ---- State ----
	// ToggleModelState accepts modeladmin.ActionEnable / ActionDisable.
	ToggleModelState(ctx context.Context, name string, action modeladmin.Action) error
	// ToggleModelPinned accepts modeladmin.ActionPin / ActionUnpin.
	ToggleModelPinned(ctx context.Context, name string, action modeladmin.Action) error

	// ---- Branding / whitelabeling ----
	// GetBranding returns the configured instance branding (name, tagline,
	// asset URLs).
	GetBranding(ctx context.Context) (*Branding, error)
	// SetBranding updates the text branding fields. Asset uploads are not
	// exposed over MCP — admins use the Settings UI for binary files.
	SetBranding(ctx context.Context, req SetBrandingRequest) (*Branding, error)
	// GetPromptCache reports the disk prompt cache: size, free disk,
	// effective cap and state of each node, and the size of each model.
	GetPromptCache(ctx context.Context) (*PromptCacheStatus, error)
	// ClearPromptCache deletes the disk prompt cache of one model, or of
	// every model when model is empty.
	ClearPromptCache(ctx context.Context, model string) (*PromptCacheClearResult, error)

	// StorageStatus reports the storage reclaim state of every category:
	// enabled, bytes used, limits, free disk, and the last deletions.
	StorageStatus(ctx context.Context) (*StorageStatus, error)
	// StorageReclaim plans, and when dryRun is false runs, a reclaim of one
	// category (models, outputs or staging).
	StorageReclaim(ctx context.Context, category string, dryRun bool, incoming int64) (*StoragePlan, error)

	// NodeStorageStatus reports the storage reclaim of one worker node.
	NodeStorageStatus(ctx context.Context, nodeID string) (*NodeStorage, error)
	// SetNodeStorageLimits sets or clears the storage reclaim override of a
	// worker node.
	SetNodeStorageLimits(ctx context.Context, req SetNodeStorageLimitsRequest) (*NodeStorage, error)
	// ReclaimNodeStorage plans, and when dryRun is false runs, a reclaim of
	// one category (models or staging) of a worker node.
	ReclaimNodeStorage(ctx context.Context, nodeID, category string, dryRun bool) (*NodeStoragePlan, error)

	// ---- Shared folders ----
	// ListSharedFolders returns every shared folder with its members.
	ListSharedFolders(ctx context.Context) ([]SharedFolder, error)
	CreateSharedFolder(ctx context.Context, name string) (*SharedFolder, error)
	RenameSharedFolder(ctx context.Context, id int64, name string) (*SharedFolder, error)
	// DeleteSharedFolder moves the folder to the trash; RestoreSharedFolder
	// with the returned undo_rev brings it back with its members.
	DeleteSharedFolder(ctx context.Context, id int64) (*SharedFolderRemoved, error)
	RestoreSharedFolder(ctx context.Context, rev int64) (*SharedFolder, error)
	// SetSharedFolderMember adds a member or changes its mode (read or write).
	SetSharedFolderMember(ctx context.Context, id int64, member, mode string) (*SharedFolder, error)
	RemoveSharedFolderMember(ctx context.Context, id int64, member string) (*SharedFolder, error)
	ListSharedFolderEvents(ctx context.Context, limit int) ([]SharedFolderEvent, error)

	// ---- Built-in chat tools ----

	// ListChatTools lists the built-in chat tools an add-on may replace (bash
	// on this machine, the web tools): on or off, who serves each, the add-ons
	// that replace it, and for bash the mode of chats_host_exec. It also lists
	// the built-in skills that installed add-ons replace, with who serves each.
	ListChatTools(ctx context.Context) (ChatBuiltinToolList, error)
	// ListHostExecEvents reads the audit of the commands the chats' built-in
	// bash ran on this machine, newest first.
	ListHostExecEvents(ctx context.Context, limit int) ([]HostExecEvent, error)

	// ---- Sandbox network ----

	// GetChatEgress returns the settings of the network of the chats' Sandbox
	// commands in force, the package registries and the counts of the last
	// 24 hours.
	GetChatEgress(ctx context.Context) (*ChatEgress, error)
	// ListEgressEvents reads the audit of the Sandbox network requests,
	// newest first.
	ListEgressEvents(ctx context.Context, q EgressEventsQuery) ([]EgressEvent, error)
	// SetChatEgressCeiling sets chats_egress_ceiling: off, registries or all.
	// The private-network switch is not here: its typed confirmation is a
	// person's act in Settings.
	SetChatEgressCeiling(ctx context.Context, ceiling string) (*ChatEgress, error)

	// ---- Usage / billing ----

	// GetWorkerHistory returns the stored daily history of one worker, of the
	// cluster, or of this machine.
	GetWorkerHistory(ctx context.Context, q WorkerHistoryQuery) (*WorkerHistory, error)

	// GetUsageStats returns aggregated token usage. In single-user
	// no-auth mode this reports the synthetic local user's usage. The
	// implementation enforces "admin required to query other users".
	GetUsageStats(ctx context.Context, q UsageStatsQuery) (*UsageStats, error)

	// ---- PII filter ----
	// GetPIIEvents returns recent redaction events. Implementation
	// enforces "admin required" when auth is on. The regex pattern tools
	// were removed — detection policy lives on each detector model's
	// pii_detection block, managed via the model-config tools.
	GetPIIEvents(ctx context.Context, q PIIEventsQuery) ([]PIIEvent, error)

	// ---- Middleware admin ----
	// GetMiddlewareStatus returns the aggregated state surfaced on the
	// /app/middleware page: active PII patterns, per-model resolved
	// enabled state, recent event count, router placeholder.
	GetMiddlewareStatus(ctx context.Context) (*MiddlewareStatus, error)

	// ---- Router (intelligent routing) ----
	// GetRouterDecisions returns recent routing decisions for the
	// /app/middleware Routing tab and for agent-driven introspection.
	// Admin-required when auth is on.
	GetRouterDecisions(ctx context.Context, q RouterDecisionsQuery) ([]RouterDecision, error)

	// GetRouterCorpusStats reports a knn router's corpus size and
	// per-label counts — counts only, texts are never exposed.
	GetRouterCorpusStats(ctx context.Context, routerModel string) (*RouterCorpusStats, error)

	// SeedRouterCorpus adds labelled exemplars to a knn router's
	// corpus (embedded server-side, persisted, indexed immediately).
	SeedRouterCorpus(ctx context.Context, req RouterCorpusSeedRequest) (*RouterCorpusSeedResult, error)

	// ClearRouterCorpus wipes a knn router's corpus — file and live
	// index.
	ClearRouterCorpus(ctx context.Context, routerModel string) (*RouterCorpusClearResult, error)

	// ---- Distributed carrier weights ----
	// GetCarrierWeights reads the weights that break a tie between equally fit
	// nodes reached over NATS, WebSocket or P2P.
	GetCarrierWeights(ctx context.Context) (*CarrierWeightsInfo, error)
	// SetCarrierWeights changes some or all of the weights and returns the
	// weights in force. A weight left out stays as it is.
	SetCarrierWeights(ctx context.Context, req SetCarrierWeightsRequest) (*CarrierWeightsInfo, error)

	// ---- P2P ----
	// GetP2PStatus reports the mode and state of the P2P layer.
	GetP2PStatus(ctx context.Context) (*P2PStatusInfo, error)
	// ListP2PDevices lists the paired devices with how each one is
	// connected. Needs P2P mode share.
	ListP2PDevices(ctx context.Context) ([]P2PDeviceInfo, error)
	// ListP2PInvites lists the invites and their state, never the links.
	ListP2PInvites(ctx context.Context) ([]P2PInviteInfo, error)
	// ListP2PRelays lists the relays the server knows.
	ListP2PRelays(ctx context.Context) ([]P2PRelayInfo, error)
	// GetP2PRelayLimits reads the limits of one relay.
	GetP2PRelayLimits(ctx context.Context, id string) (*P2PRelayLimitsInfo, error)
	// SetP2PRelayLimits changes the limits of a relay this server administers.
	SetP2PRelayLimits(ctx context.Context, id string, req SetP2PRelayLimitsRequest) (*P2PRelayLimitsInfo, error)
	// GetP2PUserPairing reads the setting p2p_user_pairing.
	GetP2PUserPairing(ctx context.Context) (*P2PUserPairingInfo, error)
	// SetP2PUserPairing changes the setting p2p_user_pairing.
	SetP2PUserPairing(ctx context.Context, req SetP2PUserPairingRequest) (*P2PUserPairingInfo, error)

	// ListUserAddons reads the users, the add-ons each may use and the
	// installed add-ons.
	ListUserAddons(ctx context.Context) (*UserAddonAccessList, error)
	// SetUserAddons replaces the add-ons one user may use.
	SetUserAddons(ctx context.Context, req SetUserAddonsRequest) (*SetUserAddonsResult, error)
	// RevokeP2PDevice revokes a paired device: it is cut off at once.
	RevokeP2PDevice(ctx context.Context, id string) error
	// CancelP2PInvite cancels a pending invite.
	CancelP2PInvite(ctx context.Context, id string) error
	// ListP2PSplitWorkers lists the llama.cpp RPC and MLX workers that lend
	// their memory to this server. Needs P2P mode share.
	ListP2PSplitWorkers(ctx context.Context) ([]P2PSplitWorkerInfo, error)
	// SetP2PSplitSlowPath uses a split worker over a relayed path ("Use
	// anyway") or stops using it there.
	SetP2PSplitSlowPath(ctx context.Context, id string, allow bool) (*P2PSplitWorkerInfo, error)
	// SetP2PSplitNode attaches a split worker to a backend node of the
	// cluster, or to this server with an empty node ID.
	SetP2PSplitNode(ctx context.Context, id, nodeID string) (*P2PSplitWorkerInfo, error)
	// SetNodeSplitServer declares a backend node a split server, or clears
	// the declaration, which detaches its split workers.
	SetNodeSplitServer(ctx context.Context, nodeID string, on bool) (*NodeSplitServer, error)

	// ---- Failover chains ----
	// ListFailoverChains reports every configured failover chain, its
	// currently active target, and the health of each target.
	ListFailoverChains(ctx context.Context) ([]FailoverChainInfo, error)
	// PinFailoverTarget forces chain to serve every request from target,
	// regardless of health, until unpinned.
	PinFailoverTarget(ctx context.Context, chain, target string) error
	// UnpinFailoverTarget removes chain's pin so health decides the
	// active target again.
	UnpinFailoverTarget(ctx context.Context, chain string) error

	// ---- Federation ----
	// GetFederation lists the LocalAI instances that can serve a group
	// (this server and the remotes of kind localai) and the groups: model
	// names served by several instances.
	GetFederation(ctx context.Context) (*FederationInfo, error)
	// ManageFederationGroup creates, updates, deletes, drains or undrains a
	// group. It returns the group as it is after the change, nil after a
	// delete.
	ManageFederationGroup(ctx context.Context, req FederationGroupAction) (*FederationGroupInfo, error)

	// ---- Plugins (Claude Code plugin format) ----
	// They act as the acting user, with the rights of the plugins API:
	// browsing, the user's own text-only installs and the user's switch for
	// anyone; marketplaces and installs for everyone for administrators.
	ListPluginMarketplaces(ctx context.Context) ([]PluginMarketplace, error)
	AddPluginMarketplace(ctx context.Context, source, ref, id string) (*PluginMarketplace, error)
	RefreshPluginMarketplace(ctx context.Context, id string) (*PluginMarketplace, error)
	BrowsePlugins(ctx context.Context, q PluginBrowseQuery) (*PluginCatalog, error)
	ListPluginInstalls(ctx context.Context, all bool) ([]PluginInstall, error)
	// InstallPlugin fetches and checks the plugin (inspect), then queues the
	// install of exactly what was checked. A plugin that runs code fails with
	// an error that matches ErrPluginNeedsBrowser: only the administrator's
	// browser session installs it.
	InstallPlugin(ctx context.Context, plugin, scope string) (*PluginInstallResult, error)
	// CheckPluginUpdate previews the update of one install. It applies
	// nothing.
	CheckPluginUpdate(ctx context.Context, installID string) (*PluginUpdateCheck, error)
	// SetPluginEnabled turns an install on or off for the acting user. It
	// never accepts code: an install that gained code fails with
	// ErrPluginNeedsReenable.
	SetPluginEnabled(ctx context.Context, installID string, on bool) (*PluginState, error)
	RemovePlugin(ctx context.Context, installID string) error

	// ---- Client (inference) ----
	// These run inference through the LocalAI API as the acting user, so the
	// route's permission, the model allow-list and the quota apply. Files
	// are references that a FileStore resolves; results are written there.
	GenerateImage(ctx context.Context, req GenerateImageRequest) (*ImageResult, error)
	EditImage(ctx context.Context, req EditImageRequest) (*ImageResult, error)
	Speak(ctx context.Context, req SpeakRequest) (*AudioResult, error)
	TranscribeAudio(ctx context.Context, req TranscribeAudioRequest) (*TranscriptResult, error)
	DescribeImage(ctx context.Context, req DescribeImageRequest) (*DescribeImageResult, error)
	Embed(ctx context.Context, req EmbedRequest) (*EmbedResult, error)
	Detect(ctx context.Context, req DetectRequest) (*DetectResult, error)
	Rerank(ctx context.Context, req RerankRequest) (*RerankResult, error)
	// ListModels lists the models the acting user may use, with their
	// capabilities. It goes through the API as that user, so the model
	// allow-list applies, and it carries no paths or settings. Unlike
	// ListInstalledModels (an administrator's view of the config), it works for
	// every user.
	ListModels(ctx context.Context, req ListModelsRequest) (*ModelList, error)
	GenerateVideo(ctx context.Context, req GenerateVideoRequest) (*VideoResult, error)
	GenerateSound(ctx context.Context, req GenerateSoundRequest) (*AudioResult, error)
	UpscaleImage(ctx context.Context, req UpscaleImageRequest) (*ImageResult, error)
	TransformAudio(ctx context.Context, req TransformAudioRequest) (*TransformAudioResult, error)
	VerifyVoice(ctx context.Context, req VoiceVerifyRequest) (*VerifyResult, error)
	IdentifyVoice(ctx context.Context, req IdentifyVoiceRequest) (*IdentifyResult, error)
	VerifyFace(ctx context.Context, req VerifyFaceRequest) (*VerifyResult, error)
	IdentifyFace(ctx context.Context, req IdentifyFaceRequest) (*IdentifyResult, error)

	// The voice profiles of the acting user (the voice_profile tool). They
	// go through the profile routes as that user, so the ownership rules of
	// the API apply: a user lists, uses and deletes their own profiles and
	// the instance-wide ones an administrator holds. CreateVoiceProfile
	// refuses unless the context carries the consent of a person
	// (WithVoiceConsent).
	ListVoiceProfiles(ctx context.Context) ([]VoiceProfile, error)
	CreateVoiceProfile(ctx context.Context, req CreateVoiceProfileRequest) (*VoiceProfile, error)
	DeleteVoiceProfile(ctx context.Context, id string) error

	// Projects runs one action of the projects tool for the acting user. It
	// goes through the project routes of the chats API, so the ownership
	// rules of the API apply: a user reaches their own projects and chats only.
	Projects(ctx context.Context, req ProjectsRequest) (*ProjectsResult, error)
}
