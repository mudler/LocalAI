// SPDX-License-Identifier: MIT

// Package slacktest is a fake Slack for tests: the Web API methods that the
// Slack add-on calls, the downloads of files, and Socket Mode over a
// websocket. A test registers apps, pushes events and reads what the bot
// posted. Nothing leaves the process.
package slacktest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// App is one Slack app with its bot.
type App struct {
	Bot, AppToken string
	UserID, User  string
	BotID, Team   string
	TeamID        string
	// URL is the workspace address that auth.test returns, such as
	// https://acme.slack.com/. Empty: auth.test returns none.
	URL string
}

// Post is a message that a bot posted or edited.
type Post struct {
	Token, Channel, Thread, Text, TS string
	// Edited is set for chat.update.
	Edited bool
	// Deleted is set for chat.delete: the message TS is gone.
	Deleted bool
}

// Server is the fake. Its zero value is not usable: call New.
type Server struct {
	srv *httptest.Server
	// URL is the base of the Web API, for transport.API.BaseURL.
	URL string
	// FilesHost is the host of the downloads, for transport.API.FilesHost.
	FilesHost string

	mu       sync.Mutex
	apps     map[string]*App // by bot token and by app token
	tickets  map[string]string
	conns    map[string][]*conn // by app token
	pending  map[string][]any
	posts    []Post
	acks     []string
	users    map[string]map[string]any
	files    map[string]file
	uploads  map[string]*Upload // by file ID, from getUploadURLExternal on
	refuse   map[string]string
	limit    map[string]int
	calls    map[string]int
	thread   map[string][]map[string]any // by channel and thread: the messages conversations.replies returns
	failing  map[string]string           // method -> error code, once
	failN    map[string]failure          // method -> error code, a number of times
	channels map[string][]Channel        // by bot token: what users.conversations returns
	needs    map[string]string           // method -> scope that is missing
	stall    map[string]time.Duration    // method -> wait before the answer
	pageSize int
	seq      int
	links    int
	upgrader websocket.Upgrader
}

// Channel is a conversation that a bot is a member of.
type Channel struct {
	ID, Name string
	Private  bool
}

// Upload is a file that a bot uploaded with files.getUploadURLExternal and
// shared with files.completeUploadExternal.
type Upload struct {
	Token, ID, Name, Title string
	Length                 int
	Data                   []byte
	// Channel and Thread are set once the upload is complete.
	Channel, Thread string
	Complete        bool
}

type file struct {
	name, mime string
	data       []byte
}

type conn struct {
	mu sync.Mutex
	ws *websocket.Conn
}

func (c *conn) send(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ws.WriteJSON(v)
}

