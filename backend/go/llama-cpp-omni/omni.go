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
	"time"

	"github.com/mudler/xlog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mudler/LocalAI/pkg/grpc/base"
	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/sidecar"
)

const (
	backendName = "llama-cpp-omni"
	serverName  = "llama-omni-server"
	// sessionBusyWait bounds the wait for the server to release the slot of
	// the previous session.
	sessionBusyWait = 15 * time.Second
	// duplexQueueWait bounds the wait of a realtime stream for the chat
	// requests ahead of it.
	duplexQueueWait = 2 * time.Minute
)

// serverProgram is the llama-omni-server the backend runs: the one packaged
// beside the backend's own executable.
var serverProgram = besideExecutable(serverName)

func besideExecutable(name string) string {
	exe, err := os.Executable()
	if err != nil {
		return name
	}
	return filepath.Join(filepath.Dir(exe), name)
}

// The Linux package carries its own glibc, and llama-omni-server is dynamic,
// so when lib/ld.so sits beside it the server runs through that loader with
// lib/ first on LD_LIBRARY_PATH (the same scheme as the ds4 backend).

func nativeCommand(program string, args []string) (string, []string) {
	loader, _, ok := packageLoader(program)
	if !ok {
		return program, args
	}
	return loader, append([]string{program}, args...)
}

func nativeEnv(program string, env []string) []string {
	_, lib, ok := packageLoader(program)
	if !ok {
		return env
	}
	path := lib
	for _, kv := range env {
		if v, found := strings.CutPrefix(kv, "LD_LIBRARY_PATH="); found && v != "" && v != lib {
			if strings.HasPrefix(v, lib+":") {
				path = v
			} else {
				path = lib + ":" + v
			}
		}
	}
	return append(env[:len(env):len(env)], "LD_LIBRARY_PATH="+path)
}

// refAudioRel is the fork's default reference voice, as its server opens
// it: relative to the working directory, the root of the fork's tree. A
// turn-based session with use_tts puts this voice in its system prompt.
// When the file is missing, the system prompt is shorter than the context
// expects, the first request fails to decode its input and the requests
// after it answer with garbage. package.sh puts the file beside the server.
const refAudioRel = "tools/omni/assets/default_ref_audio/default_ref_audio.wav"

// serverDir is the working directory of the server: the directory of the
// program when the reference voice is there, otherwise the temporary
// directory. The server writes its session files below $TMPDIR, not here.
func serverDir(program string) string {
	dir := filepath.Dir(program)
	if st, err := os.Stat(filepath.Join(dir, refAudioRel)); err == nil && !st.IsDir() {
		return dir
	}
	xlog.Warn(backendName+": the default reference voice is not beside the server; speech and chat may fail",
		"missing", filepath.Join(dir, refAudioRel))
	return os.TempDir()
}

// serverEnv is the environment of the server: nativeEnv, and the absolute
// path of the reference voice for the full-duplex sessions, which look for
// it through OMNI_O5_DEFAULT_REF_AUDIO before the working directory.
func serverEnv(program string, env []string) []string {
	env = nativeEnv(program, env)
	ref := filepath.Join(filepath.Dir(program), refAudioRel)
	if _, err := os.Stat(ref); err != nil {
		return env
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "OMNI_O5_DEFAULT_REF_AUDIO=") {
			return env
		}
	}
	return append(env[:len(env):len(env)], "OMNI_O5_DEFAULT_REF_AUDIO="+ref)
}

func packageLoader(program string) (loader, lib string, ok bool) {
	lib = filepath.Join(filepath.Dir(program), "lib")
	loader = filepath.Join(lib, "ld.so")
	if _, err := os.Stat(loader); err != nil {
		return "", "", false
	}
	return loader, lib, true
}

// errDuplexOpen is the answer to a request that comes while a realtime
// stream holds the server's only session.
var errDuplexOpen = status.Error(codes.FailedPrecondition,
	backendName+": a realtime (full-duplex) session is open on this model, and "+serverName+
		" serves one session at a time; retry when it ends, or load the model a second time under another name")

// slot serializes the use of the server's single session. Chat requests
// queue for it. A realtime stream holds it for its whole life; while it does,
// other requests fail at once with errDuplexOpen instead of waiting for a
// stream that may last hours.
type slot struct {
	mu      sync.Mutex
	busy    bool
	duplex  bool
	changed chan struct{}
}

func newSlot() *slot { return &slot{changed: make(chan struct{})} }

func (s *slot) acquire(ctx context.Context, duplex bool) (func(), error) {
	for {
		s.mu.Lock()
		if s.duplex {
			s.mu.Unlock()
			return nil, errDuplexOpen
		}
		if !s.busy {
			s.busy, s.duplex = true, duplex
			s.notifyLocked()
			s.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					s.mu.Lock()
					s.busy, s.duplex = false, false
					s.notifyLocked()
					s.mu.Unlock()
				})
			}, nil
		}
		ch := s.changed
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// notifyLocked wakes the waiters, so a waiting request sees a stream that
// took the slot and fails instead of waiting behind it.
func (s *slot) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Omni is the LocalAI backend that runs the fork's llama-omni-server as a
// child process on a loopback port and speaks its /backend WebSocket
// protocol. It embeds base.Base, not base.SingleThread: the gRPC server's
// lock would make a request wait behind a realtime stream, where this
// backend answers at once.
type Omni struct {
	base.Base

	// lifeMu serializes Load, Free and restarts after a crash.
	lifeMu sync.Mutex

	mu     sync.RWMutex
	sc     *sidecar.Process
	cfg    loadConfig
	broken error

	slot   *slot
	client *http.Client
}

