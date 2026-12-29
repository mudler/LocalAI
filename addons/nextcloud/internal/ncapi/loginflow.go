// SPDX-License-Identifier: MIT
package ncapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits of what Login Flow v2 hands back.
const (
	maxPollToken   = 512
	maxLoginName   = 256
	maxAppPassword = 512
)

// PollPathSuffix ends the poll endpoint of Login Flow v2 whatever the prefix
// of the installation is (/login/v2/poll, /index.php/login/v2/poll).
const PollPathSuffix = "/login/v2/poll"

// Login is a Login Flow v2 that was started and waits for the person.
type Login struct {
	// LoginURL is the page the person opens in their browser to sign in
	// (with their second factor) and to grant access.
	LoginURL string
	// PollEndpoint and PollToken are what Poll needs. The token is valid for
	// 20 minutes and is a secret until the flow is done; nothing stores it.
	PollEndpoint string
	PollToken    string
}

// Credentials is the result of a flow the person approved.
type Credentials struct {
	// LoginName is the login the app password belongs to. Nextcloud wants the
	// same name used for the connection as the one used to approve it.
	LoginName string
	// AppPassword is the revocable app password. It is returned once by the
	// server and must be sealed by the caller; it is never part of an error.
	AppPassword string
}

// StartLogin begins Login Flow v2: an anonymous POST to /index.php/login/v2.
func (c *Client) StartLogin(ctx context.Context, srv Server) (Login, error) {
	if srv.Base == nil {
		return Login{}, ErrInvalid
	}
	u := srv.Base.JoinPath("index.php", "login", "v2")
	r, err := c.postForm(ctx, srv, u, nil)
	if err != nil {
		return Login{}, err
	}
	if r.Status != http.StatusOK {
		if r.Status == http.StatusNotFound || r.Status == http.StatusMethodNotAllowed {
			return Login{}, ErrNotNextcloud
		}
		return Login{}, failure(r)
	}
	var doc struct {
		Poll struct {
			Token    string `json:"token"`
			Endpoint string `json:"endpoint"`
		} `json:"poll"`
		Login string `json:"login"`
	}
	if json.Unmarshal(r.Body, &doc) != nil || doc.Poll.Token == "" || len(doc.Poll.Token) > maxPollToken || hasControl(doc.Poll.Token) {
		return Login{}, ErrNotNextcloud
	}
	ep, err := srv.PollEndpoint(doc.Poll.Endpoint)
	if err != nil {
		return Login{}, err
	}
	lu, err := srv.Within(doc.Login)
	if err != nil {
		return Login{}, err
	}
	return Login{LoginURL: lu.String(), PollEndpoint: ep.String(), PollToken: doc.Poll.Token}, nil
}

// PollEndpoint checks the address of the poll endpoint: on the server, under
// its prefix, and ending in /login/v2/poll. The poll token goes there, so a
// foreign address would hand the token to another host.
func (s Server) PollEndpoint(raw string) (*url.URL, error) {
	u, err := s.Within(raw)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(u.Path, PollPathSuffix) || u.RawQuery != "" {
		return nil, ErrForeignAddress
	}
	return u, nil
}

// Poll asks once whether the person approved. done is false while the person
// has not (Nextcloud answers 404 until then, and again after the flow ended
// or its 20 minutes ran out; the caller cannot tell those apart).
func (c *Client) Poll(ctx context.Context, srv Server, l Login) (creds Credentials, done bool, err error) {
	if l.PollToken == "" || len(l.PollToken) > maxPollToken || hasControl(l.PollToken) {
		return Credentials{}, false, ErrInvalid
	}
	ep, err := srv.PollEndpoint(l.PollEndpoint)
	if err != nil {
		return Credentials{}, false, err
	}
	r, err := c.postForm(ctx, srv, ep, url.Values{"token": {l.PollToken}})
	if err != nil {
		return Credentials{}, false, err
	}
	switch r.Status {
	case http.StatusNotFound:
		return Credentials{}, false, nil
	case http.StatusOK:
	default:
		return Credentials{}, false, failure(r)
	}
	var doc struct {
		LoginName   string `json:"loginName"`
		AppPassword string `json:"appPassword"`
	}
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	if dec.Decode(&doc) != nil {
		return Credentials{}, false, ErrNotNextcloud
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Credentials{}, false, ErrNotNextcloud
	}
	if doc.LoginName == "" || len(doc.LoginName) > maxLoginName || hasControl(doc.LoginName) ||
		doc.AppPassword == "" || len(doc.AppPassword) > maxAppPassword || hasControl(doc.AppPassword) || strings.ContainsAny(doc.AppPassword, " \"\\") {
		return Credentials{}, false, ErrNotNextcloud
	}
	// The "server" field of the answer is ignored on purpose: the connection
	// is to the address the person typed.
	return Credentials{LoginName: doc.LoginName, AppPassword: doc.AppPassword}, true, nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return !utf8.ValidString(s)
}
