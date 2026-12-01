package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/datareach"
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/session"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("classifyReach", func() {
	localChain := func(model string) []datareach.ModelHop {
		if model == "proxied-vision" {
			return []datareach.ModelHop{{Model: model, Found: true, Backend: "cloud-proxy", Remote: true}}
		}
		return []datareach.ModelHop{{Model: model, Found: true, Backend: "llama-cpp"}}
	}
	svc := func(mod func(*Deps)) *Service {
		s := &Service{d: Deps{ModelReach: localChain, IsAdmin: func(context.Context, string) bool { return false }}}
		if mod != nil {
			mod(&s.d)
		}
		return s
	}
	rec := session.ChatRecord{Principal: "alice", Model: "chat-model"}
	codes := func(r datareach.Result) []string {
		var out []string
		for _, x := range r.Reasons {
			out = append(out, x.Code)
		}
		return out
	}

	It("reads the groups, add-ons, MCP servers and connectors that are on and usable", func() {
		panel := ToolsPanel{
			Builtins: []BuiltinGroup{
				{Group: "web", Usable: true, Provider: BuiltinProvider},
				{Group: "files", Usable: true},
				{Group: "history", Off: true, Usable: true},
			},
			Addons: []AddonInfo{
				{ID: "ssh", Title: "SSH", Tools: 3, Credentialed: true, Enabled: ConnectionSet{Items: []Connection{{ID: "b1"}}}},
				{ID: "mail", Tools: 2, Credentialed: true},
				{ID: "notes", Tools: 2, Off: true},
			},
			Servers:    []ModelMCPServerSwitch{{Name: "on", Usable: true}, {Name: "off", Off: true, Usable: true}, {Name: "unusable"}},
			Connectors: []ConnectorSwitch{{ID: "c1", Name: "Docs", Usable: true}},
		}
		r := svc(nil).classifyReach(context.Background(), rec, panel, EgressView{})
		Expect(r.Level).To(Equal(datareach.Tools))
		Expect(codes(r)).To(ConsistOf("model_local", "web", "addon", "mcp_server", "mcp_connector"))
		for _, x := range r.Reasons {
			if x.Code == "addon" {
				Expect(x.Subject).To(Equal("ssh"))
				Expect(x.Count).To(Equal(1))
			}
		}
	})

	DescribeTable("bash",
		func(provider string, net EgressView, want string, level datareach.Level) {
			panel := ToolsPanel{Builtins: []BuiltinGroup{{Group: "shell", Usable: true, Provider: provider}},
				Addons: []AddonInfo{{ID: "sandbox", Tools: 1}}}
			if provider == BuiltinProvider {
				panel.Addons = nil
			}
			r := svc(nil).classifyReach(context.Background(), rec, panel, net)
			Expect(codes(r)).To(ContainElement(want))
			Expect(r.Level).To(Equal(level))
		},
		Entry("on this machine", BuiltinProvider, EgressView{AppliesReason: EgressAppliesHost}, "shell_host", datareach.Tools),
		Entry("in a sandbox that does not enforce", "sandbox", EgressView{AppliesReason: EgressAppliesNone, Effective: egress.PresetOff}, "shell_unenforced", datareach.Tools),
		Entry("in an offline sandbox", "sandbox", EgressView{Applies: true, Effective: egress.PresetOff}, "shell_offline", datareach.Local),
		Entry("in an offline sandbox that allows a host", "sandbox", EgressView{Applies: true, Effective: egress.PresetOff,
			Rules: []EgressRuleView{{Rule: egress.Rule{Host: "example.com", Port: 443, Allow: true}}}}, "shell_rules", datareach.Tools),
		Entry("in a sandbox with registries", "sandbox", EgressView{Applies: true, Effective: egress.PresetRegistries}, "shell_network", datareach.Tools),
	)

	It("walks the helper models of the groups that are on", func() {
		s := svc(func(d *Deps) {
			d.HelperModels = func(string) map[string][]string {
				return map[string][]string{"media": {"proxied-vision", ""}, "collections": {"embed"}}
			}
		})
		panel := ToolsPanel{Builtins: []BuiltinGroup{{Group: "media", Usable: true}, {Group: "collections", Usable: true}}}
		r := s.classifyReach(context.Background(), rec, panel, EgressView{})
		Expect(r.Level).To(Equal(datareach.Tools))
		Expect(r.Reasons[0].Code).To(Equal("helper_model"))
		Expect(r.Reasons[0].Subject).To(Equal("proxied-vision"))
	})

	It("is remote without a model resolver, and hides the upstream from people who are not administrators", func() {
		r := (&Service{}).classifyReach(context.Background(), rec, ToolsPanel{}, EgressView{})
		Expect(r.Level).To(Equal(datareach.Remote))

		s := svc(func(d *Deps) {
			d.ModelReach = func(m string) []datareach.ModelHop {
				return []datareach.ModelHop{{Model: m, Found: true, Backend: "cloud-proxy", Remote: true, Upstream: "api.example.com"}}
			}
		})
		r = s.classifyReach(context.Background(), rec, ToolsPanel{}, EgressView{})
		Expect(r.Level).To(Equal(datareach.Remote))
		Expect(r.Reasons[0].Upstream).To(BeEmpty())
		s.d.IsAdmin = nil
		Expect(s.classifyReach(context.Background(), rec, ToolsPanel{}, EgressView{}).Reasons[0].Upstream).To(Equal("api.example.com"))
	})
})