func NewOmni() *Omni {
	return &Omni{slot: newSlot(), client: httpclient.New()}
}

// start runs the server and waits until GET /health answers. The model
// loads on the first session; with warmup the backend opens and closes one
// session here, so Load returns when the model is in memory.
func (b *Omni) start(ctx context.Context, c loadConfig) (*sidecar.Process, error) {
	sc, err := sidecar.Start(ctx, sidecar.Config{
		Backend: backendName,
		Server:  serverName,
		Command: func(port int) (string, []string) {
			return nativeCommand(serverProgram, c.argv(port))
		},
		Env: serverEnv(serverProgram, os.Environ()),
		Dir: serverDir(serverProgram),
		Ready: func(ctx context.Context, baseURL string) bool {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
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
		StopTimeout:  c.stopTimeout,
		LogFields:    []any{"model", c.model},
	})
	if err != nil {
		return nil, err
	}
	if !c.warmup {
		return sc, nil
	}
	wctx, cancel := context.WithTimeout(ctx, c.warmupTimeout)
	defer cancel()
	// A turn-based session with the same use_tts as every chat request, so
	// those reuse the context the warm-up creates (create_session_octx
	// rebuilds it when the mode changes).
	s, err := openSession(wctx, sc.BaseURL(), b.client, map[string]any{"mode": "turn_based", "use_tts": c.useTTS}, sessionBusyWait)
	if err != nil {
		sc.Stop(c.stopTimeout)
		return nil, b.withExit(sc, fmt.Errorf("%s: loading the model failed: %w", backendName, err))
	}
	s.close(30 * time.Second)
	return sc, nil
}

// withExit adds the exit reason of a server that died to err.
func (b *Omni) withExit(sc *sidecar.Process, err error) error {
	select {
	case <-sc.Done():
		return fmt.Errorf("%w\n%s", err, sc.ExitReason())
	case <-time.After(2 * time.Second):
		return err
	}
}

func (b *Omni) Load(opts *pb.ModelOptions) error {
	c, err := parseLoad(opts)
	if err != nil {
		return err
	}
	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()

	b.mu.Lock()
	old, oldCfg := b.sc, b.cfg
	b.sc, b.cfg, b.broken = nil, loadConfig{}, nil
	b.mu.Unlock()
	if old != nil {
		old.Stop(oldCfg.stopTimeout)
	}

	sc, err := b.start(context.Background(), c)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.sc, b.cfg = sc, c
	b.mu.Unlock()
	xlog.Info(backendName+": model ready", "model", c.model)
	return nil
}

func (b *Omni) Free() error {
	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()
	b.mu.Lock()
	sc, timeout := b.sc, b.cfg.stopTimeout
	b.sc, b.cfg, b.broken = nil, loadConfig{}, nil
	b.mu.Unlock()
	if sc != nil {
		sc.Stop(timeout)
	}
	return nil
}

// ready returns a running server. One that died is started once more from
// the saved configuration; when that fails too, the backend stays broken
// until the next Load.
func (b *Omni) ready(ctx context.Context) (*sidecar.Process, loadConfig, error) {
	b.mu.RLock()
	sc, cfg, broken := b.sc, b.cfg, b.broken
	b.mu.RUnlock()
	switch {
	case broken != nil:
		return nil, cfg, broken
	case sc == nil:
		return nil, cfg, grpcerrors.ModelNotLoaded(backendName)
	case sc.Alive():
		return sc, cfg, nil
	}

	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()
	b.mu.RLock()
	cur, cfg, broken := b.sc, b.cfg, b.broken
	b.mu.RUnlock()
	switch {
	case broken != nil:
		return nil, cfg, broken
	case cur == nil:
		return nil, cfg, grpcerrors.ModelNotLoaded(backendName)
	case cur != sc && cur.Alive():
		return cur, cfg, nil
	}
	xlog.Warn(backendName+": "+serverName+" is not running, starting it again", "reason", cur.ExitReason())
	next, err := b.start(context.WithoutCancel(ctx), cfg)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.broken = fmt.Errorf("%s: %s exited and could not be started again: %w\n(first exit: %s)", backendName, serverName, err, cur.ExitReason())
		b.sc = nil
		return nil, cfg, b.broken
	}
	b.sc = next
	return next, cfg, nil
}

func (b *Omni) Status() (pb.StatusResponse, error) {
	b.mu.RLock()
	sc, broken := b.sc, b.broken
	b.mu.RUnlock()
	switch {
	case broken != nil:
		return pb.StatusResponse{State: pb.StatusResponse_ERROR}, nil
	case sc == nil:
		return pb.StatusResponse{State: pb.StatusResponse_UNINITIALIZED}, nil
	case !sc.Alive():
		// The next request starts it again.
		return pb.StatusResponse{State: pb.StatusResponse_ERROR}, nil
	}
	return pb.StatusResponse{State: pb.StatusResponse_READY, Memory: &pb.MemoryUsageData{Total: sc.GroupRSS()}}, nil
}

// ModelMetadata reports no media marker and no tool format: the backend
// sends media as separate content parts and returns tool calls already
// parsed in ChatDelta, so LocalAI needs neither.
func (b *Omni) ModelMetadata(*pb.ModelOptions) (*pb.ModelMetadataResponse, error) {
	return &pb.ModelMetadataResponse{}, nil
}

// streamErr is the error of a session whose socket ended: the server's exit
// reason when it died, otherwise the read error.
func (b *Omni) streamErr(sc *sidecar.Process, s *wsSession) error {
	err := s.readErr
	if err == nil {
		err = errors.New("the connection closed")
	}
	return b.withExit(sc, fmt.Errorf("%s: %s ended the session: %w", backendName, serverName, err))
}
