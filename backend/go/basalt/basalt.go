package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/pkg/grpc/base"
	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/lineengine"
)

const backendName = "basalt"

// maxLogprobs is the most alternatives a request may ask for (OpenAI's limit).
const maxLogprobs = 20

// Basalt is the LocalAI backend wrapping the Basalt engine process.
//
// It embeds base.Base, not base.SingleThread: requests run at the same time,
// one per engine slot (the slots option), and the engine driver queues the
// rest. With one slot the driver sends them one after the other.
type Basalt struct {
	base.Base

	// lifeMu serializes Load and the restart of a dead engine; they can take
	// minutes, so they do not hold mu.
	lifeMu sync.Mutex

	mu     sync.RWMutex
	freed  uint64 // counts Free calls, so a Load that Free overtook can tell
	eng    *engine
	helper promptHelper
	cfg    loadConfig

	// Seams for tests.
	startEngine func(engineConfig) (*engine, error)
	newHelper   func(python, root, model string, c loadConfig) (promptHelper, error)
}

func NewBasalt() *Basalt {
	return &Basalt{
		startEngine: startEngine,
		newHelper: func(python, root, model string, c loadConfig) (promptHelper, error) {
			return newHelper(python, root, model, c.readyTimeout)
		},
	}
}

func (b *Basalt) Load(opts *pb.ModelOptions) error {
	c, err := parseLoad(opts)
	if err != nil {
		return err
	}
	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()

	// The previous model goes first, so its memory is free for the new one.
	b.mu.Lock()
	b.freeLocked()
	freedAt := b.freed
	b.mu.Unlock()

	h, err := b.newHelper(c.python, c.basaltRoot, c.model, c)
	if err != nil {
		return fmt.Errorf("basalt: %w", err)
	}
	eng, err := b.startEngine(c.engineConfig())
	if err != nil {
		_ = h.Close()
		return fmt.Errorf("basalt: %w", err)
	}
	if err := startHelper(h, eng, c); err != nil {
		eng.Close()
		_ = h.Close()
		return fmt.Errorf("basalt: %w", err)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.freed != freedAt {
		eng.Close()
		_ = h.Close()
		return errors.New("basalt: the model was freed while it was loading")
	}
	b.eng, b.helper, b.cfg = eng, h, c
	xlog.Info("basalt: engine ready", "context", eng.CtxLen(), "slots", eng.Slots(), "stop_supported", eng.CanStop())
	return nil
}

func startHelper(h promptHelper, eng *engine, c loadConfig) error {
	r := eng.Ready()
	return h.Start(r.Info, r.CtxLen, eng.Slots(), c.grammar)
}

// restartEngine replaces an engine that died with one started from the saved
// configuration. Requests that find the same dead engine wait for the first
// restart and use its result.
func (b *Basalt) restartEngine(dead *engine) (*engine, error) {
	b.lifeMu.Lock()
	defer b.lifeMu.Unlock()
	b.mu.RLock()
	cur, cfg, h := b.eng, b.cfg, b.helper
	b.mu.RUnlock()
	if cur == nil {
		return nil, grpcerrors.ModelNotLoaded(backendName)
	}
	if cur != dead {
		return cur, nil
	}
	xlog.Warn("basalt: the engine exited; starting it again", "stderr", dead.StderrTail())
	eng, err := b.startEngine(cfg.engineConfig())
	if err != nil {
		return nil, fmt.Errorf("basalt: the engine exited and did not start again: %w", err)
	}
	if err := startHelper(h, eng, cfg); err != nil {
		eng.Close()
		return nil, fmt.Errorf("basalt: %w", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.eng != dead {
		eng.Close()
		if b.eng == nil {
			return nil, grpcerrors.ModelNotLoaded(backendName)
		}
		return b.eng, nil
	}
	dead.Close()
	b.eng = eng
	return eng, nil
}

func (b *Basalt) freeLocked() {
	if b.eng != nil {
		b.eng.Close()
		b.eng = nil
	}
	if b.helper != nil {
		_ = b.helper.Close()
		b.helper = nil
	}
}

func (b *Basalt) Free() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.freed++
	b.freeLocked()
	return nil
}

func (b *Basalt) Status() (pb.StatusResponse, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	switch {
	case b.eng == nil:
		return pb.StatusResponse{State: pb.StatusResponse_UNINITIALIZED}, nil
	case !b.eng.Alive():
		return pb.StatusResponse{State: pb.StatusResponse_ERROR}, nil
	}
	// Resident memory of the engine process. On a machine with unified memory
	// this includes what the GPU uses; with a discrete GPU it leaves VRAM out.
	mem := &pb.MemoryUsageData{Breakdown: map[string]uint64{}}
	if pid := b.eng.Pid(); pid > 0 {
		r := processRSS(pid)
		mem.Breakdown["engine"] = r
		mem.Total += r
	}
	st := pb.StatusResponse_READY
	if b.eng.Busy() {
		st = pb.StatusResponse_BUSY
	}
	return pb.StatusResponse{State: st, Memory: mem}, nil
}

func (b *Basalt) Embeddings(*pb.PredictOptions) ([]float32, error) {
	return nil, errors.New("basalt: embeddings are not supported: the engine serves text generation only")
}

func (b *Basalt) state() (*engine, promptHelper, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.eng == nil || b.helper == nil {
		return nil, nil, grpcerrors.ModelNotLoaded(backendName)
	}
	return b.eng, b.helper, nil
}

func (b *Basalt) TokenizeString(opts *pb.PredictOptions) (pb.TokenizationResponse, error) {
	_, h, err := b.state()
	if err != nil {
		return pb.TokenizationResponse{}, err
	}
	var ids []int
	if opts.GetUseTokenizerTemplate() && len(opts.GetMessages()) > 0 {
		req, err := chatRequest(opts)
		if err != nil {
			return pb.TokenizationResponse{}, err
		}
		p, err := h.Prompt(req, false)
		if err != nil {
			return pb.TokenizationResponse{}, requestErr(err)
		}
		h.Drop(p.Session)
		ids = p.IDs
	} else if ids, err = h.Encode(opts.GetPrompt(), true); err != nil {
		return pb.TokenizationResponse{}, requestErr(err)
	}
	out := make([]int32, len(ids))
	for i, v := range ids {
		out[i] = int32(v) // #nosec G115 -- token ids and counts are far below the int32 range
	}
	return pb.TokenizationResponse{Length: int32(len(out)), Tokens: out}, nil // #nosec G115 -- token ids and counts are far below the int32 range
}

func (b *Basalt) Detokenize(req *pb.DetokenizeRequest) (pb.DetokenizeResponse, error) {
	_, h, err := b.state()
	if err != nil {
		return pb.DetokenizeResponse{}, err
	}
	var j utf8Joiner
	var sb strings.Builder
	for _, id := range req.GetTokens() {
		t, ok := h.TokenBytes(int(id))
		if !ok {
			return pb.DetokenizeResponse{}, fmt.Errorf("basalt: token id %d is outside the vocabulary", id)
		}
		sb.WriteString(j.write(t))
	}
	sb.WriteString(j.flush())
	return pb.DetokenizeResponse{Content: sb.String()}, nil
}

// requestErr gives an error the request caused the prefix the other backend
// errors have. A prompt that does not fit is said in llama.cpp's words, which
// LocalAI reads to answer with a context error instead of a server error.
func requestErr(err error) error {
	var br *badRequest
	if !errors.As(err, &br) {
		return err
	}
	if o := br.overflow; o != nil {
		return fmt.Errorf("basalt: request (%d tokens) exceeds the available context size (%d tokens): %s", o.Prompt, o.Context, br.msg)
	}
	return fmt.Errorf("basalt: %s", br.msg)
}

type runResult struct {
	completionTokens int
	promptTokens     int
	finish           string
	timing           lineengine.Result
	logprobs         []byte
}

var errStopped = errors.New("the reply reached a stop token or a stop string")

// run is the shared generation path. emit gets, in order, the raw text of the
// reply's tokens and the parsed delta for them (either may be empty).
func (b *Basalt) run(ctx context.Context, opts *pb.PredictOptions, emit func(raw string, d *pb.ChatDelta) error) (runResult, error) {
	var res runResult
	eng, h, err := b.state()
	if err != nil {
		return res, err
	}
	if opts.GetGrammar() != "" {
		return res, errors.New("basalt: grammar-constrained generation from a GBNF grammar is not supported; tool calls and JSON output use Basalt's own grammar with the grammar:on option")
	}
	if len(opts.GetImages()) > 0 || len(opts.GetVideos()) > 0 || len(opts.GetAudios()) > 0 {
		return res, errors.New("basalt: image, video and audio input are not supported yet by this backend")
	}
	if !eng.Alive() {
		if eng, err = b.restartEngine(eng); err != nil {
			return res, err
		}
	}

	raw := !(opts.GetUseTokenizerTemplate() && len(opts.GetMessages()) > 0)
	var req map[string]any
	if raw {
		req = map[string]any{"prompt": opts.GetPrompt()}
	} else if req, err = chatRequest(opts); err != nil {
		return res, err
	}
	if err := addSampling(req, opts); err != nil {
		return res, err
	}
	p, err := h.Prompt(req, raw)
	if err != nil {
		return res, requestErr(err)
	}
	finished := false
	defer func() {
		if !finished {
			h.Drop(p.Session)
		}
	}()
	if len(p.IDs) == 0 {
		return res, errors.New("basalt: empty prompt")
	}
	res.promptTokens = len(p.IDs)

	var (
		j       utf8Joiner
		matcher = newStopMatcher(opts.GetStopPrompts())
		conv    = newDeltaBuilder()
		lps     logprobCollector
		k       = logprobsK(opts)
		topN    = int(opts.GetTopLogprobs())
		stopID  bool
	)
	send := func(text string, evs []parseEvent) error {
		d := conv.add(evs)
		if text == "" && d.empty() {
			return nil
		}
		return emit(text, d.proto())
	}
	if err := send("", p.Events); err != nil {
		return res, err
	}
	onToken := func(t lineengine.Token) error {
		evs, stop, err := h.Feed(p.Session, []int{t.ID})
		if err != nil {
			return err
		}
		if stop && len(evs) == 0 {
			// a stop token, or a stop string the token completed: not part of the reply
			stopID = true
			return errStopped
		}
		tb, ok := h.TokenBytes(t.ID)
		if !ok {
			return fmt.Errorf("engine produced token id %d outside the vocabulary", t.ID)
		}
		res.completionTokens++
		if k >= 0 && t.HasLP {
			lps.add(h, t, topN)
		}
		// The raw text is cut at a stop string here; the helper cuts the parsed content.
		if err := send(matcher.push(j.write(tb)), evs); err != nil {
			return err
		}
		if stop || matcher.hit {
			stopID = true
			return errStopped
		}
		return nil
	}

	greq := genRequest{MaxNew: p.MaxNew, Keys: p.Keys, IDs: p.IDs, Logprobs: k >= 0}
	dr, err := eng.generate(ctx, greq, onToken)
	res.timing, res.finish = dr, dr.Finish
	if errors.Is(err, errStopped) || (err == nil && stopID) {
		res.finish, err = "stop", nil
	}
	if err != nil {
		var re *lineengine.RequestError
		if errors.As(err, &re) {
			if strings.HasPrefix(re.Msg, "context_") {
				// context_overflow, context_no_room, context_kv_room: the prompt does not fit
				return res, fmt.Errorf("basalt: request (%d tokens) exceeds the available context size: the engine refused it: %s", len(p.IDs), re.Msg)
			}
			return res, fmt.Errorf("basalt: the engine refused the request: %s", re.Msg)
		}
		return res, err
	}
	if res.finish == "" {
		res.finish = "stop"
	}
	finished = true
	fin, err := h.Finish(p.Session, res.finish)
	if err != nil {
		return res, err
	}
	tail := ""
	if !stopID {
		if tail = matcher.push(j.flush()); !matcher.hit {
			tail += matcher.flush()
		}
	}
	if err := send(tail, fin); err != nil {
		return res, err
	}
	res.logprobs = lps.json()
	xlog.Debug("basalt: request done", "finish", res.finish, "prompt", res.promptTokens, "completion", res.completionTokens,
		"resumed", dr.Resumed, "prompt_ms", dr.PromptMS, "decode_ms", dr.DecodeMS)
	return res, nil
}

// logprobsK is the number of alternatives to ask the engine for, or -1.
func logprobsK(opts *pb.PredictOptions) int {
	if opts.GetLogprobs() <= 0 && opts.GetTopLogprobs() <= 0 {
		return -1
	}
	return min(int(opts.GetTopLogprobs()), maxLogprobs)
}

func (r runResult) usage() *pb.Reply {
	return &pb.Reply{
		Tokens:                 int32(r.completionTokens), // #nosec G115 -- token ids and counts are far below the int32 range
		PromptTokens:           int32(r.promptTokens),     // #nosec G115 -- token ids and counts are far below the int32 range
		TimingPromptProcessing: r.timing.PromptMS,
		TimingTokenGeneration:  r.timing.DecodeMS,
		Logprobs:               r.logprobs,
	}
}

func (b *Basalt) PredictRichContext(ctx context.Context, opts *pb.PredictOptions) (*pb.Reply, error) {
	var (
		sb  strings.Builder
		agg deltaAggregate
	)
	res, err := b.run(ctx, opts, func(raw string, d *pb.ChatDelta) error {
		sb.WriteString(raw)
		agg.add(d)
		return nil
	})
	if err != nil {
		return nil, err
	}
	r := res.usage()
	r.Message = []byte(sb.String())
	if d := agg.delta(); d != nil {
		r.ChatDeltas = []*pb.ChatDelta{d}
	}
	return r, nil
}

// PredictStreamRichContext sends replies into the channel and does not close it.
func (b *Basalt) PredictStreamRichContext(ctx context.Context, opts *pb.PredictOptions, out chan<- *pb.Reply) error {
	put := func(r *pb.Reply) error {
		select {
		case out <- r:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// A chat reply streams the parsed content as Message, as the llama.cpp
	// backend does, so tool-call markup and reasoning do not leak into it.
	parsed := opts.GetUseTokenizerTemplate() && len(opts.GetMessages()) > 0
	res, err := b.run(ctx, opts, func(raw string, d *pb.ChatDelta) error {
		msg := raw
		if parsed {
			msg = ""
			if d != nil {
				msg = d.Content
			}
		}
		r := &pb.Reply{Message: []byte(msg)}
		if d != nil {
			r.ChatDeltas = []*pb.ChatDelta{d}
		}
		return put(r)
	})
	if err != nil {
		return err
	}
	return put(res.usage())
}

// PredictRich and PredictStreamRich make Basalt a grpc.AIModelRich, which the
// gRPC server needs to see before it uses the context-aware methods.
func (b *Basalt) PredictRich(opts *pb.PredictOptions) (*pb.Reply, error) {
	return b.PredictRichContext(context.Background(), opts)
}

func (b *Basalt) PredictStreamRich(opts *pb.PredictOptions, out chan<- *pb.Reply) error {
	return b.PredictStreamRichContext(context.Background(), opts, out)
}

func (b *Basalt) Predict(opts *pb.PredictOptions) (string, error) {
	r, err := b.PredictRichContext(context.Background(), opts)
	if err != nil {
		return "", err
	}
	return string(r.Message), nil
}

func (b *Basalt) PredictStream(opts *pb.PredictOptions, results chan string) error {
	defer close(results)
	_, err := b.run(context.Background(), opts, func(raw string, _ *pb.ChatDelta) error {
		if raw != "" {
			results <- raw
		}
		return nil
	})
	return err
}

// parseJSONArg reads an optional JSON option of the request.
func parseJSONArg(name, s string) (any, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil, fmt.Errorf("basalt: %s is not valid JSON: %w", name, err)
	}
	return v, nil
}
