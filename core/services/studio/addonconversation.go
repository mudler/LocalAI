package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/projects"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Messages that an add-on posts into a conversation in which the person used
// it (the host operation conversation.post). This file says which
// conversations can take one, adds it to the chat, sends it on the connection
// of the chat, and records the person's click on one of its actions.
//
// The rule for who may read: a chat of the web UI belongs to one person. A
// chat on a connection takes a message only while the connection writes to a
// direct chat that is the person's: the notification chat of the connection,
// or a chat in which every message came from an account the person paired.
// A Telegram group can also receive follow-ups to the owner's own request
// in the original group and topic.

var (
	// ErrAddonBusy means a turn is running or about to go on, so the chat
	// takes no message now.
	ErrAddonBusy = errors.New("studio: the chat is busy")
	// ErrAddonPlaceChanged means the chat can no longer take the message.
	ErrAddonPlaceChanged = errors.New("studio: the chat takes no message of an add-on now")
	// ErrAddonActionGone means the action was answered, expired or is not one
	// of this chat.
	ErrAddonActionGone = errors.New("studio: this action is no longer available")
	// ErrAddonSentNotKept means the connection took the message and its
	// files, but the chat did not keep the line. The copies are still to be
	// sent.
	ErrAddonSentNotKept = errors.New("studio: the message went to the connection but not into the chat")
)

// AddonPlace is a conversation as conversation.get and conversation.post see
// it.
type AddonPlace struct {
	// ChatID is the chat of the person: of a sub-agent, its parent.
	ChatID string
	// Reason is a contract.Conversation... value when add-ons may not post.
	Reason string
	// Closed says why no message can go there now.
	Closed string
	// Binding is the connection of a connector chat, with the platform chat
	// and thread the connection writes to.
	Binding      *AddonBinding
	Chat, Thread string
}

// AddonPost is one message of an add-on.
type AddonPost struct {
	Handle                string
	Place                 AddonPlace
	AddonID, Notification string
	Text                  string
	// Actions carry the tokens of the stored actions as their IDs.
	Actions []contract.MessageAction
	// Code is the reply code on a connection without buttons.
	Code string
	// Files are staged copies that go to the connection after the text.
	Files []connectors.OutboundFile
	// OnFail runs when a queued copy could not be sent to the connection.
	OnFail func()
}

// AddonConversationPlace reads the conversation chatID of owner. It is
// session.ErrNotFound when the person has no such chat.
func (s *Service) AddonConversationPlace(ctx context.Context, owner, chatID string) (AddonPlace, error) {
	p := principal(owner)
	rec, err := s.getChatRaw(ctx, p, chatID)
	if err != nil {
		return AddonPlace{}, err
	}
	for depth := 0; rec.Kind == session.KindSubAgent && rec.ParentID != "" && depth < 8; depth++ {
		if rec, err = s.getChatRaw(ctx, p, rec.ParentID); err != nil {
			return AddonPlace{}, err
		}
	}
	out := AddonPlace{ChatID: rec.ID}
	switch {
	case s.incognito.Level(rec.ID).Incognito() || s.incognito.Level(chatID).Incognito():
		out.Reason = contract.ConversationPrivate
		return out, nil
	case rec.Kind == session.KindSubAgent:
		out.Reason = contract.ConversationUnattended
		return out, nil
	}
	switch rec.Origin {
	case "":
	case session.OriginConnector:
		if s.connectors == nil {
			out.Reason = contract.ConversationNotAllowed
			return out, nil
		}
		if err := s.connectors.addonPlace(ctx, p, rec, &out); err != nil {
			return AddonPlace{}, err
		}
	default:
		// Runs of triggers, jobs, workflows, pages and add-ons.
		out.Reason = contract.ConversationUnattended
		return out, nil
	}
	if out.Reason == "" && out.Closed == "" && rec.ProjectID != "" && s.d.Projects != nil && !projects.IsSharedRef(rec.ProjectID) {
		pr, err := s.d.Projects.Get(ctx, p, rec.ProjectID)
		switch {
		case errors.Is(err, projects.ErrNotFound):
		case err != nil:
			return AddonPlace{}, err
		case pr.Status == projects.StatusArchived:
			out.Closed = "the project of the conversation is archived"
		}
	}
	return out, nil
}

