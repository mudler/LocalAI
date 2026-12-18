package studio_test

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The notification chat of a connection", func() {
	ctx := context.Background()

	It("takes the only allowed person who wrote directly, shows it, and does not store it", func() {
		sh, bot := newShared(), newScriptedBot()
		r := newConnRig(sh, connStore(), bot, connSay("ok"), nil)
		r.untrusted = true // bind pairs the senders of the specs otherwise
		b := r.bind(studio.ConnectorInput{Allow: []string{"42"}})
		bot.say(1, 42, "Ada", "ada", "hello")
		waitFor("the sender to be logged", func() bool { s, _ := r.conns.ConnectorSenders(ctx, alice, b.ID); return len(s) == 1 })
		waitFor("the chat to be noted", func() bool {
			s, _ := r.conns.ConnectorSenders(ctx, alice, b.ID)
			return len(s) == 1 && s[0].DirectChat == "42"
		})
		v, err := r.conns.ConnectorNotify(ctx, alice, b.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Set).To(BeEmpty())
		Expect(v.Using).To(Equal(connectors.NotifyTarget{Chat: "42", Source: connectors.NotifyAllowed}))
		got, err2 := r.conns.GetConnector(ctx, alice, b.ID)
		Expect(err2).NotTo(HaveOccurred())
		Expect(got.NotifyChat).To(BeEmpty(), "the fallback is never saved")

		waitFor("the answer to the person's message", func() bool { return len(bot.answers()) == 1 })
		By("a run result is not sent to a chat that was only allowed")
		r.conns.Forward(ctx, notify.Notification{Principal: alice, Source: notify.SourceTrigger, ToChat: true, Title: "Nightly failed", Body: "x"})
		time.Sleep(150 * time.Millisecond)
		Expect(bot.answers()).To(HaveLen(1), "only the answer to the person's own message")

		By("an add-on message goes there")
		_, _, err = r.conns.PostAddonMessage(ctx, b.ID, "reminder", nil, "", nil, nil)
		Expect(err).NotTo(HaveOccurred())
		waitFor("the message", func() bool { return len(bot.answers()) == 2 })
		bot.mu.Lock()
		Expect(bot.sentTo).To(HaveEach(BeNumerically("==", 42)))
		bot.mu.Unlock()
	})

	It("takes nothing with two allowed people, and the choices list them", func() {
		sh, bot := newShared(), newScriptedBot()
		r := newConnRig(sh, connStore(), bot, connSay("ok"), nil)
		r.untrusted = true // bind pairs the senders of the specs otherwise
		b := r.bind(studio.ConnectorInput{Allow: []string{"42", "43"}})
		bot.say(1, 42, "Ada", "ada", "hello")
		bot.say(2, 43, "Bob", "bob", "hello")
		waitFor("both noted", func() bool {
			s, _ := r.conns.ConnectorSenders(ctx, alice, b.ID)
			return len(s) == 2 && s[0].DirectChat != "" && s[1].DirectChat != ""
		})
		v, _ := r.conns.ConnectorNotify(ctx, alice, b.ID)
		Expect(v.Using.Chat).To(BeEmpty())
		Expect(v.Choices).To(HaveLen(2))
		waitFor("both answered", func() bool { return len(bot.answers()) == 2 })
		r.conns.Forward(ctx, notify.Notification{Principal: alice, Source: notify.SourceTrigger, ToChat: true, Title: "t", Body: "b"})
		time.Sleep(150 * time.Millisecond)
		Expect(bot.answers()).To(HaveLen(2), "no notice was sent")
	})

	It("takes nothing when the owner and a colleague are allowed and only the colleague wrote", func() {
		sh, bot := newShared(), newScriptedBot()
		r := newConnRig(sh, connStore(), bot, connSay("ok"), nil)
		r.untrusted = true
		b := r.bind(studio.ConnectorInput{Allow: []string{"41", "42"}})
		bot.say(1, 42, "Colleague", "col", "hello")
		waitFor("noted", func() bool {
			s, _ := r.conns.ConnectorSenders(ctx, alice, b.ID)
			return len(s) == 1 && s[0].DirectChat != ""
		})
		waitFor("answered", func() bool { return len(bot.answers()) == 1 })
		v, _ := r.conns.ConnectorNotify(ctx, alice, b.ID)
		Expect(v.Using.Chat).To(BeEmpty())
		_, _, err := r.conns.PostAddonMessage(ctx, b.ID, "reminder", nil, "", nil, nil)
		Expect(err).To(MatchError(studio.ErrBindingOff), "nothing is sent to the colleague")
		time.Sleep(100 * time.Millisecond)
		Expect(bot.answers()).To(HaveLen(1))
	})

	It("never offers a stranger who wrote to the bot", func() {
		sh, bot := newShared(), newScriptedBot()
		r := newConnRig(sh, connStore(), bot, connSay("ok"), nil)
		r.untrusted = true
		b := r.bind(studio.ConnectorInput{Allow: []string{"41"}})
		bot.say(1, 99, "Stranger", "str", "hi")
		waitFor("logged", func() bool { s, _ := r.conns.ConnectorSenders(ctx, alice, b.ID); return len(s) == 1 })
		v, _ := r.conns.ConnectorNotify(ctx, alice, b.ID)
		for _, c := range v.Choices {
			Expect(c.Chat).NotTo(Equal("99"))
		}
		_, err := r.conns.SetConnectorNotify(ctx, alice, b.ID, "99")
		Expect(err).To(MatchError(connectors.ErrInvalid))
	})

	It("lets only the owner choose, and only among the chats it knows", func() {
		sh, bot := newShared(), newScriptedBot()
		r := newConnRig(sh, connStore(), bot, connSay("ok"), nil)
		r.untrusted = true // bind pairs the senders of the specs otherwise
		b := r.bind(studio.ConnectorInput{Allow: []string{"42", "43"}})
		bot.say(1, 42, "Ada", "ada", "hello")
		waitFor("noted", func() bool {
			s, _ := r.conns.ConnectorSenders(ctx, alice, b.ID)
			return len(s) == 1 && s[0].DirectChat != ""
		})
		_, err := r.conns.SetConnectorNotify(ctx, "bob", b.ID, "42")
		Expect(err).To(MatchError(connectors.ErrNotFound), "another person")
		_, err = r.conns.SetConnectorNotify(ctx, alice, b.ID, "999")
		Expect(err).To(MatchError(connectors.ErrInvalid), "a chat the host does not know")
		v, err := r.conns.SetConnectorNotify(ctx, alice, b.ID, "42")
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Set).To(Equal("42"))
		got, _ := r.conns.GetConnector(ctx, alice, b.ID)
		Expect(got.NotifyChat).To(Equal("42"))
	})
})
