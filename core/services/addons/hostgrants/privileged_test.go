// SPDX-License-Identifier: MIT
package hostgrants

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	privAddon = "fixture-distro"
	privOp    = "models.install"
	boundPkg  = "library-a"
	otherPkg  = "library-b"
)

var _ = ginkgo.It("names the privileged operations", func() {
	for _, op := range []string{"system.info", "models.recommend", "models.install", "models.status", "backends.list",
		"settings.updates.get", "credentials.set", "branding.set", "setup.complete", "users.limit.set",
		"p2p.relays.set", "p2p.relays.credential.set", "p2p.relays.credential.delete", "p2p.status"} {
		Expect(Privileged(op)).To(BeTrue(), "%s must be privileged", op)
	}
	// Apart from the System operations made for it, no registered operation
	// changes its rules.
	for _, op := range hostops.SupportedOperations() {
		madeForIt := slices.ContainsFunc([]string{"credentials.", "system.", "models.recommend", "models.install", "models.status", "backends.", "settings.updates.", "branding.", "setup.", "users.limit.", "p2p."},
			func(p string) bool { return strings.HasPrefix(op, p) })
		if !madeForIt {
			Expect(Privileged(op)).To(BeFalse(), "%s exists already and must not be privileged", op)
		}
	}
	for _, op := range []string{"workspace.commit", "egress.check", "connector.inbound", "client.jobs.start", "client.list",
		"events.emit", "finetune.start", "quantize.import", "models.list", "settings.read", "systems.info"} {
		Expect(Privileged(op)).To(BeFalse(), "%s must not be privileged", op)
	}
})

