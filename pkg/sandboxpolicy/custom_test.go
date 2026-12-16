// SPDX-License-Identifier: MIT
package sandboxpolicy_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestSandboxPolicySpecs(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Sandbox policy")
}

var customImage = "registry.example/tools@sha256:" + strings.Repeat("a", 64)

func custom(id string) sandboxpolicy.CustomProfile {
	return sandboxpolicy.CustomProfile{ID: id, Title: "Data", Description: "Data work.", Image: customImage, Tools: []string{"duckdb"}}
}

var _ = Describe("Custom sandbox profiles", func() {
	It("accepts five profiles, with limits of zero or in range", func() {
		var list []sandboxpolicy.CustomProfile
		for i := range sandboxpolicy.MaxCustomProfiles {
			list = append(list, custom(fmt.Sprintf("p%d", i)))
		}
		list[0].Tools = nil
		list[1].CPUs, list[1].MemoryMiB, list[1].DiskMiB = contract.MaxProfileCPUs, sandboxpolicy.MinMemoryMiB, sandboxpolicy.MinDiskMiB
		list[2].Tools = nil
		for i := range sandboxpolicy.MaxCustomTools {
			list[2].Tools = append(list[2].Tools, fmt.Sprintf("t%d", i))
		}
		Expect(sandboxpolicy.ValidateCustom(list)).To(Succeed())
		Expect(sandboxpolicy.ValidateCustom(nil)).To(Succeed())
	})

	It("refuses more than five profiles and a repeated ID", func() {
		var list []sandboxpolicy.CustomProfile
		for i := range sandboxpolicy.MaxCustomProfiles + 1 {
			list = append(list, custom(fmt.Sprintf("p%d", i)))
		}
		Expect(sandboxpolicy.ValidateCustom(list)).To(MatchError(sandboxpolicy.ErrInvalid))
		err := sandboxpolicy.ValidateCustom([]sandboxpolicy.CustomProfile{custom("data"), custom("data")})
		Expect(err).To(MatchError(sandboxpolicy.ErrInvalid))
		Expect(err).To(MatchError(ContainSubstring(`"data"`)))
	})

	DescribeTable("refuses a bad profile and names the profile and the field",
		func(field string, edit func(*sandboxpolicy.CustomProfile)) {
			p := custom("data")
			edit(&p)
			err := sandboxpolicy.ValidateCustom([]sandboxpolicy.CustomProfile{p})
			Expect(err).To(MatchError(sandboxpolicy.ErrInvalid))
			Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf("%q", p.ID))))
			Expect(err).To(MatchError(ContainSubstring(field)))
		},
		Entry("the ID base", "ID", func(p *sandboxpolicy.CustomProfile) { p.ID = "base" }),
		Entry("the ID media", "ID", func(p *sandboxpolicy.CustomProfile) { p.ID = "media" }),
		Entry("the ID office", "ID", func(p *sandboxpolicy.CustomProfile) { p.ID = "office" }),
		Entry("a bad ID", "ID", func(p *sandboxpolicy.CustomProfile) { p.ID = "Bad_ID" }),
		Entry("a tag image", "image", func(p *sandboxpolicy.CustomProfile) { p.Image = "registry.example/tools:latest" }),
		Entry("a local layout", "image", func(p *sandboxpolicy.CustomProfile) { p.Image = "oci-layout:/x@sha256:" + strings.Repeat("a", 64) }),
		Entry("a very long image", "image", func(p *sandboxpolicy.CustomProfile) {
			p.Image = strings.Repeat("a", 500) + "@sha256:" + strings.Repeat("a", 64)
		}),
		Entry("an empty title", "title", func(p *sandboxpolicy.CustomProfile) { p.Title = "" }),
		Entry("a long description", "description", func(p *sandboxpolicy.CustomProfile) { p.Description = strings.Repeat("d", 201) }),
		Entry("too little memory", "memory_mib", func(p *sandboxpolicy.CustomProfile) { p.MemoryMiB = 1 }),
		Entry("too much memory", "memory_mib", func(p *sandboxpolicy.CustomProfile) { p.MemoryMiB = contract.MaxProfileMemoryMiB + 1 }),
		Entry("too many CPUs", "cpus", func(p *sandboxpolicy.CustomProfile) { p.CPUs = contract.MaxProfileCPUs + 1 }),
		Entry("negative CPUs", "cpus", func(p *sandboxpolicy.CustomProfile) { p.CPUs = -1 }),
		Entry("too little disk", "disk_mib", func(p *sandboxpolicy.CustomProfile) { p.DiskMiB = 1 }),
		Entry("too much disk", "disk_mib", func(p *sandboxpolicy.CustomProfile) { p.DiskMiB = contract.MaxProfileDiskMiB + 1 }),
		Entry("25 tools", "tools", func(p *sandboxpolicy.CustomProfile) {
			p.Tools = nil
			for i := range sandboxpolicy.MaxCustomTools + 1 {
				p.Tools = append(p.Tools, fmt.Sprintf("t%d", i))
			}
		}),
		Entry("a repeated tool", "tool", func(p *sandboxpolicy.CustomProfile) { p.Tools = []string{"a", "a"} }),
		Entry("a long tool name", "tool", func(p *sandboxpolicy.CustomProfile) { p.Tools = []string{strings.Repeat("t", 41)} }),
	)
})

