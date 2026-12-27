package studio

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("the language of an add-on tool call", func() {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	newService := func() *Service {
		s := &Service{}
		s.d.Clock = func() time.Time { return t0 }
		return s
	}

	It("is the language of the request when the call is made inside one", func() {
		s := newService()
		s.uiLang.note("u1", "c1", "de", t0)
		rec := session.ChatRecord{ID: "c1", Principal: "u1"}
		Expect(s.addonLanguage(contract.WithLanguage(context.Background(), "it"), rec)).To(Equal("it"))
	})

	It("is the language the person used in the chat, then the one they used last, for a run with no request", func() {
		s := newService()
		s.uiLang.note("u1", "c1", "it", t0)
		s.uiLang.note("u1", "c2", "pt_br", t0.Add(time.Minute))
		bg := context.Background()
		Expect(s.addonLanguage(bg, session.ChatRecord{ID: "c1", Principal: "u1"})).To(Equal("it"))
		// A chat that never had a message (a trigger run) takes the account's last language.
		Expect(s.addonLanguage(bg, session.ChatRecord{ID: "run", Principal: "u1"})).To(Equal("pt-BR"))
		// A sub-agent follows the chat that started it.
		Expect(s.addonLanguage(bg, session.ChatRecord{ID: "sub", Principal: "u1", ParentID: "c1"})).To(Equal("it"))
		// Another account is another person.
		Expect(s.addonLanguage(bg, session.ChatRecord{ID: "run", Principal: "u2"})).To(BeEmpty())
	})

	It("forgets a language after thirty days and keeps what is not a tag out", func() {
		var u uiLanguages
		u.note("u1", "c1", "it", t0)
		u.note("u1", "c2", "not a tag", t0)
		u.note("u1", "c3", "", t0)
		Expect(u.of("u1", []string{"c1"}, t0.Add(uiLangTTL-time.Hour))).To(Equal("it"))
		Expect(u.of("u1", []string{"c1"}, t0.Add(uiLangTTL+time.Hour))).To(BeEmpty())
		Expect(u.of("u1", []string{"c2"}, t0)).To(Equal("it"), "c2 has no entry, so the account's language answers")
		Expect(u.chat).NotTo(HaveKey("c2"))
	})

	It("stays bounded", func() {
		var u uiLanguages
		for i := 0; i < uiLangMax+10; i++ {
			u.note("u", "chat-"+time.Duration(i).String(), "it", t0)
		}
		Expect(len(u.chat)).To(BeNumerically("<=", uiLangMax))
	})

	It("drops the oldest entry when it is full and keeps the others", func() {
		var u uiLanguages
		for i := 0; i < uiLangMax; i++ {
			u.note("", fmt.Sprintf("chat-%d", i), "it", t0.Add(time.Duration(i)*time.Second))
		}
		u.note("", "newest", "de", t0.Add(time.Hour))
		Expect(u.chat).To(HaveLen(uiLangMax))
		Expect(u.chat).NotTo(HaveKey("chat-0"))
		Expect(u.chat).To(HaveKey("chat-1"))
		Expect(u.chat).To(HaveKey("newest"))
		// A chat that is already known is updated in place and evicts nothing.
		u.note("", "chat-1", "fr", t0.Add(2*time.Hour))
		Expect(u.chat).To(HaveLen(uiLangMax))
		Expect(u.chat).To(HaveKey("chat-2"))
	})
})
