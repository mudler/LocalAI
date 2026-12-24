package ollama

import (
	"encoding/json"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("applyOllamaOptions sampling options", func() {
	decode := func(raw string) *schema.OllamaOptions {
		opts := &schema.OllamaOptions{}
		Expect(json.Unmarshal([]byte(raw), opts)).To(Succeed())
		return opts
	}

	It("applies min_p, typical_p, presence_penalty and frequency_penalty", func() {
		cfg := &config.ModelConfig{}
		applyOllamaOptions(decode(`{
			"min_p": 0.05,
			"typical_p": 0.9,
			"presence_penalty": 1.5,
			"frequency_penalty": 0.5
		}`), cfg)

		Expect(cfg.MinP).ToNot(BeNil())
		Expect(*cfg.MinP).To(Equal(0.05))
		Expect(cfg.TypicalP).ToNot(BeNil())
		Expect(*cfg.TypicalP).To(Equal(0.9))
		Expect(cfg.PresencePenalty).To(Equal(1.5))
		Expect(cfg.FrequencyPenalty).To(Equal(0.5))
	})

	It("keeps the configured values when the request leaves them out", func() {
		minP, typicalP := 0.1, 0.95
		cfg := &config.ModelConfig{PredictionOptions: schema.PredictionOptions{
			MinP:             &minP,
			TypicalP:         &typicalP,
			PresencePenalty:  0.3,
			FrequencyPenalty: 0.2,
		}}
		applyOllamaOptions(decode(`{"temperature": 0.7}`), cfg)

		Expect(*cfg.MinP).To(Equal(0.1))
		Expect(*cfg.TypicalP).To(Equal(0.95))
		Expect(cfg.PresencePenalty).To(Equal(0.3))
		Expect(cfg.FrequencyPenalty).To(Equal(0.2))
	})
})
