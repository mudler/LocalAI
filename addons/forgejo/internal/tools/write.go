// SPDX-License-Identifier: MIT
package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mudler/LocalAI/addons/forgejo/internal/fgapi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The write tools of the manifest. The host decides, from the write mode of
// the person's connection, whether each one is refused, stored as a proposal
// for a person to approve, or applied at once.
const (
	ToolCommentIssue = "comment-issue"
	ToolCommentPR    = "comment-pr"
	ToolCreateIssue  = "create-issue"
	ToolCreatePR     = "create-pr"
	ToolEditIssue    = "edit-issue"
	ToolAddLabels    = "add-labels"

	maxLabels            = 10
	maxLabelRunes        = 50
	maxTitleRunes        = 256
	previewBodyRunes     = 800
	previewTargetRunes   = 120
	operationMarkerStart = "<!-- localai-op:"
)

// MaxWriteBody is the most bytes of text the model may put on Forgejo in one call.
const MaxWriteBody = 16 << 10

// WriteTools lists the write tools.
func WriteTools() []string {
	return []string{ToolCommentIssue, ToolCommentPR, ToolCreateIssue, ToolCreatePR, ToolEditIssue, ToolAddLabels}
}

func isWrite(tool string) bool {
	for _, t := range WriteTools() {
		if t == tool {
			return true
		}
	}
	return false
}

type writeArgs struct {
	Instance string   `json:"instance"`
	Repo     string   `json:"repo"`
	Number   int      `json:"number"`
	Body     string   `json:"body"`
	Title    string   `json:"title"`
	Labels   []string `json:"labels"`
	State    string   `json:"state"`
	Head     string   `json:"head"`
	Base     string   `json:"base"`
}

type write struct {
	tool string
	writeArgs
}

// secretShapes are texts that must never be published: access tokens of common
// forges, a private key block and an authorization header. The exact token of
// the call is checked apart. A Forgejo token is 40 hex digits.
var secretShapes = regexp.MustCompile(`(?i)(\bgh[pousr]_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}|\bglpat-[A-Za-z0-9_-]{20,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|authorization:\s*(bearer|token|basic)\s+\S+|\b[0-9a-f]{40}\b)`)

func checkPublicText(what, s, token string, required bool) error {
	if strings.TrimSpace(s) == "" {
		if required {
			return bad("%s is required", what)
		}
		return nil
	}
	if len(s) > MaxWriteBody || !utf8.ValidString(s) {
		return bad("%s is longer than %d bytes or not text", what, MaxWriteBody)
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return bad("%s has a control character", what)
		}
	}
	if (token != "" && strings.Contains(s, token)) || secretShapes.MatchString(s) {
		return bad("%s looks like it holds a secret, so it was not sent", what)
	}
	return nil
}

func checkTitle(t, token string) error {
	if strings.TrimSpace(t) == "" || utf8.RuneCountInString(t) > maxTitleRunes || strings.ContainsAny(t, "\n\r") {
		return bad("title has 1 to %d characters on one line", maxTitleRunes)
	}
	return checkPublicText("title", t, token, true)
}

func checkLabels(ls []string, token string) error {
	if len(ls) == 0 || len(ls) > maxLabels {
		return bad("labels has 1 to %d names", maxLabels)
	}
	for _, l := range ls {
		if strings.TrimSpace(l) == "" || utf8.RuneCountInString(l) > maxLabelRunes || strings.ContainsAny(l, ",\n\r") {
			return bad("a label has 1 to %d characters and no comma", maxLabelRunes)
		}
		if err := checkPublicText("a label", l, token, true); err != nil {
			return err
		}
	}
	return nil
}

