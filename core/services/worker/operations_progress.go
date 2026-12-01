package worker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// operationProgressInterval is how often the worker samples the loads it
	// watches. The controller renews every few seconds and reads the latest
	// sample from the renew reply.
	operationProgressInterval = 2 * time.Second

	// loadProgressTimeout bounds one LoadProgress call. A backend busy in
	// LoadModel must still answer from another thread; one that does not is
	// asked again on the next sample.
	loadProgressTimeout = 1500 * time.Millisecond

	// loadProgressMaxTimeouts is how many polls in a row may time out before
	// the sampler stops asking. A backend with a single gRPC worker thread
	// (the Python backends) queues every poll behind LoadModel, so each one
	// times out for the whole load and never answers Unimplemented.
	loadProgressMaxTimeouts = 3

	// weightsReadQuiet is how long the reads of a backend must stay flat,
	// after they grew, before the worker hints that the weights are read.
	weightsReadQuiet = 10 * time.Second
)

// operationProgress is what the sampler saw of one load. The I/O fields are a
// hint for people, never a deadline signal: a checkpoint on a network
// filesystem reads in bursts the worker cannot see, and a CPU that spins is
// not progress.
//
// The load progress is different: the backend itself reports it (the
// LoadProgress RPC), and the controller counts an advance as progress of the
// load phase.
type operationProgress struct {
	readBytes   int64
	readGrewAt  time.Time
	weightsRead bool

	loadReported bool
	loadProgress float64
	loadStage    string
	// loadUnsupported is set once the backend answered Unimplemented, or
	// timed out loadProgressMaxTimeouts polls in a row, so the sampler stops
	// asking it.
	loadUnsupported bool
	// loadTimeouts counts the polls in a row that timed out.
	loadTimeouts int
}

func (p operationProgress) report() workerctl.OperationProgress {
	out := workerctl.OperationProgress{ReadBytes: p.readBytes, WeightsRead: p.weightsRead}
	if p.loadReported {
		v := p.loadProgress
		out.LoadProgress = &v
		out.LoadStage = p.loadStage
	}
	return out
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
// exists. The reads run outside s.mu: they touch the filesystem. That includes
// the pid, which the process manager reads from a file.
func (s *backendSupervisor) sampleOperationProgress(ctx context.Context, now time.Time) {
	type target struct {
		op   *loadOperation
		bp   *backendProcess
		addr string
		// ask is true when the backend should be asked for its load
		// progress: it answers health checks and did not refuse the RPC.
		ask bool
	}
	var targets []target
	s.mu.Lock()
	for _, op := range s.operations {
		bp, ok := s.processes[op.processKey]
		if !ok || (op.instance != "" && bp.instance != op.instance) {
			continue
		}
		targets = append(targets, target{op: op, bp: bp, addr: bp.addr,
			ask: bp.serving && !op.progress.loadUnsupported})
	}
	s.mu.Unlock()

	// One goroutine per load: a backend that is slow to answer must not delay
	// the sample of another.
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Go(func() {
			if pid := s.processPID(t.bp); pid > 0 {
				if n, ok := s.readBytes(pid); ok {
					s.mu.Lock()
					t.op.progress.observeReadBytes(n, now)
					s.mu.Unlock()
				}
			}
			if t.ask {
				s.sampleLoadProgress(ctx, t.op, t.addr)
			}
		})
	}
	wg.Wait()
}

// sampleLoadProgress asks one backend for its load progress. Unimplemented
// marks the backend as one that reports none, and so do several timeouts in a
// row; any other failure keeps the last value, and the next sample asks again.
func (s *backendSupervisor) sampleLoadProgress(ctx context.Context, op *loadOperation, addr string) {
	callCtx, cancel := context.WithTimeout(ctx, loadProgressTimeout)
	defer cancel()
	resp, err := s.loadProgress(callCtx, addr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if isPollTimeout(err) {
		op.progress.loadTimeouts++
	} else {
		op.progress.loadTimeouts = 0
	}
	switch {
	case status.Code(err) == codes.Unimplemented:
		op.progress.loadUnsupported = true
	case op.progress.loadTimeouts >= loadProgressMaxTimeouts:
		op.progress.loadUnsupported = true
		xlog.Debug("Backend does not answer load progress polls during the load; no longer asking",
			"operation", op.id, "timeouts", op.progress.loadTimeouts)
	case err != nil:
		xlog.Debug("Load progress poll failed", "operation", op.id, "error", err)
	case resp.GetReported():
		op.progress.loadReported = true
		op.progress.loadProgress = min(max(float64(resp.GetProgress()), 0), 1)
		op.progress.loadStage = resp.GetStage()
	}
}

func isPollTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded
}

func (s *backendSupervisor) loadProgress(ctx context.Context, addr string) (*pb.LoadProgressResponse, error) {
	if s.loadProgressFn != nil {
		return s.loadProgressFn(ctx, addr)
	}
	client := grpc.NewClientWithToken(addr, false, nil, false, s.cfg.dataToken)
	defer grpc.CloseBackend(client)
	lp, ok := client.(interface {
		LoadProgress(context.Context) (*pb.LoadProgressResponse, error)
	})
	if !ok {
		return nil, status.Error(codes.Unimplemented, "the client cannot ask for load progress")
	}
	return lp.LoadProgress(ctx)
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
