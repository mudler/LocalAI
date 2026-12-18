// SPDX-License-Identifier: MIT
package tools

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

type searchIssuesArgs struct {
	Instance string `json:"instance"`
	Repo     string `json:"repo"`
	Query    string `json:"query"`
	State    string `json:"state"`
	Kind     string `json:"kind"`
	Labels   string `json:"labels"`
	Page     int    `json:"page"`
	PerPage  int    `json:"perPage"`
}

// searchIssues lists and searches the issues and pull requests of a repository.
// Without query it lists them, newest first.
func (c call) searchIssues(raw map[string]json.RawMessage) (any, error) {
	var a searchIssuesArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.instance(a.Instance); err != nil {
		return nil, err
	}
	if err := checkRepo(a.Repo); err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Query) != "" {
		if err := checkQuery(a.Query); err != nil {
			return nil, err
		}
	}
	switch a.State {
	case "":
		a.State = "open"
	case "open", "closed", "all":
	default:
		return nil, bad("state is open closed or all")
	}
	switch a.Kind {
	case "":
		a.Kind = "issue"
	case "issue", "pr", "all":
	default:
		return nil, bad("kind is issue pr or all")
	}
	if len(a.Labels) > 200 || strings.ContainsFunc(a.Labels, unicode.IsControl) {
		return nil, bad("labels is not valid")
	}
	page, per := pageOr(a.Page, 1), perPageOr(a.PerPage, 30)
	q := url.Values{"state": {a.State}, "page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(per)}}
	switch a.Kind {
	case "issue":
		q.Set("type", "issues")
	case "pr":
		q.Set("type", "pulls")
	}
	if s := strings.TrimSpace(a.Query); s != "" {
		q.Set("q", s)
	}
	if a.Labels != "" {
		q.Set("labels", a.Labels)
	}
	var list []struct {
		Number      int         `json:"number"`
		Title       string      `json:"title"`
		State       string      `json:"state"`
		User        person      `json:"user"`
		Labels      []labelJSON `json:"labels"`
		Comments    int         `json:"comments"`
		CreatedAt   string      `json:"created_at"`
		UpdatedAt   string      `json:"updated_at"`
		HTMLURL     string      `json:"html_url"`
		PullRequest *struct{}   `json:"pull_request"`
	}
	resp, err := c.get(repoPath(a.Repo)+"/issues", q, &list)
	if err != nil {
		return nil, err
	}
	type item struct {
		Number   int      `json:"number"`
		Title    string   `json:"title"`
		State    string   `json:"state"`
		Author   string   `json:"author"`
		Labels   []string `json:"labels"`
		Comments int      `json:"comments"`
		Created  string   `json:"created"`
		Updated  string   `json:"updated"`
		URL      string   `json:"url"`
		IsPR     bool     `json:"isPullRequest"`
		TitleCut bool     `json:"titleCut,omitempty"`
	}
	items := make([]item, 0, len(list))
	for _, i := range list {
		title, omitted := cut(i.Title, 300)
		items = append(items, item{i.Number, title, i.State, i.User.Login, names(i.Labels), i.Comments, i.CreatedAt, i.UpdatedAt, i.HTMLURL, i.PullRequest != nil, omitted > 0})
	}
	res := map[string]any{"repo": a.Repo, "state": a.State, "kind": a.Kind, "page": page, "items": items}
	if t := resp.Total(); t >= 0 {
		res["total"] = t
	}
	if resp.NextPage() || resp.Total() > page*per {
		res["next"] = page + 1
	}
	return res, nil
}

type getIssueArgs struct {
	Instance     string `json:"instance"`
	Repo         string `json:"repo"`
	Number       int    `json:"number"`
	CommentsPage int    `json:"commentsPage"`
}

const commentsPerPage = 20

type commentOut struct {
	Author    string `json:"author"`
	Created   string `json:"created"`
	Body      string `json:"body"`
	Truncated bool   `json:"truncated,omitempty"`
	Omitted   int    `json:"omittedBytes,omitempty"`
}

// budget hands out the bytes of user text a result may carry.
type budget struct{ left int }

