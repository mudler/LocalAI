package config

import (
	"io"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"gopkg.in/yaml.v3"
)

var _ = Describe("Test cases for config related functions", func() {
	Context("ModelID", func() {
		It("returns Name when set", func() {
			c := ModelConfig{Name: "my-name"}
			c.Model = "my-model"
			Expect(c.ModelID()).To(Equal("my-name"))
		})
		It("falls back to Model when Name is empty", func() {
			c := ModelConfig{}
			c.Model = "my-model"
			Expect(c.ModelID()).To(Equal("my-model"))
		})
		It("returns empty string when both are empty", func() {
			c := ModelConfig{}
			Expect(c.ModelID()).To(Equal(""))
		})
	})

	It("round-trips and validates a managed model artifact", func() {
		raw := []byte(`
name: qwen-asr
backend: qwen-asr
artifacts:
  - name: model
    target: model
    source:
      type: huggingface
      repo: Qwen/Qwen3-ASR-1.7B
parameters:
  model: Qwen/Qwen3-ASR-1.7B
`)
		var cfg ModelConfig
		Expect(yaml.Unmarshal(raw, &cfg)).To(Succeed())
		Expect(cfg.Artifacts).To(HaveLen(1))
		valid, err := cfg.Validate()
		Expect(err).NotTo(HaveOccurred())
		Expect(valid).To(BeTrue())
	})

	It("parses upscale backend options and explicit usecase from YAML", func() {
		raw := []byte(`
name: realesrgan
backend: stablediffusion-ggml
known_usecases: [upscale]
options:
  - upscale_scale:4
  - upscale_tile_size:128
parameters:
  model: realesrgan-x4plus.gguf
`)
		var cfg ModelConfig
		Expect(yaml.Unmarshal(raw, &cfg)).To(Succeed())
		Expect(cfg.Options).To(Equal([]string{"upscale_scale:4", "upscale_tile_size:128"}))
		Expect(cfg.KnownUsecases).NotTo(BeNil())
		Expect(*cfg.KnownUsecases & FLAG_UPSCALE).To(Equal(FLAG_UPSCALE))
		Expect(cfg.KnownUsecaseStrings).To(ContainElement("FLAG_UPSCALE"))
	})

	It("round-trips context compression settings", func() {
		raw := []byte(`
name: compressed-chat
backend: llama-cpp
parameters:
  model: chat.gguf
compression:
  enabled: true
  trigger_at_ratio: 0.75
  keep_tail_tokens: 8000
  max_summary_tokens: 2048
  compressor_model: fast-summarizer
  on_post_compression_overflow: error
`)
		var cfg ModelConfig
		Expect(yaml.Unmarshal(raw, &cfg)).To(Succeed())
		Expect(cfg.Compression.Enabled).To(BeTrue())
		Expect(cfg.Compression.TriggerAtRatio).To(Equal(0.75))
		Expect(cfg.Compression.KeepTailTokens).To(Equal(8000))
		Expect(cfg.Compression.MaxSummaryTokens).To(Equal(2048))
		Expect(cfg.Compression.CompressorModel).To(Equal("fast-summarizer"))
		Expect(cfg.Compression.OnPostCompressionOverflow).To(Equal("error"))
	})

	It("rejects invalid context compression policies", func() {
		cfg := ModelConfig{Compression: CompressionConfig{Enabled: true, TriggerAtRatio: 1.1}}
		valid, err := cfg.Validate()
		Expect(valid).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("trigger_at_ratio")))

		cfg.Compression.TriggerAtRatio = 0.75
		cfg.Compression.OnPostCompressionOverflow = "truncate_anything"
		valid, err = cfg.Validate()
		Expect(valid).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("on_post_compression_overflow")))
	})

	It("rejects context compression for cloud proxy passthrough", func() {
		cfg := ModelConfig{
			Backend:     "cloud-proxy",
			Proxy:       ProxyConfig{Mode: ProxyModePassthrough},
			Compression: CompressionConfig{Enabled: true},
		}
		valid, err := cfg.Validate()
		Expect(valid).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("cloud-proxy passthrough")))
	})

	It("derives a managed snapshot filename without replacing the logical model", func() {
		const cacheKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		cfg := ModelConfig{
			Artifacts: []modelartifacts.Spec{{
				Source:   modelartifacts.Source{Type: "huggingface", Repo: "owner/repo"},
				Resolved: &modelartifacts.Resolved{CacheKey: cacheKey},
			}},
		}
		cfg.Model = "owner/repo"
		Expect(cfg.Model).To(Equal("owner/repo"))
		Expect(cfg.ModelFileName()).To(Equal(filepath.Join(".artifacts", "huggingface", cacheKey, "snapshot")))
	})

	It("resolves a single-file managed snapshot to the file inside the snapshot", func() {
		const cacheKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		cfg := ModelConfig{
			Artifacts: []modelartifacts.Spec{{
				Source: modelartifacts.Source{Type: "huggingface", Repo: "owner/repo"},
				Resolved: &modelartifacts.Resolved{
					CacheKey:    cacheKey,
					PrimaryFile: "nomic-embed-text-v1.5.f16.gguf",
				},
			}},
		}
		cfg.Model = "huggingface://owner/repo/nomic-embed-text-v1.5.f16.gguf"
		// A single-file GGUF must resolve to the file itself, never the snapshot
		// directory, or the backend fails with "failed to read magic".
		Expect(cfg.ModelFileName()).To(Equal(
			filepath.Join(".artifacts", "huggingface", cacheKey, "snapshot", "nomic-embed-text-v1.5.f16.gguf")))
	})

	Context("Test Read configuration functions", func() {
		It("Test Validate", func() {
			tmp, err := os.CreateTemp("", "config.yaml")
			Expect(err).To(BeNil())
			defer os.Remove(tmp.Name())
			_, err = tmp.WriteString(
				`backend: "../foo-bar"
name: "foo"
parameters:
  model: "foo-bar"
known_usecases:
- chat
- COMPLETION
`)
			Expect(err).ToNot(HaveOccurred())
			configs, err := readModelConfigsFromFile(tmp.Name())
			config := configs[0]
			Expect(err).To(BeNil())
			Expect(config).ToNot(BeNil())
			valid, err := config.Validate()
			Expect(err).To(HaveOccurred())
			Expect(valid).To(BeFalse())
			Expect(config.KnownUsecases).ToNot(BeNil())
		})
		It("Test Validate", func() {
			tmp, err := os.CreateTemp("", "config.yaml")
			Expect(err).To(BeNil())
			defer os.Remove(tmp.Name())
			_, err = tmp.WriteString(
				`name: bar-baz
backend: "foo-bar"
parameters:
  model: "foo-bar"`)
			Expect(err).ToNot(HaveOccurred())
			configs, err := readModelConfigsFromFile(tmp.Name())
			config := configs[0]
			Expect(err).To(BeNil())
			Expect(config).ToNot(BeNil())
			// two configs in config.yaml
			Expect(config.Name).To(Equal("bar-baz"))
			valid, err := config.Validate()
			Expect(err).To(BeNil())
			Expect(valid).To(BeTrue())

			// Score runs through the llama-cpp slot loop, so mixing the
			// score usecase with chat/completion/embeddings on one config
			// is valid — the slot scheduler serializes score against
			// generation and shares the prompt cache between them.
			scoreFlag := FLAG_SCORE | FLAG_CHAT
			scoringChat := ModelConfig{
				Name:          "router-and-chat",
				Backend:       "llama-cpp",
				KnownUsecases: &scoreFlag,
			}
			valid, err = scoringChat.Validate()
			Expect(valid).To(BeTrue())
			Expect(err).NotTo(HaveOccurred())

			scoreOnly := FLAG_SCORE
			dedicated := ModelConfig{
				Name:          "router-only",
				Backend:       "llama-cpp",
				KnownUsecases: &scoreOnly,
			}
			valid, err = dedicated.Validate()
			Expect(valid).To(BeTrue())
			Expect(err).NotTo(HaveOccurred())

			// Test environment variables configuration parsing from YAML
			envYAML := "name: env-test-model\nbackend: test-backend\nenv:\n  TEST_ENV_VAR: test_value\n  ANOTHER_VAR: another_value\n"
			var envConfig ModelConfig
			Expect(yaml.Unmarshal([]byte(envYAML), &envConfig)).To(Succeed())
			Expect(envConfig.Environment).To(HaveKeyWithValue("TEST_ENV_VAR", "test_value"))
			Expect(envConfig.Environment).To(HaveKeyWithValue("ANOTHER_VAR", "another_value"))
			tcAndChat := FLAG_TOKEN_CLASSIFY | FLAG_CHAT
			tcCombined := ModelConfig{
				Name:          "ner-and-chat",
				Backend:       "llama-cpp",
				KnownUsecases: &tcAndChat,
			}
			valid, err = tcCombined.Validate()
			Expect(valid).To(BeTrue())
			Expect(err).NotTo(HaveOccurred())

			tcAndEmbeddings := FLAG_TOKEN_CLASSIFY | FLAG_EMBEDDINGS
			tcWithEmbeddings := ModelConfig{
				Name:          "pii-ner",
				Backend:       "llama-cpp",
				KnownUsecases: &tcAndEmbeddings,
			}
			valid, err = tcWithEmbeddings.Validate()
			Expect(valid).To(BeTrue())
			Expect(err).NotTo(HaveOccurred())

			// Cloud-proxy: api_key_env and api_key_file are mutually
			// exclusive — picking both is a config bug we catch at
			// load/save rather than at backend-load time.
			bothKeys := ModelConfig{
				Name:    "both-keys",
				Backend: "cloud-proxy",
				Proxy: ProxyConfig{
					UpstreamURL: "https://example.com/v1",
					APIKeyEnv:   "OPENAI_KEY",
					APIKeyFile:  "/run/secrets/openai",
				},
			}
			valid, err = bothKeys.Validate()
			Expect(valid).To(BeFalse())
			Expect(err).To(MatchError(ContainSubstring("mutually exclusive")))

			// Translate mode requires a provider — without one, the
			// backend has no way to pick a wire format.
			translateNoProvider := ModelConfig{
				Name:    "translate-no-provider",
				Backend: "cloud-proxy",
				Proxy:   ProxyConfig{UpstreamURL: "https://example.com/v1", Mode: ProxyModeTranslate},
			}
			valid, err = translateNoProvider.Validate()
			Expect(valid).To(BeFalse())
			Expect(err).To(MatchError(ContainSubstring("translate mode requires provider")))

			// Unknown mode is rejected.
			badMode := ModelConfig{
				Name:    "bad-mode",
				Backend: "cloud-proxy",
				Proxy:   ProxyConfig{UpstreamURL: "https://example.com/v1", Mode: "rewrite"},
			}
			valid, err = badMode.Validate()
			Expect(valid).To(BeFalse())
			Expect(err).To(MatchError(ContainSubstring("unknown mode")))

			// Passthrough (default) with one key source is happy.
			passthroughOK := ModelConfig{
				Name:    "passthrough-ok",
				Backend: "cloud-proxy",
				Proxy:   ProxyConfig{UpstreamURL: "https://example.com/v1", APIKeyEnv: "OPENAI_KEY"},
			}
			valid, err = passthroughOK.Validate()
			Expect(valid).To(BeTrue())
			Expect(err).NotTo(HaveOccurred())

			// router.score_normalization: load-time rejection of an
			// unknown value. The classifier consumes it lazily, so
			// without this validation a YAML typo wouldn't surface
			// until the first router request panicked deep in
			// NewScoreClassifier.
			badNorm := ModelConfig{
				Name: "bad-norm",
				Router: RouterConfig{
					ScoreNormalization: "men", // typo of "mean"
				},
			}
			valid, err = badNorm.Validate()
			Expect(valid).To(BeFalse())
			Expect(err).To(MatchError(ContainSubstring("unknown score_normalization")))

			// Accepted values pass.
			for _, mode := range []string{"", ScoreNormalizationRaw, ScoreNormalizationMean} {
				goodNorm := ModelConfig{
					Name:   "good-norm-" + mode,
					Router: RouterConfig{ScoreNormalization: mode},
				}
				valid, err = goodNorm.Validate()
				Expect(valid).To(BeTrue(), "score_normalization=%q should be accepted", mode)
				Expect(err).NotTo(HaveOccurred())
			}

			// router.classifier_system_template: parse-time rejection
			// of malformed Go templates. Same reasoning as above —
			// without this the parse error wouldn't surface until
			// the first router request panicked in NewScoreClassifier.
			badTmpl := ModelConfig{
				Name: "bad-tmpl",
				Router: RouterConfig{
					ClassifierSystemTemplate: "Routes: {{range .Policies",
				},
			}
			valid, err = badTmpl.Validate()
			Expect(valid).To(BeFalse())
			Expect(err).To(MatchError(ContainSubstring("classifier_system_template parse error")))

			// Well-formed template passes.
			goodTmpl := ModelConfig{
				Name: "good-tmpl",
				Router: RouterConfig{
					ClassifierSystemTemplate: `Routes: {{range .Policies}}{{.Label}} {{end}}`,
				},
			}
			valid, err = goodTmpl.Validate()
			Expect(valid).To(BeTrue())
			Expect(err).NotTo(HaveOccurred())

			// download https://raw.githubusercontent.com/mudler/LocalAI/v2.25.0/embedded/models/hermes-2-pro-mistral.yaml
			httpClient := http.Client{}
			resp, err := httpClient.Get("https://raw.githubusercontent.com/mudler/LocalAI/v2.25.0/embedded/models/hermes-2-pro-mistral.yaml")
			Expect(err).To(BeNil())
			defer resp.Body.Close()
			tmp, err = os.CreateTemp("", "config.yaml")
			Expect(err).To(BeNil())
			defer os.Remove(tmp.Name())
			_, err = io.Copy(tmp, resp.Body)
			Expect(err).To(BeNil())
			configs, err = readModelConfigsFromFile(tmp.Name())
			config = configs[0]
			Expect(err).To(BeNil())
			Expect(config).ToNot(BeNil())
			// two configs in config.yaml
			Expect(config.Name).To(Equal("hermes-2-pro-mistral"))
			valid, err = config.Validate()
			Expect(err).To(BeNil())
			Expect(valid).To(BeTrue())
		})
	})
	It("Properly handles backend usecase matching", func() {
		a := ModelConfig{
			Name: "a",
		}
		Expect(a.HasUsecases(FLAG_ANY)).To(BeTrue()) // FLAG_ANY just means the config _exists_ essentially.

		b := ModelConfig{
			Name:    "b",
			Backend: "stablediffusion",
		}
		Expect(b.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(b.HasUsecases(FLAG_IMAGE)).To(BeTrue())
		Expect(b.HasUsecases(FLAG_CHAT)).To(BeFalse())

		c := ModelConfig{
			Name:    "c",
			Backend: "llama-cpp",
			TemplateConfig: TemplateConfig{
				Chat: "chat",
			},
		}
		Expect(c.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(c.HasUsecases(FLAG_IMAGE)).To(BeFalse())
		Expect(c.HasUsecases(FLAG_COMPLETION)).To(BeFalse())
		Expect(c.HasUsecases(FLAG_CHAT)).To(BeTrue())

		d := ModelConfig{
			Name:    "d",
			Backend: "llama-cpp",
			TemplateConfig: TemplateConfig{
				Chat:       "chat",
				Completion: "completion",
			},
		}
		Expect(d.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(d.HasUsecases(FLAG_IMAGE)).To(BeFalse())
		Expect(d.HasUsecases(FLAG_COMPLETION)).To(BeTrue())
		Expect(d.HasUsecases(FLAG_CHAT)).To(BeTrue())

		trueValue := true
		e := ModelConfig{
			Name:    "e",
			Backend: "llama-cpp",
			TemplateConfig: TemplateConfig{
				Completion: "completion",
			},
			Embeddings: &trueValue,
		}

		Expect(e.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(e.HasUsecases(FLAG_IMAGE)).To(BeFalse())
		Expect(e.HasUsecases(FLAG_COMPLETION)).To(BeTrue())
		Expect(e.HasUsecases(FLAG_CHAT)).To(BeFalse())
		Expect(e.HasUsecases(FLAG_EMBEDDINGS)).To(BeTrue())

		// Router models are chat dispatchers: no chat template of their
		// own, but invoked through the chat endpoint, so they default to
		// chat-capable.
		r := ModelConfig{
			Name: "r",
			Router: RouterConfig{
				Candidates: []RouterCandidate{{Model: "downstream", Labels: []string{"general"}}},
			},
		}
		Expect(r.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(r.HasUsecases(FLAG_CHAT)).To(BeTrue())

		f := ModelConfig{
			Name:    "f",
			Backend: "piper",
		}
		Expect(f.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(f.HasUsecases(FLAG_TTS)).To(BeTrue())
		Expect(f.HasUsecases(FLAG_CHAT)).To(BeFalse())

		g := ModelConfig{
			Name:    "g",
			Backend: "whisper",
		}
		Expect(g.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(g.HasUsecases(FLAG_TRANSCRIPT)).To(BeTrue())
		Expect(g.HasUsecases(FLAG_TTS)).To(BeFalse())

		h := ModelConfig{
			Name:    "h",
			Backend: "transformers-musicgen",
		}
		Expect(h.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(h.HasUsecases(FLAG_TRANSCRIPT)).To(BeFalse())
		Expect(h.HasUsecases(FLAG_TTS)).To(BeTrue())
		Expect(h.HasUsecases(FLAG_SOUND_GENERATION)).To(BeTrue())

		knownUsecases := FLAG_CHAT | FLAG_COMPLETION
		i := ModelConfig{
			Name:    "i",
			Backend: "whisper",
			// Earlier test checks parsing, this just needs to set final values
			KnownUsecases: &knownUsecases,
		}
		Expect(i.HasUsecases(FLAG_ANY)).To(BeTrue())
		Expect(i.HasUsecases(FLAG_TRANSCRIPT)).To(BeTrue())
		Expect(i.HasUsecases(FLAG_TTS)).To(BeFalse())
		Expect(i.HasUsecases(FLAG_COMPLETION)).To(BeTrue())
		Expect(i.HasUsecases(FLAG_CHAT)).To(BeTrue())

		// Declared `known_usecases: [score]` is authoritative — the
		// guessing heuristic must NOT add chat on top, even though the
		// inherited chatml template would otherwise satisfy the chat
		// heuristic. A score-only declaration means "this model is
		// reserved for the router classifier"; surfacing it as a chat
		// model defeats the reservation. (Operators who do want both
		// may declare both — the combination is supported.)
		scoreReserved := FLAG_SCORE
		j := ModelConfig{
			Name:          "arch-router",
			Backend:       "llama-cpp",
			KnownUsecases: &scoreReserved,
			TemplateConfig: TemplateConfig{
				Chat:        "inherited from chatml",
				ChatMessage: "inherited from chatml",
				Completion:  "inherited from chatml",
			},
		}
		Expect(j.HasUsecases(FLAG_SCORE)).To(BeTrue())
		Expect(j.HasUsecases(FLAG_CHAT)).To(BeFalse())
		Expect(j.HasUsecases(FLAG_COMPLETION)).To(BeFalse())
		Expect(j.HasUsecases(FLAG_EMBEDDINGS)).To(BeFalse())

		// Declared `known_usecases: [token_classify]` is likewise
		// authoritative — a PII NER model is reserved for the redactor's
		// NER tier and must not surface as chat or as a general embeddings
		// model, even though it loads with embeddings enabled (its
		// TOKEN_CLS head produces BIOES logits, not reusable embeddings).
		tcReserved := FLAG_TOKEN_CLASSIFY
		embTrue := true
		k := ModelConfig{
			Name:          "privacy-filter",
			Backend:       "llama-cpp",
			KnownUsecases: &tcReserved,
			Embeddings:    &embTrue,
			TemplateConfig: TemplateConfig{
				Chat:        "inherited from chatml",
				ChatMessage: "inherited from chatml",
			},
		}
		Expect(k.HasUsecases(FLAG_TOKEN_CLASSIFY)).To(BeTrue())
		Expect(k.HasUsecases(FLAG_CHAT)).To(BeFalse())
		Expect(k.HasUsecases(FLAG_EMBEDDINGS)).To(BeFalse())
	})
	It("Test Validate with invalid MCP config", func() {
		tmp, err := os.CreateTemp("", "config.yaml")
		Expect(err).To(BeNil())
		defer os.Remove(tmp.Name())
		_, err = tmp.WriteString(
			`name: test-mcp
backend: "llama-cpp"
mcp:
  stdio: |
    {
      "mcpServers": {
        "ddg": {
          "command": "/docker/docker",
          "args": ["run", "-i"]
        }
        "weather": {
          "command": "/docker/docker",
          "args": ["run", "-i"]
        }
      }
    }`)
		Expect(err).ToNot(HaveOccurred())
		configs, err := readModelConfigsFromFile(tmp.Name())
		config := configs[0]
		Expect(err).To(BeNil())
		Expect(config).ToNot(BeNil())
		valid, err := config.Validate()
		Expect(err).To(HaveOccurred())
		Expect(valid).To(BeFalse())
		Expect(err.Error()).To(ContainSubstring("invalid MCP configuration"))
	})
	It("Test Validate with valid MCP config", func() {
		tmp, err := os.CreateTemp("", "config.yaml")
		Expect(err).To(BeNil())
		defer os.Remove(tmp.Name())
		_, err = tmp.WriteString(
			`name: test-mcp-valid
backend: "llama-cpp"
mcp:
  stdio: |
    {
      "mcpServers": {
        "ddg": {
          "command": "/docker/docker",
          "args": ["run", "-i"]
        },
        "weather": {
          "command": "/docker/docker",
          "args": ["run", "-i"]
        }
      }
    }`)
		Expect(err).ToNot(HaveOccurred())
		configs, err := readModelConfigsFromFile(tmp.Name())
		config := configs[0]
		Expect(err).To(BeNil())
		Expect(config).ToNot(BeNil())
		valid, err := config.Validate()
		Expect(err).To(BeNil())
		Expect(valid).To(BeTrue())
	})
	It("Test Validate rejects unmarshalable engine_args", func() {
		// chan values cannot be JSON-marshalled. A valid YAML config could
		// not produce one, but a Go caller stuffing a bad value would, and
		// silently dropping it would change runtime behaviour.
		cfg := &ModelConfig{
			Backend: "vllm",
			LLMConfig: LLMConfig{
				EngineArgs: map[string]any{
					"speculative_config": make(chan int),
				},
			},
		}
		valid, err := cfg.Validate()
		Expect(valid).To(BeFalse())
		Expect(err).ToNot(BeNil())
		Expect(err.Error()).To(ContainSubstring("engine_args is not JSON-serialisable"))
	})
	It("Test Validate accepts well-formed engine_args", func() {
		cfg := &ModelConfig{
			Backend: "vllm",
			LLMConfig: LLMConfig{
				EngineArgs: map[string]any{
					"data_parallel_size": 8,
					"speculative_config": map[string]any{
						"method":                 "ngram",
						"num_speculative_tokens": 4,
					},
				},
			},
		}
		valid, err := cfg.Validate()
		Expect(err).To(BeNil())
		Expect(valid).To(BeTrue())
	})
	Context("ConcurrencyGroups", func() {
		It("returns nil when no groups are configured", func() {
			cfg := &ModelConfig{Name: "no-groups"}
			Expect(cfg.GetConcurrencyGroups()).To(BeNil())
		})
		It("returns nil when all entries are blank", func() {
			cfg := &ModelConfig{
				Name:              "blanks",
				ConcurrencyGroups: []string{"", "   ", "\t"},
			}
			Expect(cfg.GetConcurrencyGroups()).To(BeNil())
		})
		It("trims whitespace, drops empty entries, and dedupes", func() {
			cfg := &ModelConfig{
				Name:              "messy",
				ConcurrencyGroups: []string{" vram-heavy ", "", "vram-heavy", "vision", "  vision "},
			}
			Expect(cfg.GetConcurrencyGroups()).To(Equal([]string{"vram-heavy", "vision"}))
		})
		It("returns a defensive copy", func() {
			cfg := &ModelConfig{
				Name:              "copy",
				ConcurrencyGroups: []string{"heavy"},
			}
			got := cfg.GetConcurrencyGroups()
			got[0] = "tampered"
			Expect(cfg.GetConcurrencyGroups()).To(Equal([]string{"heavy"}))
		})
		It("parses concurrency_groups from YAML", func() {
			tmp, err := os.CreateTemp("", "concgroups.yaml")
			Expect(err).To(BeNil())
			defer func() { _ = os.Remove(tmp.Name()) }()
			_, err = tmp.WriteString(
				`name: heavy-a
backend: llama-cpp
parameters:
  model: heavy-a.gguf
concurrency_groups:
  - vram-heavy
  - "120b"
`)
			Expect(err).ToNot(HaveOccurred())
			configs, err := readModelConfigsFromFile(tmp.Name())
			Expect(err).To(BeNil())
			Expect(configs).To(HaveLen(1))
			Expect(configs[0].ConcurrencyGroups).To(Equal([]string{"vram-heavy", "120b"}))
			Expect(configs[0].GetConcurrencyGroups()).To(Equal([]string{"vram-heavy", "120b"}))
		})
	})

	Context("VRAMRequirement", func() {
		parseYAML := func(body string) (*ModelConfig, error) {
			tmp, err := os.CreateTemp("", "vramrequirement.yaml")
			Expect(err).ToNot(HaveOccurred())
			defer func() { _ = os.Remove(tmp.Name()) }()
			_, err = tmp.WriteString(body)
			Expect(err).ToNot(HaveOccurred())
			configs, err := readModelConfigsFromFile(tmp.Name())
			if err != nil {
				return nil, err
			}
			Expect(configs).To(HaveLen(1))
			return configs[0], nil
		}

		It("parses structured vram_requirement fields from YAML", func() {
			cfg, err := parseYAML(`name: asr
backend: vllm
vram_requirement:
  per_gpu: 11GiB
`)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.VRAMRequirement).To(Equal(&VRAMRequirementConfig{PerGPU: "11GiB"}))
			valid, err := cfg.Validate()
			Expect(err).ToNot(HaveOccurred())
			Expect(valid).To(BeTrue())
			req, err := cfg.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(req.PerGPU).To(Equal(uint64(11 << 30)))
			Expect(req.Total).To(Equal(uint64(0)))
			Expect(req.GPUs).To(Equal(1))
		})

		It("rejects string shorthand for vram_requirement", func() {
			_, err := parseYAML(`name: asr
backend: vllm
vram_requirement: 11GiB
`)
			Expect(err).To(HaveOccurred())
		})

		It("leaves vram_requirement nil when unset", func() {
			cfg := &ModelConfig{Name: "plain"}
			Expect(cfg.VRAMRequirement).To(BeNil())
			req, err := cfg.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(req.IsZero()).To(BeTrue())
		})

		It("treats an empty vram_requirement map as unset", func() {
			cfg := &ModelConfig{
				Name:            "empty",
				Backend:         "vllm",
				VRAMRequirement: &VRAMRequirementConfig{},
			}
			valid, err := cfg.Validate()
			Expect(err).ToNot(HaveOccurred())
			Expect(valid).To(BeTrue())
			req, err := cfg.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(req.IsZero()).To(BeTrue())
		})

		It("applies default GPU count rules", func() {
			// per_gpu only + tp<=1 -> gpus=1
			c1 := &ModelConfig{Name: "m1", Backend: "vllm", VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10GiB"}}
			r1, err := c1.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(r1.GPUs).To(Equal(1))

			// per_gpu only + tp>1 -> gpus=tp
			c2 := &ModelConfig{Name: "m2", Backend: "vllm", LLMConfig: LLMConfig{TensorParallelSize: 4}, VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10GiB"}}
			r2, err := c2.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(r2.GPUs).To(Equal(4))

			// total only + tp<=1 -> gpus=0 (all eligible GPUs resolved by watchdog)
			c3 := &ModelConfig{Name: "m3", Backend: "llama-cpp", VRAMRequirement: &VRAMRequirementConfig{Total: "24GiB"}}
			r3, err := c3.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(r3.Total).To(Equal(uint64(24 << 30)))
			Expect(r3.GPUs).To(Equal(0))

			// total only + tp>1 -> gpus=tp
			c4 := &ModelConfig{Name: "m4", Backend: "vllm", LLMConfig: LLMConfig{TensorParallelSize: 2}, VRAMRequirement: &VRAMRequirementConfig{Total: "24GiB"}}
			r4, err := c4.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(r4.GPUs).To(Equal(2))

			// explicit gpus>0 overrides tensor_parallel_size
			c5 := &ModelConfig{Name: "m5", Backend: "vllm", LLMConfig: LLMConfig{TensorParallelSize: 4}, VRAMRequirement: &VRAMRequirementConfig{PerGPU: "8GiB", Total: "20GiB", GPUs: 2}}
			r5, err := c5.ResolveVRAMRequirement()
			Expect(err).ToNot(HaveOccurred())
			Expect(r5.PerGPU).To(Equal(uint64(8 << 30)))
			Expect(r5.Total).To(Equal(uint64(20 << 30)))
			Expect(r5.GPUs).To(Equal(2))
		})

		DescribeTable("validates sizes, units, gpus, and contradictions",
			func(cfg *ModelConfig, wantErr string) {
				cfg.Name = "m"
				cfg.Backend = "vllm"
				valid, err := cfg.Validate()
				if wantErr != "" {
					Expect(valid).To(BeFalse())
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring(wantErr))
				} else {
					Expect(err).ToNot(HaveOccurred())
					Expect(valid).To(BeTrue())
				}
			},
			Entry("valid GiB/GB/MiB/B", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "512MiB", Total: "2GB", GPUs: 2}}, ""),
			Entry("valid gpus=1 with matching total", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "12GiB", Total: "12GiB", GPUs: 1}}, ""),
			Entry("valid gpus=1 decimal and binary equal bytes", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "1000B", Total: "1KB", GPUs: 1}}, ""),
			Entry("valid gpus>1 total >= gpus*per_gpu", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10GiB", Total: "24GiB", GPUs: 2}}, ""),
			Entry("rejects bare number per_gpu", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "11"}}, "size unit"),
			Entry("rejects bare number total", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{Total: "24"}}, "size unit"),
			Entry("rejects percentage", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "50%"}}, "size unit"),
			Entry("rejects fraction", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "0.5"}}, "size unit"),
			Entry("rejects zero size", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "0GiB"}}, "greater than zero"),
			Entry("rejects whitespace-only size", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{Total: "   "}}, "size unit"),
			Entry("rejects negative size", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "-4GiB"}}, "invalid size"),
			Entry("rejects invalid suffix text", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{Total: "abcGB"}}, "invalid size"),
			Entry("rejects negative gpus", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "8GiB", GPUs: -1}}, "must not be negative"),
			Entry("rejects gpus>0 without sizes", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{GPUs: 2}}, "requires per_gpu or total"),
			Entry("rejects gpus=1 total > per_gpu", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10GiB", Total: "20GiB", GPUs: 1}}, "must equal per_gpu"),
			Entry("rejects gpus=1 total < per_gpu", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10GiB", Total: "8GiB", GPUs: 1}}, "must equal per_gpu"),
			Entry("rejects gpus>1 total < gpus*per_gpu", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10GiB", Total: "19GiB", GPUs: 2}}, "at least gpus"),
			Entry("rejects tp>1 default total < tp*per_gpu", &ModelConfig{LLMConfig: LLMConfig{TensorParallelSize: 2}, VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10GiB", Total: "18GiB"}}, "at least gpus"),
			Entry("rejects overflow in gpus*per_gpu", &ModelConfig{VRAMRequirement: &VRAMRequirementConfig{PerGPU: "10TiB", Total: "20TiB", GPUs: 1 << 30}}, "at least gpus"),
		)
	})

	// When templating is delegated to the backend (use_tokenizer_template),
	// the backend also owns tool-call grammar generation and parsing. A
	// LocalAI-generated grammar sent alongside would override the backend's
	// native (name-first) tool pipeline and make it stream the tool-call JSON
	// back as plain content (issue #10052). SetDefaults must therefore couple
	// the two: tokenizer template implies grammar generation is disabled.
	Context("use_tokenizer_template couples with grammar disable (issue #10052)", func() {
		It("disables Go grammar generation when the tokenizer template is used", func() {
			cfg := &ModelConfig{
				TemplateConfig: TemplateConfig{UseTokenizerTemplate: true},
			}
			Expect(cfg.FunctionsConfig.GrammarConfig.NoGrammar).To(BeFalse())

			cfg.SetDefaults()

			Expect(cfg.FunctionsConfig.GrammarConfig.NoGrammar).To(BeTrue(),
				"use_tokenizer_template must imply grammar.disable so tools go to the backend's native pipeline")
		})

		It("leaves grammar generation enabled when the tokenizer template is not used", func() {
			cfg := &ModelConfig{}

			cfg.SetDefaults()

			Expect(cfg.FunctionsConfig.GrammarConfig.NoGrammar).To(BeFalse(),
				"models that template in Go still rely on the Go-generated grammar")
		})
	})

	// The default top_k=40 is llama.cpp's sampling default and is WRONG for
	// backends whose native default differs. mlx_lm's intended default is
	// top_k=0 (disabled) and mlx does not remap 0->40, so injecting 40 silently
	// changes sampling for mlx clients that omit top_k (issue #6632). Gate the
	// injection on backend family: keep 40 for the llama.cpp family and for the
	// empty/auto backend (the GGUF auto-detect path resolves to llama.cpp), but
	// leave TopK nil for the mlx family so the wire value is 0.
	Context("TopK default is backend-gated (issue #6632)", func() {
		It("injects top_k=40 for the llama.cpp backend", func() {
			cfg := &ModelConfig{}
			cfg.Backend = "llama-cpp"

			cfg.SetDefaults()

			Expect(cfg.TopK).NotTo(BeNil(), "llama.cpp must keep its top_k=40 default")
			Expect(*cfg.TopK).To(Equal(40))
		})

		It("injects top_k=40 for the empty/auto backend (GGUF auto-detect)", func() {
			cfg := &ModelConfig{}

			cfg.SetDefaults()

			Expect(cfg.TopK).NotTo(BeNil(), "empty backend resolves to llama.cpp; default unchanged")
			Expect(*cfg.TopK).To(Equal(40))
		})

		It("leaves TopK nil for the mlx backend", func() {
			cfg := &ModelConfig{}
			cfg.Backend = "mlx"

			cfg.SetDefaults()

			Expect(cfg.TopK).To(BeNil(),
				"mlx_lm's intended default is top_k=0 (disabled); LocalAI must not inject 40")
		})

		It("leaves TopK nil for the mlx-vlm backend", func() {
			cfg := &ModelConfig{}
			cfg.Backend = "mlx-vlm"

			cfg.SetDefaults()

			Expect(cfg.TopK).To(BeNil())
		})

		It("leaves TopK nil for the mlx-distributed backend", func() {
			cfg := &ModelConfig{}
			cfg.Backend = "mlx-distributed"

			cfg.SetDefaults()

			Expect(cfg.TopK).To(BeNil())
		})

		It("respects an explicit top_k even for the mlx backend", func() {
			explicit := 7
			cfg := &ModelConfig{}
			cfg.Backend = "mlx"
			cfg.TopK = &explicit

			cfg.SetDefaults()

			Expect(cfg.TopK).NotTo(BeNil())
			Expect(*cfg.TopK).To(Equal(7))
		})
	})
})

