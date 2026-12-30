// SPDX-License-Identifier: MIT
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/web/search"
)

// The documented endpoints. Tests pass the address of a fake.
const (
	BraveEndpoint  = "https://api.search.brave.com/res/v1/web/search"
	TavilyEndpoint = "https://api.tavily.com/search"
	GoogleEndpoint = "https://www.googleapis.com/customsearch/v1"
	// KeenableEndpoint is the search with a key; the keyless search is the
	// same address with /public appended.
	KeenableEndpoint  = "https://api.keenable.ai/v1/search"
	SofyaEndpoint     = "https://sofya.co/v1/search"
	SearchAPIEndpoint = "https://www.searchapi.io/api/v1/search"
	ExaEndpoint       = "https://api.exa.ai/search"
)

// ErrNoKey is returned by a constructor given an empty or malformed key.
var ErrNoKey = errors.New("the key is missing or not valid")

var keyShape = regexp.MustCompile(`^[\x21-\x7e]{8,256}$`)

// ValidKey reports whether key has the shape of an API key: 8 to 256
// printable ASCII characters, no space.
func ValidKey(key string) bool { return keyShape.MatchString(key) }

var cxShape = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,128}$`)

// ValidEngineID reports whether id has the shape of a Programmable Search
// Engine ID (cx).
func ValidEngineID(id string) bool { return cxShape.MatchString(id) }

// --- Brave Search -------------------------------------------------------

type brave struct {
	keyed
	key string
}

// NewBrave returns the Brave Search provider (the Web Search API). The key is
// sent in the X-Subscription-Token header.
func NewBrave(endpoint, key string) (search.Provider, error) {
	if !ValidKey(key) {
		return nil, ErrNoKey
	}
	k, err := newKeyed(Brave, "Brave Search", endpoint)
	if err != nil {
		return nil, err
	}
	return &brave{keyed: k, key: key}, nil
}

var braveFreshness = map[string]string{"day": "pd", "week": "pw", "month": "pm", "year": "py"}

func (b *brave) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	u := *b.endpoint
	v := u.Query()
	text := q.Text
	if q.Site != "" {
		text += " site:" + q.Site
	}
	v.Set("q", text)
	v.Set("count", strconv.Itoa(q.MaxResults))
	v.Set("safesearch", "moderate")
	if f := braveFreshness[q.Freshness]; f != "" {
		v.Set("freshness", f)
	}
	u.RawQuery = v.Encode()
	req, err := newRequest(ctx, http.MethodGet, &u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Subscription-Token", b.key)
	body, err := b.do(req)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, b.badJSON()
	}
	r := doc.Web.Results
	return results(len(r), func(i int) (string, string, string) { return r[i].Title, r[i].URL, r[i].Description }), nil
}

// --- Tavily ---------------------------------------------------------------

type tavily struct {
	keyed
	key string
}

// NewTavily returns the Tavily search provider. The key is sent as a bearer
// token in the Authorization header.
func NewTavily(endpoint, key string) (search.Provider, error) {
	if !ValidKey(key) {
		return nil, ErrNoKey
	}
	k, err := newKeyed(Tavily, "Tavily", endpoint)
	if err != nil {
		return nil, err
	}
	return &tavily{keyed: k, key: key}, nil
}

func (t *tavily) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	in := map[string]any{"query": q.Text, "max_results": q.MaxResults, "search_depth": "basic"}
	if q.Freshness != "" {
		in["time_range"] = q.Freshness
	}
	if q.Site != "" {
		in["include_domains"] = []string{q.Site}
	}
	raw, _ := json.Marshal(in)
	req, err := newRequest(ctx, http.MethodPost, t.endpoint, raw)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.key)
	body, err := t.do(req)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, t.badJSON()
	}
	r := doc.Results
	return results(len(r), func(i int) (string, string, string) { return r[i].Title, r[i].URL, r[i].Content }), nil
}

// --- Google Programmable Search -------------------------------------------

type google struct {
	keyed
	key, cx string
}

// NewGoogle returns the Google Programmable Search provider (the Custom
// Search JSON API) for the search engine cx. The key is sent in the
// X-Goog-Api-Key header, not in the URL.
func NewGoogle(endpoint, key, cx string) (search.Provider, error) {
	if !ValidKey(key) {
		return nil, ErrNoKey
	}
	if !ValidEngineID(cx) {
		return nil, fmt.Errorf("the search engine ID is missing or not valid")
	}
	k, err := newKeyed(Google, "Google Programmable Search", endpoint)
	if err != nil {
		return nil, err
	}
	return &google{keyed: k, key: key, cx: cx}, nil
}

var googleFreshness = map[string]string{"day": "d1", "week": "w1", "month": "m1", "year": "y1"}

func (g *google) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	u := *g.endpoint
	v := u.Query()
	v.Set("cx", g.cx)
	v.Set("q", q.Text)
	v.Set("num", strconv.Itoa(q.MaxResults))
	v.Set("safe", "active")
	if f := googleFreshness[q.Freshness]; f != "" {
		v.Set("dateRestrict", f)
	}
	if q.Site != "" {
		v.Set("siteSearch", q.Site)
		v.Set("siteSearchFilter", "i")
	}
	u.RawQuery = v.Encode()
	req, err := newRequest(ctx, http.MethodGet, &u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Goog-Api-Key", g.key)
	body, err := g.do(req)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Items []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"items"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, g.badJSON()
	}
	r := doc.Items
	return results(len(r), func(i int) (string, string, string) { return r[i].Title, r[i].Link, r[i].Snippet }), nil
}

// --- Keenable -------------------------------------------------------------

type keenable struct {
	keyed
	key string
}

// KeenableTitle names LocalAI to Keenable's keyless endpoint, which refuses a
// request without an application name.
const KeenableTitle = "LocalAI"

// NewKeenable returns the Keenable search provider. With a key, the key is
// sent in the X-API-Key header. Without one, the provider calls the keyless
// endpoint (endpoint + "/public"), limited per IP, with the X-Keenable-Title
// header. A key that is set must have the shape of a key.
func NewKeenable(endpoint, key string) (search.Provider, error) {
	if key != "" && !ValidKey(key) {
		return nil, ErrNoKey
	}
	if key == "" {
		endpoint = strings.TrimSuffix(endpoint, "/") + "/public"
	}
	k, err := newKeyed(Keenable, "Keenable", endpoint)
	if err != nil {
		return nil, err
	}
	return &keenable{keyed: k, key: key}, nil
}

// Keenable reads a relative delta as "published at most this long ago".
var keenableFreshness = map[string]string{"day": "1d", "week": "7d", "month": "1mo", "year": "1y"}

func (k *keenable) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	in := map[string]any{"query": q.Text, "max_results": q.MaxResults}
	if objective := strings.Join(strings.Fields(q.Objective), " "); objective != "" {
		in["objective"] = objective
	}
	if f := keenableFreshness[q.Freshness]; f != "" {
		in["published_after"] = f
	}
	if q.Site != "" {
		in["site"] = q.Site
	}
	raw, _ := json.Marshal(in)
	req, err := newRequest(ctx, http.MethodPost, k.endpoint, raw)
	if err != nil {
		return nil, err
	}
	if k.key != "" {
		req.Header.Set("X-API-Key", k.key)
	} else {
		req.Header.Set("X-Keenable-Title", KeenableTitle)
	}
	body, err := k.do(req)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
		} `json:"results"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, k.badJSON()
	}
	r := doc.Results
	return results(len(r), func(i int) (string, string, string) { return r[i].Title, r[i].URL, r[i].Snippet }), nil
}

