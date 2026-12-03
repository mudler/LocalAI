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
	if a.ownsAddonsOnly() {
		// A dedicated add-on owner has no models, and nothing forwards a call
		// to a frontend, as for connector.inbound.
		h.ChatOff = errNoChatHere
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
