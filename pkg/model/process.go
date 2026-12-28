package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	"github.com/mudler/LocalAI/pkg/signals"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	process "github.com/mudler/go-processmanager"
	"github.com/mudler/xlog"
)

var forceBackendShutdown bool = os.Getenv("LOCALAI_FORCE_BACKEND_SHUTDOWN") == "true"

var (
	// ErrModelNotFound reports that a model is not loaded. Exported so HTTP
	// handlers can map it to 404 instead of a blanket 500.
	ErrModelNotFound = errors.New("model not found")
	// ErrBackendNotFound means the backend to load is not installed.
	ErrBackendNotFound = errors.New("backend not found")
	// ErrModelBusy indicates that a graceful shutdown context ended while
	// requests were still in flight.
	ErrModelBusy = errors.New("model is still busy")
)

// processLauncher starts a backend process.
// Implementations are selected by build tag: processLauncherWindows on
// Windows, processLauncherOther everywhere else.
type processLauncher interface {
	launch(proc *process.Process, runtime *backendProcessRuntime, processName string, processArgs []string, workDir string, env []string) error
}

// backendProcessLauncher is the platform-specific process launcher. It is
// initialized by the platform-specific newLauncher() function.
var backendProcessLauncher processLauncher = newLauncher()

const (
	gracefulShutdownTimeout = 30 * time.Second
	forcedShutdownTimeout   = 30 * time.Second
	backendFreeTimeout      = 5 * time.Second
	busyPollInterval        = 100 * time.Millisecond
)

// unloadRemote asks the remote unloader to stop `s` on whichever node holds
// it, preferring the context-aware extension so a forced shutdown and the
// caller's deadline both survive the distributed boundary.
func unloadRemote(ctx context.Context, u RemoteModelUnloader, s string, force bool) error {
	if contextUnloader, ok := u.(RemoteModelContextUnloader); ok {
		return contextUnloader.UnloadRemoteModelContext(ctx, s, force)
	}
	return u.UnloadRemoteModel(s)
}

// deleteProcess stops and removes a backend. The force flag trades a graceful
// shutdown for a prompt one and is meant for the watchdog's busy-killer: a
// backend that has been busy past the watchdog timeout may be stuck in an
// in-flight gRPC call. The graceful path waits only until ctx expires; the
// force path skips that wait and Free(), stops the process, then cleans up.
// Callers serialize this operation per model, never with the global loader
// mutex, so a faulty backend cannot stall unrelated model lifecycle work.
func (ml *ModelLoader) deleteProcess(ctx context.Context, s string, force bool) error {
	return ml.deleteProcessScoped(ctx, s, force, false)
}

// deleteLocalProcess is the graceful deleteProcess for the copy of a model
// that this frontend runs while workers serve the model too. It stops the
// process of this frontend and nothing else: no worker replica is unloaded,
// and the unload hooks do not run, because the model stays in service.
func (ml *ModelLoader) deleteLocalProcess(ctx context.Context, s string) error {
	return ml.deleteProcessScoped(ctx, s, false, true)
}

