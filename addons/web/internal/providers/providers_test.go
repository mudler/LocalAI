// SPDX-License-Identifier: MIT
package providers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/addons/web/internal/providers"
	"github.com/mudler/LocalAI/pkg/web/search"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestProviders(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Web add-on providers suite")
}

// A stand-in key: the tests check that it reaches the fake and goes nowhere
// else.
const key = "test-key-0123456789"

type seen struct {
	method, path string
	query        map[string][]string
	header       http.Header
	body         map[string]any
}

// fake answers every request with status and body and records the request.
func fake(status int, body string) (*httptest.Server, *seen) {
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.method, s.path, s.query, s.header = r.Method, r.URL.Path, r.URL.Query(), r.Header.Clone()
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			s.body = nil
			_ = json.Unmarshal(b, &s.body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	DeferCleanup(srv.Close)
	return srv, s
}

var q = search.Query{Text: "local ai", MaxResults: 3, Freshness: "week", Site: "github.com", Objective: "find the release notes"}

var _ = Describe("Brave Search", func() {
	It("sends the key in its header, the query with site, count and freshness, and reads the results", func() {
		srv, got := fake(200, `{"web":{"results":[
			{"title":"<strong>LocalAI</strong> &amp; friends","url":"https://github.com/mudler/LocalAI","description":"Run <strong>models</strong> locally."},
			{"title":"dup","url":"https://github.com/mudler/LocalAI","description":""},
			{"title":"bad","url":"javascript:alert(1)","description":""},
			{"title":"","url":"https://example.org/x","description":"no title"}]}}`)
		p, err := providers.NewBrave(srv.URL+"/res/v1/web/search", key)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{
			{Title: "LocalAI & friends", URL: "https://github.com/mudler/LocalAI", Snippet: "Run models locally."},
			{Title: "example.org", URL: "https://example.org/x", Snippet: "no title"},
		}))
		Expect(got.header.Get("X-Subscription-Token")).To(Equal(key))
		Expect(got.query["q"]).To(Equal([]string{"local ai site:github.com"}))
		Expect(got.query["count"]).To(Equal([]string{"3"}))
		Expect(got.query["freshness"]).To(Equal([]string{"pw"}))
		for k, v := range got.query {
			Expect(strings.Join(v, ",")).NotTo(ContainSubstring(key), k)
		}
		Expect(p.Name()).To(Equal("brave"))
		Expect(p.Host()).To(Equal("127.0.0.1"))
	})
})

var _ = Describe("Tavily", func() {
	It("posts the query with the key as a bearer token and reads the results", func() {
		srv, got := fake(200, `{"results":[{"title":"LocalAI","url":"https://localai.io/","content":"The free alternative."}]}`)
		p, err := providers.NewTavily(srv.URL+"/search", key)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{{Title: "LocalAI", URL: "https://localai.io/", Snippet: "The free alternative."}}))
		Expect(got.method).To(Equal(http.MethodPost))
		Expect(got.header.Get("Authorization")).To(Equal("Bearer " + key))
		Expect(got.body).To(HaveKeyWithValue("query", "local ai"))
		Expect(got.body).To(HaveKeyWithValue("max_results", BeNumerically("==", 3)))
		Expect(got.body).To(HaveKeyWithValue("time_range", "week"))
		Expect(got.body).To(HaveKeyWithValue("include_domains", []any{"github.com"}))
		Expect(got.body).NotTo(HaveKey("api_key"))
	})
})

