// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// AddonDelegationsStore returns the store of what people delegate to add-ons
// (a binding, a model) and of the actions of the messages add-ons send. It is
// created once, so the routes, the host operations and the connector manager
// share it. With an account database it lives there, shared by every frontend
// and the add-on owner; without one it is a file for the one local owner. An
// error is cached: a store that cannot be opened stays unavailable rather than
// fall back to a copy that another process would not see.
func (a *Application) AddonDelegationsStore() (delegations.Store, error) {
	a.addonDelegationsOnce.Do(func() {
		if db := a.authDB; db != nil {
			s, err := delegations.NewGormStore(db)
			if err != nil {
				a.addonDelegationsErr = fmt.Errorf("open the add-on delegation tables: %w", err)
				return
			}
			a.addonDelegations = s
			return
		}
		path := ""
		if dp := a.applicationConfig.DataPath; dp != "" {
			path = filepath.Join(dp, "addon-delegations.json")
		} else {
			xlog.Warn("No data path and no account database: add-on delegations are kept in memory only and do not survive a restart")
		}
		s, err := delegations.NewFileStore(path)
		if err != nil {
			a.addonDelegationsErr = fmt.Errorf("open the add-on delegations file %q: %w", path, err)
			return
		}
		a.addonDelegations = s
	})
	return a.addonDelegations, a.addonDelegationsErr
}

// addonDelegationsOrNil is the store for a user that does without it when it
// cannot be opened.
func (a *Application) addonDelegationsOrNil() delegations.Store {
	s, err := a.AddonDelegationsStore()
	if err != nil {
		xlog.Warn("The add-on delegations are unavailable", "error", err)
		return nil
	}
	return s
}

// AddonDelegationOwner is the name a delegation of user is stored under: the
// owner name of the chats and the connector bindings, so a delegation and
// the binding it names agree on who owns them. Without accounts there is one
// local owner.
func (a *Application) AddonDelegationOwner(user string) string {
	if a.authDB == nil || user == "" {
		return studio.AnonymousPrincipal
	}
	return user
}

// AddonOwnerMayConnect says whether the owner of a delegation may use
// connections now.
func (a *Application) AddonOwnerMayConnect(owner string) bool {
	if a.authDB == nil {
		return owner == studio.AnonymousPrincipal
	}
	return addonFeatureCheck(a.authDB)(owner, auth.FeatureConnectors)
}

// errNoChatHere is the answer of model.chat on a process that runs no models.
const errNoChatHere = "this add-on owner runs no models and is not part of a distributed cluster, so it cannot hand model.chat to a frontend; start it in distributed mode (same database and NATS as the frontends) or run a combined process"

// errNoAgentsHere is the answer of agent.run on a process that runs no chats.
const errNoAgentsHere = "this add-on owner runs no agents and is not part of a distributed cluster, so it cannot hand agent.run to a frontend; start it in distributed mode (same database and NATS as the frontends) or run a combined process"

// errNoConversationsHere is the answer of the conversation operations on a
// process that runs no chats.
const errNoConversationsHere = "this add-on owner runs no chats and is not part of a distributed cluster, so it cannot hand conversations to a frontend; start it in distributed mode (same database and NATS as the frontends) or run a combined process"

// addonConversations posts into the chats, which start after the broker: they
// are looked up at each call.
type addonConversations struct{ a *Application }

func (c addonConversations) Place(ctx context.Context, owner, chatID string) (hostops.ConversationPlace, error) {
	svc, err := (addonAgentRunner{a: c.a}).svc()
	if err != nil {
		return hostops.ConversationPlace{}, err
	}
	p, err := svc.AddonConversationPlace(ctx, owner, chatID)
	if errors.Is(err, session.ErrNotFound) {
		return hostops.ConversationPlace{}, hostops.ErrNotFound
	}
	if err != nil {
		return hostops.ConversationPlace{}, err
	}
	out := hostops.ConversationPlace{ChatID: p.ChatID, Reason: p.Reason, Closed: p.Closed, PlatformChat: p.Chat, Thread: p.Thread}
	if p.Binding != nil {
		b := p.Binding.Binding
		out.Connection = &hostops.NotifyBinding{ID: b.ID, Owner: b.Owner, Kind: b.Kind, Name: b.Name, NotifyChat: b.NotifyChat, Enabled: b.Enabled, Buttons: p.Binding.Buttons, AgentID: b.AgentID}
	}
	return out, nil
}