func (ml *ModelLoader) deleteProcessScoped(ctx context.Context, s string, force, localOnly bool) error {
	if ctx == nil {
		ctx = context.Background()
	}

	// Snapshot mutable loader configuration while holding ml.mu, then perform
	// every wait, callback, RPC, and process operation without the global lock.
	// Same-model ordering is provided by modelOperationLocks at the public
	// lifecycle boundary.
	ml.mu.Lock()
	store := ml.store
	wd := ml.wd
	hooks := append([]ModelUnloadHook(nil), ml.onUnloadHooks...)
	remoteUnloader := ml.remoteUnloader
	ml.mu.Unlock()
	if localOnly {
		hooks = nil
		remoteUnloader = nil
	}

	model, ok := store.Get(s)
	if localOnly && (!ok || model.Process() == nil) {
		return nil
	}
	if !ok {
		// A local-store miss is not proof the model is unloaded. In
		// distributed mode the model runs on a worker and the authoritative
		// record is the shared node registry: any frontend replica that did
		// not itself serve the model (load balancer picked a peer, or this
		// replica restarted) has no local entry. Returning "model not found"
		// here reported a model that was demonstrably running as absent, and
		// left its backend process untouched.
		if remoteUnloader != nil {
			xlog.Debug("Model not in local store; asking the remote unloader", "model", s)
			// Ask BEFORE unloading. Unloading is idempotent by contract, so it
			// cannot afterwards tell us whether anything was actually stopped,
			// and only a model absent locally AND cluster-wide may be reported
			// as not found.
			if checker, ok := remoteUnloader.(RemoteModelPresenceChecker); ok {
				loaded, err := checker.HasRemoteModel(ctx, s)
				if err != nil {
					// An unreachable registry is not evidence of absence;
					// saying "not found" here would be a guess presented as fact.
					return fmt.Errorf("checking whether model %q is loaded on any node: %w", s, err)
				}
				if !loaded {
					return ErrModelNotFound
				}
			}
			return unloadRemote(ctx, remoteUnloader, s, force)
		}
		xlog.Debug("Model not found", "model", s)
		return ErrModelNotFound
	}

	if !force {
		client := model.GRPC(false, wd)
		for client.IsBusy() {
			xlog.Debug("Model busy. Waiting.", "model", s)
			select {
			case <-ctx.Done():
				return fmt.Errorf("%w: %s: %w", ErrModelBusy, s, ctx.Err())
			case <-time.After(busyPollInterval):
			}
		}
	}

	xlog.Debug("Deleting process", "model", s, "force", force)

	// Run unload hooks (e.g. close MCP sessions)
	for _, hook := range hooks {
		hook(s)
	}

	// Free GPU resources before stopping the process to ensure VRAM is
	// released. Skipped on force-shutdown: a stuck-busy backend won't answer
	// a Free RPC (it's hung on the same stuck call), and stopping the
	// process releases its VRAM anyway. Free is optional: backends that
	// don't override it (the generated stub, many Python/external backends,
	// or a federation proxy in distributed mode) return gRPC Unimplemented.
	// That is expected, not a failure — VRAM is reclaimed when the process
	// is stopped below, or by the remote unloader for remote backends — so
	// don't surface it as an error.
	if !force {
		xlog.Debug("Calling Free() to release GPU resources", "model", s)
		freeCtx, cancel := context.WithTimeout(ctx, backendFreeTimeout)
		err := model.GRPC(false, wd).Free(freeCtx)
		cancel()
		if err != nil {
			if grpcerrors.IsUnimplemented(err) {
				xlog.Debug("Backend does not implement Free(); GPU release handled on process stop", "model", s)
			} else {
				// Now that the expected Unimplemented case is filtered out above, a
				// remaining error is a genuine failure to release VRAM — surface it.
				xlog.Error("Error freeing GPU resources", "error", err, "model", s)
			}
		}
	}

	process := model.Process()
	if process == nil {
		// No local process — this is a remote/external backend.
		// In distributed mode, delegate to the remote unloader to tell
		// the backend node to free the model (GPU resources, etc.).
		var unloadErr error
		if remoteUnloader != nil {
			xlog.Debug("Delegating model unload to remote unloader", "model", s)
			unloadErr = unloadRemote(ctx, remoteUnloader, s, force)
			if unloadErr != nil {
				xlog.Warn("Remote model unload failed", "model", s, "error", unloadErr)
			}
		} else {
			xlog.Debug("No local process and no remote unloader", "model", s)
		}
		// The store is only the frontend's local representative of a remote
		// model. Never retain it after an unload attempt: on failure it may point
		// at a known-unreachable worker, while the distributed registry remains
		// the source of truth for anything that is still running remotely.
		store.Delete(s)
		if wd != nil {
			wd.Untrack(model.address)
		}
		return unloadErr
	}

	// Mark the stop as intentional so the exit-watcher logs it as an
	// expected stop, not a crash (signal-terminated children report -1).
	ml.NoteStop(process, StopReasonOf(ctx))
	var localErr error
	if err := process.Stop(); err != nil {
		xlog.Error("(deleteProcess) error while deleting process", "error", err, "model", s)
		if !ProcessAlive(process) {
			// A concurrently crashed/already-reaped process can no longer own
			// resources even if Stop could not read or signal its PID.
			store.Delete(s)
			ml.cleanupProcessRuntime(process)
		} else {
			localErr = err
		}
	} else {
		store.Delete(s)
		ml.cleanupProcessRuntime(process)
	}

	// A model can be resident on this frontend and on workers at the same
	// time. Always attempt the remote half after the local half so a failure in
	// either location does not leave the other placements running.
	var remoteErr error
	if remoteUnloader != nil {
		remoteErr = unloadRemote(ctx, remoteUnloader, s, force)
		if remoteErr != nil {
			remoteErr = fmt.Errorf("unloading remote placements for model %q: %w", s, remoteErr)
		}
	}
	return errors.Join(localErr, remoteErr)
}
func (ml *ModelLoader) StopGRPC(filter GRPCProcessFilter) error {
	var err error = nil
	ml.mu.Lock()
	store := ml.store
	ml.mu.Unlock()

	// Collect matching keys first — can't mutate store during Range
	var toDelete []string
	store.Range(func(k string, m *Model) bool {
		if filter(k, m.Process()) {
			toDelete = append(toDelete, k)
		}
		return true
	})
	for _, k := range toDelete {
		e := ml.ShutdownModel(k)
		err = errors.Join(err, e)
	}
	return err
}

