// SPDX-License-Identifier: MIT

// Package paperlesstest is a fake of the part of the Paperless-ngx REST API
// that the Paperless add-on reads, like jellyfintest for Jellyfin. It checks
// the token and the API version of each call, keeps the calls so a test can
// see what was asked and with which header, answers a search with the
// __search_hit__ object of Paperless, and can answer with a redirect or an
// error status. Each token is one Paperless account, and a document of
// another account is hidden from it as Paperless hides it (404, notes 403).
package paperlesstest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Server is a fake Paperless-ngx server.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	tokens   map[string]string // token -> account
	calls    []Call
	failing  map[string]int // path prefix -> status
	redirect string         // when set, every call answers 302 to it

	Documents      []*Document
	Tags           []*Named
	DocumentTypes  []*Named
	Correspondents []*Named
}

// Call is one request the fake served.
type Call struct {
	Method string
	Path   string
	Query  string
	// Auth is the whole Authorization header.
	Auth string
	// Accept is the whole Accept header.
	Accept string
}

// Note is a note on a document.
type Note struct {
	ID      int
	Text    string
	Created string
	User    string
}

// Document is a document of the fake.
type Document struct {
	ID            int
	Title         string
	Content       string
	Created       string // date, as API version 9 and later give it
	Added         string // date and time
	Modified      string
	Correspondent int // 0 for none
	DocumentType  int // 0 for none
	Tags          []int
	ASN           int
	PageCount     int
	MimeType      string
	// FileName is the original file name; Path is where the file lies on the
	// server. The add-on must never pass either on.
	FileName string
	Path     string
	Notes    []Note
	// Owner is the account that sees the document; "" is every account,
	// as for a document without an owner in Paperless.
	Owner string
}

// Named is a tag, a document type or a correspondent.
type Named struct {
	ID   int
	Name string
}

