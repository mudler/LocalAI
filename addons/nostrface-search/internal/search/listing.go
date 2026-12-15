// SPDX-License-Identifier: MIT

// Package search implements a model-search source backed by the NostrFace index.
package search

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

type archive struct {
	ModelID     string   `json:"modelId"`
	Title       string   `json:"title"`
	Type        string   `json:"type"`
	InfoHashHex string   `json:"infoHashHex"`
	InfoHashV2  string   `json:"infoHashV2"`
	TotalSize   int64    `json:"totalSize"`
	Formats     []string `json:"formats"`
	License     string   `json:"license"`
	Revision    string   `json:"revision"`
	Upstream    string   `json:"upstream"`
	Seeders     int64    `json:"seeders"`
}

// Row uses the model-search wire format without linking the downloader.
type Row struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	URI       string   `json:"uri"`
	Magnet    string   `json:"magnet"`
	URL       string   `json:"url"`
	SizeBytes int64    `json:"size_bytes"`
	Seeders   int64    `json:"seeders"`
	Tags      []string `json:"tags"`
	License   string   `json:"license,omitempty"`
	Revision  string   `json:"revision,omitempty"`
	Upstream  string   `json:"upstream,omitempty"`
}

var (
	v1Hash = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)
	v2Hash = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

// The index omits trackers. Supply public discovery hints instead of fetching
// a separate Nostr event for each match or trusting tracker URLs from uploaders.
func (a archive) magnet() string {
	link := "magnet:?xt=urn:btih:" + a.InfoHashHex
	if len(a.InfoHashV2) == 68 {
		a.InfoHashV2 = strings.TrimPrefix(a.InfoHashV2, "1220")
	}
	if v2Hash.MatchString(a.InfoHashV2) {
		link += "&xt=urn:btmh:1220" + a.InfoHashV2
	}
	params := url.Values{
		"dn": {a.ModelID},
		"tr": {"udp://tracker.opentrackr.org:1337/announce", "udp://open.stealth.si:80/announce"},
	}
	return link + "&" + params.Encode()
}

func parseStats(body []byte, query, format string, limit int, minSeeders int64) ([]Row, error) {
	// Decode entries separately so one malformed record cannot disable the source.
	var stats struct {
		Archives []json.RawMessage `json:"archives"`
	}
	if json.Unmarshal(body, &stats) != nil || stats.Archives == nil {
		return nil, errors.New("NostrFace returned an invalid archive index")
	}
	query = strings.ToLower(query)
	format = strings.TrimSpace(format)
	if limit == 0 {
		limit = 20
	}
	var rows []Row
	for _, raw := range stats.Archives {
		var a archive
		if json.Unmarshal(raw, &a) != nil || (a.Type != "model" && a.Type != "dataset") || strings.TrimSpace(a.ModelID) == "" ||
			!v1Hash.MatchString(a.InfoHashHex) || a.Seeders < minSeeders || a.TotalSize < 0 {
			continue
		}
		if !strings.Contains(strings.ToLower(a.ModelID), query) && !strings.Contains(strings.ToLower(a.Title), query) {
			continue
		}
		if format != "" && !strings.EqualFold(format, "any") && !slices.ContainsFunc(a.Formats, func(f string) bool { return strings.EqualFold(f, format) }) {
			continue
		}
		if a.Title == "" {
			a.Title = a.ModelID
		}
		if !strings.HasPrefix(a.Upstream, "https://huggingface.co/") {
			a.Upstream = ""
		}
		if a.Type == "dataset" {
			a.Formats = append(a.Formats, "dataset")
		}
		magnet := a.magnet()
		rows = append(rows, Row{
			ID: a.ModelID, Title: a.Title, URI: magnet, Magnet: magnet,
			URL: defaultBase + "/model/" + a.InfoHashHex, SizeBytes: a.TotalSize,
			Seeders: a.Seeders, Tags: a.Formats, License: a.License, Revision: a.Revision, Upstream: a.Upstream,
		})
		if len(rows) == limit {
			break
		}
	}
	return rows, nil
}
