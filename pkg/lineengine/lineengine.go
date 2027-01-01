// Package lineengine drives an inference engine that runs as a child process
// and speaks a line protocol on its standard input and output.
//
// The shape of the protocol is shared by the engines it serves:
//
//	engine -> client  READY <ctx> [words ...]   once, when the model is loaded
//	client -> engine  <request line>            built by the caller (Request.Line)
//	engine -> client  T <id>                    one per generated token
//	engine -> client  <logprob line>            after each T when the request asked for logprobs
//	engine -> client  DONE <fields ...>         ends the request
//	engine -> client  ERR <message>             ends the request
//	client -> engine  STOP                      cancel the request in flight
//	client -> engine  QUIT                      leave the serve loop
//
// Other lines (INFO, PP, ...) are progress or diagnostics and are skipped.
// The engine serves one request at a time, unless the caller asks for batch
// mode and the engine reports slots (see [Engine.GenerateBatch]).
//
// Some engines print the logprob line before its token line and put the token
// id in it ([Protocol.LogprobFirst]), use another first word for the token
// line ([Protocol.TokenPrefix]), or read a text prompt after the request line
// ([Payloader]).
//
// What differs between engines is passed in a [Protocol]: the prefix of the
// logprob line and how it is parsed, how the DONE and READY lines are parsed,
// and, through [Request], how a request is written. The package owns the rest:
// starting the process with its arguments and environment, the stdout line
// pump, the tail of stderr kept for error messages, waiting for READY with a
// timeout (and the ERR lines that come before it), serializing requests,
// STOP with periodic resend and a kill when the engine ignores it, and QUIT.
package lineengine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"
)

// Config is everything needed to start and talk to the engine.
type Config struct {
	// Name prefixes the log lines and error messages ("strata" gives "strata
	// engine exited"). It does not affect the protocol.
	Name string
	Path string // engine executable: an absolute path to a regular file
	// Args are placed before ServeArgs.
	Args []string
	// ServeArgs switch the engine into its serve loop. Empty means "--serve".
	ServeArgs []string
	Env       []string // extra KEY=VALUE entries
	// ReadyTimeout is how long to wait for READY (default 15 minutes).
	ReadyTimeout time.Duration
	// StopTimeout is how long to wait for DONE after STOP before killing the
	// engine (default 2 minutes).
	StopTimeout time.Duration
	// StopResend is how often to send STOP again while waiting for DONE
	// (default 1.5 s).
	StopResend time.Duration
	// Batch turns on the slot protocol when the engine reports slots
	// (Ready.Slots > 0): GenerateBatch runs requests at the same time, one per
	// slot. Without it, or with an engine that reports no slots, every request
	// goes through Generate, one at a time.
	Batch bool
}

// DefaultStopTimeout is how long a stopped request may take to end. Upstream
// documents stops of about 24 s on a two-GPU split, and the engine is killed
// when the time is up, so the default leaves a wide margin.
const DefaultStopTimeout = 2 * time.Minute

// Ready is the parsed READY line, with the INFO lines printed before it.
type Ready struct {
	CtxLen  int
	CanStop bool     // the engine understands STOP
	Words   []string // every word after the context length, as text (stop, multi=N, ...)
	// Info holds the key=value words of the INFO lines that came before
	// READY; a later line replaces an earlier value.
	Info map[string]string
	// Slots is the number of batch slots the engine runs: INFO batch_slots=N,
	// else READY multi=N, else 0.
	Slots int
}

// Alt is one alternative token of a logprob line.
type Alt struct {
	ID int
	LP float64
}

// Token is one generated token. When logprobs were asked for, LP is the log
// probability of the token the engine chose and Top lists the most likely
// tokens (the chosen one may or may not be among them).
type Token struct {
	ID    int
	HasLP bool
	LP    float64
	Top   []Alt
}

// Result is the DONE line of a request. Parsers fill the fields their engine
// reports and leave the others zero; Raw and Fields always hold the line, so
// an engine's extra fields stay available as text.
type Result struct {
	Finish       string  // "stop", "length", "cancel"
	Produced     int     // tokens the engine generated (including the end token)
	PromptTokens int     // prompt length the engine saw
	Resumed      int     // prompt tokens served from the engine's conversation cache
	PromptMS     float64 // time to read the prompt
	DecodeMS     float64 // time to generate

	Raw    string   // the DONE line, without the line ending
	Fields []string // Raw split on white space; Fields[0] is "DONE"
}

