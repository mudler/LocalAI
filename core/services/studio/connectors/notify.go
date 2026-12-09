package connectors

import (
	"slices"
	"strings"
	"time"
)

// Where a notification chat comes from.
const (
	// NotifySet: the owner chose it (Binding.NotifyChat).
	NotifySet = "set"
	// NotifyPaired: the one-to-one chat of the only paired sender.
	NotifyPaired = "paired"
	// NotifyAllowed: the one-to-one chat of the only allowed person that wrote
	// to the bot directly. Nothing proves this person is the owner, so the
	// page says so and asks the owner to choose.
	NotifyAllowed = "allowed"
	// NotifySeen and NotifyPlace only name a choice the owner may make: a
	// person that wrote directly, and a place the bot may post.
	NotifySeen  = "seen"
	NotifyPlace = "place"
)

// NotifyTarget is the chat that messages for the owner go to.
type NotifyTarget struct {
	// Chat is empty when there is none: nothing was set and no single chat can
	// be taken without a doubt.
	Chat string
	// Source is NotifySet, NotifyPaired or NotifyAllowed; empty with no chat.
	Source string
}

// NotifyChoice is a chat that the owner may choose for notifications.
type NotifyChoice struct {
	Chat, Name, Source string
	// Direct says the host saw this chat as one-to-one with a person.
	Direct bool
}

// validNotifyChat says whether chat can be stored as NotifyChat.
func validNotifyChat(chat string) bool { return chatShape.MatchString(chat) }

// directChats are the chats that a person has with the bot, by sender ID.
func directChats(senders []Sender) map[string]Sender {
	out := make(map[string]Sender, len(senders))
	for _, s := range senders {
		if s.ID != "" && s.DirectChat != "" && validNotifyChat(s.DirectChat) {
			out[s.ID] = s
		}
	}
	return out
}

// pairedChats are the one-to-one chats of the senders whose pairing has not
// ended, without repeats. A pairing proves the owner controls the account, and
// a code is only taken in a private chat. A pairing that kept no chat uses the
// last one-to-one chat of that sender.
func (b Binding) pairedChats(senders []Sender, now time.Time) (chats []string, pairings int) {
	direct := directChats(senders)
	for _, p := range b.Paired {
		if now.Sub(p.At) >= PairedTTL {
			continue
		}
		pairings++
		chat := p.Chat
		if chat == "" {
			chat = direct[p.SenderID].DirectChat
		}
		if chat != "" && validNotifyChat(chat) && !slices.Contains(chats, chat) {
			chats = append(chats, chat)
		}
	}
	return chats, pairings
}

// EffectiveNotify says where a message for the owner goes. The chat the owner
// set wins. Without one, a chat is taken only when it is certain which one it
// is, and never a group, a channel or a name:
//
//   - When any sender is paired, only paired chats count: a pairing is the one
//     proof that a sender is the owner. Exactly one pairing with a known
//     private chat gives that chat. With several, or when the chat of a
//     pairing is not known yet, nothing is taken and the allowlist is not
//     looked at.
//   - Without a pairing, the allowed persons who wrote to the bot directly
//     count (an entry of the allowlist that is the ID of a sender with a
//     private chat; a group has no such sender, and an @username is never
//     taken). Exactly one gives that chat.
//
// The result is not stored. Anyone who was only allowed is a guess, which the
// page shows with its source.
func (b Binding) EffectiveNotify(senders []Sender, now time.Time) NotifyTarget {
	if b.NotifyChat != "" {
		return NotifyTarget{Chat: b.NotifyChat, Source: NotifySet}
	}
	if chats, pairings := b.pairedChats(senders, now); pairings > 0 {
		if len(chats) == 1 && pairings == 1 {
			return NotifyTarget{Chat: chats[0], Source: NotifyPaired}
		}
		return NotifyTarget{}
	}
	direct := directChats(senders)
	var chats []string
	for _, entry := range b.Allow {
		if strings.HasPrefix(entry, "@") {
			continue
		}
		if s, ok := direct[entry]; ok && !slices.Contains(chats, s.DirectChat) {
			chats = append(chats, s.DirectChat)
		}
	}
	if len(chats) == 1 {
		return NotifyTarget{Chat: chats[0], Source: NotifyAllowed}
	}
	return NotifyTarget{}
}

// NotifyChoices lists the chats the host already knows for this binding, for
// the owner to pick one: the paired chats, the allowed people, the people who
// wrote to the bot directly and the places the bot may post. The owner decides
// among them, so a person who is only in the sender log is offered too, with
// their source.
func (b Binding) NotifyChoices(senders []Sender, now time.Time) []NotifyChoice {
	var out []NotifyChoice
	add := func(chat, name, source string, direct bool) {
		if !validNotifyChat(chat) || slices.ContainsFunc(out, func(c NotifyChoice) bool { return c.Chat == chat }) {
			return
		}
		out = append(out, NotifyChoice{Chat: chat, Name: name, Source: source, Direct: direct})
	}
	byID := make(map[string]Sender, len(senders))
	for _, s := range senders {
		byID[s.ID] = s
	}
	paired, _ := b.pairedChats(senders, now)
	for _, chat := range paired {
		name := ""
		for _, p := range b.Paired {
			if p.Chat == chat {
				name = byID[p.SenderID].Name
			}
		}
		add(chat, name, NotifyPaired, true)
	}
	direct := directChats(senders)
	for _, entry := range b.Allow {
		if s, ok := direct[entry]; ok {
			add(s.DirectChat, s.Name, NotifyAllowed, true)
		} else if !strings.HasPrefix(entry, "@") {
			add(entry, "", NotifyAllowed, false)
		}
	}
	for _, s := range senders {
		if d, ok := direct[s.ID]; ok {
			add(d.DirectChat, s.Name, NotifySeen, true)
		}
	}
	for _, c := range b.Channels {
		add(c.ID, c.Label, NotifyPlace, false)
	}
	return out
}
