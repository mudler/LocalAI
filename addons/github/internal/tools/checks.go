// SPDX-License-Identifier: MIT
package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"

	"github.com/mudler/LocalAI/addons/github/internal/ghapi"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// Limits of get-pr-checks. maxCheckPages bounds the pages of 100 read from each
// of the two sources; checkListBudget bounds the JSON of the listed entries.
const (
	maxCheckPages   = 10
	checkListBudget = 80 << 10
	maxCheckName    = 200
	maxCheckURL     = 1000
)

// The overall state, and the result of one entry.
const (
	statePass    = "pass"
	stateFail    = "fail"
	statePending = "pending"
	stateUnknown = "unknown"
)

var shaShape = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

type checksArgs struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	SHA    string `json:"sha"`
}

// checkEntry is one check run or one legacy commit status.
type checkEntry struct {
	Type       string `json:"type"`
	Name       string `json:"name"`
	State      string `json:"state"`
	Conclusion string `json:"conclusion,omitempty"`
	Result     string `json:"result"`
	URL        string `json:"url,omitempty"`
}

func newCheckEntry(kind, name, state, conclusion, result, link string) checkEntry {
	name, _ = cut(name, maxCheckName)
	// A cut address leads nowhere, so a very long one is left out.
	if len(link) > maxCheckURL {
		link = ""
	}
	return checkEntry{Type: kind, Name: name, State: state, Conclusion: conclusion, Result: result, URL: link}
}

func runResult(status, conclusion string) string {
	if status != "completed" {
		return statePending
	}
	switch conclusion {
	case "success", "neutral", "skipped":
		return statePass
	}
	return stateFail
}

func statusResult(state string) string {
	switch state {
	case "success":
		return statePass
	case "pending":
		return statePending
	}
	return stateFail
}

// pages reads the pages of one list of a commit. more reports that GitHub has
// pages past the last one read.
func (c call) pages(path string, read func(body []byte) error) (more bool, err error) {
	for page := 1; page <= maxCheckPages; page++ {
		resp, err := c.r.API.Get(c.ctx, c.token, path, url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}, "")
		if err != nil {
			return false, err
		}
		if read(resp.Body) != nil {
			return false, ghapi.ErrUnavailable
		}
		if !resp.NextPage() {
			return false, nil
		}
	}
	return true, nil
}

// getPRChecks reports the CI of one commit: the check runs and the legacy
// commit statuses. A token may be allowed only one of the two, so a refusal of
// one source is told in the result and the state is then never "pass".
func (c call) getPRChecks(raw map[string]json.RawMessage) (any, error) {
	var a checksArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.repo(a.Repo); err != nil {
		return nil, err
	}
	if (a.Number == 0) == (a.SHA == "") || a.Number < 0 {
		return nil, bad("give either number or sha")
	}
	sha := a.SHA
	if a.Number > 0 {
		var pr struct {
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		}
		if _, err := c.r.API.GetJSON(c.ctx, c.token, "/repos/"+a.Repo+"/pulls/"+strconv.Itoa(a.Number), nil, &pr); err != nil {
			return nil, err
		}
		sha = pr.Head.SHA
		if !shaShape.MatchString(sha) {
			return nil, ghapi.ErrUnavailable
		}
	} else if !shaShape.MatchString(sha) {
		return nil, bad("sha is 7 to 64 hexadecimal characters")
	}

	var entries []checkEntry
	var unavailable []string
	var refused error
	incomplete := false
	source := func(name, path string, read func([]byte) error) error {
		more, err := c.pages("/repos/"+a.Repo+"/commits/"+sha+path, read)
		if errors.Is(err, ghapi.ErrForbidden) {
			unavailable, refused = append(unavailable, name+": the token cannot read them (403)"), err
			return nil
		}
		incomplete = incomplete || more
		return err
	}
	if err := source("check runs", "/check-runs", func(body []byte) error {
		var list struct {
			Runs []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
			} `json:"check_runs"`
		}
		err := json.Unmarshal(body, &list)
		for _, r := range list.Runs {
			entries = append(entries, newCheckEntry("check_run", r.Name, r.Status, r.Conclusion, runResult(r.Status, r.Conclusion), r.HTMLURL))
		}
		return err
	}); err != nil {
		return nil, err
	}
	if err := source("commit statuses", "/status", func(body []byte) error {
		var list struct {
			Statuses []struct {
				Context   string `json:"context"`
				State     string `json:"state"`
				TargetURL string `json:"target_url"`
			} `json:"statuses"`
		}
		err := json.Unmarshal(body, &list)
		for _, s := range list.Statuses {
			entries = append(entries, newCheckEntry("status", s.Context, s.State, "", statusResult(s.State), s.TargetURL))
		}
		return err
	}); err != nil {
		return nil, err
	}
	if len(unavailable) == 2 {
		return nil, refused
	}

	counts := map[string]int{statePass: 0, stateFail: 0, statePending: 0}
	for _, e := range entries {
		counts[e.Result]++
	}
	state := statePass
	switch {
	case counts[stateFail] > 0:
		state = stateFail
	case counts[statePending] > 0:
		state = statePending
	case incomplete || len(unavailable) > 0:
		state = stateUnknown
	case len(entries) == 0:
		state = statePending
	}

	// What needs attention is listed first, so a cut list loses passes.
	rank := map[string]int{stateFail: 0, statePending: 1, statePass: 2}
	slices.SortStableFunc(entries, func(x, y checkEntry) int { return rank[x.Result] - rank[y.Result] })
	list, size := []checkEntry{}, 0
	for _, e := range entries {
		b, _ := json.Marshal(e)
		if size += len(b) + 1; size > checkListBudget || len(list) == MaxEntries {
			break
		}
		list = append(list, e)
	}

	res := map[string]any{"repo": a.Repo, "sha": sha, "state": state, "total": len(entries), "counts": counts, "checks": list}
	if a.Number > 0 {
		res["number"] = a.Number
	}
	if n := len(entries) - len(list); n > 0 {
		res["omitted"] = n
	}
	if incomplete {
		res["incomplete"] = true
	}
	if len(unavailable) > 0 {
		res["unavailable"] = unavailable
	}
	if len(entries) == 0 {
		res["note"] = "no check or commit status has reported on this commit"
	}
	return res, nil
}

// limitRefusal tells why GitHub limits the calls. The host's own answer to a
// limit carries only the wait, so the reason travels as the hint of an upstream
// refusal. The text is fixed here; nothing GitHub sent is in it.
func limitRefusal(limit *ghapi.LimitError) error {
	hint := fmt.Sprintf("GitHub refused with its %s. Wait %d s before you ask again.", limit.Reason, limit.Limit.Seconds())
	return protocol.Upstream(limit.Status, hint, bad("github is limiting calls"))
}