func (ml *ModelLoader) StopAllGRPC() error {
	return ml.StopGRPC(all)
}

func (ml *ModelLoader) GetGRPCPID(id string) (int, error) {
	ml.mu.Lock()
	store := ml.store
	ml.mu.Unlock()
	p, exists := store.Get(id)
	if !exists {
		return -1, fmt.Errorf("no grpc backend found for %s", id)
	}
	if p.Process() == nil {
		return -1, fmt.Errorf("no grpc backend found for %s", id)
	}
	return strconv.Atoi(p.Process().CurrentPID())
}

// StartProcess starts a gRPC backend process and returns its process handle.
// This is the public wrapper for the internal startProcess method, used by
// the serve-backend CLI subcommand to start a backend on a specified address.
func (ml *ModelLoader) StartProcess(grpcProcess, id string, serverAddress string, envVars map[string]string, args ...string) (*process.Process, error) {
	return ml.startProcess(grpcProcess, id, serverAddress, envVars, args...)
}

// StartCheckProcess is StartProcess for a process that only shows whether a
// backend build starts. It serves no model, so it has no process record and its
// output is not stored.
func (ml *ModelLoader) StartCheckProcess(grpcProcess, id string, serverAddress string, envVars map[string]string, args ...string) (*process.Process, error) {
	return ml.launchProcess(false, grpcProcess, id, serverAddress, envVars, args...)
}

func (ml *ModelLoader) startProcess(grpcProcess, id string, serverAddress string, envVars map[string]string, args ...string) (*process.Process, error) {
	return ml.launchProcess(true, grpcProcess, id, serverAddress, envVars, args...)
}