var _ = Describe("TTS capability configuration", func() {
	It("preserves an explicit voice-cloning opt-out from YAML", func() {
		var cfg ModelConfig
		Expect(yaml.Unmarshal([]byte("name: private-voice\ntts:\n  voice_cloning: false\n"), &cfg)).To(Succeed())
		Expect(cfg.VoiceCloning).NotTo(BeNil())
		Expect(*cfg.VoiceCloning).To(BeFalse())

		raw, err := yaml.Marshal(cfg)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring("voice_cloning: false"))
	})

	It("leaves voice-cloning detection automatic when the field is omitted", func() {
		var cfg ModelConfig
		Expect(yaml.Unmarshal([]byte("name: automatic-voice\ntts:\n  audio_path: voices/default.wav\n"), &cfg)).To(Succeed())
		Expect(cfg.VoiceCloning).To(BeNil())
	})
})

var _ = Describe("PII config accessors", func() {
	It("PIIDetectors returns a fresh copy of the consumer's detector list", func() {
		cfg := &ModelConfig{PII: PIIConfig{Detectors: []string{"a", "b"}}}
		got := cfg.PIIDetectors()
		Expect(got).To(Equal([]string{"a", "b"}))
		got[0] = "mutated"
		Expect(cfg.PII.Detectors[0]).To(Equal("a"), "accessor must not alias the underlying slice")
	})

	It("PIIDetectors is nil when none are configured", func() {
		Expect((&ModelConfig{}).PIIDetectors()).To(BeNil())
	})

	It("exposes the detector model's pii_detection policy", func() {
		cfg := &ModelConfig{PIIDetection: PIIDetectionConfig{
			MinScore:      0.5,
			DefaultAction: "mask",
			EntityActions: map[string]string{"PASSWORD": "block", "EMAIL": "mask"},
		}}
		Expect(cfg.PIIDetectionMinScore()).To(BeNumerically("~", 0.5, 1e-6))
		Expect(cfg.PIIDetectionDefaultAction()).To(Equal("mask"))
		ea := cfg.PIIDetectionEntityActions()
		Expect(ea).To(HaveKeyWithValue("PASSWORD", "block"))
		ea["PASSWORD"] = "mutated"
		Expect(cfg.PIIDetection.EntityActions["PASSWORD"]).To(Equal("block"), "accessor must return a fresh map")
	})

	It("unmarshals pii.detectors and pii_detection from YAML", func() {
		var cfg ModelConfig
		raw := []byte("name: consumer\npii:\n  enabled: true\n  detectors: [pf]\npii_detection:\n  min_score: 0.4\n  default_action: mask\n  entity_actions:\n    PASSWORD: block\n")
		Expect(yaml.Unmarshal(raw, &cfg)).To(Succeed())
		Expect(cfg.PIIDetectors()).To(Equal([]string{"pf"}))
		Expect(cfg.PIIDetectionDefaultAction()).To(Equal("mask"))
		Expect(cfg.PIIDetectionEntityActions()).To(HaveKeyWithValue("PASSWORD", "block"))
	})

	It("unmarshals pii_detection.extend_to_next_word from YAML", func() {
		var cfg ModelConfig
		raw := []byte("name: pf\npii_detection:\n  extend_to_next_word: [ZIPCODE]\n")
		Expect(yaml.Unmarshal(raw, &cfg)).To(Succeed())
		Expect(cfg.PIIDetectionExtendToNextWord()).To(Equal([]string{"ZIPCODE"}))
		got := cfg.PIIDetectionExtendToNextWord()
		got[0] = "CITY"
		Expect(cfg.PIIDetection.ExtendToNextWord[0]).To(Equal("ZIPCODE"), "accessor must return a fresh slice")
	})

	It("unmarshals pii_detection.extend_to_previous_word from YAML", func() {
		var cfg ModelConfig
		raw := []byte("name: pf\npii_detection:\n  extend_to_previous_word: [LASTNAME]\n")
		Expect(yaml.Unmarshal(raw, &cfg)).To(Succeed())
		Expect(cfg.PIIDetectionExtendToPreviousWord()).To(Equal([]string{"LASTNAME"}))
		Expect(cfg.PIIDetectionExtendToNextWord()).To(BeNil(), "the two directions are independent")
		got := cfg.PIIDetectionExtendToPreviousWord()
		got[0] = "FIRSTNAME"
		Expect(cfg.PIIDetection.ExtendToPreviousWord[0]).To(Equal("LASTNAME"), "accessor must return a fresh slice")
	})

	It("unmarshals pii_detection.protected_terms and protected_terms_files from YAML", func() {
		var cfg ModelConfig
		raw := []byte("name: pf\npii_detection:\n  protected_terms: [Hotel Seeblick]\n  protected_terms_files: [pf/terms.txt]\n")
		Expect(yaml.Unmarshal(raw, &cfg)).To(Succeed())
		terms, files := cfg.PIIDetectionProtectedTerms()
		Expect(terms).To(Equal([]string{"Hotel Seeblick"}))
		Expect(files).To(Equal([]string{"pf/terms.txt"}))
		terms[0] = "changed"
		Expect(cfg.PIIDetection.ProtectedTerms[0]).To(Equal("Hotel Seeblick"), "accessor must return a fresh slice")
	})
})

