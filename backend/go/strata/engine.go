package main

// engine drives one `strata --serve` child process over its line protocol.
//
// Protocol (verified against upstream src/program/generate.cpp, --serve block):
//
//	engine -> client  READY <ctx> [stop] [multi=N]   once, when the model is loaded
//	client -> engine  GEN <max_new> [key=value ...] <id,id,...>
//	client -> engine  GENI <max_new> [key=value ...] <embeddings file> <id,id,...>   (images; needs --vision)
//	engine -> client  T <id>                         one per generated token
//	engine -> client  LP <logprob> [id:logprob ...]  after each T when logprobs=K was asked for
//	engine -> client  DONE <produced> <prompt> <prompt_ms> <decode_ms> <finish> <accepted> <offered> <resumed> ...
//	engine -> client  ERR <message>                  ends the request
//	client -> engine  STOP                           cancel the request in flight
//	client -> engine  QUIT                           leave the serve loop
//
// Other lines (PP, YIELDED, ...) are progress or diagnostics and are skipped.
// When the engine is started with --batch it reports INFO batch_slots=N and
// serves up to N conversations at once: text requests are admitted with BGEN
// (which answers T/DONE/BADM on the main stream) and then decode as BT/BDONE
// frames on their slot, so several requests stream in parallel. Image and
// logprobs requests keep the exclusive one-at-a-time GEN path.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"
)

// engineConfig is everything needed to start and talk to the engine.
type engineConfig struct {
	Path         string        // engine executable
	Args         []string      // arguments placed before --serve (--pack, --max-context, ...)
	Env          []string      // extra KEY=VALUE entries
	ReadyTimeout time.Duration // how long to wait for READY
	StopTimeout  time.Duration // how long to wait for DONE after STOP before killing the engine
	StopResend   time.Duration // how often to send STOP again while waiting for DONE (default 1.5s)
}

// slotState is one --batch slot. ch receives the slot's BT/BDONE lines while a
// request owns the slot; frames of a freed slot are dropped by route().
type slotState struct {
	ch      chan string
	owner   bool
	lastUse time.Time
}

type engine struct {
	cfg engineConfig
	cmd *exec.Cmd

	stdin   io.WriteCloser
	lines   chan string   // lines from stdout; closed when the stream ends
	exited  chan struct{} // closed when the process has been reaped
	waitErr error         // valid once exited is closed

	ctxLen  int
	canStop bool

	// --batch: the engine runs up to INFO batch_slots concurrent conversations.
	// Text requests are multiplexed across slots (BGEN admission, then BT/BDONE);
	// image and logprobs requests stay on the exclusive solo path. batch==0 means
	// the engine has no slots and every request uses the one-at-a-time path.
	batch    atomic.Int32
	slots    []*slotState
	slotMu   sync.Mutex
	exclMu   sync.Mutex     // serializes a solo run with a BGEN admission phase
	sticky   map[uint64]int // conversation prefix hash -> preferred slot
	inFlight atomic.Int32

	reqMu sync.Mutex // one-at-a-time path (batch==0)
	wmu   sync.Mutex // serializes writes to stdin (STOP may race with a request line)

	busy atomicBool

	pumps sync.WaitGroup // the stdout and stderr readers

	tailMu sync.Mutex
	tail   []string // last stderr lines, for error messages
	errs   []string // ERR lines seen on stdout before READY
}

// defaultStopTimeout is how long a stopped request may take to end. Upstream
// documents stops of about 24 s on a two-GPU split, and the engine is killed
// when the time is up, so the default leaves a wide margin.
const defaultStopTimeout = 2 * time.Minute

var (
	errEngineDied = errors.New("strata engine exited")
	errNotReady   = errors.New("strata engine did not report READY")
)