// checkBranch accepts a branch name, and for head also owner:branch (a pull
// request from a fork of the same instance).
func checkBranch(what, b string, allowOwner bool) error {
	if owner, br, ok := strings.Cut(b, ":"); ok {
		if !allowOwner || !repoShape.MatchString(owner+"/x") {
			return bad("%s is not a branch", what)
		}
		b = br
	}
	if b == "" || !refShape.MatchString(b) || strings.Contains(b, "..") || strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".lock") {
		return bad("%s is not a branch", what)
	}
	return nil
}

func parseWrite(tool string, raw map[string]json.RawMessage, token string) (write, error) {
	var a writeArgs
	if err := decodeArgs(raw, &a); err != nil {
		return write{}, err
	}
	w := write{tool: tool, writeArgs: a}
	if err := checkRepo(a.Repo); err != nil {
		return w, err
	}
	needNumber := tool != ToolCreateIssue && tool != ToolCreatePR
	if needNumber && a.Number < 1 {
		return w, bad("number is required")
	}
	if !needNumber && a.Number != 0 {
		return w, bad("number is not an argument of this tool")
	}
	switch tool {
	case ToolCommentIssue, ToolCommentPR:
		return w, checkPublicText("body", a.Body, token, true)
	case ToolCreateIssue:
		if err := checkTitle(a.Title, token); err != nil {
			return w, err
		}
		if err := checkPublicText("body", a.Body, token, false); err != nil {
			return w, err
		}
		if len(a.Labels) > 0 {
			return w, checkLabels(a.Labels, token)
		}
	case ToolCreatePR:
		if err := checkTitle(a.Title, token); err != nil {
			return w, err
		}
		if err := checkBranch("head", a.Head, true); err != nil {
			return w, err
		}
		if err := checkBranch("base", a.Base, false); err != nil {
			return w, err
		}
		if a.Head == a.Base {
			return w, bad("head and base are the same branch")
		}
		return w, checkPublicText("body", a.Body, token, false)
	case ToolEditIssue:
		if a.Title == "" && a.State == "" {
			return w, bad("give a new title, a new state, or both")
		}
		if a.Title != "" {
			if err := checkTitle(a.Title, token); err != nil {
				return w, err
			}
		}
		switch a.State {
		case "", "open", "closed":
		default:
			return w, bad("state is open or closed")
		}
	case ToolAddLabels:
		return w, checkLabels(a.Labels, token)
	default:
		return w, bad("unknown tool")
	}
	return w, nil
}

// target is the issue or pull request a tool works on.
type target struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	IsLocked    bool      `json:"is_locked"`
	PullRequest *struct{} `json:"pull_request"`
	HTMLURL     string    `json:"html_url"`
}

func (c call) issue(repo string, n int) (target, error) {
	var t target
	_, err := c.get(repoPath(repo)+"/issues/"+strconv.Itoa(n), nil, &t)
	return t, err
}

func sum64(parts ...string) uint64 {
	h := sha256.New()
	for _, p := range parts {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(p))) // #nosec G115 -- the parts are short strings, far below 4 GiB
		h.Write(l[:])
		h.Write([]byte(p))
	}
	return binary.BigEndian.Uint64(h.Sum(nil)[:8]) | 1
}

