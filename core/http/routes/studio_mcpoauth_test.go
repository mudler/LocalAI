// SPDX-License-Identifier: MIT
//go:build auth

package routes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/oauth2"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

var _ = Describe("Chats MCP connectors OAuth", func() {
	var (
		registrations                 atomic.Int32
		loopback                      atomic.Bool
		authorizedRedirect            atomic.Value
		local, provider               *httptest.Server
		s                             *studioServer
		store                         mcpconns.Store
		browser                       *http.Client
		path, callback                string
		clock                         atomic.Int64
		refreshed, revoked, exchanged atomic.Int32
		challenge                     atomic.Value
		rejectAccess, rejectRefresh   atomic.Bool
		key                           []byte
	)
	BeforeEach(func() {
		registrations.Store(0)
		loopback.Store(false)
		clock.Store(time.Now().Unix())
		refreshed.Store(0)
		revoked.Store(0)
		exchanged.Store(0)
		store, _ = mcpconns.NewJSON("")
		rejectAccess.Store(false)
		rejectRefresh.Store(false)
		var err error
		key, err = connectors.NewKey()
		Expect(err).NotTo(HaveOccurred())
		s = newStudioServerWith(newTestFiles(), func(d *studio.Deps) {
			svc, err := mcpconns.New(mcpconns.Options{
				Store:        store,
				Key:          func(context.Context) ([]byte, error) { return key, nil },
				AllowPrivate: func() bool { return true },
				Clock:        func() time.Time { return time.Unix(clock.Load(), 0) },
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(svc.Close)
			d.MCPConnectors = svc
		})
		local = httptest.NewServer(s.e)
		// Cookies are host-scoped, independent of port. Give the provider
		// and the application different hosts as in a real browser.
		local.URL = strings.Replace(local.URL, "127.0.0.1", "localhost", 1)
		DeferCleanup(local.Close)
		callback = local.URL + "/api/chats/mcp-connectors/oauth/callback"

		srv := mcp.NewServer(&mcp.Implementation{Name: "mock", Version: "1"}, nil)
		mcp.AddTool(srv, &mcp.Tool{Name: "echo"}, func(_ context.Context, _ *mcp.CallToolRequest, in specEcho) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: in.Text}}}, nil, nil
		})
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
		provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") != "" {
				w.WriteHeader(400)
				return
			}
			base := provider.URL
			resource := base + "/mcp"
			reply := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
			switch r.URL.Path {
			case "/mcp":
				token := "access-one"
				if refreshed.Load() > 0 {
					token = "access-two"
				}
				if r.Header.Get("Authorization") != "Bearer "+token || (rejectAccess.Load() && token == "access-one") {
					w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/metadata", scope="read"`)
					w.WriteHeader(401)
					return
				}
				handler.ServeHTTP(w, r)
			case "/metadata":
				reply(map[string]any{"resource": resource, "authorization_servers": []string{base}, "scopes_supported": []string{"read", "write"}})
			case "/.well-known/oauth-authorization-server":
				reply(map[string]any{
					"issuer":                                         base,
					"authorization_endpoint":                         base + "/authorize?tenant=demo",
					"token_endpoint":                                 base + "/token",
					"client_id_metadata_document_supported":          true,
					"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
					"registration_endpoint":                          base + "/register",
					"revocation_endpoint":                            base + "/revoke",
					"code_challenge_methods_supported":               []string{"S256"},
					"authorization_response_iss_parameter_supported": true,
				})
			case "/register":
				registrations.Add(1)
				var in struct {
					Redirects []string `json:"redirect_uris"`
					Auth      string   `json:"token_endpoint_auth_method"`
					Scope     string   `json:"scope"`
				}
				registered := callback
				if loopback.Load() {
					registered = "http://localhost" + mcpconns.OAuthCallbackPath
				}
				if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Redirects) != 1 || in.Redirects[0] != registered || in.Auth != "none" || in.Scope != "read" {
					w.WriteHeader(400)
					return
				}
				w.WriteHeader(201)
				reply(map[string]string{"client_id": "localai"})
			case "/authorize":
				q := r.URL.Query()
				redirect := q.Get("redirect_uri")
				valid := redirect == callback
				if loopback.Load() {
					u, err := url.Parse(redirect)
					valid = err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" && u.Path == mcpconns.OAuthCallbackPath
				}
				if q.Get("tenant") != "demo" || q.Get("client_id") != "localai" || !valid || q.Get("resource") != resource || q.Get("scope") != "read" || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || q.Get("state") == "" {
					w.WriteHeader(400)
					return
				}
				if r.Method == http.MethodGet {
					_, _ = fmt.Fprint(w, "Sign in and allow read access")
					return
				}
				authorizedRedirect.Store(redirect)
				challenge.Store(q.Get("code_challenge"))
				result := url.Values{"state": {q.Get("state")}, "iss": {base}}
				if r.FormValue("approve") == "yes" {
					result.Set("code", "one-time-code")
				} else {
					result.Set("error", "access_denied")
				}
				http.Redirect(w, r, redirect+"?"+result.Encode(), 303)
			case "/token":
				if r.PostFormValue("resource") != resource || r.PostFormValue("client_id") != "localai" {
					w.WriteHeader(400)
					return
				}
				if r.PostFormValue("grant_type") == "authorization_code" && r.PostFormValue("code") == "one-time-code" && r.PostFormValue("redirect_uri") == authorizedRedirect.Load() && oauth2.S256ChallengeFromVerifier(r.PostFormValue("code_verifier")) == challenge.Load() {
					exchanged.Add(1)
					reply(map[string]any{"access_token": "access-one", "refresh_token": "refresh-one", "token_type": "Bearer", "expires_in": 5, "scope": "read"})
				} else if r.PostFormValue("grant_type") == "refresh_token" && r.PostFormValue("refresh_token") == "refresh-one" {
					if rejectRefresh.Load() {
						w.WriteHeader(http.StatusBadRequest)
						reply(map[string]string{"error": "invalid_grant"})
						return
					}
					refreshed.Add(1)
					reply(map[string]string{"access_token": "access-two", "refresh_token": "refresh-two", "token_type": "Bearer"})
				} else {
					w.WriteHeader(400)
				}
			case "/revoke":
				if r.PostFormValue("token") != "refresh-two" {
					w.WriteHeader(400)
					return
				}
				revoked.Add(1)
			default:
				w.WriteHeader(404)
			}
		}))
		DeferCleanup(func() { s.svc.MCPConnectors().Close(); provider.Close() })
		browser = httpclient.NewWithTimeout(10 * time.Second)
		browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		browser.Jar, _ = cookiejar.New(nil)
		origin, _ := url.Parse(local.URL)
		browser.Jar.SetCookies(origin, []*http.Cookie{{Name: "session", Value: s.sessions["alice"], Path: "/"}})
		rec := s.do("alice", "POST", "/api/chats/mcp-connectors", map[string]any{"name": "mail", "transport": "http", "url": provider.URL + "/mcp", "oauth": true})
		Expect(rec.Code).To(Equal(201), rec.Body.String())
		path = "/api/chats/mcp-connectors/" + decodeJSON(rec)["id"].(string)
	})

	request := func(method, target, body string, status int) (string, string) {
		req, err := http.NewRequest(method, target, strings.NewReader(body))
		Expect(err).NotTo(HaveOccurred())
		if strings.HasSuffix(target, "/oauth/complete") {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := browser.Do(req)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp.StatusCode).To(Equal(status), string(data))
		return string(data), resp.Header.Get("Location")
	}

	login := func(answer string) string {
		data, _ := request("POST", local.URL+path+"/oauth/start", "", 200)
		var start struct {
			URL string `json:"authorize_url"`
		}
		Expect(json.Unmarshal([]byte(data), &start)).To(Succeed())
		page, _ := request("GET", start.URL, "", 200)
		Expect(page).To(ContainSubstring("Sign in"))
		_, back := request("POST", start.URL, "approve="+answer, 303)
		Expect(back).To(HavePrefix(callback + "?"))
		return back
	}

	It("binds a pasted loopback URL to one browser, connector, state and redirect", func() {
		loopback.Store(true)
		rec := s.do("alice", "PUT", path, map[string]any{"name": "mail", "url": provider.URL + "/mcp", "transport": "http", "oauth": true, "loopback_callback": true})
		Expect(rec.Code).To(Equal(200))
		Expect(decodeJSON(rec)).To(HaveKeyWithValue("loopback_callback", true))
		begin := func() string {
			data, _ := request("POST", local.URL+path+"/oauth/start", "", 200)
			var start struct {
				URL    string `json:"authorize_url"`
				Manual bool   `json:"loopback_callback"`
			}
			Expect(json.Unmarshal([]byte(data), &start)).To(Succeed())
			Expect(start.Manual).To(BeTrue())
			_, back := request("POST", start.URL, "approve=yes", 303)
			Expect(back).To(HavePrefix("http://127.0.0.1:"))
			return back
		}
		complete := func(idPath, raw string, status int) {
			body, _ := json.Marshal(map[string]string{"callback_url": raw})
			data, _ := request("POST", local.URL+idPath+"/oauth/complete", string(body), status)
			Expect(data).NotTo(ContainSubstring("one-time-code"))
		}
		back := begin()
		complete(path, strings.Replace(back, "127.0.0.1", "localhost", 1), 400)
		complete(path, back+"#fragment", 400)
		complete(path, back+"&state=wrong", 400)
		complete(path+"x", back, 400)
		Expect(s.do("alice", "POST", path+"/oauth/complete", map[string]string{"callback_url": back}).Code).To(Equal(400))
		Expect(exchanged.Load()).To(BeZero())
		complete(path, back, 204)
		Expect(exchanged.Load()).To(Equal(int32(1)))
		complete(path, back, 400)
		Expect(decodeJSON(s.do("alice", "GET", path, nil))["oauth"]).To(HaveKeyWithValue("state", "connected"))
		back = begin()
		Expect(registrations.Load()).To(Equal(int32(1)))
		clock.Add(3600)
		complete(path, back, 400)
		Expect(exchanged.Load()).To(Equal(int32(1)))
	})

	It("previews resource scopes separately from the challenge without registering a client", func() {
		endpoint := "/api/chats/mcp-connectors/discover"
		rec := s.do("alice", "POST", endpoint, map[string]string{"url": provider.URL + "/mcp"})
		Expect(rec.Code).To(Equal(200), rec.Body.String())
		preview := decodeJSON(rec)
		Expect(preview["anonymous"]).To(BeFalse())
		result := preview["oauth"].(map[string]any)
		Expect(result["issuer"]).To(Equal(provider.URL))
		for _, field := range []string{"dcr", "cimd", "pkce_s256", "refresh_token", "revocation"} {
			Expect(result[field]).To(BeTrue(), field)
		}
		Expect(registrations.Load()).To(BeZero())
		Expect(result["scopes_supported"]).To(Equal([]any{"read", "write"}))
		Expect(result["default_scopes"]).To(Equal([]any{"read"}))
		Expect(s.do("alice", "POST", endpoint, map[string]string{"url": provider.URL + "/mcp?token=hidden"}).Code).To(Equal(400))
	})

	It("discovers OAuth only on request and leaves the anonymous connector unchanged", func() {
		rec := s.do("alice", "POST", "/api/chats/mcp-connectors", map[string]any{"name": "auto", "transport": "http", "url": provider.URL + "/mcp"})
		Expect(rec.Code).To(Equal(201))
		auto := "/api/chats/mcp-connectors/" + decodeJSON(rec)["id"].(string)
		Expect(decodeJSON(s.do("alice", "POST", auto+"/test", nil))).NotTo(HaveKey("oauth_available"))
		result := decodeJSON(s.do("alice", "POST", auto+"/test?detect_oauth=true", nil))
		Expect(result).To(HaveKeyWithValue("ok", false))
		Expect(result).To(HaveKeyWithValue("oauth_available", true))
		Expect(decodeJSON(s.do("alice", "GET", auto, nil))).NotTo(HaveKey("oauth"))
	})

	It("follows browser consent through PKCE, lists and calls tools, rotates tokens and disconnects", func() {
		back := login("yes")
		cookies := browser.Jar.Cookies(mustParseOAuthURL(local.URL))
		_, dest := request("GET", back, "", 303)
		Expect(dest).To(And(HavePrefix("/app/mcp-connectors?detail="), ContainSubstring("oauth=ok")))
		Expect(exchanged.Load()).To(Equal(int32(1)))
		browser.Jar.SetCookies(mustParseOAuthURL(local.URL), cookies)
		_, replayed := request("GET", back, "", 303)
		Expect(replayed).To(ContainSubstring("invalid_state"))
		Expect(exchanged.Load()).To(Equal(int32(1)))

		data, _ := request("GET", local.URL+path, "", 200)
		Expect(data).To(ContainSubstring(`"state":"connected"`))
		Expect(data).NotTo(Or(ContainSubstring("access-one"), ContainSubstring("refresh-one")))
		rows, err := store.List(context.Background(), "alice")
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(HaveLen(1))
		Expect(string(rows[0].Secrets)).NotTo(ContainSubstring("refresh-one"))
		probe := s.do("alice", "POST", path+"/test", nil)
		Expect(decodeJSON(probe)).To(HaveKeyWithValue("tools", ConsistOf("echo")), probe.Body.String())
		Expect(s.do("alice", "POST", path+"/enable", nil).Code).To(Equal(200))
		tools, missing := s.svc.MCPConnectors().Resolve(context.Background(), "alice", nil, true)
		Expect(missing).To(BeEmpty())
		Expect(tools).To(HaveLen(1))
		clock.Add(6)
		result, err := tools[0].Run(context.Background(), json.RawMessage(`{"text":"hello access-two"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(ContainSubstring("hello"))
		Expect(result).NotTo(ContainSubstring("access-two"))
		Expect(refreshed.Load()).To(Equal(int32(1)))
		Expect(s.do("alice", "POST", path+"/oauth/disconnect", nil).Code).To(Equal(200))
		Expect(revoked.Load()).To(Equal(int32(1)))
		Expect(decodeJSON(s.do("alice", "GET", path, nil))).To(HaveKeyWithValue("enabled", false))
		Expect(decodeJSON(s.do("alice", "POST", path+"/test", nil))).To(HaveKeyWithValue("ok", false))
	})

	It("recovers from an early 401 and asks for sign-in when refresh is revoked", func() {
		back := login("yes")
		_, dest := request("GET", back, "", 303)
		Expect(dest).To(ContainSubstring("oauth=ok"))
		rejectAccess.Store(true)
		probe := s.do("alice", "POST", path+"/test", nil)
		Expect(decodeJSON(probe)).To(HaveKeyWithValue("ok", true), probe.Body.String())
		Expect(refreshed.Load()).To(Equal(int32(1)))

		refreshed.Store(0)
		rejectAccess.Store(false)
		back = login("yes")
		request("GET", back, "", 303)
		clock.Add(6)
		rejectRefresh.Store(true)
		Expect(decodeJSON(s.do("alice", "POST", path+"/test", nil))).To(HaveKeyWithValue("ok", false))
		data, _ := request("GET", local.URL+path, "", 200)
		Expect(data).To(ContainSubstring("reconnect_needed"))
	})

	It("does not replay an unauthorized tool call", func() {
		back := login("yes")
		request("GET", back, "", 303)
		Expect(s.do("alice", "POST", path+"/enable", nil).Code).To(Equal(200))
		tools, _ := s.svc.MCPConnectors().Resolve(context.Background(), "alice", nil, true)
		Expect(tools).To(HaveLen(1))
		rejectAccess.Store(true)
		_, err := tools[0].Run(context.Background(), json.RawMessage(`{"text":"once"}`))
		Expect(err).To(HaveOccurred())
		Expect(refreshed.Load()).To(Equal(int32(1)))
	})

	It("shares a single refresh between two frontends", func() {
		back := login("yes")
		request("GET", back, "", 303)
		other, err := mcpconns.New(mcpconns.Options{
			Store: store, Key: func(context.Context) ([]byte, error) { return key, nil },
			AllowPrivate: func() bool { return true }, Clock: func() time.Time { return time.Unix(clock.Load(), 0) },
		})
		Expect(err).NotTo(HaveOccurred())
		defer other.Close()
		clock.Add(6)
		results := make(chan mcpconns.Probe, 2)
		for _, svc := range []*mcpconns.Service{s.svc.MCPConnectors(), other} {
			go func() {
				probe, err := svc.Test(context.Background(), "alice", strings.TrimPrefix(path, "/api/chats/mcp-connectors/"))
				if err != nil {
					probe.Error = err.Error()
				}
				results <- probe
			}()
		}
		for range 2 {
			probe := <-results
			Expect(probe.Error).To(BeEmpty())
			Expect(probe.Tools).To(ConsistOf("echo"))
		}
		Expect(refreshed.Load()).To(Equal(int32(1)))
	})

	It("cancels pending callbacks on disconnect and on an address change", func() {
		back := login("yes")
		Expect(s.do("alice", "POST", path+"/oauth/disconnect", nil).Code).To(Equal(200))
		_, dest := request("GET", back, "", 303)
		Expect(dest).To(ContainSubstring("invalid_state"))
		back = login("yes")
		rec := s.do("alice", "PUT", path, map[string]any{"name": "other", "transport": "http", "url": provider.URL + "/other"})
		Expect(rec.Code).To(Equal(200))
		_, dest = request("GET", back, "", 303)
		Expect(dest).To(ContainSubstring("invalid_state"))
		Expect(exchanged.Load()).To(BeZero())
	})

	It("rejects the wrong owner, a missing nonce, denial, expiry and a mismatched issuer", func() {
		Expect(s.do("bob", "POST", path+"/oauth/disconnect", nil).Code).To(Equal(404))
		back := login("no")
		_, dest := request("GET", back, "", 303)
		Expect(dest).To(ContainSubstring("oauth=denied"))
		back = login("yes")
		target := mustParseOAuthURL(back)
		for _, user := range []string{"bob", "alice"} {
			req := s.request(user, "GET", target.RequestURI(), nil)
			req.Host = target.Host
			if user == "bob" {
				for _, c := range browser.Jar.Cookies(target) {
					if c.Name != "session" {
						req.AddCookie(c)
					}
				}
			}
			rec := httptest.NewRecorder()
			s.e.ServeHTTP(rec, req)
			Expect(rec.Header().Get("Location")).To(ContainSubstring("invalid_state"))
		}
		q := target.Query()
		q.Set("iss", "https://wrong.example")
		_, dest = request("GET", callback+"?"+q.Encode(), "", 303)
		Expect(dest).To(ContainSubstring("invalid_state"))
		back = login("yes")
		clock.Add(601)
		_, dest = request("GET", back, "", 303)
		Expect(dest).To(ContainSubstring("invalid_state"))
		Expect(exchanged.Load()).To(BeZero())
	})
})

func mustParseOAuthURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	Expect(err).NotTo(HaveOccurred())
	return u
}