var _ = Describe("GGUF importer chat-default guard (reservedNonChatModel)", func() {
	mk := func(flags ModelConfigUsecase) *ModelConfig {
		return &ModelConfig{Backend: "llama-cpp", KnownUsecases: &flags}
	}

	It("treats declared score / token_classify models as reserved (no chat defaults)", func() {
		Expect(reservedNonChatModel(mk(FLAG_SCORE))).To(BeTrue())
		Expect(reservedNonChatModel(mk(FLAG_TOKEN_CLASSIFY))).To(BeTrue())
		// embeddings declared alongside token_classify (the PII NER shape) is
		// still reserved.
		Expect(reservedNonChatModel(mk(FLAG_TOKEN_CLASSIFY | FLAG_EMBEDDINGS))).To(BeTrue())
	})

	It("does not reserve ordinary or undeclared models", func() {
		Expect(reservedNonChatModel(mk(FLAG_CHAT))).To(BeFalse())
		Expect(reservedNonChatModel(mk(FLAG_EMBEDDINGS))).To(BeFalse())
		Expect(reservedNonChatModel(&ModelConfig{Backend: "llama-cpp"})).To(BeFalse())
	})

	It("keeps a token_classify GGUF config valid by withholding FLAG_CHAT", func() {
		// The privacy-filter import shape: the GGUF importer appends FLAG_CHAT
		// to a templateless model, which the next sync folds into
		// KnownUsecases. token_classify+chat is a VALID combination
		// (token_classify runs on the privacy-filter backend, not llama-cpp,
		// so the score/chat conflict check does not apply to it), but the
		// importer must still not paint a declared-reserved model as chat
		// — that would surface it in every chat picker.
		reserved := []string{"token_classify"}
		withChat := append(append([]string{}, reserved...), "FLAG_CHAT")

		// What the importer would produce WITHOUT the guard: valid (the
		// score/chat conflict check is score-specific), just undesirable
		// defaults.
		combined := &ModelConfig{Backend: "llama-cpp", KnownUsecaseStrings: withChat}
		combined.syncKnownUsecasesFromString()
		valid, err := combined.Validate()
		Expect(valid).To(BeTrue())
		Expect(err).NotTo(HaveOccurred())

		// With the guard (FLAG_CHAT withheld): the declaration survives and the
		// config validates.
		good := &ModelConfig{Backend: "llama-cpp", KnownUsecaseStrings: reserved}
		good.syncKnownUsecasesFromString()
		Expect(reservedNonChatModel(good)).To(BeTrue())
		valid, err = good.Validate()
		Expect(valid).To(BeTrue())
		Expect(err).NotTo(HaveOccurred())
		Expect(good.HasUsecases(FLAG_TOKEN_CLASSIFY)).To(BeTrue())
	})
})

