package main

// engine drives one `basalt --serve` child process over its line protocol.
// The process handling (start, READY wait, STOP, batch slots, QUIT) lives in
// pkg/lineengine; this file holds Basalt's own lines.
//
// Protocol (Basalt v0.12, serve/engine/process.py and the engine's serve loop):
//
//	engine -> client  INFO key=value ...            facts, before READY (batch_slots=N, logit_bias=<vocab>, ...)
//	engine -> client  READY <ctx> stop              once, when the model is loaded
//	client -> engine  GEN <max_new> [key=value ...] <id,id,...>             one request alone
//	client -> engine  BGEN <slot> <max_new> [key=value ...] <id,id,...>     one request in a batch slot
//	engine -> client  P <id> <lp> [id:lp ...]       before the token line, when logprobs=K was asked for
//	engine -> client  T <id>                        a generated token (GEN, and the first token of a BGEN)
//	engine -> client  DONE <produced> <prompt> <prompt_ms> <decode_ms> <finish> ...
//	engine -> client  BADM <slot> 0|1|2             after the DONE of a BGEN: 0 the request ended, else it goes on in the slot
//	engine -> client  BWAIT <slot>                  the KV pool has no room: ask again when another slot ends
//	engine -> client  BP <slot> <id> <lp> ...       a slot's logprob line
//	engine -> client  BT <slot> <id> [<id> ...]     a slot's tokens (a draft window may carry several)
//	engine -> client  BDONE <slot> <produced> <finish> <ms> ...
//	engine -> client  ERR <message>                 ends the request
//	client -> engine  STOP | BSTOP <slot> | QUIT

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/lineengine"
)

// engineConfig is everything needed to start and talk to the engine.
type engineConfig struct {
	Path         string
	Args         []string // after --serve: --model <file> and the engine flags
	Env          []string
	ReadyTimeout time.Duration
	StopTimeout  time.Duration
	StopResend   time.Duration
	// Batch runs requests in the engine's slots (BGEN). It is on only when the
	// model asks for more than one slot: one slot is the engine's solo path.
	Batch bool
}

type engine struct {
	*lineengine.Engine
}

var basaltProtocol = lineengine.Protocol{
	LogprobPrefix: "P",
	LogprobFirst:  true,
	ParseLogprob:  lineengine.ParseIDLogprob,
	ParseDone:     parseDone,
}

func startEngine(cfg engineConfig) (*engine, error) {
	le, err := lineengine.Start(lineengine.Config{
		Name:         "basalt",
		Path:         cfg.Path,
		ServeArgs:    append([]string{"--serve"}, cfg.Args...),
		Env:          cfg.Env,
		ReadyTimeout: cfg.ReadyTimeout,
		StopTimeout:  cfg.StopTimeout,
		StopResend:   cfg.StopResend,
		Batch:        cfg.Batch,
	}, basaltProtocol)
	if err != nil {
		return nil, err
	}
	return &engine{Engine: le}, nil
}

// genRequest is one generation, sent as GEN alone or as BGEN in a slot.
type genRequest struct {
	MaxNew   int
	Keys     string // the k=v words, as Basalt's server writes them (logprobs=K included)
	IDs      []int
	Logprobs bool
}

func (r genRequest) WantsLogprobs() bool { return r.Logprobs }

func (r genRequest) Line() string { return r.line("GEN ") }

func (r genRequest) SlotLine(slot int) string { return r.line("BGEN " + strconv.Itoa(slot) + " ") }

func (r genRequest) line(head string) string {
	var b strings.Builder
	b.WriteString(head)
	b.WriteString(strconv.Itoa(r.MaxNew))
	if r.Keys != "" {
		b.WriteByte(' ')
		b.WriteString(r.Keys)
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

// parseDone reads: DONE <produced> <prompt> <prompt_ms> <decode_ms> <finish> <accepted> <offered> <resumed> ...
func parseDone(l string) lineengine.Result {
	f := strings.Fields(l)
	var r lineengine.Result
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

func (e *engine) generate(ctx context.Context, req genRequest, onToken func(lineengine.Token) error) (lineengine.Result, error) {
	return e.GenerateBatch(ctx, req, onToken)
}
