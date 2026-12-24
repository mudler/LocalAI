package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/openaicompat"
	"github.com/mudler/LocalAI/pkg/sidecar"
)

// openAI is how ds4-server takes the OpenAI-compatible requests. Its
// sampler takes temperature, top_p, top_k and min_p as they come; it reads
// thinking from think and refuses a reasoning_effort it does not name.
// LocalAI's ds4 backend leaves out a grammar and media on every request,
// and tools on a request without structured messages, instead of refusing
// the request.
// A plain prompt reaches ds4-server's /v1/completions, which renders it as
// a chat that thinks by default; LocalAI's ds4 backend has it think only
// when the request asks.
var openAI = openaicompat.Settings{
	Backend:              backendName,
	Server:               serverName,
	FullSampling:         true,
	DropLogits:           true,
	Think:                openaicompat.ThinkField,
	ReasoningEfforts:     []string{"max", "xhigh", "high", "medium", "low", "minimal", "none"},
	DropUnsupported:      true,
	PlainThinksOnRequest: true,
}

// modelID is the model name every request carries. ds4-server serves its
// one model whatever the name, and reads the name only to turn thinking
// off or on for alias names such as deepseek-chat or a -chat suffix, so a
// fixed name that matches no alias keeps its thinking default.
const modelID = "ds4"

// routeIncomplete is the error of a request that ds4-server refuses because
// the route of a distributed model is not complete, as an HTTP error or a
// stream's error event (dist_coordinator_build_route_plan in upstream's
// ds4_distributed.c): the workers do not cover every layer yet, or the
// coordinator's own layers do not start at layer 0. ds4-server starts with
// such layers, so that request too waits ds4_route_timeout and then gets
// UNAVAILABLE. Both come before the engine computes anything. A spec checks
// the texts against upstream's source at the pin.
var routeIncomplete = regexp.MustCompile(`^ds4: ds4-server (answered [0-9]{3}|failed while streaming): (distributed route incomplete: missing layer [0-9]+|coordinator route does not start at layer 0)$`)

// routePoll is how often a request asks again for an incomplete route.
const routePoll = 100 * time.Millisecond

// run sends one request and hands each reply to emit (once for a
// non-streamed request).
//
// A worker may start after the coordinator, or reconnect. For a distributed
// model, a request refused for an incomplete route is sent again until the
// route forms or ds4_route_timeout passes, as long as it has emitted
// nothing.
func (b *DS4) run(ctx context.Context, opts *pb.PredictOptions, stream bool, emit func(*pb.Reply) error) error {
	if err := openAI.CheckRequest(opts); err != nil {
		return err
	}
	sc, cfg, err := b.ready(ctx)
	if err != nil {
		return err
	}
	chat := openaicompat.IsChat(opts)
	body, err := openAI.BuildRequest(opts, modelID, stream)
	if err != nil {
		return err
	}
	path := "/v1/completions"
	if chat {
		path = "/v1/chat/completions"
	}

	b.active.Add(1)
	defer b.active.Add(-1)

	deadline := time.Now().Add(cfg.routeTimeout)
	for {
		emitted := false
		err := b.send(ctx, sc, path, body, stream, chat, func(r *pb.Reply) error {
			emitted = true
			return emit(r)
		})
		if err == nil || emitted || cfg.routeTimeout == 0 || !routeIncomplete.MatchString(err.Error()) {
			return err
		}
		if !time.Now().Before(deadline) {
			return status.Error(codes.Unavailable, err.Error())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(routePoll):
		}
	}
}

// send sends the request once.
func (b *DS4) send(ctx context.Context, sc *sidecar.Process, path string, body []byte, stream, chat bool, emit func(*pb.Reply) error) error {
	// Cancelling ctx closes the connection; ds4-server notices the
	// disconnect and stops generating.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sc.BaseURL()+path, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return requestError(ctx, sc, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return openAI.UpstreamError(resp.StatusCode, resp.Body)
	}
	if stream {
		if err := openAI.ReadStream(resp.Body, chat, emit); err != nil {
			if routeIncomplete.MatchString(err.Error()) {
				return err
			}
			return requestError(ctx, sc, err)
		}
		return nil
	}
	var r openaicompat.Response
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&r); err != nil {
		return requestError(ctx, sc, err)
	}
	reply, err := openAI.Reply(&r, chat)
	if err != nil {
		return err
	}
	return emit(reply)
}

// requestError says why a request failed: the caller went away, or
// ds4-server died under it (with its last output), or a transport error.
func requestError(ctx context.Context, sc *sidecar.Process, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-sc.Done():
		return errors.New("ds4: the request failed because " + sc.ExitReason())
	case <-time.After(time.Second):
	}
	return fmt.Errorf("ds4: request to ds4-server failed: %w", err)
}

func (b *DS4) PredictRichContext(ctx context.Context, opts *pb.PredictOptions) (*pb.Reply, error) {
	var out *pb.Reply
	err := b.run(ctx, opts, false, func(r *pb.Reply) error {
		out = r
		return nil
	})
	return out, err
}

// PredictStreamRichContext sends replies into the channel and does not
// close it (the gRPC server does).
func (b *DS4) PredictStreamRichContext(ctx context.Context, opts *pb.PredictOptions, out chan<- *pb.Reply) error {
	return b.run(ctx, opts, true, func(r *pb.Reply) error {
		select {
		case out <- r:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

// PredictRich and PredictStreamRich make the backend an AIModelRich too;
// the gRPC server prefers the context variants above.
func (b *DS4) PredictRich(opts *pb.PredictOptions) (*pb.Reply, error) {
	return b.PredictRichContext(context.Background(), opts)
}

func (b *DS4) PredictStreamRich(opts *pb.PredictOptions, out chan<- *pb.Reply) error {
	return b.PredictStreamRichContext(context.Background(), opts, out)
}

func (b *DS4) Predict(opts *pb.PredictOptions) (string, error) {
	r, err := b.PredictRichContext(context.Background(), opts)
	if err != nil {
		return "", err
	}
	return string(r.GetMessage()), nil
}

func (b *DS4) PredictStream(opts *pb.PredictOptions, results chan string) error {
	defer close(results)
	return b.run(context.Background(), opts, true, func(r *pb.Reply) error {
		if len(r.GetMessage()) > 0 {
			results <- string(r.GetMessage())
		}
		return nil
	})
}