var _ = Describe("Google Programmable Search", func() {
	It("sends the key in its header, never in the URL, with the engine, site and freshness", func() {
		srv, got := fake(200, `{"items":[{"title":"LocalAI","link":"https://localai.io/","snippet":"Run models."}]}`)
		p, err := providers.NewGoogle(srv.URL+"/customsearch/v1", key, "engine-1:abc")
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{{Title: "LocalAI", URL: "https://localai.io/", Snippet: "Run models."}}))
		Expect(got.header.Get("X-Goog-Api-Key")).To(Equal(key))
		Expect(got.query).NotTo(HaveKey("key"))
		Expect(got.query["cx"]).To(Equal([]string{"engine-1:abc"}))
		Expect(got.query["num"]).To(Equal([]string{"3"}))
		Expect(got.query["dateRestrict"]).To(Equal([]string{"w1"}))
		Expect(got.query["siteSearch"]).To(Equal([]string{"github.com"}))
	})

	It("needs a search engine ID", func() {
		_, err := providers.NewGoogle(providers.GoogleEndpoint, key, "")
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Keenable", func() {
	answer := `{"query":"local ai","mode":"pro","results":[
		{"title":"LocalAI","url":"https://localai.io/","description":"","snippet":"The free, open source alternative."},
		{"title":"bad","url":"ftp://example.org/","description":"","snippet":""}]}`

	It("posts the query with the key in its header, site and freshness, and reads the snippets", func() {
		srv, got := fake(200, answer)
		p, err := providers.NewKeenable(srv.URL+"/v1/search", key)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{{Title: "LocalAI", URL: "https://localai.io/", Snippet: "The free, open source alternative."}}))
		Expect(got.method).To(Equal(http.MethodPost))
		Expect(got.path).To(Equal("/v1/search"))
		Expect(got.header.Get("X-API-Key")).To(Equal(key))
		Expect(got.header.Get("X-Keenable-Title")).To(BeEmpty())
		Expect(got.body).To(HaveKeyWithValue("query", "local ai"))
		Expect(got.body).To(HaveKeyWithValue("max_results", BeNumerically("==", 3)))
		Expect(got.body).To(HaveKeyWithValue("published_after", "7d"))
		Expect(got.body).To(HaveKeyWithValue("site", "github.com"))
		Expect(got.body).To(HaveKeyWithValue("objective", "find the release notes"))
		Expect(p.Name()).To(Equal("keenable"))
	})

	It("uses the keyless endpoint with the application name when no key is set", func() {
		srv, got := fake(200, answer)
		p, err := providers.NewKeenable(srv.URL+"/v1/search", "")
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), search.Query{Text: "local ai", MaxResults: 5})
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(HaveLen(1))
		Expect(got.path).To(Equal("/v1/search/public"))
		Expect(got.header.Get("X-Keenable-Title")).To(Equal(providers.KeenableTitle))
		Expect(got.header.Get("X-API-Key")).To(BeEmpty())
		Expect(got.body).NotTo(HaveKey("published_after"))
		Expect(got.body).NotTo(HaveKey("site"))
		Expect(got.body).NotTo(HaveKey("objective"))
		_, err = p.Search(context.Background(), search.Query{Text: "local ai", MaxResults: 5, Objective: "  choose the docs page  "})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.path).To(Equal("/v1/search/public"))
		Expect(got.body).To(HaveKeyWithValue("objective", "choose the docs page"))
		_, err = p.Search(context.Background(), search.Query{Text: "local ai", MaxResults: 5, Objective: "   "})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.body).NotTo(HaveKey("objective"))
	})

	It("refuses a malformed key", func() {
		for _, k := range []string{"short", "has space 12345", strings.Repeat("a", 257)} {
			_, err := providers.NewKeenable(providers.KeenableEndpoint, k)
			Expect(err).To(MatchError(providers.ErrNoKey), k)
		}
	})
})