func (c addonConversations) Post(ctx context.Context, owner string, in hostops.ConversationMessage) (bool, []contract.MessageFileResult, error) {
	svc, err := (addonAgentRunner{a: c.a}).svc()
	if err != nil {
		return false, nil, err
	}
	store, err := c.a.AddonDelegationsStore()
	if err != nil {
		return false, nil, err
	}
	// The place the operation checked; the service reads it again under the
	// claim of the chat and refuses when it moved.
	place := studio.AddonPlace{ChatID: in.Place.ChatID, Chat: in.Place.PlatformChat, Thread: in.Place.Thread}
	if b := in.Place.Connection; b != nil {
		if in.Handle == "" {
			return false, nil, hostops.Refusal("the conversation handle is missing")
		}
		ab := studio.AddonBinding{Buttons: b.Buttons}
		ab.Binding.ID = b.ID
		place.Binding = &ab
	}
	queued, outcomes, err := svc.PostAddonConversation(ctx, owner, studio.AddonPost{Handle: in.Handle, Place: place, AddonID: in.AddonID, Notification: in.Notification,
		Text: in.Text, Actions: in.Actions, Code: in.Code, Files: in.Files, OnFail: func() {
			if len(in.Actions) == 0 {
				return
			}
			if err := store.DeleteNotification(context.Background(), in.Notification); err != nil {
				xlog.Warn("Could not remove the actions of an add-on message that was not sent", "error", err)
			}
		}})
	switch {
	case errors.Is(err, studio.ErrAddonSentNotKept):
		// First: the error holds the cause too, and the copies must stay.
		xlog.Warn("An add-on message went to its connection but is not in the conversation", "error", err)
		return false, nil, hostops.UnknownOutcome("the message went to the connection but is not in the conversation; check it before you try again")
	case errors.Is(err, studio.ErrAddonBusy):
		return false, nil, hostops.Refusal("the assistant is answering in the conversation; try again later")
	case errors.Is(err, studio.ErrAddonPlaceChanged):
		return false, nil, hostops.Refusal("the conversation changed; try again later")
	case errors.Is(err, studio.ErrBindingOff):
		return false, nil, hostops.Refusal("the connection of the conversation is turned off")
	case errors.Is(err, studio.ErrOutboxFull):
		return false, nil, hostops.Refusal("too many messages wait for the connection of the conversation")
	case errors.Is(err, session.ErrNotFound):
		return false, nil, hostops.ErrNotFound
	}
	return queued, outcomes, err
}

// addonRunPolicy reads what the owner delegated for the runs of one agent,
// for the chats of those runs. A delegation of another owner reads as none.
// An agent the delegation does not name gets no tool and no grant.
func (a *Application) addonRunPolicy(ctx context.Context, owner, delegationID, agentID string) (studio.AddonRunPolicy, bool, error) {
	store, err := a.AddonDelegationsStore()
	if err != nil {
		return studio.AddonRunPolicy{}, false, err
	}
	d, ok, err := store.ByID(ctx, delegationID)
	if err != nil || !ok || d.UserID != owner {
		return studio.AddonRunPolicy{}, false, err
	}
	pol := studio.AddonRunPolicy{AddonID: d.AddonID}
	ag, found := d.AgentByID(agentID)
	if !found {
		return pol, true, nil
	}
	follows := false
	if ag.Inherits() {
		facts, ok, err := a.addonRunFacts(ctx, owner, d.AddonID)
		if err != nil {
			return studio.AddonRunPolicy{}, false, err
		}
		follows = ok && followsAgent(facts, ag)
	}
	return agentRunPolicy(d.AddonID, ag, follows), true, nil
}

