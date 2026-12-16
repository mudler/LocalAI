// SPDX-License-Identifier: MIT
package gateway

import (
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("host access views of a privileged operation", func() {
	const bound = "library-a"
	fixture := func() *hgFixture {
		return newHGFixture(func(c *HostGrantsConfig) {
			c.Supported = []string{"system.info", "credentials.set", "egress.check"}
			c.Floor = hostgrants.Floor{Grants: map[string][]string{"fixture-distro": {"system."}}, Bound: map[string]string{"fixture-distro": bound}}
		})
	}
	previewStatus := func(pkg string) string {
		f := fixture()
		f.mgr.release = ReleaseAccess{AddonID: "fixture-distro", Title: "Fixture", Version: "1.0.0", Digest: "sha256:aa", Package: pkg, Required: []string{"system.info"}}
		v := data[HostGrantsPreviewView](f.svc.Serve(human, admin, call(HostGrantsPreview, "", "", HostGrantsPreviewRequest{SourceID: "distro", AddonID: "fixture-distro"})))
		return v.Ops[0].Status
	}

	It("previews the deployment grant only for the bound package", func() {
		Expect(previewStatus(bound)).To(Equal("allowed"))
		Expect(previewStatus("library-b")).To(Equal("not_allowed"))
		Expect(previewStatus("")).To(Equal("not_allowed"))
	})

	It("lists the deployment grant only for the bound installed package", func() {
		for pkg, want := range map[string]string{bound: "allowed", "library-b": "not_allowed"} {
			f := fixture()
			f.mgr.installed = []InstalledAccess{{AddonID: "fixture-distro", Identity: "disk:fixture-distro", Package: pkg, Required: []string{"system.info"}}}
			v := data[HostGrantsView](f.svc.Serve(human, admin, call(HostGrantsRead, "", "", nil)))
			Expect(v.Addons[0].Ops[0].Status).To(Equal(want), pkg)
		}
	})

	It("keeps the approved credential hosts while the credential operation stays", func() {
		f := fixture()
		f.mgr.installed = []InstalledAccess{{AddonID: "fixture-distro", Identity: "id", Key: "k1", Generation: 1, OperationID: "op", Optional: []string{"credentials.set", "egress.check"}}}
		entry := hostgrants.AddonGrants{Identity: "id", Generation: 1, OperationID: "op", CredentialHosts: []string{"registry.example.com"}, CredentialKey: "k1",
			Ops: []hostgrants.OpGrant{{Name: "credentials.set", Source: hostgrants.SourceInstall, Key: "k1"}}}
		_, err := f.store.Update(human, hostgrants.Patch{Addons: map[string]*hostgrants.AddonGrants{"fixture-distro": &entry}}, 0, "seed")
		Expect(err).NotTo(HaveOccurred())
		edit := func(opID string, ops ...string) []string {
			_, err := f.svc.Serve(human, admin, call(HostGrantsEdit, opID, "fixture-distro", HostGrantsEditRequest{Revision: f.store.View().Revision, OperationID: opID, Ops: ops}))
			Expect(err).NotTo(HaveOccurred())
			return f.store.View().Grants["fixture-distro"].CredentialHosts
		}
		Expect(edit("e1", "credentials.set", "egress.check")).To(Equal(entry.CredentialHosts))
		Expect(edit("e2", "egress.check")).To(BeEmpty())
	})

	stored := func(f *hgFixture) {
		entry := hostgrants.AddonGrants{Identity: "id", Generation: 1, OperationID: "op", CredentialHosts: []string{"registry.example.com"}, CredentialKey: "k1",
			Ops: []hostgrants.OpGrant{{Name: "credentials.set", Source: hostgrants.SourceInstall, Key: "k1"}, {Name: "egress.check", Source: hostgrants.SourceInstall}}}
		_, err := f.store.Update(human, hostgrants.Patch{Addons: map[string]*hostgrants.AddonGrants{"fixture-distro": &entry}}, 0, "seed")
		Expect(err).NotTo(HaveOccurred())
	}

	It("previews a replacement of another key as needing approval", func() {
		for key, want := range map[string]string{"k1": "allowed", "k2": "not_allowed", "": "not_allowed"} {
			f := fixture()
			stored(f)
			f.mgr.installed = []InstalledAccess{{AddonID: "fixture-distro", Identity: "id", Key: "k1", Optional: []string{"credentials.set", "egress.check"}}}
			f.mgr.release = ReleaseAccess{AddonID: "fixture-distro", Title: "Fixture", Version: "2.0.0", Digest: "sha256:bb", Installed: true, Key: key, Optional: []string{"credentials.set", "egress.check"}}
			v := data[HostGrantsPreviewView](f.svc.Serve(human, admin, call(HostGrantsPreview, "", "", HostGrantsPreviewRequest{SourceID: "distro", AddonID: "fixture-distro"})))
			got := map[string]string{}
			for _, op := range v.Ops {
				got[op.Name] = op.Status
			}
			Expect(got).To(Equal(map[string]string{"credentials.set": want, "egress.check": "allowed"}), key)
		}
	})

	It("stamps the installed key on an edit and drops the hosts of another", func() {
		f := fixture()
		stored(f)
		f.mgr.installed = []InstalledAccess{{AddonID: "fixture-distro", Identity: "id", Key: "k2", Generation: 2, OperationID: "op", Optional: []string{"credentials.set", "egress.check"}}}
		_, err := f.svc.Serve(human, admin, call(HostGrantsEdit, "e1", "fixture-distro", HostGrantsEditRequest{Revision: f.store.View().Revision, OperationID: "e1", Ops: []string{"credentials.set", "egress.check"}}))
		Expect(err).NotTo(HaveOccurred())
		entry := f.store.View().Grants["fixture-distro"]
		Expect(entry.Ops[0].Key).To(Equal("k2"))
		Expect(entry.Ops[0].Source).To(Equal(hostgrants.SourceEdit))
		Expect(entry.Ops[1].Key).To(BeEmpty())
		Expect(entry.Ops[1].Source).To(Equal(hostgrants.SourceInstall))
		Expect(entry.CredentialHosts).To(BeEmpty())
	})
})
