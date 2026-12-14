// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/artifacts"
	"github.com/mudler/LocalAI/core/services/addons/backendlib"
	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/modelsprobe"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/resources"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/jsonorder"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

func (a *Application) AddonGateway() *gateway.Gateway { return a.addonGateway }

// AddonToolProvider binds the tools of installed addons to the principal of a
// chat request. It is nil when the host has no addon gateway: the chat
// handler then rejects an opt-in with a typed error. The provider reads the
// ownership mode from configuration, never from a request.
func (a *Application) AddonToolProvider() *mcpTools.AddonToolProvider {
	if a.addonGateway == nil {
		return nil
	}
	return mcpTools.NewAddonToolProvider(addontools.NewToolAdapter(a.addonToolBackend()).WithToolLimit(a.addonToolLimit), a.AddonOwnershipMode())
}

// Keep dispatch, selection and confirmation on the gateway. Only discovery
// is narrowed: admin visibility of an installed app is not access to its tools.
type addonToolBackend struct {
	*gateway.Gateway
	discovery gateway.Discovery
}

func (a *Application) addonToolBackend() addonToolBackend {
	return addonToolBackend{a.addonGateway, a.addonDiscovery()}
}

func (b addonToolBackend) Apps(ctx context.Context, actor contract.Actor) (apps.List, error) {
	if b.discovery == nil {
		return apps.List{}, gateway.ErrUnavailable
	}
	list, err := b.discovery.Apps(ctx, actor)
	if err != nil {
		return apps.List{}, err
	}
	var visible []apps.App
	for _, app := range list.Apps {
		if list.ToolAccess[app.ID] {
			visible = append(visible, app)
		}
	}
	return apps.List{Apps: visible}, nil
}

// AddonHostOps is the host operation channel of the add-on supervisor, or nil
// when this process offers none.
func (a *Application) AddonHostOps() *addonruntime.HostOps { return a.addonHostOps }

// addonAuthority is what every reader of add-on host operation grants asks:
// the broker on each call, the manager at admission, and the tool filters. It
// is the Authority set with SetAddonAuthority, and until one is set, the
// startup policy of the deployment, which never changes.
func (a *Application) addonAuthority() hostops.Authority {
	a.addonAuthorityOnce.Do(func() {
		if a.hostAuthority == nil {
			a.hostAuthority = a.buildAddonAuthority()
		}
	})
	return a.hostAuthority
}

// SetAddonGrantStore sets the store of UI grants that the add-on manager
// writes at install and upgrade. Call it once, before the add-on manager starts.
func (a *Application) SetAddonGrantStore(s addons.GrantStore) { a.addonGrantStore = s }

// AddonOperationCompleted reports whether a lifecycle operation completed in
// the owner's journal. An Authority that counts pending grants only after their
// operation completed calls this late-bound, since it is built before the
// manager. It never blocks on the manager lock.
func (a *Application) AddonOperationCompleted(operationID string) bool {
	return a.addonManager != nil && a.addonManager.OperationCompleted(operationID)
}

// SetAddonAuthority sets the Authority of the add-on host operations. It must
// be called once, before the add-on manager starts; a later call is ignored,
// so a grant never changes the rule by which it is checked.
func (a *Application) SetAddonAuthority(auth hostops.Authority) {
	a.addonAuthorityOnce.Do(func() { a.hostAuthority = auth })
}

// installedAddonIDs lists the add-ons the owner knows, or none in a process
// without the add-on manager.
func (a *Application) installedAddonIDs() []string {
	if a.addonManager == nil {
		return nil
	}
	ids, err := a.addonManager.InstalledIDs(context.Background())
	if err != nil {
		return nil
	}
	return ids
}

// newAddonHostOps builds the host operation broker for the supervisor of the
// owner. A frontend without the add-on manager builds nothing, so the channel
// fails closed. The broker exists whenever the manager does, even when no
// grant exists yet: a grant made later applies to the next call, with no
// restart. What an add-on may call is the Authority; no manifest or request can
// add to it.
func (a *Application) newAddonHostOps(m *addons.Manager, limits contract.Limits) *addonruntime.HostOps {
	if m == nil {
		return nil
	}
	in := hostops.NewInFlight()
	broker := hostops.New(in, addonFeatureCheck(a.authDB), limits)
	broker.SetAdminCheck(addonAdminCheck(a.authDB))
	broker.SetSystemAdminCheck(addonSystemAdminCheck(a.authDB, a.AddonOwnershipMode()))
	broker.DisableSystem(addonSystemRefusal(a.applicationConfig))
	broker.SetCandidate(m.CandidateGeneration)
	// The install checks the verified manifest against what this deployment can run.
	m.SetOperationRefusal(broker.OperationRefusal)
	return &addonruntime.HostOps{Broker: broker, InFlight: in, Authority: a.addonAuthority()}
}

// RegisterAddonEngineJobs registers the engine job operations with the services
// the routes use. The broker is built at startup and the services after it, so
// the HTTP setup calls this once they exist. A frontend without the broker has
// nothing to register, and the channel then fails closed.
func (a *Application) RegisterAddonEngineJobs(ft hostops.FineTuner, q hostops.Quantizer, backends hostops.BackendLister) error {
	if a.addonHostOps == nil {
		return nil
	}
	return hostops.RegisterEngineJobs(a.addonHostOps.Broker, ft, q, backends)
}

// RegisterAddonEngineProgress registers the progress and stop operations over
// the same services as RegisterAddonEngineJobs. The sources are wrapped in the
// bounded-wait reader here; a nil source registers nothing for its kind.
func (a *Application) RegisterAddonEngineProgress(ft, q hostops.ProgressSource) error {
	if a.addonHostOps == nil {
		return nil
	}
	var ftp, qp hostops.Progresser
	if ft != nil {
		ftp = hostops.NewProgresser(ft)
	}
	if q != nil {
		qp = hostops.NewProgresser(q)
	}
	return hostops.RegisterEngineProgress(a.addonHostOps.Broker, ftp, qp)
}

// RegisterAddonEngineModels registers the model registration operations over
// the fine-tuning and quantization services. A nil source registers nothing
// for its kind.
func (a *Application) RegisterAddonEngineModels(ex hostops.Exporter, im hostops.Importer) error {
	if a.addonHostOps == nil {
		return nil
	}
	// The owner writes the exports, so it refuses them while its models path
	// does not hold its probe.
	ok := a.ownerProbeCurrent
	if ex != nil {
		ex = guardedExporter{Exporter: ex, ok: ok}
	}
	if im != nil {
		im = guardedImporter{Importer: im, ok: ok}
	}
	return hostops.RegisterEngineModels(a.addonHostOps.Broker, ex, im)
}

// RegisterAddonEngineDatasets registers the inline dataset operation over the
// fine-tuning dataset store. A nil store registers nothing.
func (a *Application) RegisterAddonEngineDatasets(ds hostops.DatasetStore) error {
	if a.addonHostOps == nil {
		return nil
	}
	return hostops.RegisterEngineDatasets(a.addonHostOps.Broker, ds)
}

// addonDataDir is the data directory of an add-on as this process reaches it,
// "" when no add-on runs here. An add-on in WSL 2 keeps its data in the file
// system of its distribution; the supervisor knows the path this host reaches.
func (a *Application) addonDataDir(id string) string {
	if a.addonHostDataDir != nil {
		if d := a.addonHostDataDir(id); d != "" {
			return d
		}
	}
	if a.addonDataRoot == "" {
		return ""
	}
	return filepath.Join(a.addonDataRoot, id)
}

// RegisterAddonWorkspace registers the workspace operations over the files of
// the chats. It registers nothing when this process has no host operation
// channel, no add-on runs here, or the files are off.
func (a *Application) RegisterAddonWorkspace(f *files.Service) error {
	if a.addonHostOps == nil || a.addonDataRoot == "" || !f.Available() {
		return nil
	}
	return hostops.RegisterWorkspace(a.addonHostOps.Broker, &hostops.WorkspaceHost{
		Store:     f.Store(),
		Principal: func(actor contract.Actor) string { return addonWorkspacePrincipal(a.authDB != nil)(actor) },
		DataDir:   a.addonDataDir,
		// The chats service is built after the broker: it is looked up at
		// each call. A chat's call gets the chat's access, so a chat whose
		// agent has a folder reaches only that folder through an add-on;
		// without the chats service a call is refused.
		Access: func(ctx context.Context, principal, chat string) (session.Access, error) {
			if svc := a.StudioService(); svc != nil {
				return svc.AddonAccess(ctx, principal, chat)
			}
			return session.Access{}, errors.New("the chats service is not running")
		},
		Chat: func(ctx context.Context, principal, rid string) string {
			if svc := a.StudioService(); svc != nil {
				return svc.ChatOfAction(ctx, principal, rid)
			}
			return ""
		},
		// A file that a tool published to the chat is outside the user's
		// folders. The actor carries the user and the chat of the call, and
		// the store opens only the outputs of that chat.
		Outputs: func(ctx context.Context, actor workspace.Actor, guest string) (io.ReadCloser, int64, bool, error) {
			if !strings.HasPrefix(guest, files.OutputPrefix) {
				return nil, 0, false, nil
			}
			rd, node, err := f.OpenOutput(ctx, actor, guest)
			if err != nil {
				return nil, 0, true, err
			}
			return rd, node.Size, true, nil
		},
		// The folder of the chat of an import that names it (the apply of
		// a chat's write tool that declares chatFiles, or an action).
		ChatFolder: func(ctx context.Context, principal, chat string) (string, error) {
			if svc := a.StudioService(); svc != nil {
				return svc.AddonChatFolder(ctx, principal, chat)
			}
			return "", errors.New("the chats service is not running")
		},
		ChatFilesChanged: func(_ context.Context, principal, chat string) {
			if svc := a.StudioService(); svc != nil {
				svc.AnnounceChatFiles(principal, chat)
			}
		},
	})
}

