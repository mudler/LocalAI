// SPDX-License-Identifier: MIT

package script

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	"github.com/dop251/goja"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

var errNoTool = errors.New("script add-ons serve read tools only")

// Runtime serves the read tools of a script package. Every call runs in a
// fresh VM, so no state survives a call but what storage keeps.
type Runtime struct {
	pkg     *Package
	store   *store
	limits  Limits
	program *goja.Program
}

var _ contract.Runtime = (*Runtime)(nil)

// NewRuntime builds the runtime of pkg. dataDir is the data directory that the
// host gave the add-on.
func NewRuntime(pkg *Package, dataDir string, l Limits) *Runtime {
	return &Runtime{pkg: pkg, store: &store{dir: filepath.Join(dataDir, "storage")}, limits: l, program: pkg.program}
}

// Read runs the handler of the tool named in the request.
func (r *Runtime) Read(ctx context.Context, env contract.Envelope) (contract.Result, error) {
	name, err := protocol.ToolOf(env)
	if err != nil {
		return contract.Result{}, err
	}
	tool, ok := r.pkg.tools[name]
	if !ok {
		return contract.Result{}, protocol.ErrNotFound
	}
	var args map[string]any
	if raw := env.Request.Arguments; len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return contract.Result{}, protocol.ErrBadRequest
		}
	}
	delete(args, "tool")
	if args == nil {
		args = map[string]any{}
	}
	if err := validateArgs(tool.Schema, args); err != nil {
		return contract.Result{Payload: protocol.Payload(map[string]any{"ok": false, "error": err.Error()})}, nil
	}
	actor := map[string]any{"id": env.Authority.Actor.UserID, "mode": env.Authority.Actor.Mode}
	payload, logs, err := r.call(ctx, name, args, actor)
	if err != nil {
		// The script can be fixed by its author, so the answer says what failed.
		out := map[string]any{"ok": false, "error": "script error: " + err.Error()}
		if len(logs) > 0 {
			out["logs"] = logs
		}
		return contract.Result{Payload: protocol.Payload(out)}, nil
	}
	return contract.Result{Payload: payload}, nil
}

// call runs one handler and returns its JSON answer.
func (r *Runtime) call(ctx context.Context, name string, args, actor map[string]any) (json.RawMessage, []string, error) {
	c := &callCtx{storage: r.store, limits: r.limits, tools: map[string]Tool{}, handler: map[string]goja.Callable{}, actor: actor}
	vm := r.pkg.newVM(c)
	var payload json.RawMessage
	err := runBounded(ctx, vm, r.limits.Timeout, func() (err error) {
		if _, err = vm.RunProgram(r.program); err != nil {
			return err
		}
		h := c.handler[name]
		if h == nil {
			return errors.New("the script does not register " + name + " on a run")
		}
		a, err := parseJSON(vm, mustJSON(args))
		if err != nil {
			return err
		}
		cx := vm.NewObject()
		_ = cx.Set("actor", vm.ToValue(actor))
		res, err := h(goja.Undefined(), a, cx)
		if err != nil {
			return err
		}
		if res, err = settle(res); err != nil {
			return err
		}
		raw, err := stringify(vm, res)
		if err != nil {
			return err
		}
		if len(raw) > r.limits.PayloadBytes {
			return errors.New("the answer is too large")
		}
		payload = json.RawMessage(raw)
		return nil
	})
	if err != nil {
		return nil, c.logs, cleanErr(err)
	}
	return payload, c.logs, nil
}

// settle unwraps a promise the handler returned. goja has no event loop, so a
// promise that is still pending after the call is an error.
func settle(v goja.Value) (goja.Value, error) {
	if v == nil {
		return goja.Undefined(), nil
	}
	p, ok := v.Export().(*goja.Promise)
	if !ok {
		return v, nil
	}
	switch p.State() {
	case goja.PromiseStateFulfilled:
		return p.Result(), nil
	case goja.PromiseStateRejected:
		return nil, errors.New("promise rejected: " + p.Result().String())
	}
	return nil, errors.New("the handler returned a promise that did not settle; there is no timer or event loop")
}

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
