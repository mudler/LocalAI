// SPDX-License-Identifier: MIT
//go:build auth

package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	studioendpoint "github.com/mudler/LocalAI/core/http/endpoints/studio"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// The confirmation of a change of where an add-on reaches the person is theirs
// alone: an API key, a tool or a model cannot give it.
var _ = Describe("Chats delivery change confirmation", func() {
	It("takes only the person's own browser tab", func() {
		store, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		prevRoutes, prevConns := studioRouteOptions, studioConnectorOptions
		DeferCleanup(func() { studioRouteOptions, studioConnectorOptions = prevRoutes, prevConns })
		studioRouteOptions = func(*studioServer) []studioendpoint.HandlerOption {
			return []studioendpoint.HandlerOption{studioendpoint.WithTypedMessages(func() bool { return true })}
		}
		studioConnectorOptions = func(o *studio.ConnectorOptions) {
			o.AddonActions = store
			o.MessagingAddons = func(context.Context, string) ([]studio.MessagingAddon, error) {
				return []studio.MessagingAddon{{ID: "notes", Name: "Notes"}}, nil
			}
		}
		h := &studiotest.ToolHarness{Script: func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "delivery", Args: `{"action":"propose","op":"add","place":"inbox"}`}, {Say: "ok"}}
		}}
		s := newStudioServerWith(newTestFiles(), func(d *studio.Deps) { d.Harness = h })
		id := s.create("alice")
		s.readEvents("alice", id, func() {
			defer GinkgoRecover()
			s.do("alice", http.MethodPost, "/api/chats/"+id+"/messages", map[string]any{"text": "go"})
		}, func(kind string) bool { return kind == "turn_end" })
		var list []map[string]any
		rec := s.do("alice", http.MethodGet, "/api/chats/changes?status=pending", nil)
		Expect(json.Unmarshal(rec.Body.Bytes(), &list)).To(Succeed())
		Expect(list).To(HaveLen(1))
		p := list[0]["id"].(string)
		url := "/api/chats/changes/" + p + "/confirm"

		tab := func(req *http.Request) {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("Sec-Fetch-Mode", "cors")
			req.Header.Set("Sec-Fetch-Dest", "empty")
		}
		confirm := func(user string, mod func(*http.Request), body any) int {
			req := s.request(user, http.MethodPost, url, body)
			mod(req)
			out := httptest.NewRecorder()
			s.e.ServeHTTP(out, req)
			return out.Code
		}
		Expect(confirm("alice", tab, nil)).To(Equal(http.StatusForbidden), "no confirmation header")
		Expect(confirm("alice", func(r *http.Request) { r.Header.Set("X-LocalAI-Confirm", p) }, nil)).To(Equal(http.StatusForbidden), "no browser")
		Expect(confirm("alice", func(r *http.Request) {
			tab(r)
			r.Header.Set("X-LocalAI-Confirm", p)
			r.Header.Set("Authorization", "Bearer "+s.sessions["alice"])
		}, nil)).To(Equal(http.StatusForbidden), "a credential in a header")
		full := func(r *http.Request) { tab(r); r.Header.Set("X-LocalAI-Confirm", p) }
		Expect(confirm("bob", full, nil)).To(Equal(http.StatusNotFound))
		d, _, err := store.Get(context.Background(), "alice", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()).To(BeEmpty())
		Expect(confirm("alice", full, nil)).To(Equal(http.StatusOK))
		d, _, err = store.Get(context.Background(), "alice", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()).To(HaveLen(1))
	})
})
