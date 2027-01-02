package openai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ListModelCapabilitiesEndpoint", func() {
	var (
		e       *echo.Echo
		tmpDir  string
		bcl     *config.ModelConfigLoader
		ml      *model.ModelLoader
		appConf *config.ApplicationConfig
	)

	BeforeEach(func() {
		var err error
		e = echo.New()
		tmpDir, err = os.MkdirTemp("", "models-caps-test-*")
		Expect(err).NotTo(HaveOccurred())

		st, err := system.GetSystemState(system.WithModelPath(tmpDir))
		Expect(err).NotTo(HaveOccurred())
		ml = model.NewModelLoader(st)
		bcl = config.NewModelConfigLoader(tmpDir)
		appConf = config.NewApplicationConfig()
	})

	AfterEach(func() {
		_ = os.RemoveAll(tmpDir)
	})

	writeConfig := func(name, yaml string) {
		path := filepath.Join(tmpDir, name+".yaml")
		Expect(os.WriteFile(path, []byte(yaml), 0o644)).To(Succeed())
		Expect(bcl.ReadModelConfig(path)).To(Succeed())
	}

	// call exercises the endpoint with auth disabled (no auth DB), which is the
	// standard deployment path. The per-user allowlist branch is shared verbatim
	// with ListModelsEndpoint (listVisibleModelNames) and covered there.
	call := func() schema.ModelCapabilitiesResponse {
		req := httptest.NewRequest(http.MethodGet, "/v1/models/capabilities", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		handler := ListModelCapabilitiesEndpoint(bcl, ml, appConf)
		Expect(handler(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))

		var resp schema.ModelCapabilitiesResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		return resp
	}

	entryFor := func(resp schema.ModelCapabilitiesResponse, id string) *schema.ModelCapabilities {
		for i := range resp.Data {
			if resp.Data[i].ID == id {
				return &resp.Data[i]
			}
		}
		return nil
	}

	It("marks the models that are resident as loaded", func() {
		writeConfig("resident", "name: resident\nbackend: llama-cpp\nknown_usecases: [chat]\n")
		writeConfig("cold", "name: cold\nbackend: llama-cpp\nknown_usecases: [chat]\n")
		store := model.NewInMemoryModelStore()
		store.Set("resident", model.NewModel("resident", "", nil))
		ml.SetModelStore(store)
		resp := call()
		Expect(entryFor(resp, "resident")).NotTo(BeNil())
		Expect(entryFor(resp, "resident").Loaded).To(BeTrue())
		Expect(entryFor(resp, "cold")).NotTo(BeNil())
		Expect(entryFor(resp, "cold").Loaded).To(BeFalse())
	})

	It("does not inherit native decisions eligibility through aliases", func() {
		writeConfig("native", "name: native\nbackend: llama-cpp\nknown_usecases: [decisions]\n")
		writeConfig("native-vllm", "name: native-vllm\nbackend: vllm-cpp\nknown_usecases: [decisions]\n")
		writeConfig("decision-alias", "name: decision-alias\nalias: native\n")
		writeConfig("disabled-native", "name: disabled-native\nbackend: llama-cpp\nknown_usecases: [decisions]\ndisabled: true\n")
		writeConfig("disabled-alias", "name: disabled-alias\nalias: disabled-native\n")
		resp := call()
		for _, name := range []string{"native", "native-vllm"} {
			entry := entryFor(resp, name)
			Expect(entry).NotTo(BeNil())
			Expect(entry.Capabilities).To(ContainElement(config.UsecaseDecisions))
		}
		alias := entryFor(resp, "decision-alias")
		Expect(alias).NotTo(BeNil())
		Expect(alias.Capabilities).NotTo(ContainElement(config.UsecaseDecisions))
		for _, name := range []string{"disabled-native", "disabled-alias"} {
			if entry := entryFor(resp, name); entry != nil {
				Expect(entry.Capabilities).NotTo(ContainElement(config.UsecaseDecisions))
			}
		}
	})

	It("exposes lowercase upscale and backend option scale without text modalities", func() {
		writeConfig("upscaler", "name: upscaler\nbackend: stablediffusion-ggml\nknown_usecases: [upscale]\noptions:\n  - upscale_scale:4\n")
		entry := entryFor(call(), "upscaler")
		Expect(entry).NotTo(BeNil())
		Expect(entry.Capabilities).To(Equal([]string{"upscale"}))
		Expect(entry.InputModalities).To(Equal([]string{"image"}))
		Expect(entry.OutputModalities).To(Equal([]string{"image"}))
		Expect(entry.UpscaleScale).To(Equal(4))
		raw, err := json.Marshal(entry)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"upscale_scale":4`))
	})

	It("omits absent or invalid backend scale metadata", func() {
		for _, options := range []string{"", "options: [upscale_scale:bad]\n", "options: [upscale_scale:0]\n", "options: [upscale_scale:-1]\n", "options: [upscale_scale:2147483648]\n", "options: [upscale_scale:4, upscale_scale:4]\n"} {
			writeConfig("upscaler", "name: upscaler\nbackend: stablediffusion-ggml\nknown_usecases: [upscale]\n"+options)
			entry := entryFor(call(), "upscaler")
			Expect(entry).NotTo(BeNil())
			Expect(entry.UpscaleScale).To(BeZero())
			raw, err := json.Marshal(entry)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).NotTo(ContainSubstring(`"upscale_scale"`))
		}
	})

	It("carries the short description of a model, and no path or setting", func() {
		writeConfig("painter", "name: painter\nbackend: stablediffusion-ggml\nknown_usecases: [image]\ndescription: Fast image model.\nmodel: /private/path/weights.gguf\n")
		writeConfig("plain", "name: plain\nbackend: stablediffusion-ggml\nknown_usecases: [image]\n")
		resp := call()
		Expect(entryFor(resp, "painter").Description).To(Equal("Fast image model."))
		raw, err := json.Marshal(entryFor(resp, "plain"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring(`"description"`))
		raw, err = json.Marshal(entryFor(resp, "painter"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring("/private/path"))
	})

	It("returns the list envelope even with no models", func() {
		resp := call()
		Expect(resp.Object).To(Equal("list"))
	})

	It("enriches a vision chat model with capabilities and image input modality", func() {
		writeConfig("vlm", `
name: vlm
backend: llama-cpp
known_usecases:
  - FLAG_CHAT
  - FLAG_VISION
template:
  chat: "{{ .Input }}"
parameters:
  model: qwen2.5-vl-Q4_K_M.gguf
`)
		entry := entryFor(call(), "vlm")
		Expect(entry).NotTo(BeNil())
		Expect(entry.Object).To(Equal("model"))
		Expect(entry.Capabilities).To(ContainElements("chat", "vision"))
		Expect(entry.InputModalities).To(ContainElements("text", "image"))
		Expect(entry.OutputModalities).To(ContainElement("text"))
	})

	It("marks a parakeet model as an audio-in/text-out transcription model", func() {
		writeConfig("parakeet", `
name: parakeet
backend: parakeet-cpp
known_usecases:
  - FLAG_TRANSCRIPT
parameters:
  model: parakeet-tdt-0.6b
`)
		entry := entryFor(call(), "parakeet")
		Expect(entry).NotTo(BeNil())
		Expect(entry.Capabilities).To(ContainElement("transcript"))
		Expect(entry.InputModalities).To(Equal([]string{"audio"}))
		Expect(entry.OutputModalities).To(Equal([]string{"text"}))
		Expect(entry.Capabilities).NotTo(ContainElement("chat"))
	})

	It("surfaces the configured context_size", func() {
		writeConfig("llm", `
name: llm
backend: llama-cpp
context_size: 32768
parameters:
  model: model.gguf
`)
		entry := entryFor(call(), "llm")
		Expect(entry).NotTo(BeNil())
		Expect(entry.ContextSize).To(Equal(32768))
	})

	It("reports the per-slot context_size when parallel slots do not share the KV cache", func() {
		// llama.cpp gives each slot n_ctx/n_parallel here, so a client that
		// budgets against the full 32768 overflows at 8192.
		writeConfig("llm", `
name: llm
backend: llama-cpp
context_size: 32768
options:
  - parallel:4
  - kv_unified:false
parameters:
  model: model.gguf
`)
		entry := entryFor(call(), "llm")
		Expect(entry).NotTo(BeNil())
		Expect(entry.ContextSize).To(Equal(8192))
	})

	It("falls back to the default context size when context_size is unset", func() {
		writeConfig("llm", `
name: llm
backend: llama-cpp
parameters:
  model: model.gguf
`)
		entry := entryFor(call(), "llm")
		Expect(entry).NotTo(BeNil())
		Expect(entry.ContextSize).To(Equal(backend.DefaultContextSize))
	})

	It("uses application config context size when model context_size is unset", func() {
		writeConfig("llm-app-default", `
name: llm-app-default
backend: llama-cpp
parameters:
  model: model.gguf
`)
		appConf.ContextSize = 8192
		entry := entryFor(call(), "llm-app-default")
		Expect(entry).NotTo(BeNil())
		Expect(entry.ContextSize).To(Equal(8192))
	})

	It("reads a context_size of 0 as unset and reports the instance default", func() {
		writeConfig("llm-explicit-zero", `
name: llm-explicit-zero
backend: llama-cpp
context_size: 0
parameters:
  model: model.gguf
`)
		appConf.ContextSize = 8192
		entry := entryFor(call(), "llm-explicit-zero")
		Expect(entry).NotTo(BeNil())
		Expect(entry.ContextSize).To(Equal(8192))
	})
	It("reports an alias with its target's capabilities and context_size", func() {
		writeConfig("real-llm", `
name: real-llm
backend: llama-cpp
context_size: 100000
known_usecases:
  - FLAG_CHAT
  - FLAG_VISION
template:
  chat: "{{ .Input }}"
parameters:
  model: model.gguf
`)
		writeConfig("friendly", `
name: friendly
alias: real-llm
`)
		resp := call()
		target := entryFor(resp, "real-llm")
		Expect(target).NotTo(BeNil())

		entry := entryFor(resp, "friendly")
		Expect(entry).NotTo(BeNil())
		Expect(entry.ID).To(Equal("friendly"))
		Expect(entry.ContextSize).To(Equal(100000))
		Expect(entry.Capabilities).To(Equal(target.Capabilities))
		Expect(entry.InputModalities).To(Equal(target.InputModalities))
		Expect(entry.OutputModalities).To(Equal(target.OutputModalities))
	})

	It("reports no context_size for an alias whose target does not exist", func() {
		writeConfig("dangling", `
name: dangling
alias: missing-model
`)
		entry := entryFor(call(), "dangling")
		Expect(entry).NotTo(BeNil())
		Expect(entry.ContextSize).To(BeZero())
		Expect(entry.Capabilities).To(BeEmpty())
	})

	It("reports the configured context_size of a remote proxy", func() {
		writeConfig("remote-known", `
name: remote-known
backend: localai-proxy
known_usecases:
  - FLAG_CHAT
context_size: 131072
proxy:
  remote: c1
  upstream_model: qwen
`)
		writeConfig("remote-known-alias", `
name: remote-known-alias
alias: remote-known
`)
		appConf.ContextSize = 8192
		resp := call()
		for _, name := range []string{"remote-known", "remote-known-alias"} {
			entry := entryFor(resp, name)
			Expect(entry).NotTo(BeNil(), name)
			Expect(entry.ContextSize).To(Equal(131072), name)
		}
	})

	It("reports an unknown context_size for a remote proxy with none configured", func() {
		writeConfig("remote-unknown", `
name: remote-unknown
backend: localai-proxy
known_usecases:
  - FLAG_CHAT
proxy:
  remote: c1
  upstream_model: llama
`)
		writeConfig("remote-explicit-zero", `
name: remote-explicit-zero
backend: cloud-proxy
known_usecases:
  - FLAG_CHAT
context_size: 0
proxy:
  remote: c2
  upstream_model: gpt
`)
		writeConfig("remote-unknown-alias", `
name: remote-unknown-alias
alias: remote-unknown
`)
		appConf.ContextSize = 8192
		resp := call()
		for _, name := range []string{"remote-unknown", "remote-unknown-alias", "remote-explicit-zero"} {
			entry := entryFor(resp, name)
			Expect(entry).NotTo(BeNil(), name)
			Expect(entry.ContextSize).To(BeZero(), name)
			raw, err := json.Marshal(entry)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).NotTo(ContainSubstring(`"context_size"`), name)
		}
	})
})