var _ = Describe("PIIFilterApplies (Middleware admin list scoping)", func() {
	withUsecases := func(backend string, flags ModelConfigUsecase) *ModelConfig {
		return &ModelConfig{Name: "m", Backend: backend, KnownUsecases: &flags}
	}

	It("includes chat-capable models and cloud-proxy models", func() {
		Expect(withUsecases("llama-cpp", FLAG_CHAT).PIIFilterApplies()).To(BeTrue())
		// cloud-proxy is always covered (MITM / proxy chat path), regardless
		// of declared usecases.
		Expect((&ModelConfig{Name: "claude", Backend: "cloud-proxy"}).PIIFilterApplies()).To(BeTrue())
	})

	It("excludes the detector and score models themselves", func() {
		// token_classify detectors are the filters, not consumers; score
		// classifiers are internal primitives. Both short-circuit
		// HasUsecases(FLAG_CHAT) to false.
		Expect(withUsecases("llama-cpp", FLAG_TOKEN_CLASSIFY).PIIFilterApplies()).To(BeFalse())
		Expect(withUsecases("llama-cpp", FLAG_SCORE).PIIFilterApplies()).To(BeFalse())
	})

	It("includes embedding and completion models (their request text is filtered)", func() {
		// Phase 4 wired PII onto /v1/embeddings, /v1/completions and /v1/edits,
		// so those usecases are now coverable.
		emb := withUsecases("llama-cpp", FLAG_EMBEDDINGS)
		t := true
		emb.Embeddings = &t
		Expect(emb.PIIFilterApplies()).To(BeTrue())
		Expect(withUsecases("llama-cpp", FLAG_COMPLETION).PIIFilterApplies()).To(BeTrue())
	})

	It("excludes models with no text-accepting, PII-covered endpoint", func() {
		// VAD / audio-in models carry no coverable usecase.
		Expect((&ModelConfig{Name: "vad", Backend: "silero-vad"}).PIIFilterApplies()).To(BeFalse())
		Expect(withUsecases("whisper", FLAG_TRANSCRIPT).PIIFilterApplies()).To(BeFalse())
	})
})

