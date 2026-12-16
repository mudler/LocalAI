// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/hostgrants"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("approval of an unsigned file that asks for control", func() {
	fixture := func(opts ...func(*HostGrantsConfig)) (*hgFixture, HostGrantsInstallRequest, HostGrantsPreviewView) {
		f := newHGFixture(append([]func(*HostGrantsConfig){func(c *HostGrantsConfig) { c.Supported = []string{"credentials.set"} }}, opts...)...)
		f.mgr.release = ReleaseAccess{AddonID: "fixture-distro", Title: "Fixture", Version: "1.0.0", Digest: "sha256:aa", Required: []string{"credentials.set"}, AcknowledgeUnsignedRequired: true}
		v := data[HostGrantsPreviewView](f.svc.Serve(context.Background(), admin, call(HostGrantsPreview, "", "", HostGrantsPreviewRequest{SourceID: "local-file", AddonID: "fixture-distro", Version: "file1"})))
		r := HostGrantsInstallRequest{OperationID: "i1", Action: "install", SourceID: "local-file", AddonID: "fixture-distro", Version: "file1",
			Approve: HostGrantsApprove{Digest: v.Digest, Ops: []string{"credentials.set"}, Revision: v.Revision, Nonce: v.Nonce, AcknowledgeUnsigned: true}}
		return f, r, v
	}

	It("says that the file needs it and passes it to the manager", func() {
		f, r, v := fixture()
		Expect(v.AcknowledgeUnsignedRequired).To(BeTrue())
		_, err := f.svc.Serve(human, admin, call(HostGrantsInstall, "i1", "", r))
		Expect(err).NotTo(HaveOccurred())
		Expect(f.mgr.submitted[0].Approval.AcknowledgeUnsigned).To(BeTrue())
	})

	It("takes it from the browser session only", func() {
		f, r, _ := fixture()
		_, err := f.svc.Serve(context.Background(), admin, call(HostGrantsInstall, "i1", "", r))
		Expect(typeOf(err)).To(Equal(HostGrantsNotHumanSurface))
		Expect(f.mgr.submitted).To(BeEmpty())
	})

	It("does not lift a locked UI", func() {
		f, r, _ := fixture(func(c *HostGrantsConfig) { c.Locked, c.LockedReason = true, LockedByDeployment })
		_, err := f.svc.Serve(human, admin, call(HostGrantsInstall, "i1", "", r))
		Expect(typeOf(err)).To(Equal(HostGrantsLocked))
		Expect(f.mgr.submitted).To(BeEmpty())
	})

	It("is not previewed as held under the blanket approval of any library", func() {
		_, _, v := fixture(func(c *HostGrantsConfig) { c.BlanketOverride = "any" })
		Expect(v.Ops[0].Status).To(Equal("not_allowed"))
		Expect(v.AcknowledgeUnsignedRequired).To(BeTrue())
	})
})

var _ = Describe("an unsigned package that asks for control under a lock or in the audit", func() {
	preview := func(f *hgFixture, source, version string) (HostGrantsPreviewView, HostGrantsInstallRequest) {
		f.mgr.release = ReleaseAccess{AddonID: "fixture-distro", Title: "Fixture", Version: "1.0.0", Digest: "sha256:aa", Optional: []string{"credentials.set"}, AcknowledgeUnsignedRequired: true}
		v := data[HostGrantsPreviewView](f.svc.Serve(context.Background(), admin, call(HostGrantsPreview, "", "", HostGrantsPreviewRequest{SourceID: source, AddonID: "fixture-distro", Version: version})))
		return v, HostGrantsInstallRequest{OperationID: "i1", Action: "install", SourceID: source, AddonID: "fixture-distro", Version: version,
			Approve: HostGrantsApprove{Digest: v.Digest, Revision: v.Revision, Nonce: v.Nonce, AcknowledgeUnsigned: true}}
	}

	locked := func(c *HostGrantsConfig) {
		c.Locked, c.LockedReason, c.Supported = true, LockedByDeployment, []string{"credentials.set"}
	}
	refused := func(f *hgFixture, v HostGrantsPreviewView, r HostGrantsInstallRequest) {
		GinkgoHelper()
		Expect(v.AcknowledgeUnsignedRequired).To(BeTrue())
		Expect(v.CanInstall).To(BeFalse())
		_, err := f.svc.Serve(human, admin, call(HostGrantsInstall, "i1", "", r))
		Expect(typeOf(err)).To(Equal(HostGrantsLocked))
		Expect(f.mgr.submitted).To(BeEmpty())
	}

	It("does not lift the lock for a file with the acknowledgement and no operation", func() {
		f := newHGFixture(locked)
		v, r := preview(f, "local-file", "1.0.0")
		refused(f, v, r)
	})

	It("installs a library package whose optional privileged operation stays off", func() {
		f := newHGFixture(locked)
		v, r := preview(f, "distro", "1.0.0")
		Expect(v.AcknowledgeUnsignedRequired).To(BeFalse())
		Expect(v.CanInstall).To(BeTrue())
		_, err := f.svc.Serve(human, admin, call(HostGrantsInstall, "i1", "", r))
		Expect(err).NotTo(HaveOccurred())
		Expect(f.mgr.submitted).To(HaveLen(1))
		Expect(f.mgr.submitted[0].Approval.Ops).To(BeEmpty())
		Expect(f.mgr.submitted[0].Approval.AcknowledgeUnsigned).To(BeFalse())
	})

	It("refuses a library package that holds a privileged operation", func() {
		f := newHGFixture(locked)
		entry := hostgrants.AddonGrants{Identity: "id", Generation: 1, OperationID: "op",
			Ops: []hostgrants.OpGrant{{Name: "credentials.set", Source: hostgrants.SourceInstall, Key: "k1"}}}
		_, err := f.store.Update(human, hostgrants.Patch{Addons: map[string]*hostgrants.AddonGrants{"fixture-distro": &entry}}, 0, "seed")
		Expect(err).NotTo(HaveOccurred())
		f.mgr.installed = []InstalledAccess{{AddonID: "fixture-distro", Identity: "id", Key: "k1", Optional: []string{"credentials.set"}}}
		f.mgr.release = ReleaseAccess{AddonID: "fixture-distro", Title: "Fixture", Version: "1.0.0", Digest: "sha256:aa", Installed: true, Key: "k1", Optional: []string{"credentials.set"}, AcknowledgeUnsignedRequired: true}
		v := data[HostGrantsPreviewView](f.svc.Serve(context.Background(), admin, call(HostGrantsPreview, "", "", HostGrantsPreviewRequest{SourceID: "distro", AddonID: "fixture-distro", Version: "1.0.0"})))
		refused(f, v, HostGrantsInstallRequest{OperationID: "i1", Action: "install", SourceID: "distro", AddonID: "fixture-distro", Version: "1.0.0",
			Approve: HostGrantsApprove{Digest: v.Digest, Revision: v.Revision, Nonce: v.Nonce, AcknowledgeUnsigned: true}})
	})

	It("records who confirmed it in the audit", func() {
		path := filepath.Join(GinkgoT().TempDir(), "audit.jsonl")
		a, err := hostgrants.OpenAudit(path)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(a.Close)
		f := newHGFixture(func(c *HostGrantsConfig) { c.Audit = a })
		_, r := preview(f, "distro", "1.0.0")
		_, err = f.svc.Serve(human, admin, call(HostGrantsInstall, "i1", "", r))
		Expect(err).NotTo(HaveOccurred())
		raw, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"event":"acknowledge-unsigned","addon":"fixture-distro","digest":"sha256:aa","operationId":"i1","by":"admin","credential":"session"`))
	})
})
