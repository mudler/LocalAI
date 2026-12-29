package main

import (
	"encoding/json"
	"fmt"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// event is one entry of what tinyasr_session_push / finish return. Partial
// events are dropped: the live interface carries final text only.
type event struct {
	Type  string  `json:"type"`
	Words []word  `json:"words"`
	P     float64 `json:"p"`
}

// eouThreshold is where the library itself says the sentence ends.
const eouThreshold = 0.5

// liveSession is one tinyasr_session and the text it has committed.
type liveSession struct {
	ptr  uintptr
	text strings.Builder
}

func (m *model) newSession(cfg *pb.TranscriptLiveConfig) (*liveSession, error) {
	if sr := cfg.GetSampleRate(); sr != 0 && sr != sampleRate {
		return nil, status.Errorf(codes.InvalidArgument,
			"tinyasr: unsupported live sample_rate %d (only %d)", sr, sampleRate)
	}
	lang := m.languageFor(cfg.GetLanguage())
	errBuf := make([]byte, errBufSize)
	ptr := cSessionNew(m.ptr, lang, 0, m.beam, 0, errBuf, uintptr(len(errBuf)))
	if ptr == 0 {
		return nil, m.languageError(lang, cString(errBuf))
	}
	return &liveSession{ptr: ptr}, nil
}

// response turns the events of one library call into one live response, or nil
// when there is nothing final in them.
func (s *liveSession) response(doc string) (*pb.TranscriptLiveResponse, error) {
	var events []event
	if err := json.Unmarshal([]byte(doc), &events); err != nil {
		return nil, fmt.Errorf("tinyasr: decode events: %w", err)
	}
	resp := &pb.TranscriptLiveResponse{}
	for _, e := range events {
		switch e.Type {
		case "commit":
			resp.Delta += appendText(&s.text, e.Words)
			resp.Words = append(resp.Words, protoWords(e.Words)...)
		case "eou":
			resp.Eou = resp.Eou || e.P > eouThreshold
		}
	}
	if resp.Delta == "" && !resp.Eou {
		return nil, nil
	}
	return resp, nil
}

// AudioTranscriptionLive runs one streaming session over the audio fed by the
// caller. A config after the first message starts a new session. The caller
// cancels by closing the request channel.
func (t *TinyASR) AudioTranscriptionLive(in <-chan *pb.TranscriptLiveRequest, out chan<- *pb.TranscriptLiveResponse) error {
	defer close(out)

	m, err := t.acquire()
	if err != nil {
		return err
	}
	defer m.release()

	first, ok := <-in
	if !ok {
		return nil
	}
	if first.GetConfig() == nil {
		return status.Error(codes.InvalidArgument, "tinyasr: first live message must carry a config")
	}
	s, err := m.newSession(first.GetConfig())
	if err != nil {
		return err
	}
	// s is replaced on a new config; free the one that is current at the end.
	defer func() { cSessionFree(s.ptr) }()

	out <- &pb.TranscriptLiveResponse{Ready: true}

	send := func(doc string) error {
		resp, err := s.response(doc)
		if resp != nil {
			out <- resp
		}
		return err
	}
	for req := range in {
		switch p := req.GetPayload().(type) {
		case *pb.TranscriptLiveRequest_Config:
			next, err := m.newSession(p.Config)
			if err != nil {
				return err
			}
			cSessionFree(s.ptr)
			s = next
		case *pb.TranscriptLiveRequest_Audio:
			for pcm := p.Audio.GetPcm(); len(pcm) > 0; {
				n := min(len(pcm), chunkSamples)
				if err := send(cSessionPush(s.ptr, pcm[:n], uintptr(n))); err != nil {
					return err
				}
				pcm = pcm[n:]
			}
		}
	}
	if err := send(cSessionFinish(s.ptr)); err != nil {
		return err
	}
	out <- &pb.TranscriptLiveResponse{FinalResult: &pb.TranscriptResult{
		Text: s.text.String(),
	}}
	return nil
}
