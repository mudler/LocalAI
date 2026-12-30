package studio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/pages"
)

// The page SDK: a page asks the host to call a model, a saved agent or its
// chat, and the host calls this route, for every call and every mode. The page
// stays offline and holds no credential. Every call is checked here, in this
// order: the pages feature, the page and the caller's access to it, the
// consent to the version that runs (shared pages and own pages that others may
// edit), that the version is the current one, that page.json declares the
// grant, and, for an author-mode grant of a shared page, that the caller is
// signed in, that the author published the grant for this version, and the
// viewer's calls at once, rate and daily budget. The model proxy is in
// pageai_model.go, the conversations of agents and chats in
// pageai_conversation.go.

// The error codes of the page SDK. Page code reads them, so they are stable;
// the docs and the localai-apps skill list them.
const (
	aiNotDeclared    = "not_declared"
	aiNoAccess       = "no_access"
	aiNotPublished   = "not_published"
	aiRateLimited    = "rate_limited"
	aiBudgetExceeded = "budget_exceeded"
	aiAborted        = "aborted"
	aiPageChanged    = "page_changed"
	aiUnavailable    = "unavailable"
	aiInvalid        = "invalid_request"
)

// maxPageAIBody bounds the JSON body of a call: a chat completion with a few
// images as data: URLs.
const maxPageAIBody = 8 << 20

// aiError is a refusal of a call, with the status it has before the stream.
type aiError struct {
	status int
	code   string
	msg    string
}

func (e *aiError) Error() string { return e.code + ": " + e.msg }

func aiErr(status int, code, msg string) *aiError {
	return &aiError{status: status, code: code, msg: msg}
}

func aiErrorBody(e *aiError) schema.PagesAIError {
	return schema.PagesAIError{Error: schema.PagesAIErrorBody{Code: e.code, Message: e.msg}}
}

func writeAIError(c echo.Context, e *aiError) error {
	return c.JSON(e.status, aiErrorBody(e))
}

// aiPageError maps an error of the pages service. A page the caller cannot
// reach answers as one that does not exist.
func aiPageError(err error) *aiError {
	switch {
	case errors.Is(err, pages.ErrNoConsent):
		return aiErr(http.StatusForbidden, aiNoAccess, "you have not allowed this version of the page")
	case errors.Is(err, pages.ErrNotFound), errors.Is(err, pages.ErrBadName):
		return aiErr(http.StatusNotFound, aiNoAccess, "page not found")
	case errors.Is(err, pages.ErrUserSharesOff):
		return aiErr(http.StatusForbidden, aiNoAccess, "pages that people share are turned off by an administrator")
	}
	xlog.Warn("pages: a page SDK call could not read the page", "error", err)
	return aiErr(http.StatusServiceUnavailable, aiUnavailable, "the page cannot be read now; try again later")
}

// aiTarget is the page of a call, as the route found and checked it.
type aiTarget struct {
	page pages.Page
	// shared is a page of another person or of a shared folder: an
	// author-mode grant runs as its author, within the published limits.
	shared bool
	// author is the principal of the home that holds the page, empty for a
	// page of a folder that an administrator shared.
	author string
}

// aiPagesOn checks the pages feature and the files, as pagesOn does, with the
// errors of the page SDK. sharedPages also checks the administrator's switch of
// the shared pages.
func (h *Handlers) aiPagesOn(c echo.Context, sharedPages bool) (fileCall, *aiError) {
	if !auth.FeatureAllowed(c, auth.FeaturePages) {
		return fileCall{}, aiErr(http.StatusForbidden, aiNoAccess, "feature not enabled for your account: "+auth.FeaturePages)
	}
	if sharedPages && !h.svc.SharedPagesOn() {
		return fileCall{}, aiErr(http.StatusForbidden, aiNoAccess, "shared pages are off on this server")
	}
	f := h.svc.Files()
	if !f.Available() {
		return fileCall{}, aiErr(http.StatusServiceUnavailable, aiUnavailable, f.Unavailable())
	}
	p := h.svc.Principal(userID(c))
	if err := f.EnsureHome(c.Request().Context(), p); err != nil {
		return fileCall{}, aiErr(http.StatusServiceUnavailable, aiUnavailable, "your files cannot be opened now")
	}
	return fileCall{f: f, p: p, a: f.Actor(p)}, nil
}