var _ = Describe("Sofya", func() {
	const sofyaKey = "sofya_live_test"

	It("posts the query with the key as a bearer token, the snippets depth, site and freshness, and reads the snippets", func() {
		srv, got := fake(200, `{"query":"local ai","answer":null,"results":[
			{"title":"LocalAI","url":"https://localai.io/","content":"The free,\nopen source alternative.","description":"The free,\nopen source alternative.","published_date":"2026-11-30"},
			{"title":"No description","url":"https://example.org/a","content":"Only the content.","description":null,"published_date":null},
			{"title":"no host","url":"https:example.com/x","content":"","description":null,"published_date":null},
			{"title":"bad","url":"ftp://example.org/","content":"","description":null,"published_date":null}],
			"search_depth":"snippets","credits_used":1,"credits_remaining":123}`)
		p, err := providers.NewSofya(srv.URL+"/v1/search", sofyaKey)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{
			{Title: "LocalAI", URL: "https://localai.io/", Snippet: "The free, open source alternative."},
			{Title: "No description", URL: "https://example.org/a", Snippet: "Only the content."},
		}))
		Expect(got.method).To(Equal(http.MethodPost))
		Expect(got.path).To(Equal("/v1/search"))
		Expect(got.header.Get("Authorization")).To(Equal("Bearer " + sofyaKey))
		Expect(got.body).To(HaveKeyWithValue("query", "local ai"))
		Expect(got.body).To(HaveKeyWithValue("max_results", BeNumerically("==", 3)))
		Expect(got.body).To(HaveKeyWithValue("search_depth", "snippets"))
		Expect(got.body).To(HaveKeyWithValue("freshness", "week"))
		Expect(got.body).To(HaveKeyWithValue("include_domains", []any{"github.com"}))
		Expect(got.body).To(HaveLen(5))
		Expect(p.Name()).To(Equal("sofya"))
	})

	It("leaves out the site and the freshness that the search does not set, and reads an empty answer", func() {
		srv, got := fake(200, `{"query":"local ai","answer":null,"results":[],"search_depth":"snippets","credits_used":1,"credits_remaining":122}`)
		p, err := providers.NewSofya(srv.URL+"/v1/search", sofyaKey)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), search.Query{Text: "local ai", MaxResults: 5})
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(BeEmpty())
		Expect(got.body).To(HaveKeyWithValue("search_depth", "snippets"))
		Expect(got.body).NotTo(HaveKey("freshness"))
		Expect(got.body).NotTo(HaveKey("include_domains"))
	})

	DescribeTable("says what went wrong without the key or the body",
		func(status int, body, want string) {
			srv, _ := fake(status, body)
			p, err := providers.NewSofya(srv.URL+"/v1/search", sofyaKey)
			Expect(err).NotTo(HaveOccurred())
			_, err = p.Search(context.Background(), q)
			Expect(errors.Is(err, search.ErrProvider)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring(want))
			Expect(err.Error()).NotTo(ContainSubstring(sofyaKey))
			Expect(err.Error()).NotTo(ContainSubstring("detail-text"))
		},
		Entry("a refused key", 401, `{"detail":"detail-text `+sofyaKey+`","error":"invalid_api_key"}`, "Sofya refused the key (401)"),
		Entry("no credits left", 402, `{"detail":"detail-text","error":"insufficient_credits"}`, "Sofya answered 402"),
		Entry("a refused request", 422, `{"detail":[{"loc":["body","query"],"msg":"detail-text"}]}`, "Sofya answered 422"),
		Entry("too many requests", 429, `{"detail":"detail-text","error":"rate_limited"}`, "Sofya says the key reached its limit (429)"),
		Entry("a server error", 503, `{"detail":"detail-text","error":"unavailable"}`, "Sofya answered 503"),
	)
})

