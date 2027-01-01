// SPDX-License-Identifier: MIT

package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/dop251/goja"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// DefaultMemoryCeiling is the heap size at which the process exits. goja has
// no memory limit of its own; the supervisor restarts an add-on that exits.
const DefaultMemoryCeiling = 256 << 20

// StartMemoryWatchdog asks the Go GC to stay under ceiling and calls exit when
// the heap passes it anyway.
func StartMemoryWatchdog(ceiling uint64, exit func()) {
	debug.SetMemoryLimit(int64(ceiling))
	go func() {
		var m runtime.MemStats
		for range time.Tick(100 * time.Millisecond) {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > ceiling {
				exit()
				return
			}
		}
	}()
}

// Check compiles the package (done by Load), lists the tools, validates the
// derived manifest and runs tests/*.js. A test file runs in a VM with the
// storage in a temporary directory and two helpers: assert(cond, message) and
// callTool(name, args), which returns what the tool answers.
func (p *Package) Check(l Limits) (string, error) {
	var out strings.Builder
	raw, err := p.Manifest()
	if err != nil {
		return out.String(), err
	}
	if _, err := contract.ParseManifest(raw); err != nil {
		return out.String(), fmt.Errorf("derived manifest: %w", err)
	}
	fmt.Fprintf(&out, "ok   compiles, manifest valid, tools: %s\n", strings.Join(p.ToolNames(), ", "))
	files, _ := filepath.Glob(filepath.Join(p.dir, "tests", "*.js"))
	sort.Strings(files)
	var failed []string
	for _, f := range files {
		name := filepath.Base(f)
		if err := p.runTest(f, l); err != nil {
			fmt.Fprintf(&out, "FAIL %s: %v\n", name, err)
			failed = append(failed, name)
			continue
		}
		fmt.Fprintf(&out, "ok   %s\n", name)
	}
	if len(failed) > 0 {
		return out.String(), fmt.Errorf("%d test file(s) failed", len(failed))
	}
	return out.String(), nil
}

func (p *Package) runTest(file string, l Limits) error {
	src, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	prog, err := goja.Compile(filepath.Base(file), string(src), false)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "scriptrt-check-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	rt := NewRuntime(p, dir, l)
	c := &callCtx{limits: l, tools: map[string]Tool{}, handler: map[string]goja.Callable{}, storage: rt.store, describe: true}
	vm := p.newVM(c)
	_ = vm.Set("assert", func(call goja.FunctionCall) goja.Value {
		if !call.Argument(0).ToBoolean() {
			msg := "assertion failed"
			if m := call.Argument(1); !goja.IsUndefined(m) {
				msg = m.String()
			}
			panic(vm.NewGoError(errors.New(msg)))
		}
		return goja.Undefined()
	})
	_ = vm.Set("callTool", func(call goja.FunctionCall) goja.Value {
		args := map[string]any{"tool": call.Argument(0).String()}
		if a := call.Argument(1); !goja.IsUndefined(a) {
			s, err := stringify(vm, a)
			if err != nil {
				panic(vm.NewGoError(err))
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(s), &m); err != nil {
				panic(vm.NewGoError(errors.New("arguments must be an object")))
			}
			for k, v := range m {
				args[k] = v
			}
		}
		res, err := rt.Read(context.Background(), contract.Envelope{
			Request:   contract.Request{Arguments: json.RawMessage(mustJSON(args))},
			Authority: contract.Authority{Actor: contract.Actor{UserID: "check", Mode: "local-owner"}},
		})
		if err != nil {
			panic(vm.NewGoError(err))
		}
		v, err := parseJSON(vm, string(res.Payload))
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return v
	})
	return runBounded(context.Background(), vm, l.Timeout*4, func() error {
		_, err := vm.RunProgram(prog)
		return cleanErr(err)
	})
}
