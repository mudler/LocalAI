package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/grpc/grpcerrors"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// releaseFileMarker names the file whose creation ends a MOCK_LONG_STREAM.
var releaseFileMarker = regexp.MustCompile(`MOCK_RELEASE_FILE=(\S+)`)

var (
	addr = flag.String("addr", "localhost:50051", "the address to connect to")
)

// MockBackend implements the Backend gRPC service with mocked responses.
// When tools are present but the prompt already contains MCP tool results
// (indicated by the marker from the mock MCP server), it returns a plain
// text response instead of another tool call, letting the MCP loop complete.
type MockBackend struct {
	pb.UnimplementedBackendServer
}

// lastLoadParams records the most recent LoadModel parameters so a Predict
// call can echo them back. Used by the path-resolution e2e test, which needs
// to verify that relative draft_model / mmproj / modelfile paths in the YAML
// config arrive at the backend already resolved against the models directory.
// Each backend binary serves a single model, so a single value is enough.
var (
	lastLoadParamsMu sync.RWMutex
	lastLoadParams   *pb.ModelOptions
)

func recordLoadParams(opts *pb.ModelOptions) {
	lastLoadParamsMu.Lock()
	defer lastLoadParamsMu.Unlock()
	lastLoadParams = opts
}

func snapshotLoadParams() *pb.ModelOptions {
	lastLoadParamsMu.RLock()
	defer lastLoadParamsMu.RUnlock()
	return lastLoadParams
}

// checkModelIdentity mirrors the guard the real backends apply (pkg/grpc,
// backend/python/common/model_identity.py, backend/cpp/*/grpc-server.cpp) so
// the distributed e2e suite exercises the #10952 fix rather than only the
// unit tests. Empty on either side means skip, which is why every existing
// spec that sends a bare request struct keeps working.
//
// It takes an interface rather than *pb.PredictOptions because every modality
// request message now carries the field, and the rule must not drift per RPC.
func checkModelIdentity(in interface{ GetModelIdentity() string }) error {
	if in == nil || in.GetModelIdentity() == "" {
		return nil
	}
	opts := snapshotLoadParams()
	if opts == nil || opts.Model == "" || opts.Model == in.GetModelIdentity() {
		return nil
	}
	return grpcerrors.ModelMismatch("mock-backend", opts.Model, in.GetModelIdentity())
}

// addonToolCall reads a scripted add-on tool call from the prompt. A spec puts
// ADDON_TOOL_CALL:<tool name>:<base64url JSON arguments> in the user message;
// the model then answers its first turn with that call, as a model that chose
// the tool would. The arguments are exactly what the spec encoded, so a spec
// can send valid, forged or malformed ones. The second turn, after the host
// put the tool result into the prompt, is plain text.
//
// The last marker of the prompt is the one of the user message: the system
// prompt comes first and can hold a cut copy of it, for example in the name of
// the chat's work folder, which is made from the chat title.
var addonToolMarker = regexp.MustCompile(`ADDON_TOOL_CALL:([A-Za-z0-9_-]+):([A-Za-z0-9_=-]+)`)

func addonToolCall(prompt string) (name, arguments string, ok bool) {
	all := addonToolMarker.FindAllStringSubmatch(prompt, -1)
	if len(all) == 0 {
		return "", "", false
	}
	m := all[len(all)-1]
	raw, err := base64.URLEncoding.DecodeString(m[2])
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(m[2])
	}
	if err != nil {
		return "", "", false
	}
	return m[1], string(raw), true
}

// promptHasAddonFile reports whether the host answered the scripted call with
// private file references (an export).
func promptHasAddonFile(prompt string) bool {
	return strings.Contains(prompt, `"kind":"artifact"`) || strings.Contains(prompt, `"kind": "artifact"`)
}

// addonAnswer is the plain text the scripted model gives after the host
// answered its call: a file result is ready to download, anything else is a
// change that waits for the person.
func addonAnswer(prompt string) string {
	// A call the add-on refused as invalid ends in an error result with the
	// code invalid_request: nothing was changed and the model says so.
	if strings.Contains(prompt, `"code":"invalid_request"`) || strings.Contains(prompt, `"code": "invalid_request"`) {
		return "The add-on refused the request as invalid."
	}
	if promptHasAddonFile(prompt) {
		return "The file is ready to download."
	}
	// A chat applies a change at once: the host answers with an applied document.
	if strings.Contains(prompt, `"kind":"applied"`) || strings.Contains(prompt, `"kind": "applied"`) {
		return "The change was made and you can undo it."
	}
	return "The change is waiting for your confirmation."
}

// promptHasAddonResult reports whether the host already answered the scripted
// call: the broker's result documents carry a kind (a proposal, a result or an
// error such as select_resource), and a refusal is prefixed. The chat's own
// propose_trigger and background spawn_agent answers are plain sentences.
func promptHasAddonResult(prompt string) bool {
	if strings.Contains(prompt, "It is not active: the user must confirm") || strings.Contains(prompt, "Started sub-agent ") {
		return true
	}
	return strings.Contains(prompt, `"kind":"proposal"`) || strings.Contains(prompt, `"kind":"result"`) || strings.Contains(prompt, `"kind":"error"`) || strings.Contains(prompt, `"kind":"applied"`) ||
		strings.Contains(prompt, `"kind": "applied"`) ||
		strings.Contains(prompt, `"kind": "proposal"`) || strings.Contains(prompt, `"kind": "result"`) || strings.Contains(prompt, `"kind": "error"`) || strings.Contains(prompt, "Error: ") ||
		promptHasAddonFile(prompt)
}

// promptHasToolResults checks if the prompt contains evidence of prior tool
// execution — specifically the output from the mock MCP server's get_weather tool.
func promptHasToolResults(prompt string) bool {
	return strings.Contains(prompt, "Weather in")
}

func (m *MockBackend) Health(ctx context.Context, in *pb.HealthMessage) (*pb.Reply, error) {
	xlog.Debug("Health check called")
	return &pb.Reply{Message: []byte("OK")}, nil
}

func (m *MockBackend) LoadModel(ctx context.Context, in *pb.ModelOptions) (*pb.Result, error) {
	xlog.Debug("LoadModel called",
		"model", in.Model,
		"modelfile", in.ModelFile,
		"draft_model", in.DraftModel,
		"mmproj", in.MMProj)
	recordLoadParams(in)
	noteS2SOptions(in)
	// Lets e2e specs build a failover target whose backend cannot load.
	if strings.HasPrefix(in.Model, "fail-load") {
		return &pb.Result{Message: "mock: load failure", Success: false}, nil
	}
	// MOCK_LOAD_DELAY makes a load take that long (a Go duration), so a spec
	// can act on a worker while a load runs on it.
	if d, err := time.ParseDuration(os.Getenv("MOCK_LOAD_DELAY")); err == nil && d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c := openPromptCache(in); c != nil {
		if err := c.writeManifest(); err != nil {
			xlog.Warn("mock prompt cache: cannot write the manifest", "error", err)
		}
		loadedPromptCache.Store(c)
	}
	return &pb.Result{
		Message: "Model loaded successfully (mocked)",
		Success: true,
	}, nil
}