// startEngine spawns the engine and waits for READY.
func startEngine(cfg engineConfig) (*engine, error) {
	if cfg.ReadyTimeout <= 0 {
		cfg.ReadyTimeout = 15 * time.Minute
	}
	if cfg.StopTimeout <= 0 {
		cfg.StopTimeout = defaultStopTimeout
	}
	if cfg.StopResend <= 0 {
		cfg.StopResend = 1500 * time.Millisecond
	}
	path, err := cleanExecutable(cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", cfg.Path, err)
	}
	args := append(append([]string{}, cfg.Args...), "--serve")
	cmd := exec.Command(path, args...) // #nosec G204 -- absolute regular file from the model's engine_path option, no shell, arguments passed as argv
	cmd.Env = append(os.Environ(), cfg.Env...)
	setChildAttrs(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Own pipes instead of StdoutPipe and StderrPipe: Wait closes those as
	// soon as the process has exited, which can cut off output still unread.
	// With plain files, Wait only reaps the process and the pumps read to EOF.
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	closeAll := func(fs ...*os.File) {
		for _, f := range fs {
			_ = f.Close()
		}
	}

	e := &engine{
		cfg:    cfg,
		cmd:    cmd,
		stdin:  stdin,
		lines:  make(chan string, 1024),
		exited: make(chan struct{}),
		sticky: map[uint64]int{},
	}

	started := make(chan error, 1)
	go e.supervise(started)
	if err := <-started; err != nil {
		closeAll(outR, outW, errR, errW)
		return nil, fmt.Errorf("start %s: %w", cfg.Path, err)
	}
	// The child has its own copies. Drop ours so the pumps see EOF when it exits.
	closeAll(outW, errW)
	e.pumps.Add(2)
	go e.pumpStdout(outR)
	go e.pumpStderr(errR)

	if err := e.waitReady(); err != nil {
		e.kill()
		return nil, err
	}
	return e, nil
}

// supervise starts the process and reaps it. The goroutine stays pinned to
// one OS thread for the life of the child: Linux ties PR_SET_PDEATHSIG to the
// thread that forked, so the thread must not exit while the child runs.
func (e *engine) supervise(started chan<- error) {
	lockThreadForChild()
	err := e.cmd.Start()
	started <- err
	if err != nil {
		close(e.exited)
		return
	}
	e.waitErr = e.cmd.Wait()
	close(e.exited)
}

func (e *engine) pumpStdout(r io.ReadCloser) {
	defer e.pumps.Done()
	defer close(e.lines)
	defer e.closeSlots()
	defer func() { _ = r.Close() }()
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		s, err := br.ReadString('\n')
		if s != "" {
			e.route(strings.TrimRight(s, "\r\n"))
		}
		if err != nil {
			return
		}
	}
}

// route sends one engine line to its consumer. BT/BDONE frames belong to a
// batch slot and go to that slot's channel while a request owns it; frames of
// a freed slot are dropped so they cannot leak into the next owner. Everything
// else (T, LP, DONE, BADM, PP, ERR, INFO) stays on the main stream for the
// request that holds the exclusive path.
func (e *engine) route(l string) {
	if strings.HasPrefix(l, "BT ") || strings.HasPrefix(l, "BDONE ") {
		f := strings.Fields(l)
		if len(f) >= 2 {
			if b, err := strconv.Atoi(f[1]); err == nil {
				e.slotMu.Lock()
				owned := e.batch.Load() > 0 && b >= 0 && b < len(e.slots) && e.slots[b].owner
				var ch chan string
				if owned {
					ch = e.slots[b].ch
				}
				e.slotMu.Unlock()
				if owned {
					ch <- l
					return
				}
			}
		}
		return // stale or malformed batch frame: drop
	}
	e.lines <- l
}

func (e *engine) pumpStderr(r io.ReadCloser) {
	defer e.pumps.Done()
	defer func() { _ = r.Close() }()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		l := sc.Text()
		xlog.Debug("strata engine", "stderr", l)
		e.tailMu.Lock()
		e.tail = append(e.tail, l)
		if len(e.tail) > 20 {
			e.tail = e.tail[1:]
		}
		e.tailMu.Unlock()
	}
}

// drainTimeout bounds the wait for the output readers after the engine has
// exited. They end at once unless a grandchild still holds the pipes open.
const drainTimeout = 5 * time.Second

