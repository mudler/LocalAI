package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/voicerecognition"
	"github.com/mudler/LocalAI/core/trace"
	grpcPkg "github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/sound"
	"github.com/mudler/xlog"
)

// LiveTranscriptionEvent is one streamed event from a live (bidirectional)
// transcription session. Delta/Eou/Eob/Words arrive as the user speaks; Final
// is set exactly once, on the terminal event after Close flushes the decode
// tail. Eou means the model judged the user yielded the turn; Eob means a
// backchannel ("uh-huh") ended — callers must NOT treat Eob as a turn
// boundary.
type LiveTranscriptionEvent struct {
	Delta    string
	Eou      bool
	Eob      bool
	Words    []schema.TranscriptionWord
	Speakers []LiveSpeakerSegment
	Sounds   []LiveSoundEvent
	Final    *schema.TranscriptionResult
}

// LiveSpeakerSegment is one closed speaker segment from a companion
// diarization/scene stream running alongside live transcription. Start/End
// are stream-relative seconds (mapped from the backend's nanoseconds).
type LiveSpeakerSegment struct {
	Speaker string
	// Name is the registered speaker name the backend matched, empty when the
	// speaker is unknown.
	Name  string
	Start float64
	End   float64
}

// LiveSoundEvent is one closed sound event from a companion sound/scene
// stream running alongside live transcription. Start/End are stream-relative
// seconds (mapped from the backend's nanoseconds).
type LiveSoundEvent struct {
	Label string
	Index int
	Peak  float32
	Start float64
	End   float64
}

// LiveTranscriptionSession is a handle on an open live transcription stream.
// Feed pushes 16 kHz mono float PCM; Close signals end-of-audio, waits for
// the backend's terminal Final event to be delivered, and releases the
// stream.
type LiveTranscriptionSession interface {
	Feed(pcm []float32) error
	Close() error
}

// liveCloseDrainTimeout bounds how long Close waits for the backend to flush
// the decode tail before force-cancelling the stream. Finalize is one short
// engine call, but a decode that fell behind real time must first work
// through its backlog of fed audio, so on a busy host this can be reached.
// A variable so tests can shorten it.
var liveCloseDrainTimeout = 10 * time.Second

// ErrLiveTranscriptIncomplete is returned by Close when the stream ended
// without the backend's terminal Final event: the decode did not finish
// within liveCloseDrainTimeout and was cancelled, or the stream ended early.
// The deltas delivered before that cover only part of the fed audio, so a
// caller must not use them as the whole transcript.
var ErrLiveTranscriptIncomplete = errors.New("live transcription: stream ended before the final transcript")

type liveTranscriptionSession struct {
	stream    grpcPkg.AudioTranscriptionLiveClient
	cancel    context.CancelFunc
	recvDone  chan struct{}
	recvErr   error // written by the recv goroutine before recvDone closes
	gotFinal  bool  // written by the recv goroutine before recvDone closes
	closeOnce sync.Once
	closeErr  error
	trace     *liveTraceState // nil when tracing was disabled at open
	release   func()
}

func (s *liveTranscriptionSession) Feed(pcm []float32) error {
	s.trace.addPCM(pcm)
	return s.stream.Send(&proto.TranscriptLiveRequest{
		Payload: &proto.TranscriptLiveRequest_Audio{Audio: &proto.TranscriptLiveAudio{Pcm: pcm}},
	})
}

func (s *liveTranscriptionSession) Close() error {
	s.closeOnce.Do(func() {
		err := s.stream.CloseSend()
		timedOut := false
		select {
		case <-s.recvDone:
		case <-time.After(liveCloseDrainTimeout):
			xlog.Warn("live transcription: backend did not finalize in time; cancelling stream",
				"timeout", liveCloseDrainTimeout)
			timedOut = true
			s.cancel()
			<-s.recvDone
		}
		s.cancel()
		if err == nil {
			err = s.recvErr
		}
		// Without the Final event the stream stopped before the backend
		// decoded all of the fed audio. The cancel above hides that from
		// recvErr (a cancelled stream is not "unexpected"), so report it
		// here: otherwise the caller takes a truncated transcript, or an
		// empty one, for the whole turn.
		if !s.gotFinal {
			switch {
			case timedOut:
				err = fmt.Errorf("%w: backend did not finalize within %s", ErrLiveTranscriptIncomplete, liveCloseDrainTimeout)
			case err != nil:
				err = fmt.Errorf("%w: %w", ErrLiveTranscriptIncomplete, err)
			default:
				err = ErrLiveTranscriptIncomplete
			}
		}
		s.closeErr = err
		s.trace.record(err)
		s.release()
	})
	return s.closeErr
}

// liveSampleRate is the PCM rate of a live transcription session, fixed by
// the session config sent in ModelTranscriptionLive.
const liveSampleRate = 16000

