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
// Other lines (INFO, PP, YIELDED, ...) are progress or diagnostics and are
// skipped. The engine serves one request at a time unless it is started with
// --batch, which this backend does not use.

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/lineengine"
)

// The process handling (start, stdout pump, stderr tail, READY wait, STOP
// resend and kill, QUIT) lives in pkg/lineengine. This file holds what is
// Strata's own: the GEN and GENI request lines, the LP line and the DONE line.

// engineConfig is everything needed to start and talk to the engine.
type engineConfig struct {
	Path         string        // engine executable
	Args         []string      // arguments placed before --serve (--pack, --max-context, ...)
	Env          []string      // extra KEY=VALUE entries
	ReadyTimeout time.Duration // how long to wait for READY
	StopTimeout  time.Duration // how long to wait for DONE after STOP before killing the engine
	StopResend   time.Duration // how often to send STOP again while waiting for DONE (default 1.5s)
}

// engine is a running Strata engine: the shared line-protocol driver plus the
// two READY values the backend reads often.
type engine struct {
	*lineengine.Engine

	ctxLen  int
	canStop bool
}

// defaultStopTimeout is how long a stopped request may take to end.
const defaultStopTimeout = lineengine.DefaultStopTimeout

var (
	errEngineDied = lineengine.ErrEngineDied
	errNotReady   = lineengine.ErrNotReady
)

type (
	lpAlt     = lineengine.Alt
	genToken  = lineengine.Token
	genResult = lineengine.Result
)

// strataProtocol is what Strata's line protocol has of its own.
var strataProtocol = lineengine.Protocol{
	LogprobPrefix: "LP",
	ParseLogprob:  parseLP,
	ParseDone:     parseDone,
}

// startEngine spawns the engine and waits for READY.
func startEngine(cfg engineConfig) (*engine, error) {
	le, err := lineengine.Start(lineengine.Config{
		Name:         "strata",
		Path:         cfg.Path,
		Args:         cfg.Args,
		Env:          cfg.Env,
		ReadyTimeout: cfg.ReadyTimeout,
		StopTimeout:  cfg.StopTimeout,
		StopResend:   cfg.StopResend,
	}, strataProtocol)
	if err != nil {
		return nil, err
	}
	return &engine{Engine: le, ctxLen: le.CtxLen(), canStop: le.CanStop()}, nil
}

// genRequest is one GEN (or, with Embeddings set, GENI) call.
type genRequest struct {
	MaxNew     int
	Keys       []string // sampling keys, already formatted key=value
	IDs        []int
	Embeddings string // GENI: file of image embeddings, in prompt order. No spaces or '=' in the path.
	Logprobs   *int   // top alternatives per token (0..20); nil: no LP lines
}

// WantsLogprobs implements lineengine.Request.
func (r genRequest) WantsLogprobs() bool { return r.Logprobs != nil }

// Line implements lineengine.Request.
func (r genRequest) Line() string { return r.line() }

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

// maxLogprobs is the engine's limit for logprobs=K.
const maxLogprobs = 20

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

// generate sends one request and calls onToken for each generated token. It
// returns the engine's DONE line. See lineengine.Engine.Generate.
func (e *engine) generate(ctx context.Context, req genRequest, onToken func(genToken) error) (genResult, error) {
	return e.Generate(ctx, req, onToken)
}

// close asks the engine to leave its serve loop and kills it if it does not.
func (e *engine) close() { e.Close() }

// alive tells whether the engine process is still running.
func (e *engine) alive() bool { return e.Alive() }

// pid returns the engine's process id, or 0.
func (e *engine) pid() int { return e.Pid() }
