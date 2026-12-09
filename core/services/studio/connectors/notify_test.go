package connectors_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
)

var _ = Describe("EffectiveNotify", func() {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	person := func(id, direct string) connectors.Sender {
		return connectors.Sender{ID: id, Name: "p" + id, DirectChat: direct, Chat: direct}
	}
	pair := func(id, chat string, at time.Time) connectors.PairedSender {
		return connectors.PairedSender{SenderID: id, Chat: chat, At: at}
	}

	It("keeps the chat the owner set", func() {
		b := connectors.Binding{NotifyChat: "77", Allow: []string{"1"}}
		Expect(b.EffectiveNotify([]connectors.Sender{person("1", "1")}, now)).To(Equal(connectors.NotifyTarget{Chat: "77", Source: connectors.NotifySet}))
	})
	It("takes the one allowed person who wrote directly", func() {
		b := connectors.Binding{Allow: []string{"1"}}
		Expect(b.EffectiveNotify([]connectors.Sender{person("1", "1")}, now)).To(Equal(connectors.NotifyTarget{Chat: "1", Source: connectors.NotifyAllowed}))
	})
	It("takes nothing with two allowed people", func() {
		b := connectors.Binding{Allow: []string{"1", "2"}}
		Expect(b.EffectiveNotify([]connectors.Sender{person("1", "1"), person("2", "2")}, now).Chat).To(BeEmpty())
	})
	It("never takes a group, an @username or an allowed ID that never wrote directly", func() {
		b := connectors.Binding{Allow: []string{"-1001", "@ada", "5"}}
		Expect(b.EffectiveNotify([]connectors.Sender{{ID: "5", Chat: "-1001"}, person("9", "9")}, now).Chat).To(BeEmpty())
	})
	It("ignores a person who is not on the allowlist", func() {
		b := connectors.Binding{AcceptAny: true}
		Expect(b.EffectiveNotify([]connectors.Sender{person("9", "9")}, now).Chat).To(BeEmpty())
	})
	It("takes the one paired chat, even beside other allowed people", func() {
		b := connectors.Binding{Allow: []string{"1", "2"}, Paired: []connectors.PairedSender{pair("1", "1", now.Add(-time.Hour))}}
		Expect(b.EffectiveNotify([]connectors.Sender{person("1", "1"), person("2", "2")}, now)).To(Equal(connectors.NotifyTarget{Chat: "1", Source: connectors.NotifyPaired}))
	})
	It("uses the last direct chat of a pairing stored without a chat", func() {
		b := connectors.Binding{Paired: []connectors.PairedSender{pair("1", "", now.Add(-time.Hour))}}
		Expect(b.EffectiveNotify([]connectors.Sender{person("1", "11")}, now).Chat).To(Equal("11"))
	})
	It("does not fall to the allowlist when a pairing exists but its chat is unknown", func() {
		b := connectors.Binding{Allow: []string{"2"}, Paired: []connectors.PairedSender{pair("1", "", now)}}
		Expect(b.EffectiveNotify([]connectors.Sender{person("2", "2")}, now).Chat).To(BeEmpty())
	})
	It("takes nothing with two pairings", func() {
		b := connectors.Binding{Paired: []connectors.PairedSender{pair("1", "1", now), pair("2", "2", now)}}
		Expect(b.EffectiveNotify(nil, now).Chat).To(BeEmpty())
	})
	It("ignores an ended pairing and falls to the allowlist", func() {
		b := connectors.Binding{Allow: []string{"2"}, Paired: []connectors.PairedSender{pair("1", "1", now.Add(-connectors.PairedTTL-time.Hour))}}
		Expect(b.EffectiveNotify([]connectors.Sender{person("2", "2")}, now)).To(Equal(connectors.NotifyTarget{Chat: "2", Source: connectors.NotifyAllowed}))
	})
	It("takes nothing with nothing known", func() {
		Expect(connectors.Binding{}.EffectiveNotify(nil, now).Chat).To(BeEmpty())
	})

	Describe("NotifyChoices", func() {
		It("offers each known chat once, with its source", func() {
			b := connectors.Binding{
				Allow:    []string{"1", "-1001", "@ada"},
				Paired:   []connectors.PairedSender{pair("1", "1", now)},
				Channels: []connectors.Channel{{ID: "-2002", Label: "ops"}},
			}
			got := b.NotifyChoices([]connectors.Sender{person("1", "1"), person("3", "3")}, now)
			chats := map[string]string{}
			for _, c := range got {
				chats[c.Chat] = c.Source
			}
			Expect(chats).To(Equal(map[string]string{"1": "paired", "-1001": "allowed", "3": "seen", "-2002": "place"}))
		})
	})
})
