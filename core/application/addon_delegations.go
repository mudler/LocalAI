// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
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

// errNoChatHere is the answer of model.chat on a process that runs no models.
const errNoChatHere = "this add-on owner runs no models; model.chat needs a combined or distributed process"

// errNoAgentsHere is the answer of agent.run on a process that runs no chats.
const errNoAgentsHere = "this add-on owner runs no agents; agent.run needs a combined or distributed process"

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
	pol.AgentID, pol.Acts = ag.Agent, ag.Acts
	for _, t := range ag.Tools {
		pol.Tools = append(pol.Tools, studio.AddonRunTool{Name: t.Name, Source: t.Source, Hash: t.Hash})
	}
	return pol, true, nil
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
		AgentID: in.AgentID, Input: in.Input, Data: in.Data})
	switch {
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
	return hostops.AgentRunState{AgentID: st.AgentID, Running: st.Running, Status: st.Status, Reply: st.Reply, Reason: st.Reason}, err
}

func (r addonAgentRunner) Going(ctx context.Context, owner, delegation string) (int, error) {
	svc, err := r.svc()
	if err != nil {
		return 0, err
	}
	return svc.AddonRunsGoing(ctx, owner, delegation)
}

func (r addonAgentRunner) AgentName(ctx context.Context, owner, agentID string) (string, bool) {
	svc, err := r.svc()
	if err != nil {
		return "", false
	}
	ag, err := svc.Agent(ctx, owner, agentID)
	if err != nil {
		return "", false
	}
	return ag.Name, true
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
		Post: func(ctx context.Context, p hostops.NotifyPost) (bool, error) {
			c := a.studioConnectors
			if c == nil {
				return false, hostops.Refusal("connectors are off on this server")
			}
			onFail := func() {
				if len(p.Actions) == 0 {
					return
				}
				if err := store.DeleteNotification(context.Background(), p.Notification); err != nil {
					xlog.Warn("Could not remove the actions of an add-on message that was not sent", "error", err)
				}
			}
			queued, err := c.PostAddonMessage(ctx, p.Binding.ID, p.Text, p.Actions, p.Code, onFail)
			switch {
			case errors.Is(err, studio.ErrBindingOff):
				return false, hostops.Refusal("the chosen connection is turned off")
			case errors.Is(err, studio.ErrOutboxFull):
				return false, hostops.Refusal("too many messages wait for the chosen connection")
			}
			return queued, err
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
	h.RunLimits = a.addonRunLimits
	h.CallTool, h.ToolLimits = a.callAddonTool, a.addonToolLimits
	if c := a.applicationConfig.Context; c != nil {
		h.Done = c.Done()
	}
	if a.ownsAddonsOnly() {
		// A dedicated add-on owner has no models, and nothing forwards a call
		// to a frontend, as for connector.inbound.
		h.ChatOff = errNoChatHere
		h.AgentsOff = errNoAgentsHere
	}
	return hostops.RegisterDelegated(a.addonHostOps.Broker, h)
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
	return hostops.NotifyBinding{ID: b.ID, Owner: b.Owner, Kind: b.Kind, Name: b.Name, NotifyChat: b.NotifyChat, Enabled: b.Enabled && !b.CredentialsOnly(), Buttons: ab.Buttons}, nil
}