// drained waits until both output readers have seen EOF, so that the stderr
// tail and the ERR lines are complete.
func (e *engine) drained() {
	done := make(chan struct{})
	go func() { e.pumps.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(drainTimeout):
		xlog.Warn("strata: engine output did not close after the engine exited")
	}
}

func (e *engine) stderrTail() string {
	e.tailMu.Lock()
	defer e.tailMu.Unlock()
	return strings.Join(e.tail, "\n")
}

func (e *engine) waitReady() error {
	timer := time.NewTimer(e.cfg.ReadyTimeout)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return fmt.Errorf("%w within %s", errNotReady, e.cfg.ReadyTimeout)
		case l, ok := <-e.lines:
			if !ok {
				<-e.exited
				e.drained()
				return fmt.Errorf("%w before READY (%v)%s", errEngineDied, e.waitErr, e.startReasons())
			}
			if strings.HasPrefix(l, "ERR") {
				// The engine may say why it cannot start before it exits.
				e.errs = append(e.errs, strings.TrimSpace(strings.TrimPrefix(l, "ERR")))
				continue
			}
			if strings.HasPrefix(l, "INFO") {
				// batch_slots=N is how many conversations the engine serves at
				// once; an engine that never says so has no batch slots.
				if n, ok := infoInt(l, "batch_slots"); ok && n > 0 {
					e.batch.Store(int32(n))
				}
				continue
			}
			if !strings.HasPrefix(l, "READY") {
				continue
			}
			f := strings.Fields(l)
			if len(f) < 2 {
				return fmt.Errorf("malformed READY line %q", l)
			}
			n, err := strconv.Atoi(f[1])
			if err != nil || n <= 0 {
				return fmt.Errorf("malformed READY line %q", l)
			}
			e.ctxLen = n
			for _, w := range f[2:] {
				if w == "stop" {
					e.canStop = true
				}
			}
			if b := e.batch.Load(); b > 0 {
				e.slots = make([]*slotState, b)
				for i := range e.slots {
					e.slots[i] = &slotState{ch: make(chan string, 256)}
				}
				xlog.Info("strata: engine serves", "batch_slots", b)
			}
			return nil
		}
	}
}

// startReasons is the engine's own account of a failed start: its ERR lines
// on stdout, then the tail of stderr.
func (e *engine) startReasons() string {
	var parts []string
	if len(e.errs) > 0 {
		parts = append(parts, strings.Join(e.errs, "; "))
	}
	if t := e.stderrTail(); t != "" {
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, "\n")
}

func (e *engine) tailSuffix() string {
	if t := e.stderrTail(); t != "" {
		return ": " + t
	}
	return ""
}

// infoInt reads a key=value field off an INFO line, e.g. batch_slots=8.
func infoInt(line, key string) (int, bool) {
	pre := key + "="
	for _, f := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(f, pre); ok {
			n, err := strconv.Atoi(v)
			return n, err == nil
		}
	}
	return 0, false
}

// pid returns the engine's process id, or 0.
func (e *engine) pid() int {
	if e.cmd != nil && e.cmd.Process != nil {
		return e.cmd.Process.Pid
	}
	return 0
}

func (e *engine) alive() bool {
	select {
	case <-e.exited:
		return false
	default:
		return true
	}
}

func (e *engine) send(line string) error {
	e.wmu.Lock()
	defer e.wmu.Unlock()
	_, err := io.WriteString(e.stdin, line+"\n")
	return err
}

// genRequest is one GEN (or, with Embeddings set, GENI) call.
type genRequest struct {
	MaxNew     int
	Keys       []string // sampling keys, already formatted key=value
	IDs        []int
	Embeddings string // GENI: file of image embeddings, in prompt order. No spaces or '=' in the path.
	Logprobs   *int   // top alternatives per token (0..20); nil: no LP lines
}