var _ = Describe("pattern detector config", func() {
	patternCfg := func() *ModelConfig {
		c := &ModelConfig{Name: "secret-filter", Backend: "pattern"}
		c.PIIDetection.Builtins = []string{"anthropic_api_key"}
		c.PIIDetection.Patterns = []PIIPattern{{Name: "INTERNAL", Match: `tok-[A-Za-z0-9]{20,}`}}
		return c
	}

	It("IsPatternDetector keys off builtins/patterns", func() {
		Expect(patternCfg().IsPatternDetector()).To(BeTrue())
		Expect((&ModelConfig{Name: "ner", Backend: "llama-cpp"}).IsPatternDetector()).To(BeFalse())
	})

	It("Validate accepts a well-formed pattern detector (no model file needed)", func() {
		ok, err := patternCfg().Validate()
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
	})

	It("Validate rejects an unknown built-in", func() {
		c := &ModelConfig{Name: "x", Backend: "pattern"}
		c.PIIDetection.Builtins = []string{"does_not_exist"}
		_, err := c.Validate()
		Expect(err).To(MatchError(ContainSubstring("unknown built-in")))
	})

	It("Validate rejects an unanchored custom pattern", func() {
		c := &ModelConfig{Name: "x", Backend: "pattern"}
		c.PIIDetection.Patterns = []PIIPattern{{Name: "EMAILish", Match: `[\w.]+@[\w.]+\.\w+`}}
		_, err := c.Validate()
		Expect(err).To(MatchError(ContainSubstring("pattern \"EMAILish\"")))
	})
})

