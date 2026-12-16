// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("addon preinstall at startup", func() {
	setup := func() *Application {
		root := filepath.Join(realTempDir(), "addons")
		return &Application{applicationConfig: &config.ApplicationConfig{Context: context.Background(),
			Addons: config.AddonConfig{Enabled: true, InstanceID: "owner", OwnerID: "owner", OwnerAddress: "https://owner.example", StorageID: "local", Root: root,
				AdminCheck: func(context.Context, contract.Actor) error { return nil }},
			AddonPreinstall: config.AddonPreinstall{SchemaVersion: 1, TrustedRoot: filepath.Join(root, "none.json"), Addons: []config.AddonPreinstallEntry{{
				ID: "fixture-distro", Bundle: filepath.Join(root, "none.zip"),
				Library: config.AddonPreinstallLibrary{ID: "fixture", URL: "oci://registry.example/lib:latest", Issuer: "https://issuer.invalid", Identity: "builder@example.invalid"},
			}}}}}
	}

	It("starts with a bad entry and lists why", func() {
		requireAddonRuntime()
		a := setup()
		Expect(a.startAddons()).To(Succeed())
		DeferCleanup(a.Shutdown)
		failures, err := a.AddonManager().PreinstallFailures(context.Background(), contract.Actor{})
		Expect(err).NotTo(HaveOccurred())
		Expect(failures).To(HaveLen(1))
		Expect(failures[0].AddonID).To(Equal("fixture-distro"))
		Expect(failures[0].Reason).NotTo(ContainSubstring(os.TempDir()))
	})

	DescribeTable("refuses to start where it cannot apply",
		func(change func(*config.ApplicationConfig), message string) {
			a := setup()
			change(a.applicationConfig)
			Expect(a.startAddons()).To(MatchError(ContainSubstring(message)))
			Expect(a.AddonManager()).To(BeNil())
		},
		Entry("distributed mode", func(c *config.ApplicationConfig) { c.Distributed.Enabled = true }, "single node"),
		Entry("a dedicated add-on owner", func(c *config.ApplicationConfig) { c.Addons.DedicatedOwner = true }, "single node"),
		Entry("an add-on frontend", func(c *config.ApplicationConfig) { c.Addons.InstanceID = "frontend" }, "single node"),
		Entry("add-ons turned off", func(c *config.ApplicationConfig) { c.Addons.Enabled = false }, "turned off"),
		Entry("a frontend with add-ons off", func(c *config.ApplicationConfig) { c.Addons = config.AddonConfig{Frontend: true} }, "single node"),
	)
})

var _ = Describe("addon preinstall with an add-on folder LocalAI cannot write", func() {
	It("starts without add-ons", func() {
		a := &Application{applicationConfig: &config.ApplicationConfig{Context: context.Background(),
			Addons:          config.AddonConfig{Unwritable: true},
			AddonPreinstall: config.AddonPreinstall{SchemaVersion: 1, Addons: []config.AddonPreinstallEntry{{ID: "fixture-distro"}}}}}
		Expect(a.startAddons()).To(Succeed())
		Expect(a.AddonManager()).To(BeNil())
		// Distributed mode is still refused: that is the deployment's choice.
		a.applicationConfig.Distributed.Enabled = true
		Expect(a.startAddons()).To(MatchError(ContainSubstring("single node")))
	})
})