// liveTraceState accumulates what the per-turn backend trace needs while a
// live session runs: a bounded copy of the fed PCM for the audio snippet,
// the decode outputs, and timing. One trace is recorded at Close — the live
// path never touches the unary transcription wrapper, so without this a
// streaming-only pipeline produced no transcription traces at all. Feed and
// the recv goroutine run concurrently; mu guards the accumulators.
type liveTraceState struct {
	appConfig *config.ApplicationConfig
	modelName string
	backend   string
	language  string
	started   time.Time
	traceID   string

	mu          sync.Mutex
	pcm         []byte // first trace.MaxSnippetSeconds of fed audio, int16 LE
	fedSamples  int    // ALL samples fed, beyond the snippet cap
	deltaEvents int
	eouEvents   int
	eobEvents   int
	finalText   string
}

func newLiveTraceState(ctx context.Context, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, language string) *liveTraceState {
	if !appConfig.EnableTracing || !privacy.Allows(ctx, privacy.StoreTrace) {
		return nil
	}
	trace.InitBackendTracingIfEnabled(appConfig.TracingMaxItems, appConfig.TracingMaxBodyBytes)
	started := time.Now()
	return &liveTraceState{
		appConfig: appConfig,
		modelName: modelConfig.Name,
		backend:   modelConfig.Backend,
		language:  language,
		started:   started,
		traceID:   trace.BeginBackendTrace(trace.BackendTrace{Timestamp: started, Type: trace.BackendTraceTranscription, ModelName: modelConfig.Name, Backend: modelConfig.Backend, Summary: "live transcription"}),
	}
}