func (r genRequest) line() string {
	var b strings.Builder
	if r.Embeddings != "" {
		b.WriteString("GENI ")
	} else {
		b.WriteString("GEN ")
	}
	b.WriteString(strconv.Itoa(r.MaxNew))
	for _, k := range r.Keys {
		b.WriteByte(' ')
		b.WriteString(k)
	}
	if r.Logprobs != nil {
		b.WriteString(" logprobs=")
		b.WriteString(strconv.Itoa(max(0, min(*r.Logprobs, maxLogprobs))))
	}
	if r.Embeddings != "" {
		b.WriteByte(' ')
		b.WriteString(r.Embeddings)
	}
	b.WriteByte(' ')
	for i, id := range r.IDs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(id))
	}
	return b.String()
}

// bgenLine is the batch admission for slot b: BGEN <slot> <max_new> [keys] <ids>.
// The engine reads the prompt and first token as a GEN 1, then continues in the
// slot. Logprobs are not carried: a logprobs request stays on the solo path.
func (r genRequest) bgenLine(slot int) string {
	var b strings.Builder
	b.WriteString("BGEN ")
	b.WriteString(strconv.Itoa(slot))
	b.WriteByte(' ')
	b.WriteString(strconv.Itoa(r.MaxNew))
	for _, k := range r.Keys {
		b.WriteByte(' ')
		b.WriteString(k)
	}
	b.WriteByte(' ')
	for i, id := range r.IDs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(id))
	}
	return b.String()
}

// maxLogprobs is the engine's limit for logprobs=K.
const maxLogprobs = 20

// lpAlt is one alternative token of an LP line.
type lpAlt struct {
	ID int
	LP float64
}

// genToken is one generated token. When logprobs were asked for, LP is the
// log probability of the token the engine chose and Top lists the K most
// likely tokens (the chosen one may or may not be among them). It is the
// model's own distribution, before sampling, penalties and temperature.
type genToken struct {
	ID    int
	HasLP bool
	LP    float64
	Top   []lpAlt
}

// genResult is the DONE line of a request.
type genResult struct {
	Finish       string  // "stop", "length", "cancel"
	Produced     int     // tokens the engine generated (including the end token)
	PromptTokens int     // prompt length the engine saw
	Resumed      int     // prompt tokens served from the engine's conversation cache
	PromptMS     float64 // time to read the prompt
	DecodeMS     float64 // time to generate
}

// parseDone reads: DONE <produced> <prompt> <prompt_ms> <decode_ms> <finish> <accepted> <offered> <resumed> ...
func parseDone(l string) genResult {
	f := strings.Fields(l)
	var r genResult
	atoi := func(i int) int {
		if i < len(f) {
			n, _ := strconv.Atoi(f[i])
			return n
		}
		return 0
	}
	atof := func(i int) float64 {
		if i < len(f) {
			v, _ := strconv.ParseFloat(f[i], 64)
			return v
		}
		return 0
	}
	r.Produced, r.PromptTokens = atoi(1), atoi(2)
	r.PromptMS, r.DecodeMS = atof(3), atof(4)
	if len(f) > 5 {
		r.Finish = f[5]
	}
	r.Resumed = atoi(8)
	return r
}

// parseBDONE reads: BDONE <slot> <produced> <finish> <decode_ms> [read=<ms>] [drafts=...]
func parseBDONE(l string) genResult {
	f := strings.Fields(l)
	var r genResult
	atoi := func(i int) int {
		if i < len(f) {
			n, _ := strconv.Atoi(f[i])
			return n
		}
		return 0
	}
	atof := func(i int) float64 {
		if i < len(f) {
			v, _ := strconv.ParseFloat(f[i], 64)
			return v
		}
		return 0
	}
	r.Produced = atoi(2)
	if len(f) > 3 {
		r.Finish = f[3]
	}
	r.DecodeMS = atof(4)
	for _, w := range f[5:] {
		if v, ok := strings.CutPrefix(w, "read="); ok {
			ms, _ := strconv.ParseFloat(v, 64)
			r.PromptMS = ms
		}
	}
	return r
}

