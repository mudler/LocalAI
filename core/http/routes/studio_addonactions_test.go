//go:build auth

package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("the actions of an add-on message in a chat", func() {
	var (
		s     *studioServer
		acts  *delegations.FileStore
		chat  string
		token string
	)
	ctx := context.Background()

	BeforeEach(func() {
		var err error
		acts, err = delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		s = newStudioServerWith(newTestFiles(), func(d *studio.Deps) { d.AddonDelegations = acts })
		chat = s.create("alice")
		dlg, err := acts.SetAgents(ctx, "alice", "notes", nil, time.Now(), delegations.AllowConversations())
		Expect(err).NotTo(HaveOccurred())
		// The handle the message is posted with: its actions stay open only
		// while it exists.
		conv, err := acts.Conversation(ctx, dlg, chat, time.Now())
		Expect(err).NotTo(HaveOccurred())
		token = delegations.NewToken()
		Expect(acts.AddActions(ctx, []delegations.Action{{Token: token, Notification: "n1", AddonID: "notes", Delegation: dlg.ID, UserID: "alice",
			HostChat: chat, Conversation: conv.Handle, Action: "yes", Label: "Approve", CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}})).To(Succeed())
		place, err := s.svc.AddonConversationPlace(ctx, "alice", chat)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = s.svc.PostAddonConversation(ctx, "alice", studio.AddonPost{Place: place, AddonID: "notes", Notification: "n1", Text: "Send it?",
			Actions: []contract.MessageAction{{ID: token, Label: "Approve"}}})
		Expect(err).NotTo(HaveOccurred())
	})

	line := func() map[string]any {
		rec := s.do("alice", http.MethodGet, "/api/chats/"+chat+"/messages", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		list := decodeJSON(rec)["messages"].([]any)
		return list[len(list)-1].(map[string]any)
	}
	click := func(user string, headers map[string]string) *httptest.ResponseRecorder {
		req := s.request(user, http.MethodPost, "/api/chats/"+chat+"/addon-actions", map[string]string{"token": token})
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		s.e.ServeHTTP(rec, req)
		return rec
	}
	own := func() map[string]string {
		return map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty", "X-LocalAI-Confirm": chat}
	}

	It("shows the line as the add-on's and records the person's one choice", func() {
		m := line()
		Expect(m["role"]).To(Equal("addon"))
		Expect(m["addon"]).To(HaveKeyWithValue("id", "notes"))
		Expect(m["addon"]).To(HaveKeyWithValue("open", true))

		rec := click("alice", own())
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(decodeJSON(rec)["label"]).To(Equal("Approve"))
		Expect(line()["addon"]).To(HaveKeyWithValue("answered", token))
		Expect(line()["addon"]).NotTo(HaveKey("open"))

		again := click("alice", own())
		Expect(again.Code).To(Equal(http.StatusConflict), again.Body.String())
	})

	It("takes a choice only from the person's own browser session", func() {
		Expect(click("alice", nil).Code).To(Equal(http.StatusForbidden))
		wrong := own()
		wrong["X-LocalAI-Confirm"] = "other"
		Expect(click("alice", wrong).Code).To(Equal(http.StatusForbidden))
		key := own()
		key["Authorization"] = "Bearer sk-x"
		Expect(click("alice", key).Code).NotTo(Equal(http.StatusOK))
		Expect(click("bob", own()).Code).To(Equal(http.StatusNotFound))
		Expect(acts.Pending(ctx, "notes", 10)).To(BeEmpty())
	})
})
