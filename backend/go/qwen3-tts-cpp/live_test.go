package main

import (
	"context"
	"errors"
	"fmt"
	. "github.com/onsi/ginkgo/v2"
	"io"
	"reflect"
	"strings"
	"unsafe"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = Describe("TTSLiveAdapter", func() {
	It("preserves the live synthesis contract", func() {
		old := CppTTSLive
		defer func() { CppTTSLive = old }()
		var got []string
		CppTTSLive = func(_, _, _ string, _ unsafe.Pointer, _ int, _ string, _ int64, _ float32, _ int64, _, _ float32, _ int64, _, _, _ uintptr) int {
			for {
				var text unsafe.Pointer
				var size uintptr
				result := nextLiveText(0, unsafe.Pointer(&text), unsafe.Pointer(&size))
				if result == 0 {
					return 0
				}
				if result != 1 {
					return 1
				}
				got = append(got, string(unsafe.Slice((*byte)(text), int(size))))
				samples := []float32{0.1, 0.2}
				if sendLiveAudio(&samples[0], 2, 0) == 0 {
					return 2
				}
			}
		}
		input := []*pb.TTSRequest{{Text: "early "}, {Text: "late"}}
		chunks := 0
		err := (&Qwen3TtsCpp{}).TTSLive(context.Background(), func() (*pb.TTSRequest, error) {
			if len(input) == 0 {
				return nil, io.EOF
			}
			r := input[0]
			input = input[1:]
			return r, nil
		}, func([]byte) error { chunks++; return nil })
		if err != nil {
			Fail(fmt.Sprint(err))
		}
		if !reflect.DeepEqual(got, []string{"early ", "late"}) || chunks != 3 {
			Fail(fmt.Sprintf("input=%v chunks=%d", got, chunks))
		}
		// A downstream failure must stop the native callback and preserve the exact
		// error, rather than reporting successful synthesis or consuming more input.
		boom := errors.New("audio consumer failed")
		chunks = 0
		err = (&Qwen3TtsCpp{}).TTSLive(context.Background(), func() (*pb.TTSRequest, error) { return &pb.TTSRequest{Text: "text"}, nil }, func([]byte) error {
			chunks++
			if chunks > 1 {
				return boom
			}
			return nil
		})
		if !errors.Is(err, boom) {
			Fail(fmt.Sprint(err))
		}
	})
})

var _ = Describe("TTSLive reference transcript", func() {
	var old func(lang, instruct, speaker string, refSamples unsafe.Pointer, refN int,
		refText string, seed int64, temperature float32, topK int64, topP, repPen float32, maxNew int64,
		nextText, audio, user uintptr) int
	var calls int
	var gotRefText string
	BeforeEach(func() {
		old = CppTTSLive
		calls, gotRefText = 0, "unset"
		CppTTSLive = func(_, _, _ string, _ unsafe.Pointer, _ int, refText string, _ int64, _ float32, _ int64, _, _ float32, _ int64, _, _, _ uintptr) int {
			calls++
			gotRefText = refText
			return 0
		}
	})
	AfterEach(func() { CppTTSLive = old })

	run := func(q *Qwen3TtsCpp, params map[string]string) error {
		sent := false
		return q.TTSLive(context.Background(), func() (*pb.TTSRequest, error) {
			if sent {
				return nil, io.EOF
			}
			sent = true
			return &pb.TTSRequest{Text: "hi", Params: params}, nil
		}, func([]byte) error { return nil })
	}

	It("fails with a transcript by default and names the option", func() {
		err := run(&Qwen3TtsCpp{}, map[string]string{"ref_text": "reference words"})
		if err == nil || !strings.Contains(err.Error(), "live_reference_mode:speaker_embedding") {
			Fail(fmt.Sprint(err))
		}
		if calls != 0 {
			Fail("native synthesis must not run")
		}
	})
	It("drops the transcript in speaker_embedding mode", func() {
		q := &Qwen3TtsCpp{opts: loadOptions{liveReferenceMode: liveReferenceSpeakerEmbedding}}
		if err := run(q, map[string]string{"ref_text": "reference words"}); err != nil {
			Fail(fmt.Sprint(err))
		}
		if calls != 1 || gotRefText != "" {
			Fail(fmt.Sprintf("calls=%d refText=%q", calls, gotRefText))
		}
	})
	It("runs unchanged without a transcript", func() {
		if err := run(&Qwen3TtsCpp{}, nil); err != nil {
			Fail(fmt.Sprint(err))
		}
		if calls != 1 || gotRefText != "" {
			Fail(fmt.Sprintf("calls=%d refText=%q", calls, gotRefText))
		}
	})
})