// parseLP reads: LP <logprob> [id:logprob ...] or LP nan.
func parseLP(l string, t *genToken) {
	f := strings.Fields(l)
	t.HasLP, t.LP, t.Top = false, 0, nil
	if len(f) < 2 || f[1] == "nan" {
		return
	}
	v, err := strconv.ParseFloat(f[1], 64)
	if err != nil {
		return
	}
	t.HasLP, t.LP = true, v
	for _, a := range f[2:] {
		idStr, lpStr, ok := strings.Cut(a, ":")
		if !ok {
			continue
		}
		id, err1 := strconv.Atoi(idStr)
		lp, err2 := strconv.ParseFloat(lpStr, 64)
		if err1 == nil && err2 == nil {
			t.Top = append(t.Top, lpAlt{ID: id, LP: lp})
		}
	}
}

// generate sends one request and calls onToken for each generated token. When
// the engine reports batch slots, text requests are multiplexed across them and
// decode in parallel; image and logprobs requests keep the exclusive path. With
// no slots every request uses the one-at-a-time path. If onToken returns an
// error, or ctx ends, the engine is asked to stop and the request is read to
// its end so the stream stays in step.
func (e *engine) generate(ctx context.Context, req genRequest, onToken func(genToken) error) (genResult, error) {
	if e.batch.Load() > 0 {
		return e.generateBatched(ctx, req, onToken)
	}
	e.reqMu.Lock()
	defer e.reqMu.Unlock()
	e.markBusy(1)
	defer e.markBusy(-1)
	return e.generateOne(ctx, req, onToken)
}

// markBusy tracks in-flight requests so the monitor reports BUSY while any runs.
func (e *engine) markBusy(delta int) {
	n := e.inFlight.Add(int32(delta))
	e.busy.Set(n > 0)
}

// generateOne runs one request on the exclusive path and reads it to its DONE.
func (e *engine) generateOne(ctx context.Context, req genRequest, onToken func(genToken) error) (genResult, error) {
	// A request that is already cancelled never reaches the engine.
	if err := ctx.Err(); err != nil {
		return genResult{}, err
	}
	if !e.alive() {
		e.drained()
		return genResult{}, fmt.Errorf("%w%s", errEngineDied, e.tailSuffix())
	}
	// A previous request that was read to its end leaves nothing behind but
	// diagnostics; drop them so they cannot be mistaken for this one's output.
	for drained := false; !drained; {
		select {
		case <-e.lines:
		default:
			drained = true
		}
	}
	if err := e.send(req.line()); err != nil {
		return genResult{}, fmt.Errorf("write request: %w", err)
	}

	var (
		stopped bool
		cbErr   error
		stopBy  <-chan time.Time
		resend  <-chan time.Time
		pending *genToken // with logprobs, a token waits for its LP line

		stopTimer  *time.Timer
		resendTick *time.Ticker
	)
	done := ctx.Done()
	sendStop := func() {
		if !e.canStop {
			return
		}
		if err := e.send("STOP"); err != nil {
			xlog.Warn("strata: STOP write failed", "error", err)
		}
	}
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		sendStop()
		t := time.NewTimer(e.cfg.StopTimeout)
		stopTimer = t
		stopBy = t.C
		// The engine clears its stop flag when it takes the next request off
		// its queue, so a STOP that arrives right after GEN can be lost. Send
		// it again until the request ends.
		if e.canStop {
			tk := time.NewTicker(e.cfg.StopResend)
			resendTick = tk
			resend = tk.C
		}
	}
	defer func() {
		if stopTimer != nil {
			stopTimer.Stop()
		}
		if resendTick != nil {
			resendTick.Stop()
		}
	}()
	deliver := func(t genToken) {
		if stopped || cbErr != nil {
			return // late tokens of a cancelled request are discarded
		}
		if err := onToken(t); err != nil {
			cbErr = err
			stop()
		}
	}
	flush := func() {
		if pending != nil {
			t := *pending
			pending = nil
			deliver(t)
		}
	}
	for {
		select {
		case <-done:
			done = nil
			stop()
		case <-resend:
			sendStop()
		case <-stopBy:
			xlog.Warn("strata: engine did not finish after STOP, killing it")
			e.kill()
			return genResult{}, fmt.Errorf("strata engine did not finish within %s after STOP; it was killed", e.cfg.StopTimeout)
		case l, ok := <-e.lines:
			if !ok {
				<-e.exited
				e.drained()
				return genResult{}, fmt.Errorf("%w mid-request (%v)%s", errEngineDied, e.waitErr, e.tailSuffix())
			}
			switch {
			case strings.HasPrefix(l, "T "):
				flush()
				id, err := strconv.Atoi(strings.TrimSpace(l[2:]))
				if err != nil {
					return genResult{}, fmt.Errorf("malformed token line %q", l)
				}
				if req.Logprobs != nil {
					pending = &genToken{ID: id}
				} else {
					deliver(genToken{ID: id})
				}
			case strings.HasPrefix(l, "LP"):
				if pending != nil {
					parseLP(l, pending)
					flush()
				}
			case l == "DONE" || strings.HasPrefix(l, "DONE "):
				flush()
				res := parseDone(l)
				if cbErr != nil {
					return res, cbErr
				}
				if err := ctx.Err(); err != nil && stopped {
					return res, err
				}
				return res, nil
			case strings.HasPrefix(l, "ERR"):
				msg := strings.TrimSpace(strings.TrimPrefix(l, "ERR"))
				if cbErr != nil {
					return genResult{}, cbErr
				}
				return genResult{}, fmt.Errorf("strata engine: %s", msg)
			}
			// PP, INFO and anything unknown: skipped.
		}
	}
}

