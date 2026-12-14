package studio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// A chat that an add-on's agent run started names the add-on, in the list
// and in the chat, so the page can name it and link to it.
var _ = Describe("the add-on of a chat that an agent run started", func() {
	It("is named in the list and in the chat while the delegation exists", func() {
		taken := false
		h := &studiotest.ToolHarness{Script: func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Say: "ok"}}
		}}
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err := studiosvc.New(studiosvc.Deps{Store: st, Provider: provider.New(), StateDir: GinkgoT().TempDir(), Harness: h,
			AddonRunPolicy: func(_ context.Context, _, id, _ string) (studiosvc.AddonRunPolicy, bool, error) {
				if taken || id != "dlg_1" {
					return studiosvc.AddonRunPolicy{}, false, nil
				}
				return studiosvc.AddonRunPolicy{AddonID: "notes"}, true, nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(context.Background()) })
		hs := New(svc, nil)
		e := echo.New()
		e.GET("/api/chats", hs.List)
		e.GET("/api/chats/:id", hs.Get)

		run, err := svc.CreateAs(context.Background(), "", studiosvc.CreateInput{Model: "m"}, studiosvc.Origin{Kind: session.OriginAddon, ID: "dlg_1"})
		Expect(err).NotTo(HaveOccurred())
		mine, err := svc.Create(context.Background(), "", studiosvc.CreateInput{Model: "m"})
		Expect(err).NotTo(HaveOccurred())

		list := func() map[string]schema.ChatsConversation {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/chats", nil))
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			var out schema.ChatsConversationList
			Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
			m := map[string]schema.ChatsConversation{}
			for _, c := range out.Conversations {
				m[c.ID] = c
			}
			return m
		}
		one := func(id string) schema.ChatsConversationDetail {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/chats/"+id, nil))
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			var out schema.ChatsConversationDetail
			Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
			return out
		}
		Expect(list()[run.ID].OriginAddon).To(Equal("notes"))
		Expect(list()[mine.ID].OriginAddon).To(BeEmpty())
		Expect(one(run.ID).OriginAddon).To(Equal("notes"))

		taken = true
		Expect(list()[run.ID].OriginAddon).To(BeEmpty())
		Expect(list()[run.ID].Origin).To(Equal(session.OriginAddon))
	})
})
