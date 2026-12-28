package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"syscall"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/downloader"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// registerLifecycleVerbs serves every lifecycle verb this worker accepts on
// srv. Each verb is one line here and one typed method below, so adding a verb
// does not graft onto a monolith.
func (s *backendSupervisor) registerLifecycleVerbs(srv controlServer) error {
	reg := []func() error{
		func() error {
			return srv.handleWithProgress(verbBackendInstall, withProgress(decodeJSON[workerctl.BackendInstallRequest], refuseInstall, s.serveInstall))
		},
		func() error {
			return srv.handleWithProgress(verbBackendUpgrade, withProgress(decodeJSON[workerctl.BackendUpgradeRequest], refuseUpgrade, s.serveUpgrade))
		},
		func() error {
			return srv.handle(verbBackendStop, unary(decodeBackendStop, refuseBackendStop, s.stopBackends))
		},
		func() error {
			return srv.handle(verbBackendDelete, unary(decodeJSON[workerctl.BackendDeleteRequest], refuseDelete, s.deleteBackend))
		},
		func() error {
			return srv.handle(verbBackendList, unary(ignoreBody[workerctl.BackendListRequest], refuseNever[workerctl.BackendListReply], s.backendList))
		},
		func() error {
			// A roll back starts the build it puts back, which can take a while.
			return srv.handleConcurrent(verbBackendPrevious, unary(decodeJSON[workerctl.BackendPreviousRequest], refuseUpgrade, s.servePrevious))
		},
		func() error {
			return srv.handle(verbModelsRunning, unary(ignoreBody[workerctl.ModelsRunningRequest], refuseNever[workerctl.ModelsRunningReply], s.modelsRunning))
		},
		func() error {
			return srv.handle(verbModelUnload, unary(decodeJSON[workerctl.ModelUnloadRequest], refuseUnload, s.unloadModel))
		},
		func() error {
			// A stop may wait for a process that another stop is ending.
			return srv.handleConcurrent(verbModelStop, unary(decodeJSON[workerctl.ModelStopRequest], refuseModelStop, s.stopModelExactCtx))
		},
		func() error {
			return srv.handle(verbModelOp, unary(decodeJSON[workerctl.OperationRequest], refuseModelOp, s.serveOperations))
		},
		func() error {
			return srv.handle(verbModelDelete, unary(decodeJSON[workerctl.ModelDeleteRequest], refuseModelDelete, s.deleteModel))
		},
		func() error { return srv.handle(verbNodeStop, noReply(s.signalNodeStop)) },
	}
	for _, r := range reg {
		if err := r(); err != nil {
			return err
		}
	}
	return nil
}

// The refusals below are the replies each verb sent for an undecodable body
// before the verbs had a carrier seam. Requesters may match on them, so they
// are kept byte for byte, including model.delete omitting the cause. Each one
// logs, because the verbs log receipt only after a successful decode and a
// malformed request would otherwise leave no trace on the worker.

func refuseInstall(err error) workerctl.BackendInstallReply {
	xlog.Warn("Ignoring malformed control request", "verb", verbBackendInstall, "error", err)
	return workerctl.BackendInstallReply{Success: false, Error: fmt.Sprintf("invalid request: %v", err)}
}

func refuseUpgrade(err error) workerctl.BackendUpgradeReply {
	xlog.Warn("Ignoring malformed control request", "verb", verbBackendUpgrade, "error", err)
	return workerctl.BackendUpgradeReply{Success: false, Error: fmt.Sprintf("invalid request: %v", err)}
}

func refuseBackendStop(err error) workerctl.BackendStopReply {
	xlog.Error("Ignoring malformed NATS backend.stop event", "error", err)
	return workerctl.BackendStopReply{
		Error:                   fmt.Sprintf("invalid request: %v", err),
		ReportsStoppedProcesses: true,
	}
}

func refuseDelete(err error) workerctl.BackendDeleteReply {
	xlog.Warn("Ignoring malformed control request", "verb", verbBackendDelete, "error", err)
	return workerctl.BackendDeleteReply{Success: false, Error: fmt.Sprintf("invalid request: %v", err)}
}

func refuseUnload(err error) workerctl.ModelUnloadReply {
	xlog.Warn("Ignoring malformed control request", "verb", verbModelUnload, "error", err)
	return workerctl.ModelUnloadReply{Success: false, Error: fmt.Sprintf("invalid request: %v", err)}
}

