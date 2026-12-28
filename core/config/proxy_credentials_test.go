// SPDX-License-Identifier: MIT
package config

import (
	"bytes"
	"encoding/json"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
	"log/slog"
)

var _ = Describe("Proxy credentials", func() {
	It("preserves and resolves a direct admin credential", func() {
		var p ProxyConfig
		Expect(json.Unmarshal([]byte(`{"api_key":"fake-direct-key"}`), &p)).To(Succeed())
		key, err := p.ResolveAPIKey(nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(key).To(Equal("fake-direct-key"))
		encoded, err := json.Marshal(p)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(encoded)).To(ContainSubstring(`"api_key":"fake-direct-key"`))
	})
	It("rejects direct credentials combined with another source", func() {
		var c ModelConfig
		Expect(json.Unmarshal([]byte(`{"proxy":{"api_key":"fake-key","api_key_env":"OTHER"}}`), &c)).To(Succeed())
		_, err := c.Validate()
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Proxy credential logging", func() {
	It("keeps secrets out of structured config logs without changing storage", func() {
		var output bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&output, nil))
		c := ModelConfig{Proxy: ProxyConfig{APIKey: "fake-direct-secret"}, Environment: map[string]string{"KEY": "fake-env-secret"}}
		logger.Info("config", "config", c, "proxy", c.Proxy)
		Expect(output.String()).NotTo(ContainSubstring("fake-direct-secret"))
		Expect(output.String()).NotTo(ContainSubstring("fake-env-secret"))
		data, err := yaml.Marshal(c)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(ContainSubstring("fake-direct-secret"))
	})
})

var _ = Describe("Proxy remote", func() {
	It("round-trips through YAML without a credential", func() {
		var c ModelConfig
		Expect(yaml.Unmarshal([]byte("name: m\nbackend: localai-proxy\nproxy:\n  upstream_url: https://remote.example.com\n  remote: conn-1\n"), &c)).To(Succeed())
		Expect(c.Proxy.Remote).To(Equal("conn-1"))
		out, err := yaml.Marshal(c)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(ContainSubstring("remote: conn-1"))
		Expect(string(out)).NotTo(ContainSubstring("api_key"))
	})
	for name, p := range map[string]ProxyConfig{
		"api_key":      {Remote: "c", APIKey: "k"},
		"api_key_env":  {Remote: "c", APIKeyEnv: "E"},
		"api_key_file": {Remote: "c", APIKeyFile: "/f"},
	} {
		It("rejects a remote combined with "+name, func() {
			err := p.validateCredentialSources()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("remote"))
		})
	}
	It("accepts a remote alone", func() {
		Expect(ProxyConfig{Remote: "c"}.validateCredentialSources()).To(Succeed())
	})
})

var _ = Describe("Cloud proxy OAuth", func() {
	It("requires explicit opt-in, independent of the wire format", func() {
		var c ModelConfig
		Expect(yaml.Unmarshal([]byte("name: m\nbackend: cloud-proxy\nproxy:\n  provider: openai\n"), &c)).To(Succeed())
		Expect(c.Proxy.OAuth).To(BeEmpty())
		c.Proxy.OAuth = "openai"
		_, err := c.Validate()
		Expect(err).NotTo(HaveOccurred())
		c.Backend = "localai-proxy"
		_, err = c.Validate()
		Expect(err).To(HaveOccurred())
	})

	It("keeps mode unset for OAuth and defaults ordinary proxies to passthrough", func() {
		cfg := ModelConfig{Name: "cloud", Backend: "cloud-proxy", Proxy: ProxyConfig{OAuth: "openai"}}
		cfg.SetDefaults()
		Expect(cfg.Proxy.Mode).To(BeEmpty())
		Expect(cfg.IsCloudProxyBackendPassthrough()).To(BeFalse())
		Expect(cfg.UsesCloudProxyForward()).To(BeTrue())
		_, err := cfg.Validate()
		Expect(err).NotTo(HaveOccurred())
		for _, mode := range []string{ProxyModePassthrough, ProxyModeTranslate} {
			cfg.Proxy.Mode = mode
			cfg.SetDefaults()
			_, err = cfg.Validate()
			Expect(err).To(MatchError(ContainSubstring("omit proxy.mode")))
		}
		cfg.Proxy = ProxyConfig{}
		cfg.SetDefaults()
		Expect(cfg.Proxy.Mode).To(Equal(ProxyModePassthrough))
		Expect(cfg.IsCloudProxyBackendPassthrough()).To(BeTrue())
		Expect(cfg.UsesCloudProxyForward()).To(BeTrue())
	})

	It("rejects conflicting credentials, unsupported providers and alternate destinations", func() {
		for _, p := range []ProxyConfig{
			{OAuth: "other"}, {OAuth: "openai", Provider: "anthropic"},
			{OAuth: "openai", Mode: "translate"}, {OAuth: "openai", Remote: "shared"},
			{OAuth: "openai", APIKey: "secret"}, {OAuth: "openai", APIKeyEnv: "KEY"},
			{OAuth: "openai", APIKeyFile: "key"}, {OAuth: "openai", UpstreamURL: OpenAIResponsesURL + ".example.org"},
		} {
			Expect(p.validateCredentialSources()).To(HaveOccurred())
		}
	})
})