// New starts a fake Slack. Close it when the test ends.
func New() *Server {
	s := &Server{apps: map[string]*App{}, tickets: map[string]string{}, conns: map[string][]*conn{}, pending: map[string][]any{},
		users: map[string]map[string]any{}, files: map[string]file{}, uploads: map[string]*Upload{}, refuse: map[string]string{}, limit: map[string]int{}, calls: map[string]int{}, thread: map[string][]map[string]any{}, failing: map[string]string{}, failN: map[string]failure{},
		channels: map[string][]Channel{}, needs: map[string]string{}, stall: map[string]time.Duration{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", s.api)
	mux.HandleFunc("/link", s.link)
	mux.HandleFunc("/files/", s.download)
	mux.HandleFunc("/upload/", s.upload)
	s.srv = httptest.NewServer(mux)
	s.URL = s.srv.URL + "/api"
	u, _ := url.Parse(s.srv.URL)
	s.FilesHost = u.Host
	return s
}

// Close stops the server and its links.
func (s *Server) Close() {
	s.mu.Lock()
	for _, cs := range s.conns {
		for _, c := range cs {
			_ = c.ws.Close()
		}
	}
	s.mu.Unlock()
	s.srv.Close()
}

// AddApp registers an app. Socket Mode is on unless the test turns it off.
func (s *Server) AddApp(a App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.UserID == "" {
		a.UserID = "UBOT"
	}
	if a.User == "" {
		a.User = "localai"
	}
	if a.TeamID == "" {
		a.TeamID = "T1"
	}
	if a.Team == "" {
		a.Team = "Test team"
	}
	s.apps[a.Bot] = &a
	s.apps[a.AppToken] = &a
}

// AddUser registers a person of the workspace.
func (s *Server) AddUser(id, name, real string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[id] = map[string]any{"id": id, "name": name, "profile": map[string]any{"real_name": real, "display_name": ""}}
}

// AddThreadMessage appends a message to a thread, as conversations.replies
// returns it. The first message of a thread is its parent: ts equals thread.
// fields are the keys of a Slack message, such as user, text, files or bot_id;
// ts and thread_ts are set here.
func (s *Server) AddThreadMessage(channel, thread, ts string, fields map[string]any) {
	m := map[string]any{"type": "message", "ts": ts, "thread_ts": thread}
	for k, v := range fields {
		m[k] = v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thread[channel+"\x00"+thread] = append(s.thread[channel+"\x00"+thread], m)
}

// FailOnce makes the next call of a method answer ok:false with code.
func (s *Server) FailOnce(method, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failing[method] = code
}

type failure struct {
	code string
	n    int
}

// FailTimes makes the next n calls of a method answer ok:false with code. A
// call that FailOnce or a refusal already fails does not count.
func (s *Server) FailTimes(method, code string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failN[method] = failure{code, n}
}

// AddFile registers a file that a message can carry.
func (s *Server) AddFile(id, name, mime string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[id] = file{name: name, mime: mime, data: data}
}

// Refuse makes every method answer a token with the Slack error code (such
// as invalid_auth). An empty code stops it.
func (s *Server) Refuse(token, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == "" {
		delete(s.refuse, token)
		return
	}
	s.refuse[token] = code
}

// RateLimitOnce makes the next call of a method answer 429 with Retry-After.
func (s *Server) RateLimitOnce(method string, seconds int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limit[method] = seconds
}

// AddChannel makes the bot of a token a member of a channel.
func (s *Server) AddChannel(token string, c Channel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels[token] = append(s.channels[token], c)
}

// PageSize bounds one page of users.conversations. Zero: the limit asked for.
func (s *Server) PageSize(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pageSize = n
}

// MissingScope makes a method answer missing_scope, naming the scope it needs.
func (s *Server) MissingScope(method, scope string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.needs[method] = scope
}

// Stall makes each call of a method wait d, or until the caller gives up.
func (s *Server) Stall(method string, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stall[method] = d
}

// conversations pages the channels of the bot. The cursor is the index of the
// first channel of the page.
func (s *Server) conversations(w http.ResponseWriter, r *http.Request, token string) {
	types := r.Form.Get("types")
	if types != "public_channel,private_channel" && types != "public_channel" {
		s.reply(w, map[string]any{"ok": false, "error": "invalid_types"})
		return
	}
	s.mu.Lock()
	all, size := s.channels[token], s.pageSize
	s.mu.Unlock()
	if types == "public_channel" {
		all = slices.DeleteFunc(slices.Clone(all), func(c Channel) bool { return c.Private })
	}
	if limit, err := strconv.Atoi(r.Form.Get("limit")); err == nil && (size == 0 || limit < size) {
		size = limit
	}
	from, _ := strconv.Atoi(r.Form.Get("cursor"))
	from = min(max(from, 0), len(all))
	to, next := len(all), ""
	if size > 0 && from+size < len(all) {
		to = from + size
		next = strconv.Itoa(to)
	}
	out := []map[string]any{}
	for _, c := range all[from:to] {
		out = append(out, map[string]any{"id": c.ID, "name": c.Name, "is_private": c.Private})
	}
	s.reply(w, map[string]any{"ok": true, "channels": out, "response_metadata": map[string]any{"next_cursor": next}})
}

// Calls is how many times a method was called.
func (s *Server) Calls(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[method]
}

// Links is how many Socket Mode links were opened.
func (s *Server) Links() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.links
}

// Connected tells whether an app has an open link.
func (s *Server) Connected(appToken string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns[appToken]) > 0
}

// Push sends an event to the app over Socket Mode, or keeps it until a link
// opens. It returns the event ID.
func (s *Server) Push(appToken string, ev map[string]any) string {
	s.mu.Lock()
	s.seq++
	id := fmt.Sprintf("Ev%04d", s.seq)
	s.mu.Unlock()
	s.PushEnvelope(appToken, id, ev)
	return id
}

// PushEnvelope sends an event with a given event ID, as Slack does when it
// sends an event again.
func (s *Server) PushEnvelope(appToken, eventID string, ev map[string]any) {
	s.mu.Lock()
	s.seq++
	env := map[string]any{"envelope_id": fmt.Sprintf("env-%d", s.seq), "type": "events_api", "accepts_response_payload": false,
		"payload": map[string]any{"type": "event_callback", "event_id": eventID, "team_id": "T1", "event": ev}}
	cs := s.conns[appToken]
	if len(cs) == 0 {
		s.pending[appToken] = append(s.pending[appToken], env)
		s.mu.Unlock()
		return
	}
	c := cs[len(cs)-1]
	s.mu.Unlock()
	_ = c.send(env)
}

// Disconnect sends a disconnect frame with a reason (refresh_requested,
// link_disabled) on the links of an app.
func (s *Server) Disconnect(appToken, reason string) {
	s.mu.Lock()
	cs := append([]*conn(nil), s.conns[appToken]...)
	s.mu.Unlock()
	for _, c := range cs {
		_ = c.send(map[string]any{"type": "disconnect", "reason": reason})
	}
}

// Acks are the envelope IDs that the bot acknowledged.
func (s *Server) Acks() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.acks...)
}

