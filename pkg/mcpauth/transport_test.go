// SPDX-License-Identifier: MIT
package mcpauth_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/mcpauth"
)

func TestMCPAuth(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "MCP authentication")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type rotating struct{ rejected []string }

func (*rotating) Token(context.Context) (string, error) { return "initial", nil }
func (p *rotating) Refresh(_ context.Context, token string) (string, error) {
	p.rejected = append(p.rejected, token)
	return "replacement", nil
}

var _ = Describe("Shared MCP authentication", func() {
	const endpoint = "https://example.test/mcp"
	var (
		requests []*http.Request
		bodies   []string
		base     roundTrip
	)
	BeforeEach(func() {
		requests = nil
		bodies = nil
		base = func(r *http.Request) (*http.Response, error) {
			requests = append(requests, r)
			if r.Body != nil {
				defer func() { _ = r.Body.Close() }()
				body, err := io.ReadAll(r.Body)
				Expect(err).NotTo(HaveOccurred())
				bodies = append(bodies, string(body))
			}
			return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
		}
	})
	It("limits static tokens and custom headers to the configured origin, including SSE", func() {
		headers := map[string]string{"X-Team": "blue"}
		rt, err := mcpauth.NewTransport(base, mcpauth.Config{Endpoint: endpoint, Provider: mcpauth.Static("fixed"), Headers: headers})
		Expect(err).NotTo(HaveOccurred())
		headers["X-Team"] = "changed"
		for _, target := range []string{"https://example.test/messages", "http://example.test/mcp", "https://other.test/mcp"} {
			req, err := http.NewRequest(http.MethodGet, target, nil)
			Expect(err).NotTo(HaveOccurred())
			resp, err := rt.RoundTrip(req)
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.StatusCode).To(Equal(401))
			_ = resp.Body.Close()
			Expect(req.Header).To(BeEmpty())
		}
		Expect(requests).To(HaveLen(3))
		Expect(requests[0].Header.Get("Authorization")).To(Equal("Bearer fixed"))
		Expect(requests[0].Header.Get("X-Team")).To(Equal("blue"))
		Expect(requests[1].Header).To(BeEmpty())
		Expect(requests[2].Header).To(BeEmpty())
	})

	It("fails closed for an empty credential or another resource", func() {
		rt, err := mcpauth.NewTransport(base, mcpauth.Config{Endpoint: endpoint, Provider: mcpauth.Static(""), ExactResource: true})
		Expect(err).NotTo(HaveOccurred())
		for _, path := range []string{"", "/other"} {
			req, err := http.NewRequest(http.MethodGet, endpoint+path, nil)
			Expect(err).NotTo(HaveOccurred())
			_, err = rt.RoundTrip(req)
			Expect(err).To(HaveOccurred())
		}
		Expect(requests).To(BeEmpty())
	})

	DescribeTable("refreshes after 401 and retries at most once", func(payload string, retry bool) {
		provider := &rotating{}
		rt, err := mcpauth.NewTransport(base, mcpauth.Config{Endpoint: endpoint, Provider: provider})
		Expect(err).NotTo(HaveOccurred())
		req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(payload))
		Expect(err).NotTo(HaveOccurred())
		res, err := rt.RoundTrip(req)
		Expect(provider.rejected).To(Equal([]string{"initial"}))
		Expect(requests[0].Header.Get("Authorization")).To(Equal("Bearer initial"))
		if !retry {
			Expect(err).To(HaveOccurred())
			Expect(requests).To(HaveLen(1))
			return
		}
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = res.Body.Close() }()
		Expect(res.StatusCode).To(Equal(401))
		Expect(requests).To(HaveLen(2))
		Expect(requests[1].Header.Get("Authorization")).To(Equal("Bearer replacement"))
		Expect(bodies).To(Equal([]string{payload, payload}))
		Expect(rt.Secrets()).To(ConsistOf("initial", "replacement"))
	},
		Entry("discovery", `{"method":"tools/list"}`, true),
		Entry("tool call", `{"method":"tools/call"}`, false),
		Entry("unknown", `{"method":"custom"}`, false),
		Entry("multiple messages", `{"method":"ping"} {"method":"tools/call"}`, false),
	)
})