// PageAI calls a model, a saved agent or the chat for one of your pages.
// @Summary Call a model, an agent or a chat for a page (bridge ai.call).
// @Description The page SDK. The UI calls it for the page in its frame, for every call and every mode; the page stays offline. page.json must declare a grant for kind and id ("grants"); a call it does not declare is refused with not_declared. On your own page every grant runs as you. X-LocalAI-Page-Hash must be the hash of the current version of the page (page_changed otherwise); a page that others may edit also needs your consent to that version, and X-LocalAI-Page-Visit for a visit allowed once. For kind model, request is an OpenAI chat completion request: only messages (roles system, user and assistant; text, or text and images as data: URLs) and the sampling fields are kept; model and stream are set by the server, and tools, tool_choice, tool messages, metadata and every other field are dropped. The stream is OpenAI chat completion chunks ending with data: [DONE]. For kind agent and chat, request is {"message": "..."}; the message goes to a chat of the page (one per page and agent) in the account the call runs as. It is a normal chat: an agent runs with its own configured tools and skills, and a chat with the tools of that person, with the usual confirmations. The stream is {"type":"text","text":...} lines and {"type":"tool","name":...} lines for each tool the turn starts, then {"type":"done"} and data: [DONE]. A refusal before the stream is JSON {"error":{"code","message"}}; a failure during the stream is such an object as a data line. Codes: not_declared, no_access, not_published, rate_limited, budget_exceeded, aborted, page_changed, unavailable, invalid_request.
// @Tags pages
// @Accept json
// @Produce text/event-stream
// @Param name path string true "page name"
// @Param request body schema.PagesAIRequest true "the call"
// @Success 200 {string} string "The answer as server-sent events"
// @Failure 400 {object} schema.PagesAIError "invalid_request"
// @Failure 403 {object} schema.PagesAIError "not_declared or no_access"
// @Failure 404 {object} schema.PagesAIError "No such page (no_access)"
// @Failure 409 {object} schema.PagesAIError "page_changed: the page changed since the frame loaded it"
// @Failure 429 {object} schema.PagesAIError "rate_limited"
// @Failure 503 {object} schema.PagesAIError "unavailable"
// @Router /api/chats/pages/{name}/ai [post]
func (h *Handlers) PageAI(c echo.Context) error {
	fc, e := h.aiPagesOn(c, false)
	if e != nil {
		return writeAIError(c, e)
	}
	ctx, name := c.Request().Context(), c.Param("name")
	page, err := h.pages.Get(ctx, fc.p, name)
	if err != nil {
		return writeAIError(c, aiPageError(err))
	}
	// The version of a page is the hash that its viewers' consents and the
	// author's grants are kept against, the files of code included, whether
	// or not the page is shared: the one GET /api/chats/pages/{name} gives.
	st, err := h.pages.OwnShareState(ctx, fc.p, name)
	if err != nil {
		return writeAIError(c, aiPageError(err))
	}
	page.Hash = st.Hash
	hash, visit := c.Request().Header.Get(headerPageHash), c.Request().Header.Get(headerPageVisit)
	if page.OthersCanEdit {
		if err := h.trust.OwnCheck(ctx, fc.p, name, hash, visit); err != nil {
			return writeAIError(c, aiPageError(err))
		}
	}
	return h.pageAI(c, aiTarget{page: page, author: fc.p})
}

