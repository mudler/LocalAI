// SPDX-License-Identifier: MIT
package hostgrants

import (
	"context"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const scopeHost, scopeOther = "registry.example", "other.example"

var _ = ginkgo.Describe("the credential scope", func() {
	ginkgo.It("follows the approval, the package and the policy", func() {
		approved := AddonGrants{Identity: "disk:a", CredentialHosts: []string{scopeHost, scopeOther}, CredentialKey: "k1"}
		pending := approved
		pending.CredentialOperationID = "op-2"
		pending.CredentialPrevious = &CredentialApproval{Hosts: []string{scopeOther}, Key: "k1"}
		deployment := Floor{
			Grants:          map[string][]string{privAddon: {"credentials."}},
			Bound:           map[string]string{privAddon: boundPkg},
			CredentialHosts: map[string][]string{privAddon: {"entry.example"}},
		}
		relayOnly := deployment
		relayOnly.Grants = map[string][]string{privAddon: {"p2p."}}
		relayListOnly := deployment
		relayListOnly.Grants = map[string][]string{privAddon: {"p2p.relays.set"}}
		relayDenied := relayOnly
		relayDenied.Deny = map[string][]string{privAddon: {"p2p.relays.credential.set"}}
		relayAllDenied := relayOnly
		relayAllDenied.Deny = map[string][]string{privAddon: {"p2p.relays.credential.set", "p2p.relays.set"}}
		locked := Floor{UILocked: true}
		denied := deployment
		denied.Deny = map[string][]string{privAddon: {"credentials.set"}}
		noHosts := deployment
		noHosts.CredentialHosts = nil
		lockedDeployment := deployment
		lockedDeployment.UILocked = true

		base := Context{Identity: "disk:a", Key: "k1", Package: boundPkg, CredentialHosts: scopeHost + " " + scopeOther,
			Completed: func(string) bool { return true }}
		with := func(change func(*Context)) Context {
			c := base
			change(&c)
			return c
		}
		for _, tc := range []struct {
			name       string
			floor      Floor
			entry      AddonGrants
			c          Context
			hosts      []string
			deployment bool
		}{
			{"approved", Floor{}, approved, base, []string{scopeHost, scopeOther}, false},
			{"the manifest no longer asks for one", Floor{}, approved, with(func(c *Context) { c.CredentialHosts = scopeOther }), []string{scopeOther}, false},
			{"another signer with the same ID", Floor{}, approved, with(func(c *Context) { c.Key = "k2" }), nil, false},
			{"no package key", deployment, approved, with(func(c *Context) { c.Key = "" }), nil, false},
			{"other data", Floor{}, approved, with(func(c *Context) { c.Identity = "disk:b" }), nil, false},
			{"locked UI", locked, approved, base, nil, false},
			{"pending", Floor{}, pending, with(func(c *Context) { c.Completed = func(string) bool { return false } }), []string{scopeOther}, false},
			{"pending and completed", Floor{}, pending, base, []string{scopeHost, scopeOther}, false},
			{"deployment entry", deployment, approved, base, []string{"entry.example"}, true},
			{"deployment entry under a locked UI", lockedDeployment, approved, base, []string{"entry.example"}, true},
			{"deployment entry, another package", deployment, AddonGrants{}, with(func(c *Context) { c.Package = otherPkg }), nil, false},
			{"deployment without hosts falls back to the approval", noHosts, approved, base, []string{scopeHost, scopeOther}, true},
			{"deployment entry through the relay credential operation alone", relayOnly, AddonGrants{}, base, []string{"entry.example"}, true},
			{"deployment entry through the relay list operation alone", relayListOnly, AddonGrants{}, base, []string{"entry.example"}, true},
			{"relay credential operation denied, the relay list still granted", relayDenied, AddonGrants{}, base, []string{"entry.example"}, true},
			{"every relay operation denied", relayAllDenied, AddonGrants{}, base, nil, false},
			{"denied", denied, AddonGrants{}, base, nil, false},
		} {
			got := tc.floor.CredentialScope(Snapshot{Grants: map[string]AddonGrants{privAddon: tc.entry}}, tc.c, privAddon)
			Expect(got.Hosts).To(Equal(tc.hosts), tc.name)
			Expect(got.Deployment).To(Equal(tc.deployment), tc.name)
		}
	})
})

var _ = ginkgo.DescribeTable("an approval of hosts that never completed is undone at startup",
	func(previous *CredentialApproval) {
		store, err := Open(filepath.Join(ginkgo.GinkgoT().TempDir(), "policy", "host-grants.json"))
		Expect(err).NotTo(HaveOccurred())
		ginkgo.DeferCleanup(store.Close)
		ctx := context.Background()
		entry := &AddonGrants{Identity: "disk:a", Generation: 1, OperationID: "op-1",
			Ops: []OpGrant{{Name: "credentials.set", Source: SourceInstall, Key: "k1"}}, CredentialHosts: []string{scopeHost}, CredentialKey: "k1",
			CredentialOperationID: "op-2", CredentialPrevious: previous}
		_, err = store.Update(ctx, Patch{Addons: map[string]*AddonGrants{privAddon: entry}}, 0, "approve")
		Expect(err).NotTo(HaveOccurred())
		_, err = store.Reconcile(ctx, ReconcileInput{Installed: func(string) (string, bool) { return "disk:a", true },
			OperationCompleted: func(id string) bool { return id != "op-2" }})
		Expect(err).NotTo(HaveOccurred())
		got := store.View().Grants[privAddon]
		var want []string
		if previous != nil {
			want = previous.Hosts
		}
		Expect(got.ApprovedCredentialHosts("k1")).To(Equal(want))
		Expect(got.CredentialOperationID).To(BeEmpty())
		Expect(got.CredentialPrevious).To(BeNil())
	},
	ginkgo.Entry("with no earlier approval", (*CredentialApproval)(nil)),
	ginkgo.Entry("with an earlier approval", &CredentialApproval{Hosts: []string{scopeOther}, Key: "k1"}),
)