// addonRunFacts is addonFacts for the runs of owner, which a frontend that
// does not own the add-ons has too: it reads the owner's list as that person.
func (a *Application) addonRunFacts(ctx context.Context, owner, addonID string) (hostops.AddonFacts, bool, error) {
	facts, ok, err := a.addonFacts(ctx, addonID)
	if !errors.Is(err, addons.ErrNotOwner) || a.addonGateway == nil {
		return facts, ok, err
	}
	actor, err := (&studioAddons{mode: a.AddonOwnershipMode()}).actor(owner)
	if err != nil {
		return hostops.AddonFacts{}, false, err
	}
	list, err := a.addonGateway.Apps(ctx, actor)
	if err != nil {
		return hostops.AddonFacts{}, false, err
	}
	facts, ok = factsOf(list.Apps, addonID)
	return facts, ok, nil
}

// followsAgent says whether the installed version of the add-on takes the
// inherit mode as the person chose it: a version without the mode since then
// asks them again.
func followsAgent(facts hostops.AddonFacts, ag delegations.DelegatedAgent) bool {
	return facts.RunTools && ag.RunToolsSince == facts.RunToolsSince
}

// agentRunPolicy is the choice for one agent as its runs take it. follows says
// that the installed version of the add-on takes the inherit mode: without it
// the runs have the listed tools, as before the mode.
func agentRunPolicy(addonID string, ag delegations.DelegatedAgent, follows bool) studio.AddonRunPolicy {
	pol := studio.AddonRunPolicy{AddonID: addonID, AgentID: ag.Agent, Acts: ag.Acts}
	if ag.Inherits() {
		// The excluded tools are not on the list, so they stay off also
		// without the mode.
		pol.Inherit, pol.Excluded = follows, ag.Excluded
	}
	for _, t := range ag.Tools {
		pol.Tools = append(pol.Tools, studio.AddonRunTool{Name: t.Name, Source: t.Source, Hash: t.Hash})
	}
	return pol
}

// Tools lists the tools that a run of the agent would have now.
func (r addonAgentRunner) Tools(ctx context.Context, owner, delegation, agentID string) ([]contract.DelegationTool, error) {
	svc := r.a.studioService
	if svc == nil {
		return nil, studio.ErrAgentsOff
	}
	list, err := svc.AddonRunEffectiveTools(ctx, owner, delegation, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]contract.DelegationTool, 0, len(list))
	for _, t := range list {
		out = append(out, contract.DelegationTool{Name: t.Name, Source: t.Kind, Server: t.Server, ReadOnly: t.ReadOnly})
	}
	return out, nil
}

// callAddonTool runs one reading tool for tool.call.
func (a *Application) callAddonTool(ctx context.Context, owner string, in hostops.ToolCall) (hostops.ToolOutcome, error) {
	svc, err := (addonAgentRunner{a: a}).svc()
	if err != nil {
		return hostops.ToolOutcome{}, err
	}
	out, failed, err := svc.CallAddonTool(ctx, owner, in.Delegation, in.AgentID, in.Tool, in.Arguments)
	switch {
	case errors.Is(err, studio.ErrAddonToolNotAllowed):
		return hostops.ToolOutcome{}, hostops.ErrToolNotAllowed
	case errors.Is(err, studio.ErrAddonToolWrites):
		return hostops.ToolOutcome{}, hostops.ErrToolWrites
	case errors.Is(err, studio.ErrAddonRunAgentGone):
		return hostops.ToolOutcome{}, hostops.ErrAgentGone
	case errors.Is(err, studio.ErrAgentFolderMissing):
		return hostops.ToolOutcome{}, hostops.Refusal("a folder of the agent is missing")
	case errors.Is(err, studio.ErrAddonRunsOff):
		return hostops.ToolOutcome{}, hostops.Refusal("the person may not run agents now")
	case errors.Is(err, studio.ErrAgentsOff):
		return hostops.ToolOutcome{}, hostops.Refusal("saved agents are off on this server")
	}
	return hostops.ToolOutcome{OK: !failed, Output: out}, err
}

// addonToolLimits are the limits of the direct tool calls of one delegation.
func (a *Application) addonToolLimits() (perHour, atOnce int) {
	return a.applicationConfig.EffectiveChatsAddonToolCallsPerHour(), a.applicationConfig.EffectiveChatsAddonToolCallsAtOnce()
}

