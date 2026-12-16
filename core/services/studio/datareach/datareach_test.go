// SPDX-License-Identifier: MIT

package datareach_test

import (
	. "github.com/mudler/LocalAI/core/services/studio/datareach"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Classify", func() {
	local := []ModelHop{{Model: "qwen-local", Found: true, Backend: "llama-cpp"}}
	codes := func(r Result) []string {
		out := make([]string, 0, len(r.Reasons))
		for _, x := range r.Reasons {
			out = append(out, x.Code)
		}
		return out
	}

	Describe("the model", func() {
		It("is local when every model of the chain runs on a backend of this instance", func() {
			r := Classify(Input{Chain: []ModelHop{
				{Model: "chain", Found: true},
				{Model: "a", Via: "failover", Found: true, Backend: "vllm"},
				{Model: "b", Via: "failover", Found: true},
			}})
			Expect(r.Level).To(Equal(Local))
			Expect(r.Reasons[0]).To(Equal(Reason{Code: CodeModelLocal, Level: Local, Subject: "chain", Detail: "vllm", Count: 3, Change: ChangeModel}))
			Expect(codes(r)).To(Equal([]string{CodeModelLocal, CodeNoTools}))
		})

		It("is never local when the model is not known", func() {
			r := Classify(Input{})
			Expect(r.Level).To(Equal(Remote))
			Expect(r.Reasons[0].Code).To(Equal(CodeModelUnknown))
			Expect(r.Reasons[0].Unknown).To(BeTrue())

			r = Classify(Input{Chain: []ModelHop{{Model: "gone"}}})
			Expect(r.Level).To(Equal(Remote))
			Expect(codes(r)).NotTo(ContainElement(CodeModelLocal))
		})

		It("is remote when the model is served through a proxy backend", func() {
			r := Classify(Input{Chain: []ModelHop{{Model: "gpt", Found: true, Backend: "cloud-proxy", Remote: true, Upstream: "api.example.com"}}})
			Expect(r.Level).To(Equal(Remote))
			Expect(r.Reasons[0]).To(Equal(Reason{Code: CodeModelProxy, Level: Remote, Subject: "gpt", Detail: "cloud-proxy", Upstream: "api.example.com", Change: ChangeModel}))
		})

		It("is remote when any failover target, router candidate or alias target is remote", func() {
			for _, via := range []string{"failover", "router", "router_fallback", "router_classifier", "alias", "vision_alias", "pipeline"} {
				r := Classify(Input{Chain: []ModelHop{
					{Model: "front", Found: true},
					{Model: "local", Via: via, Found: true, Backend: "llama-cpp"},
					{Model: "peer", Via: via, Found: true, Backend: "localai-proxy", Remote: true},
				}})
				Expect(r.Level).To(Equal(Remote), via)
				Expect(codes(r)).NotTo(ContainElement(CodeModelLocal), via)
				Expect(r.Reasons[0].Via).To(Equal(via))
			}
		})

		It("is remote when a model of the chain has no configuration or the chain is too deep", func() {
			r := Classify(Input{Chain: []ModelHop{{Model: "front", Found: true, Backend: "llama-cpp"}, {Model: "missing", Via: "failover"}}})
			Expect(r.Level).To(Equal(Remote))
			Expect(r.Reasons[0].Code).To(Equal(CodeModelUnknown))

			r = Classify(Input{Chain: []ModelHop{{Model: "deep", Found: true, Backend: "llama-cpp", TooDeep: true}}})
			Expect(r.Level).To(Equal(Remote))
			Expect(r.Reasons[0].Code).To(Equal(CodeModelTooDeep))
		})

		It("is remote when the model runs on an external gRPC backend at a network address", func() {
			r := Classify(Input{Chain: []ModelHop{{Model: "ext", Found: true, Backend: "my-ext", External: true}}})
			Expect(r.Level).To(Equal(Remote))
			Expect(r.Reasons[0].Code).To(Equal(CodeModelExternal))
			Expect(r.Reasons[0].Unknown).To(BeTrue())
		})

		It("counts tools attached in a model's configuration as tools", func() {
			r := Classify(Input{Chain: []ModelHop{{Model: "m", Found: true, Backend: "llama-cpp", Tools: []string{"MCP servers"}}}})
			Expect(r.Level).To(Equal(Tools))
			Expect(r.Reasons[0].Code).To(Equal(CodeModelTools))
			Expect(codes(r)).To(ContainElement(CodeModelLocal))
		})
	})

	Describe("the tools", func() {
		It("keeps a chat with only local tool groups local", func() {
			r := Classify(Input{Chain: local, Groups: []Group{
				{Name: "files", On: true}, {Name: "memory", On: true}, {Name: "projects", On: true}, {Name: "subagents", On: true},
				{Name: "web", On: false},
			}})
			Expect(r.Level).To(Equal(Local))
			Expect(codes(r)).To(Equal([]string{CodeModelLocal, CodeNoTools}))
		})

		It("makes web search tools", func() {
			r := Classify(Input{Chain: local, Groups: []Group{{Name: "web", On: true, Provider: "builtin"}}})
			Expect(r.Level).To(Equal(Tools))
			Expect(r.Reasons[0]).To(Equal(Reason{Code: CodeWeb, Level: Tools, Subject: "web", Detail: "builtin", Change: ChangeTools}))
		})

		It("never treats a tool group it does not know as local", func() {
			r := Classify(Input{Chain: local, Groups: []Group{{Name: "teleport", On: true}}})
			Expect(r.Level).To(Equal(Tools))
			Expect(r.Reasons[0].Code).To(Equal(CodeUnknownGroup))
			Expect(r.Reasons[0].Unknown).To(BeTrue())
		})

		DescribeTable("bash",
			func(sh *Shell, level Level, code string) {
				r := Classify(Input{Chain: local, Groups: []Group{{Name: "shell", On: true}}, Shell: sh})
				Expect(r.Level).To(Equal(level))
				Expect(codes(r)).To(ContainElement(code))
			},
			Entry("on this machine", &Shell{Host: true}, Tools, CodeShellHost),
			Entry("in a sandbox that does not enforce the network", &Shell{Addon: "sandbox", Preset: "off"}, Tools, CodeShellUnenforced),
			Entry("in a sandbox with registries", &Shell{Addon: "sandbox", Enforced: true, Preset: "registries"}, Tools, CodeShellNetwork),
			Entry("in a sandbox with every host", &Shell{Addon: "sandbox", Enforced: true, Preset: "all"}, Tools, CodeShellNetwork),
			Entry("in an offline sandbox that allows a host", &Shell{Addon: "sandbox", Enforced: true, Preset: "off", AllowRules: 1}, Tools, CodeShellRules),
			Entry("in an offline sandbox", &Shell{Addon: "sandbox", Enforced: true, Preset: "off"}, Local, CodeShellOffline),
			Entry("when it is not known how it runs", nil, Tools, CodeShellUnenforced),
		)

		It("does not count the sandbox add-on twice when it enforces the network", func() {
			r := Classify(Input{Chain: local, Groups: []Group{{Name: "shell", On: true, Provider: "sandbox"}},
				Shell:  &Shell{Addon: "sandbox", Enforced: true, Preset: "off"},
				Addons: []Addon{{ID: "sandbox", Title: "Sandbox"}}})
			Expect(r.Level).To(Equal(Local))
			Expect(codes(r)).To(Equal([]string{CodeModelLocal, CodeShellOffline}))
		})

		It("counts every add-on with tools as tools, with its connections", func() {
			r := Classify(Input{Chain: local, Addons: []Addon{{ID: "ssh", Title: "SSH", Connections: 2}}})
			Expect(r.Level).To(Equal(Tools))
			Expect(r.Reasons[0]).To(Equal(Reason{Code: CodeAddon, Level: Tools, Subject: "ssh", Title: "SSH", Count: 2, Unknown: true, Change: ChangeAddon}))
		})

		It("counts MCP servers and connectors as tools", func() {
			r := Classify(Input{Chain: local, MCPServers: []string{"search"}, Connectors: []Connector{{ID: "c1", Name: "Notes"}}})
			Expect(r.Level).To(Equal(Tools))
			Expect(codes(r)).To(ConsistOf(CodeModelLocal, CodeMCPServer, CodeMCPConnector))
		})

		It("counts a helper model on a proxy as tools, and a local one not at all", func() {
			in := Input{Chain: local, Groups: []Group{{Name: "media", On: true}, {Name: "collections", On: true}}, Helpers: map[string][][]ModelHop{
				"media":       {{{Model: "vision", Found: true, Backend: "cloud-proxy", Remote: true}}},
				"collections": {{{Model: "embed", Found: true, Backend: "llama-cpp"}}},
			}}
			r := Classify(in)
			Expect(r.Level).To(Equal(Tools))
			Expect(r.Reasons[0]).To(Equal(Reason{Code: CodeHelperModel, Level: Tools, Subject: "vision", Detail: "cloud-proxy", Group: "media", Change: ChangeSettings}))
			Expect(codes(r)).To(ConsistOf(CodeModelLocal, CodeHelperModel))

			in.Groups[0].On = false
			Expect(Classify(in).Level).To(Equal(Local))
		})

		It("counts the client tools as tools only when a model of this instance is remote", func() {
			in := Input{Chain: local, Groups: []Group{{Name: "localai_client", On: true}}}
			Expect(Classify(in).Level).To(Equal(Local))
			in.RemoteModels = []string{"gpt", "claude"}
			r := Classify(in)
			Expect(r.Level).To(Equal(Tools))
			Expect(r.Reasons[0].Count).To(Equal(2))
		})

		It("counts saved agents and the admin tools as tools", func() {
			r := Classify(Input{Chain: local, Groups: []Group{{Name: "saved_agents", On: true}, {Name: "localai_admin", On: true}}})
			Expect(r.Level).To(Equal(Tools))
			Expect(codes(r)).To(ConsistOf(CodeModelLocal, CodeSavedAgents, CodeAdminTools))
		})
	})

	It("puts remote over tools and lists the deciding facts first", func() {
		r := Classify(Input{
			Chain:  []ModelHop{{Model: "gpt", Found: true, Backend: "cloud-proxy", Remote: true}},
			Groups: []Group{{Name: "web", On: true}},
			Addons: []Addon{{ID: "ssh"}},
		})
		Expect(r.Level).To(Equal(Remote))
		Expect(codes(r)).To(Equal([]string{CodeModelProxy, CodeWeb, CodeAddon}))
	})
})
