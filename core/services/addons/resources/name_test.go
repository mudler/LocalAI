// SPDX-License-Identifier: MIT
package resources

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("the name of one resource", func() {
	It("is read only for a person who may read the resource", func() {
		ctx := context.Background()
		store, err := policy.OpenStore(GinkgoT().TempDir(), policy.ModeNamedUser)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
		p := policy.New(store, policy.Options{
			Revalidate:      func(context.Context, contract.Actor) error { return nil },
			CreateAuthority: func(context.Context, contract.Actor, string) error { return nil },
		})
		owner := contract.Actor{UserID: "alice", CredentialID: "chats", Mode: "named-user"}
		other := contract.Actor{UserID: "bob", CredentialID: "chats", Mode: "named-user"}
		key, err := p.Create(ctx, owner, "notes", func(context.Context, policy.ResourceKey) error { return nil })
		Expect(err).NotTo(HaveOccurred())
		client := &readCounter{}
		s := New(Options{Policy: p, Limits: contract.DefaultLimits(),
			Runtime:      fixedRuntime{addonruntime.Instance{Generation: 1, Client: client}},
			Capabilities: fixedCaps{contract.Capabilities{Tools: []string{"inspect"}, Resources: &contract.ResourceTools{Inspect: "inspect"}}}})

		name, err := s.Name(ctx, owner, key)
		Expect(err).NotTo(HaveOccurred())
		Expect(name).To(HavePrefix("db "))
		name, err = s.Name(ctx, other, key)
		Expect(err).To(HaveOccurred())
		Expect(name).To(BeEmpty())
	})
})