var _ = Describe("Merging custom sandbox profiles", func() {
	declared := func(ids ...string) *contract.ExecutionDescriptor {
		e := &contract.ExecutionDescriptor{Class: contract.ExecutionClassCommands, CustomProfiles: true}
		for _, id := range ids {
			e.Profiles = append(e.Profiles, contract.ExecutionProfile{ID: id, Title: id, Description: id, Tools: []contract.ProfileTool{{Name: "bash"}, {Name: "jq"}}})
		}
		return e
	}

	It("returns the descriptor itself when there is nothing to add", func() {
		Expect(sandboxpolicy.Merge(nil, []sandboxpolicy.CustomProfile{custom("data")})).To(BeNil())
		e := declared("base")
		Expect(sandboxpolicy.Merge(e, nil)).To(BeIdenticalTo(e))
		e.CustomProfiles = false
		Expect(sandboxpolicy.Merge(e, []sandboxpolicy.CustomProfile{custom("data")})).To(BeIdenticalTo(e))
	})

	It("appends after the declared profiles, with the tools of base first", func() {
		e := declared("base", "media")
		e.Profiles = e.Profiles[:2:2]
		p := custom("data")
		p.CPUs, p.MemoryMiB, p.DiskMiB, p.Tools = 2, 512, 1024, []string{"jq", "duckdb"}
		m := sandboxpolicy.Merge(e, []sandboxpolicy.CustomProfile{p})
		Expect(e.Profiles).To(HaveLen(2))
		Expect(m.Profiles).To(HaveLen(3))
		got := m.Profiles[2]
		Expect(got).To(Equal(contract.ExecutionProfile{ID: "data", Title: "Data", Description: "Data work.", CPUs: 2, MemoryMiB: 512, DiskMiB: 1024,
			Tools: []contract.ProfileTool{{Name: "bash"}, {Name: "jq"}, {Name: "duckdb"}}}))
		Expect(contract.ValidateExecutionProfile(got)).To(Succeed())
	})

	It("does not write into the declared slice", func() {
		e := declared("base")
		e.Profiles = append(make([]contract.ExecutionProfile, 0, 4), e.Profiles...)
		sandboxpolicy.Merge(e, []sandboxpolicy.CustomProfile{custom("data")})
		Expect(e.Profiles[:2][1]).To(BeZero())
	})

	It("cuts the tool list at the contract maximum", func() {
		e := declared("base")
		e.Profiles[0].Tools = nil
		for i := range contract.MaxProfileTools - 1 {
			e.Profiles[0].Tools = append(e.Profiles[0].Tools, contract.ProfileTool{Name: fmt.Sprintf("b%d", i)})
		}
		p := custom("data")
		p.Tools = []string{"one", "two"}
		got := sandboxpolicy.Merge(e, []sandboxpolicy.CustomProfile{p}).Profiles[1]
		Expect(got.Tools).To(HaveLen(contract.MaxProfileTools))
		Expect(got.Tools[contract.MaxProfileTools-1].Name).To(Equal("one"))
		Expect(contract.ValidateExecutionProfile(got)).To(Succeed())
	})

	It("skips a declared ID and stops at the contract maximum of profiles", func() {
		e := declared("base", "a", "b", "c", "data")
		list := []sandboxpolicy.CustomProfile{custom("data"), custom("p1"), custom("p2"), custom("p3"), custom("p4")}
		m := sandboxpolicy.Merge(e, list)
		var ids []string
		for _, p := range m.Profiles {
			ids = append(ids, p.ID)
		}
		Expect(ids).To(Equal([]string{"base", "a", "b", "c", "data", "p1", "p2", "p3"}))
		Expect(m.Profiles[4].Title).To(Equal("data"))
	})
})
