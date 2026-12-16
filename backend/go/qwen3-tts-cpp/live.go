package main

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
)

var CppTTSLive func(lang, instruct, speaker string, refSamples unsafe.Pointer, refN int,
	refText string, seed int64, temperature float32, topK int64, topP, repPen float32, maxNew int64,
	nextText, audio, user uintptr) int

var liveOnce sync.Once
var liveTextCB, liveAudioCB uintptr

// Native synthesis invokes both callbacks synchronously on its worker thread.
// The backend model lock and streamMu permit only one active native utterance.
var liveRecv func() (*pb.TTSRequest, error)
var liveSend func([]byte) error
var liveText []byte
var liveError error
var liveInput liveInputState

func nextLiveText(_ uintptr, textOut unsafe.Pointer, sizeOut unsafe.Pointer) uintptr {
	if liveInput == liveInputEnded {
		return 0
	}
	if liveInput == liveInputFailed {
		return ^uintptr(0)
	}
	req, err := liveRecv()
	if err == io.EOF {
		liveInput, _ = reduceLiveInput(liveInput, liveInputEOF)
		return 0
	}
	if err != nil {
		liveError = err
		liveInput, _ = reduceLiveInput(liveInput, liveInputError)
		return ^uintptr(0)
	}
	liveInput, _ = reduceLiveInput(liveInput, liveInputChunk)
	liveText = append(liveText[:0], []byte(req.Text)...)
	if len(liveText) == 0 {
		liveText = append(liveText, 0)
	}
	*(*unsafe.Pointer)(textOut) = unsafe.Pointer(&liveText[0])
	*(*uintptr)(sizeOut) = uintptr(len(req.Text))
	return 1
}
func sendLiveAudio(samples *float32, n int32, _ uintptr) uintptr {
	if n <= 0 {
		return 1
	}
	pcm := floatToPCM16LE(unsafe.Slice(samples, int(n)))
	if err := liveSend(pcm); err != nil {
		liveError = err
		liveInput, _ = reduceLiveInput(liveInput, liveInputError)
		return 0
	}
	return 1
}

// liveRefText returns the reference transcript to pass to incremental
// synthesis. qwentts.cpp rejects ICL references in incremental mode, so a
// transcript is an error unless the model opts into speaker-embedding cloning
// with live_reference_mode:speaker_embedding, in which case it is dropped and
// only the reference audio is used. The non-live paths keep the transcript.
func liveRefText(refText, mode string) (string, error) {
	if refText == "" {
		return "", nil
	}
	if mode == liveReferenceSpeakerEmbedding {
		xlog.Debug("qwen3-tts: live input ignores ref_text; cloning from the reference audio speaker embedding",
			"option", "live_reference_mode:speaker_embedding")
		return "", nil
	}
	return "", fmt.Errorf("qwen3-tts: incremental input does not support ref_text; " +
		"use a speaker or reference audio without a transcript, or set the model option " +
		"live_reference_mode:speaker_embedding to ignore the transcript on the live path " +
		"(lower cloning fidelity)")
}

func (q *Qwen3TtsCpp) TTSLive(ctx context.Context, recv func() (*pb.TTSRequest, error), send func([]byte) error) error {
	req, err := recv()
	if err != nil {
		return err
	}
	lang, instruct, speaker, refText, ref, s, err := q.resolveRequest(req)
	if err != nil {
		return err
	}
	refText, err = liveRefText(refText, q.opts.liveReferenceMode)
	if err != nil {
		return err
	}
	if CppTTSLive == nil {
		return fmt.Errorf("qwen3-tts: incremental synthesis unavailable in native library")
	}
	if q.maxBatch.Load() > 1 {
		// qt's incremental mode requires a max_batch=1 context: a producer
		// blocked on text owns the compute worker (qwentts docs/INCREMENTAL.md).
		return fmt.Errorf("qwen3-tts: incremental synthesis (TTSLive) requires max_batch=1; this model is loaded with max_batch=%d", q.maxBatch.Load())
	}
	if err := send(wavHeader24k()); err != nil {
		return err
	}
	liveOnce.Do(func() { liveTextCB = purego.NewCallback(nextLiveText); liveAudioCB = purego.NewCallback(sendLiveAudio) })
	streamMu.Lock()
	defer streamMu.Unlock()
	first := req.Text != ""
	liveRecv = func() (*pb.TTSRequest, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if first {
			first = false
			return req, nil
		}
		return recv()
	}
	liveSend = func(b []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return send(b)
	}
	liveError = nil
	liveInput = liveInputOpen
	defer func() { liveRecv = nil; liveSend = nil; liveText = nil; liveError = nil }()
	var refPtr unsafe.Pointer
	if len(ref) > 0 {
		refPtr = unsafe.Pointer(&ref[0])
	}
	rc := CppTTSLive(lang, instruct, speaker, refPtr, len(ref), refText, s.seed, s.temperature, int64(s.topK), s.topP, s.repPen, int64(s.maxNew), liveTextCB, liveAudioCB, 0)
	runtime.KeepAlive(ref)
	runtime.KeepAlive(liveText)
	if liveError != nil {
		return liveError
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if rc != 0 {
		return fmt.Errorf("qwen3-tts: incremental synthesis failed (rc=%d)", rc)
	}
	return nil
}