var _ = Describe("SerpApi", func() {
	const serpKey = "test-key+serp&api/0123"
	assertNoKey := func(err error) {
		GinkgoHelper()
		for e := err; e != nil; e = errors.Unwrap(e) {
			text := fmt.Sprintf("%+v", e)
			Expect(text).NotTo(ContainSubstring(serpKey))
			Expect(text).NotTo(ContainSubstring(url.QueryEscape(serpKey)))
			Expect(text).NotTo(ContainSubstring("api_key="))
		}
	}

	It("sends a GET with the default engine and filters, then cleans and limits organic results", func() {
		srv, got := fake(200, `{"organic_results":[
			{"title":"bad link","link":"javascript:alert(1)"},
			{"title":"<b>LocalAI</b> &amp; friends","link":"https://localai.io/","snippet":"Run\nmodels."},
			{"title":"duplicate","link":"https://localai.io/"},
			{"title":"Second","link":"https://example.org/"}]}`)
		p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "")
		Expect(err).NotTo(HaveOccurred())
		query := q
		query.MaxResults = 1
		res, err := p.Search(context.Background(), query)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{{Title: "LocalAI & friends", URL: "https://localai.io/", Snippet: "Run models."}}))
		Expect(got.method).To(Equal(http.MethodGet))
		Expect(got.path).To(Equal("/search"))
		Expect(got.query).To(Equal(map[string][]string{
			"api_key": {serpKey}, "source": {"localai"}, "engine": {"google"},
			"q": {"local ai site:github.com"}, "safe": {"active"}, "tbs": {"qdr:w"},
		}))
	})

	It("uses a configured Search Index engine and its count parameter", func() {
		srv, got := fake(200, `{"organic_results":[{"title":"LocalAI","link":"https://localai.io/"}]}`)
		p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "search_index")
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{{Title: "LocalAI", URL: "https://localai.io/"}}))
		Expect(got.query["engine"]).To(Equal([]string{"search_index"}))
		Expect(got.query["num"]).To(Equal([]string{"3"}))
		Expect(got.query).NotTo(HaveKey("tbs"))
	})

	It("reads article links from both grouped and ungrouped Google News results", func() {
		srv, got := fake(200, `{"news_results":[
			{"stories":[{"title":"One","link":"https://example.org/one"}]},
			{"title":"Two","link":"https://example.org/two"}]}`)
		p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "google_news")
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{{Title: "One", URL: "https://example.org/one"}, {Title: "Two", URL: "https://example.org/two"}}))
		Expect(got.query["engine"]).To(Equal([]string{"google_news"}))
		Expect(got.query["q"]).To(Equal([]string{"local ai site:github.com when:7d"}))
		Expect(got.query).NotTo(HaveKey("num"))
		Expect(got.query).NotTo(HaveKey("tbs"))
	})

	DescribeTable("accepts valid responses with no results",
		func(body string) {
			srv, _ := fake(200, body)
			p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "")
			Expect(err).NotTo(HaveOccurred())
			res, err := p.Search(context.Background(), q)
			Expect(err).NotTo(HaveOccurred())
			Expect(res).To(BeEmpty())
		},
		Entry("a successful search with an error field", `{"search_metadata":{"status":"Success"},"error":"Google hasn't returned any results for this query."}`),
		Entry("an explicit empty array", `{"organic_results":[]}`),
	)

	It("allows another engine name but does not silently accept an unrelated result format", func() {
		srv, got := fake(200, `{"search_metadata":{"status":"Success"},"images_results":[{"title":"LocalAI logo"}]}`)
		p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "google_images")
		Expect(err).NotTo(HaveOccurred())
		_, err = p.Search(context.Background(), q)
		Expect(errors.Is(err, search.ErrProvider)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("did not return organic or news results"))
		Expect(got.query["engine"]).To(Equal([]string{"google_images"}))
	})

	DescribeTable("reports provider errors without retaining a credential-bearing message",
		func(status int, metadata, want string) {
			body := `{"search_metadata":{"status":"` + metadata + `"},"error":"private upstream detail: ` + serpKey + ` / ` + url.QueryEscape(serpKey) + `"}`
			srv, _ := fake(status, body)
			p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "")
			Expect(err).NotTo(HaveOccurred())
			_, err = p.Search(context.Background(), q)
			Expect(errors.Is(err, search.ErrProvider)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring(want))
			Expect(err.Error()).NotTo(ContainSubstring("private upstream detail"))
			assertNoKey(err)
		},
		Entry("refused credentials", 401, "Error", "refused the key (401)"),
		Entry("rate limit", 429, "Error", "reached its limit (429)"),
		Entry("an application error in a 200 response", 200, "Error", "could not complete the search"),
		Entry("an application error without metadata status", 200, "", "could not complete the search"),
	)

	It("discards the credential-bearing transport error", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		srv.Close()
		p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "")
		Expect(err).NotTo(HaveOccurred())
		_, err = p.Search(context.Background(), q)
		Expect(errors.Is(err, search.ErrProvider)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("could not be reached"))
		var upstream *url.Error
		Expect(errors.As(err, &upstream)).To(BeFalse())
		assertNoKey(err)
	})

	DescribeTable("returns a safe timeout while waiting for the provider",
		func(flushHeaders bool) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if flushHeaders {
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			DeferCleanup(srv.Close)
			p, err := providers.NewSerpAPI(srv.URL+"/search", serpKey, "")
			Expect(err).NotTo(HaveOccurred())
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			_, err = p.Search(ctx, q)
			Expect(err).To(MatchError(search.ErrTimeout))
			assertNoKey(err)
		},
		Entry("before headers", false),
		Entry("during the body", true),
	)
})