func refuseModelStop(err error) workerctl.ModelStopReply {
	xlog.Warn("Ignoring malformed control request", "verb", verbModelStop, "error", err)
	return workerctl.ModelStopReply{Error: fmt.Sprintf("invalid request: %v", err)}
}

func refuseModelOp(err error) workerctl.OperationReply {
	xlog.Warn("Ignoring malformed control request", "verb", verbModelOp, "error", err)
	return workerctl.OperationReply{}
}

func refuseModelDelete(err error) workerctl.ModelDeleteReply {
	xlog.Warn("Ignoring malformed control request", "verb", verbModelDelete, "error", err)
	return workerctl.ModelDeleteReply{Success: false, Error: "invalid request"}
}

func (s *backendSupervisor) stopModelExactCtx(_ context.Context, req workerctl.ModelStopRequest) workerctl.ModelStopReply {
	return s.stopModelExact(req)
}

// serveInstall answers backend.install: install the backend (idempotent: skips
// download if binary exists on disk) and start its gRPC process.
//
// The server runs each request on its own goroutine so that a slow install on
// one backend does NOT head-of-line-block install requests for unrelated
// backends. Per-backend serialization is provided by lockBackend so two
// requests targeting the same on-disk artifact don't race the gallery
// directory.
func (s *backendSupervisor) serveInstall(_ context.Context, req workerctl.BackendInstallRequest, progress progressSink) workerctl.BackendInstallReply {
	xlog.Info("Received NATS backend.install event")
	if s.shuttingDown.Load() {
		return refuseShuttingDown()
	}
	release := s.lockBackend(req.Backend)
	defer release()
	// A model/replica process key does not include the backend name. Keep
	// competing installs on that exact slot serialized through readiness and
	// operation attachment, not just the gallery artifact download.
	releaseSlot := s.lockInstallSlot(buildProcessKey(req.ModelID, req.Backend, int(req.ReplicaIndex)))
	defer releaseSlot()
	downloadCb, flush := s.downloadProgress(req.OpID, req.Backend, progress)
	defer flush()

	// req.Force=true is the legacy path used by pre-2026-05-08 masters
	// that don't know about backend.upgrade. Honor it so a rolling
	// update with new worker + old master keeps working; new masters
	// send to backend.upgrade instead.
	install := s.installFn
	if install == nil {
		install = s.installBackend
	}
	// The load is an operation the watchdog bounds, from the moment the request
	// arrives: a controller that stops renewing it cannot leave a backend
	// running for ever.
	// A shutdown that started while this request waited for its locks has
	// already aborted the loads it knew of. beginLoad refuses, in the same
	// step as it registers the load, so a shutdown never misses one.
	op, ok := s.beginLoad(req)
	if !ok {
		return refuseShuttingDown()
	}
	defer s.endLoad()
	addr, err := install(req, req.Force, downloadCb)
	if err != nil {
		if s.shuttingDown.Load() {
			// The shutdown cancelled the download or refused the start of
			// the process: say so, so the frontend skips this node.
			xlog.Info("Install ended by the worker shutdown", "backend", req.Backend, "model", req.ModelID, "error", err)
			return refuseShuttingDown()
		}
		xlog.Error("Failed to install backend via NATS", "error", err)
		return workerctl.BackendInstallReply{Success: false, Error: err.Error()}
	}
	instance := s.attachOperation(op)
	if s.operationExpired(op) {
		// The watchdog killed the backend while the install was still running.
		return workerctl.BackendInstallReply{Success: false, Error: "load operation expired during install"}
	}

	advertiseAddr, err := advertisedBackendAddr(addr, s.cfg.advertiseAddr())
	if err != nil {
		xlog.Error("Failed to derive the advertised backend address; using the listen address", "addr", addr, "error", err)
	}
	return workerctl.BackendInstallReply{Success: true, Address: advertiseAddr, ProcessInstance: instance, ReportsOperations: true}
}

