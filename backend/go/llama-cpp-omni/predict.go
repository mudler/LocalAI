package main

// Chat requests. Each request opens a fresh turn-based session and sends
// the whole history in one input.append: the server builds the ChatML from
// messages on every call and keeps nothing between sessions, so LocalAI
// keeps the history.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// turn is one chat request in the server's terms.
type turn struct {
	messages  []map[string]any
	visual    bool // the request has images or video
	wantAudio bool
	tools     []toolDef
	maxTokens int
}

// wantsAudio reads the request metadata the chat endpoint sets when the
// client asks for speech (modalities ["text","audio"]).
func wantsAudio(md map[string]string) bool {
	for _, m := range strings.Split(md["output_modalities"], ",") {
		if strings.TrimSpace(m) == "audio" {
			return true
		}
	}
	return false
}

func buildTurn(opts *pb.PredictOptions) (*turn, error) {
	t := &turn{wantAudio: wantsAudio(opts.GetMetadata()), maxTokens: int(opts.GetTokens())}
	if t.maxTokens <= 0 {
		t.maxTokens = 512 // the server's default
	}
	if opts.GetToolChoice() != "none" {
		tools, err := parseTools(opts.GetTools())
		if err != nil {
			return nil, err
		}
		t.tools = tools
	}

	var system []string
	var msgs []map[string]any
	add := func(role, text string) {
		msgs = append(msgs, map[string]any{"role": role, "content": []any{map[string]any{"type": "text", "text": text}}})
	}
	for _, m := range opts.GetMessages() {
		switch m.GetRole() {
		case "system", "developer":
			if m.GetContent() != "" {
				system = append(system, m.GetContent())
			}
		case "user":
			add("user", m.GetContent())
		case "assistant":
			text := m.GetContent()
			if tc := m.GetToolCalls(); tc != "" {
				text += renderToolCalls(tc)
			}
			add("assistant", text)
		case "tool", "function":
			// The turn-based prompt knows user, assistant and system only;
			// a tool result is a user turn in the form Qwen-family models
			// read it.
			add("user", "<tool_response>\n"+m.GetContent()+"\n</tool_response>")
		default:
			add("user", m.GetContent())
		}
	}
	if len(opts.GetMessages()) == 0 && opts.GetPrompt() != "" {
		add("user", opts.GetPrompt())
	}

	// Media: the server reads the images, audio and video of the last user
	// message only (ws_handler.cpp: the last image wins, the first audio is
	// used, every video is decoded), so they all go there.
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i]["role"] == "user" {
			last = i
			break
		}
	}
	media := make([]any, 0, len(opts.GetImages())+len(opts.GetAudios())+len(opts.GetVideos()))
	for _, img := range opts.GetImages() {
		media = append(media, map[string]any{"type": "image", "data": stripDataURL(img)})
	}
	for i, a := range opts.GetAudios() {
		raw, err := base64.StdEncoding.DecodeString(stripDataURL(a))
		if err != nil {
			return nil, fmt.Errorf("%s: audio %d is not base64: %w", backendName, i, err)
		}
		samples, err := wavToFloat32(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: audio %d: %w", backendName, i, err)
		}
		media = append(media, map[string]any{"type": "audio", "data": float32Base64(samples)})
	}
	for _, v := range opts.GetVideos() {
		media = append(media, map[string]any{"type": "video", "data": stripDataURL(v)})
	}
	t.visual = len(opts.GetImages())+len(opts.GetVideos()) > 0
	if len(media) > 0 {
		if last < 0 {
			add("user", "")
			last = len(msgs) - 1
		}
		parts := msgs[last]["content"].([]any)
		msgs[last]["content"] = append(media, parts...)
	}
	if last < 0 && len(msgs) == 0 {
		return nil, errors.New(backendName + ": the request has no messages")
	}

	if len(t.tools) > 0 {
		block, err := toolSystemBlock(opts.GetTools())
		if err != nil {
			return nil, err
		}
		// After the request's own system text, as the fork's FC template
		// orders them.
		system = append(system, block)
	}
	t.messages = msgs
	t.withSystem(system)
	return t, nil
}

// withSystem puts the system texts in front of the messages.
func (t *turn) withSystem(system []string) {
	if len(system) == 0 {
		return
	}
	sys := map[string]any{"role": "system", "content": []any{map[string]any{"type": "text", "text": strings.Join(system, "\n\n")}}}
	t.messages = append([]map[string]any{sys}, t.messages...)
}

// samplingConfig is the session.init config of a request: the server
// applies temperature, top_p, top_k, seed and the repetition penalty per
// session.
func samplingConfig(opts *pb.PredictOptions) map[string]any {
	cfg := map[string]any{}
	if v := opts.GetTemperature(); v > 0 {
		cfg["temperature"] = v
	}
	if v := opts.GetTopP(); v > 0 {
		cfg["top_p"] = v
	}
	if v := opts.GetTopK(); v > 0 {
		cfg["top_k"] = v
	}
	if v := opts.GetPenalty(); v > 0 {
		cfg["text_repetition_penalty"] = v
	}
	if v := opts.GetSeed(); v > 0 {
		cfg["seed"] = v
	}
	return cfg
}

