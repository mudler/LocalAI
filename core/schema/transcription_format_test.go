package schema_test

import (
	"time"

	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("TranscriptionResponse", func() {
	// A segment past the first hour of the audio: 1h05m03.250s to 1h05m07.500s.
	start := time.Hour + 5*time.Minute + 3250*time.Millisecond
	end := time.Hour + 5*time.Minute + 7500*time.Millisecond
	tr := &schema.TranscriptionResult{
		Segments: []schema.TranscriptionSegment{{Start: start, End: end, Text: " hello "}},
	}

	It("keeps the minutes of an SRT timestamp under 60 past the first hour", func() {
		out := schema.TranscriptionResponse(tr, schema.TranscriptionResponseFormatSrt)
		Expect(out).To(Equal("1\n01:05:03,250 --> 01:05:07,500\nhello"))
	})

	It("keeps the minutes of a VTT timestamp under 60 past the first hour", func() {
		out := schema.TranscriptionResponse(tr, schema.TranscriptionResponseFormatVtt)
		Expect(out).To(Equal("WEBVTT\n\n01:05:03.250 --> 01:05:07.500\nhello\n"))
	})

	// Some backends return only the text, without segments: llama-cpp audio
	// models, and localai-proxy when the upstream sends plain JSON.
	It("returns the text for the plain-text format when there are no segments", func() {
		textOnly := &schema.TranscriptionResult{Text: "hello world"}
		out := schema.TranscriptionResponse(textOnly, schema.TranscriptionResponseFormatText)
		Expect(out).To(Equal("hello world"))
	})

	// Two segments, the way whisper returns a short recording.
	two := &schema.TranscriptionResult{
		Text: "hello world",
		Segments: []schema.TranscriptionSegment{
			{Start: 0, End: time.Second, Text: " hello"},
			{Start: time.Second, End: 2 * time.Second, Text: " world"},
		},
	}

	It("does not start the plain-text format with a newline", func() {
		out := schema.TranscriptionResponse(two, schema.TranscriptionResponseFormatText)
		Expect(out).To(Equal("hello\nworld"))
	})

	It("starts an SRT file with the number of its first cue", func() {
		out := schema.TranscriptionResponse(two, schema.TranscriptionResponseFormatSrt)
		Expect(out).To(Equal("1\n00:00:00,000 --> 00:00:01,000\nhello\n\n2\n00:00:01,000 --> 00:00:02,000\nworld"))
	})
})