// New starts a fake server.
func New() *Server {
	s := &Server{tokens: map[string]string{}, failing: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// AddToken lets token in as account.
func (s *Server) AddToken(token, account string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[token] = account
}

// Fail makes every call whose path starts with prefix answer status.
func (s *Server) Fail(prefix string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failing[prefix] = status
}

// RedirectTo makes every call answer a redirect to target.
func (s *Server) RedirectTo(target string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.redirect = target
}

// Calls returns the requests served so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, Call{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Accept: r.Header.Get("Accept")})
	if s.redirect != "" {
		http.Redirect(w, r, s.redirect, http.StatusFound)
		return
	}
	for p, st := range s.failing {
		if strings.HasPrefix(r.URL.Path, p) {
			write(w, st, map[string]string{"detail": "failing on purpose"})
			return
		}
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Token ")
	account, known := s.tokens[token]
	if !ok || !known {
		write(w, http.StatusUnauthorized, map[string]string{"detail": "Invalid token."})
		return
	}
	accept := r.Header.Get("Accept")
	if !strings.Contains(accept, "version=9") && !strings.Contains(accept, "version=10") {
		write(w, http.StatusNotAcceptable, map[string]string{"detail": "Invalid version in \"Accept\" header."})
		return
	}
	if r.Method != http.MethodGet {
		write(w, http.StatusMethodNotAllowed, map[string]string{"detail": "Method not allowed."})
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/") {
		// Django's APPEND_SLASH answers a redirect.
		http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "api" {
		write(w, http.StatusNotFound, map[string]string{"detail": "Not found."})
		return
	}
	q := r.URL.Query()
	switch {
	case len(parts) == 2 && parts[1] == "documents":
		s.listDocuments(w, r, account, q)
	case len(parts) == 3 && parts[1] == "documents":
		d := s.document(parts[2], account)
		if d == nil {
			write(w, http.StatusNotFound, map[string]string{"detail": "No Document matches the given query."})
			return
		}
		write(w, http.StatusOK, s.render(d, q.Get("fields"), nil))
	case len(parts) == 4 && parts[1] == "documents" && parts[3] == "notes":
		d := s.document(parts[2], "")
		if d == nil {
			write(w, http.StatusNotFound, map[string]string{"detail": "Not found."})
			return
		}
		if d.Owner != "" && d.Owner != account {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("Insufficient permissions to view notes"))
			return
		}
		write(w, http.StatusOK, notes(d))
	case len(parts) == 2 && parts[1] == "tags":
		s.listNamed(w, r, s.Tags, q)
	case len(parts) == 2 && parts[1] == "document_types":
		s.listNamed(w, r, s.DocumentTypes, q)
	case len(parts) == 2 && parts[1] == "correspondents":
		s.listNamed(w, r, s.Correspondents, q)
	default:
		write(w, http.StatusNotFound, map[string]string{"detail": "Not found."})
	}
}

func (s *Server) document(id, account string) *Document {
	n, err := strconv.Atoi(id)
	if err != nil {
		return nil
	}
	for _, d := range s.Documents {
		if d.ID == n && (account == "" || d.Owner == "" || d.Owner == account) {
			return d
		}
	}
	return nil
}

func notes(d *Document) []map[string]any {
	out := []map[string]any{}
	for _, n := range d.Notes {
		out = append(out, map[string]any{"id": n.ID, "note": n.Text, "format": "plain", "created": n.Created,
			"user": map[string]any{"id": 7, "username": n.User, "first_name": "", "last_name": ""}})
	}
	return out
}

func nullable(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

// render is a document as the API gives it, cut to fields when it is set.
func (s *Server) render(d *Document, fields string, hit map[string]any) map[string]any {
	all := map[string]any{
		"id": d.ID, "title": d.Title, "content": d.Content, "created": d.Created, "created_date": d.Created,
		"added": d.Added, "modified": d.Modified, "correspondent": nullable(d.Correspondent),
		"document_type": nullable(d.DocumentType), "storage_path": 3, "tags": append([]int{}, d.Tags...),
		"archive_serial_number": nullable(d.ASN), "page_count": d.PageCount, "mime_type": d.MimeType,
		"original_file_name": d.FileName, "archived_file_name": d.FileName, "owner": 7,
		"notes": notes(d), "custom_fields": []any{}, "media_path": d.Path,
	}
	out := all
	if fields != "" {
		out = map[string]any{}
		for _, f := range strings.Split(fields, ",") {
			if v, ok := all[f]; ok {
				out[f] = v
			}
		}
	}
	if hit != nil {
		out["__search_hit__"] = hit
	}
	return out
}

func page(q map[string][]string) (int, int) {
	get := func(k string, def int) int {
		if v, ok := q[k]; ok && len(v) > 0 {
			if n, err := strconv.Atoi(v[0]); err == nil && n > 0 {
				return n
			}
		}
		return def
	}
	return get("page", 1), get("page_size", 25)
}

func ids(v string) []int {
	var out []int
	for _, p := range strings.Split(v, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func (s *Server) next(r *http.Request, p, size, count int) any {
	if p*size >= count {
		return nil
	}
	q := r.URL.Query()
	q.Set("page", strconv.Itoa(p+1))
	return "http://" + r.Host + r.URL.Path + "?" + q.Encode()
}

func (s *Server) listDocuments(w http.ResponseWriter, r *http.Request, account string, q map[string][]string) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	query := strings.ToLower(strings.TrimSpace(get("query")))
	var words []string
	if query != "" {
		words = strings.Fields(query)
	}
	var docs []*Document
	for _, d := range s.Documents {
		if d.Owner != "" && d.Owner != account {
			continue
		}
		if c := get("correspondent__id"); c != "" && strconv.Itoa(d.Correspondent) != c {
			continue
		}
		if t := get("document_type__id"); t != "" && strconv.Itoa(d.DocumentType) != t {
			continue
		}
		if t := get("tags__id__all"); t != "" {
			ok := true
			for _, id := range ids(t) {
				ok = ok && slices.Contains(d.Tags, id)
			}
			if !ok {
				continue
			}
		}
		if words != nil {
			text := strings.ToLower(d.Title + " " + d.Content)
			ok := true
			for _, w := range words {
				ok = ok && strings.Contains(text, w)
			}
			if !ok {
				continue
			}
		}
		docs = append(docs, d)
	}
	if get("ordering") == "-added" {
		sort.SliceStable(docs, func(i, j int) bool { return docs[i].Added > docs[j].Added })
	}
	p, size := page(q)
	count := len(docs)
	start := min((p-1)*size, count)
	end := min(start+size, count)
	results := []map[string]any{}
	for i, d := range docs[start:end] {
		var hit map[string]any
		if words != nil {
			hit = map[string]any{"score": 1.0 / float64(start+i+1), "rank": start + i + 1,
				"highlights": highlight(d.Content, words[0]), "note_highlights": nil}
		}
		results = append(results, s.render(d, get("fields"), hit))
	}
	write(w, http.StatusOK, map[string]any{"count": count, "next": s.next(r, p, size, count), "previous": nil, "results": results})
}

// highlight is the excerpt of Paperless: some words around the first match,
// the match in a span.
func highlight(content, word string) string {
	low := strings.ToLower(content)
	i := strings.Index(low, word)
	if i < 0 {
		return ""
	}
	from, to := max(i-40, 0), min(i+len(word)+40, len(content))
	return content[from:i] + `<span class="match">` + content[i:i+len(word)] + `</span>` + content[i+len(word):to]
}

func (s *Server) listNamed(w http.ResponseWriter, r *http.Request, all []*Named, q map[string][]string) {
	var in []int
	if v := q["id__in"]; len(v) > 0 {
		in = ids(v[0])
	}
	name := ""
	if v := q["name__icontains"]; len(v) > 0 {
		name = strings.ToLower(v[0])
	}
	var list []*Named
	for _, n := range all {
		if in != nil && !slices.Contains(in, n.ID) {
			continue
		}
		if name != "" && !strings.Contains(strings.ToLower(n.Name), name) {
			continue
		}
		list = append(list, n)
	}
	p, size := page(q)
	count := len(list)
	start := min((p-1)*size, count)
	end := min(start+size, count)
	results := []map[string]any{}
	for _, n := range list[start:end] {
		results = append(results, map[string]any{"id": n.ID, "name": n.Name, "slug": strings.ToLower(n.Name), "document_count": 1, "owner": 7})
	}
	write(w, http.StatusOK, map[string]any{"count": count, "next": s.next(r, p, size, count), "previous": nil, "results": results})
}