// Free keeps the last prompt before the process is stopped, and like llama.cpp
// leaves the rest to the stop.
func (m *MockBackend) Free(context.Context, *pb.HealthMessage) (*pb.Result, error) {
	if c := loadedPromptCache.Load(); c != nil {
		c.flush()
	}
	return nil, status.Error(codes.Unimplemented, "the memory is free when the process stops")
}

func (m *MockBackend) Predict(ctx context.Context, in *pb.PredictOptions) (*pb.Reply, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	if opts := snapshotLoadParams(); opts != nil && (strings.Contains(opts.Model, "mm-red") || strings.Contains(opts.Model, "mm-blue")) {
		if err := auditDecision("predict", []byte(opts.Model)); err != nil {
			return nil, err
		}
		b, err := json.Marshal(map[string]any{"model": opts.Model, "images": in.Images, "prompt": in.Prompt})
		return &pb.Reply{Message: b, PromptTokens: 1, Tokens: 1}, err
	}
	xlog.Debug("Predict called", "prompt", in.Prompt)
	if strings.Contains(in.Prompt, "MOCK_ERROR_CONTEXT_OVERFLOW") {
		return nil, errMockContextOverflow
	}
	if wantsAudioOutput(in) {
		return &pb.Reply{
			Message:         []byte(mockAudioReplyText),
			Tokens:          10,
			PromptTokens:    5,
			Audio:           mockSpeechPCM(mockAudioReplyMs),
			AudioSampleRate: mockAudioReplyRate,
		}, nil
	}
	if strings.Contains(in.Prompt, "MOCK_ERROR") {
		return nil, fmt.Errorf("mock backend predict error: simulated failure")
	}

	// ECHO_LOAD_PARAMS lets path-resolution tests inspect what LoadModel
	// received without adding a new RPC. The reply carries a JSON snapshot
	// of the relevant ModelOptions fields so the test can assert that
	// relative paths from the YAML have been resolved before reaching the
	// backend.
	if strings.Contains(in.Prompt, "ECHO_LOAD_PARAMS") {
		opts := snapshotLoadParams()
		snapshot := map[string]string{}
		if opts != nil {
			snapshot["model"] = opts.Model
			snapshot["model_file"] = opts.ModelFile
			snapshot["draft_model"] = opts.DraftModel
			snapshot["mmproj"] = opts.MMProj
		}
		payload, err := json.Marshal(snapshot)
		if err != nil {
			return nil, fmt.Errorf("mock backend echo error: %w", err)
		}
		return &pb.Reply{
			Message:      payload,
			Tokens:       int32(len(snapshot)),
			PromptTokens: 1,
		}, nil
	}

	// ECHO_PREDICT_METADATA lets tests assert exactly what the REST layer
	// forwarded to the backend as gRPC PredictOptions.Metadata (e.g. the
	// chat_template_kwargs blob and the standalone enable_thinking/reasoning_effort
	// keys). The reply carries a JSON snapshot of in.Metadata so an HTTP-level
	// test can pin the request -> gRPC mapping without a new RPC.
	if strings.Contains(in.Prompt, "ECHO_PREDICT_METADATA") {
		payload, err := json.Marshal(in.Metadata)
		if err != nil {
			return nil, fmt.Errorf("mock backend echo metadata error: %w", err)
		}
		return &pb.Reply{
			Message:      payload,
			Tokens:       int32(len(in.Metadata)),
			PromptTokens: 1,
		}, nil
	}

	// ECHO_TOOL_CHOICE returns the tool_choice the REST layer forwarded to
	// the backend, so tests can pin the API -> gRPC translation.
	if strings.Contains(in.Prompt, "ECHO_TOOL_CHOICE") {
		return &pb.Reply{
			Message:      []byte("TOOL_CHOICE=" + in.ToolChoice),
			Tokens:       1,
			PromptTokens: 1,
		}, nil
	}

	// ECHO_TOOL_NAMES returns the names of the tools the REST layer offered
	// the model, sorted, so a spec can see which add-on tools a request got.
	if strings.Contains(in.Prompt, "ECHO_TOOL_NAMES") {
		return &pb.Reply{
			Message:      []byte("TOOL_NAMES=" + strings.Join(mockToolNames(in), ",")),
			Tokens:       1,
			PromptTokens: 1,
		}, nil
	}

	// ECHO_SERVED_MODEL returns the loaded model file path so router e2e
	// tests can verify which candidate actually served the request without
	// adding a new RPC. The router fans out to a single backend process per
	// candidate, so lastLoadParams.Model is unique per candidate.
	if strings.Contains(in.Prompt, "ECHO_SERVED_MODEL") {
		opts := snapshotLoadParams()
		modelID := ""
		if opts != nil {
			modelID = opts.Model
		}
		return &pb.Reply{
			Message:      []byte("SERVED_MODEL=" + modelID),
			Tokens:       2,
			PromptTokens: 1,
		}, nil
	}

	// Simulate C++ autoparser: tool call via ChatDeltas, empty message
	if strings.Contains(in.Prompt, "AUTOPARSER_TOOL_CALL") {
		toolName := mockToolNameFromRequest(in)
		if toolName == "" {
			toolName = "search_collections"
		}
		return &pb.Reply{
			Message:      []byte{},
			Tokens:       10,
			PromptTokens: 5,
			ChatDeltas: []*pb.ChatDelta{
				{ReasoningContent: "I need to search for information."},
				{
					ToolCalls: []*pb.ToolCallDelta{
						{
							Index:     0,
							Id:        "call_mock_123",
							Name:      toolName,
							Arguments: mockToolArgsFromRequest(in, `{"query":"localai"}`),
						},
					},
				},
			},
		}, nil
	}

	// Simulate C++ autoparser: content via ChatDeltas, empty message
	if strings.Contains(in.Prompt, "AUTOPARSER_CONTENT") {
		return &pb.Reply{
			Message:      []byte{},
			Tokens:       10,
			PromptTokens: 5,
			ChatDeltas: []*pb.ChatDelta{
				{ReasoningContent: "Let me compose a response."},
				{Content: "LocalAI is an open-source AI platform."},
			},
		}, nil
	}

	// Simulate Gemma 4 / thinking model with C++ autoparser:
	// - Message contains the clean content (autoparser extracts it from OAI choices[0].message.content)
	// - ChatDeltas contain both reasoning and content separately
	// This reproduces the bug where Go-side PrependThinkingTokenIfNeeded
	// incorrectly prepends a thinking start token to the clean content,
	// causing the entire response to be classified as unclosed reasoning.
	if strings.Contains(in.Prompt, "AUTOPARSER_THINKING_CONTENT") {
		return &pb.Reply{
			Message:      []byte("I am a helpful AI assistant designed to assist you with a wide range of tasks."),
			Tokens:       20,
			PromptTokens: 50,
			ChatDeltas: []*pb.ChatDelta{
				{
					ReasoningContent: "The user is asking a simple introductory question. I should respond directly.",
					Content:          "I am a helpful AI assistant designed to assist you with a wide range of tasks.",
				},
			},
		}, nil
	}

	// Simulate multiple tool calls in a single response (Go-side JSON parser path).
	if strings.Contains(in.Prompt, "MULTI_TOOL_CALL") {
		return &pb.Reply{
			Message: []byte(`{"name": "get_weather", "arguments": {"location": "Rome"}}
{"name": "get_weather", "arguments": {"location": "Paris"}}`),
			Tokens:       30,
			PromptTokens: 10,
		}, nil
	}
	var response string
	toolName := mockToolNameFromRequest(in)
	if name, arguments, ok := addonToolCall(in.Prompt); ok && toolName != "" {
		if promptHasAddonResult(in.Prompt) {
			response = addonAnswer(in.Prompt)
		} else {
			response = fmt.Sprintf(`{"name": %q, "arguments": %s}`, name, arguments)
		}
	} else if toolName != "" && !promptHasToolResults(in.Prompt) {
		// First call with tools: return a tool call so the MCP loop executes it.
		response = fmt.Sprintf(`{"name": %q, "arguments": %s}`, toolName, mockToolArgsFromRequest(in, `{"location": "San Francisco"}`))
	} else if toolName != "" {
		// Subsequent call: tool results already in prompt, return final text.
		response = "Based on the tool results, the weather in San Francisco is sunny, 72°F."
	} else {
		response = "This is a mocked response."
	}
	return &pb.Reply{
		Message:                []byte(response),
		Tokens:                 10,
		PromptTokens:           5,
		TimingPromptProcessing: 0.1,
		TimingTokenGeneration:  0.2,
	}, nil
}

