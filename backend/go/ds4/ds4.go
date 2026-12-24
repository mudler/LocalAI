package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/pkg/grpc/base"
	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/sidecar"
)

const (
	backendName = "ds4"
	serverName  = "ds4-server"
)

// serverProgram is the ds4-server the backend runs.
var serverProgram = besideExecutable(serverName)

// besideExecutable is the program name packaged next to the backend's own
// executable.
func besideExecutable(name string) string {
	exe, err := os.Executable()
	if err != nil {
		return name
	}
	return filepath.Join(filepath.Dir(exe), name)
}

// The Linux package carries its own glibc, and ds4-server and ds4 are
// dynamic programs, so when lib/ld.so sits beside program it runs through
// that loader with lib/ first on LD_LIBRARY_PATH, as core's ds4 worker runs
// ds4-worker. The environment gets the path too, for a backend started
// without run.sh.

// nativeCommand returns the program and arguments that run program with
// args.
func nativeCommand(program string, args []string) (string, []string) {
	loader, _, ok := packageLoader(program)
	if !ok {
		return program, args
	}
	return loader, append([]string{program}, args...)
}

// nativeEnv returns env for program, with the package's lib/ first on
// LD_LIBRARY_PATH when program runs through the package's loader.
func nativeEnv(program string, env []string) []string {
	_, lib, ok := packageLoader(program)
	if !ok {
		return env
	}
	path := lib
	for _, kv := range env {
		if v, found := strings.CutPrefix(kv, "LD_LIBRARY_PATH="); found {
			switch {
			case v == "" || v == lib:
				path = lib
			case strings.HasPrefix(v, lib+":"):
				path = v
			default:
				path = lib + ":" + v
			}
		}
	}
	// os/exec keeps the last value of a duplicate variable.
	return append(env[:len(env):len(env)], "LD_LIBRARY_PATH="+path)
}

// packageLoader returns the loader and lib/ of the package program is in,
// and whether the package has a loader.
func packageLoader(program string) (loader, lib string, ok bool) {
	lib = filepath.Join(filepath.Dir(program), "lib")
	loader = filepath.Join(lib, "ld.so")
	if _, err := os.Stat(loader); err != nil {
		return "", "", false
	}
	return loader, lib, true
}

// DS4 is the LocalAI backend that runs upstream's ds4-server as a child
// process on a loopback port and talks to its OpenAI-compatible API, so
// the chat format and tool-call parsing of each model family are
// upstream's.
//
// It embeds base.Base, not base.SingleThread: ds4-server queues the
// requests itself, so they are passed on concurrently.
type DS4 struct {
	base.Base

	// lifeMu serializes Load, Free's process stop and crash restarts. They
	// can take minutes, so they do not hold mu, which the request path and
	// Status take briefly.
	lifeMu sync.Mutex

	mu          sync.RWMutex
	sc          *sidecar.Process
	cfg         loadConfig
	broken      error // set when a crashed ds4-server could not be started again
	gen         uint64
	cancelStart context.CancelFunc // ends the start in progress, for Free
	frees       uint64             // Free calls; a start one came before does not begin

	client *http.Client
	active atomic.Int32
}

func NewDS4() *DS4 {
	return &DS4{client: httpclient.New()}
}

// errFreed is start's refusal after a Free that came first.
var errFreed = errors.New("ds4: " + serverName + " was stopped before it loaded the model")

// start runs ds4-server for c and waits until it has said it listens on
// its port and GET /v1/models answers 200: ds4-server opens its port only
// once the model is loaded, and only its own line tells that the answer
// comes from it. Free ends the wait, so a stop never waits for a load of
// minutes: LocalAI kills the backend 15 s after it asks it to stop, and
// outside Linux nothing would then stop ds4-server. frees is b.frees as
// the caller read it before it took lifeMu: a Free since then, which found
// no start to end, makes this one return at once.
func (b *DS4) start(ctx context.Context, c loadConfig, frees uint64) (*sidecar.Process, error) {
	ctx, cancel := context.WithCancel(ctx)
	b.mu.Lock()
	if b.frees != frees {
		b.mu.Unlock()
		cancel()
		return nil, errFreed
	}
	b.cancelStart = cancel
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.cancelStart = nil
		b.mu.Unlock()
		cancel()
	}()

	var out *serverOutput
	sc, err := sidecar.Start(ctx, sidecar.Config{
		Backend: backendName,
		Server:  serverName,
		Command: func(port int) (string, []string) {
			out = newServerOutput(port)
			return nativeCommand(serverProgram, c.argv(port))
		},
		Env:    nativeEnv(serverProgram, childEnv(c)),
		Dir:    filepath.Dir(c.model),
		Output: func(l string) string { return out.line(l) },
		Ready: func(ctx context.Context, baseURL string) bool {
			if !out.ready.Load() {
				return false
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/models", nil)
			if err != nil {
				return false
			}
			resp, err := b.client.Do(req)
			if err != nil {
				return false
			}
			_ = resp.Body.Close()
			return resp.StatusCode == http.StatusOK
		},
		StartTimeout: c.startTimeout,
		// A ds4-server that is not ready has served nothing, so it has no
		// cache to write; while it loads, it defers SIGTERM to the end of
		// the load.
		StopTimeout: 0,
		LogFields:   []any{"model", c.model},
	})
	if err != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("ds4: %s was stopped while it loaded the model: %w", serverName, err)
	}
	return sc, err
}