// Request is one request of the caller's protocol.
type Request interface {
	// Line is the command line to write to the engine, without the line ending.
	Line() string
	// WantsLogprobs tells that the engine answers each T line with a logprob
	// line, so a token waits for it before it is delivered.
	WantsLogprobs() bool
}

// Payloader is a request that sends data after its line, such as the text of a
// prompt the engine tokenizes itself. The payload follows the line ending as
// it is, with no line ending of its own; the request line must say its length.
type Payloader interface {
	Payload() string
}

// SlotRequest is a request that can run in a batch slot.
type SlotRequest interface {
	Request
	// SlotLine is the command line that runs the request in slot, without
	// the line ending.
	SlotLine(slot int) string
}

// RequestError is an ERR line that ended one request. The engine is still up
// and serves the next request.
type RequestError struct {
	Engine string // the engine's name
	Msg    string // the text after ERR
	Err    error  // a sentinel of this package the error matches, or nil
}

func (e *RequestError) Error() string { return e.Engine + " engine: " + e.Msg }
func (e *RequestError) Unwrap() error { return e.Err }

// Protocol holds the parts of the line protocol that differ between engines.
// The zero value is not usable: LogprobPrefix is required when a request asks
// for logprobs. Every function is optional.
type Protocol struct {
	// LogprobPrefix is the first word of a logprob line ("LP").
	LogprobPrefix string
	// ParseLogprob fills the logprob fields of t from a line that starts with
	// LogprobPrefix. It must reset them first. Nil: the lines are ignored.
	ParseLogprob func(line string, t *Token)
	// ParseDone reads a DONE line. Nil: only Raw and Fields are set.
	ParseDone func(line string) Result
	// ParseReady reads a READY line. Nil: [ParseReady].
	ParseReady func(line string) (Ready, error)
	// TokenPrefix is the first word of a token line. Empty: "T".
	TokenPrefix string
	// LogprobFirst tells that the logprob line comes before its token line
	// and names the token, as in "P <id> <lp> [<id>:<lp> ...]". ParseLogprob
	// then also sets Token.ID, and the logprobs go to the next token whose id
	// matches. In batch slots the line is "B<prefix> <slot> ..." and the
	// parser gets it with the slot removed: "<prefix> ...".
	LogprobFirst bool
	// ParseSlotDone reads the line that ends a batch slot,
	// "BDONE <slot> <produced> <finish> <ms> ...". Nil: [ParseSlotDone].
	ParseSlotDone func(line string) Result
}

// ParseSlotDone reads: BDONE <slot> <produced> <finish> <decode_ms> ...
func ParseSlotDone(l string) Result {
	f := strings.Fields(l)
	var r Result
	if len(f) > 2 {
		r.Produced, _ = strconv.Atoi(f[2])
	}
	if len(f) > 3 {
		r.Finish = f[3]
	}
	if len(f) > 4 {
		r.DecodeMS, _ = strconv.ParseFloat(f[4], 64)
	}
	return r
}

// ParseIDLogprob reads: <prefix> <id> <lp> [<id>:<lp> ...], the logprob line
// of [Protocol.LogprobFirst]. It sets the token id as well.
func ParseIDLogprob(l string, t *Token) {
	f := strings.Fields(l)
	t.HasLP, t.LP, t.Top = false, 0, nil
	if len(f) < 3 {
		return
	}
	id, err := strconv.Atoi(f[1])
	if err != nil {
		return
	}
	t.ID = id
	v, err := strconv.ParseFloat(f[2], 64)
	if err != nil || math.IsNaN(v) {
		return
	}
	t.HasLP, t.LP = true, v
	for _, a := range f[3:] {
		idStr, lpStr, ok := strings.Cut(a, ":")
		if !ok {
			continue
		}
		i, err1 := strconv.Atoi(idStr)
		lp, err2 := strconv.ParseFloat(lpStr, 64)
		if err1 == nil && err2 == nil {
			t.Top = append(t.Top, Alt{ID: i, LP: lp})
		}
	}
}