// addonWorkspacePrincipal maps an add-on actor to the owner of the files.
// Without accounts the chats and the Files page use the anonymous principal,
// so the synthetic local-owner actor must land there too, or the add-ons would
// work in a home the user never sees. With accounts the local-owner actor is
// no person: it has no files, and the workspace operations refuse it rather
// than share one account's home. An empty answer means refuse.
func addonWorkspacePrincipal(hasAccounts bool) func(contract.Actor) string {
	return func(actor contract.Actor) string {
		if actor.UserID == "" || actor.UserID == auth.AddonLocalOwnerID {
			if hasAccounts {
				return ""
			}
			return studio.AnonymousPrincipal
		}
		return actor.UserID
	}
}

// addonFeatureCheck answers whether an active account holds a feature, with
// the same rule as the route middleware. Without an account database, or for
// an account that is not active, the answer is no.
func addonFeatureCheck(db *gorm.DB) func(userID, feature string) bool {
	return func(userID, feature string) bool {
		ok, err := addonFeatureAccess(db, userID, feature)
		return err == nil && ok
	}
}

// addonFeatureAccess is addonFeatureCheck for a caller that must tell a refusal
// from a database that could not answer.
func addonFeatureAccess(db *gorm.DB, userID, feature string) (bool, error) {
	if db == nil || userID == "" {
		return false, nil
	}
	var u auth.User
	err := db.Where("id = ? AND status = ?", userID, auth.StatusActive).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return auth.FeatureAccess(db, &u, feature)
}

// addonAdminCheck answers whether an actor is an administrator. With an account
// database the role of the active account decides in every mode, with the rule
// of the admin routes (auth.RequireAdmin); a local-owner actor is not an
// administrator by mode alone. Without an account database there are no roles,
// so the local owner of the install is the administrator and no other actor is.
func addonAdminCheck(db *gorm.DB) func(actor contract.Actor) bool {
	return func(actor contract.Actor) bool {
		if db == nil {
			return actor.Mode == "local-owner"
		}
		if actor.UserID == "" {
			return false
		}
		var u auth.User
		if db.Where("id = ? AND status = ?", actor.UserID, auth.StatusActive).First(&u).Error != nil {
			return false
		}
		return u.Role == auth.RoleAdmin
	}
}

// addonSystemAdminCheck answers whether the actor of a live call may run a
// System operation: an administrator at a host surface (confirmPerson), so
// never an API key or the credential of a chat turn or an unattended run. This
// is stricter than the admin routes, which take the role of the account and do
// not apply the role of an API key. With sign-in off there are no accounts and
// every request is the one local owner, who is the administrator. With
// accounts, a local-owner actor names none of them, so it is refused.
func addonSystemAdminCheck(db *gorm.DB, mode string) func(actor contract.Actor) bool {
	person := confirmPerson(mode)
	return func(actor contract.Actor) bool {
		if !person(actor) {
			return false
		}
		if db == nil {
			return mode == auth.AddonModeLocalOwner && auth.ValidateLocalOwnerActor(actor) == nil
		}
		return mode == auth.AddonModeNamedUser && auth.ValidateAddonActor(context.Background(), db, actor, true) == nil
	}
}

// addonSystemRefusal is why this deployment runs no node-bound System
// operation, or "".
// They change the one node they run on, as the preinstall file does.
func addonSystemRefusal(c *config.ApplicationConfig) string {
	if c.Distributed.Enabled || c.Addons.IsFrontend() || c.Addons.DedicatedOwner {
		return "this operation works on a single node only: it is not available in distributed mode or with separate add-on roles"
	}
	return ""
}

// AddonPolicy is the owner-local resource policy. It is nil on frontends and on
// hosts without the addon transport, which then deny every resource.
func (a *Application) AddonPolicy() *policy.Policy { return a.addonPolicy }

// AddonOwnershipMode is the configured ownership mode. Named-user is the
// default; local-owner exists only when the deployment asked for it.
func (a *Application) AddonOwnershipMode() string {
	if m := a.applicationConfig.Addons.OwnershipMode; m != "" {
		return m
	}
	return auth.AddonModeNamedUser
}

// addonStatus is the manager view that creation authority consults.
type addonStatus interface {
	Status(ctx context.Context, id string) (addons.Status, error)
}

// addonCreateAuthority lets an actor create a resource only for an addon the
// actor may use (access, nil for everyone) that is installed and enabled on the
// owner, with no lifecycle change in flight. The access check comes first, so a
// refused add-on answers like one that is not there. A manager or a check that
// cannot answer is unavailable, never a grant.
func addonCreateAuthority(status addonStatus, revalidate func(context.Context, contract.Actor) error, access auth.AddonAccess) func(context.Context, contract.Actor, string) error {
	return func(ctx context.Context, actor contract.Actor, addonID string) error {
		if status == nil || revalidate == nil {
			return gateway.ErrForbidden
		}
		if err := revalidate(ctx, actor); err != nil {
			return err
		}
		if access != nil {
			if err := access(ctx, actor, addonID); err != nil {
				return gateway.ClassifyCheck(err)
			}
		}
		s, err := status.Status(ctx, addonID)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("addon status: %w: %w", gateway.ErrUnavailable, err)
		}
		if !s.Installed || !s.DesiredEnabled || !s.StartEligible {
			return gateway.ErrForbidden
		}
		return nil
	}
}

// confirmCredential says which credentials may confirm a proposal: the
// browser session or the local owner, as before, and the credential of a chat
// turn. An API key and an MCP session never can.
func confirmCredential(mode string) func(contract.Actor) bool {
	return func(a contract.Actor) bool {
		if a.CredentialID == auth.AddonChatsCredential {
			return mode == auth.AddonModeNamedUser && a.Mode == auth.AddonModeNamedUser
		}
		if mode == auth.AddonModeLocalOwner {
			return a.CredentialID == auth.AddonLocalOwnerID
		}
		id, ok := strings.CutPrefix(a.CredentialID, "session:")
		return ok && id != ""
	}
}

// confirmPerson says which credentials stand for a person at a host surface:
// confirmCredential without the credential of a chat turn.
func confirmPerson(mode string) func(contract.Actor) bool {
	inner := confirmCredential(mode)
	return func(a contract.Actor) bool {
		return a.CredentialID != auth.AddonChatsCredential && inner(a)
	}
}

