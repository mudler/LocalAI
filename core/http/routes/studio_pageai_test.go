// SPDX-License-Identifier: MIT
//go:build auth

package routes_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/pages"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// flakyGrants is the store of the published grants with a switch that makes
// it fail, to check that a call fails closed when the grants cannot be read.
type flakyGrants struct {
	pages.GrantStore
	mu  sync.Mutex
	err error
}

func (g *flakyGrants) fail(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = err
}

func (g *flakyGrants) Get(ctx context.Context, pageID int64, kind, id string) (pages.PublishedGrant, bool, error) {
	g.mu.Lock()
	err := g.err
	g.mu.Unlock()
	if err != nil {
		return pages.PublishedGrant{}, false, err
	}
	return g.GrantStore.Get(ctx, pageID, kind, id)
}

// fakeModel is the application's chat route as the page SDK reaches it in
// process: it records who each call ran as and what it asked, and streams a
// short answer with the usage it is given.
type fakeModel struct {
	mu     sync.Mutex
	calls  []fakeCall
	usage  int
	status int
	// hold, when set, makes the answer wait after its first chunk until the
	// caller goes away.
	hold    bool
	holding chan struct{}
}

type fakeCall struct {
	user string
	body map[string]any
}

func (m *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.InternalUser(r.Context())
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	m.mu.Lock()
	who := ""
	if u != nil {
		who = u.ID
	}
	m.calls = append(m.calls, fakeCall{user: who, body: body})
	usage, status, hold := m.usage, m.status, m.hold
	m.mu.Unlock()
	if r.URL.Path != "/v1/chat/completions" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"message":"no"}}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"hello there, page"}}]}`+"\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if hold {
		close(m.holding)
		<-r.Context().Done()
		return
	}
	_, _ = io.WriteString(w, fmt.Sprintf(`data: {"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":0,"total_tokens":%d}}`, usage, usage)+"\n\n")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func (m *fakeModel) last() fakeCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	Expect(m.calls).NotTo(BeEmpty())
	return m.calls[len(m.calls)-1]
}

func (m *fakeModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

// toolNames returns the sorted names of tools.
func toolNames(tools []session.Tool) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Name)
	}
	slices.Sort(out)
	return out
}

// sseData returns the data lines of a stream.
func sseData(body string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			out = append(out, d)
		}
	}
	return out
}

// alice owns the page "todo". Its page.json declares a model that runs as the
// viewer, a model and an agent that run as the author, and the page's chat.
// She shares it with bob, who allows the version and calls the page SDK.
var _ = Describe("Chats page SDK endpoint", func() {
	const grantsJSON = `{"title":"Todo","grants":[
		{"kind":"model","id":"test-model","mode":"viewer"},
		{"kind":"model","id":"qwen","mode":"author","limits":{"rate_per_minute":600,"daily_tokens":1000000}},
		{"kind":"agent","id":"%s","mode":"author"},
		{"kind":"chat","mode":"viewer"}
	]}`
	var (
		s      *studioServer
		f      *files.Service
		db     *gorm.DB
		fg     *flakyGrants
		model  *fakeModel
		usage  pages.UsageStore
		ctx    = context.Background()
		agent  string
		viewer = "bob"
	)
	put := func(user, p, body string) {
		GinkgoHelper()
		_, err := f.Store().Put(ctx, f.Actor(user), p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
		Expect(err).NotTo(HaveOccurred())
	}
	human := func(user, method, path, confirm string, body any) *httptest.ResponseRecorder {
		req := s.request(user, method, path, body)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("X-LocalAI-Confirm", confirm)
		rec := httptest.NewRecorder()
		s.e.ServeHTTP(rec, req)
		return rec
	}
	theirs := func(user string) map[string]any {
		GinkgoHelper()
		list := decodeJSON(s.do(user, http.MethodGet, "/api/chats/shared-pages", nil))["pages"].([]any)
		for _, p := range list {
			if m := p.(map[string]any); m["name"] == "todo" {
				return m
			}
		}
		Fail(user + " has no shared page todo")
		return nil
	}
	sharedBase := func(user string) string {
		GinkgoHelper()
		return fmt.Sprintf("/api/chats/shared-pages/%d/todo", int64(theirs(user)["folder_id"].(float64)))
	}
	allow := func(user string) string {
		GinkgoHelper()
		hash := theirs(user)["hash"].(string)
		rec := s.do(user, http.MethodPut, sharedBase(user)+"/consent", map[string]any{"hash": hash})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		return hash
	}
	call := func(user, path, hash string, body any) *httptest.ResponseRecorder {
		req := s.request(user, http.MethodPost, path+"/ai", body)
		if hash != "" {
			req.Header.Set("X-LocalAI-Page-Hash", hash)
		}
		rec := httptest.NewRecorder()
		s.e.ServeHTTP(rec, req)
		return rec
	}
	modelCall := func(id string) map[string]any {
		return map[string]any{"kind": "model", "id": id, "request": map[string]any{
			"model": "something-else", "stream": false, "max_tokens": 5000, "mcp": true,
			"metadata":    map[string]any{"localai_assistant": "true", "mcp_servers": "github", "x": 1},
			"tools":       []any{map[string]any{"type": "function", "function": map[string]any{"name": "run", "parameters": map[string]any{"type": "object"}}}},
			"tool_choice": "required",
			"messages": []any{
				map[string]any{"role": "user", "content": "hi", "extra": "dropped"},
				map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "run", "arguments": "{}"}}}},
				map[string]any{"role": "tool", "tool_call_id": "c1", "content": "secret"},
			},
		}}
	}
	code := func(rec *httptest.ResponseRecorder) string {
		GinkgoHelper()
		e, ok := decodeJSON(rec)["error"].(map[string]any)
		Expect(ok).To(BeTrue(), rec.Body.String())
		return e["code"].(string)
	}
	// state is the page as the grants of its author are kept: its node ID and
	// the hash a viewer of the shared page sees.
	state := func() pages.Page {
		GinkgoHelper()
		p, err := pages.New(f).OwnShareState(ctx, "alice", "todo")
		Expect(err).NotTo(HaveOccurred())
		return p
	}
	// publish and revoke are what the author does in the settings of the
	// page: the grant routes, from alice's own browser session.
	publish := func(g pages.Grant) {
		GinkgoHelper()
		body := map[string]any{"kind": g.Kind, "id": g.ID}
		if g.Limits != nil {
			body["limits"] = map[string]any{"rate_per_minute": g.Limits.RatePerMinute, "daily_tokens": g.Limits.DailyTokens}
		}
		rec := human("alice", http.MethodPut, "/api/chats/pages/todo/grants/published", "todo", body)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
	}
	revoke := func(kind, id string) {
		GinkgoHelper()
		rec := human("alice", http.MethodDelete, "/api/chats/pages/todo/grants/published/"+kind+"/"+id, "todo", nil)
		Expect(rec.Code).To(BeNumerically("<", 300), rec.Body.String())
	}
	used := func(kind, id, viewer string) int64 {
		GinkgoHelper()
		n, err := usage.Used(ctx, pages.UsageKey{PageID: state().PageID, Kind: kind, ID: id, Viewer: viewer}, time.Now().UTC().Format(time.DateOnly))
		Expect(err).NotTo(HaveOccurred())
		return n
	}

	// sdkChats lists the chats of user that the page SDK made.
	sdkChats := func(user string) []session.ChatRecord {
		GinkgoHelper()
		all, err := s.svc.ListChats(ctx, user, 100)
		Expect(err).NotTo(HaveOccurred())
		var out []session.ChatRecord
		for _, r := range all {
			if strings.HasPrefix(r.OriginID, "sdk/") {
				out = append(out, r)
			}
		}
		return out
	}
	// normalTurnTools opens a chat the way the person does, runs one turn
	// and returns the names of the tools that turn got.
	normalTurnTools := func(user string, create map[string]any) []string {
		GinkgoHelper()
		rec := s.do(user, http.MethodPost, "/api/chats", create)
		Expect(rec.Code).To(BeNumerically("<", 300), rec.Body.String())
		id := decodeJSON(rec)["id"].(string)
		before := s.harness.Starts()
		s.harness.Gate <- struct{}{}
		Expect(s.do(user, http.MethodPost, "/api/chats/"+id+"/messages", map[string]any{"text": "hi"}).Code).To(Equal(http.StatusOK))
		Eventually(s.harness.Starts, 10*time.Second).Should(BeNumerically(">", before))
		Eventually(func() bool { return s.detail(user, id)["running"].(bool) }, 10*time.Second).Should(BeFalse())
		return toolNames(s.harness.Env().Tools)
	}

	BeforeEach(func() {
		var err error
		db, err = auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(sqlDB.Close)
		studioSharedDB = db
		DeferCleanup(func() { studioSharedDB = nil })

		f = newTestFiles()
		store, err := pages.NewJSONGrants("")
		Expect(err).NotTo(HaveOccurred())
		fg = &flakyGrants{GrantStore: store}
		model = &fakeModel{usage: 100}
		usage = pages.NewMemoryUsage()
		s = newStudioServerWith(f, func(d *studio.Deps) {
			d.FolderDirectory = accounts{"alice": "Alice", "bob": "Bob", "carol": "Carol", "dave": "Dave", "root": "Root"}
			d.UserPageSharesOn = func() bool { return true }
			d.PageGrants = fg
			d.PageUsage = usage
			d.Users = func(ctx context.Context, id string) (*auth.User, error) {
				var u auth.User
				if err := db.WithContext(ctx).Where("id = ? AND status = ?", id, auth.StatusActive).First(&u).Error; err != nil {
					return nil, err
				}
				return &u, nil
			}
			d.Provider.Transport().SetHandler(model)
		})
		for _, u := range []string{"alice", "bob", "root"} {
			Expect(f.EnsureHome(ctx, u)).To(Succeed())
		}
		rec := s.do("alice", http.MethodPost, "/api/chats/agents", map[string]any{"name": "helper", "model": "test-model", "instructions": "help"})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		agent = decodeJSON(rec)["id"].(string)
		put("alice", "/users/alice/pages/todo/index.html", "<p>todo</p>\n")
		put("alice", "/users/alice/pages/todo/page.json", fmt.Sprintf(grantsJSON, agent))
		rec = human("alice", http.MethodPut, "/api/chats/pages/todo/shares", "todo", map[string]any{"principal": "bob", "role": "use"})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
	})

	It("checks the consent, the version and the declaration before anything runs", func() {
		base := sharedBase(viewer)
		hash := theirs(viewer)["hash"].(string)

		rec := call(viewer, base, hash, modelCall("test-model"))
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		Expect(code(rec)).To(Equal("no_access"), "no consent yet")

		Expect(allow(viewer)).To(Equal(hash))
		rec = call(viewer, base, "", modelCall("test-model"))
		Expect(rec.Code).To(Equal(http.StatusForbidden))
		Expect(code(rec)).To(Equal("no_access"), "no hash: no consent")
		rec = call(viewer, base, "other", modelCall("test-model"))
		Expect(code(rec)).To(Equal("no_access"), "a hash that was never allowed")

		for _, body := range []map[string]any{
			modelCall("not-declared"),
			{"kind": "agent", "id": "other-agent", "request": map[string]any{"message": "hi"}},
			{"kind": "chat", "id": "x", "request": map[string]any{"message": "hi"}},
			{"kind": "shell", "id": "rm", "request": map[string]any{}},
		} {
			rec = call(viewer, base, hash, body)
			Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
			Expect(code(rec)).To(Equal("not_declared"), fmt.Sprint(body))
		}

		// The author changes the page: the frame of the allowed version is
		// still allowed, but it is not the current version.
		put("alice", "/users/alice/pages/todo/index.html", "<p>todo v2</p>\n")
		rec = call(viewer, base, hash, modelCall("test-model"))
		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		Expect(code(rec)).To(Equal("page_changed"))
		Expect(model.count()).To(BeZero(), "no refused call reached the model")

		rec = call("carol", base, hash, modelCall("test-model"))
		Expect(rec.Code).To(Equal(http.StatusForbidden), "carol has no chats feature")
		rec = call("", base, hash, modelCall("test-model"))
		Expect(rec.Code).To(Equal(http.StatusUnauthorized), "no session")
		rec = call("root", base, hash, modelCall("test-model"))
		Expect(rec.Code).To(BeNumerically(">=", 400), "root has no grant on the page")
		Expect(model.count()).To(BeZero())
	})

	It("runs a viewer-mode model as the viewer, with the grant's model and only the allowed fields", func() {
		hash := allow(viewer)
		rec := call(viewer, sharedBase(viewer), hash, modelCall("test-model"))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(rec.Header().Get("Content-Type")).To(HavePrefix("text/event-stream"))
		data := sseData(rec.Body.String())
		Expect(data).To(HaveLen(3))
		Expect(data[0]).To(ContainSubstring("hello there"))
		Expect(data[2]).To(Equal("[DONE]"))
		got := model.last()
		Expect(got.user).To(Equal(viewer))
		Expect(got.body["model"]).To(Equal("test-model"))
		Expect(got.body["stream"]).To(BeTrue())
		Expect(got.body["max_tokens"]).To(BeNumerically("==", 5000), "a viewer call keeps its own max_tokens")
		Expect(used("model", "test-model", viewer)).To(BeZero(), "a viewer-mode call is on the viewer's own quota")
	})

	// A viewer-mode model call goes through the page route too, never from the
	// browser to the chat route, so the page cannot switch on the assistant's
	// tools, an MCP server or a tool of its own.
	It("never passes metadata.localai_assistant, metadata.mcp_servers, tools or tool messages to the model", func() {
		hash := allow(viewer)
		for _, id := range []string{"test-model", "qwen"} {
			if id == "qwen" {
				publish(pages.Grant{Kind: "model", ID: "qwen", Mode: "author"})
			}
			rec := call(viewer, sharedBase(viewer), hash, modelCall(id))
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			got := model.last()
			for _, k := range []string{"mcp", "metadata", "tools", "tool_choice"} {
				Expect(got.body).NotTo(HaveKey(k), id+": "+k)
			}
			Expect(got.body["messages"]).To(Equal([]any{
				map[string]any{"role": "user", "content": "hi"},
				map[string]any{"role": "assistant", "content": ""},
			}), id+": no tool message and no tool call")
		}
		Expect(used("model", "test-model", viewer)).To(BeZero(), "a viewer-mode call is on the viewer's own quota")
	})

	It("refuses a remote image URL and a bad message", func() {
		hash := allow(viewer)
		for _, msgs := range []any{
			[]any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "http://169.254.169.254/x"}}}}},
			[]any{map[string]any{"role": "root", "content": "hi"}},
			[]any{},
		} {
			rec := call(viewer, sharedBase(viewer), hash, map[string]any{"kind": "model", "id": "test-model", "request": map[string]any{"messages": msgs}})
			Expect(rec.Code).To(Equal(http.StatusBadRequest), rec.Body.String())
			Expect(code(rec)).To(Equal("invalid_request"))
		}
		Expect(model.count()).To(BeZero())
	})

	It("runs an author-mode model as the author only when published for this version, within the published limits", func() {
		hash := allow(viewer)
		base := sharedBase(viewer)
		rec := call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		Expect(code(rec)).To(Equal("not_published"))

		// The limits that count are the published ones, not page.json's.
		publish(pages.Grant{Kind: "model", ID: "qwen", Mode: "author", Limits: &pages.GrantLimits{RatePerMinute: 2, DailyTokens: 1000}})
		rec = call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		got := model.last()
		Expect(got.user).To(Equal("alice"), "the call runs as the author")
		Expect(got.body["model"]).To(Equal("qwen"))
		Expect(got.body["max_tokens"]).To(BeNumerically("==", 999), "capped to the day's budget less the prompt")
		Expect(used("model", "qwen", viewer)).To(Equal(int64(100)), "the reported usage is charged to the viewer")

		rec = call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusOK))
		rec = call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusTooManyRequests))
		Expect(code(rec)).To(Equal("rate_limited"))

		// The author revokes: the next call is refused.
		revoke("model", "qwen")
		rec = call(viewer, base, hash, modelCall("qwen"))
		Expect(code(rec)).To(Equal("not_published"))
	})

	It("refuses an author-mode call when the budget is spent, and when the page changed since the publish", func() {
		hash := allow(viewer)
		base := sharedBase(viewer)
		model.usage = 600
		publish(pages.Grant{Kind: "model", ID: "qwen", Mode: "author", Limits: &pages.GrantLimits{RatePerMinute: 100, DailyTokens: 1000}})
		Expect(call(viewer, base, hash, modelCall("qwen")).Code).To(Equal(http.StatusOK))
		rec := call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(model.last().body["max_tokens"]).To(BeNumerically("==", 399))
		rec = call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusTooManyRequests))
		Expect(code(rec)).To(Equal("budget_exceeded"))

		// A new version of the code needs a new publish, even with a fresh
		// consent of the viewer.
		put("alice", "/users/alice/pages/todo/index.html", "<p>todo v2</p>\n")
		hash = allow(viewer)
		rec = call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		Expect(code(rec)).To(Equal("not_published"))
	})

	It("shares nothing of an author who is no longer active, and fails closed when the grants cannot be read", func() {
		hash := allow(viewer)
		base := sharedBase(viewer)
		publish(pages.Grant{Kind: "model", ID: "qwen", Mode: "author"})
		fg.fail(fmt.Errorf("database down"))
		rec := call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(code(rec)).To(Equal("unavailable"))
		fg.fail(nil)
		Expect(db.Model(&auth.User{}).Where("id = ?", "alice").Update("status", auth.StatusDisabled).Error).To(Succeed())
		rec = call(viewer, base, hash, modelCall("qwen"))
		Expect(code(rec)).To(Equal("not_published"))
		Expect(model.count()).To(BeZero())
	})

	It("maps a refusal of the model route and charges an aborted stream", func() {
		hash := allow(viewer)
		base := sharedBase(viewer)
		publish(pages.Grant{Kind: "model", ID: "qwen", Mode: "author"})
		model.status = http.StatusForbidden
		rec := call(viewer, base, hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusForbidden))
		Expect(code(rec)).To(Equal("no_access"))

		model.status, model.hold, model.holding = 0, true, make(chan struct{})
		cctx, cancel := context.WithCancel(ctx)
		req := s.request(viewer, http.MethodPost, base+"/ai", modelCall("qwen")).WithContext(cctx)
		req.Header.Set("X-LocalAI-Page-Hash", hash)
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			s.e.ServeHTTP(httptest.NewRecorder(), req)
		}()
		Eventually(model.holding).Should(BeClosed())
		cancel()
		Eventually(done, 5*time.Second).Should(BeClosed())
		Expect(used("model", "qwen", viewer)).To(BeNumerically(">", 0), "the prompt and the streamed text are charged")
	})

	It("runs everything as the owner on the owner's own page, without a publish", func() {
		page := decodeJSON(s.do("alice", http.MethodGet, "/api/chats/pages/todo", nil))["page"].(map[string]any)
		hash := page["hash"].(string)
		Expect(hash).To(Equal(theirs(viewer)["hash"]), "one version for the owner and the viewers")
		rec := call("alice", "/api/chats/pages/todo", "stale", modelCall("qwen"))
		Expect(code(rec)).To(Equal("page_changed"))
		rec = call("alice", "/api/chats/pages/todo", hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(model.last().user).To(Equal("alice"))
		rec = call("alice", "/api/chats/pages/todo", hash, modelCall("nope"))
		Expect(code(rec)).To(Equal("not_declared"))
		rec = call("dave", "/api/chats/pages/todo", hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusForbidden), "dave has no pages feature")
	})

	// The settings of the page ("What can this page use?") save the grants the
	// way the UI does: page.json is code of the page, so the page's own file
	// route refuses it, and the owner writes it through the files of the home.
	It("saves the grants of the settings through the files of the home, then publishes for the new version", func() {
		before := decodeJSON(human("alice", http.MethodGet, "/api/chats/pages/todo/grants", "todo", nil))
		read := s.do("alice", http.MethodGet, "/api/chats/pages/todo/file?path=page.json", nil)
		Expect(read.Code).To(Equal(http.StatusOK), read.Body.String())
		version := int64(decodeJSON(read)["version"].(float64))
		meta := `{"title":"Todo","grants":[{"kind":"model","id":"qwen","mode":"author","limits":{"rate_per_minute":5,"daily_tokens":2000}},{"kind":"chat"}]}`

		rec := s.do("alice", http.MethodPut, "/api/chats/pages/todo/file", map[string]any{"path": "page.json", "content": meta, "base": version})
		Expect(rec.Code).To(BeNumerically(">=", 400), "the page's own file route never writes page.json")

		rec = s.raw("alice", http.MethodPut, fmt.Sprintf("/api/chats/files/content?path=/pages/todo/page.json&base=%d", version), "application/octet-stream", strings.NewReader(meta))
		Expect(rec.Code).To(BeNumerically("<", 300), rec.Body.String())
		after := decodeJSON(human("alice", http.MethodGet, "/api/chats/pages/todo/grants", "todo", nil))
		Expect(after["hash"]).NotTo(Equal(before["hash"]), "a new page.json is a new version")
		Expect(after["declared"]).To(HaveLen(2))

		publish(pages.Grant{Kind: "model", ID: "qwen", Mode: "author", Limits: &pages.GrantLimits{RatePerMinute: 5, DailyTokens: 2000}})
		hash := allow(viewer)
		rec = call(viewer, sharedBase(viewer), hash, modelCall("qwen"))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(model.last().user).To(Equal("alice"))
	})

	It("never runs a chat in author mode, on the owner's page or a shared one", func() {
		put("alice", "/users/alice/pages/todo/page.json", `{"title":"Todo","grants":[{"kind":"chat","mode":"author"}]}`)
		hash := allow(viewer)
		chat := map[string]any{"kind": "chat", "request": map[string]any{"message": "hi"}}
		rec := call(viewer, sharedBase(viewer), hash, chat)
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		Expect(code(rec)).To(Equal("not_declared"))
		rec = call("alice", "/api/chats/pages/todo", hash, chat)
		Expect(code(rec)).To(Equal("not_declared"))
		rec = human("alice", http.MethodPut, "/api/chats/pages/todo/grants/published", "todo", map[string]any{"kind": "chat"})
		Expect(rec.Code).To(BeNumerically(">=", 400), "a chat cannot be published")
		Expect(model.count()).To(BeZero())
	})

	// The chats of the page SDK are normal chats: the turn gets what a chat
	// the person opens gets (their tools, or the agent's own tools and
	// skills), and only the OriginID tells the SDK which chat is the page's.
	It("streams the page's chat as the viewer and an author's agent as the author, with their tools", func() {
		hash := allow(viewer)
		base := sharedBase(viewer)
		for range 8 {
			s.harness.Gate <- struct{}{}
		}
		rec := call(viewer, base, hash, map[string]any{"kind": "chat", "request": map[string]any{"message": "plan my day", "model": "test-model"}})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		data := sseData(rec.Body.String())
		Expect(data[len(data)-2]).To(MatchJSON(`{"type":"done"}`))
		Expect(data[len(data)-1]).To(Equal("[DONE]"))
		Expect(rec.Body.String()).To(ContainSubstring("plan my day"))
		bobSDK := sdkChats(viewer)
		Expect(bobSDK).To(HaveLen(1))
		Expect(bobSDK[0].Origin).To(BeEmpty(), "a normal chat of the viewer, not a special origin")
		Expect(bobSDK[0].Principal).To(Equal(viewer))
		viewerTools := toolNames(s.harness.Env().Tools)
		Expect(viewerTools).NotTo(BeEmpty(), "the page's chat has the viewer's tools")
		Expect(viewerTools).To(Equal(normalTurnTools(viewer, map[string]any{"model": "test-model"})), "the same tools as a chat the viewer opens")

		rec = call(viewer, base, hash, map[string]any{"kind": "agent", "id": agent, "request": map[string]any{"message": "hello agent"}})
		Expect(code(rec)).To(Equal("not_published"))
		publish(pages.Grant{Kind: "agent", ID: agent, Mode: "author"})
		rec = call(viewer, base, hash, map[string]any{"kind": "agent", "id": agent, "request": map[string]any{"message": "hello agent"}})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring("hello agent"))
		shared := sdkChats("alice")
		Expect(shared).To(HaveLen(1), "the author's agent runs in one chat of the author")
		Expect(shared[0].Origin).To(BeEmpty())
		Expect(shared[0].AgentID).To(Equal(agent))
		Expect(shared[0].Model).To(Equal("test-model"), "the agent's own model")
		env := s.harness.Env()
		agentTools := toolNames(env.Tools)
		Expect(agentTools).NotTo(BeEmpty(), "the agent runs with its tools")
		Expect(env.TurnPrompt).To(ContainSubstring("help"), "the agent's instructions apply")
		Expect(agentTools).To(Equal(normalTurnTools("alice", map[string]any{"agent_id": agent})), "the same tools as a chat with the agent")

		rec = call(viewer, base, hash, map[string]any{"kind": "agent", "id": agent, "request": map[string]any{"message": ""}})
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		Expect(code(rec)).To(Equal("invalid_request"))
	})

	It("runs a tool of the viewer in the page's chat and streams its name", func() {
		hash := allow(viewer)
		put(viewer, "/users/bob/notes.txt", "bob's note\n")
		s.harness.Call = "read_file"
		s.harness.CallArgs = json.RawMessage(`{"path":"notes.txt"}`)
		DeferCleanup(func() { s.harness.Call, s.harness.CallArgs = "", nil })
		s.harness.Gate <- struct{}{}
		rec := call(viewer, sharedBase(viewer), hash, map[string]any{"kind": "chat", "request": map[string]any{"message": "read my note", "model": "test-model"}})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(sseData(rec.Body.String())).To(ContainElement(MatchJSON(`{"type":"tool","name":"read_file"}`)))
		called := s.harness.Called()
		Expect(called).To(HaveLen(1))
		Expect(called[0].Err).NotTo(HaveOccurred())
		Expect(called[0].Output).To(ContainSubstring("bob's note"), "the tool acts with the viewer's access")
	})

	// A page chat keeps what is said in it, so an incognito request may not
	// use it; a model call keeps nothing and still runs.
	It("refuses the page's chat and agents in incognito, and keeps no chat", func() {
		hash := allow(viewer)
		incognito := func(body any) *httptest.ResponseRecorder {
			req := s.request(viewer, http.MethodPost, sharedBase(viewer)+"/ai", body)
			req = req.WithContext(privacy.WithLevel(req.Context(), privacy.ZeroRetention))
			req.Header.Set("X-LocalAI-Page-Hash", hash)
			rec := httptest.NewRecorder()
			s.e.ServeHTTP(rec, req)
			return rec
		}
		rec := incognito(map[string]any{"kind": "chat", "request": map[string]any{"message": "secret", "model": "test-model"}})
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		Expect(code(rec)).To(Equal("no_access"))
		publish(pages.Grant{Kind: "agent", ID: agent, Mode: "author"})
		rec = incognito(map[string]any{"kind": "agent", "id": agent, "request": map[string]any{"message": "secret"}})
		Expect(code(rec)).To(Equal("no_access"))
		for _, u := range []string{viewer, "alice"} {
			Expect(sdkChats(u)).To(BeEmpty(), u)
		}
		rec = incognito(modelCall("test-model"))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
	})

	It("refuses an agent with no model of its own instead of borrowing one", func() {
		rec := s.do("alice", http.MethodPost, "/api/chats/agents", map[string]any{"name": "bare", "instructions": "help"})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		bare := decodeJSON(rec)["id"].(string)
		put("alice", "/users/alice/pages/todo/page.json", `{"title":"Todo","grants":[{"kind":"agent","id":"`+bare+`"}]}`)
		page := decodeJSON(s.do("alice", http.MethodGet, "/api/chats/pages/todo", nil))["page"].(map[string]any)
		rec = call("alice", "/api/chats/pages/todo", page["hash"].(string), map[string]any{"kind": "agent", "id": bare, "request": map[string]any{"message": "hi"}})
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable), rec.Body.String())
		Expect(code(rec)).To(Equal("unavailable"))
		Expect(sdkChats("alice")).To(BeEmpty())
	})
})