// advertisedBackendAddr returns the address a frontend uses to reach the
// backend listening on listen: the worker's advertised host with the backend's
// port. The install reply hands the frontend this form, and the requests that
// name a process (model.unload, model.stop) carry it back. On a parse error it
// returns listen unchanged.
func advertisedBackendAddr(listen, advertise string) (string, error) {
	if advertise == listen {
		return listen, nil
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen, fmt.Errorf("parsing backend listen address %q: %w", listen, err)
	}
	host, _, err := net.SplitHostPort(advertise)
	if err != nil {
		return listen, fmt.Errorf("parsing worker advertise address %q: %w", advertise, err)
	}
	return net.JoinHostPort(host, port), nil
}

// namesProcess reports whether addr, taken from a frontend request, names the
// backend process bp: its listen address, or the advertised form of it that
// the install reply gave the frontend.
func (s *backendSupervisor) namesProcess(bp *backendProcess, addr string) bool {
	if addr == bp.addr {
		return true
	}
	advertised, err := advertisedBackendAddr(bp.addr, s.cfg.advertiseAddr())
	return err == nil && addr == advertised
}

// serveUpgrade answers backend.upgrade: force-reinstall a backend. It is its
// own verb so a multi-minute download here does NOT block the install
// fast-path on the same worker.
func (s *backendSupervisor) serveUpgrade(_ context.Context, req workerctl.BackendUpgradeRequest, progress progressSink) workerctl.BackendUpgradeReply {
	xlog.Info("Received NATS backend.upgrade event")
	if s.shuttingDown.Load() {
		return workerctl.BackendUpgradeReply{Success: false, Error: workerctl.ErrWorkerShuttingDownMsg}
	}
	if s.sharesBackends() {
		return workerctl.BackendUpgradeReply{Success: false, Error: errSharedBackendsMsg}
	}
	release := s.lockBackend(req.Backend)
	defer release()
	downloadCb, flush := s.downloadProgress(req.OpID, req.Backend, progress)
	defer flush()

	upgrade := s.upgradeFn
	if upgrade == nil {
		upgrade = s.upgradeBackend
	}
	out, err := upgrade(req, downloadCb)
	reply := upgradeReply(out, err)
	if err != nil {
		xlog.Error("Failed to upgrade backend", "backend", req.Backend, "code", reply.Code, "rolledBack", reply.RolledBack, "error", err)
	}
	return reply
}

// servePrevious answers backend.previous: roll a backend back to the build this
// worker keeps, remove that build, or end the hold of a roll back.
func (s *backendSupervisor) servePrevious(ctx context.Context, req workerctl.BackendPreviousRequest) workerctl.BackendUpgradeReply {
	xlog.Info("Received backend.previous", "backend", req.Backend, "action", req.Action)
	if s.shuttingDown.Load() {
		return workerctl.BackendUpgradeReply{Success: false, Error: workerctl.ErrWorkerShuttingDownMsg}
	}
	if s.sharesBackends() {
		return workerctl.BackendUpgradeReply{Success: false, Error: errSharedBackendsMsg}
	}
	release := s.lockBackend(req.Backend)
	defer release()
	var out upgradeOutcome
	var err error
	switch req.Action {
	case workerctl.PreviousRollBack:
		// The answer of a requester that left changes nothing: a roll back
		// that started ends.
		out, err = s.rollBackBackend(context.WithoutCancel(ctx), req)
	case workerctl.PreviousForget:
		err = gallery.ForgetPreviousBackend(ctx, s.systemState, req.Backend)
	case workerctl.PreviousRelease:
		err = gallery.ReleaseBackendHold(ctx, s.systemState, req.Backend)
	default:
		err = fmt.Errorf("unknown action %q", req.Action)
	}
	if err != nil {
		xlog.Error("Failed to act on the previous build of a backend", "backend", req.Backend, "action", req.Action, "error", err)
	}
	return upgradeReply(out, err)
}

// upgradeReply builds the answer of backend.upgrade from what the upgrade did
// and its error. The stopped keys are reported on every outcome: their ports
// are recycled whatever happened, so the controller drops those rows.
func upgradeReply(out upgradeOutcome, err error) workerctl.BackendUpgradeReply {
	reply := workerctl.BackendUpgradeReply{
		Success:                 err == nil,
		Verified:                out.verified,
		StoppedProcessKeys:      out.stopped,
		ReportsStoppedProcesses: true,
		RestartedProcessKeys:    out.restarted,
	}
	if out.restartErr != nil {
		reply.RestartError = workerctl.BoundCause(out.restartErr.Error())
	}
	if err == nil {
		return reply
	}
	reply.Error = err.Error()
	reply.Code = string(upgradeFailureCode(err))
	reply.RolledBack = gallery.UpgradeRolledBack(err)
	var startErr *workerStartError
	if errors.As(err, &startErr) {
		reply.Cause = workerctl.BoundCause(startErr.output)
	}
	return reply
}