func (a *Application) startAddonGateway() error {
	cfg := a.applicationConfig.Addons
	if cfg.Transport == nil {
		return nil
	}
	mode := a.AddonOwnershipMode()
	if mode == auth.AddonModeNamedUser && a.authDB == nil {
		return gateway.ErrForbidden
	}
	c := *cfg.Transport
	if c.InstanceID != cfg.InstanceID || c.OwnerID != cfg.OwnerID || c.OwnerAddress != cfg.OwnerAddress {
		return gateway.ErrForbidden
	}
	carrier, e := gateway.NewCarrier(c)
	if e != nil {
		return e
	}
	if mode == auth.AddonModeLocalOwner {
		xlog.Warn(localOwnerWarning)
	}
	account := auth.AccountRevalidate(a.authDB, mode)
	g := &gateway.Gateway{Transfers: a.transfers(), Limits: c.Limits, Manager: a.addonManager, ConnectorAuthority: connectorAuthority{a}, Revalidate: auth.AddonRevalidate(a.authDB, mode),
		// The sharing calls of the kinds that are not add-ons check the
		// account alone; the policy adds the feature the kind names.
		RevalidateAccount: func(ctx context.Context, actor contract.Actor) error { return account(ctx, actor, "") }}
	g.PublisherAdmin = func(ctx context.Context, actor contract.Actor) error {
		return auth.ValidateAddonActor(ctx, a.authDB, actor, true)
	}
	if mode == auth.AddonModeLocalOwner && a.authDB != nil {
		// Reminders are set by each account, so a test names its person.
		g.ReminderPerson = auth.AddonRevalidate(a.authDB, auth.AddonModeNamedUser)
	}
	if cfg.InstanceID != cfg.OwnerID {
		g.Forward = carrier
		a.addonGateway = g
		// The frontend installs backends on its own node and takes the
		// resolved plan from the owner.
		a.backendLibrary = &backendlib.Installer{
			Remote: remoteBackends{a}, SystemState: a.applicationConfig.SystemState, ModelLoader: a.modelLoader,
			MaxBytes: cfg.BackendMaxBytes, RequireIntegrity: a.applicationConfig.RequireBackendIntegrity,
		}
		go a.runLibraryRefresh(a.applicationConfig.Context)
		// A frontend shows the branding layer of the owner, from memory.
		remote := brandlayer.NewRemote(a.fetchBranding)
		a.applicationConfig.BrandingLayer = remote
		go remote.Run(a.applicationConfig.Context)
		go a.runModelsProbe(a.applicationConfig.Context)
		return nil
	}
	g.AllowAppTools = addonToolPolicy(a.addonAuthority(), account)
	// The per-user add-on check runs here, on the owner, for the calls of
	// every frontend: a frontend forwards and never asks it.
	access := auth.NewAddonAccess(a.authDB, mode)
	g.Access = access
	g.ReminderTester = addonReminderTester{a}
	// A change of a user's add-ons, saved on any frontend, stops the user's
	// work here, where it runs. Only named accounts have such a list.
	if a.authDB != nil && mode == auth.AddonModeNamedUser {
		g.AccessRevoker = addonAccessRevoker{db: a.authDB, stop: a.stopUserAddon}
	}
	if a.addonManager != nil {
		g.PublisherStore = a.addonManager.PublisherStore()
	}
	g.HostSettings = a.addonHostSettings
	g.Credentials = credentialSource{a}
	// Frontends read the layer from the owner. A nil manager must not become
	// a non-nil interface: the owner would then advertise a route it cannot serve.
	if a.addonBranding != nil {
		g.Branding = a.addonBranding
	}
	g.HostSettingsAdmin = func(ctx context.Context, actor contract.Actor) error {
		if mode == auth.AddonModeLocalOwner {
			return auth.ValidateLocalOwnerActor(actor)
		}
		return auth.ValidateAddonActor(ctx, a.authDB, actor, true)
	}
	if e := a.wireExecutionBinding(g); e != nil {
		return e
	}
	if e := a.wireHostGrantsOwner(g); e != nil {
		return e
	}
	// The OAuth logins of connections and the OAuth clients of add-ons are
	// served here, where the descriptors are read; frontends forward them.
	// The connector service can start after the gateway, so it is read at
	// call time.
	g.OAuthOwner = studio.OAuthOwner{
		Connectors: a.studioConnectorsHook.Load,
		Principal:  addonWorkspacePrincipal(a.authDB != nil),
		Admin:      g.HostSettingsAdmin,
	}
	// Only the owner holds the policy store. Other frontends reach it through the
	// gateway, and without it the gateway keeps denying every resource.
	if !filepath.IsAbs(cfg.Root) || cfg.ListenAddress == "" {
		return gateway.ErrForbidden
	}
	store, e := policy.OpenStore(filepath.Join(cfg.Root, "policy"), policy.Mode(mode))
	if e != nil {
		return e
	}
	// Proposals are durable beside the policy store and held only here. The
	// broker is the policy's proposal invalidator, so a revocation cancels the
	// pending proposals of that user before it is acknowledged.
	brokerOpts := policy.BrokerOptions{}
	brokerOpts.DeliverOutput = func(ctx context.Context, actor contract.Actor, b hostops.Binding, op, addon, tool, resource string, payload json.RawMessage) error {
		svc := a.StudioService()
		if svc == nil || !b.Valid() || addonWorkspacePrincipal(a.authDB != nil)(actor) != b.Principal {
			return gateway.ErrForbidden
		}
		return svc.RecordOutputResult(ctx, b.Principal, b.ChatID, op, addontools.HeldOutputResult(addon, tool, op, resource, payload))
	}
	brokerOpts.NoteApplied = func(ctx context.Context, actor contract.Actor, b hostops.Binding, op, addon, tool, resource string, payload json.RawMessage) error {
		svc := a.StudioService()
		if svc == nil || !b.Valid() || addonWorkspacePrincipal(a.authDB != nil)(actor) != b.Principal {
			return gateway.ErrForbidden
		}
		return svc.RecordOutputResult(ctx, b.Principal, b.ChatID, op, addontools.AppliedOutputResult(addon, tool, op, resource, payload))
	}
	brokerOpts.SaveOutput = func(ctx context.Context, actor contract.Actor, b hostops.Binding, o contract.OutputDescription, src io.Reader) (string, error) {
		svc := a.StudioService()
		if svc == nil || !b.Valid() || addonWorkspacePrincipal(a.authDB != nil)(actor) != b.Principal {
			return "", gateway.ErrForbidden
		}
		return svc.SaveChatOutput(ctx, b.Principal, b.ChatID, o.Name, o.Size, src)
	}
	if a.addonManager != nil {
		brokerOpts.Runtime = a.addonManager
	}
	// The same existence check settles the registrations a crash left and the
	// reservations of create proposals the proposer stops waiting for.
	exists := a.addonResourceExists
	if exists == nil {
		exists = a.addonBackingExists(contract.DefaultLimits())
	}
	brokerOpts.BackingExists = exists
	// Enabling an add-on for a chat or an agent is the consent to its changes,
	// so the chats' own credential may confirm what the chats adapter has just
	// stored. No request carries it: sessions and API keys build their own.
	brokerOpts.ConfirmCredential = confirmCredential(mode)
	// A change under a credential that waits for a person is applied from a
	// host surface only, never by a chat turn.
	brokerOpts.ConfirmPerson = confirmPerson(mode)
	brokerOpts.Credentials = credentialSource{a}
	// The person may relax the confirmation of a tool that the manifest marks
	// approvalOverridable. The host decides from the chat of the call.
	brokerOpts.RelaxApproval = a.addonApprovalRelaxed
	brokerOpts.OnRelaxedRun = a.recordRelaxedRun
	// A deletion trusts only an explicit answer of the add-on.
	confirmed := a.addonResourceExists
	if confirmed == nil {
		confirmed = a.addonBackingConfirmed(contract.DefaultLimits())
	}
	broker, e := policy.OpenBroker(filepath.Join(cfg.Root, "proposals"), brokerOpts)
	if e != nil {
		_ = store.Close()
		return e
	}
	p := policy.New(store, policy.Options{
		Revalidate:      g.Revalidate,
		Account:         account,
		CreateAuthority: addonCreateAuthority(a.addonManager, g.Revalidate, access),
		Access:          access,
		Proposals:       broker,
	})
	broker.Attach(p)
	// The services whose resources are shared through the policy register
	// their kinds before anything is reconciled or served, so a pending
	// record of a kind is settled by its own backing check at startup.
	if e = a.registerShareKinds(p); e != nil {
		_ = broker.Close()
		_ = store.Close()
		return e
	}
	// Recovery gets the owner's access state. A restore or a purge that a
	// crash stopped is finished now, before anything is served; an add-on
	// that needs recovery stays unavailable until an administrator acts.
	if a.addonManager != nil {
		if rec := a.addonManager.DataRecovery(); rec != nil {
			rec.SetPolicy(oauthPurgePort{
				PortablePolicy: &policy.RecoveryPort{Policy: p, Broker: broker},
				store:          func() connectors.Store { return a.studioConnStore },
			})
			if e = rec.Reconcile(a.applicationConfig.Context); e != nil {
				xlog.Warn("addons: a data recovery journal could not be finished yet", "error", e)
			}
		}
	}
	var files *artifacts.Artifacts
	var selections *resources.SelectionStore
	closeState := func() {
		if files != nil {
			_ = files.Close()
		}
		if selections != nil {
			_ = selections.Close()
		}
		if a.addonReconcile != nil {
			a.addonReconcile.Close()
		}
		_ = broker.Close()
		_ = store.Close()
	}
	// Registrations left pending by a crash are settled before anything is
	// served. A record whose backing cannot be confirmed now (its addon is
	// disabled or failed to start) stays pending and hidden; it never stops
	// the host from starting, and the loop below settles it later.
	rep, e := p.ReconcileReport(a.applicationConfig.Context, exists)
	if e != nil {
		closeState()
		return errors.Join(e, addons.ErrRecoveryRequired)
	}
	if rep.Kept > 0 {
		xlog.Warn("addons: pending resource registrations could not be settled yet and stay pending", "settled", rep.Settled, "kept", rep.Kept)
	}
	// Share records whose resource is gone (an agent deleted while the
	// record could not be dropped) are dropped now, before anything is
	// served, so they never hold quota for good. A failed check keeps the
	// record for the next start.
	if sweep, e := p.SweepOrphans(a.applicationConfig.Context); e != nil {
		xlog.Warn("addons: the share records could not be checked", "error", e)
	} else if sweep.Dropped > 0 || sweep.Kept > 0 {
		xlog.Info("addons: share records of deleted resources dropped", "dropped", sweep.Dropped, "unchecked", sweep.Kept)
	}
	// The conversation selections and the UI-only resource management sit
	// beside the policy store and are held only here.
	selections, e = resources.OpenSelections(filepath.Join(cfg.Root, "selections"), resources.SelectionOptions{})
	if e != nil {
		closeState()
		return errors.Join(e, addons.ErrRecoveryRequired)
	}
	resourceOpts := resources.Options{Policy: p, Broker: broker, Users: auth.NewAddonUsers(a.authDB), Selections: selections, BackingConfirmed: confirmed, Limits: contract.DefaultLimits()}
	if a.authDB != nil {
		resourceOpts.Access = func(ctx context.Context, userID, addonID string) error {
			return auth.AddonAllowedUser(ctx, a.authDB, userID, addonID)
		}
	}
	if a.addonManager != nil {
		g.BlockedShares = addonBlockedShares(p.RefusedShares, a.addonManager.EnabledApps, auth.NewAddonUsers(a.authDB).Lookup)
		resourceOpts.Runtime, resourceOpts.Capabilities, resourceOpts.Tools = a.addonManager, a.addonManager, a.addonManager
	}
	manage := resources.New(resourceOpts)
	g.Resources = manage
	g.Sharing = manage
	a.addonResources = manage
	// The services of the frontends look up, create and run the resources
	// of their kinds through the leases of the owner.
	g.ShareAuthority = policy.NewShareHost(a.applicationConfig.Context, p)
	// The owner serves the library calls of the frontends. A node with no
	// source store (no catalog) has nothing to serve.
	if a.addonSources != nil {
		g.Libraries = a.newLibraryOwner()
		g.OS, g.Arch = cfg.Host.OS, cfg.Host.Arch
	}
	g.ModelsProbe = func() (modelsprobe.Probe, bool) {
		p := a.modelsProbe.own.Load()
		if p == nil {
			return modelsprobe.Probe{}, false
		}
		return *p, true
	}
	loop := policy.NewReconcileLoop(p, exists, a.addonReconcileTick)
	loop.Resume = manage.Resume
	loop.Report = func(r policy.ReconcileReport, err error) {
		if err != nil || r.Kept > 0 {
			xlog.Warn("addons: pending resource registrations remain", "settled", r.Settled, "kept", r.Kept, "error", err)
		}
	}
	// A deletion a crash left is resumed before anything is served; one that
	// cannot be finished now stays inaccessible and the loop retries it.
	manage.Resume(a.applicationConfig.Context)
	loop.Start(a.applicationConfig.Context)
	a.addonReconcile = loop
	// A proposal that was executing when the owner stopped is settled by
	// receipt lookup, or recorded as outcome-unknown. Nothing is applied again.
	if e = broker.Recover(a.applicationConfig.Context); e != nil {
		closeState()
		return errors.Join(e, addons.ErrRecoveryRequired)
	}
	// Unresolved outcomes are looked up again with backoff for a finite
	// window, and expiry stays recorded. Run ends with the application
	// context or when the broker is closed.
	go broker.Run(a.applicationConfig.Context)
	provider := p.Gateway()
	g.Admission, g.Resolver = provider, provider
	g.Proposals = broker.Gateway()
	// Private file results are staged beside the other owner state. Without a
	// manager there is no runtime to read them from, and the gateway then
	// denies every file result and download.
	if a.addonManager != nil {
		files, e = artifacts.Open(artifacts.Options{
			Dir:     filepath.Join(cfg.Root, "artifacts"),
			Policy:  p,
			Runtime: a.addonManager,
			Addon:   artifactAddonState(a.addonManager),
			Access:  access,
			Limits:  artifacts.DefaultLimits().WithExpiry(cfg.ArtifactExpiry),
		})
		if e != nil {
			closeState()
			return e
		}
		provider.Outputs = files
		g.Artifacts = files.Gateway()
		go files.Run(a.applicationConfig.Context)
	}
	handler, e := carrier.OwnerHandler(g)
	if e != nil {
		closeState()
		return e
	}
	listener, e := net.Listen("tcp", cfg.ListenAddress)
	if e != nil {
		closeState()
		return e
	}
	server := &http.Server{Handler: handler, TLSConfig: carrier.ServerTLS(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 65 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10}
	a.addonServer = server
	a.addonGateway = g
	a.addonPolicy, a.addonStore = p, store
	if pinStore, err := a.AddonPinStore(); err != nil {
		xlog.Warn("addon pin sweep not started", "error", err)
	} else {
		a.startAddonPinSweep(a.applicationConfig.Context, pinStore)
	}
	go func() { _ = server.Serve(tls.NewListener(listener, server.TLSConfig)) }()
	go func() { <-a.applicationConfig.Context.Done(); _ = server.Close(); closeState() }()
	return nil
}

// addonBackingExists is the real existence check for resources whose backing
// lives in an addon (Tables databases). Without a manager there is no addon
// that could back a resource, so a pending record is dropped as before.
func (a *Application) addonBackingExists(limits contract.Limits) func(context.Context, policy.ResourceKey) (bool, error) {
	m := a.addonManager
	if m == nil {
		return func(context.Context, policy.ResourceKey) (bool, error) { return false, nil }
	}
	return policy.BackingExists(policy.BackingOptions{
		Runtime: m,
		Tools:   m,
		Installed: func(ctx context.Context, id string) (bool, error) {
			s, err := m.Status(ctx, id)
			return s.Installed, err
		},
		Limits: limits,
	})
}

// addonBackingConfirmed is the existence check of a deletion. Unlike
// addonBackingExists it never reads a missing manager, an add-on that is not
// installed or one that does not declare the existence tool as "gone".
func (a *Application) addonBackingConfirmed(limits contract.Limits) func(context.Context, policy.ResourceKey) (bool, error) {
	m := a.addonManager
	if m == nil {
		return func(context.Context, policy.ResourceKey) (bool, error) { return false, policy.ErrBackingUnanswered }
	}
	return policy.BackingConfirmed(policy.BackingOptions{
		Runtime: m,
		Tools:   m,
		Installed: func(ctx context.Context, id string) (bool, error) {
			s, err := m.Status(ctx, id)
			return s.Installed, err
		},
		Limits: limits,
	})
}

// artifactAddonState reports the lifecycle state the artifact store needs. A
// manager that cannot answer is an error, never an enabled addon.
func artifactAddonState(status addonStatus) func(context.Context, string) (artifacts.AddonState, error) {
	return func(ctx context.Context, addonID string) (artifacts.AddonState, error) {
		s, err := status.Status(ctx, addonID)
		if err != nil {
			return artifacts.AddonState{}, err
		}
		return artifacts.AddonState{Installed: s.Installed, Enabled: s.DesiredEnabled, Generation: s.Generation}, nil
	}
}

// localOwnerWarning is logged at startup in local-owner mode. There is no
// session in that mode, so the confirmation boundary is the browser headers
// only and does not stop a script that sets them.
const localOwnerWarning = "addons: local-owner mode is enabled; unauthenticated callers share one authority over every addon resource and sharing is disabled; any caller that can reach this port can confirm addon proposals"

// StudioAddonTools is the add-on broker as the chats use it, or nil when this
// host has no add-on gateway. A chat is not a request: its turn runs after the
// request ended and, in a cluster, can run on another frontend. The actor is
// therefore built from the chat's user and the credential of a chat turn, and
// the gateway checks the account and the add-ons feature again on every call.
// The ownership mode comes from configuration, never from a request.
func (a *Application) StudioAddonTools() studio.AddonTools {
	if a.addonGateway == nil {
		return nil
	}
	return &studioAddons{gw: a.addonGateway, adapter: addontools.NewChatToolAdapter(a.addonToolBackend()).WithConnectionNames(a.chatConnectionName).WithToolLimit(a.addonToolLimit), mode: a.AddonOwnershipMode(), hostOps: a.addonAuthority(), startFailure: a.addonStartFailure}
}

// addonToolLimit is the cap on add-on tools one chat is offered now
// (chats_addon_tool_limit).
func (a *Application) addonToolLimit() int {
	return a.applicationConfig.EffectiveChatsAddonToolLimit()
}

// lateStudioAddons asks for the broker at each call: the chats service starts
// before the add-on gateway does.
type lateStudioAddons struct{ a *Application }

func (l lateStudioAddons) Tools(ctx context.Context, user string) ([]studio.AddonTool, error) {
	b := l.a.StudioAddonTools()
	if b == nil {
		return nil, nil
	}
	return b.Tools(ctx, user)
}

// Unavailable forwards to the broker when it can say why an add-on cannot work.
func (l lateStudioAddons) Unavailable(ctx context.Context, user, addonID string, workspace bool) string {
	if g, ok := l.a.StudioAddonTools().(studio.AddonGate); ok {
		return g.Unavailable(ctx, user, addonID, workspace)
	}
	return ""
}

// AddonSkills forwards to the broker when it knows the skills of the add-ons.
func (l lateStudioAddons) AddonSkills(ctx context.Context, user string) ([]studio.AddonSkillSet, error) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonSkillLister); ok {
		return g.AddonSkills(ctx, user)
	}
	return nil, nil
}