// Posts are the messages that a bot token posted or edited, in order.
func (s *Server) Posts(token string) []Post {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Post
	for _, p := range s.posts {
		if p.Token == token {
			out = append(out, p)
		}
	}
	return out
}

// Uploads are the complete uploads of a bot token, in order.
func (s *Server) Uploads(token string) []Upload {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Upload
	for _, u := range s.uploadOrder() {
		if u.Token == token && u.Complete {
			out = append(out, *u)
		}
	}
	return out
}

func (s *Server) uploadOrder() []*Upload {
	out := make([]*Upload, 0, len(s.uploads))
	for _, u := range s.uploads {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// upload takes the bytes of a file at the address that
// files.getUploadURLExternal gave. The address is the authority: it carries
// no token.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.uploads[strings.TrimPrefix(r.URL.Path, "/upload/")]
	if !ok || r.Method != http.MethodPost || r.Header.Get("Authorization") != "" {
		http.Error(w, "bad upload", http.StatusBadRequest)
		return
	}
	u.Data = data
	_, _ = w.Write([]byte("OK - " + strconv.Itoa(len(data))))
}

func (s *Server) reply(w http.ResponseWriter, v map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	_ = r.ParseForm()
	token := bearer(r)
	s.mu.Lock()
	s.calls[method]++
	if sec, ok := s.limit[method]; ok {
		delete(s.limit, method)
		s.mu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(sec))
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	code := s.refuse[token]
	if once, ok := s.failing[method]; ok {
		delete(s.failing, method)
		code = once
	} else if f, ok := s.failN[method]; ok && f.n > 0 && code == "" {
		f.n--
		s.failN[method] = f
		code = f.code
	}
	app := s.apps[token]
	need, wait := s.needs[method], s.stall[method]
	s.mu.Unlock()
	if wait > 0 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(wait):
		}
	}
	switch {
	case code != "":
		s.reply(w, map[string]any{"ok": false, "error": code})
		return
	case token == "":
		s.reply(w, map[string]any{"ok": false, "error": "not_authed"})
		return
	case app == nil:
		s.reply(w, map[string]any{"ok": false, "error": "invalid_auth"})
		return
	}
	isApp := token == app.AppToken
	if (method == "apps.connections.open") != isApp {
		s.reply(w, map[string]any{"ok": false, "error": "not_allowed_token_type"})
		return
	}
	// Without groups:read, Slack still lists the public channels alone.
	if need != "" && !(method == "users.conversations" && need == "groups:read" && r.Form.Get("types") == "public_channel") {
		s.reply(w, map[string]any{"ok": false, "error": "missing_scope", "needed": need, "provided": "chat:write"})
		return
	}
	switch method {
	case "users.conversations":
		s.conversations(w, r, token)
	case "auth.test":
		s.reply(w, map[string]any{"ok": true, "user_id": app.UserID, "user": app.User, "bot_id": app.BotID, "team_id": app.TeamID, "team": app.Team, "url": app.URL})
	case "apps.connections.open":
		s.mu.Lock()
		s.seq++
		ticket := fmt.Sprintf("ticket-%d", s.seq)
		s.tickets[ticket] = app.AppToken
		s.mu.Unlock()
		s.reply(w, map[string]any{"ok": true, "url": "ws" + strings.TrimPrefix(s.srv.URL, "http") + "/link?ticket=" + ticket})
	case "chat.postMessage", "chat.update":
		channel, text := r.Form.Get("channel"), r.Form.Get("text")
		if channel == "" || text == "" {
			s.reply(w, map[string]any{"ok": false, "error": "no_text"})
			return
		}
		s.mu.Lock()
		ts := r.Form.Get("ts")
		if method == "chat.postMessage" {
			s.seq++
			ts = fmt.Sprintf("%d.%06d", time.Now().Unix(), s.seq)
		}
		thread := r.Form.Get("thread_ts")
		if method == "chat.update" {
			// An edit keeps the thread of the message it edits.
			for _, p := range s.posts {
				if p.TS == ts && p.Channel == channel {
					thread = p.Thread
				}
			}
		}
		s.posts = append(s.posts, Post{Token: token, Channel: channel, Thread: thread, Text: text, TS: ts, Edited: method == "chat.update"})
		s.mu.Unlock()
		s.reply(w, map[string]any{"ok": true, "channel": channel, "ts": ts})
	case "chat.delete":
		channel, ts := r.Form.Get("channel"), r.Form.Get("ts")
		s.mu.Lock()
		found := false
		for _, p := range s.posts {
			if p.TS == ts && p.Channel == channel && p.Token == token && !p.Deleted {
				found = true
			}
		}
		if found {
			s.posts = append(s.posts, Post{Token: token, Channel: channel, TS: ts, Deleted: true})
		}
		s.mu.Unlock()
		if !found {
			s.reply(w, map[string]any{"ok": false, "error": "message_not_found"})
			return
		}
		s.reply(w, map[string]any{"ok": true, "channel": channel, "ts": ts})
	case "conversations.replies":
		s.replies(w, r)
	case "users.info":
		s.mu.Lock()
		u, ok := s.users[r.Form.Get("user")]
		s.mu.Unlock()
		if !ok {
			s.reply(w, map[string]any{"ok": false, "error": "user_not_found"})
			return
		}
		s.reply(w, map[string]any{"ok": true, "user": u})
	case "files.info":
		id := r.Form.Get("file")
		s.mu.Lock()
		f, ok := s.files[id]
		s.mu.Unlock()
		if !ok {
			s.reply(w, map[string]any{"ok": false, "error": "file_not_found"})
			return
		}
		s.reply(w, map[string]any{"ok": true, "file": map[string]any{"id": id, "name": f.name, "mimetype": f.mime, "size": len(f.data),
			"url_private_download": s.srv.URL + "/files/" + id}})
	case "files.getUploadURLExternal":
		name := r.Form.Get("filename")
		length, err := strconv.Atoi(r.Form.Get("length"))
		if name == "" || err != nil || length < 1 {
			s.reply(w, map[string]any{"ok": false, "error": "invalid_arguments"})
			return
		}
		s.mu.Lock()
		s.seq++
		id := fmt.Sprintf("FUP%06d", s.seq)
		s.uploads[id] = &Upload{Token: token, ID: id, Name: name, Length: length}
		s.mu.Unlock()
		s.reply(w, map[string]any{"ok": true, "upload_url": s.srv.URL + "/upload/" + id, "file_id": id})
	case "files.completeUploadExternal":
		var files []struct{ ID, Title string }
		if json.Unmarshal([]byte(r.Form.Get("files")), &files) != nil || len(files) == 0 {
			s.reply(w, map[string]any{"ok": false, "error": "invalid_arguments"})
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, f := range files {
			u, ok := s.uploads[f.ID]
			if !ok || u.Token != token || len(u.Data) != u.Length {
				s.reply(w, map[string]any{"ok": false, "error": "file_not_found"})
				return
			}
			u.Title, u.Channel, u.Thread, u.Complete = f.Title, r.Form.Get("channel_id"), r.Form.Get("thread_ts"), true
		}
		s.reply(w, map[string]any{"ok": true, "files": files})
	default:
		s.reply(w, map[string]any{"ok": false, "error": "unknown_method"})
	}
}