func (b *budget) text(s string, max int) (string, int) {
	max = min(max, b.left)
	out, omitted := cut(s, max)
	b.left -= len(out)
	return out, omitted
}

func (c call) getIssue(raw map[string]json.RawMessage) (any, error) {
	var a getIssueArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.instance(a.Instance); err != nil {
		return nil, err
	}
	if err := checkRepo(a.Repo); err != nil {
		return nil, err
	}
	if a.Number < 1 {
		return nil, bad("number is required")
	}
	var is struct {
		Number      int         `json:"number"`
		Title       string      `json:"title"`
		Body        string      `json:"body"`
		State       string      `json:"state"`
		User        person      `json:"user"`
		Labels      []labelJSON `json:"labels"`
		Comments    int         `json:"comments"`
		CreatedAt   string      `json:"created_at"`
		UpdatedAt   string      `json:"updated_at"`
		HTMLURL     string      `json:"html_url"`
		PullRequest *struct{}   `json:"pull_request"`
	}
	n := strconv.Itoa(a.Number)
	if _, err := c.get(repoPath(a.Repo)+"/issues/"+n, nil, &is); err != nil {
		return nil, err
	}
	cp := pageOr(a.CommentsPage, 1)
	var cs []struct {
		User      person `json:"user"`
		Body      string `json:"body"`
		CreatedAt string `json:"created_at"`
	}
	resp, err := c.get(repoPath(a.Repo)+"/issues/"+n+"/comments", url.Values{"page": {strconv.Itoa(cp)}, "limit": {strconv.Itoa(commentsPerPage)}}, &cs)
	if err != nil {
		return nil, err
	}
	b := &budget{left: MaxTextBudget}
	body, omitted := b.text(is.Body, MaxIssueBody)
	comments := make([]commentOut, 0, len(cs))
	for _, cm := range cs {
		t, o := b.text(cm.Body, MaxCommentBody)
		comments = append(comments, commentOut{cm.User.Login, cm.CreatedAt, t, o > 0, o})
	}
	res := map[string]any{"repo": a.Repo, "number": is.Number, "title": is.Title, "state": is.State, "author": is.User.Login,
		"labels": names(is.Labels), "created": is.CreatedAt, "updated": is.UpdatedAt, "url": is.HTMLURL, "isPullRequest": is.PullRequest != nil,
		"body": body, "commentCount": is.Comments, "commentsPage": cp, "comments": comments}
	if omitted > 0 {
		res["bodyTruncated"], res["bodyOmittedBytes"] = true, omitted
	}
	if resp.NextPage() || is.Comments > cp*commentsPerPage {
		res["nextCommentsPage"] = cp + 1
	}
	return res, nil
}

type prArgs struct {
	Instance string `json:"instance"`
	Repo     string `json:"repo"`
	Number   int    `json:"number"`
	File     string `json:"file"`
	Page     int    `json:"page"`
	PerPage  int    `json:"perPage"`
}

func (c call) prArgs(raw map[string]json.RawMessage) (prArgs, error) {
	var a prArgs
	if err := decodeArgs(raw, &a); err != nil {
		return a, err
	}
	if err := c.instance(a.Instance); err != nil {
		return a, err
	}
	if err := checkRepo(a.Repo); err != nil {
		return a, err
	}
	if a.Number < 1 {
		return a, bad("number is required")
	}
	return a, nil
}

