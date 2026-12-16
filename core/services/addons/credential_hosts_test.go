//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"errors"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// credentialAuthority holds credentials.set with the given scope.
type credentialAuthority struct {
	scopedAuthority
	scope hostops.CredentialScope
	// op is the credential operation held; empty means credentials.set.
	op string
}

func (a credentialAuthority) ForPackage(hostops.Package) hostops.Authority { return a }
func (a credentialAuthority) Allows(_, op string) (bool, hostops.Reason) {
	held := a.op
	if held == "" {
		held = contract.CredentialSetOp
	}
	if op == held {
		return true, hostops.ReasonNone
	}
	return false, hostops.ReasonNotGranted
}
func (a credentialAuthority) CredentialScope(string) hostops.CredentialScope { return a.scope }

var _ = Describe("what the managed credentials learn of the journal", func() {
	It("follows install, disable and uninstall", func() {
		r := newUpdateRig(false)
		var last map[string]managedcreds.Installed
		r.m.SetCredentialSync(func(m map[string]managedcreds.Installed) { last = m })
		r.lib.publish("1.2.3", "", "content", catalog.Requirements{})
		r.lib.refresh()
		r.installVersion()
		Expect(last).To(HaveKey("sample"))
		Expect(last["sample"].Key).NotTo(BeEmpty())
		_, err := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "x1", AddonID: "sample", Action: "uninstall"})
		Expect(err).NotTo(HaveOccurred())
		Expect(last).NotTo(HaveKey("sample"))
	})
})

var _ = Describe("registry hosts of a release", func() {
	const id, covered, added = "fixture-distro", "registry.example", "second.example"
	release := func(hosts ...string) packages.PackageReceipt {
		r := packages.PackageReceipt{SourceID: "distro", SourceURL: "oci://registry.example/library", Digest: "sha256:abc"}
		r.Manifest.ID = id
		r.Manifest.Capabilities.HostOperations = &contract.HostOperations{Optional: []string{contract.CredentialSetOp}}
		r.Manifest.Capabilities.CredentialHosts = hosts
		return r
	}
	manager := func(scope hostops.CredentialScope, held ...string) *Manager {
		var op string
		if len(held) > 0 {
			op = held[0]
		}
		m := newUpdateRig(false).m
		Expect(newGrantSim(m)).NotTo(BeNil())
		m.authority.Store(nil)
		m.SetAuthority(credentialAuthority{scope: scope, op: op})
		m.journal.Addons[id] = Status{Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: release(covered)}}}
		return m
	}
	upgrade := LifecycleCommand{Action: "upgrade", AddonID: id}

	It("holds an unreviewed release that asks for a host the approval does not cover", func() {
		m := manager(hostops.CredentialScope{Key: "k", Hosts: []string{covered}})
		_, _, err := m.approvedGrant(ctx, upgrade, release(covered, added))
		var refusal *HostRequirementsRefusal
		Expect(errors.As(err, &refusal)).To(BeTrue(), "got %v", err)
		Expect(refusal.CredentialHosts).To(Equal([]string{added}))
		_, _, err = m.approvedGrant(ctx, upgrade, release(covered))
		Expect(err).NotTo(HaveOccurred())
	})

	It("names the relay credential operation for an add-on that holds only that one", func() {
		m := manager(hostops.CredentialScope{Key: "k", Hosts: []string{covered}}, contract.OpP2PRelayCredentialSet)
		_, _, err := m.approvedGrant(ctx, upgrade, release(covered, added))
		var refusal *HostRequirementsRefusal
		Expect(errors.As(err, &refusal)).To(BeTrue(), "got %v", err)
		Expect(refusal.CredentialHosts).To(Equal([]string{added}))
		Expect(refusal.CredentialOp).To(Equal(contract.OpP2PRelayCredentialSet))
		// A review of the very package approves its hosts for that operation too.
		r := release(covered, added)
		cmd := LifecycleCommand{Action: "install", AddonID: id, Approval: &HostApproval{Digest: r.Digest}}
		Expect(m.approvedCredentialHosts(cmd, r, nil)).To(Equal([]string{covered, added}))
		Expect(m.approvedCredentialHosts(cmd, r, []string{contract.OpP2PRelayCredentialSet})).To(Equal([]string{covered, added}))
	})

	It("holds a release of an add-on that holds only the relay list operation, and names it", func() {
		m := manager(hostops.CredentialScope{Key: "k", Hosts: []string{covered}}, contract.OpP2PRelaysSet)
		_, _, err := m.approvedGrant(ctx, upgrade, release(covered, added))
		var refusal *HostRequirementsRefusal
		Expect(errors.As(err, &refusal)).To(BeTrue(), "got %v", err)
		Expect(refusal.CredentialHosts).To(Equal([]string{added}))
		Expect(refusal.CredentialOp).To(Equal(contract.OpP2PRelaysSet))
		r := release(covered, added)
		cmd := LifecycleCommand{Action: "install", AddonID: id, Approval: &HostApproval{Digest: r.Digest}}
		Expect(m.approvedCredentialHosts(cmd, r, []string{contract.OpP2PRelaysSet})).To(Equal([]string{covered, added}))
	})

	It("leaves the hosts of a deployment entry to the deployment", func() {
		m := manager(hostops.CredentialScope{Key: "k", Hosts: []string{covered}, Deployment: true})
		_, _, err := m.approvedGrant(ctx, upgrade, release(covered, added))
		Expect(err).NotTo(HaveOccurred())
	})

	It("approves the hosts of the very package that was reviewed", func() {
		m := manager(hostops.CredentialScope{Key: "k"})
		r := release(covered, added)
		cmd := LifecycleCommand{Action: "install", AddonID: id, Approval: &HostApproval{Digest: r.Digest}}
		Expect(m.approvedCredentialHosts(cmd, r, nil)).To(Equal([]string{covered, added}))
		cmd.Approval.FromIndex = true
		Expect(m.approvedCredentialHosts(cmd, r, nil)).To(BeEmpty())
		cmd.Approval = &HostApproval{Digest: "sha256:other"}
		Expect(m.approvedCredentialHosts(cmd, r, nil)).To(BeEmpty())
		cmd.Approval = nil
		Expect(m.approvedCredentialHosts(cmd, r, nil)).To(BeEmpty())
		cmd.Approval = &HostApproval{Digest: r.Digest}
		m.LockHostGrants()
		Expect(m.approvedCredentialHosts(cmd, r, nil)).To(BeEmpty())
	})
})