// upgradeFailureCode is the code of a failed worker upgrade. A step that
// tagged its error keeps its code; a refused checksum or signature is verify;
// anything else is unknown, so the frontend never has to parse the text.
func upgradeFailureCode(err error) gallery.UpgradeFailureCode {
	if code := gallery.UpgradeCodeOf(err); code != "" {
		return code
	}
	if errors.Is(err, downloader.ErrIntegrity) {
		return gallery.UpgradeFailureVerify
	}
	if errors.Is(err, gallery.ErrBackendNotFound) {
		return gallery.UpgradeFailureNotInstalled
	}
	return gallery.UpgradeFailureUnknown
}

// downloadProgress returns the gallery download callback for one install or
// upgrade and the flush the caller must defer. Requesters that send no OpID
// predate progress reporting and get a nil callback, so they see no events.
// The debounce and the terminal flush sit here, in the handler path, so every
// carrier behind progress forwards what it receives and sees the same bounded
// event rate. The flush runs before the reply, so the requester sees the
// terminal percentage even when the install fails.
func (s *backendSupervisor) downloadProgress(opID, backend string, progress progressSink) (func(file, current, total string, percentage float64), func()) {
	if opID == "" {
		return nil, func() {}
	}
	sink := nodes.NewDebouncedInstallProgressSink(progress, s.nodeID, opID, backend, installProgressDebounce)
	return sink.OnDownload, sink.Flush
}

// stopBackends answers backend.stop: stop a specific backend process (or all
// of them) and report what it terminated.
//
// The reply is what lets the controller tell a stop that worked from one that
// matched nothing or failed. Callers that publish without a reply subject (an
// older controller) still work: SubscribeReply drops the response.
func (s *backendSupervisor) stopBackends(_ context.Context, req workerctl.BackendStopRequest) workerctl.BackendStopReply {
	reason := model.KnownStopReason(model.StopReason(req.Reason))
	// Stop-all is exactly an empty Backend (an empty body decodes to that too),
	// so it is derived here, not carried by the decoder.
	if req.Backend == "" {
		xlog.Info("Received NATS backend.stop event (all)", "force", req.Force)
		stopped := s.stopAllBackends(req.Force, reason)
		return workerctl.BackendStopReply{
			Success:                 true,
			StoppedProcessKeys:      stopped,
			ReportsStoppedProcesses: true,
		}
	}
	xlog.Info("Received NATS backend.stop event", "backend", req.Backend, "force", req.Force)
	// The identifier may be a backend name, a model name, or an exact
	// modelID#replica key depending on the publisher; resolveStopTargets
	// handles all three. stopBackend alone resolves only the model meanings.
	var stopped []string
	var failures []string
	for _, key := range s.resolveStopTargets(req.Backend) {
		if err := s.stopBackendExactFor(key, req.Force, reason); err != nil {
			xlog.Error("Failed to stop backend process", "backend", req.Backend, "processKey", key, "error", err)
			failures = append(failures, fmt.Sprintf("%s: %v", key, err))
			continue
		}
		stopped = append(stopped, key)
	}
	// Resolving to nothing is reported as success with an empty list, not as a
	// failure: stopping a backend that is not running is the state the caller
	// asked for. The empty list is what tells the caller nothing matched, and
	// ReportsStoppedProcesses is what makes that emptiness trustworthy.
	res := workerctl.BackendStopReply{
		Success:                 len(failures) == 0,
		StoppedProcessKeys:      stopped,
		ReportsStoppedProcesses: true,
	}
	if len(failures) > 0 {
		res.Error = strings.Join(failures, "; ")
	}
	return res
}

// decodeBackendStop accepts an empty body because older controllers publish
// backend.stop with no payload to mean stop all; it decodes to an empty
// Backend, which is how stopBackends recognises stop-all.
func decodeBackendStop(data []byte) (workerctl.BackendStopRequest, error) {
	if len(data) == 0 {
		return workerctl.BackendStopRequest{}, nil
	}
	var req workerctl.BackendStopRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return workerctl.BackendStopRequest{}, fmt.Errorf("decoding backend stop request: %w", err)
	}
	return req, nil
}