func telegramGroup(b connectors.Binding, chat string) bool {
	return b.Kind == "telegram" && b.AddonID == "telegram" && strings.HasPrefix(chat, "-")
}

func groupOriginKey(chatID string) string { return "group-origin:" + chatID }

func groupOrigin(b connectors.Binding, m contract.ConnectorMessage) string {
	return hashKey("origin:", b.ID, b.ConversationMode(), m.Chat, m.Thread, m.SenderID)
}

// groupOwner checks the immutable origin as well as today's pairing and access.
// A listed room or a pairing with a colleague is insufficient.
func (c *Connectors) groupOwner(ctx context.Context, b connectors.Binding, id string, m contract.ConnectorMessage) bool {
	if m.Direct || !telegramGroup(b, m.Chat) || m.SenderID == "" || !b.IsMe(m.SenderID, c.o.Clock()) ||
		!letsIn(b, m.SenderID, m.SenderUsername, m.Chat, false) {
		return false
	}
	pin, ok, err := c.o.Store.ChatOf(ctx, b.ID, groupOriginKey(id))
	return err == nil && ok && pin == groupOrigin(b, m)
}

// addonPlace fills where a connector chat is now.
func (c *Connectors) addonPlace(ctx context.Context, owner string, rec session.ChatRecord, out *AddonPlace) error {
	b, err := c.o.Store.GetBinding(ctx, rec.OriginID)
	if errors.Is(err, connectors.ErrNotFound) || (err == nil && (b.Owner != owner || b.CredentialsOnly())) {
		out.Reason = contract.ConversationNotAllowed
		return nil
	}
	if err != nil {
		return err
	}
	chat, thread, ok := c.PlaceOf(ctx, b.ID, rec.ID)
	_, known := c.InfoOf(ctx, b.ID, rec.ID)
	direct := c.directAt(ctx, b.ID, rec.ID)
	group := telegramGroup(b, chat)
	if !ok || !known || (!direct && !group) || (direct && group) {
		out.Reason = contract.ConversationShared
		return nil
	}
	if direct && b.Kind == "telegram" {
		// A group handle must never turn into permission to send a direct message.
		if _, pinned, err := c.o.Store.ChatOf(ctx, b.ID, groupOriginKey(rec.ID)); err != nil || pinned {
			out.Reason = contract.ConversationShared
			return nil
		}
	}
	entries, err := c.svc.d.Store.Entries(ctx, rec.ID, 0, 0)
	if err != nil {
		return err
	}
	var sender, username string
	paired := true
	for _, e := range entries {
		if e.Role != session.RoleUser {
			continue
		}
		if !direct && (e.Sender == nil || e.Sender.ID == "" || e.Sender.Standing != session.StandingOwner || (sender != "" && sender != e.Sender.ID)) {
			out.Reason = contract.ConversationShared
			return nil
		}
		if e.Sender != nil && e.Sender.ID != "" {
			username = e.Sender.Username
			sender = e.Sender.ID
			paired = paired && b.IsPaired(sender, c.o.Clock())
		}
	}
	if group {
		m := contract.ConnectorMessage{SenderID: sender, SenderUsername: username, Chat: chat, Thread: thread}
		if !c.groupOwner(ctx, b, rec.ID, m) {
			out.Reason = contract.ConversationShared
			return nil
		}
	} else if chat != c.notifyTarget(ctx, b).Chat && (sender == "" || !paired) {
		out.Reason = contract.ConversationShared
		return nil
	}
	k := c.kindOf(ctx, b)
	out.Binding, out.Chat, out.Thread = &AddonBinding{Binding: b, Buttons: k != nil && k.Actions}, chat, thread
	switch {
	case !b.Enabled:
		out.Closed = "the connection of the conversation is turned off"
	case rec.AgentID != b.AgentID || c.svc.chatMoved(ctx, rec) || !c.goesOn(ctx, b, rec.ID, chat, thread, sender):
		out.Closed = "the connection no longer uses this conversation"
	}
	return nil
}