// AddonShadowers forwards to the broker when it lists the add-ons that replace
// a built-in chat tool in any state. Without it the chats see only the add-ons
// whose tools a discovery lists, and miss one that is stopped or cut by the
// tool cap.
func (l lateStudioAddons) AddonShadowers(ctx context.Context, user string) ([]studio.AddonShadower, error) {
	if g, ok := l.a.StudioAddonTools().(studio.ShadowLister); ok {
		return g.AddonShadowers(ctx, user)
	}
	return nil, nil
}

// AddonContextFiles forwards to the broker when it knows the context files of
// the add-ons.
func (l lateStudioAddons) AddonContextFiles(ctx context.Context, user string) ([]studio.AddonContextSet, error) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonContextLister); ok {
		return g.AddonContextFiles(ctx, user)
	}
	return nil, nil
}

// AddonProviders forwards to the broker when it knows the provider slots the
// add-ons declare.
func (l lateStudioAddons) AddonProviders(ctx context.Context, user string) ([]studio.AddonProviderSet, error) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonProviderLister); ok {
		return g.AddonProviders(ctx, user)
	}
	return nil, nil
}

// AddonUserSettings forwards to the broker when it knows the per-person
// settings the add-ons declare.
func (l lateStudioAddons) AddonUserSettings(ctx context.Context, user string) ([]studio.AddonUserSettingSet, error) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonUserSettingsLister); ok {
		return g.AddonUserSettings(ctx, user)
	}
	return nil, nil
}

// AddonListings forwards to the broker when it knows what the add-ons declare.
func (l lateStudioAddons) AddonListings(ctx context.Context, user string) ([]studio.AddonListing, error) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonLister); ok {
		return g.AddonListings(ctx, user)
	}
	return nil, nil
}

