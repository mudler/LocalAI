package model

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// RunStatus is what is known of one process of a backend. It says only what
// LocalAI saw: a process that ended while nobody watched it is RunUnknown.
type RunStatus string

const (
	// RunRunning is a process that LocalAI started and that has not ended.
	RunRunning RunStatus = "running"
	// RunStopped is a process that LocalAI ended. StopReason says why.
	RunStopped RunStatus = "stopped"
	// RunCrashed is a process that ended with an error code or by a signal
	// that LocalAI did not send.
	RunCrashed RunStatus = "crashed"
	// RunExited is a process that ended without an error, or that something
	// outside LocalAI asked to end (SIGTERM, SIGINT, SIGHUP).
	RunExited RunStatus = "exited"
	// RunUnknown is a process whose end nobody saw, because LocalAI itself
	// ended before it.
	RunUnknown RunStatus = "unknown"
)

// StopReason is why LocalAI ended a process.
type StopReason string

const (
	// StopUnload is an unload that somebody or something asked for: an
	// administrator, a change of the configuration, or a removed model.
	StopUnload StopReason = "unload"
	// StopIdle and StopBusy are the time limits of the watchdog.
	StopIdle StopReason = "idle"
	StopBusy StopReason = "busy"
	// StopMemory is the memory reclaimer of the watchdog.
	StopMemory StopReason = "memory"
	// StopLimit is an eviction for the limit of loaded models.
	StopLimit StopReason = "limit"
	// StopGroup is an eviction for a model of the same concurrency group.
	StopGroup StopReason = "group"
	// StopEvicted is a cluster that made room for another model.
	StopEvicted StopReason = "evicted"
	// StopFailedLoad is the cleanup of a load that did not complete.
	StopFailedLoad StopReason = "failed_load"
	// StopReplaced is a process that a new one takes over from: a changed
	// environment, or another backend for the model.
	StopReplaced StopReason = "replaced"
	// StopBackendChange is an update, a roll back or a removal of the backend.
	StopBackendChange StopReason = "backend_change"
	// StopWorkerServes is the copy of a frontend that a worker replaces.
	StopWorkerServes StopReason = "worker_serves"
	// StopShutdown is the shutdown of LocalAI.
	StopShutdown StopReason = "shutdown"
)

const (
	// The records are small, but a model that crashes in a loop makes many.
	maxRunsPerKey = 20
	maxRuns       = 300
)

// ErrRunNotFound means that there is no such process record to dismiss.
var ErrRunNotFound = errors.New("no crashed process with this id")

// BackendRun is one process of a backend, from its start to its end. It holds
// no output and no content of a request.
type BackendRun struct {
	ID string `json:"id"`
	// Process is the key of the log of the process: the model ID, with
	// "#<replica>" on a worker.
	Process string `json:"process"`
	Model   string `json:"model"`
	Replica int    `json:"replica"`
	// Backend is the name of the directory that the backend runs from.
	Backend   string    `json:"backend,omitempty"`
	PID       int       `json:"pid,omitempty"`
	Status    RunStatus `json:"status" enums:"running,stopped,crashed,exited,unknown"`
	StartedAt time.Time `json:"started_at"`
	// EndedAt is absent while the process runs, and when nobody saw its end.
	EndedAt *time.Time `json:"ended_at,omitempty"`
	// StopReason is set when LocalAI ended the process.
	StopReason StopReason `json:"stop_reason,omitempty" enums:"unload,idle,busy,memory,limit,group,evicted,failed_load,replaced,backend_change,worker_serves,shutdown"`
	// ExitCode is absent for a process that a signal ended.
	ExitCode *int `json:"exit_code,omitempty"`
	// Signaled says that a signal ended the process. Signal is its name, and is
	// empty when the operating system does not tell it.
	Signaled bool   `json:"signaled,omitempty"`
	Signal   string `json:"signal,omitempty"`
	// Earlier marks a process of an earlier run of this server or worker.
	Earlier bool `json:"earlier,omitempty"`
	// Dismissed is set when an administrator put the crash aside.
	Dismissed bool `json:"dismissed,omitempty"`
}

// exitInfo is what the operating system said about the end of a process.
type exitInfo struct {
	known    bool
	code     int
	signaled bool
	signal   string
}

// polite are the signals that ask a process to end. A process that gets one
// from outside LocalAI did not crash.
var polite = []string{"SIGTERM", "SIGINT", "SIGHUP"}

// classifyExit says how a process ended. asked is empty when LocalAI did not
// stop it. A service manager can signal every process of the service at once,
// so a process can end before LocalAI gets to stop it: shuttingDown covers that.
func classifyExit(asked StopReason, shuttingDown bool, exit exitInfo) (RunStatus, StopReason) {
	if asked != "" {
		return RunStopped, asked
	}
	if !exit.known {
		return RunUnknown, ""
	}
	calm := !exit.signaled && exit.code == 0 || slices.Contains(polite, exit.signal)
	if shuttingDown && (calm || exit.signaled && exit.signal == "") {
		return RunStopped, StopShutdown
	}
	if calm {
		return RunExited, ""
	}
	return RunCrashed, ""
}

