// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// conversation.get and conversation.post: an add-on posts back into the
// conversation in which the person used it. The add-on names a conversation
// only by a handle that the host made during such a use, so it cannot reach a
// chat it was not used in. Each post checks the delegation, the consent and
// the conversation again.

// ConversationPlace is a conversation as the host sees it now.
type ConversationPlace struct {
	// ChatID is the chat a message goes to: of a sub-agent, the chat the
	// person reads.
	ChatID string
	// Reason is a contract.Conversation... value when the add-on may not post
	// here at all.
	Reason string
	// Closed says why no message can go there now, in words for the add-on.
	Closed string
	// Connection is set for a conversation on a connection, with the platform
	// chat and thread that a message goes to.
	Connection           *NotifyBinding
	PlatformChat, Thread string
}

// ConversationMessage is one message to post. The ID of each action is the
// token the host stored for it.
type ConversationMessage struct {
	// Handle lets the receiving frontend recheck consent after a queue delay.
	Handle                string
	Place                 ConversationPlace
	AddonID, Notification string
	Text                  string
	Actions               []contract.MessageAction
	// Code is set when the connection of the place shows no buttons.
	Code string
	// Files are sent on the connection of the place, as NotifyPost.Files.
	Files []connectors.OutboundFile
}

// ConversationHost is the chats as the two operations see them.
type ConversationHost interface {
	// Place reads the conversation of the owner. ErrNotFound means there is no
	// such chat.
	Place(ctx context.Context, owner, chatID string) (ConversationPlace, error)
	// Post adds the message to the conversation and sends it on its
	// connection. A turn in progress is a Refusal. files says what became of
	// each of in.Files, in their order.
	Post(ctx context.Context, owner string, in ConversationMessage) (queued bool, files []contract.MessageFileResult, err error)
}

// errNoConversation is what an add-on hears for any handle it may not use.
var errNoConversation = fmt.Errorf("%w: no such conversation", errNotAllowed)

func (h *DelegatedHost) conversationsOn() error {
	if h.ConversationsOff != "" {
		return &refusal{h.ConversationsOff}
	}
	if h.Conversations == nil {
		return &refusal{"the chats are off on this server"}
	}
	return nil
}

// ownConnection checks a conversation on a connection: it must be the owner's,
// and the owner must still hold the connectors feature.
func (h *DelegatedHost) ownConnection(ctx context.Context, d delegations.Delegation, p ConversationPlace) bool {
	return p.Connection == nil || (p.Connection.Owner == d.UserID && h.owner(ctx, d, featureConnectors) == nil)
}

func (h *DelegatedHost) conversationGet(ctx context.Context, c Call) (json.RawMessage, error) {
	if err := h.conversationsOn(); err != nil {
		return nil, err
	}
	if c.Actor == (contract.Actor{}) {
		return nil, fmt.Errorf("%w: conversation.get needs a tool call of a person", ErrBadRequest)
	}
	if err := decodeStrict(c.Arguments, &struct{}{}); err != nil {
		return nil, err
	}
	var view contract.ConversationView
	none := func(reason string) (json.RawMessage, error) {
		view.Reason = reason
		return json.Marshal(view)
	}
	d, err := h.resolve(ctx, c, "")
	if errors.Is(err, errNoDelegation) {
		return none(contract.ConversationNotAllowed)
	}
	if err != nil {
		return nil, err
	}
	view.Delegation = d.ID
	if !d.ConversationsAllowed() || h.owner(ctx, d, featureChats) != nil {
		return none(contract.ConversationNotAllowed)
	}
	if c.Privacy.Incognito() {
		return none(contract.ConversationPrivate)
	}
	if c.ChatID == "" || c.ChatPrincipal != d.UserID {
		return none(contract.ConversationUnattended)
	}
	p, err := h.Conversations.Place(ctx, d.UserID, c.ChatID)
	if errors.Is(err, ErrNotFound) {
		return none(contract.ConversationUnattended)
	}
	if err != nil {
		return nil, err
	}
	if p.Reason != "" {
		return none(p.Reason)
	}
	if !h.ownConnection(ctx, d, p) {
		return none(contract.ConversationNotAllowed)
	}
	rec, err := h.Store.Conversation(ctx, d, p.ChatID, h.now())
	if err != nil {
		return nil, err
	}
	view.Conversation = rec.Handle
	if b := p.Connection; b != nil {
		view.Connection = &contract.DelegationBinding{Kind: b.Kind, Name: b.Name, Buttons: b.Buttons}
	}
	return json.Marshal(view)
}

