// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// fakeConversations stands in for the chats: places by chat ID.
type fakeConversations struct {
	places  map[string]ConversationPlace
	posts   []ConversationMessage
	owners  []string
	postErr error
	// outcomes is what Post says of the files; nil says nothing.
	outcomes func([]connectors.OutboundFile) []contract.MessageFileResult
}

func (f *fakeConversations) Place(_ context.Context, owner, chatID string) (ConversationPlace, error) {
	p, ok := f.places[owner+"/"+chatID]
	if !ok {
		return ConversationPlace{}, ErrNotFound
	}
	if p.ChatID == "" {
		p.ChatID = chatID
	}
	return p, nil
}

func (f *fakeConversations) Post(_ context.Context, owner string, in ConversationMessage) (bool, []contract.MessageFileResult, error) {
	if f.postErr != nil {
		return false, nil, f.postErr
	}
	f.owners = append(f.owners, owner)
	f.posts = append(f.posts, in)
	var files []contract.MessageFileResult
	if f.outcomes != nil {
		files = f.outcomes(in.Files)
	}
	return false, files, nil
}

var _ = Describe("conversation.get and conversation.post", func() {
	var (
		f   *delegatedFixture
		fc  *fakeConversations
		id  string
		ops int
	)
	ctx := context.Background()
	telegram := &NotifyBinding{ID: "b-ann", Owner: "ann", Kind: "telegram", Name: "Ann's bot", Enabled: true, Buttons: true}
	allow := func(user, addon string, opts ...delegations.SetOption) {
		_, err := f.store.SetAgents(ctx, user, addon, nil, time.Now(), opts...)
		Expect(err).NotTo(HaveOccurred())
	}
	BeforeEach(func() {
		f = newDelegatedFixture()
		fc = &fakeConversations{places: map[string]ConversationPlace{
			"ann/web":    {},
			"ann/child":  {ChatID: "web"},
			"ann/tg":     {Connection: telegram, PlatformChat: "100", Thread: "7"},
			"ann/group":  {Reason: contract.ConversationShared},
			"ann/auto":   {Reason: contract.ConversationUnattended},
			"ann/closed": {Closed: "the project of the conversation is archived"},
			"ann/sms":    {Connection: &NotifyBinding{ID: "b-sms", Owner: "ann", Kind: "sms", Name: "Phone", Enabled: true}, PlatformChat: "+1"},
			"ann/stolen": {Connection: &NotifyBinding{ID: "b-bob", Owner: "bob", Kind: "slack", Enabled: true}, PlatformChat: "C1"},
		}}
		f.host.Conversations = fc
		id = f.delegate("ann", "notes", "", "")
		allow("ann", "notes", delegations.AllowConversations())
		ops = 0
	})
	// during makes a tool call of a chat live and calls op under it.
	during := func(user, chat string, level privacy.Level, op string, args any) (int, contract.HostResponse) {
		ops++
		opID := "tool-" + chat + "-" + string(rune('a'+ops))
		e := env("notes", opID, "read", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = user
		cctx := privacy.WithLevel(context.Background(), level)
		if chat != "" {
			cctx = WithBinding(cctx, Binding{Principal: user, ChatID: chat})
		}
		DeferCleanup(f.inflight.BeginCall(cctx, e, ""))
		return f.call("notes", opID, op, args)
	}
	get := func(user, chat string) contract.ConversationView {
		code, res := during(user, chat, privacy.Normal, contract.ConversationGetOp, map[string]any{})
		ExpectWithOffset(1, code).To(Equal(http.StatusOK), "%+v", res)
		var v contract.ConversationView
		ExpectWithOffset(1, json.Unmarshal(res.Result, &v)).To(Succeed())
		return v
	}
	post := func(handle string, more ...map[string]any) (int, contract.HostResponse) {
		args := map[string]any{"delegation": id, "conversation": handle, "text": "The report is ready."}
		for _, m := range more {
			for k, v := range m {
				args[k] = v
			}
		}
		return f.call("notes", "bg", contract.ConversationPostOp, args)
	}

	Describe("conversation.get", func() {
		It("gives one handle for the conversation of the call, that says nothing about it", func() {
			v := get("ann", "web")
			Expect(v.Delegation).To(Equal(id))
			Expect(v.Conversation).To(MatchRegexp(`^cnv_[a-z2-7]{20}$`))
			Expect(v.Conversation).NotTo(ContainSubstring("web"))
			Expect(v.Connection).To(BeNil())
			Expect(get("ann", "web").Conversation).To(Equal(v.Conversation))
			Expect(get("ann", "child").Conversation).To(Equal(v.Conversation), "a sub-agent's call belongs to the chat of the person")
		})

		It("says what connection a conversation is on", func() {
			v := get("ann", "tg")
			Expect(v.Connection).To(Equal(&contract.DelegationBinding{Kind: "telegram", Name: "Ann's bot", Buttons: true}))
		})

		DescribeTable("gives no handle, and says why",
			func(user, chat, reason string) {
				v := get(user, chat)
				Expect(v.Conversation).To(BeEmpty())
				Expect(v.Reason).To(Equal(reason))
			},
			Entry("a group chat", "ann", "group", contract.ConversationShared),
			Entry("a run nobody watches", "ann", "auto", contract.ConversationUnattended),
			Entry("a call of no chat", "ann", "", contract.ConversationUnattended),
			Entry("a chat that is not stored", "ann", "addon-run-preview-x", contract.ConversationUnattended),
			Entry("a person who delegated nothing", "bob", "web", contract.ConversationNotAllowed),
			Entry("somebody else's connection", "ann", "stolen", contract.ConversationNotAllowed),
		)

		It("gives no handle to an incognito chat", func() {
			code, res := during("ann", "web", privacy.ZeroRetention, contract.ConversationGetOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
			Expect(string(res.Result)).To(ContainSubstring(`"reason":"private"`))
		})

		It("gives no handle without the consent, or without the chats feature", func() {
			allow("ann", "notes")
			Expect(get("ann", "web").Reason).To(Equal(contract.ConversationNotAllowed))
			allow("ann", "notes", delegations.AllowConversations())
			f.denied["ann"] = true
			Expect(get("ann", "web").Reason).To(Equal(contract.ConversationNotAllowed))
		})

		It("needs a tool call in progress", func() {
			code, res := f.call("notes", "bg", contract.ConversationGetOp, map[string]any{})
			refusedWith(code, res, http.StatusBadRequest, contract.HostBadRequest)
		})

		It("takes no argument", func() {
			code, res := during("ann", "web", privacy.Normal, contract.ConversationGetOp, map[string]any{"chatId": "tg"})
			refusedWith(code, res, http.StatusBadRequest, contract.HostBadRequest)
		})
	})

	Describe("conversation.post", func() {
		var web string
		BeforeEach(func() { web = get("ann", "web").Conversation })

		It("posts into that conversation with no request in progress", func() {
			code, res := post(web)
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
			var r contract.ConversationPostResult
			Expect(json.Unmarshal(res.Result, &r)).To(Succeed())
			Expect(r.Delegation).To(Equal(id))
			Expect(r.Notification).NotTo(BeEmpty())
			Expect(r.Buttons).To(BeTrue(), "the web chat shows buttons")
			Expect(fc.owners).To(Equal([]string{"ann"}))
			Expect(fc.posts).To(HaveLen(1))
			Expect(fc.posts[0].Place.ChatID).To(Equal("web"))
			Expect(fc.posts[0].AddonID).To(Equal("notes"))
			Expect(fc.posts[0].Text).To(Equal("The report is ready."))
		})

		It("carries actions whose answers connector.actions reads", func() {
			code, res := post(web, map[string]any{"actions": []contract.MessageAction{{ID: "retry", Label: "Retry"}}})
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
			Expect(fc.posts[0].Actions).To(HaveLen(1))
			token := fc.posts[0].Actions[0].ID
			a, ok, err := f.store.ActionByToken(ctx, token)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			Expect(a).To(And(HaveField("HostChat", "web"), HaveField("Conversation", web), HaveField("Binding", ""), HaveField("UserID", "ann")))
			won, err := f.store.Consume(ctx, token, delegations.Sender{}, contract.ViaUI, time.Now())
			Expect(err).NotTo(HaveOccurred())
			Expect(won).To(BeTrue())
			code, res = f.call("notes", "bg2", contract.ConnectorActionsOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
			var got contract.ActionsResult
			Expect(json.Unmarshal(res.Result, &got)).To(Succeed())
			Expect(got.Actions).To(HaveLen(1))
			Expect(got.Actions[0]).To(And(HaveField("Action", "retry"), HaveField("Via", "ui"), HaveField("Conversation", web)))
		})

		It("sends the actions of a connection chat to its platform chat and thread, with a reply word without buttons", func() {
			tg := get("ann", "tg").Conversation
			code, res := post(tg, map[string]any{"actions": []contract.MessageAction{{ID: "ok", Label: "Ok"}}})
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
			Expect(fc.posts[0].Handle).To(Equal(tg))
			a, _, _ := f.store.ActionByToken(ctx, fc.posts[0].Actions[0].ID)
			Expect(a).To(And(HaveField("Binding", "b-ann"), HaveField("Chat", "100"), HaveField("Thread", "7"), HaveField("Word", "")))

			sms := get("ann", "sms").Conversation
			code, res = post(sms, map[string]any{"actions": []contract.MessageAction{{ID: "ok", Label: "Ok"}}})
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
			Expect(fc.posts[1].Code).To(HaveLen(4))
			a, _, _ = f.store.ActionByToken(ctx, fc.posts[1].Actions[0].ID)
			Expect(a.Word).To(HavePrefix("ok "))
			Expect(string(res.Result)).To(ContainSubstring(`"buttons":false`))
		})

		It("is refused for a handle the add-on made up, or took from another person or add-on", func() {
			bob := f.delegate("bob", "notes", "", "")
			allow("bob", "notes", delegations.AllowConversations())
			d, _, err := f.store.ByID(ctx, bob)
			Expect(err).NotTo(HaveOccurred())
			theirs, err := f.store.Conversation(ctx, d, "web", time.Now())
			Expect(err).NotTo(HaveOccurred())
			for _, handle := range []string{"cnv_aaaaaaaaaaaaaaaaaaaa", theirs.Handle} {
				code, res := post(handle)
				refusedWith(code, res, http.StatusForbidden, contract.HostScope)
			}
			f.delegate("ann", "other", "", "")
			allow("ann", "other", delegations.AllowConversations())
			code, res := f.call("other", "bg", contract.ConversationPostOp, map[string]any{"delegation": id, "conversation": web, "text": "x"})
			refusedWith(code, res, http.StatusForbidden, contract.HostScope)
			Expect(fc.posts).To(BeEmpty())
		})

		It("is refused for another person's conversation during a request", func() {
			code, res := during("bob", "web", privacy.Normal, contract.ConversationPostOp, map[string]any{"delegation": id, "conversation": web, "text": "x"})
			refusedWith(code, res, http.StatusForbidden, contract.HostScope)
		})

		It("is refused once the consent or the delegation is gone", func() {
			allow("ann", "notes")
			code, res := post(web)
			refusedWith(code, res, http.StatusForbidden, contract.HostScope)
			Expect(f.store.Delete(ctx, "ann", "notes")).To(Succeed())
			code, res = post(web)
			refusedWith(code, res, http.StatusForbidden, contract.HostScope)
			// A new delegation does not revive the old handle.
			id = f.delegate("ann", "notes", "", "")
			allow("ann", "notes", delegations.AllowConversations())
			code, res = post(web)
			refusedWith(code, res, http.StatusForbidden, contract.HostScope)
			Expect(fc.posts).To(BeEmpty())
		})

		It("is refused for an owner that lost the feature", func() {
			f.denied["ann"] = true
			code, res := post(web)
			refusedWith(code, res, http.StatusForbidden, contract.HostScope)
			Expect(fc.posts).To(BeEmpty())
		})

		It("is not found once the conversation was deleted, and the handle is dropped", func() {
			delete(fc.places, "ann/web")
			code, res := post(web)
			refusedWith(code, res, http.StatusNotFound, contract.HostNotFound)
			_, ok, _ := f.store.ConversationByHandle(ctx, web)
			Expect(ok).To(BeFalse())
		})

		DescribeTable("is a conflict when the conversation cannot take a message now",
			func(change func(), words string) {
				change()
				code, res := post(web)
				refusedWith(code, res, http.StatusConflict, contract.HostConflict)
				Expect(res.Error.Message).To(ContainSubstring(words))
				Expect(fc.posts).To(BeEmpty())
			},
			Entry("closed", func() {
				fc.places["ann/web"] = ConversationPlace{Closed: "the project of the conversation is archived"}
			}, "archived"),
			Entry("now read by others", func() { fc.places["ann/web"] = ConversationPlace{Reason: contract.ConversationShared} }, "other people"),
			Entry("a turn in progress", func() { fc.postErr = Refusal("the assistant is answering in the conversation; try again later") }, "try again"),
		)

		It("removes the actions of a message that was not posted", func() {
			fc.postErr = Refusal("busy")
			code, res := post(web, map[string]any{"actions": []contract.MessageAction{{ID: "ok", Label: "Ok"}}})
			refusedWith(code, res, http.StatusConflict, contract.HostConflict)
			ids, err := f.store.Pending(ctx, "notes", 10)
			Expect(err).NotTo(HaveOccurred())
			Expect(ids).To(BeEmpty())
		})

		It("shares the hourly message limit with connector.notify", func() {
			_, err := f.store.Put(ctx, "ann", "notes", "b-ann", "", time.Now())
			Expect(err).NotTo(HaveOccurred())
			for range NotifyPerHour - 1 {
				code, res := post(web)
				Expect(code).To(Equal(http.StatusOK), "%+v", res)
			}
			code, res := f.call("notes", "n", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "x"})
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
			code, res = post(web)
			refusedWith(code, res, http.StatusConflict, contract.HostConflict)
		})

		It("refuses a request that is not well formed", func() {
			for _, bad := range []map[string]any{
				{"conversation": "web", "text": "x"},
				{"conversation": web, "text": ""},
				{"conversation": web, "text": "x", "chatId": "tg"},
				{"conversation": web, "text": "x", "actions": make([]contract.MessageAction, 5)},
			} {
				code, res := f.call("notes", "bg", contract.ConversationPostOp, bad)
				refusedWith(code, res, http.StatusBadRequest, contract.HostBadRequest)
			}
			code, res := f.call("nogrant", "bg", contract.ConversationPostOp, map[string]any{"conversation": web, "text": "x"})
			refusedWith(code, res, http.StatusForbidden, contract.HostUnknownOp)
		})

		It("tells delegation.get whether the person allowed it", func() {
			code, res := during("ann", "web", privacy.Normal, contract.DelegationGetOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK))
			var v contract.DelegationView
			Expect(json.Unmarshal(res.Result, &v)).To(Succeed())
			Expect(v.SupportsConversations()).To(BeTrue())
			Expect(*v.Conversations).To(BeTrue())
		})
	})
})
