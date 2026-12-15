package application

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// StudioTriggers returns the trigger host of the chats, or nil when it could
// not be built.
func (a *Application) StudioTriggers() *studio.Triggers { return a.studioTriggers }

// initStudioTriggerStore opens the store of the triggers, beside the chats:
// GORM on the auth database, JSON files under the data path, or memory.
func (a *Application) initStudioTriggerStore() error {
	var (
		st  triggers.Store
		err error
	)
	switch {
	case a.authDB != nil:
		st, err = triggers.NewGORM(a.authDB)
	case a.applicationConfig.DataPath != "":
		st, err = triggers.NewJSON(filepath.Join(a.applicationConfig.DataPath, "chats", "triggers"))
	default:
		st, err = triggers.NewJSON("")
	}
	if err != nil {
		return err
	}
	a.studioTriggerStore = st
	return nil
}

// startStudioTriggers builds the trigger host and starts its loop. Triggers
// are stored beside the chats: GORM on the auth database, JSON files under the
// data path, or memory. A cluster runs the Runner on one frontend at a time:
// the one that holds the advisory lock, which it keeps until it stops or loses
// its database session.
func (a *Application) startStudioTriggers(svc *studio.Service) {
	if a.applicationConfig.DisableTriggers {
		xlog.Info("Triggers are turned off (LOCALAI_DISABLE_TRIGGERS)")
		return
	}
	st := a.studioTriggerStore
	if st == nil {
		return
	}
	cfg := a.applicationConfig
	opts := studio.TriggerOptions{Store: st, Retention: a.triggerRunRetention(), Limits: func() studio.TriggerLimits {
		return studio.TriggerLimits{
			RunLimit: cfg.EffectiveChatsTriggerRunLimit(), MaxPerUser: cfg.EffectiveChatsTriggerMaxPerUser(),
			MaxDailyCap: cfg.EffectiveChatsTriggerMaxDailyCap(),
		}
	}, Access: a.studioAddonAccess()}
	if a.Distributed() != nil && a.authDB != nil {
		opts.Lead = a.studioLeader(advisorylock.KeyChatsTriggers, "Triggers")
	}
	opts.Sources = a.watchSources
	opts.Catalog = a.automationCatalog
	// Describe can carry an opened connection credential. Until the carrier
	// has a describe operation that binds the actor and checks the binding on
	// the owner, keep this runtime call local rather than forwarding a secret.
	opts.Describe = func(ctx context.Context, addonID string, req contract.EventsRequest) (contract.EventsResponse, error) {
		m := a.addonManager
		if m == nil {
			return contract.EventsResponse{}, studio.ErrDescribeUnavailable
		}
		return m.Events(ctx, addonID, req)
	}
	opts.AddonAccess = a.triggerAddonAccess
	opts.Poll = a.pollAddonEvents
	opts.MayReport = func(addonID string) bool {
		au := a.addonAuthority()
		if au == nil {
			return true
		}
		ok, _ := au.Allows(addonID, contract.EventsEmitOp)
		return ok
	}
	opts.PollInterval = func() time.Duration { return cfg.AutomationsPollInterval }
	// The workflows run where the triggers run, under the same lock.
	a.startStudioWorkflows(svc, opts.Lead)
	host, err := studio.NewTriggers(svc, opts)
	if err != nil {
		xlog.Warn("Triggers disabled: failed to start", "error", err)
		return
	}
	svc.SetTriggers(host)
	ctx := a.backgroundContext()
	ctx, cancel := context.WithCancel(ctx)
	a.studioTriggers, a.studioTriggersStop = host, cancel
	go host.Run(ctx)
}

// triggerRunRetention turns the operator's settings into what the Runner
// takes. A negative number of days keeps the runs forever.
func (a *Application) triggerRunRetention() triggers.RunRetention {
	cfg := a.applicationConfig
	ret := triggers.RunRetention{Keep: cfg.TriggerRunKeep}
	if cfg.TriggerRunRetentionDays != 0 {
		ret.MaxAge = time.Duration(cfg.TriggerRunRetentionDays) * 24 * time.Hour
	}
	return ret
}

// initStudioWorkflowStore opens the store of the workflows, beside the
// triggers: GORM on the auth database, JSON files under the data path, or
// memory.
func (a *Application) initStudioWorkflowStore() error {
	var (
		st  wfstore.Store
		err error
	)
	switch {
	case a.authDB != nil:
		st, err = wfstore.NewGORM(a.authDB)
	case a.applicationConfig.DataPath != "":
		st, err = wfstore.NewJSON(filepath.Join(a.applicationConfig.DataPath, "chats", "workflows"))
	default:
		st, err = wfstore.NewJSON("")
	}
	if err != nil {
		return err
	}
	a.studioWorkflowStore = st
	return nil
}