func (ml *ModelLoader) launchProcess(record bool, grpcProcess, id string, serverAddress string, envVars map[string]string, args ...string) (*process.Process, error) {
	// Make sure the process is executable
	// Check first if it has executable permissions
	if fi, err := os.Stat(grpcProcess); err == nil {
		if fi.Mode()&0111 == 0 {
			xlog.Debug("Process is not executable. Making it executable.", "process", grpcProcess)
			if err := os.Chmod(grpcProcess, 0700); err != nil { // #nosec G302 -- the backend binary must be executable; 0700 gives it to the owner only
				return nil, err
			}
		}
	}

	xlog.Debug("Loading GRPC Process", "process", grpcProcess)

	xlog.Debug("GRPC Service will be running", "id", id, "address", serverAddress)

	workDir, err := filepath.Abs(filepath.Dir(grpcProcess))
	if err != nil {
		return nil, err
	}

	// Include --addr in processArgs so the launcher passes it to the backend
	// process. On Windows resolveLauncher also rewrites --addr <addr> to
	// --addr=<addr>.
	processArgs := append(args, []string{"--addr", serverAddress}...)

	// The gallery contract names a run.sh stub as the backend entrypoint. On a
	// Windows host that stub cannot run (no POSIX shell), so resolveLauncher
	// substitutes the bundled run.ps1 through the system PowerShell; elsewhere
	// it returns the stub and its arguments unchanged. See
	// process_launcher_windows.go / process_launcher_other.go.
	processName, processArgs, err := resolveLauncher(grpcProcess, workDir, processArgs)
	if err != nil {
		return nil, err
	}

	runtime, err := newBackendProcessRuntime()
	if err != nil {
		return nil, err
	}

	env := backendTempEnvironment(os.Environ(), runtime.tempDir)
	// Python buffers what it prints to a file. A line would then come out long
	// after the request that made it, when its output is no longer hidden, and
	// the last lines before a crash would be lost.
	if os.Getenv("PYTHONUNBUFFERED") == "" {
		env = append(env, "PYTHONUNBUFFERED=1")
	}
	// Vulkan backends are self-contained: they bundle their own loader and
	// Mesa driver .so files in lib/ plus the matching ICD manifests in
	// vulkan/icd.d/. Add those manifests to the loader's search so it doesn't rely on
	// the runtime base image shipping a Vulkan driver (it carries the
	// SYCL/Level-Zero stack instead, so the default ICD search path is empty
	// and the GPU would silently fall back to CPU). No-op for other backends.

	// Resolve and own the state directory here rather than through
	// process.WithTemporaryStateDir(). process.New applies its options but
	// discards the error they return, so a temp directory that cannot be
	// created leaves StateDir empty and every later option unapplied. Run()
	// then reports "mkdir : no such file or directory" with no useful path.
	// The same owned directory also contains backend scratch so an unexpected
	// exit cannot strand request files directly in the host's shared /tmp.
	stateDir := runtime.dir

	// Add model-specific environment variables
	if envVars != nil {
		for key, value := range envVars {
			env = append(env, fmt.Sprintf("%s=%s", key, value))
		}
	}

	env = withNodeEnv(env, ml.nodeBackendEnv())
	// Resolve this on the node launching the backend. A distributed frontend
	// can have a different GPU inventory, and only ggml knows its device names.
	env = withNodeEnv(env, map[string]string{
		"LOCALAI_LLAMA_GPU_SELECTION": xsysinfo.HybridGPUPreference(),
	})

	env = vulkanICDEnv(workDir, env)
	// Platform hook: on Windows this puts the backend's lib directory on PATH.
	env = prepareBackendEnv(workDir, env)

	grpcControlProcess := process.New(
		process.WithStateDir(stateDir),
		process.WithName(processName),
		process.WithArgs(processArgs...),
		process.WithEnvironment(env...),
		process.WithWorkDir(workDir),
		// Windows only, ignored elsewhere: Stop ends the whole process tree and
		// the tree dies with LocalAI.
		process.WithJobObject(true),
	)

	if ml.wd != nil {
		ml.wd.Add(serverAddress, grpcControlProcess)
		ml.wd.AddAddressModelMap(serverAddress, id)
	}

	// Run() starts the process. On Windows WithJobObject above makes the
	// library create it suspended inside a kill-on-close job, so the whole
	// tree is owned before it runs.
	if err := backendProcessLauncher.launch(grpcControlProcess, runtime, processName, processArgs, workDir, env); err != nil {
		ml.untrackProcess(grpcControlProcess)
		runtime.cleanup()
		return grpcControlProcess, err
	}
	ml.processRuntimes.Store(grpcControlProcess, runtime)
	pid, _ := strconv.Atoi(grpcControlProcess.CurrentPID())
	probe := newExitProbe(pid)
	run := ""
	if record {
		run = ml.backendLogs.StartRun(id, filepath.Base(workDir), pid)
	}

	xlog.Debug("GRPC Service state dir", "dir", grpcControlProcess.StateDir())

	unregisterTermination := registerTermination(func() {
		// StopAllGRPC (the deleteProcess path) is registered earlier and runs
		// first for store-tracked backends, stopping this process and removing
		// its pidfile. Calling Stop again then fails with "failed to read PID".
		// Skip when it's already gone; this handler still covers processes that
		// StopAllGRPC doesn't track (e.g. worker-supervised backends).
		if !ProcessAlive(grpcControlProcess) {
			return
		}
		ml.NoteStop(grpcControlProcess, StopShutdown)
		if err := grpcControlProcess.Stop(); err != nil {
			xlog.Error("error while shutting down grpc process", "error", err)
		}
		// LocalAI exits right after this, and must not lose the end of the log
		// and of the record.
		select {
		case <-runtime.diagnosticsDone:
		case <-time.After(2 * time.Second):
		}
	})

	var output sync.WaitGroup
	follow := func(stream, path string) {
		output.Go(func() {
			err := followOutput(path, grpcControlProcess.Done(), func() bool { return ml.outputHidden(id) }, func(line string) {
				text := ml.outputLine(id, line)
				xlog.Debug("GRPC "+stream, "id", strings.Join([]string{id, serverAddress}, "-"), "line", text)
				if ml.backendLoggingEnabled.Load() {
					ml.backendLogs.AppendRunLine(run, id, stream, text)
				}
			})
			if err != nil {
				xlog.Error("Could not read the output of a backend", "stream", stream, "process", grpcProcess, "error", err)
			}
		})
	}
	follow("stderr", grpcControlProcess.StderrPath())
	follow("stdout", grpcControlProcess.StdoutPath())

	// Surface backend exits in the log. Without this, a crash (SIGSEGV
	// from a missing shared library, a Python ImportError, etc.) is
	// invisible at every log level — the only signal is a delayed
	// "connection refused" from the gRPC dial, which doesn't say
	// whether the child is alive.
	go func() {
		<-grpcControlProcess.Done()
		// The process is gone: nothing to stop at termination any more.
		unregisterTermination()
		ml.untrackProcess(grpcControlProcess)
		exit := exitInfoOf(grpcControlProcess, probe)
		// LoadAndDelete both reads the intentional-stop marker and frees the
		// map entry so it doesn't accumulate across the process's lifetime.
		var asked StopReason
		marker, intentional := ml.stoppingProcs.LoadAndDelete(grpcControlProcess)
		if intentional {
			asked = marker.(StopReason)
		} else if exit.signaled {
			// The signal that ends a whole service can reach the backend a
			// moment before it reaches LocalAI.
			time.Sleep(shutdownNoticeWait)
		}
		status, reason := classifyExit(asked, ml.shuttingDown.Load(), exit)
		fields := []any{
			"id", id,
			"address", serverAddress,
			"process", filepath.Base(grpcProcess),
		}
		// Report the raw exit code without interpreting it: a child killed by
		// our own SIGTERM/SIGKILL surfaces as -1 (Go reports -1 for signal
		// termination, not the shell's 128+signal convention), so the code
		// alone can't tell an intended stop from a crash. The stoppingProcs
		// marker is the reliable signal for that, so it picks the log level.
		if code, codeErr := grpcControlProcess.ExitCode(); codeErr == nil {
			fields = append(fields, "exitCode", code)
		}
		if exit.signal != "" {
			fields = append(fields, "signal", exit.signal)
		}
		if reason != "" {
			fields = append(fields, "reason", reason)
		}
		if status == RunStopped {
			xlog.Info("Backend process stopped", fields...)
		} else {
			// A stop we didn't initiate — a SIGSEGV from a missing shared
			// library, a Python ImportError, an OOM kill, an unexpected self-exit.
			if diagnostic := lastNonEmptyLine(grpcControlProcess.StderrPath(), startupStderrTailBytes); diagnostic != "" {
				fields = append(fields, "stderr", ml.outputLine(id, diagnostic))
			}
			xlog.Warn("Backend process exited unexpectedly", fields...)
		}
		// The record of the end follows the last line, so a reader that sees the
		// end has the whole log.
		output.Wait()
		if record {
			ml.backendLogs.endRun(run, status, reason, exit)
		}
		runtime.cleanupScratch()
		close(runtime.diagnosticsDone)
		if !intentional {
			ml.forgetExitedProcess(id, grpcControlProcess)
		}
	}()

	return grpcControlProcess, nil
}

