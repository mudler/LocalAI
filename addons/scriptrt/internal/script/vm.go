// SPDX-License-Identifier: MIT

package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dop251/goja"
)

// Limits bound one call of a script.
type Limits struct {
	// Timeout is the wall clock of one call, enforced with VM interrupt.
	Timeout time.Duration
	// StackDepth is the call stack depth of the VM.
	StackDepth int
	// PayloadBytes bounds the JSON answer of a tool.
	PayloadBytes int
	// LogLines bounds the log lines of one call.
	LogLines int
}

// DefaultLimits are the limits of a read tool.
func DefaultLimits() Limits {
	return Limits{Timeout: 5 * time.Second, StackDepth: 256, PayloadBytes: 1 << 20, LogLines: 100}
}

// ErrTimeout is the error of a call that ran out of time.
var ErrTimeout = errors.New("the script ran out of time")

// callCtx is what the bindings of one VM need.
type callCtx struct {
	storage *store
	limits  Limits
	logs    []string
	tools   map[string]Tool
	handler map[string]goja.Callable
	actor   map[string]any
	// describe is true when only the registration API is bound.
	describe bool
}

// newVM builds a fresh VM. Nothing is bound but the ECMAScript builtins and
// the objects below, so a script has no file, process, network or module.
func (p *Package) newVM(c *callCtx) *goja.Runtime {
	vm := goja.New()
	vm.SetMaxCallStackSize(c.limits.StackDepth)
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	add := vm.NewObject()
	_ = add.Set("tool", func(call goja.FunctionCall) goja.Value {
		c.registerTool(vm, call.Argument(0))
		return goja.Undefined()
	})
	_ = vm.Set("addon", add)
	logf := func(level string) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			if c.describe || len(c.logs) >= c.limits.LogLines {
				return goja.Undefined()
			}
			parts := make([]string, len(call.Arguments))
			for i, a := range call.Arguments {
				parts[i] = a.String()
			}
			line := level + ": " + strings.Join(parts, " ")
			if len(line) > 1024 {
				line = line[:1024]
			}
			c.logs = append(c.logs, line)
			return goja.Undefined()
		}
	}
	logObj := vm.NewObject()
	for _, l := range []string{"info", "warn", "error"} {
		_ = logObj.Set(l, logf(l))
	}
	_ = vm.Set("log", logObj)
	console := vm.NewObject()
	_ = console.Set("log", logf("info"))
	_ = vm.Set("console", console)
	if !c.describe {
		bindStorage(vm, c.storage)
	}
	return vm
}

func (c *callCtx) registerTool(vm *goja.Runtime, def goja.Value) {
	fail := func(msg string) { panic(vm.NewTypeError("addon.tool: " + msg)) }
	obj, ok := def.(*goja.Object)
	if !ok || obj == nil {
		fail("expects an object")
	}
	str := func(k string) string {
		if v := obj.Get(k); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
			if s, ok := v.Export().(string); ok {
				return s
			}
		}
		return ""
	}
	name, desc := str("name"), strings.TrimSpace(str("description"))
	if !toolPattern.MatchString(name) {
		fail("name must be lowercase letters, digits and _, starting with a letter")
	}
	if desc == "" || len(desc) > 1000 {
		fail("description is required and at most 1000 characters")
	}
	if k := str("kind"); k != "" && k != "read" {
		fail(`kind "` + k + `" is not supported, only read tools`)
	}
	if _, dup := c.tools[name]; dup {
		fail("tool " + name + " is registered twice")
	}
	if len(c.tools) >= maxTools {
		fail("too many tools")
	}
	h, ok := goja.AssertFunction(obj.Get("handler"))
	if !ok {
		fail("handler must be a function")
	}
	schema, err := exportSchema(vm, obj.Get("input"))
	if err != nil {
		fail("input: " + err.Error())
	}
	c.tools[name] = Tool{Name: name, Description: desc, Schema: schema}
	c.handler[name] = h
}

// exportSchema turns the input of a tool into the closed object schema that
// the host requires: an object, explicit properties, no extra arguments.
func exportSchema(vm *goja.Runtime, v goja.Value) (map[string]any, error) {
	schema := map[string]any{"type": "object", "properties": map[string]any{}}
	if v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		raw, err := stringify(vm, v)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &schema); err != nil {
			return nil, errors.New("must be a JSON schema object")
		}
	}
	if t, _ := schema["type"].(string); t != "object" {
		return nil, errors.New(`must have type "object"`)
	}
	if _, ok := schema["properties"].(map[string]any); !ok {
		schema["properties"] = map[string]any{}
	}
	schema["additionalProperties"] = false
	return schema, nil
}

func stringify(vm *goja.Runtime, v goja.Value) (string, error) {
	fn, ok := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	if !ok {
		return "", errors.New("JSON.stringify is missing")
	}
	out, err := fn(goja.Undefined(), v)
	if err != nil {
		return "", err
	}
	if goja.IsUndefined(out) {
		return "null", nil
	}
	return out.String(), nil
}

func parseJSON(vm *goja.Runtime, raw string) (goja.Value, error) {
	fn, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
	return fn(goja.Undefined(), vm.ToValue(raw))
}

// register runs the script once with the registration API only.
func (p *Package) register() (map[string]Tool, error) {
	c := &callCtx{limits: DefaultLimits(), tools: map[string]Tool{}, handler: map[string]goja.Callable{}, describe: true}
	vm := p.newVM(c)
	if err := runBounded(context.Background(), vm, c.limits.Timeout, func() error {
		_, err := vm.RunProgram(p.program)
		return err
	}); err != nil {
		return nil, fmt.Errorf("%s: %w", entryPoint, cleanErr(err))
	}
	if len(c.tools) == 0 {
		return nil, errors.New("the script registers no tool: call addon.tool({...})")
	}
	return c.tools, nil
}

// runBounded runs fn and interrupts the VM when the time or ctx runs out.
func runBounded(ctx context.Context, vm *goja.Runtime, d time.Duration, fn func() error) error {
	t := time.AfterFunc(d, func() { vm.Interrupt(ErrTimeout) })
	stop := context.AfterFunc(ctx, func() { vm.Interrupt(ctx.Err()) })
	defer t.Stop()
	defer stop()
	return fn()
}

// cleanErr maps a goja error to a short message without Go internals.
func cleanErr(err error) error {
	var ie *goja.InterruptedError
	if errors.As(err, &ie) {
		if e, ok := ie.Value().(error); ok {
			return e
		}
		return ErrTimeout
	}
	var ex *goja.Exception
	if errors.As(err, &ex) {
		return errors.New(strings.TrimSpace(ex.Error()))
	}
	return err
}
