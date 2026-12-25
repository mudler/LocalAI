package schema_test

import (
	"encoding/json"

	. "github.com/mudler/LocalAI/core/schema"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Transcription word JSON", func() {
	It("writes each verbose_json word under the word key", func() {
		// OpenAI returns words as {"word", "start", "end"} and the
		// official SDKs read the word from "word".
		res := TranscriptionResultSeconds{
			Text:     "hello world",
			Words:    []TranscriptionWordSeconds{{Start: 0, End: 0.5, Text: "hello"}},
			Segments: []TranscriptionSegmentSeconds{{Text: "hello world", Words: []TranscriptionWordSeconds{{Start: 0.5, End: 1, Text: "world"}}}},
		}
		b, err := json.Marshal(res)
		Expect(err).ToNot(HaveOccurred())
		var out struct {
			Words    []map[string]any `json:"words"`
			Segments []struct {
				Words []map[string]any `json:"words"`
			} `json:"segments"`
		}
		Expect(json.Unmarshal(b, &out)).To(Succeed())
		Expect(out.Words).To(HaveLen(1))
		Expect(out.Words[0]).To(HaveKeyWithValue("word", "hello"))
		Expect(out.Words[0]).To(HaveKeyWithValue("text", "hello"))
		Expect(out.Words[0]).To(HaveKeyWithValue("start", 0.0))
		Expect(out.Words[0]).To(HaveKeyWithValue("end", 0.5))
		Expect(out.Segments).To(HaveLen(1))
		Expect(out.Segments[0].Words[0]).To(HaveKeyWithValue("word", "world"))
	})

	It("still omits an empty speaker", func() {
		b, err := json.Marshal(TranscriptionWordSeconds{Start: 1, End: 2, Text: "hi"})
		Expect(err).ToNot(HaveOccurred())
		Expect(string(b)).ToNot(ContainSubstring("speaker"))
	})
})