func (c call) getPR(raw map[string]json.RawMessage) (any, error) {
	a, err := c.prArgs(raw)
	if err != nil {
		return nil, err
	}
	var p struct {
		Title        string `json:"title"`
		Body         string `json:"body"`
		State        string `json:"state"`
		Merged       bool   `json:"merged"`
		Mergeable    bool   `json:"mergeable"`
		Draft        bool   `json:"draft"`
		User         person `json:"user"`
		HTMLURL      string `json:"html_url"`
		Additions    int    `json:"additions"`
		Deletions    int    `json:"deletions"`
		ChangedFiles int    `json:"changed_files"`
		Head         struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	n := strconv.Itoa(a.Number)
	if _, err := c.get(repoPath(a.Repo)+"/pulls/"+n, nil, &p); err != nil {
		return nil, err
	}
	var rv []struct {
		User  person `json:"user"`
		State string `json:"state"`
	}
	// Reviews are a courtesy: a token that cannot list them still reads the PR.
	_, _ = c.get(repoPath(a.Repo)+"/pulls/"+n+"/reviews", url.Values{"limit": {"30"}}, &rv)
	type review struct {
		Author string `json:"author"`
		State  string `json:"state"`
	}
	reviews := make([]review, 0, len(rv))
	for _, r := range rv {
		reviews = append(reviews, review{r.User.Login, r.State})
	}
	b := &budget{left: MaxIssueBody}
	body, omitted := b.text(p.Body, MaxIssueBody)
	res := map[string]any{"repo": a.Repo, "number": a.Number, "title": p.Title, "state": p.State, "merged": p.Merged, "draft": p.Draft,
		"author": p.User.Login, "head": p.Head.Ref, "headSha": p.Head.SHA, "base": p.Base.Ref, "url": p.HTMLURL,
		"additions": p.Additions, "deletions": p.Deletions, "changedFiles": p.ChangedFiles, "body": body, "reviews": reviews}
	if omitted > 0 {
		res["bodyTruncated"], res["bodyOmittedBytes"] = true, omitted
	}
	return res, nil
}

// getPRDiff reads the unified diff of the pull request and splits it by file.
func (c call) getPRDiff(raw map[string]json.RawMessage) (any, error) {
	a, err := c.prArgs(raw)
	if err != nil {
		return nil, err
	}
	if a.File != "" {
		if err := checkPath(a.File, false); err != nil {
			return nil, err
		}
	}
	resp, err := c.r.API.Get(c.ctx, c.base, c.token, repoPath(a.Repo)+"/pulls/"+strconv.Itoa(a.Number)+".diff", nil, "text/plain")
	if err != nil {
		return nil, err
	}
	files := splitDiff(string(resp.Body))
	if a.File != "" {
		for _, f := range files {
			if f.Path == a.File {
				patch, omitted := cut(f.Patch, MaxPatchBytes)
				res := map[string]any{"repo": a.Repo, "number": a.Number, "file": f.Path, "additions": f.Additions, "deletions": f.Deletions, "patch": patch}
				if omitted > 0 {
					res["truncated"], res["omittedBytes"] = true, omitted
				}
				return res, nil
			}
		}
		return nil, bad("file is not in this pull request")
	}
	page, per := pageOr(a.Page, 1), perPageOr(a.PerPage, 100)
	start := min((page-1)*per, len(files))
	end := min(start+per, len(files))
	type entry struct {
		Path      string `json:"path"`
		Additions int    `json:"additions"`
		Deletions int    `json:"deletions"`
	}
	list := make([]entry, 0, end-start)
	for _, f := range files[start:end] {
		list = append(list, entry{f.Path, f.Additions, f.Deletions})
	}
	res := map[string]any{"repo": a.Repo, "number": a.Number, "total": len(files), "page": page, "files": list}
	if end < len(files) {
		res["next"] = page + 1
	}
	return res, nil
}

type diffFile struct {
	Path                 string
	Patch                string
	Additions, Deletions int
}

// splitDiff cuts a unified git diff at its "diff --git" lines.
func splitDiff(d string) []diffFile {
	var files []diffFile
	var cur *diffFile
	var sb strings.Builder
	flush := func() {
		if cur != nil {
			cur.Patch = sb.String()
			files = append(files, *cur)
		}
		sb.Reset()
	}
	for _, ln := range strings.SplitAfter(d, "\n") {
		if strings.HasPrefix(ln, "diff --git ") {
			flush()
			// "diff --git a/old b/new": the new path follows " b/".
			p := ln
			if i := strings.LastIndex(ln, " b/"); i >= 0 {
				p = strings.TrimSpace(ln[i+3:])
			}
			cur = &diffFile{Path: p}
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"):
			cur.Additions++
		case strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
			cur.Deletions++
		}
		sb.WriteString(ln)
	}
	flush()
	return files
}