func (h *DelegatedHost) conversationPost(ctx context.Context, c Call) (json.RawMessage, error) {
	if err := h.conversationsOn(); err != nil {
		return nil, err
	}
	var req contract.ConversationPostRequest
	if err := decodeStrict(c.Arguments, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	d, err := h.resolve(ctx, c, req.Delegation)
	if err != nil {
		return nil, err
	}
	if !d.ConversationsAllowed() {
		return nil, fmt.Errorf("%w: the person did not allow this add-on to post into conversations", errNotAllowed)
	}
	if err := h.owner(ctx, d, featureChats); err != nil {
		return nil, err
	}
	rec, ok, err := h.Store.ConversationByHandle(ctx, req.Conversation)
	if err != nil {
		return nil, err
	}
	if !ok || rec.Delegation != d.ID || rec.AddonID != c.AddonID || rec.UserID != d.UserID {
		return nil, errNoConversation
	}
	p, err := h.Conversations.Place(ctx, d.UserID, rec.ChatID)
	if errors.Is(err, ErrNotFound) {
		if derr := h.Store.DeleteConversation(ctx, rec.Handle); derr != nil {
			xlog.Warn("add-on conversations: could not forget a deleted chat", "error", derr)
		}
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	switch p.Reason {
	case "":
	case contract.ConversationShared:
		return nil, &refusal{"other people can read this conversation now"}
	default:
		return nil, &refusal{"this conversation takes no messages of add-ons"}
	}
	if !h.ownConnection(ctx, d, p) {
		return nil, errNoConversation
	}
	if p.Closed != "" {
		return nil, &refusal{p.Closed}
	}
	files, err := h.openMessageFiles(c.AddonID, req.Files)
	if err != nil {
		return nil, err
	}
	defer files.close()
	now := h.now()
	if !h.allow(d.ID, now) {
		return nil, &refusal{fmt.Sprintf("at most %d messages an hour", NotifyPerHour)}
	}
	if p.Connection == nil {
		files.none(contract.FileReasonNoConnection)
	} else if err := files.stage(ctx, h, c, 1); err != nil {
		return nil, err
	}
	msg := ConversationMessage{Handle: rec.Handle, Place: p, AddonID: c.AddonID, Notification: delegations.NewToken(), Text: files.text(req.Text), Files: files.forSend(0)}
	buttons := p.Connection == nil || p.Connection.Buttons
	if !buttons && len(req.Actions) > 0 {
		msg.Code = delegations.NewCode()
	}
	if len(req.Actions) > 0 {
		to := delegations.Action{Conversation: rec.Handle, HostChat: p.ChatID, Chat: p.PlatformChat, Thread: p.Thread}
		if p.Connection != nil {
			to.Binding = p.Connection.ID
		}
		rows := actionRows(c.AddonID, d, msg.Notification, msg.Code, to, req.Actions, req.ExpiresInSeconds, now)
		for _, r := range rows {
			msg.Actions = append(msg.Actions, contract.MessageAction{ID: r.Token, Label: r.Label})
		}
		if err := h.addActions(ctx, rows, now); err != nil {
			return nil, err
		}
	}
	queued, outcomes, err := h.Conversations.Post(ctx, d.UserID, msg)
	if err != nil {
		files.failed(0, err)
		h.dropActions(ctx, msg.Notification, len(req.Actions))
		return nil, err
	}
	files.took(0, outcomes)
	xlog.Info("add-on message posted into a conversation", "addon", c.AddonID, "actions", len(req.Actions), "queued", queued)
	return json.Marshal(contract.ConversationPostResult{Delegation: d.ID, Notification: msg.Notification, Queued: queued, Buttons: buttons, Files: files.results})
}