// inspect reads the target of a write and checks the tool fits it. It returns
// the revision the preview records: a small hash of what makes the write wrong
// if it changed. It is how a stale approval is noticed.
func (c call) inspect(w write) (target, uint64, error) {
	switch w.tool {
	case ToolCreateIssue:
		return target{}, 1, nil
	case ToolCreatePR:
		// The head branch must exist; its commit is the revision.
		var br struct {
			Commit struct {
				ID string `json:"id"`
			} `json:"commit"`
		}
		head := w.Head
		if _, b, ok := strings.Cut(head, ":"); ok {
			// A fork branch is read from the fork's own repository by the host's
			// Forgejo when the PR is made; the add-on checks only the base here.
			head = ""
			_ = b
		}
		if head != "" {
			if _, err := c.get(repoPath(w.Repo)+"/branches/"+url.PathEscape(head), nil, &br); err != nil {
				return target{}, 0, err
			}
		}
		var base struct {
			Commit struct {
				ID string `json:"id"`
			} `json:"commit"`
		}
		if _, err := c.get(repoPath(w.Repo)+"/branches/"+url.PathEscape(w.Base), nil, &base); err != nil {
			return target{}, 0, err
		}
		return target{}, sum64("pr", br.Commit.ID, base.Commit.ID), nil
	}
	t, err := c.issue(w.Repo, w.Number)
	if err != nil {
		return t, 0, err
	}
	switch w.tool {
	case ToolCommentIssue:
		if t.PullRequest != nil {
			return t, 0, bad("number is a pull request: use comment-pr")
		}
	case ToolCommentPR:
		if t.PullRequest == nil {
			return t, 0, bad("number is an issue: use comment-issue")
		}
	}
	if t.IsLocked && w.tool != ToolEditIssue {
		return t, 0, bad("the conversation is locked")
	}
	switch w.tool {
	case ToolEditIssue:
		if w.State != "" && w.State == t.State && w.Title == "" {
			return t, 0, bad("it is already %s", t.State)
		}
		return t, sum64("edit", t.Title, t.State), nil
	case ToolAddLabels:
		return t, sum64("labels", strconv.FormatBool(t.IsLocked)), nil
	}
	return t, sum64("comment", strconv.FormatBool(t.IsLocked), t.State), nil
}

func plainJSON(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return bytes.TrimSpace(b.Bytes())
}

// sample is what the person sees before a change: facts built from the
// arguments and the target, never from model prose.
func sample(w write, t target) map[string]any {
	s := map[string]any{"tool": w.tool, "repo": w.Repo, "public": true,
		"notice": "This text becomes visible to everyone who can see the repository."}
	s["action"] = map[string]string{
		ToolCommentIssue: "Comment on issue", ToolCommentPR: "Comment on pull request", ToolCreateIssue: "Open an issue",
		ToolCreatePR: "Open a pull request", ToolEditIssue: "Edit issue", ToolAddLabels: "Add labels",
	}[w.tool]
	if w.Number > 0 {
		s["number"] = w.Number
		title, cutT := runes(t.Title, previewTargetRunes)
		s["targetTitle"], s["targetState"] = title, t.State
		if cutT {
			s["targetTitleCut"] = true
		}
	}
	if w.Title != "" {
		s["title"] = w.Title
	}
	if w.State != "" {
		s["state"] = w.State
	}
	if w.Head != "" {
		s["head"], s["base"] = w.Head, w.Base
	}
	if len(w.Labels) > 0 {
		s["labels"] = w.Labels
	}
	if w.Body != "" {
		b, cutB := runes(w.Body, previewBodyRunes)
		s["body"], s["bodyBytes"] = b, len(w.Body)
		if cutB {
			s["bodyCut"] = true
		}
	}
	return s
}

func (r *Runtime) prepare(ctx context.Context, env contract.Envelope) (write, call, error) {
	var args map[string]json.RawMessage
	if json.Unmarshal(env.Request.Arguments, &args) != nil {
		return write{}, call{}, bad("the arguments are not an object")
	}
	var tool string
	if json.Unmarshal(args["tool"], &tool) != nil || !isWrite(tool) {
		return write{}, call{}, bad("unknown tool")
	}
	delete(args, "tool")
	c, err := r.newCall(ctx, env)
	if err != nil {
		return write{}, call{}, err
	}
	w, err := parseWrite(tool, args, c.token)
	if err != nil {
		return w, call{}, err
	}
	if err := c.instance(w.Instance); err != nil {
		return w, call{}, err
	}
	return w, c, nil
}