// errSharedBackendsMsg is the answer of a worker inside a server to a delete,
// an upgrade or a roll back of a backend. The backends directory is the one of
// the server, whose own models run from it: the server manages it.
const errSharedBackendsMsg = "this worker runs inside another LocalAI instance and uses its backends: delete, upgrade or roll back the backend on that instance"

// sharesBackends reports whether the backends directory belongs to the server
// that runs this worker (Serve).
func (s *backendSupervisor) sharesBackends() bool { return s.cfg != nil && s.cfg.embedded }

// deleteBackend answers backend.delete: stop the backend process if running,
// then remove its files from disk.
func (s *backendSupervisor) deleteBackend(_ context.Context, req workerctl.BackendDeleteRequest) workerctl.BackendDeleteReply {
	xlog.Info("Received NATS backend.delete event", "backend", req.Backend)
	if s.sharesBackends() {
		return workerctl.BackendDeleteReply{Success: false, Error: errSharedBackendsMsg}
	}

	// Resolve the backend's identity (concrete name + alias) BEFORE touching
	// the filesystem: DeleteBackendFromSystem removes the metadata.json that
	// carries the alias, and a model loaded via the alias records the alias as
	// its process's backend name.
	identity := s.backendIdentity(req.Backend)

	// Stop every process started for this backend. Processes are keyed by
	// modelID#replica, so the lookup must match the recorded backend name — a
	// lookup by backend name alone resolved to nothing and left the process
	// running with its directory deleted underneath it.
	keys := s.resolveProcessKeysForBackend(identity)
	if len(keys) == 0 {
		// Not an error: deleting a backend that was never loaded is routine.
		// But log it — silence here is what made the orphan case invisible.
		xlog.Info("Deleting backend with no matching running process",
			"backend", req.Backend, "identity", slices.Sorted(maps.Keys(identity)))
	}
	// Accumulate the processes we actually terminate. Every stop hands a gRPC
	// port back to this worker's allocator while the controller still holds a
	// NodeModel row for that address, so the controller needs these keys to
	// drop those rows before the port is re-bound by an unrelated backend. A
	// key is appended only after its process is confirmed gone, which is what
	// lets the controller trust the list on the partial-failure replies below.
	stopped := make([]string, 0, len(keys))
	deleteReply := func(success bool, errMsg string) workerctl.BackendDeleteReply {
		return workerctl.BackendDeleteReply{
			Success:                 success,
			Error:                   errMsg,
			StoppedProcessKeys:      stopped,
			ReportsStoppedProcesses: true,
		}
	}

	for _, key := range keys {
		if err := s.stopBackendExactFor(key, false, model.StopBackendChange); err != nil {
			// We knew about this process and could not kill it. Replying
			// success would repeat the original defect: the operator is told
			// "backend deleted" while the process keeps serving requests.
			xlog.Error("Failed to stop backend process during delete; aborting delete",
				"backend", req.Backend, "processKey", key, "error", err)
			return deleteReply(false, fmt.Sprintf("could not stop running process %s: %v", key, err))
		}
		stopped = append(stopped, key)
	}

	// Delete the backend files
	if err := gallery.DeleteBackendFromSystem(s.systemState, req.Backend); err != nil {
		xlog.Warn("Failed to delete backend files", "backend", req.Backend, "error", err)
		return deleteReply(false, err.Error())
	}

	// Re-register backends after deletion
	if err := gallery.RegisterBackends(s.systemState, s.ml); err != nil {
		xlog.Error("Failed to refresh registered backends after deletion", "backend", req.Backend, "error", err)
		return deleteReply(false, err.Error())
	}

	return deleteReply(true, "")
}