// goesOn says whether the next message at the place would still continue the
// chat: the person did not start a new one, and a time window did not end.
func (c *Connectors) goesOn(ctx context.Context, b connectors.Binding, chatID, chat, thread, sender string) bool {
	if b.ConversationMode() == connectors.ConversationThread && !(telegramGroup(b, chat) && thread != "") {
		// Each message keeps its chat. A Telegram forum topic has its own mapping.
		return true
	}
	m := contract.ConnectorMessage{SenderID: sender, Chat: chat, Thread: thread}
	key := c.conversationOf(ctx, b, m)
	cur, ok, err := c.o.Store.ChatOf(ctx, b.ID, key)
	if err != nil || !ok || cur != chatID {
		return false
	}
	return !c.windowEnded(ctx, b, m)
}

// A handle is removed when consent ends, including when a person later
// grants the add-on access again.
func (c *Connectors) conversationAllowed(ctx context.Context, owner, addonID, handle, chatID string) bool {
	if c.addonAllowed(ctx, owner, addonID) != nil {
		return false
	}
	if deps := c.svc.d; deps.Users != nil {
		u, err := deps.Users(ctx, owner)
		if err != nil || u == nil || (deps.Allowed != nil && (!deps.Allowed(u, auth.FeatureChats) || !deps.Allowed(u, auth.FeatureConnectors))) {
			return false
		}
	}
	st := c.o.AddonActions
	if st == nil {
		return false
	}
	rec, ok, err := st.ConversationByHandle(ctx, handle)
	if err != nil || !ok || rec.ChatID != chatID || rec.UserID != owner || rec.AddonID != addonID {
		return false
	}
	d, ok, err := st.ByID(ctx, rec.Delegation)
	return err == nil && ok && d.UserID == owner && d.AddonID == addonID && d.ConversationsAllowed()
}

// conversationStillOpen runs again when a queued message or file leaves the outbox
// and when someone answers an action on the platform.
func (c *Connectors) conversationStillOpen(ctx context.Context, b connectors.Binding, id, chat, thread string) bool {
	p, err := c.svc.AddonConversationPlace(ctx, b.Owner, id)
	return err == nil && p.Reason == "" && p.Closed == "" && p.Binding != nil &&
		p.Binding.Binding.ID == b.ID && p.ChatID == id && p.Chat == chat && p.Thread == thread
}

// postAddon sends the copy of a posted message to the connection.
func (c *Connectors) postAddon(ctx context.Context, in AddonPost) (bool, []contract.MessageFileResult, error) {
	b, pl := in.Place.Binding.Binding, in.Place
	v := c.voice(ctx, b, "", pl.Chat)
	actions := make([]contract.MessageAction, len(in.Actions))
	words := make([]string, len(in.Actions))
	for i, a := range in.Actions {
		actions[i] = contract.MessageAction{ID: contract.DelegatedActionsPrefix + a.ID, Label: a.Label}
		words[i] = strings.TrimSpace(a.Label + " " + in.Code)
	}
	hint := ""
	if len(actions) > 0 {
		hint = v.T("addon_action.hint", "words", strings.Join(words, ", "))
	}
	p := Post{Binding: b.ID, Chat: pl.Chat, Thread: pl.Thread, Actions: actions, Hint: hint,
		Text: v.T("addon_post.from", "name", in.AddonID) + "\n" + in.Text,
		Sent: func(id string) {
			// A reply to the message goes on in this chat.
			c.remember(b, contract.ConnectorMessage{Chat: pl.Chat}, pl.ChatID, []string{id})
		},
		OnFail: func(err error) {
			c.log.Warn("studio: could not send a queued add-on message", "binding", b.ID, "error", err)
			if in.OnFail != nil {
				in.OnFail()
			}
		}}
	after, results := c.addFiles(ctx, b, &p, in.Files)
	p.check = func(ctx context.Context) bool {
		if in.Handle != "" && !c.conversationAllowed(ctx, b.Owner, in.AddonID, in.Handle, pl.ChatID) {
			return false
		}
		return c.conversationStillOpen(ctx, b, pl.ChatID, pl.Chat, pl.Thread)
	}
	queued, err := c.Post(ctx, p, after...)
	if err != nil {
		return false, nil, err
	}
	return queued, results, nil
}