var _ = Describe("SearchApi", func() {
	const searchAPIKey = "searchapi_live_test"

	// A Google answer as SearchApi returns it: the rows carry the favicon and
	// a thumbnail as inline images, and blocks beside the organic results
	// (videos, related questions) carry more. Only the text of the organic
	// rows must reach a result.
	const answer = `{"search_metadata":{"id":"search_1","status":"Success","engine":"google"},
		"search_parameters":{"engine":"google","q":"local ai site:github.com"},
		"inline_videos":[{"title":"LocalAI in 5 minutes","link":"https://www.youtube.com/watch?v=video","thumbnail":"data:image/jpeg;base64,/9j/VIDEO"}],
		"organic_results":[
			{"position":1,"title":"<b>LocalAI</b> &amp; friends","link":"https://github.com/mudler/LocalAI","domain":"github.com","snippet":"Run\nmodels locally.","favicon":"data:image/png;base64,iVBORw0KGgoFAVICON","thumbnail":"data:image/jpeg;base64,/9j/THUMB"},
			{"position":2,"title":"Docs","link":"https://www.google.com/goto?url=aHR0cHM6Ly9sb2NhbGFpLmlv&id=2","domain":"localai.io","snippet":"The documentation.","favicon":"data:image/png;base64,iVBORw0KGgoFAVICON2"},
			{"position":3,"title":"","link":"https://example.org/x","domain":"example.org","snippet":"No title.","favicon":"data:image/png;base64,iVBORw0KGgoFAVICON3"},
			{"position":4,"title":"dup","link":"https://github.com/mudler/LocalAI","domain":"github.com","snippet":"Again."},
			{"position":5,"title":"bad","link":"javascript:alert(1)","snippet":""},
			{"position":6,"title":"Fourth","link":"https://example.org/y","domain":"example.org","snippet":"The fourth valid row."}],
		"related_questions":[{"question":"What is LocalAI?","answer":"A free alternative.","thumbnail":"data:image/png;base64,iVBORw0KGgoRELATED"}]}`

	It("sends the key as a bearer token, asks Google for the query with site, safe search and freshness, and reads only the text of the results", func() {
		srv, got := fake(200, answer)
		p, err := providers.NewSearchAPI(srv.URL+"/api/v1/search", searchAPIKey)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{
			{Title: "LocalAI & friends", URL: "https://github.com/mudler/LocalAI", Snippet: "Run models locally."},
			{Title: "Docs", URL: "https://www.google.com/goto?url=aHR0cHM6Ly9sb2NhbGFpLmlv&id=2", Snippet: "(localai.io) The documentation."},
			{Title: "example.org", URL: "https://example.org/x", Snippet: "No title."},
		}), "three results: the count is applied here, Google takes none")
		raw, err := json.Marshal(res)
		Expect(err).NotTo(HaveOccurred())
		for _, s := range []string{"data:image", "favicon", "thumbnail", "base64", "youtube", "What is LocalAI"} {
			Expect(string(raw)).NotTo(ContainSubstring(s), s)
		}
		Expect(got.method).To(Equal(http.MethodGet))
		Expect(got.path).To(Equal("/api/v1/search"))
		Expect(got.header.Get("Authorization")).To(Equal("Bearer " + searchAPIKey))
		Expect(got.query).To(Equal(map[string][]string{
			"engine": {"google"}, "q": {"local ai site:github.com"}, "safe": {"active"}, "time_period": {"last_week"},
		}))
		Expect(p.Name()).To(Equal("searchapi"))
		Expect(p.Host()).To(Equal("127.0.0.1"))
	})

	It("leaves out the freshness and the site that the search does not set", func() {
		srv, got := fake(200, `{"search_metadata":{"status":"Success"},"organic_results":[{"title":"LocalAI","link":"https://localai.io/","domain":"localai.io","snippet":"Run models."}]}`)
		p, err := providers.NewSearchAPI(srv.URL+"/api/v1/search", searchAPIKey)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), search.Query{Text: "local ai", MaxResults: 5})
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{{Title: "LocalAI", URL: "https://localai.io/", Snippet: "Run models."}}))
		Expect(got.query["q"]).To(Equal([]string{"local ai"}))
		Expect(got.query).NotTo(HaveKey("time_period"))
		Expect(got.query).NotTo(HaveKey("num"))
	})

	DescribeTable("reads a search that ran and found nothing as no results, not as a failure",
		func(body string) {
			srv, _ := fake(200, body)
			p, err := providers.NewSearchAPI(srv.URL+"/api/v1/search", searchAPIKey)
			Expect(err).NotTo(HaveOccurred())
			res, err := p.Search(context.Background(), q)
			Expect(err).NotTo(HaveOccurred())
			Expect(res).To(BeEmpty())
		},
		Entry("Google's own sentence", `{"search_metadata":{"status":"Success"},"error":"Google didn't return any results."}`),
		Entry("a success without organic results", `{"search_metadata":{"status":"Success"},"search_parameters":{"engine":"google"}}`),
		Entry("an empty list", `{"search_metadata":{"status":"Success"},"organic_results":[]}`),
	)

	DescribeTable("says what went wrong without the key, the body or the provider's sentence",
		func(status int, body, want string) {
			srv, _ := fake(status, body)
			p, err := providers.NewSearchAPI(srv.URL+"/api/v1/search", searchAPIKey)
			Expect(err).NotTo(HaveOccurred())
			_, err = p.Search(context.Background(), q)
			Expect(errors.Is(err, search.ErrProvider)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring(want))
			Expect(err.Error()).NotTo(ContainSubstring(searchAPIKey))
			Expect(err.Error()).NotTo(ContainSubstring("detail-text"))
		},
		Entry("a refused key", 401, `{"error":"Invalid API key. detail-text `+searchAPIKey+`"}`, "SearchApi refused the key (401)"),
		Entry("too many requests", 429, `{"error":"detail-text"}`, "SearchApi says the key reached its limit (429)"),
		Entry("a server error", 503, `{"error":"detail-text"}`, "SearchApi answered 503"),
		Entry("a search that did not run, in a 200", 200, `{"search_metadata":{"status":"Error"},"error":"detail-text"}`, "SearchApi could not run the search"),
		Entry("an answer with neither results nor a status", 200, `{"images_results":[{"title":"detail-text"}]}`, "not the JSON it documents"),
	)
})

