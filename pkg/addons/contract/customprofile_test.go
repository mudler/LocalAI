// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Custom execution profiles", func() {
	digest := "@sha256:" + strings.Repeat("a", 64)
	profile := ExecutionProfile{ID: FallbackProfile, Title: "Base", Description: "The base environment.",
		Tools: []ProfileTool{{Name: "jq"}}}

	DescribeTable("accepts an image named by digest",
		func(ref string) { Expect(ValidImageRef(ref)).To(BeTrue()) },
		Entry("with a path", "reg.example/a/b"+digest),
		Entry("with a port", "reg.example:5000/a"+digest),
	)

	DescribeTable("refuses any other reference",
		func(ref string) { Expect(ValidImageRef(ref)).To(BeFalse()) },
		Entry("a tag", "a:latest"),
		Entry("a short digest", "a@sha256:12"),
		Entry("a local layout", "oci-layout:/x"+digest),
		Entry("an overlay", "overlay:a"+digest),
		Entry("no name", digest),
		Entry("a trailing newline", "a"+digest+"\n"),
	)

	It("gives each image a short revision", func() {
		a := ImageRev("reg.example/a" + digest)
		b := ImageRev("reg.example/a@sha256:" + strings.Repeat("b", 64))
		Expect(a).To(HaveLen(16))
		Expect(b).To(HaveLen(16))
		Expect(a).NotTo(Equal(b))
	})

	It("checks one profile on its own", func() {
		Expect(ValidateExecutionProfile(profile)).To(Succeed())
		bad := profile
		bad.Tools = nil
		Expect(ValidateExecutionProfile(bad)).To(MatchError(HavePrefix(`profile "base": `)))
	})

	Describe("the manifest", func() {
		manifest := func(level uint64, profiles ...ExecutionProfile) Manifest {
			m, err := ParseManifest(fixture())
			Expect(err).NotTo(HaveOccurred())
			m.FeatureLevel = level
			m.Capabilities = Capabilities{
				Tools:   []string{"run"},
				Actions: true,
				ToolDefinitions: []ToolDefinition{{Name: "run", Description: "Run a command.", Kind: ToolKindAction,
					InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
					Shadows:     "bash",
					Execution:   &ExecutionDescriptor{Class: ExecutionClassCommands, Profiles: profiles, CustomProfiles: true}}},
			}
			return m
		}
		host := func(level uint64) HostCompatibility {
			h := compatible()
			h.SDK = 0
			h.FeatureLevel = level
			return h
		}

		It("needs feature level 22 for customProfiles", func() {
			Expect(ValidateManifest(manifest(14, profile), host(HostFeatureLevel))).To(MatchError(ContainSubstring("must declare featureLevel 22")))
			Expect(HostFeatureLevel).To(BeNumerically(">=", CustomProfilesFeatureLevel))
			Expect(ValidateManifest(manifest(22, profile), host(HostFeatureLevel))).To(Succeed())
		})
		It("is refused by a level 21 host", func() {
			Expect(ValidateManifest(manifest(22, profile), host(21))).To(MatchError("needs a newer LocalAI"))
		})
		It("refuses customProfiles without profiles", func() {
			Expect(ValidateManifest(manifest(22), host(HostFeatureLevel))).To(MatchError(ContainSubstring("customProfiles needs profiles")))
		})
	})
})