func (b *Omni) PredictRichContext(ctx context.Context, opts *pb.PredictOptions) (*pb.Reply, error) {
	final := &pb.Reply{}
	var text strings.Builder
	var content strings.Builder
	var calls []*pb.ToolCallDelta
	err := b.run(ctx, opts, func(r *pb.Reply) {
		text.Write(r.GetMessage())
		final.Audio = append(final.Audio, r.GetAudio()...)
		if r.GetAudioSampleRate() > 0 {
			final.AudioSampleRate = r.GetAudioSampleRate()
		}
		if r.GetTokens() > 0 {
			final.Tokens = r.GetTokens()
		}
		for _, d := range r.GetChatDeltas() {
			content.WriteString(d.GetContent())
			calls = append(calls, d.GetToolCalls()...)
		}
	})
	if err != nil {
		return nil, err
	}
	final.Message = []byte(text.String())
	final.ChatDeltas = []*pb.ChatDelta{{Content: content.String(), ToolCalls: calls}}
	return final, nil
}

func (b *Omni) PredictStreamRichContext(ctx context.Context, opts *pb.PredictOptions, out chan<- *pb.Reply) error {
	return b.run(ctx, opts, func(r *pb.Reply) {
		select {
		case out <- r:
		case <-ctx.Done():
		}
	})
}

func (b *Omni) PredictRich(opts *pb.PredictOptions) (*pb.Reply, error) {
	return b.PredictRichContext(context.Background(), opts)
}

func (b *Omni) PredictStreamRich(opts *pb.PredictOptions, out chan<- *pb.Reply) error {
	return b.PredictStreamRichContext(context.Background(), opts, out)
}

func (b *Omni) Predict(opts *pb.PredictOptions) (string, error) {
	r, err := b.PredictRichContext(context.Background(), opts)
	if err != nil {
		return "", err
	}
	return string(r.GetMessage()), nil
}

// run sends one request and passes each reply to emit: text deltas as they
// come, audio as 16-bit PCM at the server's 24 kHz, and at the end one reply
// with the tool calls and the token count.
func (b *Omni) run(ctx context.Context, opts *pb.PredictOptions, emit func(*pb.Reply)) error {
	t, err := buildTurn(opts)
	if err != nil {
		return err
	}
	release, err := b.slot.acquire(ctx, false)
	if err != nil {
		return err
	}
	defer release()
	sc, cfg, err := b.ready(ctx)
	if err != nil {
		return err
	}
	if t.wantAudio && !cfg.useTTS {
		return fmt.Errorf("%s: the request asks for audio, but the model is loaded with use_tts:false", backendName)
	}

	init := map[string]any{"mode": "turn_based", "use_tts": cfg.useTTS}
	if c := samplingConfig(opts); len(c) > 0 {
		init["config"] = c
	}
	s, err := openSession(ctx, sc.BaseURL(), b.client, init, sessionBusyWait)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return b.withExit(sc, err)
	}
	input := map[string]any{
		"messages":         t.messages,
		"streaming":        true,
		"generation":       map[string]any{"max_new_tokens": t.maxTokens},
		"use_tts_template": t.wantAudio,
	}
	if t.visual && cfg.maxSliceNums > 0 {
		input["max_slice_nums"] = cfg.maxSliceNums
	}
	if err := s.send(map[string]any{"type": "input.append", "input": input}); err != nil {
		s.stop()
		return b.withExit(sc, err)
	}

	var split *toolSplitter
	if len(t.tools) > 0 {
		split = &toolSplitter{}
	}
	sendText := func(txt string) {
		if txt == "" {
			return
		}
		emit(&pb.Reply{Message: []byte(txt), ChatDeltas: []*pb.ChatDelta{{Content: txt}}})
	}
	sendAudio := func(b64 string, rate int) error {
		pcm, err := float32Base64ToPCM16(b64)
		if err != nil {
			return err
		}
		if rate <= 0 {
			rate = outputRate
		}
		if len(pcm) > 0 {
			emit(&pb.Reply{Audio: pcm, AudioSampleRate: int32(rate)})
		}
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			s.abort(30 * time.Second)
			return ctx.Err()
		case ev, ok := <-s.events:
			if !ok {
				return b.streamErr(sc, s)
			}
			switch ev.Type {
			case "response.output.delta":
				switch ev.Kind {
				case "text":
					if split != nil {
						sendText(split.write(ev.Text))
					} else {
						sendText(ev.Text)
					}
				case "audio":
					if ev.Audio != nil {
						if err := sendAudio(*ev.Audio, ev.SampleRate); err != nil {
							s.abort(30 * time.Second)
							return err
						}
					}
				}
				// kind=listen: the model chose not to answer; response.done follows.
			case "response.done":
				if ev.Audio != nil && *ev.Audio != "" {
					// A non-streaming turn carries all the audio here.
					if err := sendAudio(*ev.Audio, ev.SampleRate); err != nil {
						s.close(30 * time.Second)
						return err
					}
				}
				last := &pb.Reply{Tokens: int32(ev.Metrics.NTokens)}
				if split != nil {
					calls, rest := parseToolCalls(split.held(), t.tools)
					delta := &pb.ChatDelta{Content: rest}
					for i, c := range calls {
						delta.ToolCalls = append(delta.ToolCalls, &pb.ToolCallDelta{
							Index: int32(i), Id: fmt.Sprintf("call_%d", i), Name: c.Name, Arguments: c.Arguments,
						})
					}
					if rest != "" || len(calls) > 0 {
						last.Message = []byte(rest)
						last.ChatDeltas = []*pb.ChatDelta{delta}
					}
				}
				emit(last)
				s.close(30 * time.Second)
				return nil
			case "session.closed":
				s.stop()
				return b.withExit(sc, closedErr(ev))
			}
		}
	}
}

// metaJSON marshals an event meta for AudioToAudioResponse.
func metaJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