// NoteIntentionalStop marks a process that its owner is about to stop on
// purpose, so its exit is logged as a stop and not as a crash. Callers that stop
// a process directly, without going through the loader, use it.
func (ml *ModelLoader) NoteIntentionalStop(proc *process.Process) {
	ml.NoteStop(proc, StopUnload)
}

// NoteStop is NoteIntentionalStop with the reason of the stop. A process that
// has already ended was not stopped: its own end stays on record.
func (ml *ModelLoader) NoteStop(proc *process.Process, reason StopReason) {
	if ml == nil || proc == nil || processExited(proc) {
		return
	}
	if ml.shuttingDown.Load() {
		reason = StopShutdown
	}
	ml.stoppingProcs.Store(proc, reason)
}

// NoteShutdown says that LocalAI is ending, so a backend that ends from now on
// without an error of its own is part of the shutdown.
func (ml *ModelLoader) NoteShutdown() { ml.shuttingDown.Store(true) }

const (
	shutdownNoticeWait = 300 * time.Millisecond
	// crashNoticeWait is how long the cleanup of a failed load waits for a
	// process that ended itself to be reported, before it stops the process.
	crashNoticeWait = 200 * time.Millisecond
)

// noteFailedLoad is NoteStop for the process of a load that failed. A load also
// fails because its process crashed. The error of the call arrives first, so
// give the exit a moment to be seen.
func (ml *ModelLoader) noteFailedLoad(proc *process.Process) {
	select {
	case <-proc.Done():
	case <-time.After(crashNoticeWait):
		ml.NoteStop(proc, StopFailedLoad)
	}
}

