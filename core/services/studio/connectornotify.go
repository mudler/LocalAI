package studio

import (
	"context"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
)

// NotifyView is where messages for the owner of a connection go, and the chats
// the owner may choose from.
type NotifyView struct {
	// Set is the chat the owner chose, or "".
	Set string
	// Using is the chat messages go to now and where it comes from; Chat is
	// empty when there is none.
	Using connectors.NotifyTarget
	// Choices are the chats the host knows for this connection.
	Choices []connectors.NotifyChoice
}

// ConnectorNotify reads where messages for the owner of a connection go.
func (c *Connectors) ConnectorNotify(ctx context.Context, user, id string) (NotifyView, error) {
	b, err := c.owned(ctx, user, id)
	if err != nil {
		return NotifyView{}, err
	}
	return c.notifyView(ctx, b)
}

func (c *Connectors) notifyView(ctx context.Context, b connectors.Binding) (NotifyView, error) {
	if b.CredentialsOnly() {
		return NotifyView{}, connectors.ErrNotFound // such a connection receives no message
	}
	senders, err := c.o.Store.Senders(ctx, b.ID, 0)
	if err != nil {
		return NotifyView{}, err
	}
	now := c.o.Clock()
	return NotifyView{Set: b.NotifyChat, Using: b.EffectiveNotify(senders, now), Choices: b.NotifyChoices(senders, now)}, nil
}

// SetConnectorNotify makes chat the notification chat of a connection of the
// user. It is one of the chats that ConnectorNotify offers: this route is the
// one-click choice of a chat the host already knows, and any other ID is set
// by editing the connection. Only the owner reaches it, through their own
// session; no add-on route calls it.
func (c *Connectors) SetConnectorNotify(ctx context.Context, user, id, chat string) (NotifyView, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	b, err := c.owned(ctx, user, id)
	if err != nil {
		return NotifyView{}, err
	}
	view, err := c.notifyView(ctx, b)
	if err != nil {
		return NotifyView{}, err
	}
	if !slices.ContainsFunc(view.Choices, func(x connectors.NotifyChoice) bool { return x.Chat == chat }) {
		return NotifyView{}, connectorBad("%s is not a chat this connection knows; choose one of the listed chats or set the ID in the connection", chat)
	}
	b.NotifyChat = chat
	if err := connectors.Validate(b); err != nil {
		return NotifyView{}, err
	}
	b.Updated = c.o.Clock().UTC()
	if err := c.o.Store.PutBinding(ctx, b); err != nil {
		return NotifyView{}, err
	}
	return c.notifyView(ctx, b)
}