// readyFacts adds the INFO facts and the slot count to r.
func readyFacts(r Ready, info map[string]string) Ready {
	r.Info = info
	if n, err := strconv.Atoi(info["batch_slots"]); err == nil && n > 0 {
		r.Slots = n
		return r
	}
	for _, w := range r.Words {
		if v, ok := strings.CutPrefix(w, "multi="); ok {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				r.Slots = n
			}
		}
	}
	return r
}

// ParseReady reads: READY <ctx> [word ...]. The word "stop" tells that the
// engine understands STOP.
func ParseReady(l string) (Ready, error) {
	f := strings.Fields(l)
	if len(f) < 2 {
		return Ready{}, fmt.Errorf("malformed READY line %q", l)
	}
	n, err := strconv.Atoi(f[1])
	if err != nil || n <= 0 {
		return Ready{}, fmt.Errorf("malformed READY line %q", l)
	}
	r := Ready{CtxLen: n, Words: append([]string(nil), f[2:]...)}
	for _, w := range f[2:] {
		if w == "stop" {
			r.CanStop = true
		}
	}
	return r, nil
}

var (
	// ErrEngineDied is wrapped by the errors for an engine that exited. The
	// message of the error names the engine ("strata engine exited").
	ErrEngineDied = errors.New("engine exited")
	// ErrNotReady is wrapped by the error for an engine that did not print
	// READY in time.
	ErrNotReady = errors.New("engine did not report READY")
)

// namedError keeps the engine's name in the message and still matches its
// sentinel with errors.Is.
type namedError struct {
	msg  string
	kind error
}

func (e *namedError) Error() string { return e.msg }
func (e *namedError) Unwrap() error { return e.kind }

// Engine is one running engine process.
type Engine struct {
	cfg   Config
	proto Protocol
	cmd   *exec.Cmd

	stdin io.WriteCloser
	lines chan string // lines from stdout; closed when the stream ends
	// ctl is what Generate and the admissions read: lines itself, or in
	// batch mode the lines that do not belong to a slot.
	ctl     chan string
	info    map[string]string // INFO facts before READY
	exited  chan struct{}     // closed when the process has been reaped
	waitErr error             // valid once exited is closed

	ready Ready

	reqMu sync.Mutex // one request at a time
	wmu   sync.Mutex // serializes writes to stdin (STOP may race with a request line)

	busy atomic.Bool

	pumps sync.WaitGroup // the stdout and stderr readers

	batch *batchState // nil unless batch mode is on

	tailMu sync.Mutex
	tail   []string // last stderr lines, for error messages
	errs   []string // ERR lines seen on stdout before READY
}

// Start spawns the engine and waits for READY.
func Start(cfg Config, proto Protocol) (*Engine, error) {
	if cfg.ReadyTimeout <= 0 {
		cfg.ReadyTimeout = 15 * time.Minute
	}
	if cfg.StopTimeout <= 0 {
		cfg.StopTimeout = DefaultStopTimeout
	}
	if cfg.StopResend <= 0 {
		cfg.StopResend = 1500 * time.Millisecond
	}
	if len(cfg.ServeArgs) == 0 {
		cfg.ServeArgs = []string{"--serve"}
	}
	path, err := CleanExecutable(cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", cfg.Path, err)
	}
	args := append(append([]string{}, cfg.Args...), cfg.ServeArgs...)
	cmd := exec.Command(path, args...) // #nosec G204 -- absolute regular file from the model's engine_path option, no shell, arguments passed as argv
	// Environ is the parent environment; cfg.Env comes after it and wins.
	cmd.Env = append(cmd.Environ(), cfg.Env...)
	SetChildAttrs(cmd)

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

	e := &Engine{
		cfg:    cfg,
		proto:  proto,
		cmd:    cmd,
		stdin:  stdin,
		lines:  make(chan string, 1024),
		exited: make(chan struct{}),
		info:   map[string]string{},
	}
	e.ctl = e.lines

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
		e.Kill()
		return nil, err
	}
	if cfg.Batch && e.ready.Slots > 0 {
		e.startBatch(e.ready.Slots)
	}
	return e, nil
}