// SharedPageAI calls a model, a saved agent or a chat for a shared page.
// @Summary Call a model, an agent or a chat for a shared page (bridge ai.call).
// @Description As for your own pages, with your consent to the version that runs (X-LocalAI-Page-Hash, and X-LocalAI-Page-Visit for a visit allowed once; no_access without it). A viewer-mode grant runs as you, with your model allowlist, quota and permissions. An author-mode grant runs as the person who shared the page, only for a signed-in viewer, only when that person published the grant for the current version of the page (not_published otherwise; a change of the page's code needs a new publish), and within the limits they set for each viewer: at most 2 calls at once and calls per minute (rate_limited), and tokens per day, UTC (budget_exceeded). A call reserves its share of the day's tokens when it starts and gives back what it did not use; the tokens are counted from the stream, also when the call is aborted. The calls at once and the rate are counted on each server; only the daily budget is stored. A page of a folder that an administrator shared has no author: its author-mode grants are not_published. An author's agent is one conversation that every viewer shares, and its author can read it; one turn runs at most 2 minutes, and a viewer has at most one turn running or waiting. A chat grant runs as the viewer only.
// @Tags pages
// @Accept json
// @Produce text/event-stream
// @Param folder path integer true "shared folder id"
// @Param name path string true "page name"
// @Param request body schema.PagesAIRequest true "the call"
// @Success 200 {string} string "The answer as server-sent events"
// @Failure 400 {object} schema.PagesAIError "invalid_request"
// @Failure 403 {object} schema.PagesAIError "not_declared, no_access or not_published"
// @Failure 404 {object} schema.PagesAIError "No such page (no_access)"
// @Failure 409 {object} schema.PagesAIError "page_changed"
// @Failure 429 {object} schema.PagesAIError "rate_limited or budget_exceeded"
// @Failure 503 {object} schema.PagesAIError "unavailable"
// @Router /api/chats/shared-pages/{folder}/{name}/ai [post]
func (h *Handlers) SharedPageAI(c echo.Context) error {
	fc, e := h.aiPagesOn(c, true)
	if e != nil {
		return writeAIError(c, e)
	}
	folder, name, err := sharedRef(c)
	if err != nil {
		return writeAIError(c, aiPageError(err))
	}
	ctx := c.Request().Context()
	hash, visit := c.Request().Header.Get(headerPageHash), c.Request().Header.Get(headerPageVisit)
	if err := h.trust.Check(ctx, fc.p, folder, name, hash, visit); err != nil {
		return writeAIError(c, aiPageError(err))
	}
	page, err := h.pages.GetShared(ctx, fc.p, folder, name)
	if err != nil {
		return writeAIError(c, aiPageError(err))
	}
	t := aiTarget{page: page, shared: true}
	if page.UserShared {
		t.author = page.OwnerID
	}
	return h.pageAI(c, t)
}

// aiRun is who a call runs as and what bounds it.
type aiRun struct {
	grant pages.Grant
	// user and principal are who the call runs as; viewer is who called.
	user      *auth.User
	principal string
	viewer    string
	// call is set for an author-mode call of a shared page: it holds the
	// tokens reserved of the viewer's day, settled when the call ends.
	call *pages.Call
	// limit bounds a conversation turn; zero is the service's default.
	limit time.Duration
}

// budget is the most tokens the call may use, 0 for no bound of the page SDK
// (the account's own quota still applies).
func (r aiRun) budget() int64 {
	if r.call == nil {
		return 0
	}
	return r.call.Reserved
}

func (h *Handlers) pageAI(c echo.Context, t aiTarget) error {
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxPageAIBody)
	var req schema.PagesAIRequest
	if err := json.NewDecoder(c.Request().Body).Decode(&req); err != nil {
		return writeAIError(c, aiErr(http.StatusBadRequest, aiInvalid, "the body is not a valid call"))
	}
	// The frame must run the current version: the grants, the consent and the
	// author's publish are all kept against it. A frame of an earlier version
	// reloads first.
	if got := c.Request().Header.Get(headerPageHash); got == "" || got != t.page.Hash {
		return writeAIError(c, aiErr(http.StatusConflict, aiPageChanged, "the page changed since it was loaded; reload it"))
	}
	g, ok := pages.FindGrant(t.page.Grants, req.Kind, strings.TrimSpace(req.ID))
	if !ok {
		return writeAIError(c, aiErr(http.StatusForbidden, aiNotDeclared, "page.json does not declare this call in its grants"))
	}
	if g.Kind == pages.GrantChat && g.Mode == pages.ModeAuthor {
		// A chat grant runs as the viewer only: the write side refuses it in
		// author mode and the read side leaves it out, and this holds even
		// if a grant of that shape gets through.
		return writeAIError(c, aiErr(http.StatusForbidden, aiNotDeclared, "a chat grant runs as the viewer only"))
	}
	run, e := h.aiWho(c, t, g)
	if e != nil {
		return writeAIError(c, e)
	}
	var tokens int64
	switch g.Kind {
	case pages.GrantModel:
		tokens, e = h.aiModel(c, run, req.Request)
	default:
		tokens, e = h.aiConversation(c, t, run, req.Request)
	}
	if run.call != nil {
		// Settled after the call, the abort included: the request's context
		// may be gone.
		if err := run.call.Settle(context.WithoutCancel(c.Request().Context()), tokens); err != nil {
			xlog.Warn("pages: the tokens of a page SDK call could not be counted", "page", t.page.PageID, "error", err)
		}
	}
	if e != nil {
		return writeAIError(c, e)
	}
	return nil
}

