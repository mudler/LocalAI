package worker

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

const (
	// operationProgressInterval is how often the worker samples the loads it
	// watches. The controller renews every few seconds and reads the latest
	// sample from the renew reply.
	operationProgressInterval = 2 * time.Second

	// weightsReadQuiet is how long the reads of a backend must stay flat,
	// after they grew, before the worker hints that the weights are read.
	weightsReadQuiet = 10 * time.Second
)

// operationProgress is what the sampler saw of one load. The I/O fields are a
// hint for people, never a deadline signal: a checkpoint on a network
// filesystem reads in bursts the worker cannot see, and a CPU that spins is
// not progress.
type operationProgress struct {
	readBytes   int64
	readGrewAt  time.Time
	weightsRead bool
}

func (p operationProgress) report() workerctl.OperationProgress {
	return workerctl.OperationProgress{ReadBytes: p.readBytes, WeightsRead: p.weightsRead}
}

// observeReadBytes updates the hint from one sample of the read counter.
func (p *operationProgress) observeReadBytes(n int64, now time.Time) {
	if n > p.readBytes {
		p.readBytes = n
		p.readGrewAt = now
		p.weightsRead = false
		return
	}
	p.weightsRead = p.readBytes > 0 && !p.readGrewAt.IsZero() && now.Sub(p.readGrewAt) >= weightsReadQuiet
}

// runOperationProgress samples the watched loads until ctx ends.
func (s *backendSupervisor) runOperationProgress(ctx context.Context) {
	ticker := time.NewTicker(operationProgressInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.sampleOperationProgress(ctx, now)
		}
	}
}

// sampleOperationProgress takes one sample of every load whose process
// exists. The reads run outside s.mu: they touch the filesystem.
func (s *backendSupervisor) sampleOperationProgress(ctx context.Context, now time.Time) {
	type target struct {
		op  *loadOperation
		pid int
	}
	var targets []target
	s.mu.Lock()
	for _, op := range s.operations {
		bp, ok := s.processes[op.processKey]
		if !ok || (op.instance != "" && bp.instance != op.instance) {
			continue
		}
		targets = append(targets, target{op: op, pid: s.processPID(bp)})
	}
	s.mu.Unlock()

	// One goroutine per load: a slow read must not delay the sample of
	// another.
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Go(func() {
			if t.pid > 0 {
				if n, ok := s.readBytes(t.pid); ok {
					s.mu.Lock()
					t.op.progress.observeReadBytes(n, now)
					s.mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
}

func (s *backendSupervisor) processPID(bp *backendProcess) int {
	if s.pidOf != nil {
		return s.pidOf(bp)
	}
	if bp.proc == nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(bp.proc.CurrentPID()))
	if err != nil {
		return 0
	}
	return pid
}

func (s *backendSupervisor) readBytes(pid int) (int64, bool) {
	if s.readBytesFn != nil {
		return s.readBytesFn(pid)
	}
	return procReadBytes(pid)
}

// procReadBytes reads read_bytes from /proc/<pid>/io: the bytes the process
// caused to be fetched from storage. It is Linux only; elsewhere, or when the
// file cannot be read, it reports false.
func procReadBytes(pid int) (int64, bool) {
	f, err := os.Open(fmt.Sprintf("/proc/%d/io", pid))
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, value, ok := strings.Cut(sc.Text(), ":")
		if !ok || name != "read_bytes" {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		return n, err == nil
	}
	return 0, false
}
