//go:build auth

package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	studioendpoint "github.com/mudler/LocalAI/core/http/endpoints/studio"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// A message counts as typed by the owner of a chat only when the browser tab of
// a signed-in person sends it and says that it was typed. In a messaging chat
// that mark gives the message the MCP and LocalAI tools.
var _ = Describe("the typed mark of a message", func() {
	ctx := context.Background()

	var (
		s    *studioServer
		chat string
		path string
	)

	BeforeEach(func() {
		previous := studioRouteOptions
		studioRouteOptions = func(*studioServer) []studioendpoint.HandlerOption {
			return []studioendpoint.HandlerOption{studioendpoint.WithTypedMessages(func() bool { return true })}
		}
		DeferCleanup(func() { studioRouteOptions = previous })
		s = newStudioServer()
		rec, err := s.svc.CreateAs(ctx, "alice", studio.CreateInput{Model: "test-model"}, studio.Origin{Kind: session.OriginConnector, ID: "x"})
		Expect(err).NotTo(HaveOccurred())
		chat, path = rec.ID, "/api/chats/"+rec.ID
		// The turn waits at the gate, so that what follows waits in the queue
		// with its mark.
		_, err = s.svc.Send(ctx, "alice", chat, "hold")
		Expect(err).NotTo(HaveOccurred())
	})

	browser := func(req *http.Request) {
		req.Header.Set(studioendpoint.TypedHeader, "true")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		req.Header.Set("Sec-Fetch-Dest", "empty")
	}
	serve := func(req *http.Request) int {
		rr := httptest.NewRecorder()
		s.e.ServeHTTP(rr, req)
		return rr.Code
	}
	marks := func() []bool {
		GinkgoHelper()
		waiting, err := s.svc.Pending(ctx, "alice", chat)
		Expect(err).NotTo(HaveOccurred())
		var out []bool
		for _, p := range waiting {
			out = append(out, p.Typed)
		}
		return out
	}

	DescribeTable("is set only for the web UI of a signed-in person",
		func(change func(*http.Request), typed bool) {
			req := s.request("alice", http.MethodPost, path+"/messages", map[string]any{"text": "mine"})
			browser(req)
			change(req)
			Expect(serve(req)).To(Equal(http.StatusOK))
			Expect(marks()).To(Equal([]bool{typed}))
		},
		Entry("the composer of the web UI", func(*http.Request) {}, true),
		Entry("the web UI without the mark, as a suggestion or a page sends", func(r *http.Request) {
			r.Header.Del(studioendpoint.TypedHeader)
		}, false),
		Entry("the session sent as a bearer token", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+s.sessions["alice"])
			r.Header.Del("Cookie")
		}, false),
		Entry("a request with an API key header", func(r *http.Request) { r.Header.Set("X-Api-Key", "anything") }, false),
		Entry("a request from another site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, false),
		Entry("a form post or a navigation", func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Dest", "document")
			r.Header.Set("Sec-Fetch-Mode", "navigate")
		}, false),
		Entry("a client that sends no browser headers", func(r *http.Request) {
			for _, h := range []string{"Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest"} {
				r.Header.Del(h)
			}
		}, false),
		Entry("a tool call", func(r *http.Request) { r.Header.Set("X-LocalAI-Tool-Call", "1") }, false),
		Entry("an agent run", func(r *http.Request) { r.Header.Set("X-LocalAI-Agent", "a1") }, false),
	)

	DescribeTable("stays on a waiting message over an edit only when the web UI typed it",
		func(change func(*http.Request), typed bool) {
			req := s.request("alice", http.MethodPost, path+"/messages", map[string]any{"text": "mine"})
			browser(req)
			Expect(serve(req)).To(Equal(http.StatusOK))
			waiting, err := s.svc.Pending(ctx, "alice", chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(waiting).To(HaveLen(1))
			edit := s.request("alice", http.MethodPatch, path+"/pending/"+waiting[0].ID, map[string]any{"text": "changed"})
			browser(edit)
			change(edit)
			Expect(serve(edit)).To(Equal(http.StatusOK))
			Expect(marks()).To(Equal([]bool{typed}))
		},
		Entry("an edit in the web UI", func(*http.Request) {}, true),
		Entry("an edit by an API client", func(r *http.Request) { r.Header.Del(studioendpoint.TypedHeader) }, false),
	)

	It("is never set on a chat that is not a messaging chat", func() {
		rec, err := s.svc.CreateAs(ctx, "alice", studio.CreateInput{Model: "test-model"}, studio.Origin{})
		Expect(err).NotTo(HaveOccurred())
		chat, path = rec.ID, "/api/chats/"+rec.ID
		_, err = s.svc.Send(ctx, "alice", chat, "hold")
		Expect(err).NotTo(HaveOccurred())
		req := s.request("alice", http.MethodPost, path+"/messages", map[string]any{"text": "mine"})
		browser(req)
		Expect(serve(req)).To(Equal(http.StatusOK))
		Expect(marks()).To(Equal([]bool{false}))
	})
})
