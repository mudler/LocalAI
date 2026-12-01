// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ServingChain", func() {
	load := func(files map[string]string) *ModelConfigLoader {
		dir := GinkgoT().TempDir()
		for name, body := range files {
			Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)).To(Succeed())
		}
		l := NewModelConfigLoader(dir)
		Expect(l.LoadModelConfigsFromPath(dir)).To(Succeed())
		return l
	}
	models := func(hops []ServingHop) []string {
		var out []string
		for _, h := range hops {
			out = append(out, h.Via+":"+h.Model)
		}
		return out
	}

	It("lists a plain model with its backend", func() {
		l := load(map[string]string{"plain.yaml": "name: plain\nbackend: llama-cpp\nparameters:\n  model: a.gguf\n"})
		hops := l.ServingChain("plain")
		Expect(hops).To(HaveLen(1))
		Expect(hops[0]).To(Equal(ServingHop{Model: "plain", Found: true, Backend: "llama-cpp"}))
	})

	It("marks a name without a configuration, and a nil loader, as not found", func() {
		l := load(map[string]string{"plain.yaml": "name: plain\nbackend: llama-cpp\nparameters:\n  model: a.gguf\n"})
		Expect(l.ServingChain("nope")).To(Equal([]ServingHop{{Model: "nope"}}))
		var none *ModelConfigLoader
		Expect(none.ServingChain("plain")).To(Equal([]ServingHop{{Model: "plain"}}))
	})

	It("marks a proxy backend remote with the host of its upstream only", func() {
		l := load(map[string]string{"gpt.yaml": "name: gpt\nbackend: cloud-proxy\nproxy:\n  upstream_url: https://user:secret@api.example.com:8443/v1/chat/completions\n"})
		hops := l.ServingChain("gpt")
		Expect(hops).To(HaveLen(1))
		Expect(hops[0].Remote).To(BeTrue())
		Expect(hops[0].Upstream).To(Equal("api.example.com"))
	})

	It("walks aliases, failover targets, router candidates, the fallback, the classifier and pipeline stages once each", func() {
		l := load(map[string]string{
			"a.yaml":      "name: a\nbackend: llama-cpp\nparameters:\n  model: a.gguf\n",
			"b.yaml":      "name: b\nbackend: cloud-proxy\nproxy:\n  upstream_url: https://api.example.com/v1/chat/completions\n",
			"alias.yaml":  "name: via-alias\nalias: chain\n",
			"chain.yaml":  "name: chain\nfailover:\n  targets:\n    - model: a\n    - model: b\n",
			"router.yaml": "name: router\nrouter:\n  classifier_model: a\n  fallback: b\n  candidates:\n    - model: via-alias\n      labels: [code]\n",
			"voice.yaml":  "name: voice\npipeline:\n  llm: a\n  tts: missing\n",
		})
		Expect(models(l.ServingChain("via-alias"))).To(Equal([]string{":via-alias", "alias:chain", "failover:a", "failover:b"}))
		Expect(models(l.ServingChain("router"))).To(Equal([]string{":router", "router:via-alias", "alias:chain", "failover:a", "failover:b"}))
		voice := l.ServingChain("voice")
		Expect(models(voice)).To(Equal([]string{":voice", "pipeline:a", "pipeline:missing"}))
		Expect(voice[2].Found).To(BeFalse())
	})

	It("reports the tools attached to a model", func() {
		l := load(map[string]string{"auto.yaml": "name: auto\nbackend: llama-cpp\nparameters:\n  model: a.gguf\nmcp:\n  auto: true\n"})
		Expect(l.ServingChain("auto")[0].Tools).To(Equal([]string{"automatic MCP"}))
	})
})