var _ = Describe("ModelConfig alias", func() {
	It("reports IsAlias when alias is set", func() {
		c := ModelConfig{Name: "gpt-4", Alias: "my-llama-3"}
		Expect(c.IsAlias()).To(BeTrue())
		Expect(ModelConfig{Name: "real"}.IsAlias()).To(BeFalse())
	})

	It("validates a minimal alias config", func() {
		c := ModelConfig{Name: "gpt-4", Alias: "my-llama-3"}
		ok, err := c.Validate()
		Expect(err).ToNot(HaveOccurred())
		Expect(ok).To(BeTrue())
	})

	It("rejects an alias pointing to itself", func() {
		c := ModelConfig{Name: "loop", Alias: "loop"}
		ok, err := c.Validate()
		Expect(ok).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("itself")))
	})

	It("rejects an alias that also sets a backend", func() {
		c := ModelConfig{Name: "gpt-4", Alias: "my-llama-3", Backend: "llama-cpp"}
		ok, err := c.Validate()
		Expect(ok).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("pure redirect")))
	})

	It("rejects artifacts on alias configurations", func() {
		cfg := ModelConfig{
			Name:  "alias-name",
			Alias: "target-name",
			Artifacts: []modelartifacts.Spec{{
				Source: modelartifacts.Source{Type: "huggingface", Repo: "owner/repo"},
			}},
		}
		valid, err := cfg.Validate()
		Expect(valid).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("alias")))
	})
})

