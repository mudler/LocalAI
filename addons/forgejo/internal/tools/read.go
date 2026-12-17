// SPDX-License-Identifier: MIT
package tools

import (
	"bytes"
	"encoding/json"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

type person struct {
	Login string `json:"login"`
}

type labelJSON struct {
	Name string `json:"name"`
}

func names(ls []labelJSON) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Name)
	}
	return out
}

// repoPath is /repos/owner/name, with each part escaped.
func repoPath(repo string) string {
	o, n, _ := strings.Cut(repo, "/")
	return "/repos/" + url.PathEscape(o) + "/" + url.PathEscape(n)
}

func escPath(p string) string {
	segs := strings.Split(strings.TrimSuffix(p, "/"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func (c call) refQuery(ref string) url.Values {
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	return q
}

// ---- check, list-repos ----

type repoArg struct {
	Instance string `json:"instance"`
	Repo     string `json:"repo"`
}

// check tells the settings page who the token is and, with repo, what it
// reaches there.
func (c call) check(raw map[string]json.RawMessage) (any, error) {
	var a repoArg
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.instance(a.Instance); err != nil {
		return nil, err
	}
	var me struct {
		Login string `json:"login"`
	}
	if _, err := c.get("/user", nil, &me); err != nil {
		return nil, err
	}
	out := map[string]any{"login": me.Login, "instance": string(c.base)}
	if a.Repo != "" {
		if err := checkRepo(a.Repo); err != nil {
			return nil, err
		}
		var r struct {
			FullName    string `json:"full_name"`
			Permissions struct {
				Admin bool `json:"admin"`
				Push  bool `json:"push"`
				Pull  bool `json:"pull"`
			} `json:"permissions"`
		}
		if _, err := c.get(repoPath(a.Repo), nil, &r); err != nil {
			return nil, err
		}
		out["repo"] = r.FullName
		out["canRead"], out["canWrite"], out["admin"] = r.Permissions.Pull, r.Permissions.Push, r.Permissions.Admin
	}
	return out, nil
}

type listReposArgs struct {
	Instance string `json:"instance"`
	Page     int    `json:"page"`
	PerPage  int    `json:"perPage"`
}

func (c call) listRepos(raw map[string]json.RawMessage) (any, error) {
	var a listReposArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.instance(a.Instance); err != nil {
		return nil, err
	}
	page, per := pageOr(a.Page, 1), perPageOr(a.PerPage, 30)
	q := url.Values{"page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(per)}}
	var list []struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Private       bool   `json:"private"`
		Archived      bool   `json:"archived"`
		HTMLURL       string `json:"html_url"`
		Permissions   struct {
			Push bool `json:"push"`
		} `json:"permissions"`
	}
	resp, err := c.get("/user/repos", q, &list)
	if err != nil {
		return nil, err
	}
	type item struct {
		FullName      string `json:"fullName"`
		DefaultBranch string `json:"defaultBranch"`
		Private       bool   `json:"private"`
		Archived      bool   `json:"archived"`
		CanWrite      bool   `json:"canWrite"`
		URL           string `json:"url"`
	}
	items := make([]item, 0, len(list))
	for _, r := range list {
		if checkRepo(r.FullName) != nil {
			continue
		}
		items = append(items, item{r.FullName, r.DefaultBranch, r.Private, r.Archived, r.Permissions.Push, r.HTMLURL})
	}
	res := map[string]any{"page": page, "items": items}
	if resp.NextPage() || (resp.Total() > page*per) {
		res["next"] = page + 1
	}
	return res, nil
}

// ---- files ----

type readArgs struct {
	Instance string `json:"instance"`
	Repo     string `json:"repo"`
	Path     string `json:"path"`
	Ref      string `json:"ref"`
	Offset   int64  `json:"offset"`
}

func (c call) readFile(raw map[string]json.RawMessage) (any, error) {
	var a readArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.instance(a.Instance); err != nil {
		return nil, err
	}
	if err := checkRepo(a.Repo); err != nil {
		return nil, err
	}
	if err := checkPath(a.Path, false); err != nil {
		return nil, err
	}
	if err := checkRef(a.Ref); err != nil {
		return nil, err
	}
	if a.Offset < 0 {
		return nil, bad("offset is not valid")
	}
	// raw returns the bytes as stored; contents would carry them in base64.
	resp, err := c.r.API.Get(c.ctx, c.base, c.token, repoPath(a.Repo)+"/raw/"+escPath(a.Path), c.refQuery(a.Ref), "*/*")
	if err != nil {
		return nil, err
	}
	data := resp.Body
	total := int64(len(data))
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 || !utf8.Valid(data) {
		return map[string]any{"repo": a.Repo, "path": a.Path, "binary": true, "size": total}, nil
	}
	if a.Offset > total {
		return nil, bad("offset is past the end of the file")
	}
	rest := data[a.Offset:]
	text, omitted := cut(string(rest), MaxFileBytes)
	res := map[string]any{"repo": a.Repo, "path": a.Path, "size": total, "offset": a.Offset, "content": text}
	if a.Ref != "" {
		res["ref"] = a.Ref
	}
	if omitted > 0 {
		res["truncated"], res["omittedBytes"] = true, omitted
		res["nextOffset"] = a.Offset + int64(len(text))
	}
	return res, nil
}

type treeArgs struct {
	Instance  string `json:"instance"`
	Repo      string `json:"repo"`
	Path      string `json:"path"`
	Ref       string `json:"ref"`
	Recursive bool   `json:"recursive"`
	Cursor    int    `json:"cursor"`
	Limit     int    `json:"limit"`
}

type treeEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size,omitempty"`
}

// defaultBranch asks for the default branch of the repository.
func (c call) defaultBranch(repo string) (string, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if _, err := c.get(repoPath(repo), nil, &r); err != nil {
		return "", err
	}
	if r.DefaultBranch == "" {
		return "", bad("the repository has no default branch")
	}
	return r.DefaultBranch, nil
}

// tree lists the whole tree of ref, page after page, up to maxEntries.
func (c call) tree(repo, ref string, maxEntries int) (entries []treeEntry, truncated bool, err error) {
	if ref == "" {
		if ref, err = c.defaultBranch(repo); err != nil {
			return nil, false, err
		}
	}
	for page := 1; page <= 20; page++ {
		var out struct {
			Tree []struct {
				Path string `json:"path"`
				Type string `json:"type"`
				Size int64  `json:"size"`
			} `json:"tree"`
			Truncated bool `json:"truncated"`
		}
		q := url.Values{"recursive": {"true"}, "per_page": {"1000"}, "page": {strconv.Itoa(page)}}
		if _, err = c.get(repoPath(repo)+"/git/trees/"+url.PathEscape(ref), q, &out); err != nil {
			return nil, false, err
		}
		for _, t := range out.Tree {
			if len(entries) >= maxEntries {
				return entries, true, nil
			}
			entries = append(entries, treeEntry{t.Path, map[string]string{"blob": "file", "tree": "dir", "commit": "submodule"}[t.Type], t.Size})
		}
		if !out.Truncated || len(out.Tree) == 0 {
			return entries, false, nil
		}
	}
	return entries, true, nil
}

func (c call) listTree(raw map[string]json.RawMessage) (any, error) {
	var a treeArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.instance(a.Instance); err != nil {
		return nil, err
	}
	if err := checkRepo(a.Repo); err != nil {
		return nil, err
	}
	if err := checkPath(a.Path, true); err != nil {
		return nil, err
	}
	if err := checkRef(a.Ref); err != nil {
		return nil, err
	}
	if a.Cursor < 0 {
		return nil, bad("cursor is not valid")
	}
	limit := perPageOr(a.Limit, MaxEntries)
	all, truncated, err := c.tree(a.Repo, a.Ref, 50000)
	if err != nil {
		return nil, err
	}
	prefix := ""
	if a.Path != "" {
		prefix = strings.TrimSuffix(a.Path, "/") + "/"
	}
	var match []treeEntry
	for _, e := range all {
		if !strings.HasPrefix(e.Path, prefix) {
			continue
		}
		rel := strings.TrimPrefix(e.Path, prefix)
		if rel == "" || (!a.Recursive && strings.Contains(rel, "/")) {
			continue
		}
		match = append(match, e)
	}
	sort.SliceStable(match, func(i, j int) bool { return match[i].Path < match[j].Path })
	if a.Cursor > len(match) {
		a.Cursor = len(match)
	}
	end := min(a.Cursor+limit, len(match))
	res := map[string]any{"repo": a.Repo, "path": a.Path, "total": len(match), "entries": match[a.Cursor:end]}
	if end < len(match) {
		res["next"] = end
	}
	if truncated {
		res["note"] = "the tree of this repository is larger than what the add-on lists; the list is cut"
	}
	return res, nil
}

// ---- search-code ----
//
// Forgejo has no code search endpoint in its stable REST API, so the add-on
// scans a bounded set of files itself: it lists the tree, fetches the text
// files that are not too large, and matches the query as a case-insensitive
// substring. The scan is cut at scanMaxFiles files, and the result says so.

const (
	scanMaxFiles    = 300
	scanMaxFileSize = 256 << 10
	scanWorkers     = 8
	maxHitLines     = 3
)

var skipExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".pdf": true, ".zip": true,
	".gz": true, ".tgz": true, ".xz": true, ".bz2": true, ".7z": true, ".jar": true, ".so": true, ".dll": true, ".exe": true, ".bin": true,
	".woff": true, ".woff2": true, ".ttf": true, ".mp3": true, ".mp4": true, ".mov": true, ".wasm": true, ".pyc": true, ".lock": true}

type searchArgs struct {
	Instance string `json:"instance"`
	Repo     string `json:"repo"`
	Query    string `json:"query"`
	Path     string `json:"path"`
	Ref      string `json:"ref"`
	Limit    int    `json:"limit"`
}

type codeHit struct {
	Path    string   `json:"path"`
	Matches []string `json:"matches"`
}

func (c call) searchCode(raw map[string]json.RawMessage) (any, error) {
	var a searchArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.instance(a.Instance); err != nil {
		return nil, err
	}
	if err := checkRepo(a.Repo); err != nil {
		return nil, err
	}
	if err := checkQuery(a.Query); err != nil {
		return nil, err
	}
	if err := checkPath(a.Path, true); err != nil {
		return nil, err
	}
	if err := checkRef(a.Ref); err != nil {
		return nil, err
	}
	limit := perPageOr(a.Limit, 30)
	needle := strings.ToLower(strings.TrimSpace(a.Query))
	entries, treeCut, err := c.tree(a.Repo, a.Ref, 50000)
	if err != nil {
		return nil, err
	}
	prefix := ""
	if a.Path != "" {
		prefix = strings.TrimSuffix(a.Path, "/") + "/"
	}
	var files []string
	for _, e := range entries {
		if e.Type != "file" || e.Size > scanMaxFileSize || skipExt[strings.ToLower(path.Ext(e.Path))] {
			continue
		}
		if prefix != "" && !strings.HasPrefix(e.Path, prefix) && e.Path != strings.TrimSuffix(prefix, "/") {
			continue
		}
		files = append(files, e.Path)
	}
	sort.Strings(files)
	scanCut := len(files) > scanMaxFiles
	if scanCut {
		files = files[:scanMaxFiles]
	}
	var (
		mu       sync.Mutex
		hits     []codeHit
		firstErr error
		wg       sync.WaitGroup
		sem      = make(chan struct{}, scanWorkers)
	)
	for _, f := range files {
		sem <- struct{}{}
		wg.Add(1)
		go func(f string) {
			defer func() { <-sem; wg.Done() }()
			resp, err := c.r.API.Get(c.ctx, c.base, c.token, repoPath(a.Repo)+"/raw/"+escPath(f), c.refQuery(a.Ref), "*/*")
			if err != nil {
				mu.Lock()
				if firstErr == nil && c.ctx.Err() != nil {
					firstErr = c.ctx.Err()
				}
				mu.Unlock()
				return
			}
			if bytes.IndexByte(resp.Body[:min(len(resp.Body), 8000)], 0) >= 0 || !utf8.Valid(resp.Body) {
				return
			}
			var lines []string
			for i, ln := range strings.Split(string(resp.Body), "\n") {
				if strings.Contains(strings.ToLower(ln), needle) {
					text, _ := cut(strings.TrimSpace(ln), 200)
					lines = append(lines, strconv.Itoa(i+1)+": "+text)
					if len(lines) == maxHitLines {
						break
					}
				}
			}
			if len(lines) > 0 {
				mu.Lock()
				hits = append(hits, codeHit{f, lines})
				mu.Unlock()
			}
		}(f)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Path < hits[j].Path })
	res := map[string]any{"repo": a.Repo, "query": a.Query, "scannedFiles": len(files), "total": len(hits)}
	if len(hits) > limit {
		hits = hits[:limit]
		res["note"] = "more files match: narrow the query or the path"
	}
	if hits == nil {
		hits = []codeHit{}
	}
	res["results"] = hits
	if scanCut || treeCut {
		res["scanLimited"] = "Forgejo has no code search API: the add-on scans the text files of the repository and stopped at " + strconv.Itoa(scanMaxFiles) + " files. Give a path to search the rest."
	}
	return res, nil
}
