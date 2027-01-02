package studio

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The messages that add-ons send through a delegation (the host operation
// connector.notify) and the answers to their actions. The host keeps the
// actions; the add-on reads the answers with connector.actions. Nothing here
// names a platform: the kind of the binding says whether it shows buttons.

// How a person answered an action of an add-on: the Via of its event.
const (
	viaButton = "button"
	viaReply  = "reply"
)

// AddonBinding is a binding as the delegated operations of add-ons see it.
type AddonBinding struct {
	Available   bool
	Channels    []connectors.Channel
	NotifyLabel string
	Binding     connectors.Binding
	// Buttons is set when the kind of the binding shows actions as buttons.
	Buttons bool
	// Notify is where a message for the owner goes: the chat the owner set, or
	// the one chat the host can take without a doubt (see
	// connectors.Binding.EffectiveNotify). Chat is empty when there is none.
	Notify connectors.NotifyTarget
}

// notifyTarget says where a message for the owner of b goes. It reads the
// sender log only when the owner set no chat.
func (c *Connectors) notifyTarget(ctx context.Context, b connectors.Binding) connectors.NotifyTarget {
	if b.NotifyChat != "" || b.CredentialsOnly() {
		return b.EffectiveNotify(nil, c.o.Clock())
	}
	senders, err := c.o.Store.Senders(ctx, b.ID, 0)
	if err != nil {
		c.log.Warn("studio: could not read the senders to find a notification chat", "binding", b.ID, "error", err)
		return connectors.NotifyTarget{}
	}
	return b.EffectiveNotify(senders, c.o.Clock())
}

// AddonBindingOf reads a binding for the delegated operations. It is
// connectors.ErrNotFound when there is none.
func (c *Connectors) AddonBindingOf(ctx context.Context, id string) (AddonBinding, error) {
	b, err := c.o.Store.GetBinding(ctx, id)
	if err != nil {
		return AddonBinding{}, err
	}
	return c.addonBinding(ctx, b), nil
}

func (c *Connectors) addonBinding(ctx context.Context, b connectors.Binding) AddonBinding {
	k := c.kindOf(ctx, b)
	ab := AddonBinding{Binding: b, Buttons: k != nil && k.Actions, Notify: c.notifyTarget(ctx, b), Available: c.canReceiveReports(ctx, b)}
	for _, ch := range b.Channels {
		if ch.Approved {
			ab.Channels = append(ab.Channels, ch)
			if ch.ID == ab.Notify.Chat && ch.ID != ch.Label {
				ab.NotifyLabel = connectors.ChannelName(ch.Label)
			}
		}
	}
	return ab
}

// PostAddonMessage sends the message of an add-on to the notification chat of
// a binding, through the outbox, so the limit of the binding applies. The
// actions are buttons on a kind that shows them; on any other kind the
// message ends with the words to reply with, each a label and code, in the
// language of the binding. files are staged copies that go after the text;
// results says what becomes of each. A copy reported as sending is this
// manager's to delete, unless PostAddonMessage fails. onFail runs when a
// queued message could not be sent in the end; it may be nil.
func (c *Connectors) PostAddonMessage(ctx context.Context, bindingID, text string, actions []contract.MessageAction, code string, files []connectors.OutboundFile, onFail func()) (queued bool, results []contract.MessageFileResult, err error) {
	return c.PostCheckedAddonMessage(ctx, bindingID, text, actions, code, files, onFail, "", nil)
}

// PostCheckedAddonMessage pins a targeted notification to the chat that
// the host authorized. The outbox calls check on each delayed copy.
func (c *Connectors) PostCheckedAddonMessage(ctx context.Context, bindingID, text string, actions []contract.MessageAction, code string, files []connectors.OutboundFile, onFail func(), chat string, check func(context.Context) bool) (bool, []contract.MessageFileResult, error) {
	return c.postHostAddon(ctx, Post{Binding: bindingID, Text: text, Actions: actions, Chat: chat, check: check}, code, files, onFail)
}

func (c *Connectors) postHostAddon(ctx context.Context, p Post, code string, files []connectors.OutboundFile, onFail func()) (bool, []contract.MessageFileResult, error) {
	also := p.OnFail
	p.OnFail = func(err error) {
		if also != nil {
			also(err)
		}
		c.log.Warn("studio: could not send a queued add-on message", "binding", p.Binding, "error", err)
		if onFail != nil {
			onFail()
		}
	}
	return c.postOwner(ctx, p, files, func(v hostmsg.Voice) string {
		words := make([]string, len(p.Actions))
		for i, a := range p.Actions {
			words[i] = strings.TrimSpace(a.Label + " " + code)
		}
		key := "addon_action.hint"
		if p.place && c.needsMention(ctx, p.Binding, p.Chat) {
			key = "addon_action.hint_mention"
		}
		return v.T(key, "words", strings.Join(words, ", "))
	})
}

// needsMention says whether a reply in the chat counts only when it mentions
// the bot: the host reads no other message of a chat that is not one-to-one.
// A kind with buttons shows no hint. A chat that nothing shows to be
// one-to-one counts as a channel, where a mention does no harm.
func (c *Connectors) needsMention(ctx context.Context, bindingID, chat string) bool {
	b, err := c.o.Store.GetBinding(ctx, bindingID)
	if err != nil {
		return true
	}
	senders, err := c.o.Store.Senders(ctx, b.ID, 0)
	if err != nil {
		c.log.Warn("studio: could not read the senders of a connection", "binding", b.ID, "error", err)
	}
	direct, _ := directChats(b, senders)
	return !direct[chat]
}

// PostPlaceAddonMessage sends a message to a place that the owner granted to
// an add-on. The chat needs no listing on the connection; check must hold the
// grant, and is asked again for each file and delayed copy. report, when set,
// is told once how the text went, also when it waited first.
func (c *Connectors) PostPlaceAddonMessage(ctx context.Context, bindingID, text string, actions []contract.MessageAction, code string, files []connectors.OutboundFile, onFail func(), chat string, check func(context.Context) bool, report func(delegations.Delivery)) (bool, []contract.MessageFileResult, error) {
	tell := func(err error) {
		if report != nil {
			report(deliveryOf(err, c.o.Clock()))
		}
	}
	if chat == "" || check == nil || !check(ctx) {
		tell(ErrBindingOff)
		return false, nil, ErrBindingOff
	}
	p := Post{Binding: bindingID, Text: text, Actions: actions, Chat: chat, check: check, place: true,
		Delivered: func(string) { tell(nil) }, OnFail: tell}
	queued, results, err := c.postHostAddon(ctx, p, code, files, onFail)
	if err != nil {
		tell(err)
	}
	return queued, results, err
}

// deliveryOf is how a message went, from the error of its send. Only the
// words of the platform are kept: any other error may name internal
// addresses, and stays in the log.
func deliveryOf(err error, at time.Time) delegations.Delivery {
	v := delegations.Delivery{At: at, OK: err == nil}
	var platform *contract.ConnectorError
	switch {
	case err == nil:
	case errors.As(err, &platform):
		v.Reason, v.Error = cmp.Or(platform.Code, "failed"), chatName(platform.Message, false)
	case errors.Is(err, ErrBindingOff):
		v.Reason = "off"
	case errors.Is(err, ErrOutboxFull):
		v.Reason = "queue_full"
	case errors.Is(err, ErrAddonPlaceChanged):
		v.Reason = "removed"
	default:
		v.Reason = "failed"
	}
	return v
}

// PostReminder is PostAddonMessage for a reminder that the host wrote itself.
// On a kind without buttons the message ends with the host message hintKey,
// which names the words to reply with, in the language of the binding.
func (c *Connectors) PostReminder(ctx context.Context, bindingID, text string, actions []contract.MessageAction, hintKey string) error {
	// The words of a reminder are the person's: they stay out of the logs.
	_, _, err := c.postOwner(ctx, Post{Binding: bindingID, Text: text, Actions: actions, Private: true}, nil, func(v hostmsg.Voice) string {
		if hintKey == "" {
			return ""
		}
		return v.T(hintKey)
	})
	return err
}

// postOwner sends p, and the files after it, to the notification chat of its
// binding. hintOf is asked only for a message with actions.
func (c *Connectors) postOwner(ctx context.Context, p Post, files []connectors.OutboundFile,
	hintOf func(hostmsg.Voice) string) (queued bool, results []contract.MessageFileResult, err error) {
	b, err := c.o.Store.GetBinding(ctx, p.Binding)
	if err != nil || !b.Enabled || b.CredentialsOnly() {
		return false, nil, ErrBindingOff
	}
	chat := c.notifyTarget(ctx, b).Chat
	if p.place {
		if !c.canReceiveReports(ctx, b) {
			return false, nil, ErrBindingOff
		}
		chat = p.Chat
	} else if p.check != nil && p.Chat != chat {
		// A non-default destination requires both channel approval and a live
		// grant. Post applies the grant check again to each file and delayed copy.
		ch, ok := b.FindChannel(p.Chat)
		if !ok || !ch.Approved || !c.canReceiveReports(ctx, b) {
			return false, nil, ErrBindingOff
		}
		chat = p.Chat
	}
	if chat == "" {
		return false, nil, ErrBindingOff
	}
	p.Chat = chat
	if len(p.Actions) > 0 {
		p.Hint = hintOf(c.voice(ctx, b, "", chat))
	}
	after, results := c.addFiles(ctx, b, &p, files)
	if queued, err = c.Post(ctx, p, after...); err != nil {
		return false, nil, err
	}
	return queued, results, nil
}

// answerAddonTap answers a tap on a button of an add-on's message. The ID of
// the button carries the host's token, never the add-on's own ID, so a
// platform update cannot name an action the host did not send.
func (c *Connectors) answerAddonTap(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, v hostmsg.Voice) string {
	store := c.o.AddonActions
	if store == nil {
		return v.T("addon_action.gone")
	}
	a, ok, err := store.ActionByToken(ctx, strings.TrimPrefix(m.Action, contract.DelegatedActionsPrefix))
	if err != nil {
		c.log.Warn("studio: could not read an add-on action", "binding", b.ID, "error", err)
		return v.T("addon_action.gone")
	}
	if !ok {
		return v.T("addon_action.gone")
	}
	return c.consumeAddonAction(ctx, b, m, a, viaButton, v)
}

// answerAddonWord answers a reply word that stands for an action of the
// newest open add-on message in this chat. It reports false for any other
// text, so the message goes on to the agent. It is asked after every word of
// the host, so an add-on cannot take "yes", "cancel" or a reminder word.
func (c *Connectors) answerAddonWord(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, say func(string), v hostmsg.Voice) bool {
	store := c.o.AddonActions
	if store == nil || m.Action != "" {
		return false
	}
	// A kind with buttons takes taps only: a reply there is a message to the
	// agent.
	if k := c.kindOf(ctx, b); k != nil && k.Actions {
		return false
	}
	w := contract.ReplyWord(m.Text)
	if w == "" || len(w) > 160 {
		return false
	}
	a, ok, err := store.LatestByWord(ctx, b.ID, m.Chat, w, c.o.Clock())
	if err != nil {
		c.log.Warn("studio: could not read the add-on actions of a chat", "binding", b.ID, "error", err)
		return false
	}
	if !ok {
		return false
	}
	say(c.consumeAddonAction(ctx, b, m, a, viaReply, v))
	return true
}

// placeAnswerRefusal says, as a message key, why the sender may not answer a
// message that went to a granted place, or "". The level is read now, so a
// change of the owner applies to messages already sent.
func (c *Connectors) placeAnswerRefusal(b connectors.Binding, m contract.ConnectorMessage, d delegations.Delegation, a delegations.Action) string {
	binding, p, ok := d.Place(a.Route.DestinationID)
	if !ok || binding != b.ID || p.Chat != m.Chat {
		return "addon_action.gone"
	}
	now := c.o.Clock()
	switch {
	case p.Answer == delegations.AnswerEveryone, b.IsMe(m.SenderID, now):
		return ""
	case p.Answer == delegations.AnswerVerified:
		if b.IsPaired(m.SenderID, now) {
			return ""
		}
		return "addon_action.verified_only"
	}
	return "addon_action.owner_only"
}

// answerPlaceAsOutsider takes the answer of a sender whom the connection does
// not listen to, to a message that an add-on posted to a granted place. It does
// nothing for any other message, so that everything else from them stays
// ignored. Who may answer is decided by consumeAddonAction.
func (c *Connectors) answerPlaceAsOutsider(ctx context.Context, b connectors.Binding, token string, m contract.ConnectorMessage) {
	store := c.o.AddonActions
	if store == nil || !(m.Direct || m.Mention) {
		return
	}
	var (
		a   delegations.Action
		ok  bool
		err error
		via = viaButton
	)
	if id, tap := strings.CutPrefix(m.Action, contract.DelegatedActionsPrefix); tap {
		a, ok, err = store.ActionByToken(ctx, id)
	} else {
		w := contract.ReplyWord(m.Text)
		if m.Action != "" || len(m.Media) > 0 || w == "" || len(w) > 160 {
			return
		}
		if k := c.kindOf(ctx, b); k != nil && k.Actions {
			return
		}
		via = viaReply
		a, ok, err = store.LatestByWord(ctx, b.ID, m.Chat, w, c.o.Clock())
	}
	if err != nil {
		c.log.Warn("studio: could not read an add-on action", "binding", b.ID, "error", err)
		return
	}
	if !ok || a.Route == nil || !a.Route.Place || a.Binding != b.ID || a.Chat != m.Chat {
		return
	}
	v := c.voice(ctx, b, m.SenderID, m.Chat)
	say := func(text string) { c.say(b, token, m.Chat, m.Thread, text) }
	switch ok, notice := c.allow(c.sender(b.ID, m.SenderID)); {
	case !ok && notice:
		say(v.T("rate"))
		return
	case !ok:
		return
	}
	if c.svc.d.Users != nil {
		owner, err := c.svc.d.Users(ctx, b.Owner)
		if err != nil || (c.svc.d.Allowed != nil && !c.svc.d.Allowed(owner, auth.FeatureConnectors)) {
			say(v.T("unavailable"))
			return
		}
	}
	say(c.consumeAddonAction(ctx, b, m, a, via, v))
}

// answeredByOwner says whether the sender of an answer is the owner of the
// connection. A message posted into a conversation, or sent to a place, needs
// the "This is me" mark; see ownerAccount for the other sign.
func answeredByOwner(b connectors.Binding, m contract.ConnectorMessage, conversation string, place bool, now time.Time) bool {
	if b.IsMe(m.SenderID, now) {
		return true
	}
	return !place && conversation == "" && ownerAccount(b, m.SenderID, m.Chat, m.Direct, now)
}

// consumeAddonAction checks an action against the binding it came from and
// the delegation it was sent under, then consumes its message. The sender was
// accepted by the allowlist of the binding, or the message went to a granted
// place, whose answer level is checked here.
func (c *Connectors) consumeAddonAction(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, a delegations.Action, via string, v hostmsg.Voice) string {
	store := c.o.AddonActions
	// refuse logs why an answer was turned away, without the token or any
	// text, and gives the person the message that fits the reason.
	refuse := func(reason, key string) string {
		c.log.Info("studio: an answer to an add-on action was refused", "binding", b.ID, "addon", a.AddonID, "via", via, "reason", reason)
		return v.T(key)
	}
	// The answer must come from the chat that got the message, on the
	// binding that sent it.
	if a.Binding != b.ID || a.UserID != b.Owner || a.Chat != m.Chat {
		return refuse("other_chat", "addon_action.gone")
	}
	// The person may have taken the binding away from the add-on, or cleared
	// the delegation, since the message was sent.
	d, ok, err := store.ByID(ctx, a.Delegation)
	if err != nil {
		c.log.Warn("studio: could not read the delegation of an add-on action", "binding", b.ID, "error", err)
		return refuse("delegation_unreadable", "addon_action.retry")
	}
	if !ok || d.UserID != b.Owner || d.AddonID != a.AddonID {
		return refuse("delegation_gone", "addon_action.gone")
	}
	// A message posted into a conversation goes on the connection of that
	// conversation, which need not be the delegated one.
	// A message sent by purpose may have gone to any connection of the
	// delegation: the answer stands while that connection is still one of
	// them.
	allowed := slices.ContainsFunc(d.Connections(), func(cn delegations.Connection) bool { return cn.Binding == b.ID })
	// A granted place needs no connection of the delegation.
	place := a.Route != nil && a.Route.Place
	if place {
		allowed = true
	}
	// A conversation message is judged by its conversation below.
	if a.Route != nil && a.Conversation == "" {
		if !allowed {
			return refuse("connection_removed", "addon_action.gone")
		}
		if why, retry := c.notificationRefusal(ctx, a); why != "" {
			if retry {
				return refuse(why, "addon_action.retry")
			}
			return refuse(why, "addon_action.gone")
		}
	}
	if a.Conversation != "" {
		allowed = d.ConversationsAllowed() && conversationStands(ctx, store, a)
		// Check the stored origin even if the callback omits its group flag
		// or describes the same destination as a direct chat.
		allowed = allowed && c.conversationStillOpen(ctx, b, a.HostChat, a.Chat, a.Thread)
		if c.directAt(ctx, b.ID, a.HostChat) {
			allowed = allowed && m.Direct
		} else {
			allowed = allowed && a.Thread == m.Thread && c.groupOwner(ctx, b, a.HostChat, m)
		}
		if !allowed {
			return refuse("conversation_closed", "addon_action.gone")
		}
	} else if !allowed {
		return refuse("connection_removed", "addon_action.gone")
	}
	if place {
		if why := c.placeAnswerRefusal(b, m, d, a); why != "" {
			return refuse("place_"+strings.TrimPrefix(why, "addon_action."), why)
		}
	}
	won, err := store.Consume(ctx, a.Token, delegations.Sender{ID: m.SenderID, Name: m.SenderName, Username: m.SenderUsername,
		Owner: answeredByOwner(b, m, a.Conversation, place, c.o.Clock())}, via, c.o.Clock())
	if err != nil && !errors.Is(err, delegations.ErrNotFound) {
		c.log.Warn("studio: could not record the answer to an add-on action", "binding", b.ID, "error", err)
		return refuse("consume_failed", "addon_action.retry")
	}
	if err == nil && !won && !a.ExpiresAt.IsZero() && !c.o.Clock().Before(a.ExpiresAt) {
		return refuse("expired", "addon_action.gone")
	}
	if err != nil || !won {
		return refuse("already_answered", "addon_action.answered")
	}
	c.log.Info("studio: an add-on action was answered", "binding", b.ID, "addon", a.AddonID, "via", via)
	return v.T("addon_action.sent", "label", a.Label)
}

// notificationRefusal asks the grant of the message again. It returns a
// reason for the log, or "" when the answer may go on, and whether the check
// failed for a cause that a retry may clear.
func (c *Connectors) notificationRefusal(ctx context.Context, a delegations.Action) (reason string, retry bool) {
	switch {
	case c.o.NotificationRefusal != nil:
		return c.o.NotificationRefusal(ctx, a)
	case c.o.NotificationAllowed != nil && c.o.NotificationAllowed(ctx, a):
		return "", false
	}
	return "grant_refused", false
}

// OwnerAddonBindings lists the bindings of an owner that can carry the
// messages of add-ons: the ones that hold a conversation, not only a
// credential. The owner picks one of them for an add-on.
func (c *Connectors) OwnerAddonBindings(ctx context.Context, owner string) ([]AddonBinding, error) {
	list, err := c.o.Store.ListBindings(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := make([]AddonBinding, 0, len(list))
	for _, b := range list {
		if b.CredentialsOnly() || b.Owner != owner {
			continue
		}
		out = append(out, c.addonBinding(ctx, b))
	}
	return out, nil
}