func (b *DS4) Load(opts *pb.ModelOptions) error {
	c, err := parseLoad(opts)
	if err != nil {
		return err
	}

	b.mu.RLock()
	frees := b.frees
	b.mu.RUnlock()
	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()

	// The previous model goes first, so its memory is free for the next one.
	b.mu.Lock()
	old, oldCfg := b.sc, b.cfg
	b.sc, b.cfg, b.broken = nil, loadConfig{}, nil
	b.gen++
	b.mu.Unlock()
	if old != nil {
		old.Stop(oldCfg.stopTimeout)
	}

	sc, err := b.start(context.Background(), c, frees)
	if err != nil {
		return err
	}

	b.mu.Lock()
	b.sc, b.cfg = sc, c
	b.mu.Unlock()
	xlog.Info("ds4: model ready", "model", c.model)
	return nil
}

func (b *DS4) Free() error {
	b.mu.Lock()
	b.frees++
	if b.cancelStart != nil {
		b.cancelStart()
	}
	b.mu.Unlock()

	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()
	b.mu.Lock()
	sc, timeout := b.sc, b.cfg.stopTimeout
	b.sc, b.cfg, b.broken = nil, loadConfig{}, nil
	b.gen++
	b.mu.Unlock()
	if sc != nil {
		sc.Stop(timeout)
	}
	return nil
}

// ready returns a running ds4-server. One that has died is started once
// more from the saved configuration; when that fails too, the backend stays
// broken (Status reports ERROR) until the next Load.
func (b *DS4) ready(ctx context.Context) (*sidecar.Process, loadConfig, error) {
	b.mu.RLock()
	sc, cfg, broken := b.sc, b.cfg, b.broken
	b.mu.RUnlock()
	if broken != nil {
		return nil, cfg, broken
	}
	if sc == nil {
		return nil, cfg, grpcerrors.ModelNotLoaded(backendName)
	}
	if sc.Alive() {
		return sc, cfg, nil
	}
	sc, err := b.restart(ctx, sc)
	return sc, cfg, err
}

// restart is single-flight: restarts share lifeMu with Load and Free, so a
// second request that finds the same dead process waits for the first and
// then uses its result.
func (b *DS4) restart(ctx context.Context, dead *sidecar.Process) (*sidecar.Process, error) {
	b.mu.RLock()
	frees := b.frees
	b.mu.RUnlock()
	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()

	b.mu.RLock()
	cur, cfg, broken, gen := b.sc, b.cfg, b.broken, b.gen
	b.mu.RUnlock()
	switch {
	case broken != nil:
		return nil, broken
	case cur == nil:
		return nil, grpcerrors.ModelNotLoaded(backendName)
	case cur != dead && cur.Alive():
		return cur, nil
	}
	xlog.Warn("ds4: ds4-server is not running, starting it again", "reason", dead.ExitReason())
	// The request that finds the dead process may be cancelled during a
	// reload of minutes; the restart is bounded by start_timeout only.
	sc, err := b.start(context.WithoutCancel(ctx), cfg, frees)
	if errors.Is(err, errFreed) {
		// A Free came since this request found the process dead. It clears
		// the state itself, or has, and a Load may have run since; a broken
		// state here would outlive both, so the next request decides.
		return nil, grpcerrors.ModelNotLoaded(backendName)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gen != gen { // Free or Load ran meanwhile
		if sc != nil {
			go sc.Stop(cfg.stopTimeout)
		}
		return nil, grpcerrors.ModelNotLoaded(backendName)
	}
	if err != nil {
		b.broken = fmt.Errorf("ds4: ds4-server exited and could not be started again: %w\n(first exit: %s)", err, dead.ExitReason())
		b.sc = nil
		go dead.Stop(cfg.stopTimeout)
		return nil, b.broken
	}
	b.sc = sc
	xlog.Info("ds4: ds4-server restarted")
	return sc, nil
}

func (b *DS4) Status() (pb.StatusResponse, error) {
	b.mu.RLock()
	sc, broken := b.sc, b.broken
	b.mu.RUnlock()
	switch {
	case broken != nil:
		return pb.StatusResponse{State: pb.StatusResponse_ERROR}, nil
	case sc == nil:
		return pb.StatusResponse{State: pb.StatusResponse_UNINITIALIZED}, nil
	case !sc.Alive():
		return pb.StatusResponse{State: pb.StatusResponse_ERROR}, nil
	}
	mem := &pb.MemoryUsageData{Breakdown: map[string]uint64{}}
	if r := sc.GroupRSS(); r > 0 {
		mem.Breakdown[serverName] = r
		mem.Total = r
	}
	return pb.StatusResponse{State: pb.StatusResponse_READY, Memory: mem}, nil
}

func (b *DS4) Busy() bool { return b.active.Load() > 0 }
