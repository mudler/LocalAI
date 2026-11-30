package provider

import (
	"context"

	"github.com/mudler/cogito"
	"github.com/mudler/cogito/clients"
	"github.com/sashabaranov/go-openai"
)

// InferenceCall observes one model call. Routed is optional even on success.
type InferenceCall struct {
	Routed   func(string)
	Finished func(bool)
}

type routeKey struct{}

// Observe the decoded result, not HTTP EOF: an SSE error can follow a 200
// and a clean EOF can cut off a partial answer before [DONE]. Embedding the
// client preserves optional interfaces such as native parts and model settings.
type inferenceClient struct {
	*clients.LocalAIClient
	start func() InferenceCall
}

func (c *inferenceClient) begin(ctx context.Context) (context.Context, func(bool)) {
	call := c.start()
	if call.Routed != nil {
		ctx = context.WithValue(ctx, routeKey{}, call.Routed)
	}
	return ctx, func(ok bool) {
		if call.Finished != nil {
			call.Finished(ok && ctx.Err() == nil)
		}
	}
}

func (c *inferenceClient) Ask(ctx context.Context, f cogito.Fragment) (cogito.Fragment, error) {
	ctx, end := c.begin(ctx)
	f, err := c.LocalAIClient.Ask(ctx, f)
	end(err == nil)
	return f, err
}

func (c *inferenceClient) CreateChatCompletion(ctx context.Context, req openai.ChatCompletionRequest) (cogito.LLMReply, cogito.LLMUsage, error) {
	ctx, end := c.begin(ctx)
	reply, usage, err := c.LocalAIClient.CreateChatCompletion(ctx, req)
	end(err == nil)
	return reply, usage, err
}

func (c *inferenceClient) CreateChatCompletionStream(ctx context.Context, req openai.ChatCompletionRequest) (<-chan cogito.StreamEvent, error) {
	ctx, end := c.begin(ctx)
	events, err := c.LocalAIClient.CreateChatCompletionStream(ctx, req)
	if err != nil {
		end(false)
		return nil, err
	}
	out := make(chan cogito.StreamEvent)
	go func() {
		defer close(out)
		terminal := false
		for ev := range events {
			if !terminal && (ev.Type == cogito.StreamEventError || ev.Type == cogito.StreamEventDone) {
				end(ev.Type == cogito.StreamEventDone)
				terminal = true
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				if !terminal {
					end(false)
				}
				// The decoder owns the input channel and can be blocked sending to it.
				for range events {
				}
				return
			}
		}
		if !terminal {
			end(false)
		}
	}()
	return out, nil
}