// Preview checks a write and describes it. It changes nothing.
func (r *Runtime) Preview(ctx context.Context, env contract.Envelope) (contract.Preview, error) {
	w, c, err := r.prepare(ctx, env)
	if err != nil {
		return contract.Preview{}, err
	}
	t, rev, err := c.inspect(w)
	if err != nil {
		return contract.Preview{}, translateFor(w.tool, err)
	}
	summary := plainJSON(map[string]any{"count": 1, "sample": sample(w, t)})
	if len(summary) > 3<<10 {
		return contract.Preview{}, bad("the preview is too large")
	}
	return contract.Preview{OperationID: env.Request.OperationID, Revision: contract.Revision{Schema: 1, Data: rev},
		ExpiresAt: r.now().Add(24 * time.Hour), Summary: summary}, nil
}

// Receipt answers from the journal. An operation that was started and not
// finished is unknown: the add-on cannot tell whether Forgejo got it.
func (r *Runtime) Receipt(_ context.Context, op string) (contract.Receipt, error) {
	if rc, ok := r.journal().Receipt(op); ok {
		return rc, nil
	}
	return contract.Receipt{OperationID: op, State: contract.ReceiptUnknown}, nil
}

// Apply makes the change once. Forgejo has no idempotency key, so the add-on
// keeps its own: a receipt per operation, a "started" note written before the
// request, and a marker in the text that lets it find an earlier attempt.
func (r *Runtime) Apply(ctx context.Context, env contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	op := env.Request.OperationID
	r.applyMu.Lock()
	defer r.applyMu.Unlock()
	j := r.journal()
	if rc, ok := j.Receipt(op); ok {
		return rc, nil
	}
	w, c, err := r.prepare(ctx, env)
	if err != nil {
		return contract.Receipt{}, err
	}
	_, now, err := c.inspect(w)
	if err != nil {
		return contract.Receipt{}, translateWrite(w.tool, err)
	}
	if now != rev.Data {
		rc := contract.Receipt{OperationID: op, State: contract.ReceiptRejected, Revision: rev,
			Result: contract.Result{Payload: smallResult(map[string]any{"stale": true, "note": "The target changed after the preview. Nothing was sent."})}}
		return rc, j.Commit(rc)
	}
	if at, started := j.Started(op); started {
		if found, ok := c.find(w, op, at); ok {
			rc := committed(op, rev, found)
			return rc, j.Commit(rc)
		}
	}
	if err := j.Begin(op, r.now()); err != nil {
		return contract.Receipt{}, err
	}
	out, err := c.send(w, op)
	switch {
	case err == nil:
	case errors.Is(err, fgapi.ErrUnreadable):
		out = map[string]any{"note": "sent; Forgejo's answer was not readable"}
	case definite(err):
		j.Forget(op)
		return contract.Receipt{}, translateWrite(w.tool, err)
	default:
		// The request may or may not have arrived. The host will ask for the
		// receipt, get "unknown", and leave the decision to the person.
		return contract.Receipt{}, err
	}
	rc := committed(op, rev, out)
	return rc, j.Commit(rc)
}

func committed(op string, rev contract.Revision, out map[string]any) contract.Receipt {
	return contract.Receipt{OperationID: op, State: contract.ReceiptCommitted, Revision: rev, Result: contract.Result{Payload: smallResult(out)}}
}

func smallResult(data map[string]any) json.RawMessage {
	return plainJSON(map[string]any{"source": "forgejo", "untrusted": true, "data": data})
}

// definite reports an error that proves Forgejo did not make the change.
func definite(err error) bool {
	var limited *contract.ErrRateLimited
	return errors.As(err, &limited) || errors.Is(err, fgapi.ErrUnauthorized) || errors.Is(err, fgapi.ErrForbidden) ||
		errors.Is(err, fgapi.ErrNotFound) || errors.Is(err, fgapi.ErrInvalid)
}

func translateWrite(tool string, err error) error {
	var limited *contract.ErrRateLimited
	if errors.As(err, &limited) {
		return bad("forgejo is limiting calls; nothing was sent. Propose it again in %d seconds", limited.Seconds())
	}
	return translateFor(tool, err)
}