// NoteFailedLoad marks the process of a load that did not complete, for an
// owner that supervises it outside the loader.
func (ml *ModelLoader) NoteFailedLoad(proc *process.Process) {
	if ml != nil && proc != nil {
		ml.noteFailedLoad(proc)
	}
}

func exitInfoOf(proc *process.Process, probe *exitProbe) exitInfo {
	signal := probe.signal()
	text, err := proc.ExitCode()
	if err != nil {
		return exitInfo{}
	}
	code, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return exitInfo{}
	}
	// Go gives -1 for a process that a signal ended.
	return exitInfo{known: true, code: code, signaled: code == -1, signal: signal}
}

// forgetExitedProcess drops the model store entry of a backend that exited on
// its own, so it is no longer reported as loaded. It shares the lifecycle lock
// with loading and shutdown and matches the process identity, so a late exit
// notification cannot remove a replacement loaded under the same id.
func (ml *ModelLoader) forgetExitedProcess(id string, p *process.Process) {
	release := ml.operations.acquire(id, true)
	defer release()
	ml.mu.Lock()
	store := ml.store
	hooks := append([]ModelUnloadHook(nil), ml.onUnloadHooks...)
	ml.mu.Unlock()
	if m, ok := store.Get(id); !ok || m.Process() != p {
		return
	}
	for _, hook := range hooks {
		hook(id)
	}
	store.Delete(id)
	ml.cleanupProcessRuntime(p)
}

func (ml *ModelLoader) cleanupProcessRuntime(process *process.Process) {
	if process == nil {
		return
	}
	ml.untrackProcess(process)
	value, ok := ml.processRuntimes.LoadAndDelete(process)
	if !ok {
		return
	}
	runtime := value.(*backendProcessRuntime)
	go func() {
		<-runtime.diagnosticsDone
		runtime.cleanup()
	}()
}

// Use the current watchdog because settings updates can replace it while a
// backend is running. Match the process identity so a late exit notification
// cannot remove a replacement that happens to reuse the same address.
func (ml *ModelLoader) untrackProcess(p *process.Process) {
	ml.mu.Lock()
	wd := ml.wd
	ml.mu.Unlock()
	if wd != nil {
		wd.untrackProcess(p)
	}
}

// registerTermination registers the stop of a backend process at
// termination; a test replaces it to count the live registrations.
var registerTermination = signals.RegisterGracefulTerminationHandler

// CleanupProcessRuntime releases state and scratch owned by a process started
// through StartProcess. Callers that supervise processes outside ModelLoader's
// model store must invoke it after they have consumed exit diagnostics.
func (ml *ModelLoader) CleanupProcessRuntime(process *process.Process) {
	ml.cleanupProcessRuntime(process)
}

// vulkanICDEnv adds the backend's manifests to the Vulkan loader's search path.
// Do not replace the system manifests: NVIDIA's host-matched ICD is provided
// by the container runtime, not bundled with our Mesa drivers.
// CPU/CUDA/SYCL builds have no bundled manifests and leave the host untouched.
func vulkanICDEnv(workDir string, env []string) []string {
	icdDir := filepath.Join(workDir, "vulkan", "icd.d")
	entries, err := os.ReadDir(icdDir)
	if err != nil {
		return env
	}

	manifests := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		manifests = append(manifests, filepath.Join(icdDir, e.Name()))
	}
	if len(manifests) == 0 {
		return env
	}

	const key = "VK_ADD_DRIVER_FILES="
	merged := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key); ok {
			if value != "" {
				manifests = append(manifests, value)
			}
		} else {
			merged = append(merged, entry)
		}
	}
	list := strings.Join(manifests, string(os.PathListSeparator))
	// Explicit VK_DRIVER_FILES/VK_ICD_FILENAMES supplied by the operator take
	// precedence over this additive path, as defined by the bundled loader.
	return append(merged, key+list)
}
