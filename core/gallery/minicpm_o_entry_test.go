// SPDX-License-Identifier: MIT
package gallery_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The MiniCPM-o entry installs the official GGUF module folders under one
// directory, and the llama-cpp-omni backend finds the modules in fixed
// sibling folders of the LLM file. A wrong path installs cleanly and fails
// when the model loads.
var _ = Describe("gallery/index.yaml MiniCPM-o entry", func() {
	const (
		repo = "https://huggingface.co/openbmb/MiniCPM-o-5_5-gguf/resolve/main/"
		dir  = "MiniCPM-o-5_5/"
	)

	It("serves the model on llama-cpp-omni with speech output and realtime", func() {
		entries, err := loadGalleryIndex()
		Expect(err).ToNot(HaveOccurred())
		e, ok := indexEntriesByName(entries)["minicpm-o-5.5"]
		Expect(ok).To(BeTrue())

		Expect(e.Overrides["backend"]).To(Equal("llama-cpp-omni"))
		Expect(e.Overrides["parameters"]).To(HaveKeyWithValue("model", dir+"MiniCPM-o-5_5-Q4_K_M.gguf"))
		Expect(e.Overrides["known_usecases"]).To(ConsistOf("chat", "realtime_audio"))
		Expect(e.Overrides["known_output_modalities"]).To(ConsistOf("text", "audio"))
		Expect(e.Overrides["pipeline"]).To(HaveKeyWithValue("any_to_any", true))
		Expect(e.Overrides["template"]).To(HaveKeyWithValue("use_tokenizer_template", true))
		fn, _ := e.Overrides["function"].(map[string]any)
		Expect(fn).To(HaveKey("grammar"))
		Expect(fn).To(HaveKey("xml_format"))
	})

	It("lists the LLM and every module the backend checks, with a sha256 each", func() {
		entries, err := loadGalleryIndex()
		Expect(err).ToNot(HaveOccurred())
		e := indexEntriesByName(entries)["minicpm-o-5.5"]

		want := []string{
			"MiniCPM-o-5_5-Q4_K_M.gguf",
			"audio/MiniCPM-o-5_5-audio-F16.gguf",
			"vision/MiniCPM-o-5_5-vision-F16.gguf",
			"tts/MiniCPM-o-5_5-tts-F16.gguf",
			"tts/MiniCPM-o-5_5-projector-F16.gguf",
			"token2wav-gguf/encoder.gguf",
			"token2wav-gguf/flow_matching.gguf",
			"token2wav-gguf/flow_extra.gguf",
			"token2wav-gguf/causal_hift.gguf",
			"token2wav-gguf/prompt_cache.gguf",
		}
		Expect(e.AdditionalFiles).To(HaveLen(len(want)))
		got := map[string]string{}
		for _, f := range e.AdditionalFiles {
			got[f.Filename] = f.URI
			Expect(f.SHA256).To(MatchRegexp(`^[0-9a-f]{64}$`), f.Filename)
		}
		for _, w := range want {
			Expect(got).To(HaveKeyWithValue(dir+w, repo+w))
		}
		Expect(strings.Join(strings.Fields(e.Description), " ")).To(ContainSubstring("Video input needs ffmpeg"), "limits are in the description")
	})
})