// replies answers conversations.replies: the messages of a thread, oldest
// first, those before latest when it is given, a page of limit messages from
// the cursor on.
func (s *Server) replies(w http.ResponseWriter, r *http.Request) {
	channel, thread := r.Form.Get("channel"), r.Form.Get("ts")
	s.mu.Lock()
	all := append([]map[string]any(nil), s.thread[channel+"\x00"+thread]...)
	s.mu.Unlock()
	if len(all) == 0 {
		s.reply(w, map[string]any{"ok": false, "error": "thread_not_found"})
		return
	}
	if latest, err := strconv.ParseFloat(r.Form.Get("latest"), 64); err == nil {
		kept := all[:0:0]
		for _, m := range all {
			if t, _ := strconv.ParseFloat(m["ts"].(string), 64); t < latest {
				kept = append(kept, m)
			}
		}
		all = kept
	}
	limit, _ := strconv.Atoi(r.Form.Get("limit"))
	if limit < 1 || limit > 1000 {
		limit = 100
	}
	from, _ := strconv.Atoi(r.Form.Get("cursor"))
	from = min(max(from, 0), len(all))
	to := min(from+limit, len(all))
	out := map[string]any{"ok": true, "messages": all[from:to], "has_more": to < len(all)}
	if to < len(all) {
		out["response_metadata"] = map[string]any{"next_cursor": strconv.Itoa(to)}
	}
	s.reply(w, out)
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	app := s.apps[bearer(r)]
	f, ok := s.files[strings.TrimPrefix(r.URL.Path, "/files/")]
	s.mu.Unlock()
	if app == nil || bearer(r) != app.Bot {
		// Slack answers its sign-in page to a request without a token.
		_, _ = w.Write([]byte("<!DOCTYPE html><html></html>"))
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.mime)
	_, _ = w.Write(f.data)
}