// ToolsScoped forwards to the broker when it caps its tools.
func (l lateStudioAddons) ToolsScoped(ctx context.Context, user string, excluded func(string) bool) ([]studio.AddonTool, *studio.ToolCap, error) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonToolScoper); ok {
		return g.ToolsScoped(ctx, user, excluded)
	}
	b := l.a.StudioAddonTools()
	if b == nil {
		return nil, nil, nil
	}
	tools, err := b.Tools(ctx, user)
	return tools, nil, err
}

// ResourceChoices forwards to the broker when it can list the resources a
// person may give to an agent.
func (l lateStudioAddons) ResourceChoices(ctx context.Context, user, addonID string) ([]studio.ResourceChoice, bool, error) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonResourceChooser); ok {
		return g.ResourceChoices(ctx, user, addonID)
	}
	return nil, false, studio.ErrNotScoped
}

// Isolation forwards to the broker when it can say how commands are isolated.
func (l lateStudioAddons) Isolation(ctx context.Context, user, addonID string) string {
	if g, ok := l.a.StudioAddonTools().(studio.CommandIsolation); ok {
		return g.Isolation(ctx, user, addonID)
	}
	return ""
}

// Controls forwards to the broker when it knows the host controls of the
// add-ons.
func (l lateStudioAddons) Controls(ctx context.Context, user, addonID string) []string {
	if g, ok := l.a.StudioAddonTools().(studio.AddonControls); ok {
		return g.Controls(ctx, user, addonID)
	}
	return nil
}

// Network forwards to the broker when it knows the network the add-ons declare.
func (l lateStudioAddons) Network(ctx context.Context, user, addonID string) (studio.AddonNetwork, bool) {
	if g, ok := l.a.StudioAddonTools().(studio.AddonNetworks); ok {
		return g.Network(ctx, user, addonID)
	}
	return studio.AddonNetwork{}, false
}

// HeldState, ConfirmHeld and CancelHeld forward to the broker (see
// studio.AddonHolds).
func (l lateStudioAddons) HeldState(ctx context.Context, user, id string) (studio.AddonHeld, error) {
	if b, ok := l.a.StudioAddonTools().(studio.AddonHolds); ok {
		return b.HeldState(ctx, user, id)
	}
	return studio.AddonHeld{}, gateway.ErrUnavailable
}

func (l lateStudioAddons) ConfirmHeld(ctx context.Context, user, id, digest string) (studio.AddonHeldResult, error) {
	if b, ok := l.a.StudioAddonTools().(studio.AddonHolds); ok {
		return b.ConfirmHeld(ctx, user, id, digest)
	}
	return studio.AddonHeldResult{}, gateway.ErrUnavailable
}

func (l lateStudioAddons) CancelHeld(ctx context.Context, user, id string) error {
	if b, ok := l.a.StudioAddonTools().(studio.AddonHolds); ok {
		return b.CancelHeld(ctx, user, id)
	}
	return gateway.ErrUnavailable
}

func (l lateStudioAddons) PrepareProfile(ctx context.Context, user, conv, addon, profile string) error {
	if b, ok := l.a.StudioAddonTools().(studio.AddonProfilePreparer); ok {
		return b.PrepareProfile(ctx, user, conv, addon, profile)
	}
	return gateway.ErrUnavailable
}

// CallJobs runs the jobs tool of an add-on (see studio.AddonJobCaller).
func (l lateStudioAddons) CallJobs(ctx context.Context, user, conv, addonID string, args contract.JobArgs) (contract.JobReply, error) {
	b, ok := l.a.StudioAddonTools().(studio.AddonJobCaller)
	if !ok {
		return contract.JobReply{}, gateway.ErrUnavailable
	}
	return b.CallJobs(ctx, user, conv, addonID, args)
}

func (l lateStudioAddons) Call(ctx context.Context, user, conv, name string, args json.RawMessage) (string, error) {
	b := l.a.StudioAddonTools()
	if b == nil {
		return "", gateway.ErrUnavailable
	}
	return b.Call(ctx, user, conv, name, args)
}

// CallProvider runs a tool of a provider for a call that no chat made (see
// studio.AddonProviderCaller).
func (l lateStudioAddons) CallProvider(ctx context.Context, user, name string, args json.RawMessage) (string, error) {
	b, ok := l.a.StudioAddonTools().(studio.AddonProviderCaller)
	if !ok {
		return "", gateway.ErrUnavailable
	}
	return b.CallProvider(ctx, user, name, args)
}

func (l lateStudioAddons) ImageErrorStatus(ctx context.Context, user, addon string) (string, error) {
	b, ok := l.a.StudioAddonTools().(studio.AddonImageErrorReader)
	if !ok {
		return "", gateway.ErrUnavailable
	}
	return b.ImageErrorStatus(ctx, user, addon)
}

var _ studio.AddonImageErrorReader = lateStudioAddons{}

type studioAddons struct {
	// gw answers the held writes that a messaging chat confirms or drops.
	gw      *gateway.Gateway
	adapter *addontools.ToolAdapter
	mode    string
	// hostOps says which host operations an add-on may call. An add-on that may
	// call the workspace operations needs the Files workspace.
	hostOps hostops.Authority
	// startFailure says why an enabled add-on did not start, when the owner of
	// this process knows a reason for people (see Manager.StartFailure). Nil
	// or "" says nothing.
	startFailure func(addonID string) string
}

// mayUse says whether user may use the add-on: an account that may use
// add-ons and holds the features the add-on's host operations need.
func (s *studioAddons) mayUse(ctx context.Context, db *gorm.DB, user, addonID string) bool {
	actor, err := s.actor(user)
	if err != nil {
		return false
	}
	if actor.Mode == auth.AddonModeNamedUser && db != nil {
		if ok, err := auth.NewAddonUsers(db).Eligible(ctx, user); err != nil || !ok {
			return false
		}
	}
	if s.adapter == nil {
		return false
	}
	list, err := s.adapter.Listings(ctx, actor)
	return err == nil && slices.ContainsFunc(list, func(app addontools.AddonListing) bool { return app.AddonID == addonID })
}

// hostOpFeatures maps the prefix of a host operation to the feature the host
// requires for it (see hostops). An add-on that may call such an operation
// does nothing for a person without the feature, so its tools are not offered.
var hostOpFeatures = map[string]string{"finetune.": auth.FeatureFineTuning, "quantize.": auth.FeatureQuantization}

// addonToolPolicy runs only on the owner, after actor revalidation. Use the
// credential-aware account check: a permission-store outage is not a denial.
func addonToolPolicy(authority hostops.Authority, account func(context.Context, contract.Actor, string) error) func(context.Context, contract.Actor, string) (bool, error) {
	return func(ctx context.Context, actor contract.Actor, id string) (bool, error) {
		if actor.Mode == auth.AddonModeLocalOwner {
			return true, nil
		}
		if actor.Mode != auth.AddonModeNamedUser || actor.UserID == "" {
			return false, nil
		}
		if account == nil || authority == nil {
			return false, gateway.ErrUnavailable
		}
		operations := heldOperations(authority, id)
		// A broken grant store returns an empty snapshot to its boolean callers.
		// Do not mistake that for an app that needs no feature.
		if grants, ok := authority.(failClosed); ok && grants.broken() {
			return false, gateway.ErrUnavailable
		}
		for family, feature := range hostOpFeatures {
			if !slices.ContainsFunc(operations, func(op string) bool { return strings.HasPrefix(op, family) }) {
				continue
			}
			switch gateway.ClassifyCheck(account(ctx, actor, feature)) {
			case nil:
			case gateway.ErrForbidden:
				return false, nil
			default:
				return false, gateway.ErrUnavailable
			}
		}
		return true, nil
	}
}

// heldOperations lists the operation prefixes and names an add-on holds now.
func heldOperations(authority hostops.Authority, addonID string) []string {
	if authority == nil {
		return nil
	}
	set := authority.Snapshot(addonID)
	return append(slices.Clone(set.Prefixes), set.Operations...)
}

// addonStartFailure is why an enabled add-on of the owner in this process did
// not start, when there is a reason for people. A frontend has no owner here
// and says nothing.
func (a *Application) addonStartFailure(id string) string {
	if a.addonManager == nil {
		return ""
	}
	return a.addonManager.StartFailure(id)
}

// needsWorkspace says whether the add-on works on the files of the user.
func (s *studioAddons) needsWorkspace(addonID string) bool {
	return hasWorkspaceOperation(heldOperations(s.hostOps, addonID))
}

func hasWorkspaceOperation(operations []string) bool {
	for _, p := range operations {
		if strings.HasPrefix(p, "workspace.") {
			return true
		}
	}
	return false
}

// Unavailable consumes only the owner-selected request-local observation.
func (s *studioAddons) Unavailable(ctx context.Context, user, addonID string, workspace bool) string {
	if !workspace && s.needsWorkspace(addonID) {
		return "the Files workspace is off on this server, so there is no place for files or code"
	}
	// An add-on that could not start has no status of its own to give.
	if s.startFailure != nil {
		if reason := s.startFailure(addonID); reason != "" {
			return reason
		}
	}
	value, explanation := studio.ExecutionObservation(ctx, user, addonID)
	if value.Readiness == "unavailable" {
		if explanation != "" {
			return explanation
		}
		return "the selected execution provider is unavailable"
	}
	return ""
}

// Isolation is unknown outside an admitted scope or after freshness is lost.
func (s *studioAddons) Isolation(ctx context.Context, user, addonID string) string {
	value, _ := studio.ExecutionObservation(ctx, user, addonID)
	if value.Readiness != "available" || value.Isolation == "unknown" {
		return ""
	}
	return string(value.Isolation)
}

