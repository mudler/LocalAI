package openai

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("resolveTranscriptionDiarize", func() {
	// Python requests sends False as "False", and curl users write 0; both
	// must turn diarization off the same way "false" does.
	for _, v := range []string{"false", "False", "FALSE", "0", "f"} {
		It("turns diarization off for "+v, func() {
			Expect(resolveTranscriptionDiarize(v)).To(BeFalse())
		})
	}

	for _, v := range []string{"true", "True", "1"} {
		It("turns diarization on for "+v, func() {
			Expect(resolveTranscriptionDiarize(v)).To(BeTrue())
		})
	}

	It("keeps diarization on when the field is absent or not a bool", func() {
		Expect(resolveTranscriptionDiarize("")).To(BeTrue())
		Expect(resolveTranscriptionDiarize("maybe")).To(BeTrue())
	})
})
