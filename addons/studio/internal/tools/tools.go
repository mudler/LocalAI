// SPDX-License-Identifier: MIT

// Package tools serves the tools of the Studio add-on over the history store.
// Every tool is for the page of the add-on: the manifest marks them uiOnly, so
// no model, chat, agent or trigger is offered them. The owner of the history
// is the user the host put in the authority of the call; no argument can name
// another one.
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mudler/LocalAI/addons/studio/internal/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// Tool names. They are the entries of capabilities.tools in the manifest.
const (
	ToolHistoryList   = "ui-history-list"
	ToolHistoryPut    = "ui-history-put"
	ToolHistoryDelete = "ui-history-delete"
	ToolHistoryClear  = "ui-history-clear"
)

// MaxPut is the most entries one save carries. With entries of at most
// store.MaxEntryBytes it stays inside the payload bound of the host.
const MaxPut = 50

// Runtime is the add-on runtime over a store.
type Runtime struct {
	Store *store.Store
}

// New returns the runtime of the executable.
func New(st *store.Store) *Runtime { return &Runtime{Store: st} }

var _ contract.Runtime = (*Runtime)(nil)

var errNoTool = errors.New("this tool is not served by the studio add-on")

func (*Runtime) Preview(context.Context, contract.Envelope) (contract.Preview, error) {
	return contract.Preview{}, errNoTool
}

func (*Runtime) Apply(context.Context, contract.Envelope, contract.Revision) (contract.Receipt, error) {
	return contract.Receipt{}, errNoTool
}

func (*Runtime) Receipt(context.Context, string) (contract.Receipt, error) {
	return contract.Receipt{}, errNoTool
}

func (*Runtime) OpenOutput(context.Context, contract.Envelope, string) (io.ReadCloser, error) {
	return nil, errNoTool
}

var errArgs = errors.New("the arguments do not match the tool")

func args(raw []byte, v any) error {
	if protocol.DecodeArgs(raw, v) != nil {
		return errArgs
	}
	return nil
}

// CacheKey is the tag the page keeps its browser copy of the history under,
// so two people who share a browser never see each other's work. It is
// stable for an owner and does not reveal who the owner is.
func CacheKey(owner string) string {
	sum := sha256.Sum256([]byte("localai-studio-history:" + owner))
	return hex.EncodeToString(sum[:12])
}

// Read serves the tools of the page.
func (r *Runtime) Read(ctx context.Context, env contract.Envelope) (contract.Result, error) {
	tool, err := protocol.ToolOf(env)
	if err != nil {
		return contract.Result{}, err
	}
	owner := env.Authority.Actor.UserID
	raw := env.Request.Arguments
	var out any
	switch tool {
	case ToolHistoryList:
		out, err = r.list(ctx, owner, raw)
	case ToolHistoryPut:
		out, err = r.put(ctx, owner, raw, env.Request.KeepsContent())
	case ToolHistoryDelete:
		out, err = r.remove(ctx, owner, raw)
	case ToolHistoryClear:
		out, err = r.clear(ctx, owner, raw)
	default:
		return contract.Result{}, protocol.ErrNotFound
	}
	switch {
	case errors.Is(err, store.ErrInvalid), errors.Is(err, errArgs):
		// The page can correct this: say what was wrong, change nothing.
		return contract.Result{Payload: refusal(err)}, nil
	case err != nil:
		return contract.Result{}, err
	}
	return contract.Result{Payload: protocol.Payload(out)}, nil
}

func refusal(err error) json.RawMessage {
	return protocol.Payload(map[string]any{"ok": false, "error": reason(err)})
}

func reason(err error) string {
	return strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": ")
}

type tool struct {
	Tool string `json:"tool"`
}

func (r *Runtime) list(ctx context.Context, owner string, raw []byte) (any, error) {
	var a struct {
		tool
		Type  string `json:"type"`
		Limit int    `json:"limit"`
	}
	if err := args(raw, &a); err != nil {
		return nil, err
	}
	entries, deleted, err := r.Store.List(ctx, owner, a.Type, a.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "cacheKey": CacheKey(owner), "entries": entries, "deleted": deleted}, nil
}

type saved struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

type refused struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

type putResult struct {
	OK      bool      `json:"ok"`
	Saved   []saved   `json:"saved"`
	Deleted []string  `json:"deleted"`
	Refused []refused `json:"refused"`
}

// notKept is the reason of an entry that a zero-retention call sent.
const notKept = "not kept: the request is incognito with zero retention"

// put saves each entry on its own: one that was deleted or is not valid does
// not stop the others, and the answer says what became of each. A call of
// which nothing may be kept saves nothing and refuses every entry.
func (r *Runtime) put(ctx context.Context, owner string, raw []byte, keep bool) (any, error) {
	var a struct {
		tool
		Entries []struct {
			ID        string          `json:"id"`
			Type      string          `json:"type"`
			Entry     json.RawMessage `json:"entry"`
			CreatedAt int64           `json:"createdAt"`
			UpdatedAt int64           `json:"updatedAt"`
		} `json:"entries"`
	}
	if err := args(raw, &a); err != nil {
		return nil, err
	}
	if len(a.Entries) == 0 || len(a.Entries) > MaxPut {
		return nil, fmt.Errorf("%w: send 1 to %d entries", store.ErrInvalid, MaxPut)
	}
	out := putResult{OK: true, Saved: []saved{}, Deleted: []string{}, Refused: []refused{}}
	for _, in := range a.Entries {
		if !keep {
			out.Refused = append(out.Refused, refused{ID: in.ID, Error: notKept})
			continue
		}
		e, err := r.Store.Put(ctx, owner, store.Entry{ID: in.ID, Type: in.Type, Entry: in.Entry, CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt})
		switch {
		case errors.Is(err, store.ErrDeleted):
			out.Deleted = append(out.Deleted, in.ID)
		case errors.Is(err, store.ErrInvalid):
			out.Refused = append(out.Refused, refused{ID: in.ID, Error: reason(err)})
		case err != nil:
			return nil, err
		default:
			out.Saved = append(out.Saved, saved{ID: e.ID, Version: e.Version})
		}
	}
	return out, nil
}

func (r *Runtime) remove(ctx context.Context, owner string, raw []byte) (any, error) {
	var a struct {
		tool
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	if err := args(raw, &a); err != nil {
		return nil, err
	}
	if err := r.Store.Delete(ctx, owner, a.Type, a.ID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "deleted": a.ID}, nil
}

func (r *Runtime) clear(ctx context.Context, owner string, raw []byte) (any, error) {
	var a struct {
		tool
		Type   string `json:"type"`
		Before int64  `json:"before"`
	}
	if err := args(raw, &a); err != nil {
		return nil, err
	}
	if a.Before < 0 {
		return nil, fmt.Errorf("%w: before is negative", store.ErrInvalid)
	}
	n, err := r.Store.Clear(ctx, owner, a.Type, a.Before)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "cleared": n}, nil
}