// Controls returns the host controls the apps list draws for the add-on, as
// the user reads the list, or nil.
func (s *studioAddons) Controls(ctx context.Context, user, addonID string) []string {
	actor, err := s.actor(user)
	if err != nil {
		return nil
	}
	out, err := s.adapter.Controls(ctx, actor, addonID)
	if err != nil {
		return nil
	}
	return out
}

// Network returns the network the add-on declares while the apps list draws
// its network-policy control, as the user reads the list.
func (s *studioAddons) Network(ctx context.Context, user, addonID string) (studio.AddonNetwork, bool) {
	actor, err := s.actor(user)
	if err != nil {
		return studio.AddonNetwork{}, false
	}
	v, ok, err := s.adapter.Network(ctx, actor, addonID)
	if err != nil || !ok {
		return studio.AddonNetwork{}, false
	}
	return studio.AddonNetwork{ExactDestinations: v.ExactDestinations, Title: v.Title, Presets: v.Presets}, true
}

func (s *studioAddons) actor(user string) (contract.Actor, error) {
	switch s.mode {
	case auth.AddonModeLocalOwner:
		return contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner}, nil
	case auth.AddonModeNamedUser:
		if user == "" || user == studio.AnonymousPrincipal || user == auth.AddonLocalOwnerID || user == "legacy-api-key" {
			return contract.Actor{}, gateway.ErrForbidden
		}
		return contract.Actor{UserID: user, CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}, nil
	}
	return contract.Actor{}, gateway.ErrForbidden
}

func (s *studioAddons) Tools(ctx context.Context, user string) ([]studio.AddonTool, error) {
	tools, _, err := s.ToolsScoped(ctx, user, nil)
	return tools, err
}

// ToolsScoped lists the tools of the user less the add-ons that excluded names
// (nil keeps all). The people who may not use an add-on, for want of a feature
// its host operations need, are excluded here too, before the cap, so a model
// is not offered a tool that can only answer "no permission" and such an
// add-on takes no room. The second result says what the cap on add-on tools
// left out, or is nil when it cut nothing.
func (s *studioAddons) ToolsScoped(ctx context.Context, user string, excluded func(string) bool) ([]studio.AddonTool, *studio.ToolCap, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, nil, nil
	}
	defs, report, err := s.adapter.DiscoverWithReport(ctx, actor, excluded)
	if errors.Is(err, gateway.ErrForbidden) {
		// A user without the add-ons feature has no add-on tools. The chat
		// and its tools panel still work.
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	out := make([]studio.AddonTool, 0, len(defs))
	for _, d := range defs {
		raw, err := jsonorder.Marshal(d.Parameters, d.ParameterOrder)
		if err != nil {
			continue
		}
		out = append(out, studio.AddonTool{Name: d.Name, AddonID: d.AddonID, Description: d.Description, Schema: raw, Action: d.Kind != contract.ToolKindRead,
			Shadows: d.Shadows, Execution: d.Execution, InstalledAt: d.InstalledAt, Permission: d.Permission, Credentialed: d.Credentialed, OwnerData: d.OwnerData, ApprovalOverridable: d.ApprovalOverridable, Tool: d.Tool, ResourceScoped: d.ResourceScoped, ResourceDefaultAll: d.ResourceDefaultAll, Deferred: d.Deferred, Effects: d.Effects, ChatFiles: d.ChatFiles})
	}
	if !report.Truncated() {
		return out, nil, nil
	}
	capped := &studio.ToolCap{Cap: report.Cap, Offered: report.Offered, Cut: report.Cut}
	for _, a := range report.Addons {
		capped.Addons = append(capped.Addons, studio.ToolCapAddon{ID: a.ID, Title: a.Title, Cut: a.Cut})
	}
	return out, capped, nil
}

// AddonSkills lists the add-ons that ship skills and that the user can see,
// less those whose host operations need a feature the user lacks: the same
// rule as their tools.
func (s *studioAddons) AddonSkills(ctx context.Context, user string) ([]studio.AddonSkillSet, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, nil
	}
	list, err := s.adapter.Skills(ctx, actor)
	if errors.Is(err, gateway.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]studio.AddonSkillSet, 0, len(list))
	for _, a := range list {
		out = append(out, studio.AddonSkillSet{AddonID: a.AddonID, Title: a.Title, InstalledAt: a.InstalledAt, Skills: contract.SkillNames(a.Skills), Isolated: a.Isolated,
			Shadows: contract.ShadowedSkills(a.Skills), Slots: a.Slots, Running: a.Running})
	}
	return out, nil
}

// AddonContextFiles lists the add-ons that declare context files and that the
// user can see, less those whose host operations need a feature the user
// lacks: the same rule as their tools and skills.
func (s *studioAddons) AddonContextFiles(ctx context.Context, user string) ([]studio.AddonContextSet, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, nil
	}
	list, err := s.adapter.ContextFiles(ctx, actor)
	if errors.Is(err, gateway.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]studio.AddonContextSet, 0, len(list))
	for _, a := range list {
		out = append(out, studio.AddonContextSet{AddonID: a.AddonID, Files: a.Files, Running: a.Running})
	}
	return out, nil
}

// AddonProviders lists the add-ons that declare provider slots and that the
// user can see, less those whose host operations need a feature the user lacks:
// the same rule as their tools. The host decides which one serves a slot.
func (s *studioAddons) AddonProviders(ctx context.Context, user string) ([]studio.AddonProviderSet, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, nil
	}
	list, err := s.adapter.Providers(ctx, actor)
	if errors.Is(err, gateway.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]studio.AddonProviderSet, 0, len(list))
	for _, a := range list {
		out = append(out, studio.AddonProviderSet{AddonID: a.AddonID, Title: a.Title, Description: a.Description, Provides: a.Provides, ModelSearch: a.ModelSearch, Running: a.Running})
	}
	return out, nil
}

// AddonUserSettings lists the per-person settings the add-ons declare, for the
// host rules that read one by its role. The same visibility rule as the context
// files: an add-on the user cannot see brings nothing.
func (s *studioAddons) AddonUserSettings(ctx context.Context, user string) ([]studio.AddonUserSettingSet, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, nil
	}
	list, err := s.adapter.UserSettings(ctx, actor)
	if errors.Is(err, gateway.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]studio.AddonUserSettingSet, 0, len(list))
	for _, a := range list {
		out = append(out, studio.AddonUserSettingSet{AddonID: a.AddonID, Settings: a.Settings, Running: a.Running})
	}
	return out, nil
}

// AddonListings gives the title and description each add-on declares, for the
// lists of what a chat can switch.
func (s *studioAddons) AddonListings(ctx context.Context, user string) ([]studio.AddonListing, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, nil
	}
	list, err := s.adapter.Listings(ctx, actor)
	if errors.Is(err, gateway.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]studio.AddonListing, 0, len(list))
	for _, a := range list {
		l := studio.AddonListing{AddonID: a.AddonID, Title: a.Title, Description: a.Description}
		if r := a.Resources; r != nil {
			l.Resources = &studio.ResourceLabel{Noun: r.Noun, NounPlural: r.NounPlural, DefaultAll: r.DefaultAll, Translations: r.Translations}
		}
		out = append(out, l)
	}
	return out, nil
}

// ResourceChoices lists the resources of an add-on that scopes its resources
// per agent which the user may use now: the declared listing of the host,
// before any limit of an agent.
func (s *studioAddons) ResourceChoices(ctx context.Context, user, addonID string) ([]studio.ResourceChoice, bool, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, false, studio.ErrNotScoped
	}
	rows, truncated, err := s.adapter.ResourceChoices(ctx, actor, addonID)
	switch {
	case errors.Is(err, addontools.ErrUnknownTool), errors.Is(err, gateway.ErrForbidden):
		return nil, false, studio.ErrNotScoped
	case err != nil:
		return nil, false, err
	}
	out := make([]studio.ResourceChoice, len(rows))
	for i, r := range rows {
		out[i] = studio.ResourceChoice{ID: r.ID, Name: r.Name, Role: r.Role}
	}
	return out, truncated, nil
}

// AddonShadowers lists the add-ons that replace a built-in chat tool and that
// the user can see, in any state, less those whose host operations need a
// feature the user lacks: the same rule as their tools.
func (s *studioAddons) AddonShadowers(ctx context.Context, user string) ([]studio.AddonShadower, error) {
	actor, err := s.actor(user)
	if err != nil {
		return nil, nil
	}
	list, err := s.adapter.Shadowers(ctx, actor)
	if errors.Is(err, gateway.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]studio.AddonShadower, 0, len(list))
	for _, a := range list {
		out = append(out, studio.AddonShadower{AddonID: a.AddonID, Title: a.Title, InstalledAt: a.InstalledAt, Tools: a.Tools, Running: a.Running})
	}
	return out, nil
}

func (s *studioAddons) Call(ctx context.Context, user, conv, name string, args json.RawMessage) (string, error) {
	actor, err := s.actor(user)
	if err != nil {
		return "", err
	}
	// The call is bound to the chat on the host side, so the add-on's
	// workspace operations act with the chat's access (a chat whose agent has
	// a folder reaches only that folder), for every tool kind.
	res, err := s.adapter.ExecuteChat(ctx, actor, addontools.NewChatCall(user, conv), name, args)
	if err != nil {
		return "", err
	}
	return studioAddonText(ctx, res), nil
}