// Every combination of the inputs, with the expectation written as ordered
// rules that share no code with Decide.
var _ = ginkgo.It("decides every combination of a privileged and a plain operation", func() {
	floors := []bool{false, true}
	bounds := []string{"", boundPkg}
	packages := []string{"", boundPkg, otherPkg}
	sources := []Source{"", SourceInstall, SourceUpgrade, SourceEdit, SourceBlanket}
	flags := []bool{false, true}
	for _, op := range []string{privOp, "workspace.commit"} {
		for _, inFloor := range floors {
			for _, bound := range bounds {
				for _, pkg := range packages {
					for _, src := range sources {
						for _, fileDeny := range flags {
							for _, uiDeny := range flags {
								for _, locked := range flags {
									for _, identityOK := range flags {
										for _, keys := range [][2]string{{"k1", "k1"}, {"k1", "k2"}, {"k1", ""}, {"", "k1"}, {"", ""}} {
											name := fmt.Sprintf("op=%s floor=%v bound=%q package=%q source=%q fileDeny=%v uiDeny=%v locked=%v identity=%v",
												op, inFloor, bound, pkg, src, fileDeny, uiDeny, locked, identityOK)
											f := Floor{Grants: map[string][]string{}, Deny: map[string][]string{}, Bound: map[string]string{}, UILocked: locked}
											doc := emptySnapshot()
											if inFloor {
												f.Grants[privAddon] = []string{op}
											}
											if bound != "" {
												f.Bound[privAddon] = bound
											}
											if fileDeny {
												f.Deny[privAddon] = []string{op}
											}
											if uiDeny {
												doc.Deny["*"] = []string{op}
											}
											if src != "" {
												entry := ident
												if !identityOK {
													entry = "other-package"
												}
												g := uiEntry(src, entry, op)
												g.Ops[0].Key = keys[0]
												doc.Grants[privAddon] = g
											}
											got := f.Decide(doc, Context{Identity: ident, Package: pkg, Key: keys[1]}, privAddon, op)
											privileged := op == privOp
											want := Decision{Reason: ReasonNotGranted}
											deployment := inFloor && (!privileged || (bound != "" && pkg == bound))
											switch {
											case fileDeny:
												want.Reason = ReasonDeniedByFile
											case uiDeny:
												want.Reason = ReasonDeniedByAdmin
											case deployment:
												want = Decision{Allowed: true, Source: SourceDeployment}
											case src != "" && !identityOK:
												want.Reason = ReasonIdentityMismatch
											case src != "" && (!privileged || (src != SourceBlanket && !locked && keys == [2]string{"k1", "k1"})):
												want = Decision{Allowed: true, Source: src}
											case src == "" && inFloor && bound != "":
												want.Reason = ReasonIdentityMismatch
											}
											if got != want {
												ginkgo.Fail(fmt.Sprintf("%s: got %+v want %+v", name, got, want))
											}
											if !fileDeny && !uiDeny && got.Allowed != f.Entitled(doc, Context{Identity: ident, Package: pkg, Key: keys[1]}, privAddon) {
												ginkgo.Fail(name + ": Entitled disagrees with the only grant")
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
})

var _ = ginkgo.It("never grants a privileged operation by blanket approval", func() {
	doc := emptySnapshot()
	doc.Blanket = Blanket{Mode: BlanketAny, IncludeOptional: true, Revision: 1}
	res := Floor{}.EvaluateBlanket(doc, Context{Identity: ident}, "", BlanketInput{
		AddonID: privAddon, Required: []string{"system.info", "egress.check"}, Optional: []string{privOp, "events.emit"},
	})
	Expect(res.Applies).To(BeTrue())
	Expect(res.Plan.Grant).To(Equal([]string{"egress.check", "events.emit"}))
	Expect(res.Plan.MissingRequired).To(Equal([]string{"system.info"}))
})

var _ = ginkgo.It("binds privileged operations to the package in the authority", func() {
	floor := Floor{Grants: map[string][]string{privAddon: {"system.", "egress."}}, Bound: map[string]string{privAddon: boundPkg}}
	auth := NewAuthority(AuthorityConfig{Floor: floor, Context: func(string) Context { return Context{Package: boundPkg} }})
	allows := func(a hostops.Authority) bool { ok, _ := a.Allows(privAddon, "system.info"); return ok }
	Expect(allows(auth)).To(BeTrue(), "the installed package is the bound one")
	// A process of another package, or of one with no comparable identity,
	// does not borrow the identity of the installed one.
	for _, pkg := range []string{otherPkg, ""} {
		scoped := hostops.ForPackage(auth, hostops.Package{Library: pkg})
		Expect(allows(scoped)).To(BeFalse(), "package %q must not hold system.info", pkg)
		ok, _ := scoped.Allows(privAddon, "egress.check")
		Expect(ok).To(BeTrue(), "other operations stay keyed by add-on ID")
		Expect(scoped.Snapshot(privAddon).Prefixes).To(Equal([]string{"egress."}))
	}
	Expect(allows(hostops.ForPackage(auth, hostops.Package{Library: boundPkg}))).To(BeTrue(), "the bound package holds it")
	only := NewAuthority(AuthorityConfig{Floor: Floor{Grants: map[string][]string{privAddon: {"system."}}, Bound: floor.Bound}})
	Expect(only.Entitled(privAddon)).To(BeFalse(), "entitlement follows the binding")
	Expect(hostops.ForPackage(only, hostops.Package{Library: boundPkg}).Entitled(privAddon)).To(BeTrue(), "entitlement follows the binding")
})

var _ = ginkgo.It("keeps and validates the credential hosts of an entry", func() {
	s, _ := openStore(ginkgo.GinkgoTB())
	entry := uiEntry(SourceInstall, ident, "credentials.set")
	entry.CredentialHosts = []string{"registry.example.com", "[::1]:5000"}
	snap := mustUpdate(ginkgo.GinkgoTB(), s, Patch{Addons: map[string]*AddonGrants{privAddon: &entry}}, 0, "c1")
	entry.CredentialHosts[0] = "changed.example.com"
	got := snap.Grants[privAddon]
	Expect(got.CredentialHosts).To(Equal([]string{"[::1]:5000", "registry.example.com"}))
	Expect(MergeGrants(got, ident, 2, "op-2", nil).CredentialHosts).To(Equal(got.CredentialHosts), "the same package keeps its hosts")
	Expect(MergeGrants(got, "other", 2, "op-2", nil).CredentialHosts).To(BeNil(), "another package gets none")
	for _, bad := range []string{"", "https://registry.example.com", "a b", "*.example.com", "user@example.com", "Registry.example.com"} {
		e := uiEntry(SourceInstall, ident, "credentials.set")
		e.CredentialHosts = []string{bad}
		_, err := apply(emptySnapshot(), Patch{Addons: map[string]*AddonGrants{privAddon: &e}})
		Expect(err).To(HaveOccurred(), "%q must be refused", bad)
	}
})

// A prefix that is wider than the privileged names must not list them for a
// package that Allows refuses them.
var _ = ginkgo.It("does not list privileged operations of a wide prefix for an unbound package", func() {
	floor := Floor{Grants: map[string][]string{privAddon: {"models.", "client."}}, Bound: map[string]string{privAddon: boundPkg}}
	auth := NewAuthority(AuthorityConfig{Floor: floor})
	Expect(hostops.ForPackage(auth, hostops.Package{Library: boundPkg}).Snapshot(privAddon).Prefixes).To(Equal([]string{"client.", "models."}))
	Expect(auth.Snapshot(privAddon).Prefixes).To(Equal([]string{"client."}))
})

// While the operation of a new package is pending, and when it does not
// complete, the package that was approved before keeps its grant.
var _ = ginkgo.It("keeps the replaced grant while the operation is pending", func() {
	old := OpGrant{Name: privOp, Source: SourceInstall, Key: "k1", OperationID: "op-1"}
	entry := AddonGrants{Identity: ident, Generation: 2, OperationID: "op-1",
		Ops: []OpGrant{{Name: privOp, Source: SourceUpgrade, Key: "k2", OperationID: "op-2", Replaced: &old}}}
	doc := emptySnapshot()
	doc.Grants[privAddon] = entry
	done := map[string]bool{"op-1": true}
	c := func(key string) Context {
		return Context{Identity: ident, Key: key, Completed: func(id string) bool { return done[id] }}
	}
	allowed := func(key string) bool { return Floor{}.Decide(doc, c(key), privAddon, privOp).Allowed }
	Expect(allowed("k1")).To(BeTrue(), "pending: only the approved package holds it")
	Expect(allowed("k2")).To(BeFalse(), "pending: only the approved package holds it")
	patch, _ := PlanReconcile(doc, ReconcileInput{
		Installed:          func(string) (string, bool) { return ident, true },
		OperationCompleted: func(id string) bool { return done[id] },
	})
	next, err := apply(doc, patch)
	Expect(err).NotTo(HaveOccurred())
	Expect(next.Grants[privAddon].Ops).To(Equal([]OpGrant{old}))
	done["op-2"] = true
	Expect(allowed("k1")).To(BeFalse(), "completed: only the new package holds it")
	Expect(allowed("k2")).To(BeTrue(), "completed: only the new package holds it")
})

var _ = ginkgo.It("lets credential hosts follow their key", func() {
	g := AddonGrants{CredentialHosts: []string{"registry.example.com"}, CredentialKey: "k1"}
	Expect(g.ApprovedCredentialHosts("k1")).To(HaveLen(1))
	Expect(g.ApprovedCredentialHosts("k2")).To(BeNil())
	Expect(g.ApprovedCredentialHosts("")).To(BeNil())
	g.CredentialKey = ""
	Expect(g.ApprovedCredentialHosts("")).To(BeNil(), "empty never matches empty")
})
