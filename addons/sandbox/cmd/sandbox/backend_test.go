// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"errors"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type brokenCache struct{ pulls atomic.Int32 }

func (*brokenCache) ImageCached(context.Context, string) bool { return false }
func (c *brokenCache) PrepareImage(context.Context, string) error {
	c.pulls.Add(1)
	return errors.New("registry down")
}
func (*brokenCache) ForgetImage(context.Context, string) error { return nil }

var _ = Describe("preparing a custom profile", func() {
	It("takes in the definition and pulls again after a failed pull", func() {
		cache := &brokenCache{}
		const digest = "@sha256:0000000000000000000000000000000000000000000000000000000000000000"
		d, err := profiles.New(profiles.Options{
			DataDir: GinkgoT().TempDir(), Declared: profiles.Declared(),
			Images: profiles.Images{profiles.Base: "reg.example/base" + digest},
			Cache:  func() (sandbox.ImageCache, error) { return cache, nil },
		})
		Expect(err).NotTo(HaveOccurred())
		a := settingsAdapter{d: d}
		def := contract.ImageProfile{ID: "tools", Title: "Tools", Image: "reg.example/tools" + digest, Tools: []string{"bash"}}
		set := contract.CustomProfiles{Selected: &def, Live: []string{"tools"}}
		a.PrepareCustom(context.Background(), set)
		Expect(d.Current("tools")).NotTo(BeEmpty())
		Expect(cache.pulls.Load()).To(BeEquivalentTo(1))
		// The person selected it again: no wait for the backoff.
		a.PrepareCustom(context.Background(), set)
		Expect(cache.pulls.Load()).To(BeEquivalentTo(2))
	})
})