// A chat request for speech output reaches the backend with the metadata key
// output_modalities set to "text,audio". The mock then answers like an
// any-to-any model: text and raw 16-bit mono PCM in Reply.audio, with the rate
// in Reply.audio_sample_rate.
const (
	mockAudioReplyText = "This is a spoken mock reply."
	mockAudioReplyRate = 24000
	mockAudioReplyMs   = 200
)

func wantsAudioOutput(in *pb.PredictOptions) bool {
	return in.GetMetadata()["output_modalities"] == "text,audio"
}

// mockSpeechPCM is ms milliseconds of a 440 Hz tone as 16-bit little-endian
// mono PCM at mockAudioReplyRate.
func mockSpeechPCM(ms int) []byte {
	n := mockAudioReplyRate * ms / 1000
	out := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/mockAudioReplyRate))
		binary.LittleEndian.PutUint16(out[2*i:], uint16(v))
	}
	return out
}

// errMockContextOverflow is llama.cpp's error for a prompt that does not fit
// the slot's context (tools/server/server-context.cpp).
var errMockContextOverflow = fmt.Errorf("request (9739 tokens) exceeds the available context size (8192 tokens), try increasing it")

func (m *MockBackend) PredictStream(in *pb.PredictOptions, stream pb.Backend_PredictStreamServer) error {
	if err := checkModelIdentity(in); err != nil {
		return err
	}
	if spec, ok := parseBenchSpec(benchPrompt(in)); ok {
		return streamBench(spec, stream)
	}
	xlog.Debug("PredictStream called", "prompt", in.Prompt)
	if strings.Contains(in.Prompt, "MOCK_ERROR_CONTEXT_OVERFLOW") {
		return errMockContextOverflow
	}
	if wantsAudioOutput(in) {
		// Two slices, as llama-cpp-omni streams: text with the audio made
		// while it was written.
		for i, word := range strings.SplitAfter(mockAudioReplyText, " ") {
			if err := stream.Send(&pb.Reply{
				Message:         []byte(word),
				Tokens:          int32(i + 1), // #nosec G115 -- a small loop counter
				PromptTokens:    5,
				Audio:           mockSpeechPCM(mockAudioReplyMs / 2),
				AudioSampleRate: mockAudioReplyRate,
			}); err != nil {
				return err
			}
		}
		return nil
	}
	if strings.Contains(in.Prompt, "MOCK_ERROR_IMMEDIATE") {
		return fmt.Errorf("mock backend stream error: simulated failure")
	}
	if strings.Contains(in.Prompt, "MOCK_ERROR_MIDSTREAM") {
		for _, r := range "Partial resp" {
			if err := stream.Send(&pb.Reply{Message: []byte(string(r))}); err != nil {
				return err
			}
		}
		return fmt.Errorf("mock backend stream error: simulated mid-stream failure")
	}
	if strings.Contains(in.Prompt, "MOCK_SLOW_STREAM") {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}

	// MOCK_LONG_STREAM keeps a turn open for a UI spec that stops it, reloads
	// the page or types while it runs: a word every 200 ms for at most 30
	// seconds, and the end of the request ends it at once. A prompt that also
	// holds MOCK_LONG_STREAM_SHORT lasts about 3 seconds, one with
	// MOCK_LONG_STREAM_MEDIUM about 10: long enough to outlast a page load on
	// a busy machine, short enough for a spec to wait for its end. A spec that
	// must see the turn still running however slow the machine is adds
	// MOCK_RELEASE_FILE=<path>: the turn then ends when that file exists, or
	// after 2 minutes.
	if strings.Contains(in.Prompt, "MOCK_LONG_STREAM") {
		words := 150
		switch {
		case strings.Contains(in.Prompt, "MOCK_LONG_STREAM_SHORT"):
			words = 15
		case strings.Contains(in.Prompt, "MOCK_LONG_STREAM_MEDIUM"):
			words = 50
		}
		release := ""
		if m := releaseFileMarker.FindStringSubmatch(in.Prompt); m != nil {
			release, words = m[1], 600
		}
		for i := 0; i < words; i++ {
			select {
			case <-time.After(200 * time.Millisecond):
			case <-stream.Context().Done():
				return stream.Context().Err()
			}
			if err := stream.Send(&pb.Reply{Message: []byte("tick "), Tokens: int32(i + 1)}); err != nil { // #nosec G115 -- a small loop counter
				return err
			}
			// Checked after a word, so a released turn still has an answer.
			if release != "" {
				if _, err := os.Stat(release); err == nil { // #nosec G304 G703 -- a test double, the spec names its own file
					return nil
				}
			}
		}
		return nil
	}

	// Simulate C++ autoparser behavior: tool calls delivered via ChatDeltas
	// with empty message (autoparser clears raw message during parsing).
	if strings.Contains(in.Prompt, "AUTOPARSER_TOOL_CALL") {
		toolName := mockToolNameFromRequest(in)
		if toolName == "" {
			toolName = "search_collections"
		}
		// Phase 1: Stream reasoning tokens with empty message (autoparser active)
		reasoning := "I need to search for information."
		for _, r := range reasoning {
			if err := stream.Send(&pb.Reply{
				Message: []byte{}, // autoparser clears raw message
				ChatDeltas: []*pb.ChatDelta{
					{ReasoningContent: string(r)},
				},
			}); err != nil {
				return err
			}
		}
		// Phase 2: Emit tool call via ChatDeltas (no raw message)
		if err := stream.Send(&pb.Reply{
			Message: []byte{}, // autoparser clears raw message
			ChatDeltas: []*pb.ChatDelta{
				{
					ToolCalls: []*pb.ToolCallDelta{
						{
							Index:     0,
							Id:        "call_mock_123",
							Name:      toolName,
							Arguments: mockToolArgsFromRequest(in, `{"query":"localai"}`),
						},
					},
				},
			},
		}); err != nil {
			return err
		}
		return nil
	}

	// Simulate C++ autoparser behavior: content delivered via ChatDeltas
	// with empty message (autoparser clears raw message during parsing).
	if strings.Contains(in.Prompt, "AUTOPARSER_CONTENT") {
		// Phase 1: Stream reasoning via ChatDeltas
		reasoning := "Let me compose a response."
		for _, r := range reasoning {
			if err := stream.Send(&pb.Reply{
				Message: []byte{},
				ChatDeltas: []*pb.ChatDelta{
					{ReasoningContent: string(r)},
				},
			}); err != nil {
				return err
			}
		}
		// Phase 2: Stream content via ChatDeltas (no raw message)
		content := "LocalAI is an open-source AI platform."
		for _, r := range content {
			if err := stream.Send(&pb.Reply{
				Message: []byte{},
				ChatDeltas: []*pb.ChatDelta{
					{Content: string(r)},
				},
			}); err != nil {
				return err
			}
		}
		return nil
	}

	// Simulate tool calls streamed as whole JSON objects (Go-side parser path).
	// Each object is sent as a complete chunk so the incremental parser can
	// detect tool calls mid-stream (unlike char-by-char which only parses after
	// streaming completes).
	if strings.Contains(in.Prompt, "MULTI_TOOL_CALL") {
		chunks := []string{
			`{"name": "get_weather", "arguments": {"location": "Rome"}}`,
			"\n",
			`{"name": "get_weather", "arguments": {"location": "Paris"}}`,
		}
		for i, chunk := range chunks {
			if err := stream.Send(&pb.Reply{
				Message: []byte(chunk),
				Tokens:  int32(i + 1),
			}); err != nil {
				return err
			}
		}
		return nil
	}

	// Simulate single tool call streamed as whole JSON (Go-side parser path).
	if strings.Contains(in.Prompt, "SINGLE_TOOL_CALL") {
		if err := stream.Send(&pb.Reply{
			Message: []byte(`{"name": "get_weather", "arguments": {"location": "San Francisco"}}`),
			Tokens:  1,
		}); err != nil {
			return err
		}
		return nil
	}

	var toStream string
	wholeChunk := false
	toolName := mockToolNameFromRequest(in)
	addonName, addonArgs, addonCall := addonToolCall(in.Prompt)
	switch {
	case addonCall && toolName != "" && promptHasAddonResult(in.Prompt):
		toStream = addonAnswer(in.Prompt)
	case addonCall && toolName != "":
		// One chunk: the chat handler emits a tool call as soon as the name
		// is complete, so a call streamed byte by byte would reach it with
		// empty arguments, which no real backend does.
		toStream = fmt.Sprintf(`{"name": %q, "arguments": %s}`, addonName, addonArgs)
		wholeChunk = true
	case toolName != "" && !promptHasToolResults(in.Prompt):
		toStream = fmt.Sprintf(`{"name": %q, "arguments": %s}`, toolName, mockToolArgsFromRequest(in, `{"location": "San Francisco"}`))
	case toolName != "":
		toStream = "Based on the tool results, the weather in San Francisco is sunny, 72°F."
	case strings.Contains(in.Prompt, "MOCK_LEAK_EMAIL"):
		// PII streaming test fixture: emit a response containing an email
		// address so the streaming PII filter has something to mask. The
		// content is split character-by-character below, so the mask
		// must hold across chunk boundaries.
		toStream = "Sure — here it is: alice@example.com is the address."
	default:
		toStream = "This is a mocked streaming response."
	}
	promptTokens, cachedTokens := int32(5), int32(0)
	if c := loadedPromptCache.Load(); c != nil {
		if total, cached := c.use(in); total >= c.min {
			promptTokens, cachedTokens = int32(total), int32(cached) // #nosec G115 -- the words of a test prompt
		}
	}
	if wholeChunk {
		return stream.Send(&pb.Reply{Message: []byte(toStream), Tokens: int32(len(toStream)), PromptTokens: 5}) // #nosec G115 -- the length of a short fixed string
	}
	for i, r := range toStream {
		if err := stream.Send(&pb.Reply{
			Message:      []byte(string(r)),
			Tokens:       int32(i + 1),
			PromptTokens: promptTokens,
			CachedTokens: cachedTokens,
		}); err != nil {
			return err
		}
	}
	return nil
}

