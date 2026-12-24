// SPDX-License-Identifier: MIT
package routes

import (
	"context"
	"errors"
	"slices"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/http/auth"
	endpoints "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/pins"
	"github.com/mudler/LocalAI/core/services/addons/usersettings"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// RegisterAddonNavigationRoutes registers the user-scoped routes of the
// Add-ons drawer: the built-in tiles and the pins. They sit outside the addons
// feature group on purpose, so a user who sees built-in tiles can open and pin
// them. RegisterAddonRoutes and RegisterAddonRoutesFor are not touched, so the
// tests of the existing add-on routes pass without edits.
//
// It returns an error when the pin store cannot be opened, for example a
// corrupt pins file. Startup must stop then: a memory-only fallback would lose
// every unpin at the next restart.
func RegisterAddonNavigationRoutes(e *echo.Echo, a *application.Application, gate ...echo.MiddlewareFunc) error {
	store, err := a.AddonPinStore()
	if err != nil {
		return err
	}
	e.GET("/api/addons/builtin", endpoints.ListBuiltin(a.AuthDB()), gate...)
	RegisterAddonPinRoutes(e, a.AddonGateway(), a.AuthDB(), a.AddonOwnershipMode(), &pins.Service{Store: store}, gate...)
	return nil
}

// RegisterAddonUserSettingsRoutesFor opens the settings store of a and registers
// the per-person settings routes. They are separate from the navigation routes
// because the add-on ID is a path parameter here, not a reserved first segment.
// It returns an error when the store cannot be opened: startup must stop rather
// than keep a copy that another frontend would not see.
func RegisterAddonUserSettingsRoutesFor(e *echo.Echo, a *application.Application, gate ...echo.MiddlewareFunc) error {
	settings, err := a.AddonUserSettingsStore()
	if err != nil {
		return err
	}
	RegisterAddonUserSettingsRoutes(e, a.AddonGateway(), a.AuthDB(), a.AddonOwnershipMode(), settings, gate...)
	return nil
}

// RegisterAddonUserSettingsRoutes registers the two routes of the per-person
// settings that an add-on declares in its manifest. The person's answers are
// kept by the host (the account database every frontend shares, or one file
// without accounts), so they are the same on every frontend. The write takes
// only the person's own browser session. No MCP tool maps to them: a model
// must not be able to change a setting that limits what it may do.
func RegisterAddonUserSettingsRoutes(e *echo.Echo, gw *gateway.Gateway, db *gorm.DB, ownership string, store usersettings.Store, gate ...echo.MiddlewareFunc) {
	mode := endpoints.WithOwnership(ownership)
	decl := endpoints.GatewayUserSettings(gw)
	read := append(append([]echo.MiddlewareFunc{}, gate...), auth.RequireFeature(db, auth.FeatureAddons))
	write := append(append([]echo.MiddlewareFunc{}, read...), auth.CSRFMiddleware(), endpoints.BrowserProtection())
	e.GET("/api/addons/:id/user-settings", endpoints.GetUserSettings(decl, store, db, mode), read...)
	e.PUT("/api/addons/:id/user-settings", endpoints.PutUserSetting(decl, store, db, mode), write...)
}

// RegisterAddonPinRoutes registers the user-scoped pin routes: the caller's
// own pins, the pins for everyone and the caller's dismissals of those. The
// caller is filtered like the Apps list. Only an administrator changes the
// pins for everyone; no MCP tool maps to them, like the other add-on routes.
func RegisterAddonPinRoutes(e *echo.Echo, gw *gateway.Gateway, db *gorm.DB, ownership string, svc *pins.Service, gate ...echo.MiddlewareFunc) {
	mode := endpoints.WithOwnership(ownership)
	admin := auth.NoopMiddleware()
	if db != nil {
		admin = auth.RequireAdmin()
	}
	write := append(append([]echo.MiddlewareFunc{}, gate...), auth.CSRFMiddleware(), endpoints.BrowserProtection())
	adminWrite := append(append([]echo.MiddlewareFunc{}, gate...), admin, auth.CSRFMiddleware(), endpoints.BrowserProtection())
	e.GET("/api/addons/pins", endpoints.GetPins(gw, db, svc, mode), gate...)
	e.PUT("/api/addons/pins", endpoints.PutPins(gw, db, svc, mode), write...)
	e.GET("/api/addons/pins/global", endpoints.GetGlobalPins(gw, db, svc, mode), gate...)
	e.PUT("/api/addons/pins/global", endpoints.PutGlobalPins(gw, db, svc, mode), adminWrite...)
	e.GET("/api/addons/pins/dismissed", endpoints.GetDismissedPins(gw, db, svc, mode), gate...)
	e.PUT("/api/addons/pins/dismissed", endpoints.PutDismissedPins(gw, db, svc, mode), write...)
}

// RegisterAddonDelegationRoutesFor registers the routes with which a person
// chooses what to delegate to an add-on: a connection it may message and a
// model it may run for them. The store is the one the host operations read.
// No MCP tool maps to them: a model must not be able to give an add-on access
// to a person's connections or models.
func RegisterAddonDelegationRoutesFor(e *echo.Echo, a *application.Application, gate ...echo.MiddlewareFunc) error {
	store, err := a.AddonDelegationsStore()
	if err != nil {
		return err
	}
	db := a.AuthDB()
	deps := endpoints.DelegationDeps{
		Asks:  endpoints.GatewayDelegationAsks(a.AddonGateway()),
		Store: store,
		Owner: a.AddonDelegationOwner,
		Bindings: func(ctx context.Context, owner string) ([]endpoints.DelegationBindingOption, error) {
			c := a.StudioConnectors()
			if c == nil {
				return []endpoints.DelegationBindingOption{}, nil
			}
			list, err := c.OwnerAddonBindings(ctx, owner)
			if err != nil {
				return nil, err
			}
			out := make([]endpoints.DelegationBindingOption, 0, len(list))
			for _, ab := range list {
				b := ab.Binding
				channels := make([]endpoints.DelegationChannel, 0, len(ab.Channels))
				for _, ch := range ab.Channels {
					channels = append(channels, endpoints.DelegationChannel{ID: ch.ID, Label: ch.Label})
				}
				label := ab.NotifyLabel
				if label == "" {
					label = ab.Notify.Chat
				}
				out = append(out, endpoints.DelegationBindingOption{Channels: channels, NotifyLabel: label, Unavailable: !ab.Available, ID: b.ID, Kind: b.Kind, Name: b.Name, Enabled: b.Enabled, NotifyChat: ab.Notify.Chat != "", NotifyUsing: notifyUsing(ab.Notify), Buttons: ab.Buttons})
			}
			return out, nil
		},
		ModelAllowed: func(_ context.Context, user, model string) bool {
			if cl := a.ModelConfigLoader(); cl != nil {
				if _, ok := cl.GetModelConfig(model); !ok {
					return false
				}
			}
			if db == nil {
				return true
			}
			var u auth.User
			if db.Where("id = ? AND status = ?", user, auth.StatusActive).First(&u).Error != nil {
				return false
			}
			return auth.IsModelAllowed(db, &u, model)
		},
	}
	if svc := a.StudioService(); svc != nil {
		// Only the owner's own agents, and only while the owner may run them.
		deps.Agents = func(ctx context.Context, owner string) ([]endpoints.DelegationAgentOption, error) {
			if !svc.AddonRunsAllowed(ctx, owner) {
				return []endpoints.DelegationAgentOption{}, nil
			}
			list, err := svc.Agents(ctx, owner)
			if err != nil {
				return nil, err
			}
			out := make([]endpoints.DelegationAgentOption, 0, len(list))
			for _, ag := range list {
				out = append(out, endpoints.DelegationAgentOption{ID: ag.ID, Name: ag.Name, RunsAtOnce: ag.RunsAtOnce})
			}
			return out, nil
		}
		deps.ServerRunsAtOnce = a.ApplicationConfig().EffectiveChatsAgentRunsAtOnce
		choices := func(got studio.AddonRunChoices, err error) (endpoints.AgentToolChoices, error) {
			if errors.Is(err, agents.ErrNotFound) || errors.Is(err, studio.ErrAgentNotOwner) {
				return endpoints.AgentToolChoices{}, endpoints.ErrNoAgent
			}
			if err != nil {
				return endpoints.AgentToolChoices{}, err
			}
			out := endpoints.AgentToolChoices{Acts: got.Acts, Tools: make([]endpoints.DelegationToolOption, 0, len(got.Tools))}
			for _, t := range got.Tools {
				out.Tools = append(out.Tools, endpoints.DelegationToolOption{Name: t.Name, Writes: t.Writes, Private: t.Private, Personal: t.Personal, Addon: t.Addon, Origin: t.Source, Hash: t.Hash,
					Title: t.Title, Description: t.Description, Source: t.SourceTitle, SourceKind: t.SourceKind, StandIn: t.StandIn, ID: t.ID, Aliases: t.Aliases})
			}
			return out, nil
		}
		deps.AgentTools = func(ctx context.Context, owner, agent string) (endpoints.AgentToolChoices, error) {
			return choices(svc.AddonRunTools(ctx, owner, agent))
		}
		deps.AgentToolsRead = func(ctx context.Context, owner, agent string) (endpoints.AgentToolChoices, error) {
			return choices(svc.AddonRunToolsRead(ctx, owner, agent))
		}
		deps.AgentToolsWith = func(ctx context.Context, owner, agent string, changes []endpoints.AgentSetupChange) (endpoints.AgentToolChoices, error) {
			return choices(svc.AddonRunToolsWith(ctx, owner, agent, setupChanges(changes)))
		}
	}
	RegisterAddonDelegationRoutes(e, deps, db, a.AddonOwnershipMode(), gate...)
	RegisterAddonPlaceRoutes(e, placeDeps(a, deps), db, a.AddonOwnershipMode(), gate...)
	RegisterAgentSetupRoutes(e, agentSetupDeps(a, deps), db, a.AddonOwnershipMode(), gate...)
	RegisterAddonReminderRoutes(e, reminderDeps(a, deps), db, a.AddonOwnershipMode(), gate...)
	return nil
}

// placeDeps wires the place routes. Every frontend answers them itself: the
// grants and the last deliveries are in the shared store, and a test message
// goes out through this process's connectors.
func placeDeps(a *application.Application, d endpoints.DelegationDeps) endpoints.PlaceDeps {
	deps := endpoints.PlaceDeps{Asks: d.Asks, Store: d.Store, Owner: d.Owner,
		MayConnect: func(_ context.Context, owner string) bool { return a.AddonOwnerMayConnect(owner) },
		Places: func() endpoints.PlaceService {
			if c := a.StudioConnectors(); c != nil {
				return c
			}
			return nil
		}}
	if n := a.Notifier(); n != nil {
		deps.Inbox = func(ctx context.Context, owner, addonID, title string) error {
			_, err := n.Add(ctx, notify.Notification{Principal: owner, Origin: addonID, Source: notify.SourceAddon,
				Kind: notify.KindNeedsAttention, Status: notify.StatusOK, Title: title,
				Code: "addon.notice", Params: map[string]any{"addon": addonID, "name": addonID}})
			return err
		}
	}
	return deps
}

// RegisterAddonPlaceRoutes registers the routes of the place picker. A read
// needs the addons feature; a change or a test also needs the person's own
// browser session, which the handler checks. No MCP tool maps to them: a model
// or an add-on must not choose where a person is reached.
func RegisterAddonPlaceRoutes(e *echo.Echo, deps endpoints.PlaceDeps, db *gorm.DB, ownership string, gate ...echo.MiddlewareFunc) {
	mode := endpoints.WithOwnership(ownership)
	read := append(append([]echo.MiddlewareFunc{}, gate...), auth.RequireFeature(db, auth.FeatureAddons))
	write := append(append([]echo.MiddlewareFunc{}, read...), auth.CSRFMiddleware(), endpoints.BrowserProtection())
	e.GET("/api/addons/:id/places", endpoints.GetPlaces(deps, db, mode), read...)
	e.PUT("/api/addons/:id/places", endpoints.PutPlace(deps, db, mode), write...)
	e.DELETE("/api/addons/:id/places/channels", endpoints.DeleteSavedChannel(deps, db, mode), write...)
	e.DELETE("/api/addons/:id/places/:destination", endpoints.DeletePlace(deps, db, mode), write...)
	e.POST("/api/addons/:id/places/test", endpoints.TestPlace(deps, db, mode), write...)
}

// reminderDeps wires the reminder routes. The records and the inbox are shared
// by every frontend; only the test message needs the add-on owner.
func reminderDeps(a *application.Application, d endpoints.DelegationDeps) endpoints.ReminderDeps {
	deps := endpoints.ReminderDeps{Asks: d.Asks, Owner: d.Owner, Bindings: d.Bindings,
		Consent: a.AddonReminderConsent, Withdraw: a.WithdrawAddonReminders}
	// A store that does not open answers 503; it does not stop the server.
	if store, err := a.AddonReminderStore(); err != nil {
		xlog.Warn("The add-on reminder settings are unavailable", "error", err)
	} else {
		deps.Store = store
	}
	if gw := a.AddonGateway(); gw != nil {
		deps.Resources, deps.Test = gw.ListResources, gw.TestReminder
	}
	return deps
}

// RegisterAddonReminderRoutes registers the routes with which a person reads
// and saves their own reminders for one resource of an add-on, and asks for a
// test message. A read needs the addons feature; a change or a test also needs
// the person's own browser session, which the handler checks. No MCP tool maps
// to them: a model or an add-on must not choose where a person is reached.
func RegisterAddonReminderRoutes(e *echo.Echo, deps endpoints.ReminderDeps, db *gorm.DB, ownership string, gate ...echo.MiddlewareFunc) {
	mode := endpoints.WithOwnership(ownership)
	read := append(append([]echo.MiddlewareFunc{}, gate...), auth.RequireFeature(db, auth.FeatureAddons))
	write := append(append([]echo.MiddlewareFunc{}, read...), auth.CSRFMiddleware(), endpoints.BrowserProtection())
	e.GET("/api/addons/:id/reminders/:resource", endpoints.GetReminders(deps, db, mode), read...)
	e.PUT("/api/addons/:id/reminders/:resource", endpoints.PutReminders(deps, db, mode), write...)
	e.POST("/api/addons/:id/reminders/:resource/test", endpoints.TestReminders(deps, db, mode), write...)
}

func setupChanges(changes []endpoints.AgentSetupChange) []studio.AgentSetupChange {
	out := make([]studio.AgentSetupChange, 0, len(changes))
	for _, ch := range changes {
		out = append(out, studio.AgentSetupChange{Op: studio.AgentSetupOp(ch.Op), Value: ch.Value})
	}
	return out
}

// agentSetupDeps wires the agent setup routes to the person's own saved
// agents.
func agentSetupDeps(a *application.Application, d endpoints.DelegationDeps) endpoints.AgentSetupDeps {
	deps := endpoints.AgentSetupDeps{Asks: d.Asks, Store: d.Store, Owner: d.Owner}
	svc := a.StudioService()
	if svc == nil {
		return deps
	}
	deps.States = func(ctx context.Context, owner string, want endpoints.AgentSetupWant) ([]endpoints.AgentSetupAgent, error) {
		list, err := svc.AgentSetupStates(ctx, owner, studio.AgentSetupWant{AddonID: want.AddonID, Skills: want.Skills, Instructions: want.Instructions})
		if err != nil {
			return nil, err
		}
		out := make([]endpoints.AgentSetupAgent, 0, len(list))
		for _, st := range list {
			out = append(out, endpoints.AgentSetupAgent{ID: st.ID, Name: st.Name, Revision: st.Revision, Project: st.Project,
				Has:  endpoints.AgentSetupHas{Addon: st.Has.Addon, Skills: st.Has.Skills, Instructions: st.Has.Instructions, Acts: st.Has.Acts},
				Uses: endpoints.AgentSetupUses{Chats: st.Uses.Chats, ChatsMore: st.Uses.ChatsMore, Automations: st.Uses.Automations}})
		}
		return out, nil
	}
	deps.Apply = func(ctx context.Context, owner, agent, revision string, changes []endpoints.AgentSetupChange) (endpoints.AgentSetupApplied, error) {
		res, err := svc.ApplyAgentSetup(ctx, owner, agent, revision, setupChanges(changes))
		switch {
		case errors.Is(err, agents.ErrNotFound) || errors.Is(err, studio.ErrAgentNotOwner):
			return endpoints.AgentSetupApplied{}, endpoints.ErrNoAgent
		case errors.Is(err, studio.ErrAgentChanged):
			return endpoints.AgentSetupApplied{}, endpoints.ErrSetupConflict
		case errors.Is(err, studio.ErrSetupInvalid) || errors.Is(err, agents.ErrInvalid) || errors.Is(err, studio.ErrUnknownGrant):
			return endpoints.AgentSetupApplied{}, endpoints.ErrSetupRefused
		case err != nil:
			return endpoints.AgentSetupApplied{}, err
		}
		conv := func(list []studio.AgentSetupChange) []endpoints.AgentSetupChange {
			out := make([]endpoints.AgentSetupChange, 0, len(list))
			for _, ch := range list {
				out = append(out, endpoints.AgentSetupChange{Op: string(ch.Op), Value: ch.Value})
			}
			return out
		}
		acts := []string{}
		for _, g := range res.Agent.Builtins {
			if slices.Contains(contract.SetupActs, g) {
				acts = append(acts, g)
			}
		}
		return endpoints.AgentSetupApplied{Revision: res.Revision, Applied: conv(res.Applied), Undo: conv(res.Undo),
			Addons: res.Agent.Addons, Skills: res.Agent.Skills, Instructions: res.Agent.Instructions, Acts: acts}, nil
	}
	return deps
}

// RegisterAgentSetupRoutes registers the routes with which a person reads
// what an add-on suggests for their saved agents and applies what they tick.
// They need the addons and the agents features; a change also needs the
// person's own browser session, which the handler checks. No MCP tool maps to
// them: a model or an add-on must not be able to change a person's agents
// through them.
func RegisterAgentSetupRoutes(e *echo.Echo, deps endpoints.AgentSetupDeps, db *gorm.DB, ownership string, gate ...echo.MiddlewareFunc) {
	mode := endpoints.WithOwnership(ownership)
	read := append(append([]echo.MiddlewareFunc{}, gate...), auth.RequireFeature(db, auth.FeatureAddons), auth.RequireFeature(db, auth.FeatureAgents))
	write := append(append([]echo.MiddlewareFunc{}, read...), auth.CSRFMiddleware(), endpoints.BrowserProtection())
	e.GET("/api/addons/:id/agent-setup", endpoints.GetAgentSetup(deps, db, mode), read...)
	e.POST("/api/addons/:id/agent-setup", endpoints.PostAgentSetup(deps, db, mode), write...)
}

// RegisterAddonDelegationRoutes registers the three delegation routes. A
// read needs the addons feature; a change also needs the person's own browser
// session, which the handler checks.
func RegisterAddonDelegationRoutes(e *echo.Echo, deps endpoints.DelegationDeps, db *gorm.DB, ownership string, gate ...echo.MiddlewareFunc) {
	mode := endpoints.WithOwnership(ownership)
	read := append(append([]echo.MiddlewareFunc{}, gate...), auth.RequireFeature(db, auth.FeatureAddons))
	write := append(append([]echo.MiddlewareFunc{}, read...), auth.CSRFMiddleware(), endpoints.BrowserProtection())
	e.GET("/api/addons/:id/delegation", endpoints.GetDelegation(deps, db, mode), read...)
	e.PUT("/api/addons/:id/delegation", endpoints.PutDelegation(deps, db, mode), write...)
	e.DELETE("/api/addons/:id/delegation", endpoints.DeleteDelegation(deps, db, mode), write...)
}

// notifyUsing is the chat the host took for a connection with none set, or nil.
func notifyUsing(t connectors.NotifyTarget) *endpoints.DelegationNotifyUsing {
	if t.Chat == "" || t.Source == connectors.NotifySet {
		return nil
	}
	return &endpoints.DelegationNotifyUsing{Chat: t.Chat, Source: t.Source}
}
