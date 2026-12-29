// SPDX-License-Identifier: MIT

// Package tools is the runtime of the Nextcloud add-on. In stage 1 it has two
// tools, both for the add-on's own page and offered to no model: login-start
// and login-poll, the two halves of Login Flow v2. The page opens the login
// address in the browser of the person, polls, and on success hands the sealed
// record to the host as the credential of the connection.
//
// The add-on keeps no state: the poll token travels in the page between the
// two calls, lives 20 minutes at Nextcloud and is checked on every call. It
// asks for no password, and the only secret it ever produces, the app
// password, is returned to the page once inside the record, never logged and
// never part of an error.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/addons/nextcloud/internal/account"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/ncapi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/idle"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// The tools of the manifest.
const (
	ToolLoginStart = "login-start"
	ToolLoginPoll  = "login-poll"
)

// ReadTools lists the read tools.
func ReadTools() []string { return []string{ToolLoginStart, ToolLoginPoll} }

// Declared is everything the manifest lists under capabilities.tools.
func Declared() []string { return ReadTools() }

// Runtime serves the tools. The connector route is the platform package's.
type Runtime struct {
	idle.Runtime
	API *ncapi.Client
}

// New returns the runtime over api.
func New(api *ncapi.Client) *Runtime { return &Runtime{API: api} }

var _ contract.Runtime = (*Runtime)(nil)

// bad is a refusal of the request with a short, fixed reason. The reason
// reaches the page, so it never holds text from the server or a secret.
func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", protocol.ErrBadRequest, fmt.Sprintf(format, a...))
}

// Notice is carried by the start result.
const Notice = "Open the address in your browser, sign in to Nextcloud (with your second factor if it asks) and grant access. The add-on never sees your account password."

type startResult struct {
	Status       string `json:"status"`
	Server       string `json:"server"`
	LoginURL     string `json:"loginUrl"`
	PollEndpoint string `json:"pollEndpoint"`
	PollToken    string `json:"pollToken"`
	// ExpiresInSeconds is the life of the flow at Nextcloud (20 minutes).
	ExpiresInSeconds int    `json:"expiresInSeconds"`
	Plain            bool   `json:"plainHttp,omitempty"`
	Notice           string `json:"notice"`
}

type pollResult struct {
	Status string `json:"status"`
	// Server is the key the connection is listed under: the address the
	// person typed, with its pin.
	Server   string `json:"server,omitempty"`
	Username string `json:"username,omitempty"`
	// Credential is the sealed record, for the page to give to the host. It
	// holds the app password.
	Credential string `json:"credential,omitempty"`
}

// FlowLifetimeSeconds is how long Nextcloud keeps a Login Flow v2 token.
const FlowLifetimeSeconds = 20 * 60

// Read serves a tool.
func (r *Runtime) Read(ctx context.Context, env contract.Envelope) (contract.Result, error) {
	var args map[string]json.RawMessage
	if json.Unmarshal(env.Request.Arguments, &args) != nil {
		return contract.Result{}, bad("the arguments are not an object")
	}
	var tool string
	if json.Unmarshal(args["tool"], &tool) != nil {
		return contract.Result{}, bad("no tool")
	}
	delete(args, "tool")
	var data any
	var err error
	switch tool {
	case ToolLoginStart:
		data, err = r.loginStart(ctx, args)
	case ToolLoginPoll:
		data, err = r.loginPoll(ctx, args)
	default:
		return contract.Result{}, bad("unknown tool")
	}
	if err != nil {
		return contract.Result{}, translate(err)
	}
	b, err := json.Marshal(data)
	if err != nil {
		return contract.Result{}, err
	}
	return contract.Result{Payload: b}, nil
}

func str(args map[string]json.RawMessage, name string) string {
	var s string
	_ = json.Unmarshal(args[name], &s)
	return s
}

// strictArgs refuses an argument the tool does not take.
func strictArgs(args map[string]json.RawMessage, allowed ...string) error {
	for k := range args {
		ok := false
		for _, a := range allowed {
			ok = ok || a == k
		}
		if !ok {
			return bad("unknown argument %q", k)
		}
	}
	return nil
}

func (r *Runtime) loginStart(ctx context.Context, args map[string]json.RawMessage) (any, error) {
	if err := strictArgs(args, "server"); err != nil {
		return nil, err
	}
	srv, err := ncapi.ParseServer(str(args, "server"))
	if err != nil {
		return nil, bad("%s", err.Error())
	}
	l, err := r.API.StartLogin(ctx, srv)
	if err != nil {
		return nil, err
	}
	return startResult{Status: "started", Server: srv.Key(), LoginURL: l.LoginURL, PollEndpoint: l.PollEndpoint,
		PollToken: l.PollToken, ExpiresInSeconds: FlowLifetimeSeconds, Plain: srv.Plain(), Notice: Notice}, nil
}

func (r *Runtime) loginPoll(ctx context.Context, args map[string]json.RawMessage) (any, error) {
	if err := strictArgs(args, "server", "pollEndpoint", "pollToken"); err != nil {
		return nil, err
	}
	srv, err := ncapi.ParseServer(str(args, "server"))
	if err != nil {
		return nil, bad("%s", err.Error())
	}
	c, done, err := r.API.Poll(ctx, srv, ncapi.Login{PollEndpoint: str(args, "pollEndpoint"), PollToken: str(args, "pollToken")})
	if err != nil {
		return nil, err
	}
	if !done {
		return pollResult{Status: "pending"}, nil
	}
	rec, err := account.Account{Server: srv.Key(), Username: c.LoginName, AppPassword: c.AppPassword}.Encode()
	if err != nil {
		return nil, bad("Nextcloud issued a login that this add-on cannot keep")
	}
	return pollResult{Status: "done", Server: srv.Key(), Username: c.LoginName, Credential: rec}, nil
}

// translate maps an error of the API to what the protocol sends. A refusal
// keeps a fixed sentence; a limit keeps its wait; an outage stays one.
func translate(err error) error {
	var limited *contract.ErrRateLimited
	switch {
	case errors.As(err, &limited):
		return limited
	case errors.Is(err, protocol.ErrBadRequest), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, ncapi.ErrUnavailable):
		return err
	}
	return bad("%s", ncapi.Describe(err))
}