// addonRunLimits are the limits of the agent runs of one delegation, from the
// runtime settings as they are now.
func (a *Application) addonRunLimits() (perHour, atOnce int) {
	return a.applicationConfig.EffectiveChatsAddonRunsPerHour(), a.applicationConfig.EffectiveChatsAddonRunsAtOnce()
}

// addonAgentRunner runs the delegated agents as unattended runs of the
// chats service, which starts after the broker: it is looked up at each call.
type addonAgentRunner struct{ a *Application }

func (r addonAgentRunner) svc() (*studio.Service, error) {
	if r.a.studioService == nil {
		return nil, hostops.Refusal("the chats are off on this server")
	}
	return r.a.studioService, nil
}

func (r addonAgentRunner) Start(ctx context.Context, owner string, in hostops.AgentRunStart) (string, error) {
	svc, err := r.svc()
	if err != nil {
		return "", err
	}
	id, err := svc.StartAddonRun(ctx, owner, studio.AddonRunInput{Delegation: in.Delegation, AddonID: in.AddonID,
		AgentID: in.AgentID, Input: in.Input, Data: in.Data, Wait: in.Wait})
	if busy := (*studio.AgentBusyError)(nil); errors.As(err, &busy) {
		// An add-on that does not take a run that waits is told at once, in
		// plain words that name the agent.
		return "", hostops.Refusal(busy.Text)
	}
	if errors.Is(err, studio.ErrAgentQueueFull) {
		return "", hostops.Refusal(strings.TrimPrefix(err.Error(), studio.ErrAgentQueueFull.Error()+": "))
	}
	switch {
	case errors.Is(err, studio.ErrAgentPaused):
		return "", hostops.ErrAgentPaused
	case errors.Is(err, studio.ErrAddonRunAgentGone):
		return "", hostops.ErrAgentGone
	case errors.Is(err, studio.ErrAddonRunsOff):
		return "", hostops.Refusal("the person may not run agents now")
	case errors.Is(err, studio.ErrAgentsOff):
		return "", hostops.Refusal("saved agents are off on this server")
	}
	return id, err
}

func (r addonAgentRunner) State(ctx context.Context, owner, delegation, run string) (hostops.AgentRunState, error) {
	svc, err := r.svc()
	if err != nil {
		return hostops.AgentRunState{}, err
	}
	st, err := svc.AddonRun(ctx, owner, delegation, run)
	if errors.Is(err, studio.ErrAddonRunNotFound) {
		return hostops.AgentRunState{}, hostops.ErrRunNotFound
	}
	return hostops.AgentRunState{AgentID: st.AgentID, Running: st.Running, Status: st.Status, Reply: st.Reply, Reason: st.Reason,
		Waiting: st.Waiting, Place: st.Place}, err
}

// AgentRunsAtOnce is the limit of runs at once that the owner set on the
// agent, zero when it has none.
func (r addonAgentRunner) AgentRunsAtOnce(ctx context.Context, owner, agentID string) (int, error) {
	svc, err := r.svc()
	if err != nil {
		return 0, err
	}
	ag, err := svc.Agent(ctx, owner, agentID)
	if err != nil {
		return 0, nil
	}
	return ag.RunsAtOnce, nil
}

// AgentLimit is hostops.AgentScoper: the resources of the add-on that the
// agent may use, from the saved agent and the manifest of the add-on.
func (r addonAgentRunner) AgentLimit(ctx context.Context, owner, agentID, addonID string) (*contract.AgentLimit, error) {
	svc, err := r.svc()
	if err != nil {
		return nil, err
	}
	return svc.AgentLimitFor(ctx, owner, agentID, addonID)
}

func (r addonAgentRunner) Going(ctx context.Context, owner, delegation string) (int, error) {
	svc, err := r.svc()
	if err != nil {
		return 0, err
	}
	return svc.AddonRunsGoing(ctx, owner, delegation)
}

