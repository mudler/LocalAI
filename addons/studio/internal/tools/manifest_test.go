// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/studio/internal/store"
	"github.com/mudler/LocalAI/addons/studio/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The manifest is what the host reads to decide who may call which tool. These
// specs hold the studio manifest to the page-only rule: the history belongs to
// the signed-in person and only the add-on's own page reads or changes it.
var _ = Describe("studio manifest", func() {
	var m contract.Manifest
	BeforeEach(func() {
		raw, err := os.ReadFile("../../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err = contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
	})

	It("keeps the owner's own data, with no credential and no resource list", func() {
		c := m.Capabilities
		Expect(c.OwnerData).To(BeTrue())
		Expect(c.Resources).To(BeNil())
		Expect(c.Credentials).To(BeEmpty())
		Expect(m.FeatureLevel).To(BeNumerically(">=", 3))
	})

	It("offers no tool to a model: every tool is a page-only read without a resource", func() {
		Expect(m.Capabilities.ToolDefinitions).To(HaveLen(len(m.Capabilities.Tools)))
		for _, d := range m.Capabilities.ToolDefinitions {
			Expect(d.UIOnly).To(BeTrue(), d.Name)
			Expect(d.Kind).To(Equal(contract.ToolKindRead), d.Name)
			Expect(contract.IsResourceless(d)).To(BeTrue(), d.Name)
		}
	})

	It("names the workspaces the store keeps", func() {
		for _, name := range []string{tools.ToolHistoryList, tools.ToolHistoryDelete} {
			var schema struct {
				Properties struct {
					Type struct {
						Enum []string `json:"enum"`
					} `json:"type"`
				} `json:"properties"`
			}
			Expect(json.Unmarshal(definition(m, name).InputSchema, &schema)).To(Succeed())
			Expect(schema.Properties.Type.Enum).To(Equal(store.Types), name)
		}
	})

	It("declares exactly the tools the runtime serves", func() {
		st, err := store.Open(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = st.Close() })
		rt := tools.New(st)
		for _, name := range m.Capabilities.Tools {
			_, err := rt.Read(context.Background(), env("ann", map[string]any{"tool": name}))
			Expect(err).NotTo(HaveOccurred(), "%s is declared but not served", name)
		}
	})
})

func definition(m contract.Manifest, name string) contract.ToolDefinition {
	for _, d := range m.Capabilities.ToolDefinitions {
		if d.Name == name {
			return d
		}
	}
	Fail("no definition for " + name)
	return contract.ToolDefinition{}
}
