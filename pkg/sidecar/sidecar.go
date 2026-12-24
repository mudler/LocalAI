// Package sidecar runs a model server as a child process of a backend, on a
// free loopback port, for backends that pass their requests on to a server
// over HTTP.
//
// The child runs in its own process group, so a signal also reaches an
// engine it starts, and on Linux it dies with the backend. Its errors carry
// the last lines it wrote, because a server that fails to start or dies
// usually says why on its output. Readiness is a probe the backend gives,
// since every server has its own way of saying it is ready.
package sidecar

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// TailLines is the number of output lines of the child that errors carry.
const TailLines = 40

// lineTail keeps the last lines a process wrote, for error messages.
type lineTail struct {
	mu    sync.Mutex
	lines []string
}

func (t *lineTail) add(l string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, l)
	if len(t.lines) > TailLines {
		t.lines = t.lines[len(t.lines)-TailLines:]
	}
}

// scanLinesKeepCR is bufio.ScanLines without dropping the carriage return
// before a newline.
func scanLinesKeepCR(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func (t *lineTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}

// Config describes the child to start.
type Config struct {
	// Backend starts every error and log line, as in "colibri: ...".
	Backend string
	// Server names the child in errors and logs, as in "coli serve exited".
	Server string
	// Command gives the program and its arguments for the port the child
	// must listen on, on 127.0.0.1.
	Command func(port int) (prog string, args []string)
	// Env is the whole environment of the child.
	Env []string
	// Dir is the working directory of the child.
	Dir string
	// Ready reports whether the child at baseURL serves requests. Start
	// asks it every 250 ms until it is true.
	Ready func(ctx context.Context, baseURL string) bool
	// StartTimeout bounds the wait for Ready.
	StartTimeout time.Duration
	// StopTimeout is the time a child that never got ready has between
	// SIGTERM and SIGKILL.
	StopTimeout time.Duration
	// LogFields are added to the log line of a start.
	LogFields []any
	// Output, when set, sees each line the child writes, in order, before
	// the line goes into the tail that errors carry and into the debug log,
	// and returns what to keep of it; an empty result drops the line. A
	// backend uses it to learn from the child's output and to keep text it
	// must not repeat out of errors and logs. A line keeps the carriage
	// return before its newline, so that a backend that counts the bytes of
	// the output counts them all.
	Output func(line string) string
}

// Process is one running child.
type Process struct {
	backend string
	server  string
	baseURL string

	cmd    *exec.Cmd
	pid    int
	tail   lineTail
	output func(string) string

	done    chan struct{} // closed when the process has exited and its output is read
	exitErr error         // valid after done is closed

	stopOnce sync.Once
}

// freePort asks the kernel for a free loopback port. Another process can
// take it before the child binds it; the start then fails with the bind
// error in the output tail and the caller tries again.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Start starts the child and waits until Ready reports it ready. A start
// that fails reports the exit status and the last lines the child wrote.
func Start(ctx context.Context, cfg Config) (*Process, error) {
	port, err := freePort()
	if err != nil {
		return nil, fmt.Errorf("%s: no free loopback port: %w", cfg.Backend, err)
	}
	prog, argv := cfg.Command(port)

	p := &Process{
		backend: cfg.Backend,
		server:  cfg.Server,
		baseURL: "http://127.0.0.1:" + strconv.Itoa(port),
		done:    make(chan struct{}),
		output:  cfg.Output,
	}
	// #nosec G204 -- the backend chooses prog from its package or an admin's model options; argv is passed without a shell
	cmd := exec.Command(prog, argv...)
	cmd.Env = cfg.Env
	cmd.Dir = cfg.Dir
	setChildAttrs(cmd)
	p.cmd = cmd

	// One pipe for stdout and stderr: a server prints its start errors on
	// either. The read end sees EOF only when every writer is gone, an
	// engine grandchild included, so the supervisor waits for it with a
	// bound.
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = w, w

	started := make(chan error, 1)
	go p.supervise(r, w, started)
	if err := <-started; err != nil {
		return nil, fmt.Errorf("%s: cannot start %s: %w", cfg.Backend, prog, err)
	}
	xlog.Info(cfg.Backend+": "+cfg.Server+" started", append([]any{"pid", p.pid, "port", port}, cfg.LogFields...)...)

	if err := p.waitReady(ctx, cfg.Ready, cfg.StartTimeout); err != nil {
		p.Stop(cfg.StopTimeout)
		return nil, err
	}
	return p, nil
}

// supervise starts the process and stays with it until it exits. On Linux
// the child dies with the thread that started it (PDEATHSIG), so this
// goroutine keeps its OS thread for the life of the child.
func (p *Process) supervise(r, w *os.File, started chan<- error) {
	lockThreadForChild()

	pumped := make(chan struct{})
	err := p.cmd.Start()
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		p.exitErr = err
		close(p.done)
		started <- err
		return
	}
	p.pid = p.cmd.Process.Pid
	started <- nil

	go func() {
		defer close(pumped)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		sc.Split(scanLinesKeepCR)
		for sc.Scan() {
			l := sc.Text()
			if p.output != nil {
				if l = p.output(l); l == "" {
					continue
				}
			}
			l = strings.TrimSuffix(l, "\r")
			p.tail.add(l)
			xlog.Debug(p.backend + ": " + l)
		}
	}()

	p.exitErr = p.cmd.Wait()
	// The child is gone; anything it started (an engine) goes with it.
	killGroup(p.pid)
	// Read what is left in the pipe before anyone reports the exit, or the
	// reason the child printed last is missing from the error.
	select {
	case <-pumped:
	case <-time.After(3 * time.Second):
	}
	_ = r.Close()
	close(p.done)
}

// BaseURL is the address of the child, as http://127.0.0.1:PORT.
func (p *Process) BaseURL() string { return p.baseURL }

// Pid is the process id of the child, which is also its process group id.
func (p *Process) Pid() int { return p.pid }

// Done is closed when the child has exited and its output is read.
func (p *Process) Done() <-chan struct{} { return p.done }

// Alive reports whether the child is still running.
func (p *Process) Alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// ExitReason describes how the child ended, with its output tail.
func (p *Process) ExitReason() string {
	reason := p.server + " exited"
	if p.exitErr != nil {
		reason += ": " + p.exitErr.Error()
	}
	if t := p.tail.String(); t != "" {
		reason += "\n--- last output of " + p.server + " ---\n" + t
	}
	return reason
}

func (p *Process) waitReady(ctx context.Context, ready func(context.Context, string) bool, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			return errors.New(p.backend + ": " + p.ExitReason())
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("%s: %s was not ready after %s\n--- last output of %s ---\n%s", p.backend, p.server, timeout, p.server, p.tail.String())
		case <-tick.C:
			if ready(ctx, p.baseURL) {
				return nil
			}
		}
	}
}

// Stop ends the process group: SIGTERM first, so the engine can save its
// state, then SIGKILL after the timeout. It returns once the child has
// exited; later calls return at once.
func (p *Process) Stop(timeout time.Duration) {
	p.stopOnce.Do(func() {
		if !p.Alive() {
			return
		}
		termGroup(p.pid)
		select {
		case <-p.done:
			return
		case <-time.After(timeout):
		}
		xlog.Warn(p.backend+": "+p.server+" did not stop in time, killing it", "pid", p.pid)
		killGroup(p.pid)
		<-p.done
	})
}

// GroupRSS is the resident memory of the child and every process in its
// group, in bytes. It is 0 where the platform does not report it (outside
// Linux).
func (p *Process) GroupRSS() uint64 { return groupRSS(p.pid) }