func (r addonAgentRunner) AgentName(ctx context.Context, owner, agentID string) (string, bool, error) {
	svc, err := r.svc()
	if err != nil {
		return "", false, nil
	}
	ag, err := svc.Agent(ctx, owner, agentID)
	if err != nil {
		return "", false, nil
	}
	return ag.Name, true, nil
}

// RegisterAddonDelegated registers the delegated host operations: the
// messages, their actions and the model calls of add-ons for the people who
// delegated a binding or a model to them. It registers nothing without a host
// operation channel. The connector manager and the chats are looked up at each
// call: they start after the broker.
func (a *Application) RegisterAddonDelegated() error {
	if a.addonHostOps == nil {
		return nil
	}
	store, err := a.AddonDelegationsStore()
	if err != nil {
		return err
	}
	h := &hostops.DelegatedHost{
		Store:     store,
		Principal: addonWorkspacePrincipal(a.authDB != nil),
		Allowed: func(_ context.Context, owner, feature string) bool {
			if a.authDB == nil {
				return owner == studio.AnonymousPrincipal
			}
			return addonFeatureCheck(a.authDB)(owner, feature)
		},
		Binding: a.delegatedBinding,
		ResourceAllowed: func(owner, addonID, resourceID string) bool {
			if a.addonPolicy == nil {
				return false
			}
			role, ok, err := a.addonPolicy.StoredRole(owner, policy.ResourceKey{AddonID: addonID, ResourceID: resourceID})
			return err == nil && ok && role != ""
		},
		DataDir: a.addonDataDir,
		// The files service starts after the broker: it is looked up at each
		// call.
		Stage: func(ctx context.Context, r io.Reader, max int64) (string, int64, error) {
			key, size, err := a.StudioFiles().StageFile(ctx, r, max)
			if errors.Is(err, files.ErrUnavailable) {
				return "", 0, hostops.ErrNoFileStore
			}
			return key, size, err
		},
		Discard: func(ctx context.Context, key string) error { return a.StudioFiles().DeleteStaged(ctx, key) },
		Post: func(ctx context.Context, p hostops.NotifyPost) (bool, []contract.MessageFileResult, error) {
			c := a.studioConnectors
			if c == nil {
				if p.Report != nil {
					p.Report(delegations.Delivery{At: time.Now(), Reason: "unavailable", Error: "connectors are off on this server"})
				}
				return false, nil, hostops.Refusal("connectors are off on this server")
			}
			onFail := func() {
				if len(p.Actions) == 0 || p.Shared {
					return
				}
				// Only this copy: the same message on another connection
				// may have arrived, and its answer still stands.
				if err := store.DeleteNotificationOn(context.Background(), p.Notification, p.Binding.ID); err != nil {
					xlog.Warn("Could not remove the actions of an add-on message that was not sent", "error", err)
				}
			}
			post := c.PostCheckedAddonMessage
			if p.Binding.Place {
				post = func(ctx context.Context, bindingID, text string, actions []contract.MessageAction, code string, files []connectors.OutboundFile, onFail func(), chat string, check func(context.Context) bool) (bool, []contract.MessageFileResult, error) {
					return c.PostPlaceAddonMessage(ctx, bindingID, text, actions, code, files, onFail, chat, check, p.Report)
				}
			}
			queued, outcomes, err := post(ctx, p.Binding.ID, p.Text, p.Actions, p.Code, p.Files, onFail, p.Binding.NotifyChat, p.Check)
			switch {
			case errors.Is(err, studio.ErrBindingOff):
				return false, nil, hostops.Refusal("the chosen connection is turned off")
			case errors.Is(err, studio.ErrOutboxFull):
				return false, nil, hostops.Refusal("too many messages wait for the chosen connection")
			}
			return queued, outcomes, err
		},
		Chat: func(ctx context.Context, owner string, body []byte) ([]byte, error) {
			svc := a.studioService
			if svc == nil {
				return nil, hostops.Refusal("the chats are off on this server")
			}
			out, err := svc.AddonChat(ctx, owner, body)
			if r := (*studio.AddonChatRefusal)(nil); errors.As(err, &r) {
				return nil, hostops.ChatRefusal(r.Status, r.Message, r.Loading)
			}
			return out, err
		},
	}
	h.Agents = addonAgentRunner{a: a}
	h.Conversations = addonConversations{a: a}
	// The inbox is the notification center, which every role that runs
	// add-ons has, with the chats on or off.
	if n := a.notifier; n != nil {
		h.Inbox = n
	}
	h.Addon = a.addonFacts
	h.MayUse = a.addonOwnerMayUse
	h.RunLimits = a.addonRunLimits
	h.CallTool, h.ToolLimits = a.callAddonTool, a.addonToolLimits
	if c := a.applicationConfig.Context; c != nil {
		h.Done = c.Done()
	}
	if a.ownsAddonsOnly() {
		// A dedicated add-on owner has no models and runs no chats. In
		// distributed mode it hands these operations to a frontend over the
		// peer link; the delegation, the consent and the limits are still
		// checked here, from the shared records.
		if d := a.Distributed(); d != nil && d.Replies != nil {
			remote := addonRemoteOps{bus: d.Replies}
			h.Agents, h.Conversations = remote, remote
			h.Chat, h.CallTool = remote.Chat, remote.CallTool
		} else {
			h.ChatOff = errNoChatHere
			h.AgentsOff = errNoAgentsHere
			h.ConversationsOff = errNoConversationsHere
		}
	}
	if err := hostops.RegisterDelegated(a.addonHostOps.Broker, h); err != nil {
		return err
	}
	a.addonNotifications.Store(h)
	return nil
}

