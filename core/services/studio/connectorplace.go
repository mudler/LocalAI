package studio

import (
	"context"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The place of a connector chat is where the platform shows it: the chat and
// the thread that its latest turn answers. A tool that runs in the
// turn, and the host when a run reports back, need it to write to the same
// place. A connector chat is made for a sender or a thread, not for one
// platform chat, so the host keeps the place of each chat next to the chat
// mapping, under a key that cannot be the ID of a sender. Nothing in the
// store changes: the chat column holds "chat\x1fthread".
const (
	placeKeyPrefix = "place:"
	placeSep       = "\x1f"
	// maxPlaceValue is the width of the chat column of the stores.
	maxPlaceValue = 128
)

func placeKey(chatID string) string { return placeKeyPrefix + chatID }

// encodePlace is "chat\x1fthread" with, for the place of a chat, a third part
// that says whether it is a direct conversation: "1" or "0".
func encodePlace(chat, thread string) string { return chat + placeSep + thread }

func decodePlace(v string) (chat, thread string, ok bool) {
	chat, thread, ok = strings.Cut(v, placeSep)
	thread, _, _ = strings.Cut(thread, placeSep)
	return chat, thread, ok && chat != ""
}

// rememberPlace keeps where the chat chatID of the binding is answered. A
// place that cannot be kept leaves the chat with no place, never with the one
// before: what needs a place then writes nothing, and not to other people.
func (c *Connectors) rememberPlace(ctx context.Context, bindingID, chatID string, to session.Destination) {
	direct := "0"
	if to.Direct {
		direct = "1"
	}
	key, val := placeKey(chatID), encodePlace(to.Chat, to.Thread)+placeSep+direct
	if len(key) > contract.MaxConnectorSender {
		return
	}
	cur, ok, err := c.o.Store.ChatOf(ctx, bindingID, key)
	if err == nil && ok && cur == val {
		return
	}
	if len(val) <= maxPlaceValue {
		if err = c.o.Store.SetChat(ctx, bindingID, key, val); err == nil {
			return
		}
		c.log.Warn("studio: could not keep the place of a connector chat", "binding", bindingID, "error", err)
	}
	if err := c.o.Store.ClearChat(ctx, bindingID, key); err != nil {
		c.log.Warn("studio: could not forget the earlier place of a connector chat", "binding", bindingID, "error", err)
	}
}

// directAt says whether the place of the chat is a direct conversation. A
// place kept before this was part of it takes what the chat was made with.
func (c *Connectors) directAt(ctx context.Context, bindingID, chatID string) bool {
	v, _, _ := c.o.Store.ChatOf(ctx, bindingID, placeKey(chatID))
	if parts := strings.Split(v, placeSep); len(parts) == 3 {
		return parts[2] == "1"
	}
	info, _ := c.InfoOf(ctx, bindingID, chatID)
	return info.Direct
}

func promptKey(proposalID string) string { return "prompt:" + proposalID }

// rememberPrompt keeps where the question of a proposal was posted: the answer
// is taken there, wherever the chat is written by then.
func (c *Connectors) rememberPrompt(ctx context.Context, bindingID, proposalID, chat, thread string) {
	if err := c.o.Store.SetChat(ctx, bindingID, promptKey(proposalID), encodePlace(chat, thread)); err != nil {
		c.log.Warn("studio: could not keep the place of a question", "binding", bindingID, "error", err)
	}
}

// askedAt says whether the question of the proposal was posted where m is
// written.
func (c *Connectors) askedAt(ctx context.Context, bindingID string, m contract.ConnectorMessage, p contract.ChangeProposal) bool {
	v, found, err := c.o.Store.ChatOf(ctx, bindingID, promptKey(p.ID))
	chat, thread, ok := decodePlace(v)
	if err != nil || !found || !ok {
		// A change of delivery is answered only where its question was sent.
		if p.Kind == contract.ChangeDelivery {
			return false
		}
		chat, thread, ok = c.PlaceOf(ctx, bindingID, p.Source.Chat)
	}
	return ok && chat == m.Chat && thread == m.Thread
}

// PlaceOf returns the platform chat and thread where the connector chat chatID
// of the binding was last written to. It is false when the chat has none.
func (c *Connectors) PlaceOf(ctx context.Context, bindingID, chatID string) (chat, thread string, ok bool) {
	v, found, err := c.o.Store.ChatOf(ctx, bindingID, placeKey(chatID))
	if err != nil || !found {
		return "", "", false
	}
	return decodePlace(v)
}