// backendList answers backend.list with the installed backends from this
// node's gallery.
func (s *backendSupervisor) backendList(_ context.Context, _ workerctl.BackendListRequest) workerctl.BackendListReply {
	xlog.Info("Received NATS backend.list event")
	backends, err := gallery.ListSystemBackends(s.systemState)
	if err != nil {
		return workerctl.BackendListReply{Error: err.Error()}
	}

	previous := map[string]*workerctl.PreviousBuild{}
	kept, err := gallery.ListPreviousBackends(s.systemState)
	if err != nil {
		xlog.Warn("Could not list the previous builds of the backends", "error", err)
	}
	for _, p := range kept {
		md, k := p.Previous, p.Previous.Kept
		previous[p.Backend] = &workerctl.PreviousBuild{Version: md.Version, Digest: md.Digest, ReplacedAt: k.ReplacedAt,
			ChangeID: k.ChangeID, Newer: k.Newer, Size: k.Size}
	}

	var infos []workerctl.NodeBackendInfo
	for name, b := range backends {
		// Drop synthetic alias rows: ListSystemBackends emits an entry
		// keyed by the alias name that re-uses the chosen concrete's
		// metadata. The frontend can't reconstruct that aliasing
		// faithfully from a flat NodeBackendInfo, and for upgrade
		// detection it would surface as a phantom `<alias>` install
		// pointing at the dev concrete's URI/digest — tricking the
		// upgrade check into flagging the non-dev gallery entry of the
		// same alias. Concrete and meta entries always have
		// `name == b.Metadata.Name`, so this drops aliases only.
		if b.Metadata != nil && b.Metadata.Name != "" && name != b.Metadata.Name {
			continue
		}
		info := workerctl.NodeBackendInfo{
			Name:     name,
			IsSystem: b.IsSystem,
			IsMeta:   b.IsMeta,
		}
		if b.Metadata != nil {
			info.Alias = b.Metadata.Alias
			info.InstalledAt = b.Metadata.InstalledAt
			info.GalleryURL = b.Metadata.GalleryURL
			info.Version = b.Metadata.Version
			info.URI = b.Metadata.URI
			info.Digest = b.Metadata.Digest
			info.Held = b.Metadata.Held
		}
		if !b.IsMeta && !b.IsSystem {
			info.Previous = previous[name]
		}
		infos = append(infos, info)
	}

	return workerctl.BackendListReply{Backends: infos, KeepsPrevious: true}
}

// unloadTargets returns the gRPC addresses a model.unload request must free.
//
// The address in the request wins when set. Otherwise the request names a
// model, and only that model's processes (every replica) are returned. A
// request that names no running model frees nothing: freeing some other
// model's process would empty its loaded weights while the control plane
// still counts it as loaded, and its next request would fail.
func (s *backendSupervisor) unloadTargets(req workerctl.ModelUnloadRequest) []string {
	if req.Address != "" {
		return []string{req.Address}
	}
	if req.ModelName == "" {
		return nil
	}
	keys := s.resolveProcessKeys(req.ModelName)
	s.mu.Lock()
	defer s.mu.Unlock()
	var addrs []string
	for _, k := range keys {
		if bp, ok := s.processes[k]; ok && bp.addr != "" {
			addrs = append(addrs, bp.addr)
		}
	}
	return addrs
}

