package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("privileged host grants of the deployment", func() {
	library := config.AddonPreinstallLibrary{ID: "distro", URL: "oci://registry.invalid/library", Channel: "stable", Issuer: "https://issuer.invalid", Identity: "signer-a"}
	bound := packages.LibraryIdentity(library.ID, library.URL, library.Channel, library.Issuer, library.Identity)
	app := func(locked bool) *Application {
		a := &Application{applicationConfig: &config.ApplicationConfig{
			Context:                      context.Background(),
			AddonHostOps:                 map[string][]string{"fixture-distro": {"system."}, "unlisted": {"system."}},
			AddonPreinstall:              config.AddonPreinstall{Addons: []config.AddonPreinstallEntry{{ID: "fixture-distro", Library: library}}},
			AddonHostUIGrantsLocked:      locked,
			AddonHostUIGrantsWithoutAuth: true,
		}}
		root, err := os.MkdirTemp("", "grants")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(os.RemoveAll, root)
		a.openAddonHostGrants(root)
		Expect(a.addonGrants.storeErr).NotTo(HaveOccurred())
		DeferCleanup(a.closeAddonHostGrants)
		return a
	}

	It("binds them to the library identity of the preinstall entry", func() {
		a := app(false)
		Expect(a.addonGrants.floor.Bound).To(Equal(map[string]string{"fixture-distro": bound}))
		Expect(a.addonGrants.floor.UILocked).To(BeFalse())
		auth := a.buildAddonAuthority()
		allows := func(x hostops.Authority, id string) bool { ok, _ := x.Allows(id, "system.info"); return ok }
		// The registry of this build decides what exists at all, so ask the
		// floor itself with the operation registered.
		Expect(a.addonGrants.floor.Decide(hostgrants.Snapshot{}, hostgrants.Context{Package: bound}, "fixture-distro", "system.info").Allowed).To(BeTrue())
		Expect(a.addonGrants.floor.Decide(hostgrants.Snapshot{}, hostgrants.Context{Package: bound}, "unlisted", "system.info").Allowed).To(BeFalse())
		// The wrapper that fails closed passes the package on.
		Expect(allows(auth, "fixture-distro")).To(BeFalse())
		Expect(hostops.ForPackage(auth, hostops.Package{Library: bound}).Entitled("fixture-distro")).To(BeTrue())
		Expect(hostops.ForPackage(auth, hostops.Package{Library: "other"}).Entitled("fixture-distro")).To(BeFalse())
	})

	It("tells the evaluator that the UI store is locked", func() {
		Expect(app(true).addonGrants.floor.UILocked).To(BeTrue())
	})

	It("binds nothing without a preinstall file", func() {
		a := &Application{applicationConfig: &config.ApplicationConfig{AddonHostOps: map[string][]string{"fixture-distro": {"system."}}}}
		Expect(a.hostGrantsFloorFromConfig().Bound).To(BeEmpty())
	})

	DescribeTable("never stages a privileged operation without an explicit approval",
		func(s addons.GrantStage, defaults bool) {
			g := app(false).addonGrants
			s.AddonID, s.Identity, s.OperationID, s.Action = "fixture-distro", "disk:fixture-distro", "op1", "install"
			s.Ops = []string{"egress.check", "models.install"}
			Expect(g.stage(context.Background(), s, defaults)).To(MatchError(errPrivilegedNeedsApproval))
			Expect(g.store.View().Grants).To(BeEmpty())
		},
		Entry("blanket switch of the document", addons.GrantStage{Blanket: "blanket:any@rev1"}, false),
		Entry("blanket mode fixed by the deployment", addons.GrantStage{Blanket: "blanket:any@rev0"}, false),
		Entry("first-install defaults", addons.GrantStage{}, true),
	)

	It("keeps the approved credential hosts when an upgrade adds an operation", func() {
		g := app(false).addonGrants
		entry := hostgrants.AddonGrants{Identity: "disk:fixture-distro", Generation: 1, OperationID: "op1", CredentialHosts: []string{"registry.example.com"}, CredentialKey: "k1",
			Ops: []hostgrants.OpGrant{{Name: "credentials.set", Source: hostgrants.SourceInstall}}}
		_, err := g.store.Update(context.Background(), hostgrants.Patch{Addons: map[string]*hostgrants.AddonGrants{"fixture-distro": &entry}}, 0, "seed")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.Stage(context.Background(), addons.GrantStage{AddonID: "fixture-distro", Identity: entry.Identity, OperationID: "op2", Action: "upgrade", Key: "k2", Ops: []string{"egress.check"}})).To(Succeed())
		got := g.store.View().Grants["fixture-distro"]
		// They stay with the package that was approved for them.
		Expect(got.ApprovedCredentialHosts("k1")).To(Equal(entry.CredentialHosts))
		Expect(got.ApprovedCredentialHosts("k2")).To(BeEmpty())
	})

	It("grants a privileged operation to the key of the approved package only", func() {
		g := app(false).addonGrants
		stage := func(opID, key string, ops ...string) {
			Expect(g.Stage(context.Background(), addons.GrantStage{AddonID: "fixture-distro", Identity: "disk:fixture-distro", OperationID: opID, Action: "install", Key: key, Ops: ops})).To(Succeed())
		}
		allowed := func(key, op string, done ...string) bool {
			c := hostgrants.Context{Identity: "disk:fixture-distro", Key: key, Completed: func(id string) bool { return slices.Contains(done, id) }}
			return g.floor.Decide(g.store.View(), c, "fixture-distro", op).Allowed
		}
		stage("op1", "k1", "egress.check", "models.install")
		Expect(allowed("k1", "models.install", "op1")).To(BeTrue())
		Expect(allowed("k2", "models.install", "op1")).To(BeFalse())
		Expect(allowed("k2", "egress.check", "op1")).To(BeTrue())

		// A review of another package grants it again, to that package.
		stage("op2", "k2", "models.install")
		Expect(allowed("k1", "models.install", "op1")).To(BeTrue())
		Expect(allowed("k2", "models.install", "op1", "op2")).To(BeTrue())
		Expect(allowed("k1", "models.install", "op1", "op2")).To(BeFalse())

		// An operation that does not complete gives the earlier grant back.
		Expect(g.Abort(context.Background(), "op2")).To(Succeed())
		Expect(allowed("k1", "models.install", "op1")).To(BeTrue())
		Expect(allowed("k1", "egress.check", "op1")).To(BeTrue())
	})
})