type stopReasonKey struct{}

// withStopReason tells the unload that runs under ctx why it runs.
func withStopReason(ctx context.Context, reason StopReason) context.Context {
	return context.WithValue(ctx, stopReasonKey{}, reason)
}

// StopReasonOf returns why the unload that runs under ctx runs.
func StopReasonOf(ctx context.Context) StopReason {
	if reason, ok := ctx.Value(stopReasonKey{}).(StopReason); ok {
		return reason
	}
	return StopUnload
}

// KnownStopReason returns a reason that came from another LocalAI, or StopUnload
// when it sent none or one that this version does not know.
func KnownStopReason(reason StopReason) StopReason {
	switch reason {
	case StopIdle, StopBusy, StopMemory, StopLimit, StopGroup, StopEvicted, StopFailedLoad,
		StopReplaced, StopBackendChange, StopWorkerServes, StopShutdown:
		return reason
	}
	return StopUnload
}

// StartRun records that a process started, and returns the ID of the record.
func (s *BackendLogStore) StartRun(process, backend string, pid int) string {
	run := BackendRun{
		ID: uuid.NewString(), Process: process, Model: process, Backend: backend, PID: pid,
		Status: RunRunning, StartedAt: time.Now(),
	}
	if name, replica, ok := ParseBackendProcessKey(process); ok {
		run.Model, run.Replica = name, replica
	}
	s.changeRuns(func(runs []BackendRun) ([]BackendRun, bool) { return append(runs, run), true })
	return run.ID
}

// endRun records how a process ended.
func (s *BackendLogStore) endRun(id string, status RunStatus, reason StopReason, exit exitInfo) {
	now := time.Now()
	s.changeRuns(func(runs []BackendRun) ([]BackendRun, bool) {
		i := slices.IndexFunc(runs, func(r BackendRun) bool { return r.ID == id })
		if i < 0 {
			return runs, false
		}
		r := &runs[i]
		r.Status, r.StopReason, r.EndedAt = status, reason, &now
		if exit.known {
			r.Signaled, r.Signal = exit.signaled, exit.signal
			if !exit.signaled {
				r.ExitCode = &exit.code
			}
		}
		return runs, true
	})
}

// Runs returns the process records, the newest first.
func (s *BackendLogStore) Runs() []BackendRun {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	out := slices.Clone(s.runs)
	slices.Reverse(out)
	return out
}

// DismissRun puts a crash aside.
func (s *BackendLogStore) DismissRun(id string) error {
	found := false
	s.changeRuns(func(runs []BackendRun) ([]BackendRun, bool) {
		for i := range runs {
			if runs[i].ID == id && runs[i].Status == RunCrashed {
				found = true
				changed := !runs[i].Dismissed
				runs[i].Dismissed = true
				return runs, changed
			}
		}
		return runs, false
	})
	if !found {
		return ErrRunNotFound
	}
	return nil
}

// OnRunsChanged sets a function that hears each change of the records. It must
// not block and must not call the store.
func (s *BackendLogStore) OnRunsChanged(f func()) {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	s.onRunsChanged = f
}

// changeRuns applies change to the records, in the order of their start, and
// stores the result. change says whether it changed anything.
func (s *BackendLogStore) changeRuns(change func([]BackendRun) ([]BackendRun, bool)) {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	runs, changed := change(s.runs)
	if !changed {
		return
	}
	s.runs = boundRuns(runs)
	if disk := s.disk.Load(); disk != nil {
		disk.writeRuns(s.runs)
	}
	if s.onRunsChanged != nil {
		s.onRunsChanged()
	}
}

// boundRuns drops the oldest records over the limits. A process that runs is
// never dropped.
func boundRuns(runs []BackendRun) []BackendRun {
	perKey := map[string]int{}
	total := 0
	keep := make([]BackendRun, 0, len(runs))
	for _, r := range slices.Backward(runs) {
		if r.Status != RunRunning && (perKey[r.Process] >= maxRunsPerKey || total >= maxRuns) {
			continue
		}
		perKey[r.Process]++
		total++
		keep = append(keep, r)
	}
	slices.Reverse(keep)
	return keep
}

// waitRunsEnded waits until no process of this session runs, up to limit. The
// record of a process follows its end by a moment.
func (s *BackendLogStore) waitRunsEnded(limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		s.runsMu.Lock()
		running := slices.ContainsFunc(s.runs, func(r BackendRun) bool { return r.Status == RunRunning })
		s.runsMu.Unlock()
		if !running {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// matchesProcess reports whether a log key belongs to id: the same key, or a
// replica of the model id names.
func matchesProcess(key, id string) bool {
	return key == id || !strings.Contains(id, replicaSeparator) && strings.HasPrefix(key, id+replicaSeparator)
}