var _ = Describe("decisions usecase", func() {
	// A decision model never generates text, so a declared decisions list
	// must stay authoritative and the heuristic must never guess the flag.
	It("is authoritative when declared and never guessed", func() {
		declared := GetUsecasesFromYAML([]string{"decisions"})
		Expect(declared).NotTo(BeNil())
		Expect(*declared).NotTo(Equal(FLAG_ANY))

		cfg := ModelConfig{
			Name:          "laya",
			Backend:       "vllm-cpp",
			KnownUsecases: declared,
			TemplateConfig: TemplateConfig{
				Chat:        "inherited from chatml",
				ChatMessage: "inherited from chatml",
				Completion:  "inherited from chatml",
			},
		}
		Expect(cfg.HasUsecases(*declared)).To(BeTrue())
		Expect(cfg.HasUsecases(FLAG_CHAT)).To(BeFalse())
		Expect(cfg.HasUsecases(FLAG_COMPLETION)).To(BeFalse())
		Expect(cfg.HasUsecases(FLAG_EMBEDDINGS)).To(BeFalse())

		undeclared := ModelConfig{Name: "laya", Backend: "vllm-cpp"}
		Expect(undeclared.HasUsecases(*declared)).To(BeFalse())
	})

	It("is a reserved usecase for the GGUF importer chat-default guard", func() {
		declared := GetUsecasesFromYAML([]string{"decisions"})
		Expect(reservedNonChatModel(&ModelConfig{Backend: "vllm-cpp", KnownUsecases: declared})).To(BeTrue())
	})
})

