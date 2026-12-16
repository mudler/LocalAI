// SPDX-License-Identifier: MIT
package contract

import (
	"context"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Agent resource scope", func() {
	scoped := func() Manifest {
		raw, e := os.ReadFile("../../../addons/tables/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		m, e := ParseManifest(raw)
		Expect(e).NotTo(HaveOccurred())
		m.Capabilities.UI.Glyph = ""
		m.Capabilities.Events, m.Capabilities.HostOperations = nil, nil
		m.FeatureLevel = AgentScopeFeatureLevel
		m.Capabilities.Resources.AgentScoped = true
		return m
	}

	It("is level 33 and the host has it", func() {
		Expect(AgentScopeFeatureLevel).To(Equal(uint64(33)))
		Expect(HostFeatureLevel).To(BeNumerically(">=", AgentScopeFeatureLevel))
	})

	It("accepts agentDefault all with agentScoped and counts it as level 33", func() {
		m := scoped()
		m.Capabilities.Resources.AgentDefault = AgentDefaultAll
		Expect(m.usedFeatureLevel()).To(Equal(AgentScopeFeatureLevel))
		Expect(ValidateManifest(m, compatible())).To(Succeed())
		m.FeatureLevel = 31
		Expect(ValidateManifest(m, compatible())).To(MatchError(ContainSubstring("must declare featureLevel 33")))
	})

	It("is refused by a host of level 31", func() {
		m := scoped()
		m.Capabilities.Resources.AgentDefault = AgentDefaultAll
		h := compatible()
		h.FeatureLevel = 31
		err := ValidateManifest(m, h)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("needs a newer LocalAI"))
	})

	It("refuses agentDefault without agentScoped and other values", func() {
		m := scoped()
		m.Capabilities.Resources.AgentScoped = false
		m.Capabilities.Resources.AgentDefault = AgentDefaultAll
		Expect(ValidateManifest(m, compatible())).To(MatchError(ContainSubstring("agentDefault")))
		for _, v := range []string{"none", "All", "write"} {
			m = scoped()
			m.Capabilities.Resources.AgentDefault = v
			Expect(ValidateManifest(m, compatible())).To(MatchError(ContainSubstring("agentDefault")), v)
		}
	})

	It("validates an agent limit", func() {
		many := &AgentLimit{}
		for i := 0; i <= MaxAgentLimitEntries; i++ {
			many.Resources = append(many.Resources, AgentLimitEntry{ResourceID: "r" + strings.Repeat("a", 3) + string(rune('a'+i%26)) + strings.Repeat("b", i/26), Mode: "read"})
		}
		Expect(ValidAgentLimit(nil)).To(BeTrue())
		Expect(ValidAgentLimit(&AgentLimit{})).To(BeTrue())
		Expect(ValidAgentLimit(&AgentLimit{Resources: []AgentLimitEntry{{"r1", "read"}, {"r2", "write"}}})).To(BeTrue())
		Expect(ValidAgentLimit(many)).To(BeFalse())
		Expect(ValidAgentLimit(&AgentLimit{Resources: []AgentLimitEntry{{"r1", "admin"}}})).To(BeFalse())
		Expect(ValidAgentLimit(&AgentLimit{Resources: []AgentLimitEntry{{"r1", "read"}, {"r1", "write"}}})).To(BeFalse())
		Expect(ValidAgentLimit(&AgentLimit{Resources: []AgentLimitEntry{{"", "read"}}})).To(BeFalse())
		Expect(ValidAgentLimit(&AgentLimit{Resources: []AgentLimitEntry{{"*", "read"}}})).To(BeFalse())
	})

	It("refuses an envelope with a bad limit", func() {
		v := envelope()
		v.Request.AgentLimit = &AgentLimit{Resources: []AgentLimitEntry{{"r1", "nope"}}}
		Expect(v.Validate(time.Date(2029, 1, 1, 0, 0, 0, 0, time.UTC), DefaultLimits())).To(MatchError("invalid agent limit"))
		v.Request.AgentLimit = &AgentLimit{Resources: []AgentLimitEntry{{"r1", "read"}}}
		Expect(v.Validate(time.Date(2029, 1, 1, 0, 0, 0, 0, time.UTC), DefaultLimits())).To(Succeed())
	})

	It("allows by mode, and a nil limit allows everything", func() {
		var none *AgentLimit
		Expect(none.Allows("r9", true)).To(BeTrue())
		l := &AgentLimit{Resources: []AgentLimitEntry{{"r1", "read"}, {"r2", "write"}}}
		Expect(l.Allows("r1", false)).To(BeTrue())
		Expect(l.Allows("r1", true)).To(BeFalse())
		Expect(l.Allows("r2", true)).To(BeTrue())
		Expect(l.Allows("r3", false)).To(BeFalse())
		Expect((&AgentLimit{}).Allows("r1", false)).To(BeFalse())
	})

	It("carries the limit in a context", func() {
		_, ok := AgentLimitFrom(context.Background())
		Expect(ok).To(BeFalse())
		l := &AgentLimit{Resources: []AgentLimitEntry{{"r1", "read"}}}
		got, ok := AgentLimitFrom(WithAgentLimit(context.Background(), l))
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(l))
		got, ok = AgentLimitFrom(WithAgentLimit(context.Background(), nil))
		Expect(ok).To(BeTrue())
		Expect(got).To(BeNil())
	})

	It("refuses a notify resourceId that is not an id", func() {
		Expect((&NotifyRequest{Text: "hi", ResourceID: "x y"}).Validate()).To(HaveOccurred())
		Expect((&NotifyRequest{Text: "hi", ResourceID: "r1"}).Validate()).To(Succeed())
	})
})
