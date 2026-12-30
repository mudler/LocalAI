// SPDX-License-Identifier: MIT
package mcpconns_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("MCP OAuth client registration", func() {
	It("only detects a matching OAuth resource after an anonymous authentication challenge", func() {
		e, ctx := newEnv(), specCtx()
		var status atomic.Int32
		var mismatch atomic.Bool
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mcp" {
				w.WriteHeader(int(status.Load()))
				return
			}
			base := "http://" + r.Host
			resource := base + "/mcp"
			if mismatch.Load() {
				resource = base + "/other"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"resource": resource, "authorization_servers": []string{base}})
		}))
		DeferCleanup(provider.Close)
		in := httpInput("Mail", provider.URL+"/mcp")
		c, err := e.svc.Create(ctx, "u1", in)
		Expect(err).NotTo(HaveOccurred())
		detected := func(code int32) bool {
			status.Store(code)
			probe, err := e.svc.TestWithDiscovery(ctx, "u1", c.ID, true)
			Expect(err).NotTo(HaveOccurred())
			return probe.OAuthAvailable
		}
		Expect(detected(500)).To(BeFalse())
		Expect(detected(403)).To(BeTrue())
		mismatch.Store(true)
		Expect(detected(401)).To(BeFalse())
		mismatch.Store(false)
		in.Token = str("saved")
		_, err = e.svc.Update(ctx, "u1", c.ID, in)
		Expect(err).NotTo(HaveOccurred())
		Expect(detected(401)).To(BeFalse())
	})

	It("prefers DCR over HTTPS metadata and reuses registration only for the same callback", func() {
		e, ctx := newEnv(), specCtx()
		var registrations atomic.Int32
		var registeredScope atomic.Value
		var noRegistration, noS256, rejectCallback atomic.Bool
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			base := "http://" + r.Host
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/mcp":
				w.Header().Set("WWW-Authenticate", `Bearer scope="read"`)
				w.WriteHeader(401)
			case "/.well-known/oauth-protected-resource/mcp":
				_ = json.NewEncoder(w).Encode(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}, "scopes_supported": []string{"read", "write", "offline_access"}})
			case "/.well-known/oauth-authorization-server":
				metadata := map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "code_challenge_methods_supported": []string{"S256"}, "client_id_metadata_document_supported": true}
				if noS256.Load() {
					delete(metadata, "code_challenge_methods_supported")
				}
				if !noRegistration.Load() {
					metadata["registration_endpoint"] = base + "/register"
				}
				_ = json.NewEncoder(w).Encode(metadata)
			case "/register":
				if rejectCallback.Load() {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_redirect_uri", "error_description": "private data"})
					return
				}
				var body struct {
					Scope string `json:"scope"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					w.WriteHeader(400)
					return
				}
				registeredScope.Store(body.Scope)
				registrations.Add(1)
				w.WriteHeader(201)
				_ = json.NewEncoder(w).Encode(map[string]string{"client_id": "registered"})
			default:
				w.WriteHeader(404)
			}
		}))
		DeferCleanup(provider.Close)
		const callback = "https://private.example/callback"
		const document = "https://private.example/.well-known/localai-mcp-client.json"
		in := httpInput("Mail", provider.URL+"/mcp")
		oauth := true
		in.OAuth = &oauth
		c, err := e.svc.Create(ctx, "u1", in)
		Expect(err).NotTo(HaveOccurred())
		clientID := func(cb string) string {
			start, err := e.svc.StartOAuth(ctx, "u1", c.ID, cb, document)
			Expect(err).NotTo(HaveOccurred())
			u, err := url.Parse(start.URL)
			Expect(err).NotTo(HaveOccurred())
			Expect(u.Query().Get("redirect_uri")).To(Equal(cb))
			if in.Scopes == "" {
				Expect(u.Query().Get("scope")).To(Equal("read offline_access"))
			} else {
				Expect(u.Query().Get("scope")).To(Equal(in.Scopes))
			}
			return u.Query().Get("client_id")
		}
		noS256.Store(true)
		preview, err := e.svc.DiscoverSettings(ctx, "u1", in.URL)
		Expect(err).NotTo(HaveOccurred())
		Expect(preview.OAuth).NotTo(BeNil())
		Expect(preview.OAuth.PKCES256).To(BeFalse())
		Expect(preview.OAuth.Defaults).To(Equal([]string{"read", "offline_access"}))
		_, err = e.svc.StartOAuth(ctx, "u1", c.ID, callback, document)
		Expect(err).To(MatchError(ContainSubstring("PKCE with S256")))
		Expect(registrations.Load()).To(BeZero())
		noS256.Store(false)
		noRegistration.Store(true)
		Expect(clientID(callback)).To(Equal(document))
		Expect(registrations.Load()).To(BeZero())
		noRegistration.Store(false)
		rejectCallback.Store(true)
		_, err = e.svc.StartOAuth(ctx, "u1", c.ID, callback, document)
		Expect(err).To(MatchError(And(ContainSubstring("invalid_redirect_uri"), ContainSubstring(callback),
			ContainSubstring("Use a loopback callback"), Not(ContainSubstring("private data")))))
		in.LoopbackCallback = true
		_, err = e.svc.Update(ctx, "u1", c.ID, in)
		Expect(err).NotTo(HaveOccurred())
		_, err = e.svc.StartOAuth(ctx, "u1", c.ID, callback, document)
		Expect(err).To(MatchError(And(ContainSubstring("invalid_redirect_uri"), ContainSubstring("http://localhost"),
			Not(ContainSubstring("Use a loopback callback")), Not(ContainSubstring("LocalAI base URL")))))
		in.LoopbackCallback = false
		_, err = e.svc.Update(ctx, "u1", c.ID, in)
		Expect(err).NotTo(HaveOccurred())
		rejectCallback.Store(false)
		Expect(clientID(callback)).To(Equal("registered"))
		Expect(clientID(callback)).To(Equal("registered"))
		Expect(registrations.Load()).To(Equal(int32(1)))
		Expect(clientID(callback + "/new")).To(Equal("registered"))
		Expect(registrations.Load()).To(Equal(int32(2)))
		Expect(registeredScope.Load()).To(Equal("read offline_access"))
		in.Scopes = "read"
		_, err = e.svc.Update(ctx, "u1", c.ID, in)
		Expect(err).NotTo(HaveOccurred())
		Expect(clientID(callback + "/new")).To(Equal("registered"))
		Expect(registeredScope.Load()).To(Equal(in.Scopes))
		Expect(registrations.Load()).To(Equal(int32(3)))
		in.ClientID = "manual"
		_, err = e.svc.Update(ctx, "u1", c.ID, in)
		Expect(err).NotTo(HaveOccurred())
		Expect(clientID(callback)).To(Equal("manual"))
	})
})