var _ = Describe("realtime_audio and pipeline.any_to_any on llama-cpp", func() {
	It("is not inferred from the llama-cpp backend alone", func() {
		cfg := ModelConfig{Name: "plain-gguf", Backend: "llama-cpp"}
		Expect(cfg.HasUsecases(FLAG_REALTIME_AUDIO)).To(BeFalse())
	})

	It("is set when known_usecases declares it", func() {
		cfg := ModelConfig{Name: "lfm3-audio-2b", Backend: "llama-cpp"}
		cfg.KnownUsecaseStrings = []string{"realtime_audio"}
		cfg.syncKnownUsecasesFromString()
		Expect(cfg.HasUsecases(FLAG_REALTIME_AUDIO)).To(BeTrue())
	})

	It("reads pipeline.any_to_any from YAML", func() {
		var cfg ModelConfig
		Expect(yaml.Unmarshal([]byte("name: lfm3-audio-2b\nbackend: llama-cpp\npipeline:\n  any_to_any: true\n"), &cfg)).To(Succeed())
		Expect(cfg.Pipeline.AnyToAny).NotTo(BeNil())
		Expect(*cfg.Pipeline.AnyToAny).To(BeTrue())
	})

	It("leaves pipeline.any_to_any unset when the key is absent", func() {
		var cfg ModelConfig
		Expect(yaml.Unmarshal([]byte("name: chained\npipeline:\n  llm: llama\n"), &cfg)).To(Succeed())
		Expect(cfg.Pipeline.AnyToAny).To(BeNil())
	})
})

var _ = Describe("GuessUsecases with pinned gallery backend variants", func() {
	template := TemplateConfig{Chat: "chat", ChatMessage: "chat", Completion: "completion"}

	DescribeTable("reports image capability",
		func(backend string) {
			c := &ModelConfig{Backend: backend}
			c.Diffusers.PipelineType = "StableDiffusionPipeline"
			Expect(c.GuessUsecases(FLAG_IMAGE)).To(BeTrue())
		},
		Entry("rocm stablediffusion-ggml", "rocm-stablediffusion-ggml"),
		Entry("vulkan stablediffusion-ggml development", "vulkan-stablediffusion-ggml-development"),
		Entry("cuda12 diffusers", "cuda12-diffusers"),
		Entry("diffusers development", "diffusers-development"),
		Entry("l4t arm64 diffusers", "cuda13-nvidia-l4t-arm64-diffusers"),
	)

	DescribeTable("reports video capability",
		func(backend string) {
			c := &ModelConfig{Backend: backend}
			c.Diffusers.PipelineType = "WanPipeline"
			Expect(c.GuessUsecases(FLAG_VIDEO)).To(BeTrue())
		},
		Entry("rocm diffusers", "rocm-diffusers"),
		Entry("cuda12 diffusers development", "cuda12-diffusers-development"),
		Entry("cuda13 vllm-omni", "cuda13-vllm-omni"),
	)

	It("still requires a pipeline type on a diffusers variant", func() {
		c := &ModelConfig{Backend: "cuda12-diffusers-development"}
		Expect(c.GuessUsecases(FLAG_IMAGE)).To(BeFalse())
		Expect(c.GuessUsecases(FLAG_VIDEO)).To(BeFalse())
	})

	DescribeTable("keeps a non-text-generation variant out of chat and completion",
		func(backend string) {
			c := &ModelConfig{Backend: backend, TemplateConfig: template}
			Expect(c.GuessUsecases(FLAG_CHAT)).To(BeFalse())
			Expect(c.GuessUsecases(FLAG_COMPLETION)).To(BeFalse())
		},
		Entry("rocm stablediffusion-ggml", "rocm-stablediffusion-ggml"),
		Entry("cuda12 whisper", "cuda12-whisper"),
		Entry("cpu kokoro development", "cpu-kokoro-development"),
	)

	DescribeTable("matches the other backend-name checks",
		func(backend string, usecase ModelConfigUsecase) {
			c := &ModelConfig{Backend: backend}
			Expect(c.GuessUsecases(usecase)).To(BeTrue())
		},
		Entry("rerank", "cuda12-rerankers", FLAG_RERANK),
		Entry("transcript", "vulkan-whisper", FLAG_TRANSCRIPT),
		Entry("TTS", "metal-piper", FLAG_TTS),
		Entry("VAD", "cpu-silero-vad-development", FLAG_VAD),
		Entry("diarization", "cuda12-sherpa-onnx", FLAG_DIARIZATION),
		Entry("3D animation", "cpu-kimodocpp", FLAG_3D_ANIMATION),
		Entry("audio transform", "vulkan-localvqe", FLAG_AUDIO_TRANSFORM),
		Entry("tokenize", "rwkv-development", FLAG_TOKENIZE),
		Entry("tokenize, dotted name", "llama.cpp", FLAG_TOKENIZE),
	)

	It("matches the vad_only option on a whisper variant", func() {
		c := &ModelConfig{Backend: "cuda12-whisper", Options: []string{"vad_only"}}
		Expect(c.GuessUsecases(FLAG_VAD)).To(BeTrue())
		Expect(c.GuessUsecases(FLAG_TRANSCRIPT)).To(BeFalse())
	})

	DescribeTable("reports the same tokenize capability for llama-cpp builds as for llama-cpp",
		func(backend string) {
			c := &ModelConfig{Backend: backend}
			Expect(c.GuessUsecases(FLAG_TOKENIZE)).To(BeFalse())
		},
		Entry("meta name", "llama-cpp"),
		Entry("pinned build", "cuda12-llama-cpp"),
		Entry("separate engine", "cpu-ik-llama-cpp"),
	)
})