// generateBatched is the --batch entry point. Text requests are multiplexed
// across slots; image and logprobs requests stay on the exclusive solo path.
func (e *engine) generateBatched(ctx context.Context, req genRequest, onToken func(genToken) error) (genResult, error) {
	e.markBusy(1)
	defer e.markBusy(-1)
	if err := ctx.Err(); err != nil {
		return genResult{}, err
	}
	if !e.alive() {
		e.drained()
		return genResult{}, fmt.Errorf("%w%s", errEngineDied, e.tailSuffix())
	}
	if req.Embeddings != "" || req.Logprobs != nil {
		return e.generateExclusive(ctx, req, onToken)
	}
	return e.generateSlot(ctx, req, onToken)
}

// generateExclusive runs an image or logprobs request on the solo path. The solo
// path and a BGEN admission must not share the main line stream, so this holds
// exclMu for the whole run and waits for the batch slots to clear first (the
// reference server does the same for pictures).
func (e *engine) generateExclusive(ctx context.Context, req genRequest, onToken func(genToken) error) (genResult, error) {
	e.exclMu.Lock()
	defer e.exclMu.Unlock()
	if err := ctx.Err(); err != nil {
		return genResult{}, err
	}
	for {
		if !e.alive() {
			e.drained()
			return genResult{}, fmt.Errorf("%w%s", errEngineDied, e.tailSuffix())
		}
		if e.idleSlots() {
			break
		}
		select {
		case <-ctx.Done():
			return genResult{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return e.generateOne(ctx, req, onToken)
}

// generateSlot admits a text request into a batch slot and reads it to its
// BDONE. The admission (prompt + first token) is answered on the main stream
// while exclMu is held; the remaining tokens arrive as BT frames on the slot's
// channel, so several requests stream in parallel.
func (e *engine) generateSlot(ctx context.Context, req genRequest, onToken func(genToken) error) (genResult, error) {
	e.exclMu.Lock()
	slot, err := e.acquireSlot(ctx, prefixKey(req.IDs))
	if err != nil {
		e.exclMu.Unlock()
		return genResult{}, err
	}
	defer e.releaseSlot(slot)

	// Drop diagnostics left by earlier requests so they cannot be mistaken for
	// this admission's output; we hold exclMu, so the main stream is ours.
	e.drainMain()
	if err := e.send(req.bgenLine(slot)); err != nil {
		e.exclMu.Unlock()
		return genResult{}, fmt.Errorf("write request: %w", err)
	}

	var (
		stopped    bool
		cbErr      error
		stopBy     <-chan time.Time
		resend     <-chan time.Time
		stopTimer  *time.Timer
		resendTick *time.Ticker
		done       = ctx.Done()
	)
	// A batch slot is cancelled with BSTOP <slot>, which the engine honours even
	// for a slot that has not started decoding. STOP is not sent: it cancels the
	// in-flight request globally and would stop the other conversations too.
	sendBstop := func() {
		if err := e.send("BSTOP " + strconv.Itoa(slot)); err != nil {
			xlog.Warn("strata: BSTOP write failed", "error", err)
		}
	}
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		sendBstop()
		t := time.NewTimer(e.cfg.StopTimeout)
		stopTimer = t
		stopBy = t.C
		if e.cfg.StopResend > 0 {
			tk := time.NewTicker(e.cfg.StopResend)
			resendTick = tk
			resend = tk.C
		}
	}
	defer func() {
		if stopTimer != nil {
			stopTimer.Stop()
		}
		if resendTick != nil {
			resendTick.Stop()
		}
	}()
	deliver := func(t genToken) {
		if stopped || cbErr != nil {
			return // late tokens of a cancelled request are discarded
		}
		if err := onToken(t); err != nil {
			cbErr = err
			stop()
		}
	}

	// Admission: read the main stream until BADM. The first token arrives as T;
	// the admission DONE is informational (BDONE carries the result).
admission:
	for {
		select {
		case <-done:
			done = nil
			stop()
		case <-resend:
			sendBstop()
		case <-stopBy:
			xlog.Warn("strata: engine did not finish after BSTOP, killing it")
			e.kill()
			e.exclMu.Unlock()
			return genResult{}, fmt.Errorf("strata engine did not finish within %s after BSTOP; it was killed", e.cfg.StopTimeout)
		case l, ok := <-e.lines:
			if !ok {
				<-e.exited
				e.drained()
				e.exclMu.Unlock()
				return genResult{}, fmt.Errorf("%w mid-request (%v)%s", errEngineDied, e.waitErr, e.tailSuffix())
			}
			switch {
			case strings.HasPrefix(l, "T "):
				id, err := strconv.Atoi(strings.TrimSpace(l[2:]))
				if err != nil {
					e.exclMu.Unlock()
					return genResult{}, fmt.Errorf("malformed token line %q", l)
				}
				deliver(genToken{ID: id})
			case l == "DONE" || strings.HasPrefix(l, "DONE "):
				// admission answer; the slot's BDONE is the result
			case strings.HasPrefix(l, "BADM "):
				e.exclMu.Unlock()
				break admission
			case strings.HasPrefix(l, "ERR"):
				e.exclMu.Unlock()
				if cbErr != nil {
					return genResult{}, cbErr
				}
				return genResult{}, fmt.Errorf("strata engine: %s", strings.TrimSpace(strings.TrimPrefix(l, "ERR")))
			}
			// LP, PP and anything unknown: skipped.
		}
	}

	// Slot phase: BT frames carry the remaining tokens, BDONE ends the request.
	ch := e.slotCh(slot)
	for {
		select {
		case <-done:
			done = nil
			if !stopped {
				stop()
			}
		case <-resend:
			sendBstop()
		case <-stopBy:
			xlog.Warn("strata: engine did not finish after BSTOP, killing it")
			e.kill()
			return genResult{}, fmt.Errorf("strata engine did not finish within %s after BSTOP; it was killed", e.cfg.StopTimeout)
		case l, ok := <-ch:
			if !ok {
				<-e.exited
				e.drained()
				return genResult{}, fmt.Errorf("%w mid-request (%v)%s", errEngineDied, e.waitErr, e.tailSuffix())
			}
			switch {
			case strings.HasPrefix(l, "BT "):
				f := strings.Fields(l)
				if len(f) >= 3 {
					if id, err := strconv.Atoi(f[2]); err == nil {
						deliver(genToken{ID: id})
					}
				}
			case strings.HasPrefix(l, "BDONE "):
				res := parseBDONE(l)
				if cbErr != nil {
					return res, cbErr
				}
				if err := ctx.Err(); err != nil && stopped {
					return res, err
				}
				return res, nil
			case strings.HasPrefix(l, "ERR"):
				if cbErr != nil {
					return genResult{}, cbErr
				}
				return genResult{}, fmt.Errorf("strata engine: %s", strings.TrimSpace(strings.TrimPrefix(l, "ERR")))
			}
		}
	}
}

// acquireSlot claims a free batch slot, preferring the slot a conversation used
// before (the engine keeps one conversation per slot, so sticking a follow-up to
// the same slot lets it resume instead of re-reading the prompt).
func (e *engine) acquireSlot(ctx context.Context, key uint64) (int, error) {
	for {
		e.slotMu.Lock()
		if !e.alive() {
			e.slotMu.Unlock()
			return 0, errEngineDied
		}
		if s, ok := e.sticky[key]; ok && s >= 0 && s < len(e.slots) && !e.slots[s].owner {
			e.claimSlot(s, key)
			e.slotMu.Unlock()
			return s, nil
		}
		best := -1
		for b := range e.slots {
			if !e.slots[b].owner && (best < 0 || e.slots[b].lastUse.Before(e.slots[best].lastUse)) {
				best = b
			}
		}
		if best >= 0 {
			e.claimSlot(best, key)
			e.slotMu.Unlock()
			return best, nil
		}
		e.slotMu.Unlock()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// claimSlot marks slot b owned by the conversation key. Caller holds slotMu.
func (e *engine) claimSlot(b int, key uint64) {
	e.slots[b].owner = true
	e.slots[b].lastUse = time.Now()
	e.sticky[key] = b
	if len(e.sticky) > 512 {
		e.sticky = map[uint64]int{}
	}
}

func (e *engine) releaseSlot(b int) {
	e.slotMu.Lock()
	if b >= 0 && b < len(e.slots) {
		e.slots[b].owner = false
		e.slots[b].lastUse = time.Now()
	}
	e.slotMu.Unlock()
}

// idleSlots reports whether no batch slot is owned (the solo path needs this).
func (e *engine) idleSlots() bool {
	if e.batch.Load() == 0 {
		return true
	}
	e.slotMu.Lock()
	defer e.slotMu.Unlock()
	for _, s := range e.slots {
		if s.owner {
			return false
		}
	}
	return true
}

func (e *engine) slotCh(b int) chan string {
	e.slotMu.Lock()
	defer e.slotMu.Unlock()
	if b >= 0 && b < len(e.slots) {
		return e.slots[b].ch
	}
	return nil
}

// closeSlots releases every slot channel when the engine's output ends, so a
// request blocked on a slot frame sees the close instead of hanging.
func (e *engine) closeSlots() {
	e.slotMu.Lock()
	defer e.slotMu.Unlock()
	for _, s := range e.slots {
		if s != nil {
			close(s.ch)
		}
	}
}

// drainMain drops buffered main-stream lines so stale diagnostics cannot be
// mistaken for the current request's output.
func (e *engine) drainMain() {
	for drained := false; !drained; {
		select {
		case <-e.lines:
		default:
			drained = true
		}
	}
}

// prefixKey hashes the start of a prompt so a conversation's follow-up prefers
// the slot that read it before. Only the first tokens matter: they identify the
// shared system prompt and history prefix.
func prefixKey(ids []int) uint64 {
	n := min(len(ids), 32)
	var h uint64 = 14695981039346656037
	for i := 0; i < n; i++ {
		h ^= uint64(ids[i])
		h *= 1099511628211
	}
	return h
}

// kill ends the engine at once and waits for it.
func (e *engine) kill() {
	if e.cmd.Process != nil {
		_ = e.cmd.Process.Kill()
	}
	<-e.exited
}

// close asks the engine to leave its serve loop and kills it if it does not.
func (e *engine) close() {
	if !e.alive() {
		return
	}
	_ = e.send("QUIT")
	_ = e.stdin.Close()
	select {
	case <-e.exited:
	case <-time.After(10 * time.Second):
		e.kill()
	}
}
