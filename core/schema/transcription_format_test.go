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
		Expect(out).To(Equal("\n\n1\n01:05:03,250 --> 01:05:07,500\nhello"))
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
})
