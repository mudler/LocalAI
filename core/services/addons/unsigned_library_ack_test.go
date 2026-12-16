//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"errors"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("acknowledgement of an unsigned library package that asks for control", func() {
	var (
		r *updateRig
		g *grantSim
	)
	BeforeEach(func() {
		r = newUpdateRig(true)
		g = newGrantSim(r.m)
	})
	publish := func(content string, optional ...string) catalog.Release {
		r.lib.transform = func(m map[string]any) map[string][]byte {
			m["capabilities"] = map[string]any{"service": true, "hostOperations": map[string]any{"optional": optional}}
			return nil
		}
		rel := r.lib.publish("1.2.3-dev", "development", content, catalog.Requirements{})
		r.lib.refresh()
		return rel
	}
	install := func(op string, ap *HostApproval) error {
		_, e := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: op, AddonID: "sample", Action: "install", SourceID: "test", Version: "development", Approval: ap})
		return e
	}

	It("says in the preview that the package needs it", func() {
		publish("a", "credentials.status")
		rel, e := r.m.PreviewRelease(ctx, "test", "sample", "development")
		Expect(e).NotTo(HaveOccurred())
		Expect(rel.AcknowledgeUnsignedRequired).To(BeTrue())
	})

	It("refuses the approval without it and takes it with it", func() {
		v := publish("a", "credentials.status")
		var cause *FailureCause
		Expect(errors.As(install("i1", &HostApproval{Digest: v.Digest}), &cause)).To(BeTrue())
		Expect(cause.Code).To(Equal(CauseUnsignedNotAcknowledged))
		Expect(install("i2", &HostApproval{Digest: v.Digest, AcknowledgeUnsigned: true})).To(Succeed())
	})

	It("asks for approval of an install that has none, whatever the blanket says", func() {
		g.blanket = []string{"credentials.status"}
		publish("a", "credentials.status")
		var refusal *HostRequirementsRefusal
		e := install("i1", nil)
		Expect(errors.As(e, &refusal)).To(BeTrue(), "%v", e)
		Expect(refusal.Code()).To(Equal("approval_required"))
		Expect(refusal.Error()).To(ContainSubstring("nothing signs this package"))
		Expect(g.staged).To(BeEmpty())
	})

	It("holds an unattended upgrade until a person approves it", func() {
		v := publish("a", "egress.check")
		Expect(install("i1", &HostApproval{Digest: v.Digest})).To(Succeed())
		publish("b", "egress.check", "credentials.status")
		res := r.m.AutoUpgrade(ctx)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Upgraded).To(BeFalse())
		Expect(res[0].HeldForApproval).To(BeTrue(), "%v", res[0].Err)
		// A development build keeps its version, which the page's list of held
		// upgrades filters out, so the record itself is read.
		r.m.autoMu.Lock()
		defer r.m.autoMu.Unlock()
		Expect(r.m.heldUpgrades["sample"].delta).To(ContainElement("credentials.status"))
	})

	Describe("under a lock of the UI grants", func() {
		BeforeEach(func() { r.m.LockHostGrants() })

		It("installs with an optional privileged operation switched off", func() {
			publish("a", "credentials.status")
			Expect(install("i1", nil)).To(Succeed())
			Expect(g.staged).To(BeEmpty())
		})

		It("refuses a package that would hold a privileged operation", func() {
			g.held = []string{"credentials.status"}
			publish("a", "credentials.status")
			var refusal *HostRequirementsRefusal
			e := install("i1", nil)
			Expect(errors.As(e, &refusal)).To(BeTrue(), "%v", e)
			Expect(refusal.Unacknowledged).To(BeTrue())
		})

		It("upgrades unattended when the privileged operation stays off", func() {
			publish("a", "egress.check")
			Expect(install("i1", nil)).To(Succeed())
			publish("b", "egress.check", "credentials.status")
			res := r.m.AutoUpgrade(ctx)
			Expect(res).To(HaveLen(1))
			Expect(res[0].Err).NotTo(HaveOccurred())
			Expect(res[0].Upgraded).To(BeTrue())
		})
	})
})