// mockToolNameFromRequest returns the first tool name from the request's Tools JSON (same as other endpoints).
// mockToolNames lists the names of every tool of the request, sorted.
func mockToolNames(in *pb.PredictOptions) []string {
	var tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if in.Tools == "" || json.Unmarshal([]byte(in.Tools), &tools) != nil {
		return nil
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	sort.Strings(names)
	return names
}

func mockToolNameFromRequest(in *pb.PredictOptions) string {
	if in.Tools == "" {
		return ""
	}
	var tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal([]byte(in.Tools), &tools); err != nil || len(tools) == 0 || tools[0].Function.Name == "" {
		return ""
	}
	return tools[0].Function.Name
}

// mockToolArgsFromRequest returns arguments for a call to the first tool of
// the request that fit its schema, since LocalAI drops a tool call whose
// arguments do not: "San Francisco" for a location property, and a value of
// the declared type for every other required property. A request without
// tools, or a tool whose schema lists no properties, gets fallback.
func mockToolArgsFromRequest(in *pb.PredictOptions, fallback string) string {
	if in.Tools == "" {
		return fallback
	}
	var tools []struct {
		Function struct {
			Parameters struct {
				Properties map[string]struct {
					Type any `json:"type"`
				} `json:"properties"`
				Required []string `json:"required"`
			} `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal([]byte(in.Tools), &tools); err != nil || len(tools) == 0 {
		return fallback
	}
	params := tools[0].Function.Parameters
	if len(params.Properties) == 0 {
		return fallback
	}
	args := map[string]any{}
	if _, ok := params.Properties["location"]; ok {
		args["location"] = "San Francisco"
	}
	for _, name := range params.Required {
		if _, ok := args[name]; ok {
			continue
		}
		switch t, _ := params.Properties[name].Type.(string); t {
		case "integer", "number":
			args[name] = 1
		case "boolean":
			args[name] = true
		case "array":
			args[name] = []any{}
		case "object":
			args[name] = map[string]any{}
		default:
			args[name] = "localai"
		}
	}
	b, err := json.Marshal(args)
	if err != nil {
		return fallback
	}
	return string(b)
}

func (m *MockBackend) Embedding(ctx context.Context, in *pb.PredictOptions) (*pb.EmbeddingResult, error) {
	if err := auditDecision("embedding", []byte("Embedding")); err != nil {
		return nil, err
	}
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	// The embeddings path ships the text in PredictOptions.Embeddings
	// (see core/backend/embeddings.go), not Prompt; check both so the
	// markers below work however the caller packed the request.
	text := in.Embeddings
	if text == "" {
		text = in.Prompt
	}
	xlog.Debug("Embedding called", "text", text)
	// Deterministic per-token mode for Go-side pooling tests: a prompt
	// carrying the "per-token:" marker yields len(fields) vectors of dim 8
	// with vec[i][j] = (i+1)/(j+2), so endpoint tests can assert exact
	// pooled goldens. The marker may sit mid-prompt (the embeddings
	// messages[] path renders conversations as "<role>: <content>" lines),
	// so match anywhere and tokenize what follows the first occurrence.
	if idx := strings.Index(text, "per-token:"); idx >= 0 {
		fields := strings.Fields(text[idx+len("per-token:"):])
		tokens := len(fields)
		const dim = 8
		flat := make([]float32, 0, tokens*dim)
		for i := 0; i < tokens; i++ {
			for j := 0; j < dim; j++ {
				flat = append(flat, float32(i+1)/float32(j+2))
			}
		}
		return &pb.EmbeddingResult{
			Embeddings:   flat,
			Tokens:       int32(tokens),
			Dim:          dim,
			PromptTokens: int32(tokens),
			Layout:       pb.EmbeddingLayout_EMBEDDING_LAYOUT_PER_TOKEN,
		}, nil
	}
	// Legacy mode: a prompt carrying "no-shape:" simulates a backend built
	// before EmbeddingResult carried shape and layout fields, so tests can
	// assert the fail-closed error when Go-side pooling is requested.
	legacyShape := strings.Contains(text, "no-shape:")
	// Return a mock embedding vector of 768 dimensions
	embeddings := make([]float32, 768)
	for i := range embeddings {
		embeddings[i] = float32(i%100) / 100.0 // Pattern: 0.0, 0.01, 0.02, ..., 0.99, 0.0, ...
	}
	if legacyShape {
		return &pb.EmbeddingResult{Embeddings: embeddings}, nil
	}
	return &pb.EmbeddingResult{
		Embeddings:   embeddings,
		Tokens:       1,
		Dim:          768,
		PromptTokens: 1,
		Layout:       pb.EmbeddingLayout_EMBEDDING_LAYOUT_FINAL,
	}, nil
}

func (m *MockBackend) GenerateImage(ctx context.Context, in *pb.GenerateImageRequest) (*pb.Result, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("GenerateImage called", "prompt", in.PositivePrompt)
	return &pb.Result{
		Message: "Image generated successfully (mocked)",
		Success: true,
	}, nil
}

func (m *MockBackend) GenerateVideo(ctx context.Context, in *pb.GenerateVideoRequest) (*pb.Result, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("GenerateVideo called", "prompt", in.Prompt)
	return &pb.Result{
		Message: "Video generated successfully (mocked)",
		Success: true,
	}, nil
}

func (m *MockBackend) TTS(ctx context.Context, in *pb.TTSRequest) (*pb.Result, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("TTS called", "text", in.Text)
	dst := in.GetDst()
	if dst != "" {
		if err := os.MkdirAll(filepath.Dir(dst), 0750); err != nil {
			return &pb.Result{Message: err.Error(), Success: false}, nil
		}
		if err := writeMinimalWAV(dst); err != nil {
			return &pb.Result{Message: err.Error(), Success: false}, nil
		}
	}
	return &pb.Result{
		Message: "TTS audio generated successfully (mocked)",
		Success: true,
	}, nil
}

func (m *MockBackend) TTSStream(in *pb.TTSRequest, stream pb.Backend_TTSStreamServer) error {
	if err := checkModelIdentity(in); err != nil {
		return err
	}
	xlog.Debug("TTSStream called", "text", in.Text)
	// Stream mock audio chunks (simplified - just send a few bytes)
	chunks := [][]byte{
		{0x52, 0x49, 0x46, 0x46}, // Mock WAV header start
		{0x57, 0x41, 0x56, 0x45}, // Mock WAV header
		{0x64, 0x61, 0x74, 0x61}, // Mock data chunk
	}
	for _, chunk := range chunks {
		if err := stream.Send(&pb.Reply{Audio: chunk}); err != nil {
			return err
		}
	}
	return nil
}

func (m *MockBackend) SoundGeneration(ctx context.Context, in *pb.SoundGenerationRequest) (*pb.Result, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("SoundGeneration called",
		"text", in.Text,
		"caption", in.GetCaption(),
		"lyrics", in.GetLyrics(),
		"think", in.GetThink(),
		"bpm", in.GetBpm(),
		"keyscale", in.GetKeyscale(),
		"language", in.GetLanguage(),
		"timesignature", in.GetTimesignature(),
		"instrumental", in.GetInstrumental())
	dst := in.GetDst()
	if dst != "" {
		if err := os.MkdirAll(filepath.Dir(dst), 0750); err != nil {
			return &pb.Result{Message: err.Error(), Success: false}, nil
		}
		if err := writeMinimalWAV(dst); err != nil {
			return &pb.Result{Message: err.Error(), Success: false}, nil
		}
	}
	return &pb.Result{
		Message: "Sound generated successfully (mocked)",
		Success: true,
	}, nil
}

// ttsSampleRate returns the sample rate to use for TTS output, configurable
// via the MOCK_TTS_SAMPLE_RATE environment variable (default 16000).
func ttsSampleRate() int {
	if s := os.Getenv("MOCK_TTS_SAMPLE_RATE"); s != "" {
		if v, err := strconv.Atoi(s); err == nil && v > 0 {
			return v
		}
	}
	return 16000
}

// writeMinimalWAV writes a WAV file containing a 440Hz sine wave (0.5s)
// so that tests can verify audio integrity end-to-end. The sample rate
// is configurable via MOCK_TTS_SAMPLE_RATE to test rate mismatch bugs.
func writeMinimalWAV(path string) error {
	sampleRate := ttsSampleRate()
	const numChannels = 1
	const bitsPerSample = 16
	const freq = 440.0
	const durationSec = 0.5
	numSamples := int(float64(sampleRate) * durationSec)

	dataSize := numSamples * numChannels * (bitsPerSample / 8)
	const headerLen = 44
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	// RIFF header
	_, _ = f.Write([]byte("RIFF"))
	_ = binary.Write(f, binary.LittleEndian, uint32(headerLen-8+dataSize))
	_, _ = f.Write([]byte("WAVE"))
	// fmt chunk
	_, _ = f.Write([]byte("fmt "))
	_ = binary.Write(f, binary.LittleEndian, uint32(16))
	_ = binary.Write(f, binary.LittleEndian, uint16(1))
	_ = binary.Write(f, binary.LittleEndian, uint16(numChannels))
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(f, binary.LittleEndian, uint32(sampleRate*numChannels*(bitsPerSample/8)))
	_ = binary.Write(f, binary.LittleEndian, uint16(numChannels*(bitsPerSample/8)))
	_ = binary.Write(f, binary.LittleEndian, uint16(bitsPerSample))
	// data chunk — 440Hz sine wave
	_, _ = f.Write([]byte("data"))
	_ = binary.Write(f, binary.LittleEndian, uint32(dataSize))
	for i := range numSamples {
		t := float64(i) / float64(sampleRate)
		sample := int16(math.MaxInt16 / 2 * math.Sin(2*math.Pi*freq*t))
		_ = binary.Write(f, binary.LittleEndian, sample)
	}
	return nil
}

func (m *MockBackend) AudioTranscription(ctx context.Context, in *pb.TranscriptRequest) (*pb.TranscriptResult, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	dst := in.GetDst()
	wavSR := 0
	dataLen := 0
	rms := 0.0

	if dst != "" {
		// #nosec G304 -- test-only mock backend reading the path core just staged
		if data, err := os.ReadFile(dst); err == nil {
			if len(data) >= 44 {
				wavSR = int(binary.LittleEndian.Uint32(data[24:28]))
				dataLen = int(binary.LittleEndian.Uint32(data[40:44]))

				// Compute RMS of the PCM payload (16-bit LE samples)
				pcm := data[44:]
				var sumSq float64
				nSamples := len(pcm) / 2
				for i := range nSamples {
					s := int16(pcm[2*i]) | int16(pcm[2*i+1])<<8
					v := float64(s)
					sumSq += v * v
				}
				if nSamples > 0 {
					rms = math.Sqrt(sumSq / float64(nSamples))
				}
			}
		}
	}

	xlog.Debug("AudioTranscription called", "dst", dst, "wav_sample_rate", wavSR, "data_len", dataLen, "rms", rms)

	text := fmt.Sprintf("transcribed: rms=%.1f samples=%d sr=%d", rms, dataLen/2, wavSR)
	return &pb.TranscriptResult{
		Text: text,
		Segments: []*pb.TranscriptSegment{
			{
				Id:     0,
				Start:  0,
				End:    3000,
				Text:   text,
				Tokens: []int32{1, 2, 3, 4, 5, 6},
			},
		},
	}, nil
}

func (m *MockBackend) TokenizeString(ctx context.Context, in *pb.PredictOptions) (*pb.TokenizationResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("TokenizeString called", "prompt_len", len(in.Prompt))
	// Approximate BPE: ~4 chars/token, minimum 1. Realistic enough for the
	// router's fitMessages to exercise the budget/rune-pretrim path with
	// recognisable counts that scale with input size.
	n := max((len(in.Prompt)+3)/4, 1)
	tokens := make([]int32, n)
	for i := range tokens {
		tokens[i] = int32(i + 1)
	}
	return &pb.TokenizationResponse{
		Length: int32(n),
		Tokens: tokens,
	}, nil
}

// TokenClassify marks every occurrence of the word SECRET, so specs can
// follow a token classification (NER) request end to end.
func (m *MockBackend) TokenClassify(ctx context.Context, in *pb.TokenClassifyRequest) (*pb.TokenClassifyResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	out := &pb.TokenClassifyResponse{}
	if i := strings.Index(in.Text, "SECRET"); i >= 0 {
		out.Entities = append(out.Entities, &pb.TokenClassifyEntity{
			EntityGroup: "SECRET", Start: int32(i), End: int32(i + len("SECRET")), Score: 1, Text: "SECRET",
		})
	}
	return out, nil
}

// AudioTransformStream echoes each audio frame back.
func (m *MockBackend) AudioTransformStream(stream pb.Backend_AudioTransformStreamServer) error {
	for {
		req, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if f := req.GetFrame(); f != nil {
			if err := stream.Send(&pb.AudioTransformFrameResponse{Pcm: f.AudioPcm}); err != nil {
				return err
			}
		}
	}
}

// Score implements deterministic marker-driven ranking for router e2e
// tests. The Score RPC receives the full rendered routing prompt (system
// prompt + chat envelope + user turn), and the system prompt by construction
// lists every policy label — so any keyword-against-prompt heuristic would
// match every candidate. Instead we look for an explicit `ROUTE_HINT=<label>`
// marker, which only appears when a test deliberately places one in a user
// message. The candidate whose extracted label equals the hint gets a large
// log-prob boost; all others stay at the base. With no hint, every candidate
// scores equally, softmax is uniform, and (with a sensible activation
// threshold) the router falls back.
func (m *MockBackend) Score(ctx context.Context, in *pb.ScoreRequest) (*pb.ScoreResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	if in.QuestionType == "systemone" {
		return mockDecision(ctx, in)
	}
	xlog.Debug("Score called", "candidates", len(in.Candidates))
	hint := extractRouteHint(in.Prompt)
	out := &pb.ScoreResponse{Candidates: make([]*pb.CandidateScore, len(in.Candidates))}
	for i, c := range in.Candidates {
		label := extractRouteLabel(c)
		// Base -5 (softmax ≈ 0.003), hint match +5 → 0 (softmax ≈ 0.99).
		logProb := -5.0
		if hint != "" && label == hint {
			logProb = 0.0
		}
		// num_tokens matches TokenizeString's heuristic so per-token mean
		// log-prob consumers see consistent values.
		nTok := max((len(c)+3)/4, 1)
		out.Candidates[i] = &pb.CandidateScore{
			LogProb:                 logProb,
			NumTokens:               int32(nTok),
			LengthNormalizedLogProb: logProb / float64(nTok),
		}
	}
	return out, nil
}

// extractRouteHint returns the label after the LAST occurrence of
// `ROUTE_HINT=` in the prompt, terminated by whitespace or end-of-string.
// Using the last occurrence makes the marker stable across long
// conversations: the *newest* user message's hint wins, mirroring how the
// router's fitMessages keeps the newest turn whole.
func extractRouteHint(prompt string) string {
	const key = "ROUTE_HINT="
	i := strings.LastIndex(prompt, key)
	if i < 0 {
		return ""
	}
	rest := prompt[i+len(key):]
	end := strings.IndexAny(rest, " \t\r\n<")
	if end < 0 {
		return rest
	}
	return rest[:end]
}

// extractRouteLabel returns the label inside `{"route": "<label>"}`. Returns
// "" on any shape it doesn't recognise — the caller treats that as a no-match.
func extractRouteLabel(candidate string) string {
	_, rest, ok := strings.Cut(candidate, `"route"`)
	if !ok {
		return ""
	}
	_, rest, ok = strings.Cut(rest, `"`)
	if !ok {
		return ""
	}
	label, _, ok := strings.Cut(rest, `"`)
	if !ok {
		return ""
	}
	return label
}

func (m *MockBackend) Detokenize(ctx context.Context, in *pb.DetokenizeRequest) (*pb.DetokenizeResponse, error) {
	xlog.Debug("Detokenize called", "tokens", in.Tokens)
	parts := make([]string, len(in.Tokens))
	for i, t := range in.Tokens {
		parts[i] = strconv.Itoa(int(t))
	}
	return &pb.DetokenizeResponse{
		Content: "detokenized: " + strings.Join(parts, " "),
	}, nil
}

func (m *MockBackend) Status(ctx context.Context, in *pb.HealthMessage) (*pb.StatusResponse, error) {
	xlog.Debug("Status called")
	return &pb.StatusResponse{
		State: pb.StatusResponse_READY,
		Memory: &pb.MemoryUsageData{
			Total: 1024 * 1024 * 100, // 100MB
			Breakdown: map[string]uint64{
				"mock": 1024 * 1024 * 50,
			},
		},
	}, nil
}

func (m *MockBackend) Detect(ctx context.Context, in *pb.DetectOptions) (*pb.DetectResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("Detect called", "src", in.Src)
	return &pb.DetectResponse{
		Detections: []*pb.Detection{
			{
				X:          10.0,
				Y:          20.0,
				Width:      100.0,
				Height:     200.0,
				Confidence: 0.95,
				ClassName:  "mocked_object",
			},
		},
	}, nil
}

func (m *MockBackend) StoresSet(ctx context.Context, in *pb.StoresSetOptions) (*pb.Result, error) {
	xlog.Debug("StoresSet called", "keys", len(in.Keys))
	return &pb.Result{
		Message: "Keys set successfully (mocked)",
		Success: true,
	}, nil
}

func (m *MockBackend) StoresDelete(ctx context.Context, in *pb.StoresDeleteOptions) (*pb.Result, error) {
	xlog.Debug("StoresDelete called", "keys", len(in.Keys))
	return &pb.Result{
		Message: "Keys deleted successfully (mocked)",
		Success: true,
	}, nil
}

func (m *MockBackend) StoresGet(ctx context.Context, in *pb.StoresGetOptions) (*pb.StoresGetResult, error) {
	xlog.Debug("StoresGet called", "keys", len(in.Keys))
	// Return mock keys and values
	keys := make([]*pb.StoresKey, len(in.Keys))
	values := make([]*pb.StoresValue, len(in.Keys))
	for i := range in.Keys {
		keys[i] = in.Keys[i]
		values[i] = &pb.StoresValue{
			Bytes: []byte(fmt.Sprintf("mocked_value_%d", i)),
		}
	}
	return &pb.StoresGetResult{
		Keys:   keys,
		Values: values,
	}, nil
}

func (m *MockBackend) StoresFind(ctx context.Context, in *pb.StoresFindOptions) (*pb.StoresFindResult, error) {
	xlog.Debug("StoresFind called", "topK", in.TopK)
	// Return mock similar keys
	keys := []*pb.StoresKey{
		{Floats: []float32{0.1, 0.2, 0.3}},
		{Floats: []float32{0.4, 0.5, 0.6}},
	}
	values := []*pb.StoresValue{
		{Bytes: []byte("mocked_value_1")},
		{Bytes: []byte("mocked_value_2")},
	}
	similarities := []float32{0.95, 0.85}
	return &pb.StoresFindResult{
		Keys:         keys,
		Values:       values,
		Similarities: similarities,
	}, nil
}

func (m *MockBackend) Rerank(ctx context.Context, in *pb.RerankRequest) (*pb.RerankResult, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("Rerank called", "query", in.Query, "documents", len(in.Documents))
	// Return mock reranking results
	results := make([]*pb.DocumentResult, len(in.Documents))
	for i, doc := range in.Documents {
		results[i] = &pb.DocumentResult{
			Index:          int32(i),
			Text:           doc,
			RelevanceScore: 0.9 - float32(i)*0.1, // Decreasing scores
		}
	}
	return &pb.RerankResult{
		Usage: &pb.Usage{
			TotalTokens:  int32(len(in.Documents) * 10),
			PromptTokens: int32(len(in.Documents) * 10),
		},
		Results: results,
	}, nil
}

func (m *MockBackend) GetMetrics(ctx context.Context, in *pb.MetricsRequest) (*pb.MetricsResponse, error) {
	xlog.Debug("GetMetrics called")
	return &pb.MetricsResponse{
		SlotId:                0,
		PromptJsonForSlot:     `{"prompt":"mocked"}`,
		TokensPerSecond:       10.0,
		TokensGenerated:       100,
		PromptTokensProcessed: 50,
	}, nil
}

func (m *MockBackend) VAD(ctx context.Context, in *pb.VADRequest) (*pb.VADResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	// A file upload arrives as a path. The mock does not decode it: a non-empty
	// file is one segment, an empty file is silence. Sample arrays keep the RMS path.
	if len(in.Audio) == 0 && in.GetDst() != "" {
		info, err := os.Stat(in.GetDst())
		if err != nil {
			return nil, err
		}
		if info.Size() == 0 {
			return &pb.VADResponse{}, nil
		}
		return &pb.VADResponse{Segments: []*pb.VADSegment{{Start: 0, End: 1}}}, nil
	}

	// Compute RMS of the received float32 audio to decide whether speech is present.
	var sumSq float64
	for _, s := range in.Audio {
		v := float64(s)
		sumSq += v * v
	}
	rms := 0.0
	if len(in.Audio) > 0 {
		rms = math.Sqrt(sumSq / float64(len(in.Audio)))
	}
	xlog.Debug("VAD called", "audio_length", len(in.Audio), "rms", rms)

	// If audio is near-silence, return no segments (no speech detected).
	if rms < 0.001 {
		return &pb.VADResponse{}, nil
	}

	// Audio has signal. Report the loud stretches as segments, so audio with
	// silence after the speech lets the realtime turn detector see the end of
	// the turn. Audio that is loud throughout is one segment over its whole
	// duration, as before.
	return &pb.VADResponse{Segments: mockVADSegments(in.Audio)}, nil
}

// mockVADSegments finds the loud stretches of 16 kHz float32 audio: 10 ms
// windows above a small RMS floor, with gaps under 200 ms merged.
func mockVADSegments(audio []float32) []*pb.VADSegment {
	const (
		rate     = 16000
		window   = rate / 100
		floor    = 0.01
		mergeGap = 20 // windows
	)
	var segs []*pb.VADSegment
	start, last := -1, -1 // window indexes of the open segment
	flush := func() {
		if start < 0 {
			return
		}
		segs = append(segs, &pb.VADSegment{
			Start: float32(start*window) / rate,
			End:   float32(min((last+1)*window, len(audio))) / rate,
		})
		start = -1
	}
	for w := 0; w*window < len(audio); w++ {
		chunk := audio[w*window : min((w+1)*window, len(audio))]
		var sumSq float64
		for _, v := range chunk {
			sumSq += float64(v) * float64(v)
		}
		if math.Sqrt(sumSq/float64(len(chunk))) < floor {
			continue
		}
		if start >= 0 && w-last > mergeGap {
			flush()
		}
		if start < 0 {
			start = w
		}
		last = w
	}
	flush()
	if len(segs) == 0 {
		// Faint audio above the overall floor but under the window floor.
		segs = append(segs, &pb.VADSegment{Start: 0, End: float32(len(audio)) / rate})
	}
	return segs
}

// Diarize returns a deterministic two-speaker layout that exercises the
// HTTP layer's normalisation: raw labels "5" and "2" should become
// SPEAKER_00 and SPEAKER_01 in first-seen order, the SPEAKER_00 totals
// should reflect two segments (1.0s + 1.5s = 2.5s), and IncludeText must
// gate the per-segment Text field.
func (m *MockBackend) Diarize(ctx context.Context, in *pb.DiarizeRequest) (*pb.DiarizeResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	xlog.Debug("Diarize called",
		"dst", in.Dst,
		"num_speakers", in.NumSpeakers,
		"include_text", in.IncludeText)

	seg := func(start, end float32, speaker, text string) *pb.DiarizeSegment {
		out := &pb.DiarizeSegment{Start: start, End: end, Speaker: speaker}
		if in.IncludeText {
			out.Text = text
		}
		return out
	}
	resp := &pb.DiarizeResponse{
		Segments: []*pb.DiarizeSegment{
			seg(0.0, 1.0, "5", "hello there"),
			seg(1.0, 2.0, "2", "general kenobi"),
			seg(2.0, 3.5, "5", "you are a bold one"),
		},
		NumSpeakers: 2,
		Duration:    3.5,
		Language:    in.Language,
	}
	// IncludeSounds gates the sound events; the mock always has a sound model.
	if in.IncludeSounds {
		resp.SoundsIncluded = true
		resp.Sounds = []*pb.DiarizeSound{
			{Start: 0.5, End: 1.25, Label: "Door", Confidence: 0.8},
			{Start: 2.0, End: 3.0, Label: "Applause", Confidence: 0.6},
		}
	}
	return resp, nil
}

func (m *MockBackend) AudioEncode(ctx context.Context, in *pb.AudioEncodeRequest) (*pb.AudioEncodeResult, error) {
	xlog.Debug("AudioEncode called", "pcm_len", len(in.PcmData), "sample_rate", in.SampleRate)
	// Return a single mock Opus frame per 960-sample chunk (20ms at 48kHz).
	numSamples := len(in.PcmData) / 2 // 16-bit samples
	frameSize := 960
	var frames [][]byte
	for offset := 0; offset+frameSize <= numSamples; offset += frameSize {
		// Minimal mock frame — just enough bytes to be non-empty.
		frames = append(frames, []byte{0xFC, 0xFF, 0xFE})
	}
	return &pb.AudioEncodeResult{
		Frames:          frames,
		SampleRate:      48000,
		SamplesPerFrame: int32(frameSize),
	}, nil
}

func (m *MockBackend) AudioDecode(ctx context.Context, in *pb.AudioDecodeRequest) (*pb.AudioDecodeResult, error) {
	xlog.Debug("AudioDecode called", "frames", len(in.Frames))
	// Return silent PCM (960 samples per frame at 48kHz, 16-bit LE).
	samplesPerFrame := 960
	totalSamples := len(in.Frames) * samplesPerFrame
	pcm := make([]byte, totalSamples*2)
	return &pb.AudioDecodeResult{
		PcmData:         pcm,
		SampleRate:      48000,
		SamplesPerFrame: int32(samplesPerFrame),
	}, nil
}

func (m *MockBackend) ModelMetadata(ctx context.Context, in *pb.ModelOptions) (*pb.ModelMetadataResponse, error) {
	xlog.Debug("ModelMetadata called", "model", in.Model)
	resp := &pb.ModelMetadataResponse{
		SupportsThinking: false,
		RenderedTemplate: "",
	}
	// A model file named *markers* reports the tool format a llama.cpp
	// autoparser detects for a Hermes-style template, for the load tests.
	if strings.Contains(in.Model, "markers") {
		resp.ToolFormat = &pb.ToolFormatMarkers{
			FormatType: "json_native", SectionStart: "<tool_call>", SectionEnd: "</tool_call>",
			NameField: "name", ArgsField: "arguments",
		}
	}
	return resp, nil
}

// voiceEmbedFromWAV reads a 16-bit LE mono WAV and returns a 2-d speaker
// embedding derived from the signed DC offset of the samples. A positive DC
// bias maps to one orthogonal unit vector, a negative bias to the other, so
// e2e tests can deterministically simulate two distinct "speakers" that
// survive resampling (DC is sample-rate independent). Near-zero DC maps to a
// neutral vector equidistant from both. Returns nil for unreadable audio.
func voiceEmbedFromWAV(path string) []float32 {
	data, err := os.ReadFile(path) // #nosec G304 -- test-only mock backend reading the path core just staged
	if err != nil || len(data) < 44 {
		return nil
	}
	pcm := data[44:]
	n := len(pcm) / 2
	if n == 0 {
		return nil
	}
	var sum float64
	for i := 0; i < n; i++ {
		s := int16(pcm[2*i]) | int16(pcm[2*i+1])<<8
		sum += float64(s)
	}
	mean := sum / float64(n)
	switch {
	case mean > 500:
		return []float32{1, 0}
	case mean < -500:
		return []float32{0, 1}
	default:
		return []float32{0.7071, 0.7071}
	}
}

// VoiceEmbed returns a deterministic 2-d speaker embedding for the audio clip.
// See voiceEmbedFromWAV for the (test-only) DC-offset discrimination scheme.
func (m *MockBackend) VoiceEmbed(ctx context.Context, in *pb.VoiceEmbedRequest) (*pb.VoiceEmbedResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	emb := voiceEmbedFromWAV(in.GetAudio())
	xlog.Debug("VoiceEmbed called", "audio", in.GetAudio(), "embedding", emb)
	if len(emb) == 0 {
		return &pb.VoiceEmbedResponse{}, nil
	}
	return &pb.VoiceEmbedResponse{Embedding: emb, Model: "mock-speaker"}, nil
}

// VoiceVerify compares two clips by cosine distance over their mock embeddings.
func (m *MockBackend) VoiceVerify(ctx context.Context, in *pb.VoiceVerifyRequest) (*pb.VoiceVerifyResponse, error) {
	if err := checkModelIdentity(in); err != nil {
		return nil, err
	}
	a := voiceEmbedFromWAV(in.GetAudio1())
	b := voiceEmbedFromWAV(in.GetAudio2())
	dist := float32(1)
	if len(a) == 2 && len(b) == 2 {
		dist = 1 - (a[0]*b[0] + a[1]*b[1]) // both unit vectors
	}
	threshold := in.GetThreshold()
	if threshold == 0 {
		threshold = 0.25
	}
	xlog.Debug("VoiceVerify called", "distance", dist, "threshold", threshold)
	return &pb.VoiceVerifyResponse{
		Verified:  dist <= threshold,
		Distance:  dist,
		Threshold: threshold,
		Model:     "mock-speaker",
	}, nil
}

// With MOCK_BACKEND_PRINT_REQUESTS the backend prints what it receives, as a
// backend with a verbose setting does.
var printRequests = os.Getenv("MOCK_BACKEND_PRINT_REQUESTS") != "" //nolint:forbidigo // a separate process, which gets its settings from the environment

func printRequest(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if printRequests {
		fmt.Fprintln(os.Stderr, "request", info.FullMethod, req)
		fmt.Println("request", info.FullMethod, req)
	}
	return handler(ctx, req)
}

type printingStream struct{ grpc.ServerStream }

func (s printingStream) RecvMsg(m any) error {
	err := s.ServerStream.RecvMsg(m)
	if err == nil {
		fmt.Fprintln(os.Stderr, "stream request", m)
		fmt.Println("stream request", m)
	}
	return err
}

func printStreamRequests(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if printRequests {
		ss = printingStream{ss}
	}
	return handler(srv, ss)
}

func main() {
	xlog.SetLogger(xlog.NewLogger(xlog.LogLevel(os.Getenv("LOCALAI_LOG_LEVEL")), os.Getenv("LOCALAI_LOG_FORMAT")))

	flag.Parse()

	lis, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("failed to listen: %v", err)
	}

	s := grpc.NewServer(
		grpc.MaxRecvMsgSize(50*1024*1024), // 50MB
		grpc.MaxSendMsgSize(50*1024*1024), // 50MB
		grpc.ChainUnaryInterceptor(printRequest),
		grpc.ChainStreamInterceptor(printStreamRequests),
	)
	pb.RegisterBackendServer(s, &MockBackend{})

	xlog.Info("Mock gRPC Server listening", "address", lis.Addr())
	if err := s.Serve(lis); err != nil {
		log.Fatalf("failed to serve: %v", err)
	}
}