var _ = Describe("Exa", func() {
	const exaKey = "exa-test-key-0123"

	It("posts the query with the key in its header, auto search with highlights, site and freshness, and reads the highlights", func() {
		srv, got := fake(200, `{"requestId":"r1","resolvedSearchType":"neural","results":[
			{"id":"https://localai.io/","title":"LocalAI","url":"https://localai.io/","publishedDate":"2026-11-30T00:00:00.000Z","author":null,"highlights":["The free,\nopen source alternative.","Runs on CPU."],"highlightScores":[0.9,0.8]},
			{"id":"https://example.org/a","title":"No highlights","url":"https://example.org/a","highlights":[]},
			{"id":"x","title":"no host","url":"https:example.com/x","highlights":["x"]},
			{"id":"y","title":"bad","url":"ftp://example.org/","highlights":["y"]}],
			"costDollars":{"total":0.005}}`)
		p, err := providers.NewExa(srv.URL+"/search", exaKey)
		Expect(err).NotTo(HaveOccurred())
		before := time.Now().UTC()
		res, err := p.Search(context.Background(), q)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]search.Result{
			{Title: "LocalAI", URL: "https://localai.io/", Snippet: "The free, open source alternative. … Runs on CPU."},
			{Title: "No highlights", URL: "https://example.org/a", Snippet: ""},
		}))
		Expect(got.method).To(Equal(http.MethodPost))
		Expect(got.path).To(Equal("/search"))
		Expect(got.header.Get("x-api-key")).To(Equal(exaKey))
		Expect(got.header.Get("x-exa-integration")).To(Equal("localai"))
		Expect(got.header.Get("Authorization")).To(BeEmpty())
		Expect(got.body).To(HaveKeyWithValue("query", "local ai"))
		Expect(got.body).To(HaveKeyWithValue("type", "auto"))
		Expect(got.body).To(HaveKeyWithValue("numResults", BeNumerically("==", 3)))
		Expect(got.body).To(HaveKeyWithValue("contents", map[string]any{"highlights": true}))
		Expect(got.body).To(HaveKeyWithValue("includeDomains", []any{"github.com"}))
		Expect(got.body).To(HaveLen(6))
		from, err := time.Parse(time.RFC3339, got.body["startPublishedDate"].(string))
		Expect(err).NotTo(HaveOccurred())
		Expect(from).To(BeTemporally("~", before.AddDate(0, 0, -7), time.Minute))
		Expect(p.Name()).To(Equal("exa"))
	})

	It("leaves out the site and the freshness that the search does not set, and reads an empty answer", func() {
		srv, got := fake(200, `{"requestId":"r2","results":[]}`)
		p, err := providers.NewExa(srv.URL+"/search", exaKey)
		Expect(err).NotTo(HaveOccurred())
		res, err := p.Search(context.Background(), search.Query{Text: "local ai", MaxResults: 5})
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(BeEmpty())
		Expect(got.body).To(HaveKeyWithValue("numResults", BeNumerically("==", 5)))
		Expect(got.body).NotTo(HaveKey("startPublishedDate"))
		Expect(got.body).NotTo(HaveKey("includeDomains"))
	})

	DescribeTable("starts the publication window a fixed number of days back",
		func(freshness string, days int) {
			srv, got := fake(200, `{"requestId":"r3","results":[]}`)
			p, err := providers.NewExa(srv.URL+"/search", exaKey)
			Expect(err).NotTo(HaveOccurred())
			before := time.Now().UTC()
			_, err = p.Search(context.Background(), search.Query{Text: "local ai", MaxResults: 5, Freshness: freshness})
			Expect(err).NotTo(HaveOccurred())
			from, err := time.Parse(time.RFC3339, got.body["startPublishedDate"].(string))
			Expect(err).NotTo(HaveOccurred())
			Expect(from).To(BeTemporally("~", before.Add(-time.Duration(days)*24*time.Hour), time.Minute))
		},
		Entry("a day", "day", 1),
		Entry("a week", "week", 7),
		Entry("a month, as 30 days on any date", "month", 30),
		Entry("a year", "year", 365),
	)

	DescribeTable("says what went wrong without the key or the body",
		func(status int, body, want string) {
			srv, _ := fake(status, body)
			p, err := providers.NewExa(srv.URL+"/search", exaKey)
			Expect(err).NotTo(HaveOccurred())
			_, err = p.Search(context.Background(), q)
			Expect(errors.Is(err, search.ErrProvider)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring(want))
			Expect(err.Error()).NotTo(ContainSubstring(exaKey))
			Expect(err.Error()).NotTo(ContainSubstring("detail-text"))
		},
		Entry("a refused key", 401, `{"requestId":"r","error":"detail-text `+exaKey+`","tag":"INVALID_API_KEY"}`, "Exa refused the key (401)"),
		Entry("no credits left", 402, `{"requestId":"r","error":"detail-text","tag":"NO_MORE_CREDITS"}`, "Exa answered 402"),
		Entry("a refused request", 400, `{"requestId":"r","error":"detail-text","tag":"INVALID_REQUEST_BODY"}`, "Exa answered 400"),
		Entry("too many requests", 429, `{"requestId":"r","error":"detail-text"}`, "Exa says the key reached its limit (429)"),
		Entry("a server error", 503, `{"requestId":"r","error":"detail-text"}`, "Exa answered 503"),
	)
})