// unloadModel answers model.unload: call gRPC Free() to release GPU memory
// without killing the backend process. A backend whose Free does not succeed
// (Unimplemented, an error or a timeout) may still hold its model and may not
// survive a second LoadModel, so its process is stopped instead. Every branch
// logs what it did.
//
// The target is the address in the request, or else every replica of the model
// the request names (see unloadTargets). There is no fallback to "any running
// backend": a request that names nothing running frees nothing. The supervisor
// lock is held only to snapshot each target and to verify it again afterwards,
// never across the Free() call.
func (s *backendSupervisor) unloadModel(ctx context.Context, req workerctl.ModelUnloadRequest) workerctl.ModelUnloadReply {
	xlog.Info("Received NATS model.unload event", "model", req.ModelName)

	targets := s.unloadTargets(req)
	if len(targets) == 0 {
		xlog.Warn("model.unload names no running process; freeing nothing", "model", req.ModelName)
		return workerctl.ModelUnloadReply{Success: true}
	}

	var replaced []string
	for _, addr := range targets {
		// Snapshot the process at this address under the lock. Nothing there, or
		// a different incarnation than the caller meant: it is already gone.
		s.mu.Lock()
		var target *backendProcess
		var key string
		stoppingAtAddr := false
		for k, bp := range s.processes {
			if !s.namesProcess(bp, addr) {
				continue
			}
			if bp.stopping {
				stoppingAtAddr = true
				continue
			}
			target, key = bp, k
			break
		}
		if target == nil {
			s.mu.Unlock()
			if stoppingAtAddr {
				xlog.Info("model.unload target is already stopping; nothing to free", "model", req.ModelName, "addr", addr)
			} else {
				xlog.Info("model.unload target has no process in this worker; nothing to free", "model", req.ModelName, "addr", addr)
			}
			continue
		}
		if req.ProcessInstance != "" && target.instance != req.ProcessInstance {
			current := target.instance
			s.mu.Unlock()
			xlog.Info("model.unload names an older process instance; leaving the current process running",
				"model", req.ModelName, "addr", addr, "requestedInstance", req.ProcessInstance, "currentInstance", current)
			continue
		}
		instance := target.instance
		processAddr := target.addr
		s.mu.Unlock()

		// Best-effort bounded gRPC Free(), outside the lock. A model.unload
		// request must not occupy the reply handler forever when a backend
		// is wedged. Dial the process's own address: the request may name it
		// by the advertised form.
		client := grpc.NewClientWithToken(processAddr, false, nil, false, s.cfg.dataToken)
		freeCtx, cancel := context.WithTimeout(ctx, workerBackendFreeTimeout)
		freeErr := client.Free(freeCtx)
		cancel()
		grpc.CloseBackend(client)
		if freeErr != nil {
			xlog.Warn("Free() failed during model.unload", "error", freeErr, "addr", addr, "processKey", key)
		} else {
			xlog.Info("Free() succeeded during model.unload; process kept running", "addr", addr, "processKey", key)
		}

		// The process may have been replaced while Free() ran. Say so instead of
		// reporting a success for a process that is not the one that was freed.
		s.mu.Lock()
		current, ok := s.processes[key]
		if !ok || current != target || current.instance != instance {
			replaced = append(replaced, addr)
			s.mu.Unlock()
			xlog.Warn("Process was replaced while model.unload ran", "addr", addr, "processKey", key)
			continue
		}
		s.mu.Unlock()

		// A backend whose Free did not succeed may still hold its model, and a
		// second LoadModel on that live process is not safe for all of them
		// (llama-cpp aborts while it re-initializes its server context). This
		// covers a backend with no Free (Unimplemented) and one whose Free
		// failed or timed out: the model state is unknown, so the process must
		// not stay reusable by the already-running path of the next install.
		// Stop it, so that install starts a fresh process. Free was already
		// attempted, so skip the courtesy call.
		if freeErr != nil {
			xlog.Info("Stopping backend process after Free() did not succeed on model.unload",
				"addr", addr, "processKey", key, "unimplemented", status.Code(freeErr) == codes.Unimplemented)
			if err := s.stopBackendExactBP(key, target, true, model.KnownStopReason(model.StopReason(req.Reason))); err != nil {
				xlog.Warn("Failed to stop backend process after model.unload", "error", err, "addr", addr)
			} else {
				xlog.Info("Stopped backend process after model.unload", "addr", addr, "processKey", key)
			}
		}
	}
	if len(replaced) > 0 {
		return workerctl.ModelUnloadReply{Success: false, Error: "process was replaced during unload"}
	}
	return workerctl.ModelUnloadReply{Success: true}
}

// deleteModel answers model.delete: remove model files from disk.
func (s *backendSupervisor) deleteModel(_ context.Context, req workerctl.ModelDeleteRequest) workerctl.ModelDeleteReply {
	xlog.Info("Received NATS model.delete event")
	if err := gallery.DeleteStagedModelFiles(s.cfg.ModelsPath, req.ModelName); err != nil {
		xlog.Warn("Failed to delete model files", "model", req.ModelName, "error", err)
		return workerctl.ModelDeleteReply{Success: false, Error: err.Error()}
	}
	return workerctl.ModelDeleteReply{Success: true}
}

// signalNodeStop answers node.stop: trigger the normal shutdown path via sigCh
// so deferred cleanup runs. It never replies.
func (s *backendSupervisor) signalNodeStop(_ context.Context) {
	xlog.Info("Received NATS stop event — signaling shutdown")
	select {
	case s.sigCh <- syscall.SIGTERM:
	default:
		xlog.Debug("Shutdown already signaled, ignoring duplicate stop")
	}
}