func (s *studioAddons) PrepareProfile(ctx context.Context, user, conv, addon, profile string) error {
	actor, err := s.actor(user)
	if err != nil {
		return err
	}
	return s.adapter.PrepareResource(ctx, actor, addontools.NewChatCall(user, conv), addon, sandboxpolicy.ImageResources, profile)
}

// CallJobs runs the jobs tool of an add-on for a chat (see
// studio.AddonJobCaller). The call is bound to the chat as Call binds it.
func (s *studioAddons) CallJobs(ctx context.Context, user, conv, addonID string, args contract.JobArgs) (contract.JobReply, error) {
	actor, err := s.actor(user)
	if err != nil {
		return contract.JobReply{}, err
	}
	r, err := s.adapter.ExecuteJobs(ctx, actor, addontools.NewChatCall(user, conv), addonID, args)
	if errors.Is(err, addontools.ErrNoJobs) {
		return contract.JobReply{}, studio.ErrAddonNoJobs
	}
	return r, err
}

// HeldState says where the stored proposal of the user is.
func (s *studioAddons) HeldState(ctx context.Context, user, id string) (studio.AddonHeld, error) {
	actor, err := s.actor(user)
	if err != nil || s.gw == nil {
		return studio.AddonHeld{}, gateway.ErrForbidden
	}
	p, err := s.gw.GetProposal(ctx, actor, id)
	if err != nil {
		return studio.AddonHeld{}, err
	}
	return studio.AddonHeld{State: string(p.State), Digest: p.Digest}, nil
}

// decider is who decides a held write: the person at a page when ctx names one
// (studio.WithPersonConfirm), else the chat credential of the user. page says
// which of the two.
func (s *studioAddons) decider(ctx context.Context, user string) (a contract.Actor, page bool, err error) {
	if a, page = studio.PersonConfirm(ctx); !page {
		a, err = s.actor(user)
		return a, false, err
	}
	if a.Mode != s.mode || s.mode == auth.AddonModeNamedUser && a.UserID != user {
		return contract.Actor{}, true, gateway.ErrForbidden
	}
	return a, true, nil
}

// ConfirmHeld runs the stored proposal for whoever decided it. A person at a
// page confirms it as on the Add-ons page. For a paired sender who confirmed it
// in a messaging chat, the studio service checked the sender; the mark tells the
// owner so, and it honors it only for a proposal that waits because the
// connection asks first.
func (s *studioAddons) ConfirmHeld(ctx context.Context, user, id, digest string) (studio.AddonHeldResult, error) {
	actor, page, err := s.decider(ctx, user)
	if err != nil || s.gw == nil {
		return studio.AddonHeldResult{}, &studio.AddonHoldFailure{Reason: "forbidden"}
	}
	if !page {
		ctx = gateway.WithChatConfirmed(ctx)
	}
	p, err := s.gw.ConfirmProposal(ctx, actor, id, digest)
	if err != nil {
		reason, status := addontools.FailureOf(err)
		return studio.AddonHeldResult{}, &studio.AddonHoldFailure{Reason: reason, Status: status}
	}
	res := studio.AddonHeldResult{Applied: p.State == gateway.ProposalApplied}
	if p.Receipt != nil {
		n, _ := contract.ParseUndoNote(p.Receipt.Result.Payload)
		res.Undoable = n.Available
		if p.ChatOutputs && res.Applied {
			tool, _ := gateway.NamedTool(p.Arguments)
			res.OutputResult = addontools.HeldOutputResult(p.AddonID, tool, p.ID, p.ResourceID, p.Receipt.Result.Payload)
			return res, nil
		}
		res.Link, res.ID = safeReceiptRef(p.Receipt.Result.Payload)
	}
	return res, nil
}

// CancelHeld withdraws the stored proposal.
func (s *studioAddons) CancelHeld(ctx context.Context, user, id string) error {
	actor, _, err := s.decider(ctx, user)
	if err != nil || s.gw == nil {
		return gateway.ErrForbidden
	}
	_, err = s.gw.CancelProposal(ctx, actor, id)
	return err
}

// safeReceiptRef reads, from the payload of a receipt, a link and an ID that
// are safe to repeat in a chat: an https address without credentials, short
// and on one line, and a number or short word. Anything else is left out.
func safeReceiptRef(payload json.RawMessage) (link, id string) {
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil {
		return "", ""
	}
	if u, ok := m["url"].(string); ok && len(u) <= 300 && strings.HasPrefix(u, "https://") && !strings.ContainsAny(u, " \t\r\n<>@") {
		link = u
	}
	switch v := m["number"].(type) {
	case float64:
		id = "#" + strconv.FormatInt(int64(v), 10)
	}
	if id == "" {
		if v, ok := m["id"].(float64); ok {
			id = strconv.FormatInt(int64(v), 10)
		}
	}
	return link, id
}

// CallProvider runs one tool of an add-on as the person, outside any chat: the
// export and the forget of a provider come from the settings page. The call is
// not bound to a chat, so a tool that works on a resource names it.
func (s *studioAddons) CallProvider(ctx context.Context, user, name string, args json.RawMessage) (string, error) {
	actor, err := s.actor(user)
	if err != nil {
		return "", err
	}
	res, err := s.adapter.Execute(ctx, actor, name, args)
	if err != nil {
		return "", err
	}
	return studioAddonText(ctx, res), nil
}

// ImageErrorStatus reads the status of a commands provider with the errors of
// its custom images (see studio.AddonImageErrorReader).
func (s *studioAddons) ImageErrorStatus(ctx context.Context, user, addon string) (string, error) {
	actor, err := s.actor(user)
	if err != nil {
		return "", err
	}
	res, err := s.adapter.ReadImageErrors(ctx, actor, addon)
	if err != nil {
		return "", err
	}
	return res.JSON(), nil
}

// studioAddonText is what the model reads for a result. A change the chat made
// comes as an "applied" document whose note says what was done and whether the
// person can undo it (undoable, changeId and a one-line undo, or a reason). A
// change that stays a proposal (the connection asks first, or the tool always
// asks) comes as a "proposal" document: the reference of the stored proposal,
// and a note that says nothing changed and who can confirm it. The chat stores
// this text under the tool line, and the web chat draws the card of the held
// change from it, with the button that opens the host approval of exactly that
// proposal; a sentence alone gave the card nothing to open.
func studioAddonText(ctx context.Context, res addontools.ToolResult) string {
	if res.Kind == addontools.ResultProposal && res.Proposal != nil {
		// A change that runs with a credential names the connection it will be
		// made with, so the person, and the connector chat that relays this
		// text, see it before they confirm.
		with := ""
		if res.Proposal.Connection != "" {
			with = " It will be made " + res.Proposal.Connection + "; say which connection in your message."
		}
		// The sample of the effects (up to 4 KiB) stays with the stored
		// proposal: the approval card shows it, and the model wrote the call.
		// Without it the document fits the chat's stored output (2 KiB), so it
		// still parses there and the card finds the proposal ID.
		ref := *res.Proposal
		ref.Summary = nil
		res.Proposal = &ref
		res.Note = fmt.Sprintf("The add-on %s proposed a change (%s, proposal %s).%s Nothing has been changed. %s Do not say the change was made.",
			res.Proposal.AddonID, res.Proposal.Action, res.Proposal.ID, with, heldSentence(addontools.SurfaceOf(ctx), res.Proposal.Hold))
	}
	return res.JSON()
}

// heldSentence says, for the model, why a change waits and who can confirm it.
// A person at the web UI confirms it: in the web chat that made the call, the
// held change has a Review and confirm button. This is the text for a change
// the host did not ask for in a messaging chat: when the connection only asks
// first and a paired sender can answer, the studio service asks in the chat
// and tells the model so itself. What reaches this text in a messaging chat is
// a tool that always asks, a chat nobody paired can answer in, or a chat with
// too many waiting.
func heldSentence(surface, hold string) string {
	why := ""
	switch hold {
	case "write_mode_propose":
		why = " because the connection is set to ask before it changes anything"
	case "approval_always":
		why = " because this tool always asks first"
	}
	if surface == addontools.SurfaceMessaging {
		return "It is waiting" + why + " for the owner, who can confirm or cancel it in the web UI, on the Add-ons page, which lists every change that waits; it cannot be confirmed from this chat; the host did not ask for it here. " +
			"Tell the sender in one sentence that the change is waiting for the owner."
	}
	return "It is waiting" + why + " for the user to confirm: the change in this chat has a Review and confirm button that shows what will change, with Confirm and Cancel. " +
		"Tell the user in one sentence that the change is waiting for them and that they can review and confirm it on the change in this chat."
}

// Resolve at call time: the connector service can start after the private gateway.
type connectorAuthority struct{ a *Application }

func (c connectorAuthority) AuthorizeConnector(ctx context.Context, scope studio.ConnectorCallScope, req contract.ConnectorRequest) (contract.ConnectorRequest, error) {
	if c.a.studioConnectors == nil {
		return req, gateway.ErrUnavailable
	}
	return c.a.studioConnectors.AuthorizeConnector(ctx, scope, req)
}

// credentialSource gives the tool calls of an add-on that declares credentials
// the token and the allowed resource of the caller's own binding. It is wired
// on the process that runs the add-ons, so the add-on's answer to a
// credential, and the renewal it may need, are handled where the add-on runs;
// a frontend only forwards the call. The sealed tokens themselves are in the
// connector store, which every process with the database shares. The
// connector service can start after the gateway, so it is resolved at call
// time.
type credentialSource struct{ a *Application }