// CtxLen is the context length from the READY line.
func (e *Engine) CtxLen() int { return e.ready.CtxLen }

// CanStop tells whether the engine understands STOP.
func (e *Engine) CanStop() bool { return e.ready.CanStop }

// Ready is the parsed READY line, including the words this package does not read.
func (e *Engine) Ready() Ready { return e.ready }

// Busy tells whether a request is in flight.
func (e *Engine) Busy() bool { return e.busy.Load() || e.slotsBusy() }

func (e *Engine) died() error {
	return &namedError{msg: e.cfg.Name + " engine exited", kind: ErrEngineDied}
}

func (e *Engine) notReady() error {
	return &namedError{msg: e.cfg.Name + " engine did not report READY", kind: ErrNotReady}
}

// supervise starts the process and reaps it. The goroutine stays pinned to
// one OS thread for the life of the child: Linux ties PR_SET_PDEATHSIG to the
// thread that forked, so the thread must not exit while the child runs.
func (e *Engine) supervise(started chan<- error) {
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

func (e *Engine) pumpStdout(r io.ReadCloser) {
	defer e.pumps.Done()
	defer close(e.lines)
	defer func() { _ = r.Close() }()
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		s, err := br.ReadString('\n')
		if s != "" {
			e.lines <- strings.TrimRight(s, "\r\n")
		}
		if err != nil {
			return
		}
	}
}

func (e *Engine) pumpStderr(r io.ReadCloser) {
	defer e.pumps.Done()
	defer func() { _ = r.Close() }()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		l := sc.Text()
		xlog.Debug(e.cfg.Name+" engine", "stderr", l)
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
func (e *Engine) drained() {
	done := make(chan struct{})
	go func() { e.pumps.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(drainTimeout):
		xlog.Warn(e.cfg.Name + ": engine output did not close after the engine exited")
	}
}

// StderrTail is the last lines the engine wrote to stderr.
func (e *Engine) StderrTail() string {
	e.tailMu.Lock()
	defer e.tailMu.Unlock()
	return strings.Join(e.tail, "\n")
}

func (e *Engine) waitReady() error {
	parse := e.proto.ParseReady
	if parse == nil {
		parse = ParseReady
	}
	timer := time.NewTimer(e.cfg.ReadyTimeout)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return fmt.Errorf("%w within %s", e.notReady(), e.cfg.ReadyTimeout)
		case l, ok := <-e.lines:
			if !ok {
				<-e.exited
				e.drained()
				return fmt.Errorf("%w before READY (%v)%s", e.died(), e.waitErr, e.startReasons())
			}
			if strings.HasPrefix(l, "ERR") {
				// The engine may say why it cannot start before it exits.
				e.errs = append(e.errs, strings.TrimSpace(strings.TrimPrefix(l, "ERR")))
				continue
			}
			if isLine(l, "INFO") {
				for _, w := range strings.Fields(l)[1:] {
					if k, v, ok := strings.Cut(w, "="); ok {
						e.info[k] = v
					}
				}
				continue
			}
			if !strings.HasPrefix(l, "READY") {
				continue
			}
			r, err := parse(l)
			if err != nil {
				return err
			}
			e.ready = readyFacts(r, e.info)
			return nil
		}
	}
}

// startReasons is the engine's own account of a failed start: its ERR lines
// on stdout, then the tail of stderr.
func (e *Engine) startReasons() string {
	var parts []string
	if len(e.errs) > 0 {
		parts = append(parts, strings.Join(e.errs, "; "))
	}
	if t := e.StderrTail(); t != "" {
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, "\n")
}

func (e *Engine) tailSuffix() string {
	if t := e.StderrTail(); t != "" {
		return ": " + t
	}
	return ""
}

// Pid returns the engine's process id, or 0.
func (e *Engine) Pid() int {
	if e.cmd != nil && e.cmd.Process != nil {
		return e.cmd.Process.Pid
	}
	return 0
}

// Alive tells whether the process is still running.
func (e *Engine) Alive() bool {
	select {
	case <-e.exited:
		return false
	default:
		return true
	}
}

