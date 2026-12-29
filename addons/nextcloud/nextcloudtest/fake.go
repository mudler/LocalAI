// SPDX-License-Identifier: MIT

// Package nextcloudtest is a fake of the part of a Nextcloud server that the
// Nextcloud add-on uses: Login Flow v2. Like jellyfintest, it keeps the calls
// so a test can see what was asked, and it can misbehave the way a hostile or
// broken server would: send the person or the poll token to another host,
// redirect, answer with an error or with a huge body.
package nextcloudtest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Server is a fake Nextcloud.
type Server struct {
	*httptest.Server

	mu    sync.Mutex
	flows map[string]*flow
	calls []Call

	// Prefix is the sub-directory Nextcloud is installed in, such as
	// "/nextcloud", or "".
	Prefix string
	// ForeignPoll and ForeignLogin replace the host of the poll endpoint and
	// of the login address in the answer of the init call.
	ForeignPoll, ForeignLogin string
	// Redirect makes every call answer 302 to this address.
	Redirect string
	// Status makes every call answer this status when it is not 0.
	Status int
	// Huge makes the init answer a body above the limit of the add-on.
	Huge bool
	// Garbage makes the poll answer 200 with a body that is not credentials.
	Garbage bool
	// ServerField is what the poll answer says in its "server" field.
	ServerField string
}

type flow struct {
	login, pass string
	approved    bool
	delivered   bool
}

// Call is one request the fake served.
type Call struct {
	Method    string
	Path      string
	UserAgent string
	Token     string
	Auth      string
}

func newServer(tls bool) *Server {
	s := &Server{flows: map[string]*flow{}}
	h := http.HandlerFunc(s.serve)
	if tls {
		s.Server = httptest.NewTLSServer(h)
	} else {
		s.Server = httptest.NewServer(h)
	}
	return s
}

// New starts a plain http fake.
func New() *Server { return newServer(false) }

// NewTLS starts an https fake with a self-signed certificate.
func NewTLS() *Server { return newServer(true) }

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Base is the address of the server with its prefix.
func (s *Server) Base() string { return s.URL + s.Prefix }

// Calls returns the requests served so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// Approve is the person granting access to the flow of a poll token.
func (s *Server) Approve(token, login, appPassword string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.flows[token]; f != nil {
		f.approved, f.login, f.pass = true, login, appPassword
	}
}

// LastToken is the poll token of the most recent flow.
func (s *Server) LastToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var last string
	for t := range s.flows {
		last = t
	}
	return last
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	s.calls = append(s.calls, Call{Method: r.Method, Path: r.URL.Path, UserAgent: r.UserAgent(), Token: r.PostForm.Get("token"), Auth: r.Header.Get("Authorization")})
	s.mu.Unlock()
	if s.Redirect != "" {
		http.Redirect(w, r, s.Redirect, http.StatusFound)
		return
	}
	if s.Status != 0 {
		if s.Status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "7")
		}
		w.WriteHeader(s.Status)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, s.Prefix)
	switch {
	case r.Method == http.MethodPost && p == "/index.php/login/v2":
		s.init(w)
	case r.Method == http.MethodPost && p == "/login/v2/poll":
		s.poll(w, r.PostForm.Get("token"))
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) init(w http.ResponseWriter) {
	if s.Huge {
		_, _ = w.Write([]byte(strings.Repeat("x", 2<<20)))
		return
	}
	tok := random()
	s.mu.Lock()
	s.flows[tok] = &flow{}
	s.mu.Unlock()
	poll, login := s.Base()+"/login/v2/poll", s.Base()+"/login/v2/flow/"+random()
	if s.ForeignPoll != "" {
		poll = s.ForeignPoll + "/login/v2/poll"
	}
	if s.ForeignLogin != "" {
		login = s.ForeignLogin + "/login/v2/flow/x"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"poll": map[string]string{"token": tok, "endpoint": poll}, "login": login})
}

// poll answers like Nextcloud: 404 until the person approved, then the
// credentials once, then 404 again.
func (s *Server) poll(w http.ResponseWriter, token string) {
	s.mu.Lock()
	f := s.flows[token]
	var out *flow
	if f != nil && f.approved && !f.delivered {
		f.delivered = true
		out = f
	}
	s.mu.Unlock()
	if out == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("[]"))
		return
	}
	if s.Garbage {
		_, _ = w.Write([]byte(`{"hello":"world"`))
		return
	}
	srv := s.ServerField
	if srv == "" {
		srv = s.Base()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"server": srv, "loginName": out.login, "appPassword": out.pass})
}