var _ = Describe("the keyed providers", func() {
	build := map[string]func(endpoint string) (search.Provider, error){
		"brave":  func(e string) (search.Provider, error) { return providers.NewBrave(e, key) },
		"tavily": func(e string) (search.Provider, error) { return providers.NewTavily(e, key) },
		"google": func(e string) (search.Provider, error) { return providers.NewGoogle(e, key, "cx1") },
		"keenable": func(e string) (search.Provider, error) {
			return providers.NewKeenable(e, key)
		},
		"sofya":     func(e string) (search.Provider, error) { return providers.NewSofya(e, key) },
		"serpapi":   func(e string) (search.Provider, error) { return providers.NewSerpAPI(e, key, "") },
		"searchapi": func(e string) (search.Provider, error) { return providers.NewSearchAPI(e, key) },
		"exa":       func(e string) (search.Provider, error) { return providers.NewExa(e, key) },
	}

	It("refuse a missing or malformed key", func() {
		for _, k := range []string{"", "short", "has space 12345", strings.Repeat("a", 257)} {
			_, err := providers.NewBrave(providers.BraveEndpoint, k)
			Expect(err).To(MatchError(providers.ErrNoKey), k)
			_, err = providers.NewTavily(providers.TavilyEndpoint, k)
			Expect(err).To(MatchError(providers.ErrNoKey), k)
			_, err = providers.NewGoogle(providers.GoogleEndpoint, k, "cx1")
			Expect(err).To(MatchError(providers.ErrNoKey), k)
			_, err = providers.NewSofya(providers.SofyaEndpoint, k)
			Expect(err).To(MatchError(providers.ErrNoKey), k)
			_, err = providers.NewSerpAPI(providers.SerpAPIEndpoint, k, "")
			Expect(err).To(MatchError(providers.ErrNoKey), k)
			_, err = providers.NewSearchAPI(providers.SearchAPIEndpoint, k)
			Expect(err).To(MatchError(providers.ErrNoKey), k)
			_, err = providers.NewExa(providers.ExaEndpoint, k)
			Expect(err).To(MatchError(providers.ErrNoKey), k)
		}
	})

	DescribeTable("say what went wrong without the key, the URL or the body",
		func(status int, want string) {
			for name, mk := range build {
				srv, _ := fake(status, `{"error":"bad key `+key+`"}`)
				p, err := mk(srv.URL + "/x")
				Expect(err).NotTo(HaveOccurred())
				_, err = p.Search(context.Background(), q)
				Expect(errors.Is(err, search.ErrProvider)).To(BeTrue(), name)
				Expect(err.Error()).To(ContainSubstring(want), name)
				Expect(err.Error()).NotTo(ContainSubstring(key), name)
				Expect(err.Error()).NotTo(ContainSubstring(srv.URL), name)
			}
		},
		Entry("a refused key", 401, "refused the key (401)"),
		Entry("a forbidden key", 403, "refused the key (403)"),
		Entry("a spent key", 429, "reached its limit (429)"),
		Entry("a server error", 500, "answered 500"),
	)

	It("read an answer that is not JSON as a provider that does not work", func() {
		for name, mk := range build {
			srv, _ := fake(200, `<html>`)
			p, _ := mk(srv.URL + "/x")
			_, err := p.Search(context.Background(), q)
			Expect(errors.Is(err, search.ErrProvider)).To(BeTrue(), name)
		}
	})

	It("follow no redirect, so the key goes to no other host", func() {
		hit := false
		other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
		DeferCleanup(other.Close)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// A redirect can also reflect the credential from the original URL.
			http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
		}))
		DeferCleanup(srv.Close)
		for name, mk := range build {
			p, _ := mk(srv.URL + "/x")
			_, err := p.Search(context.Background(), q)
			Expect(errors.Is(err, search.ErrProvider)).To(BeTrue(), name)
		}
		Expect(hit).To(BeFalse())
	})

	It("report an unreachable provider without its URL, and a slow one as a timeout", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		addr := srv.URL
		srv.Close()
		p, _ := providers.NewBrave(addr+"/x", key)
		_, err := p.Search(context.Background(), q)
		Expect(errors.Is(err, search.ErrProvider)).To(BeTrue())
		Expect(err.Error()).NotTo(ContainSubstring(addr))

		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
			}
		}))
		DeferCleanup(slow.Close)
		p, _ = providers.NewTavily(slow.URL+"/x", key)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err = p.Search(ctx, q)
		Expect(err).To(MatchError(search.ErrTimeout))
	})

	It("list the keyed ones", func() {
		Expect(providers.Keyed("brave")).To(BeTrue())
		Expect(providers.Keyed("keenable")).To(BeTrue())
		Expect(providers.Keyed("sofya")).To(BeTrue())
		Expect(providers.Keyed("duckduckgo")).To(BeFalse())
		Expect(providers.ValidEngineID("a b")).To(BeFalse())
	})
})