// Send writes one line to the engine. Writes are serialized, so a STOP may
// race with a request line.
func (e *Engine) Send(line string) error {
	e.wmu.Lock()
	defer e.wmu.Unlock()
	_, err := io.WriteString(e.stdin, line+"\n")
	return err
}

func isLine(l, prefix string) bool {
	return l == prefix || strings.HasPrefix(l, prefix+" ")
}

// writeRequest writes the request line and, for a [Payloader], its payload,
// in one write so that a STOP cannot come between them.
func (e *Engine) writeRequest(line string, req Request) error {
	msg := line + "\n"
	if p, ok := req.(Payloader); ok {
		msg += p.Payload()
	}
	e.wmu.Lock()
	defer e.wmu.Unlock()
	_, err := io.WriteString(e.stdin, msg)
	return err
}

// run is the state of one request that outlives a phase: the stop machinery
// and the token delivery. A batch request has two phases (the admission on the
// shared lines, then its slot) and keeps one run across them.
type run struct {
	e       *Engine
	ctx     context.Context
	onToken func(Token) error
	wantsLP bool

	stopCmd string // "STOP", or "BSTOP <slot>" once the request is in its slot
	stopped bool
	cbErr   error
	stopBy  <-chan time.Time
	resend  <-chan time.Time

	stopTimer  *time.Timer
	resendTick *time.Ticker

	pending *Token // LP after T: the token waiting for its logprob line
	lpFirst *Token // LP before T: the logprobs waiting for their token line
	n       int    // tokens delivered or dropped after a stop
}

func (e *Engine) newRun(ctx context.Context, req Request, onToken func(Token) error) *run {
	return &run{e: e, ctx: ctx, onToken: onToken, wantsLP: req.WantsLogprobs(), stopCmd: "STOP"}
}

func (r *run) sendStop() {
	if !r.e.ready.CanStop {
		return
	}
	if err := r.e.Send(r.stopCmd); err != nil {
		xlog.Warn(r.e.cfg.Name+": "+r.stopCmd+" write failed", "error", err)
	}
}

func (r *run) stop() {
	if r.stopped {
		return
	}
	r.stopped = true
	r.sendStop()
	t := time.NewTimer(r.e.cfg.StopTimeout)
	r.stopTimer = t
	r.stopBy = t.C
	// The engine clears its stop flag when it takes the next request off
	// its queue, so a STOP that arrives right after the request can be
	// lost. Send it again until the request ends.
	if r.e.ready.CanStop {
		tk := time.NewTicker(r.e.cfg.StopResend)
		r.resendTick = tk
		r.resend = tk.C
	}
}

func (r *run) close() {
	if r.stopTimer != nil {
		r.stopTimer.Stop()
	}
	if r.resendTick != nil {
		r.resendTick.Stop()
	}
}

func (r *run) deliver(t Token) {
	r.n++
	if r.stopped || r.cbErr != nil {
		return // late tokens of a cancelled request are discarded
	}
	if err := r.onToken(t); err != nil {
		r.cbErr = err
		r.stop()
	}
}

func (r *run) flush() {
	if r.pending != nil {
		t := *r.pending
		r.pending = nil
		r.deliver(t)
	}
}

// token handles a token line's id.
func (r *run) token(id int) {
	r.flush()
	if r.e.proto.LogprobFirst {
		t := Token{ID: id}
		if lp := r.lpFirst; lp != nil && lp.ID == id {
			t = *lp
		}
		r.lpFirst = nil
		r.deliver(t)
		return
	}
	if r.wantsLP {
		r.pending = &Token{ID: id}
	} else {
		r.deliver(Token{ID: id})
	}
}

// logprob handles a logprob line (with the slot removed, in batch slots).
func (r *run) logprob(l string) {
	if r.e.proto.ParseLogprob == nil {
		return
	}
	if r.e.proto.LogprobFirst {
		var t Token
		r.e.proto.ParseLogprob(l, &t)
		r.lpFirst = &t
		return
	}
	if r.pending != nil {
		r.e.proto.ParseLogprob(l, r.pending)
		r.flush()
	}
}