func (ts *liveTraceState) addPCM(pcm []float32) {
	if ts == nil {
		return
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.fedSamples += len(pcm)
	maxBytes := trace.MaxSnippetSeconds * liveSampleRate * 2
	if room := (maxBytes - len(ts.pcm)) / 2; room > 0 {
		if len(pcm) > room {
			pcm = pcm[:room]
		}
		ts.pcm = append(ts.pcm, sound.Float32sToInt16LEBytes(pcm)...)
	}
}

func (ts *liveTraceState) observe(ev LiveTranscriptionEvent) {
	if ts == nil {
		return
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ev.Delta != "" {
		ts.deltaEvents++
	}
	if ev.Eou {
		ts.eouEvents++
	}
	if ev.Eob {
		ts.eobEvents++
	}
	if ev.Final != nil {
		ts.finalText = ev.Final.Text
	}
}

func (ts *liveTraceState) record(closeErr error) {
	if ts == nil || !ts.appConfig.EnableTracing {
		return
	}
	ts.mu.Lock()
	data := map[string]any{
		"source":       "live_stream",
		"language":     ts.language,
		"result_text":  ts.finalText,
		"eou_events":   ts.eouEvents,
		"eob_events":   ts.eobEvents,
		"delta_events": ts.deltaEvents,
	}
	if snippet := trace.AudioSnippetFromPCM(ts.pcm, liveSampleRate, ts.fedSamples*2, ts.appConfig.TracingMaxBodyBytes); snippet != nil {
		maps.Copy(data, snippet)
	}
	summary := "live -> " + ts.finalText
	ts.mu.Unlock()

	bt := trace.BackendTrace{
		ID:        ts.traceID,
		Timestamp: ts.started,
		Duration:  time.Since(ts.started),
		Type:      trace.BackendTraceTranscription,
		ModelName: ts.modelName,
		Backend:   ts.backend,
		Summary:   trace.TruncateString(summary, 200),
		Data:      data,
	}
	if closeErr != nil {
		bt.Error = closeErr.Error()
	}
	trace.RecordBackendTrace(bt)
}

// LiveOption tunes a live transcription session.
type LiveOption func(*liveOptions)

type liveOptions struct {
	knownVoices []voicerecognition.KnownVoice
}

// WithKnownVoices gives the backend the registered voices it may use to name
// the speakers it detects. Backends without speaker identification ignore them.
func WithKnownVoices(v []voicerecognition.KnownVoice) LiveOption {
	return func(o *liveOptions) { o.knownVoices = v }
}

// liveConfigProto builds the first message of a live session.
func liveConfigProto(language string, o liveOptions) *proto.TranscriptLiveConfig {
	cfg := &proto.TranscriptLiveConfig{Language: language, SampleRate: liveSampleRate}
	for _, v := range o.knownVoices {
		cfg.KnownVoices = append(cfg.KnownVoices, &proto.KnownVoice{Id: v.ID, Name: v.Name, Embedding: v.Embedding, Model: v.Model, EncoderFamily: v.Family, EncoderWeights: v.Weights})
	}
	return cfg
}

// ModelTranscriptionLive loads the transcription backend, opens the
// bidirectional AudioTranscriptionLive RPC, sends the session config, and
// BLOCKS until the backend's ready ack. A grpcerrors.
// IsLiveTranscriptionUnsupported error means the backend (or the loaded
// model) cannot do live transcription and the caller should degrade to the
// unary/file path. After a successful return, onEvent is invoked from a
// background goroutine — in order, one event at a time — for every response
// the backend streams, ending with the Final event triggered by Close.
func ModelTranscriptionLive(ctx context.Context, language string,
	ml *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig,
	onEvent func(LiveTranscriptionEvent), opts ...LiveOption) (LiveTranscriptionSession, error) {

	lo := liveOptions{}
	for _, f := range opts {
		f(&lo)
	}

	transcriptionModel, err := loadTranscriptionModel(ctx, ml, modelConfig, appConfig)
	if err != nil {
		return nil, err
	}
	lo.knownVoices = compatiblePortableVoices(ctx, transcriptionModel, lo.knownVoices)
	release, err := AcquireGlobalBackendSlot()
	if err != nil {
		return nil, err
	}

	// The derived cancel out-lives this call inside the session: Close uses
	// it to unwind the stream (and, in embed mode, the server-side recv
	// pump, which only stops on send-close or context cancellation).
	streamCtx, cancel := context.WithCancel(ctx)
	stream, err := transcriptionModel.AudioTranscriptionLive(streamCtx)
	if err != nil {
		cancel()
		release()
		return nil, err
	}

	fail := func(err error) (LiveTranscriptionSession, error) {
		_ = stream.CloseSend()
		cancel()
		release()
		return nil, err
	}

	if err := stream.Send(&proto.TranscriptLiveRequest{
		Payload: &proto.TranscriptLiveRequest_Config{Config: liveConfigProto(language, lo)},
	}); err != nil {
		return fail(err)
	}

	// Ready-ack contract: the backend answers a successful open with a
	// {ready:true} response before any transcript data; unsupported
	// backends surface Unimplemented here instead.
	ack, err := stream.Recv()
	if err != nil {
		return fail(err)
	}
	if !ack.GetReady() {
		return fail(fmt.Errorf("live transcription: backend %q broke the ready-ack contract (first response carried data)", modelConfig.Backend))
	}

	s := &liveTranscriptionSession{
		stream:   stream,
		cancel:   cancel,
		recvDone: make(chan struct{}),
		trace:    newLiveTraceState(ctx, modelConfig, appConfig, language),
		release:  release,
	}

	go s.recvLoop(streamCtx, onEvent)

	return s, nil
}

// recvLoop delivers the backend's responses to onEvent, in order, until the
// stream ends, then closes recvDone. It records whether the terminal Final
// event arrived, which Close needs to tell a finished decode from a cut one.
func (s *liveTranscriptionSession) recvLoop(streamCtx context.Context, onEvent func(LiveTranscriptionEvent)) {
	defer close(s.recvDone)
	for {
		resp, err := s.stream.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) && streamCtx.Err() == nil {
				xlog.Warn("live transcription stream ended unexpectedly", "error", err)
				s.recvErr = err
			}
			return
		}
		ev := liveEventFromProto(resp)
		if ev.Delta == "" && !ev.Eou && !ev.Eob && len(ev.Words) == 0 && ev.Final == nil {
			continue // duplicate ready ack / keep-alive: nothing to deliver
		}
		if ev.Final != nil {
			s.gotFinal = true
		}
		s.trace.observe(ev)
		onEvent(ev)
	}
}

func liveEventFromProto(r *proto.TranscriptLiveResponse) LiveTranscriptionEvent {
	ev := LiveTranscriptionEvent{
		Delta: r.GetDelta(),
		Eou:   r.GetEou(),
		Eob:   r.GetEob(),
	}
	for _, w := range r.GetWords() {
		ev.Words = append(ev.Words, schema.TranscriptionWord{
			Start:      time.Duration(w.Start),
			End:        time.Duration(w.End),
			Text:       w.Text,
			Speaker:    w.Speaker,
			Confidence: w.Confidence,
		})
	}
	for _, s := range r.GetSpeakers() {
		ev.Speakers = append(ev.Speakers, LiveSpeakerSegment{
			Speaker: s.GetSpeaker(),
			Name:    s.GetName(),
			Start:   time.Duration(s.GetStart()).Seconds(),
			End:     time.Duration(s.GetEnd()).Seconds(),
		})
	}
	for _, s := range r.GetSounds() {
		ev.Sounds = append(ev.Sounds, LiveSoundEvent{
			Label: s.GetLabel(),
			Index: int(s.GetIndex()),
			Peak:  s.GetPeak(),
			Start: time.Duration(s.GetStart()).Seconds(),
			End:   time.Duration(s.GetEnd()).Seconds(),
		})
	}
	if r.GetFinalResult() != nil {
		ev.Final = transcriptResultFromProto(r.GetFinalResult())
	}
	return ev
}