// PostAddonConversation adds the message of an add-on to a chat of owner and
// sends it on the connection of the chat. No turn runs: the model reads the
// message with the next one. It is ErrAddonBusy while a turn runs, on this
// frontend or another, so a message never lands inside an answer. files says
// what becomes of each of in.Files on the connection; the copies it reports as
// sending are no longer the caller's, as with ErrAddonSentNotKept.
func (s *Service) PostAddonConversation(ctx context.Context, owner string, in AddonPost) (queued bool, files []contract.MessageFileResult, err error) {
	p, conv := principal(owner), in.Place.ChatID
	unlock := s.lock(key(p, conv))
	defer unlock()
	info, err := s.d.Store.Turn(ctx, p, conv)
	if err != nil {
		return false, nil, err
	}
	if info.Running || info.WillResume || info.Last == store.TurnInterrupted {
		return false, nil, ErrAddonBusy
	}
	last := info.Last
	if last == "" {
		last = store.TurnDone
	}
	// Messages that already wait, such as those of a stopped turn, stay as
	// they are.
	held, err := s.d.Store.Pending(ctx, p, conv)
	if err != nil {
		return false, nil, err
	}
	// The claim holds the chat against a turn of any frontend while the line
	// is written.
	runID := newID()
	if err := s.d.Store.ClaimTurn(ctx, p, conv, runID); err != nil {
		if errors.Is(err, store.ErrTurnRunning) {
			return false, nil, ErrAddonBusy
		}
		return false, nil, err
	}
	release := func() {
		ctx := context.WithoutCancel(ctx)
		if err := s.giveBackTurn(ctx, p, conv, runID, last); err != nil && !errors.Is(err, store.ErrNotClaimed) {
			s.log.Warn("studio: could not release a chat after a message of an add-on", "chat", conv, "error", err)
		}
	}
	queued, files, err = s.writeAddonMessage(ctx, p, owner, in)
	release()
	if err == nil {
		s.bus.Publish(key(p, conv), session.Event{Kind: session.KindPosted})
	}
	s.startArrived(context.WithoutCancel(ctx), p, conv, held)
	if err != nil {
		return false, nil, err
	}
	return queued, files, nil
}

// startArrived runs a message that another frontend queued while the chat was
// claimed for a post: it saw a running turn and started none.
func (s *Service) startArrived(ctx context.Context, p, conv string, held []store.Pending) {
	now, err := s.d.Store.Pending(ctx, p, conv)
	if err == nil && slices.ContainsFunc(now, func(m store.Pending) bool {
		return !slices.ContainsFunc(held, func(h store.Pending) bool { return h.ID == m.ID })
	}) {
		_, err = s.startFromPending(ctx, p, conv)
	}
	if err != nil {
		s.log.Warn("studio: could not run a message that arrived during a post", "chat", conv, "error", err)
	}
}