func (s *Server) link(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	appToken, ok := s.tickets[r.URL.Query().Get("ticket")]
	delete(s.tickets, r.URL.Query().Get("ticket"))
	s.mu.Unlock()
	if !ok {
		http.Error(w, "bad ticket", http.StatusUnauthorized)
		return
	}
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &conn{ws: ws}
	if c.send(map[string]any{"type": "hello", "num_connections": 1}) != nil {
		_ = ws.Close()
		return
	}
	s.mu.Lock()
	s.links++
	s.conns[appToken] = append(s.conns[appToken], c)
	pending := s.pending[appToken]
	delete(s.pending, appToken)
	s.mu.Unlock()
	for _, env := range pending {
		_ = c.send(env)
	}
	defer func() {
		s.mu.Lock()
		cs := s.conns[appToken]
		for i, x := range cs {
			if x == c {
				s.conns[appToken] = append(cs[:i:i], cs[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
		_ = ws.Close()
	}()
	for {
		var ack struct {
			EnvelopeID string `json:"envelope_id"`
		}
		if err := ws.ReadJSON(&ack); err != nil {
			return
		}
		s.mu.Lock()
		s.acks = append(s.acks, ack.EnvelopeID)
		s.mu.Unlock()
	}
}

// DM is the event of a direct message from a person.
func DM(channel, user, text string) map[string]any {
	return map[string]any{"type": "message", "channel_type": "im", "channel": channel, "user": user, "text": text, "ts": ts()}
}

// Mention is the event of a mention of the bot in a channel. thread is empty
// for a mention outside a thread.
func Mention(channel, user, botUser, text, thread string) map[string]any {
	ev := map[string]any{"type": "app_mention", "channel": channel, "user": user, "text": "<@" + botUser + "> " + text, "ts": ts()}
	if thread != "" {
		ev["thread_ts"] = thread
	}
	return ev
}

// Reply is the event of a message in a thread of a channel, without a mention.
func Reply(channel, user, text, thread string) map[string]any {
	return map[string]any{"type": "message", "channel_type": "channel", "channel": channel, "user": user, "text": text, "ts": ts(), "thread_ts": thread}
}

var tsSeq struct {
	sync.Mutex
	n int
}

func ts() string {
	tsSeq.Lock()
	defer tsSeq.Unlock()
	tsSeq.n++
	return fmt.Sprintf("%d.%06d", time.Now().Unix(), tsSeq.n)
}