// aiWho decides who the call of grant g runs as, and checks an author-mode
// call of a shared page.
func (h *Handlers) aiWho(c echo.Context, t aiTarget, g pages.Grant) (aiRun, *aiError) {
	viewer := auth.GetUser(c)
	run := aiRun{grant: g, user: viewer, principal: userID(c), viewer: userID(c)}
	if g.Mode != pages.ModeAuthor || !t.shared {
		// Viewer mode, or the caller's own page: the caller is its author.
		return run, nil
	}
	if viewer == nil {
		return aiRun{}, aiErr(http.StatusForbidden, aiNoAccess, "sign in to use what the author of this page shares")
	}
	grants := h.svc.PageGrants()
	if t.author == "" || grants == nil {
		return aiRun{}, aiErr(http.StatusForbidden, aiNotPublished, "the author has not published this for the page")
	}
	ctx := c.Request().Context()
	pub, err := grants.Find(ctx, t.page.PageID, t.page.Hash, g.Kind, g.ID)
	if err != nil {
		xlog.Warn("pages: the published grants of a page could not be read", "page", t.page.PageID, "error", err)
		return aiRun{}, aiErr(http.StatusServiceUnavailable, aiUnavailable, "the page's grants cannot be read now; try again later")
	}
	// The call runs as the person who confirmed the grant, and only while
	// that person still owns the page: a grant of an earlier owner of the
	// folder shares nothing.
	if pub == nil || pub.Kind != g.Kind || pub.ID != g.ID || pub.Owner != t.author {
		return aiRun{}, aiErr(http.StatusForbidden, aiNotPublished, "the author has not published this for the current version of the page")
	}
	author, err := h.svc.LookupUser(ctx, pub.Owner)
	if err != nil || author == nil {
		// A deleted or disabled author shares nothing.
		return aiRun{}, aiErr(http.StatusForbidden, aiNotPublished, "the author of this page cannot share it now")
	}
	// The limits are the ones the author published, never the ones page.json
	// asks for: the page's code is not the author's word.
	lim := pages.EffectiveLimits(&pub.Limits)
	key := pages.UsageKey{PageID: t.page.PageID, Kind: g.Kind, ID: g.ID, Viewer: viewer.ID}
	call, err := h.meter.Admit(ctx, key, lim)
	switch {
	case errors.Is(err, pages.ErrAIBusy):
		return aiRun{}, aiErr(http.StatusTooManyRequests, aiRateLimited, "too many calls at once; wait for one to end")
	case errors.Is(err, pages.ErrAIRateLimited):
		return aiRun{}, aiErr(http.StatusTooManyRequests, aiRateLimited, "too many calls; wait a moment")
	case errors.Is(err, pages.ErrAIBudget):
		return aiRun{}, aiErr(http.StatusTooManyRequests, aiBudgetExceeded, "the daily budget that the author set for you is spent")
	case err != nil:
		xlog.Warn("pages: the budget of a page SDK call could not be read", "page", t.page.PageID, "error", err)
		return aiRun{}, aiErr(http.StatusServiceUnavailable, aiUnavailable, "the budget cannot be read now; try again later")
	}
	return aiRun{grant: g, user: author, principal: pub.Owner, viewer: viewer.ID, call: call, limit: studiosvc.AuthorPageRunLimit}, nil
}
