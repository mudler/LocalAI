package builtins_test

import (
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the action policy of an unattended run", func() {
	read := builtins.ActTool{Name: "list", Read: true, Class: builtins.ClassAddons, AddonID: "notes"}
	write := builtins.ActTool{Name: "write_file", Class: builtins.ClassFiles}
	addon := builtins.ActTool{Name: "post", Class: builtins.ClassAddons, AddonID: "notes"}
	credential := builtins.ActTool{Name: "push", Class: builtins.ClassAddons, AddonID: "git", External: true}
	send := builtins.ActTool{Name: "reply", Class: builtins.ClassSend}
	spend := builtins.ActTool{Name: "mcp_search", Class: builtins.ClassSpend}

	DescribeTable("decides each tool by the mode and the grants",
		func(p builtins.ActPolicy, t builtins.ActTool, allowed bool, reason, missing string) {
			v := p.Decide(t)
			Expect(v.Allowed).To(Equal(allowed))
			Expect(v.Reason).To(Equal(reason))
			Expect(v.Missing).To(Equal(missing))
			if allowed {
				Expect(v.Sentence).To(BeEmpty())
			} else {
				Expect(v.Sentence).To(ContainSubstring("I did not run " + t.Name))
			}
		},
		// A read always runs, even when the run is fixed to read only.
		Entry("read, no grants", builtins.ActPolicy{}, read, true, "read", ""),
		Entry("read, read only", builtins.ActPolicy{ReadOnly: true}, read, true, "read", ""),
		// Deny by default.
		Entry("file write, no grants", builtins.ActPolicy{}, write, false, "not_granted", "act.files"),
		Entry("add-on action, no grants", builtins.ActPolicy{}, addon, false, "not_granted", "act.addons:notes"),
		Entry("send, no grants", builtins.ActPolicy{}, send, false, "not_granted", "act.send"),
		Entry("external tool, no grants", builtins.ActPolicy{}, spend, false, "not_granted", "act.spend"),
		// Each class needs its own grant.
		Entry("file write with act.files", builtins.ActPolicy{Held: []string{"act.files"}}, write, true, "granted", ""),
		Entry("file write with act.addons only", builtins.ActPolicy{Held: []string{"act.addons", "act.send", "act.spend"}}, write, false, "not_granted", "act.files"),
		Entry("add-on action with act.addons", builtins.ActPolicy{Held: []string{"act.addons"}}, addon, true, "granted", ""),
		Entry("add-on action with act.addons for this add-on", builtins.ActPolicy{Held: []string{"act.addons:notes"}}, addon, true, "granted", ""),
		Entry("add-on action with act.addons for another add-on", builtins.ActPolicy{Held: []string{"act.addons:other"}}, addon, false, "not_granted", "act.addons:notes"),
		Entry("send with act.send", builtins.ActPolicy{Held: []string{"act.send"}}, send, true, "granted", ""),
		Entry("external tool with act.spend", builtins.ActPolicy{Held: []string{"act.spend"}}, spend, true, "granted", ""),
		// A credentialed add-on action also reaches outside.
		Entry("credentialed action with act.addons only", builtins.ActPolicy{Held: []string{"act.addons"}}, credential, false, "not_granted", "act.spend"),
		Entry("credentialed action with both", builtins.ActPolicy{Held: []string{"act.addons", "act.spend"}}, credential, true, "granted", ""),
		// A read only run refuses every action, whatever it holds.
		Entry("read only run with every grant, file write", builtins.ActPolicy{ReadOnly: true, Held: builtins.ActGrants()}, write, false, "read_only", ""),
		Entry("read only run with every grant, add-on action", builtins.ActPolicy{ReadOnly: true, Held: builtins.ActGrants()}, addon, false, "read_only", ""),
		Entry("read only run with every grant, send", builtins.ActPolicy{ReadOnly: true, Held: builtins.ActGrants()}, send, false, "read_only", ""),
		Entry("read only run with every grant, external tool", builtins.ActPolicy{ReadOnly: true, Held: builtins.ActGrants()}, spend, false, "read_only", ""),
		// A tool with no class is refused, never assumed harmless.
		Entry("unclassified tool with every grant", builtins.ActPolicy{Held: builtins.ActGrants()}, builtins.ActTool{Name: "mystery"}, false, "not_granted", "act.unclassified"),
	)

	It("names the grants a trigger may carry", func() {
		for _, ok := range []string{"act.files", "act.addons", "act.send", "act.spend", "act.addons:notes", "act.addons:git.hub"} {
			Expect(builtins.ValidActGrant(ok)).To(BeTrue(), ok)
		}
		for _, bad := range []string{"", "files", "act.", "act.addons:", "act.addons:Bad Name", "act.other", "memory.write"} {
			Expect(builtins.ValidActGrant(bad)).To(BeFalse(), bad)
		}
	})
})