func (c credentialSource) Credential(ctx context.Context, actor contract.Actor, addonID, key string) (gateway.CredentialGrant, error) {
	return c.grant(ctx, actor, addonID, func(user, bindingID string) (studio.CredentialGrant, error) {
		return c.a.studioConnectors.CredentialFor(ctx, user, addonID, bindingID, key)
	})
}

// DefaultCredential serves a call that left out an optional resource argument:
// the one resource of the connection the call uses.
func (c credentialSource) DefaultCredential(ctx context.Context, actor contract.Actor, addonID string) (gateway.CredentialGrant, error) {
	return c.grant(ctx, actor, addonID, func(user, bindingID string) (studio.CredentialGrant, error) {
		return c.a.studioConnectors.DefaultCredentialFor(ctx, user, addonID, bindingID)
	})
}

var _ gateway.DefaultCredentialSource = credentialSource{}

func (c credentialSource) grant(ctx context.Context, actor contract.Actor, addonID string, open func(user, bindingID string) (studio.CredentialGrant, error)) (gateway.CredentialGrant, error) {
	if c.a.studioConnectors == nil {
		return gateway.CredentialGrant{}, gateway.ErrUnavailable
	}
	user := addonWorkspacePrincipal(c.a.authDB != nil)(actor)
	if user == "" {
		// A local-owner actor on an install with accounts is no person.
		return gateway.CredentialGrant{}, &gateway.CredentialRefusal{Code: gateway.CodeNoCredential}
	}
	bindingID, err := c.connectionFor(ctx, user, addonID)
	if err != nil {
		return gateway.CredentialGrant{}, err
	}
	grant, err := open(user, bindingID)
	return c.answer(addonID, grant, err)
}

// RenewCredential renews the OAuth token of a call that the add-on rejected
// (gateway.CredentialRenewer). The binding is the one the rejected grant came
// from: the host chose it for this call and no caller input names it.
func (c credentialSource) RenewCredential(ctx context.Context, actor contract.Actor, addonID string, rejected gateway.CredentialGrant, final bool) (gateway.CredentialGrant, error) {
	if c.a.studioConnectors == nil {
		return gateway.CredentialGrant{}, gateway.ErrUnavailable
	}
	user := addonWorkspacePrincipal(c.a.authDB != nil)(actor)
	if user == "" {
		return gateway.CredentialGrant{}, &gateway.CredentialRefusal{Code: gateway.CodeNoCredential}
	}
	grant, err := c.a.studioConnectors.RenewCredential(ctx, user, addonID, rejected.BindingID, rejected.ResourceKey, rejected.Version, final)
	return c.answer(addonID, grant, err)
}

// credentialRefusals maps an error of the credential store to the refusal code
// the add-on runtime reports. The first match wins.
var credentialRefusals = []struct {
	errs []error
	code string
}{
	{[]error{connectors.ErrNoConnection}, gateway.CodeSelectConnection},
	{[]error{connectors.ErrNoCredential, studio.ErrTokenGuarded}, gateway.CodeNoCredential},
	{[]error{studio.ErrOwnerReconnectNeeded}, gateway.CodeOwnerReconnectNeeded},
	{[]error{studio.ErrReconnectNeeded}, gateway.CodeReconnectNeeded},
}

func (c credentialSource) answer(addonID string, grant studio.CredentialGrant, err error) (gateway.CredentialGrant, error) {
	var notAllowed *connectors.NotAllowedError
	var limited *contract.ErrRateLimited
	for _, r := range credentialRefusals {
		for _, target := range r.errs {
			if errors.Is(err, target) {
				return gateway.CredentialGrant{}, &gateway.CredentialRefusal{Code: r.code}
			}
		}
	}
	switch {
	case errors.Is(err, connectors.ErrForbidden):
		// The answer of an unknown add-on.
		return gateway.CredentialGrant{}, gateway.ErrForbidden
	case err == nil:
		return gateway.CredentialGrant{Credential: grant.Secret, ResourceKey: grant.Resource.Key, ResourceID: grant.Resource.ID, WriteMode: grant.WriteMode,
			GrantedScopes: grant.Scopes, Version: grant.Version, BindingID: grant.BindingID, BindingName: grant.BindingName, Hold: sharedHold(grant.Hold)}, nil
	case errors.As(err, &notAllowed):
		return gateway.CredentialGrant{}, &gateway.CredentialRefusal{Code: gateway.CodeResourceNotAllowed, Allowed: notAllowed.Allowed}
	case errors.As(err, &limited):
		// The token endpoint asked to wait; the call is retried like an
		// add-on's own 429.
		return gateway.CredentialGrant{}, limited
	}
	// The cause may name a binding; it stays out of the error that travels.
	xlog.Warn("addons: the credential of a binding could not be read", "addon", addonID)
	return gateway.CredentialGrant{}, gateway.ErrUnavailable
}

// sharedHold turns the hold of a binding shared with the caller into the hold
// of the gateway. A share that is gone gives the refusal of a binding the
// person does not have, the answer of an unknown binding.
func sharedHold(hold func(context.Context, func(context.Context) error) error) func(context.Context, func(context.Context) error) error {
	if hold == nil {
		return nil
	}
	return func(ctx context.Context, run func(context.Context) error) error {
		err := hold(ctx, run)
		if errors.Is(err, connectors.ErrNoCredential) {
			return &gateway.CredentialRefusal{Code: gateway.CodeNoCredential}
		}
		return err
	}
}

// connectionFor names the binding a credentialed call uses. The host never
// picks one for the person:
//
//  1. the binding named in the context, which only host code sets: the chats
//     service after it checked the model's name against the chat's enabled
//     set, or the broker applying a proposal that was previewed with it. In a
//     chat call it must also be in the set that chat enables now, so a bug
//     above cannot widen it;
//  2. the one connection a chat enables, for a chat call that names none;
//  3. for a call that comes from no chat, such as the add-on's own page, the
//     person's only connection.
//
// Anything else is a select_connection refusal.
func (c credentialSource) connectionFor(ctx context.Context, user, addonID string) (string, error) {
	override := gateway.ConnectionOverride(ctx)
	if b, ok := hostops.BindingOf(ctx); ok && c.a.studioStore != nil {
		rec, err := c.a.effectiveChat(ctx, b.Principal, b.ChatID)
		if err != nil || rec.Principal != b.Principal {
			return "", &gateway.CredentialRefusal{Code: gateway.CodeSelectConnection}
		}
		set, err := c.a.studioConnectors.ConnectionsOf(ctx, user, rec, addonID)
		if err != nil {
			return "", gateway.ErrUnavailable
		}
		switch {
		case override != "":
			if slices.Contains(set.IDs(), override) {
				return override, nil
			}
		case len(set.Items) == 1:
			return set.Items[0].ID, nil
		case len(set.Items) == 0:
			if list, err := c.a.studioConnectors.Connections(ctx, user, addonID); err == nil && len(list) == 0 {
				return "", &gateway.CredentialRefusal{Code: gateway.CodeNoCredential}
			}
		}
		return "", &gateway.CredentialRefusal{Code: gateway.CodeSelectConnection}
	}
	if override != "" {
		return override, nil
	}
	only, err := c.a.studioConnectors.SoleConnection(ctx, user, addonID)
	if err != nil {
		return "", gateway.ErrUnavailable
	}
	if only.ID == "" {
		// None or several: with no chat to hold a choice there is no one to ask.
		list, err := c.a.studioConnectors.Connections(ctx, user, addonID)
		if err == nil && len(list) == 0 {
			return "", &gateway.CredentialRefusal{Code: gateway.CodeNoCredential}
		}
		return "", &gateway.CredentialRefusal{Code: gateway.CodeSelectConnection}
	}
	return only.ID, nil
}

// chatConnectionName tells the chat adapter the display name of the binding a
// call of the chat uses, so a tool result can say which connection acted. The
// chat is the one the host bound to the call, never a name the model wrote.
func (a *Application) chatConnectionName(ctx context.Context, conversationID, bindingID string) string {
	b, ok := hostops.BindingOf(ctx)
	if !ok || b.ChatID != conversationID || a.studioConnectors == nil {
		return ""
	}
	return a.studioConnectors.ConnectionName(ctx, b.Principal, bindingID)
}

// addonApprovalRelaxed says whether the person's own setting lets a tool of an
// add-on run without a confirmation for this call. All of these must hold, and
// any doubt is no:
//
//   - the call belongs to a chat the host bound to it (a call without a chat
//     asks), and the chat is the actor's own;
//   - the person chose "skip" for this tool and the chat qualifies: the
//     person's own chat, or a messaging chat whose senders are all paired
//     (see studio.Service.ApprovalRelaxed).
func (a *Application) addonApprovalRelaxed(ctx context.Context, actor contract.Actor, addonID, tool string) bool {
	b, ok := hostops.BindingOf(ctx)
	if !ok || a.studioService == nil {
		return false
	}
	user := addonWorkspacePrincipal(a.authDB != nil)(actor)
	if user == "" || b.Principal != user {
		return false
	}
	return a.studioService.ApprovalRelaxed(ctx, user, b.ChatID, addonID, tool)
}

// recordRelaxedRun adds a run without a confirmation to the recent decisions of
// the connection that acted, next to the broker's own audit line.
func (a *Application) recordRelaxedRun(ctx context.Context, run policy.RelaxedRun) {
	b, ok := hostops.BindingOf(ctx)
	if !ok || a.studioService == nil || run.ConnectionID == "" {
		return
	}
	a.studioService.RecordRelaxedRun(run.ConnectionID, b.ChatID, run.Tool, run.Outcome)
}
