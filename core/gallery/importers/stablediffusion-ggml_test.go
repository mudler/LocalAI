package importers_test

import (
	"encoding/json"
	"fmt"

	"github.com/mudler/LocalAI/core/gallery/importers"
	hfapi "github.com/mudler/LocalAI/pkg/huggingface-api"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("StableDiffusionGGMLImporter", func() {
	Context("detection from HuggingFace", func() {
		// city96/FLUX.1-dev-gguf is the canonical community GGUF mirror for
		// FLUX.1-dev and ships a flat tree of .gguf quantisations
		// (flux1-dev-Q4_K.gguf, flux1-dev-Q8_0.gguf, etc.). Detection must
		// route this to stablediffusion-ggml (and NOT to llama-cpp, which
		// otherwise steals every .gguf repo).
		It("matches a HF repo with GGUF files whose owner/repo contains flux/sd/sdxl tokens", func() {
			uri := "https://huggingface.co/city96/FLUX.1-dev-gguf"
			preferences := json.RawMessage(`{}`)

			modelConfig, err := importers.DiscoverModelConfig(uri, preferences)

			Expect(err).ToNot(HaveOccurred(), fmt.Sprintf("Error: %v", err))
			Expect(modelConfig.ConfigFile).To(ContainSubstring("backend: stablediffusion-ggml"), fmt.Sprintf("Model config: %+v", modelConfig))
		})

		It("matches a raw .gguf URL containing flux/sd arch tokens", func() {
			uri := "https://example.com/models/flux1-dev-Q4_K.gguf"
			preferences := json.RawMessage(`{}`)

			modelConfig, err := importers.DiscoverModelConfig(uri, preferences)

			Expect(err).ToNot(HaveOccurred(), fmt.Sprintf("Error: %v", err))
			Expect(modelConfig.ConfigFile).To(ContainSubstring("backend: stablediffusion-ggml"), fmt.Sprintf("Model config: %+v", modelConfig))
		})
	})

	Context("preference override", func() {
		It("honours preferences.backend=stablediffusion-ggml for arbitrary URIs", func() {
			uri := "https://example.com/some-unrelated-model"
			preferences := json.RawMessage(`{"backend": "stablediffusion-ggml"}`)

			modelConfig, err := importers.DiscoverModelConfig(uri, preferences)

			Expect(err).ToNot(HaveOccurred(), fmt.Sprintf("Error: %v", err))
			Expect(modelConfig.ConfigFile).To(ContainSubstring("backend: stablediffusion-ggml"), fmt.Sprintf("Model config: %+v", modelConfig))
		})
	})

	Context("Importer interface metadata", func() {
		It("exposes name/modality/autodetect", func() {
			imp := &importers.StableDiffusionGGMLImporter{}
			Expect(imp.Name()).To(Equal("stablediffusion-ggml"))
			Expect(imp.Modality()).To(Equal("image"))
			Expect(imp.AutoDetects()).To(BeTrue())
		})
	})
})

var _ = Describe("StableDiffusionGGMLImporter quantization preference", func() {
	// modelFile runs the import on a fixed repository listing, without network
	// access, and returns the file that the model configuration loads.
	modelFile := func(repo, preferences string, paths ...string) string {
		details := importers.Details{
			URI:         "huggingface://" + repo,
			Preferences: json.RawMessage(preferences),
			HuggingFace: &hfapi.ModelDetails{ModelID: repo},
		}
		for _, p := range paths {
			details.HuggingFace.Files = append(details.HuggingFace.Files, hfapi.ModelFile{
				Path: p,
				URL:  "https://huggingface.co/" + repo + "/resolve/main/" + p,
			})
		}

		modelConfig, err := (&importers.StableDiffusionGGMLImporter{}).Import(details)
		Expect(err).ToNot(HaveOccurred())
		Expect(modelConfig.Files).To(HaveLen(1))
		Expect(modelConfig.ConfigFile).To(ContainSubstring("model: " + modelConfig.Files[0].Filename))
		return modelConfig.Files[0].Filename
	}

	flux := []string{
		"flux1-dev-F16.gguf",
		"flux1-dev-Q4_K_S.gguf",
		"flux1-dev-Q5_0.gguf",
		"flux1-dev-Q8_0.gguf",
	}

	DescribeTable("selects the requested quantization",
		func(preference, expected string) {
			Expect(modelFile("city96/FLUX.1-dev-gguf", `{"quantizations": "`+preference+`"}`, flux...)).To(Equal(expected))
		},
		Entry("lower case request, upper case file", "q5_0", "flux1-dev-Q5_0.gguf"),
		Entry("half precision", "f16", "flux1-dev-F16.gguf"),
		Entry("first available entry of a list", "q2_k, q5_0", "flux1-dev-Q5_0.gguf"),
	)

	It("keeps the default order when the request matches no file", func() {
		Expect(modelFile("city96/FLUX.1-dev-gguf", `{"quantizations": "q2_k"}`, flux...)).To(Equal("flux1-dev-Q4_K_S.gguf"))
	})

	sd35 := []string{
		"clip_g-Q4_0.gguf",
		"clip_g-Q8_0.gguf",
		"clip_l-Q4_0.gguf",
		"clip_l-Q8_0.gguf",
		"sd3.5_medium-Q4_0.gguf",
		"sd3.5_medium-Q8_0.gguf",
		"t5xxl-Q4_0.gguf",
		"t5xxl-Q8_0.gguf",
	}

	DescribeTable("does not take a text encoder or a VAE as the model",
		func(preferences, expected string) {
			Expect(modelFile("second-state/stable-diffusion-3.5-medium-GGUF", preferences, sd35...)).To(Equal(expected))
		},
		Entry("with a requested quantization", `{"quantizations": "q4_0"}`, "sd3.5_medium-Q4_0.gguf"),
		Entry("with the default", `{}`, "sd3.5_medium-Q8_0.gguf"),
	)

	It("still imports a repository that holds only a component", func() {
		Expect(modelFile("example/flux-vae-gguf", `{}`, "ae-f16.gguf")).To(Equal("ae-f16.gguf"))
	})
})