var _ = Describe("the action policy of a run a person watches", func() {
	send := builtins.ActTool{Name: "reply", Class: builtins.ClassSend, ArgsHash: "h1"}
	bash := builtins.ActTool{Name: "bash", Class: builtins.ClassFiles, External: true, ArgsHash: "h1"}
	ceiling := []string{builtins.ClassFiles, builtins.ClassSend, builtins.ClassSpend}
	once := func(tool, hash string, missing ...string) []builtins.OnceGrant {
		return []builtins.OnceGrant{{ID: "r1", Tool: tool, ArgsHash: hash, Missing: missing}}
	}

	It("asks when the ceiling would admit what is missing, and names every missing grant", func() {
		v := builtins.ActPolicy{Attended: true, Ceiling: ceiling}.Decide(bash)
		Expect(v.Allowed).To(BeFalse())
		Expect(v.Ask).To(BeTrue())
		Expect(v.MissingAll).To(Equal([]string{builtins.ClassFiles, builtins.ClassSpend}))
		Expect(v.Sentence).To(ContainSubstring("I asked the owner"))
	})

	It("does not ask for a grant above the ceiling, nor for an unclassified tool", func() {
		v := builtins.ActPolicy{Attended: true, Ceiling: []string{builtins.ClassFiles}}.Decide(bash)
		Expect(v.Ask).To(BeFalse())
		Expect(v.Reason).To(Equal("above_ceiling"))
		u := builtins.ActPolicy{Attended: true, Ceiling: ceiling}.Decide(builtins.ActTool{Name: "x", Class: "weird"})
		Expect(u.Ask).To(BeFalse())
		Expect(u.Allowed).To(BeFalse())
	})

	It("never asks of a read only run, and a one-use grant does not override it", func() {
		p := builtins.ActPolicy{Attended: true, ReadOnly: true, Ceiling: ceiling, Once: once("reply", "h1", builtins.ClassSend)}
		v := p.Decide(send)
		Expect(v.Allowed).To(BeFalse())
		Expect(v.Ask).To(BeFalse())
		Expect(v.Reason).To(Equal("read_only"))
	})

	It("allows a call by a one-use grant for the same tool and arguments only", func() {
		p := builtins.ActPolicy{Attended: true, Ceiling: ceiling, Once: once("reply", "h1", builtins.ClassSend)}
		v := p.Decide(send)
		Expect(v.Allowed).To(BeTrue())
		Expect(v.Reason).To(Equal("once"))
		Expect(v.GrantID).To(Equal("r1"))
		other := send
		other.ArgsHash = "h2"
		Expect(p.Decide(other).Allowed).To(BeFalse(), "other arguments")
		nohash := send
		nohash.ArgsHash = ""
		Expect(p.Decide(nohash).Allowed).To(BeFalse(), "a call with no hash never matches")
		Expect(p.Decide(builtins.ActTool{Name: "other", Class: builtins.ClassSend, ArgsHash: "h1"}).Allowed).To(BeFalse(), "another tool")
		// A grant that stands in for send does not cover files and spend too.
		p.Once = once("bash", "h1", builtins.ClassFiles)
		Expect(p.Decide(bash).Allowed).To(BeFalse(), "it must cover every missing grant")
	})

	It("lets a lowered ceiling win over a one-use grant", func() {
		p := builtins.ActPolicy{Attended: true, Ceiling: []string{builtins.ClassFiles}, Once: once("reply", "h1", builtins.ClassSend)}
		Expect(p.Decide(send).Allowed).To(BeFalse())
	})

	It("allows what the run holds, and reads", func() {
		Expect(builtins.ActPolicy{Attended: true, Held: []string{builtins.ClassSend}}.Decide(send).Allowed).To(BeTrue())
		Expect(builtins.ActPolicy{Attended: true}.Decide(builtins.ActTool{Name: "ls", Read: true}).Allowed).To(BeTrue())
	})

	It("leaves the unattended answer as it was", func() {
		v := builtins.ActPolicy{}.Decide(send)
		Expect(v.Ask).To(BeFalse())
		Expect(v.Missing).To(Equal(builtins.ClassSend))
		Expect(v.Reason).To(Equal("not_granted"))
	})
})