// --- Sofya ----------------------------------------------------------------

type sofya struct {
	keyed
	key string
}

// NewSofya returns the Sofya search provider. The key is sent as a bearer
// token in the Authorization header.
func NewSofya(endpoint, key string) (search.Provider, error) {
	if !ValidKey(key) {
		return nil, ErrNoKey
	}
	k, err := newKeyed(Sofya, "Sofya", endpoint)
	if err != nil {
		return nil, err
	}
	return &sofya{keyed: k, key: key}, nil
}

func (s *sofya) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	// The snippets depth answers with a snippet for each result, not the page.
	in := map[string]any{"query": q.Text, "max_results": q.MaxResults, "search_depth": "snippets"}
	if q.Freshness != "" {
		in["freshness"] = q.Freshness
	}
	if q.Site != "" {
		in["include_domains"] = []string{q.Site}
	}
	raw, _ := json.Marshal(in)
	req, err := newRequest(ctx, http.MethodPost, s.endpoint, raw)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	body, err := s.do(req)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
			Content     string `json:"content"`
		} `json:"results"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, s.badJSON()
	}
	r := doc.Results
	return results(len(r), func(i int) (string, string, string) {
		snippet := r[i].Description
		if snippet == "" {
			snippet = r[i].Content
		}
		return r[i].Title, r[i].URL, snippet
	}), nil
}

// --- SearchApi ------------------------------------------------------------

type searchAPI struct {
	keyed
	key string
}

// NewSearchAPI returns the SearchApi provider, which answers with Google's
// web results. The key is sent as a bearer token in the Authorization header.
func NewSearchAPI(endpoint, key string) (search.Provider, error) {
	if !ValidKey(key) {
		return nil, ErrNoKey
	}
	k, err := newKeyed(SearchAPI, "SearchApi", endpoint)
	if err != nil {
		return nil, err
	}
	return &searchAPI{keyed: k, key: key}, nil
}

var searchAPIFreshness = map[string]string{"day": "last_day", "week": "last_week", "month": "last_month", "year": "last_year"}

// searchAPINoResults is the sentence SearchApi puts in the error field of a
// successful answer when Google found nothing. Any other error in a 200 means
// the search did not run.
const searchAPINoResults = "Google didn't return any results."

func (s *searchAPI) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	u := *s.endpoint
	v := u.Query()
	v.Set("engine", "google")
	text := q.Text
	if q.Site != "" {
		text += " site:" + q.Site
	}
	v.Set("q", text)
	v.Set("safe", "active")
	if f := searchAPIFreshness[q.Freshness]; f != "" {
		v.Set("time_period", f)
	}
	// Google takes no result count any more: a page holds up to ten results
	// and asking for fewer can return fewer than asked, so the count is
	// applied to the answer below.
	u.RawQuery = v.Encode()
	req, err := newRequest(ctx, http.MethodGet, &u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	body, err := s.do(req)
	if err != nil {
		return nil, err
	}
	// Only these fields are read. The rows also carry the favicon and a
	// thumbnail as inline base64 images, and the answer holds blocks beside
	// the organic results (videos, recipes, related questions): none of that
	// reaches the model.
	var doc struct {
		Metadata struct {
			Status string `json:"status"`
		} `json:"search_metadata"`
		Error   string `json:"error"`
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
			Domain  string `json:"domain"`
		} `json:"organic_results"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, s.badJSON()
	}
	if doc.Error != "" && doc.Error != searchAPINoResults {
		return nil, fmt.Errorf("%w: SearchApi could not run the search", search.ErrProvider)
	}
	if doc.Organic == nil && doc.Error == "" && doc.Metadata.Status != "Success" {
		return nil, s.badJSON()
	}
	r := doc.Organic
	out := results(len(r), func(i int) (string, string, string) {
		title, snippet := r[i].Title, r[i].Snippet
		if title == "" {
			title = r[i].Domain
		}
		// Some links, often among the first, are a google.com/goto redirect
		// rather than the page's address. The link stays as Google gave it;
		// the snippet names the site, which the link does not.
		if r[i].Domain != "" && isGoogleRedirect(r[i].Link) {
			snippet = strings.TrimSpace("(" + r[i].Domain + ") " + snippet)
		}
		return title, r[i].Link, snippet
	})
	if q.MaxResults > 0 && len(out) > q.MaxResults {
		out = out[:q.MaxResults]
	}
	return out, nil
}

