package workerregistry

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

var _ = Describe("The prompt cache calls of a node", func() {
	var (
		handler http.HandlerFunc
		c       *RegistrationClient
		srv     *httptest.Server
	)
	BeforeEach(func() {
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler(w, r) }))
		DeferCleanup(srv.Close)
		c = &RegistrationClient{FrontendURL: srv.URL + "/", credLoaded: true, nodeToken: "tok"}
	})
	ctx := context.Background()

	It("asks for a ticket and commits with the credential of the node", func() {
		handler = func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer tok"))
			switch r.URL.Path {
			case "/api/node/n1/prompt-cache/tickets":
				var req workerctl.PromptCacheTicketRequest
				Expect(json.NewDecoder(r.Body).Decode(&req)).To(Succeed())
				Expect(req.Incarnation).To(Equal("i1"))
				_ = json.NewEncoder(w).Encode(workerctl.PromptCacheTicketReply{ID: 7})
			case "/api/node/n1/prompt-cache/tickets/7/commit":
				body, _ := io.ReadAll(r.Body)
				Expect(string(body)).To(MatchJSON(`{"supersedes":["a"]}`))
				w.WriteHeader(http.StatusNoContent)
			case "/api/node/n1/prompt-cache/uses":
				body, _ := io.ReadAll(r.Body)
				Expect(string(body)).To(ContainSubstring(`"name":"x"`))
				w.WriteHeader(http.StatusNoContent)
			default:
				Fail(r.URL.Path)
			}
		}
		got, err := c.PromptCacheTicket(ctx, "n1", workerctl.PromptCacheTicketRequest{Incarnation: "i1"})
		Expect(err).ToNot(HaveOccurred())
		Expect(got.ID).To(Equal(int64(7)))
		Expect(c.PromptCacheCommit(ctx, "n1", 7, []string{"a"})).To(Succeed())
		Expect(c.PromptCacheUses(ctx, "n1", []workerctl.PromptCacheEntryRef{{Name: "x"}})).To(Succeed())
	})

	DescribeTable("names the refusals of the store", func(code int, want error) {
		handler = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
		_, err := c.PromptCacheTicket(ctx, "n1", workerctl.PromptCacheTicketRequest{})
		Expect(err).To(MatchError(want))
	},
		Entry("purges pending", http.StatusConflict, ErrPromptCachePurgesPending),
		Entry("purged", http.StatusGone, ErrPromptCachePurged),
		Entry("not routed", http.StatusPreconditionFailed, ErrPromptCacheNotRouted),
		Entry("busy", http.StatusLocked, ErrPromptCacheBusy),
		Entry("too large", http.StatusRequestEntityTooLarge, ErrPromptCacheTooLarge),
		Entry("off", http.StatusServiceUnavailable, ErrPromptCacheOff),
	)

	It("moves files over the frontend without the timeout of the other calls", func() {
		c.HTTPTimeout = 100 * time.Millisecond
		handler = func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer tok"))
			time.Sleep(200 * time.Millisecond)
			if r.Method == http.MethodPut {
				Expect(r.URL.Path).To(Equal("/api/node/n1/prompt-cache/objects/7"))
				Expect(r.ContentLength).To(Equal(int64(4)))
				Expect(io.ReadAll(r.Body)).To(BeEquivalentTo("data"))
				return
			}
			_, _ = w.Write([]byte("data"))
		}
		Expect(c.PromptCacheUpload(ctx, "n1", workerctl.PromptCacheTicketReply{ID: 7}, strings.NewReader("data"), 4)).To(Succeed())
		body, err := c.PromptCacheDownload(ctx, "/api/node/n1/prompt-cache/objects/3")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(body.Close)
		Expect(io.ReadAll(body)).To(BeEquivalentTo("data"))
	})

	It("sends no credential to an object store and does not leak its URL in an error", func() {
		handler = func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Header.Get("Authorization")).To(BeEmpty())
			Expect(r.Header.Get("X-Amz-Meta-A")).To(Equal("b"))
			w.WriteHeader(http.StatusConflict)
		}
		t := workerctl.PromptCacheTicketReply{URL: srv.URL + "/bucket/key?sig=secret", Header: http.Header{"X-Amz-Meta-A": {"b"}, "Content-Length": {"4"}}}
		err := c.PromptCacheUpload(ctx, "n1", t, strings.NewReader("data"), 4)
		Expect(err).To(HaveOccurred())
		Expect(err).ToNot(MatchError(ErrPromptCachePurgesPending), "the codes of an object store have another meaning")
		srv.Close()
		_, err = c.PromptCacheDownload(ctx, t.URL)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).ToNot(ContainSubstring("secret"))
	})

	It("refuses a target that is neither a path nor a web URL", func() {
		for _, u := range []string{"", "@other/x", "file:///etc/passwd"} {
			_, err := c.PromptCacheDownload(ctx, u)
			Expect(err).To(HaveOccurred(), u)
		}
	})

	It("fails on a missing entry", func() {
		handler = http.NotFound
		_, err := c.PromptCacheDownload(ctx, "/x")
		Expect(err).To(MatchError(ContainSubstring("404")))
	})
})