// addonFacts is the host's record of an enabled add-on: the name it is shown
// by and its declared pages.
func (a *Application) addonFacts(ctx context.Context, addonID string) (hostops.AddonFacts, bool, error) {
	if a.addonManager == nil {
		return hostops.AddonFacts{}, false, nil
	}
	list, err := a.addonManager.EnabledApps(ctx)
	if err != nil {
		return hostops.AddonFacts{}, false, err
	}
	facts, ok := factsOf(list, addonID)
	return facts, ok, nil
}

// factsOf finds the record of an enabled add-on in the list of the manager.
func factsOf(list []apps.App, addonID string) (hostops.AddonFacts, bool) {
	for _, app := range list {
		if app.ID != addonID || !app.Enabled {
			continue
		}
		facts := hostops.AddonFacts{Name: app.Title, Purposes: app.Delegation.PurposeIDs(), Roles: app.Delegation.RoleIDs(), FeatureLevel: app.FeatureLevel, RunTools: app.Delegation.RunsFollowAgent(), RunToolsSince: app.RunToolsSince}
		if app.UI != nil {
			facts.Pages = app.UI.Pages
		}
		return facts, true
	}
	return hostops.AddonFacts{}, false
}

// addonOwnerMayUse refuses an owner whose account is off or who may no longer
// use the add-on.
func (a *Application) addonOwnerMayUse(ctx context.Context, owner, addonID string) error {
	check := a.studioAddonAccess()
	if check == nil {
		if owner != studio.AnonymousPrincipal {
			return errors.New("no such account")
		}
		return nil
	}
	return check(ctx, owner, addonID)
}

// delegatedBinding reads a binding for the delegated operations.
func (a *Application) delegatedBinding(ctx context.Context, id string) (hostops.NotifyBinding, error) {
	c := a.studioConnectors
	if c == nil {
		return hostops.NotifyBinding{}, hostops.ErrNotFound
	}
	ab, err := c.AddonBindingOf(ctx, id)
	if errors.Is(err, connectors.ErrNotFound) {
		return hostops.NotifyBinding{}, hostops.ErrNotFound
	}
	if err != nil {
		return hostops.NotifyBinding{}, err
	}
	b := ab.Binding
	return hostops.NotifyBinding{ID: b.ID, Owner: b.Owner, Kind: b.Kind, Name: b.Name, NotifyChat: ab.Notify.Chat, NotifySource: ab.Notify.Source, Enabled: b.Enabled && ab.Available, Channels: ab.Channels, NotifyLabel: ab.NotifyLabel, Buttons: ab.Buttons, AgentID: b.AgentID}, nil
}