// isGoogleRedirect reports whether link is Google's goto redirect, which
// does not name the site it leads to.
func isGoogleRedirect(link string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return false
	}
	h := u.Hostname()
	return (h == "google.com" || strings.HasSuffix(h, ".google.com")) && u.Path == "/goto"
}

// --- Exa ------------------------------------------------------------------

type exa struct {
	keyed
	key string
}

// NewExa returns the Exa search provider. The key is sent in the x-api-key
// header.
func NewExa(endpoint, key string) (search.Provider, error) {
	if !ValidKey(key) {
		return nil, ErrNoKey
	}
	k, err := newKeyed(Exa, "Exa", endpoint)
	if err != nil {
		return nil, err
	}
	return &exa{keyed: k, key: key}, nil
}

// exaFreshness is the length of the publication window of each freshness:
// Exa takes a start date, not a relative range. The windows are fixed rolling
// lengths, because a calendar month back from the 29th to the 31st normalizes
// into the current month (AddDate(0, -1, 0) on March 31 gives March 3).
var exaFreshness = map[string]time.Duration{
	"day":   24 * time.Hour,
	"week":  7 * 24 * time.Hour,
	"month": 30 * 24 * time.Hour,
	"year":  365 * 24 * time.Hour,
}

func (e *exa) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	// Highlights are the passages of each page that answer the query, so a
	// result carries a snippet and not the page.
	in := map[string]any{
		"query":      q.Text,
		"type":       "auto",
		"numResults": q.MaxResults,
		"contents":   map[string]any{"highlights": true},
	}
	if window, ok := exaFreshness[q.Freshness]; ok {
		in["startPublishedDate"] = time.Now().UTC().Add(-window).Format(time.RFC3339)
	}
	if q.Site != "" {
		in["includeDomains"] = []string{q.Site}
	}
	raw, _ := json.Marshal(in)
	req, err := newRequest(ctx, http.MethodPost, e.endpoint, raw)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", e.key)
	req.Header.Set("x-exa-integration", "localai")
	body, err := e.do(req)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Results []struct {
			Title      string   `json:"title"`
			URL        string   `json:"url"`
			Highlights []string `json:"highlights"`
		} `json:"results"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, e.badJSON()
	}
	r := doc.Results
	return results(len(r), func(i int) (string, string, string) {
		return r[i].Title, r[i].URL, strings.Join(r[i].Highlights, " … ")
	}), nil
}