func marker(op string) string { return operationMarkerStart + op + " -->" }

func withMarker(body, op string) string {
	if strings.TrimSpace(body) == "" {
		return marker(op)
	}
	return body + "\n\n" + marker(op)
}

type created struct {
	ID      int64  `json:"id"`
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
}

// outOf is what a receipt echoes: a number and a link on the connected
// instance, no Forgejo text.
func (c call) outOf(cr created) map[string]any {
	out := map[string]any{}
	if cr.ID != 0 {
		out["id"] = cr.ID
	}
	if cr.Number != 0 {
		out["number"] = cr.Number
	}
	if strings.HasPrefix(cr.HTMLURL, string(c.base)+"/") && len(cr.HTMLURL) <= 300 {
		out["url"] = cr.HTMLURL
	}
	return out
}

// send makes the request for a checked write.
func (c call) send(w write, op string) (map[string]any, error) {
	api, base := c.r.API, repoPath(w.Repo)
	var cr created
	var err error
	post := func(path string, in, out any) error {
		_, err := api.SendJSON(c.ctx, "POST", c.base, c.token, base+path, in, out)
		return err
	}
	switch w.tool {
	case ToolCommentIssue, ToolCommentPR:
		err = post("/issues/"+strconv.Itoa(w.Number)+"/comments", map[string]any{"body": withMarker(w.Body, op)}, &cr)
	case ToolCreateIssue:
		in := map[string]any{"title": w.Title, "body": withMarker(w.Body, op)}
		if len(w.Labels) > 0 {
			// Forgejo reads label names as well as ids since 1.20; an older
			// instance refuses with 422 and the result says so.
			in["labels"] = w.Labels
		}
		err = post("/issues", in, &cr)
	case ToolCreatePR:
		err = post("/pulls", map[string]any{"title": w.Title, "head": w.Head, "base": w.Base, "body": withMarker(w.Body, op)}, &cr)
	case ToolEditIssue:
		in := map[string]any{}
		if w.Title != "" {
			in["title"] = w.Title
		}
		if w.State != "" {
			in["state"] = w.State
		}
		_, err = api.SendJSON(c.ctx, "PATCH", c.base, c.token, base+"/issues/"+strconv.Itoa(w.Number), in, &cr)
	case ToolAddLabels:
		err = post("/issues/"+strconv.Itoa(w.Number)+"/labels", map[string]any{"labels": w.Labels}, nil)
		cr.Number = w.Number
	}
	if err != nil {
		return nil, err
	}
	return c.outOf(cr), nil
}

// find looks on Forgejo for text carrying the marker of an operation, written
// since the operation was started. It is read-only.
func (c call) find(w write, op string, since time.Time) (map[string]any, bool) {
	mark := marker(op)
	q := url.Values{"since": {since.Add(-time.Minute).UTC().Format(time.RFC3339)}, "limit": {"50"}}
	var path string
	switch w.tool {
	case ToolCommentIssue, ToolCommentPR:
		path = repoPath(w.Repo) + "/issues/" + strconv.Itoa(w.Number) + "/comments"
	case ToolCreateIssue:
		path = repoPath(w.Repo) + "/issues"
		q = url.Values{"state": {"all"}, "type": {"issues"}, "since": q["since"], "limit": q["limit"]}
	case ToolCreatePR:
		path = repoPath(w.Repo) + "/issues"
		q = url.Values{"state": {"all"}, "type": {"pulls"}, "since": q["since"], "limit": q["limit"]}
	default:
		return nil, false
	}
	var list []struct {
		ID      int64  `json:"id"`
		Number  int    `json:"number"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
	}
	if _, err := c.get(path, q, &list); err != nil {
		return nil, false
	}
	for _, e := range list {
		if strings.Contains(e.Body, mark) {
			return c.outOf(created{ID: e.ID, Number: e.Number, HTMLURL: e.HTMLURL}), true
		}
	}
	return nil, false
}