// end is the error of a request that reached its end line.
func (r *run) end() error {
	if r.cbErr != nil {
		return r.cbErr
	}
	if err := r.ctx.Err(); err != nil && r.stopped {
		return err
	}
	return nil
}

func (e *Engine) tokenPrefix() string {
	if e.proto.TokenPrefix != "" {
		return e.proto.TokenPrefix
	}
	return "T"
}

func (e *Engine) killedAfterStop() error {
	xlog.Warn(e.cfg.Name + ": engine did not finish after STOP, killing it")
	e.Kill()
	return fmt.Errorf("%s engine did not finish within %s after STOP; it was killed", e.cfg.Name, e.cfg.StopTimeout)
}

func (e *Engine) diedMidRequest() error {
	<-e.exited
	e.drained()
	return fmt.Errorf("%w mid-request (%v)%s", e.died(), e.waitErr, e.tailSuffix())
}

func (e *Engine) finish(l string) Result {
	var res Result
	if e.proto.ParseDone != nil {
		res = e.proto.ParseDone(l)
	}
	res.Raw, res.Fields = l, strings.Fields(l)
	return res
}

// Generate sends one request and calls onToken for each generated token. If
// onToken returns an error, or ctx ends, the engine is asked to STOP and the
// request is read to its end so the stream stays in step. It returns the
// engine's DONE line. An ERR line is returned as a *[RequestError].
func (e *Engine) Generate(ctx context.Context, req Request, onToken func(Token) error) (Result, error) {
	e.reqMu.Lock()
	defer e.reqMu.Unlock()
	e.busy.Store(true)
	defer e.busy.Store(false)

	// A request that is already cancelled never reaches the engine.
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !e.Alive() {
		e.drained()
		return Result{}, fmt.Errorf("%w%s", e.died(), e.tailSuffix())
	}
	e.ownControl(true)
	defer e.ownControl(false)
	// A previous request that was read to its end leaves nothing behind but
	// diagnostics; drop them so they cannot be mistaken for this one's output.
	for drained := false; !drained; {
		select {
		case <-e.ctl:
		default:
			drained = true
		}
	}
	if err := e.writeRequest(req.Line(), req); err != nil {
		return Result{}, fmt.Errorf("write request: %w", err)
	}

	r := e.newRun(ctx, req, onToken)
	defer r.close()
	tokPrefix := e.tokenPrefix() + " "
	done := ctx.Done()
	for {
		select {
		case <-done:
			done = nil
			r.stop()
		case <-r.resend:
			r.sendStop()
		case <-r.stopBy:
			return Result{}, e.killedAfterStop()
		case l, ok := <-e.ctl:
			if !ok {
				return Result{}, e.diedMidRequest()
			}
			switch {
			case strings.HasPrefix(l, tokPrefix):
				id, err := strconv.Atoi(strings.TrimSpace(l[len(tokPrefix):]))
				if err != nil {
					return Result{}, fmt.Errorf("malformed token line %q", l)
				}
				r.token(id)
			case e.proto.LogprobPrefix != "" && isLine(l, e.proto.LogprobPrefix):
				r.logprob(l)
			case l == "DONE" || strings.HasPrefix(l, "DONE "):
				r.flush()
				res := e.finish(l)
				return res, r.end()
			case strings.HasPrefix(l, "ERR"):
				msg := strings.TrimSpace(strings.TrimPrefix(l, "ERR"))
				if r.cbErr != nil {
					return Result{}, r.cbErr
				}
				return Result{}, &RequestError{Engine: e.cfg.Name, Msg: msg}
			}
			// PP, INFO and anything unknown: skipped.
		}
	}
}

// Kill ends the engine at once and waits for it.
func (e *Engine) Kill() {
	if e.cmd.Process != nil {
		_ = e.cmd.Process.Kill()
	}
	<-e.exited
}

// Close asks the engine to leave its serve loop and kills it if it does not.
func (e *Engine) Close() {
	if !e.Alive() {
		return
	}
	_ = e.Send("QUIT")
	_ = e.stdin.Close()
	select {
	case <-e.exited:
	case <-time.After(10 * time.Second):
		e.Kill()
	}
}