// startStudioWorkflows builds the workflows host before the trigger host,
// which hands it the events of the triggers that start a workflow. It
// advances the runs on the frontend that leads the triggers: lead is the
// same lock, so one process runs both.
func (a *Application) startStudioWorkflows(svc *studio.Service, lead func(context.Context) bool) {
	st := a.studioWorkflowStore
	if st == nil {
		return
	}
	cfg := a.applicationConfig
	w, err := studio.NewWorkflows(svc, studio.WorkflowOptions{Store: st, Lead: lead, CallAddon: a.callAddonForWorkflow,
		Extract: a.extractForWorkflow, Decide: a.decideForWorkflow,
		ApprovalsOff: func() bool { return cfg.AutomationsSkipApprovals }})
	if err != nil {
		xlog.Warn("Workflows disabled: failed to start", "error", err)
		return
	}
	svc.SetWorkflows(w)
	ctx, cancel := context.WithCancel(a.backgroundContext())
	a.studioWorkflows, a.studioWorkflowsStop = w, cancel
	go w.Run(ctx)
}

// addonDiscovery is resolved per request because Studio may start before add-ons.
func (a *Application) addonDiscovery() gateway.Discovery {
	if a.addonGateway == nil {
		return nil
	}
	return a.addonGateway
}

func (a *Application) automationSources(ctx context.Context) ([]addons.AutomationSource, error) {
	if d := a.addonDiscovery(); d != nil {
		return d.AutomationSources(ctx)
	}
	if cfg := a.ApplicationConfig(); cfg != nil && !cfg.Addons.Enabled {
		return nil, nil
	}
	return nil, gateway.ErrUnavailable
}

func (a *Application) watchSources(ctx context.Context) ([]studio.WatchSource, error) {
	srcs, err := a.automationSources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]studio.WatchSource, 0, len(srcs))
	for _, s := range srcs {
		if len(s.Events) > 0 {
			out = append(out, studio.WatchSource{ID: s.AddonID, Title: s.Title, Events: s.Events})
		}
	}
	return out, nil
}

func (a *Application) automationCatalog(ctx context.Context) ([]studio.CatalogSource, error) {
	srcs, err := a.automationSources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]studio.CatalogSource, 0, len(srcs))
	for _, s := range srcs {
		out = append(out, studio.CatalogSource{ID: s.AddonID, Title: s.Title, Events: s.Events, Tools: s.Tools})
	}
	return out, nil
}

// pollAddonEvents asks an add-on of this process for its new events.
func (a *Application) pollAddonEvents(ctx context.Context, addonID string, req contract.EventsRequest) (contract.EventsResponse, error) {
	m := a.addonManager
	if m == nil {
		return contract.EventsResponse{}, studio.ErrAddonsElsewhere
	}
	resp, err := m.Events(ctx, addonID, req)
	return resp, elsewhere(err)
}

// elsewhere marks the error of a process that does not own the add-ons: it
// leads the triggers, but the add-ons run on another one.
func elsewhere(err error) error {
	if errors.Is(err, addons.ErrNotOwner) {
		return fmt.Errorf("%w: %w", studio.ErrAddonsElsewhere, err)
	}
	return err
}

// The owner decides which declarations a chat principal may use. A denial is
// an empty picker; an owner outage must not look like the user lost access.
func (a *Application) triggerAddonAccess(ctx context.Context, user string) (map[string]bool, error) {
	d := a.addonDiscovery()
	if d == nil {
		if cfg := a.ApplicationConfig(); cfg != nil && !cfg.Addons.Enabled {
			return nil, nil
		}
		return nil, gateway.ErrUnavailable
	}
	actor, err := (&studioAddons{mode: a.AddonOwnershipMode()}).actor(user)
	if err != nil {
		return nil, nil
	}
	list, err := d.Apps(ctx, actor)
	if errors.Is(err, gateway.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", gateway.ErrUnavailable, err)
	}
	return list.ToolAccess, nil
}

// addonAllowed says whether user may use the add-on: an account that may use
// add-ons and holds the features the add-on's host operations need.
func (a *Application) addonAllowed(ctx context.Context, user, addonID string) bool {
	b, ok := a.StudioAddonTools().(*studioAddons)
	return !ok || b.mayUse(ctx, a.AuthDB(), user, addonID)
}
