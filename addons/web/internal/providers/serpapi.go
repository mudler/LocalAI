// SPDX-License-Identifier: MIT
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"

	"github.com/mudler/LocalAI/pkg/web/search"
)

const SerpAPIEndpoint = "https://serpapi.com/search"

var serpAPIEngineShape = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// ValidSerpAPIEngine reports whether engine is a SerpApi engine name or blank
// to use the default. SerpApi decides which names it supports.
func ValidSerpAPIEngine(engine string) bool {
	return engine == "" || serpAPIEngineShape.MatchString(engine)
}

type serpAPI struct {
	keyed
	key, engine string
}

// NewSerpAPI returns the SerpApi provider. A blank engine uses Google.
func NewSerpAPI(endpoint, key, engine string) (search.Provider, error) {
	if !ValidKey(key) {
		return nil, ErrNoKey
	}
	if !ValidSerpAPIEngine(engine) {
		return nil, errors.New("the SerpApi engine name is not valid")
	}
	if engine == "" {
		engine = "google"
	}
	k, err := newKeyed(SerpAPI, "SerpApi", endpoint)
	if err != nil {
		return nil, err
	}
	return &serpAPI{keyed: k, key: key, engine: engine}, nil
}

var serpAPIFreshness = map[string]string{"day": "d", "week": "w", "month": "m", "year": "y"}
var serpAPINewsFreshness = map[string]string{"day": "1d", "week": "7d", "month": "30d", "year": "1y"}

type serpAPIResult struct {
	Title   string          `json:"title"`
	Link    string          `json:"link"`
	Snippet string          `json:"snippet"`
	Stories []serpAPIResult `json:"stories"`
}

func (s *serpAPI) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	u := *s.endpoint
	v := u.Query()
	v.Set("api_key", s.key)
	v.Set("source", "localai")
	v.Set("engine", s.engine)
	query := q.Text
	if q.Site != "" {
		query += " site:" + q.Site
	}
	switch s.engine {
	case "google":
		v.Set("safe", "active")
		if f := serpAPIFreshness[q.Freshness]; f != "" {
			v.Set("tbs", "qdr:"+f)
		}
	case "google_news":
		if f := serpAPINewsFreshness[q.Freshness]; f != "" {
			query += " when:" + f
		}
	case "search_index":
		if q.MaxResults > 0 {
			v.Set("num", strconv.Itoa(q.MaxResults))
		}
	}
	v.Set("q", query)
	u.RawQuery = v.Encode()
	req, err := newRequest(ctx, http.MethodGet, &u, nil)
	if err != nil {
		return nil, err
	}
	body, err := s.do(req)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Metadata struct {
			Status string `json:"status"`
		} `json:"search_metadata"`
		Error   string          `json:"error"`
		Organic []serpAPIResult `json:"organic_results"`
		News    []serpAPIResult `json:"news_results"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil, s.badJSON()
	}
	if doc.Error != "" {
		// A successful search can report that there were no results in error.
		if doc.Metadata.Status == "Success" {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: SerpApi could not complete the search", search.ErrProvider)
	}
	if doc.Organic == nil && doc.News == nil {
		return nil, fmt.Errorf("%w: SerpApi did not return organic or news results", search.ErrProvider)
	}
	rows := doc.Organic
	if len(rows) == 0 && len(doc.News) > 0 {
		rows = make([]serpAPIResult, 0, len(doc.News))
		for _, item := range doc.News {
			if len(item.Stories) > 0 {
				rows = append(rows, item.Stories...)
			} else {
				rows = append(rows, item)
			}
		}
	}
	matches := results(len(rows), func(i int) (string, string, string) {
		return rows[i].Title, rows[i].Link, rows[i].Snippet
	})
	if q.MaxResults > 0 && len(matches) > q.MaxResults {
		matches = matches[:q.MaxResults]
	}
	return matches, nil
}