func (s *Service) writeAddonMessage(ctx context.Context, p, owner string, in AddonPost) (bool, []contract.MessageFileResult, error) {
	now, err := s.AddonConversationPlace(ctx, owner, in.Place.ChatID)
	if err != nil {
		return false, nil, err
	}
	was := in.Place
	if now.Reason != "" || now.Closed != "" || (now.Binding == nil) != (was.Binding == nil) || now.Chat != was.Chat || now.Thread != was.Thread ||
		(now.Binding != nil && now.Binding.Binding.ID != was.Binding.Binding.ID) {
		return false, nil, ErrAddonPlaceChanged
	}
	queued := false
	var files []contract.MessageFileResult
	if now.Binding != nil {
		// Sent first: a message the connection refused is not in the chat.
		in.Place = now
		if queued, files, err = s.connectors.postAddon(ctx, in); err != nil {
			return false, nil, err
		}
	}
	// A plain error says that nothing took the copies, which the caller then
	// deletes: not so once the connection queued them.
	unkept := func(err error) (bool, []contract.MessageFileResult, error) {
		if slices.ContainsFunc(files, func(f contract.MessageFileResult) bool { return f.State == contract.MessageFileSending }) {
			err = fmt.Errorf("%w: %w", ErrAddonSentNotKept, err)
		}
		return false, nil, err
	}
	rec, err := s.getChatRaw(ctx, p, now.ChatID)
	if err != nil {
		return unkept(err)
	}
	mark := &session.AddonMessage{ID: in.AddonID, Notification: in.Notification}
	for _, a := range in.Actions {
		mark.Actions = append(mark.Actions, session.AddonAction{Token: a.ID, Label: a.Label})
	}
	at := time.Now().UTC()
	if _, err := s.d.Store.AppendEntry(ctx, rec.ID, session.Entry{Turn: rec.Turns, Role: session.RoleAddon, Text: in.Text, Addon: mark, At: at}); err != nil {
		return unkept(err)
	}
	rec.Updated = at
	if err := s.d.Store.UpdateChat(ctx, rec); err != nil {
		s.log.Warn("studio: could not mark a chat as changed", "chat", rec.ID, "error", err)
	}
	return queued, files, nil
}

// AnswerAddonAction records that the person clicked an action of a message in
// their chat. The add-on reads it with connector.actions.
func (s *Service) AnswerAddonAction(ctx context.Context, user, conv, token string) (label string, err error) {
	p := principal(user)
	if _, err := s.getChatRaw(ctx, p, conv); err != nil {
		return "", err
	}
	st := s.d.AddonDelegations
	if st == nil {
		return "", ErrAddonActionGone
	}
	a, ok, err := st.ActionByToken(ctx, token)
	if err != nil {
		return "", err
	}
	if !ok || a.HostChat == "" || a.HostChat != conv || a.UserID != p {
		return "", ErrAddonActionGone
	}
	d, ok, err := st.ByID(ctx, a.Delegation)
	if err != nil {
		return "", err
	}
	if !ok || d.UserID != p || d.AddonID != a.AddonID || !d.ConversationsAllowed() || !conversationStands(ctx, st, a) {
		return "", ErrAddonActionGone
	}
	won, err := st.Consume(ctx, token, delegations.Sender{}, contract.ViaUI, time.Now())
	if err != nil && !errors.Is(err, delegations.ErrNotFound) {
		return "", err
	}
	if err != nil || !won {
		return "", ErrAddonActionGone
	}
	s.bus.Publish(key(p, conv), session.Event{Kind: session.KindPosted})
	return a.Label, nil
}

// conversationStands says whether the handle that the message of an action was
// posted with still exists. Taking the agreement back removes the handles, so
// the actions of earlier messages stay closed when the person agrees again.
func conversationStands(ctx context.Context, st delegations.Store, a delegations.Action) bool {
	c, ok, err := st.ConversationByHandle(ctx, a.Conversation)
	return err == nil && ok && c.Delegation == a.Delegation
}

// AddonActionState says how the actions of one posted message stand: open,
// answered with Answered, or neither (expired or gone).
type AddonActionState struct {
	Open     bool
	Answered string // the token of the chosen action
}

// AddonActionStateOf reads the state of the actions of a posted message.
func (s *Service) AddonActionStateOf(ctx context.Context, m session.AddonMessage) AddonActionState {
	var out AddonActionState
	if s.d.AddonDelegations == nil {
		return out
	}
	for _, x := range m.Actions {
		a, ok, err := s.d.AddonDelegations.ActionByToken(ctx, x.Token)
		switch {
		case err != nil || !ok:
		case a.Via != "":
			return AddonActionState{Answered: x.Token}
		case a.ConsumedAt == nil && a.ExpiresAt.After(time.Now()) && conversationStands(ctx, s.d.AddonDelegations, a):
			out.Open = true
		}
	}
	return out
}