var _ = Describe("the refusal of an unacknowledged unsigned file", func() {
	It("reaches the routes with its own type", func() {
		err := typeApprovalError(fmt.Errorf("%w: %w", addons.ErrOperationFailed, &addons.FailureCause{Code: addons.CauseUnsignedNotAcknowledged}))
		var typed *gateway.HostGrantsError
		Expect(errors.As(err, &typed)).To(BeTrue())
		Expect(typed.Type).To(Equal("unsigned_not_acknowledged"))
		Expect(typed.Status).To(Equal(403))
	})
})

var _ = Describe("publisher refusal after approval", func() {
	It("forwards only a known code and local message", func() {
		const code = "publisher_repository_scope"
		err := fmt.Errorf("raw verifier detail: %w", &addons.FailureCause{Code: code})
		var typed *gateway.HostGrantsError
		Expect(errors.As(typeApprovalError(err), &typed)).To(BeTrue())
		Expect(typed.Type).To(Equal(code))
		Expect(typed.Status).To(Equal(403))
		Expect(typed.Message).To(Equal("Repository is not in this publisher’s list."))
		Expect(gateway.IsOperationCause(code)).To(BeTrue())
		Expect(gateway.IsOperationCause("publisher_arbitrary")).To(BeFalse())
	})
})
