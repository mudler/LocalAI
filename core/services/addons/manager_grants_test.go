//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// grantSim stands in for the owner's grants store and for the Authority built
// on it. Like the real one it counts a staged entry only after its operation
// completed, and it asks the manager for that without the manager lock.
type grantSim struct {
	mu           sync.Mutex
	m            *Manager
	staged       map[string]GrantStage
	aborted      []string
	removed      []string
	hint         []bool
	deny         map[string]bool
	held         []string
	locked       bool
	blanketCalls int
	blanket      []string
	blanketQuery BlanketQuery
	stageErr     error
	onStage      func()
	reconcil     int
	removeErr    error
}

func newGrantSim(m *Manager) *grantSim {
	g := &grantSim{m: m, staged: map[string]GrantStage{}, deny: map[string]bool{}}
	m.SetAuthority(g)
	m.SetGrantStore(g)
	return g
}

func (g *grantSim) Stage(_ context.Context, s GrantStage) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stageErr != nil {
		return g.stageErr
	}
	g.staged[s.OperationID] = s
	if g.onStage != nil {
		g.onStage()
	}
	return nil
}
func (g *grantSim) Abort(_ context.Context, id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.aborted = append(g.aborted, id)
	delete(g.staged, id)
	return nil
}
func (g *grantSim) Remove(_ context.Context, id string, keep bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.removeErr != nil {
		return g.removeErr
	}
	g.removed = append(g.removed, id)
	g.hint = append(g.hint, keep)
	for op, s := range g.staged {
		if s.AddonID == id {
			delete(g.staged, op)
		}
	}
	return nil
}
func (g *grantSim) Reconcile(context.Context, map[string]string, func(string) bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reconcil++
	return nil
}
func (g *grantSim) StageInstallDefaults(ctx context.Context, s GrantStage, _ packages.PackageReceipt) error {
	return g.Stage(ctx, s)
}
func (g *grantSim) InstallDefaultsEnabled() bool { return !g.locked }
func (g *grantSim) Blanket(_ context.Context, q BlanketQuery) ([]string, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.blanketCalls++
	g.blanketQuery = q
	if len(g.blanket) == 0 {
		return nil, ""
	}
	return slices.Clone(g.blanket), "blanket:test@rev1"
}
func (g *grantSim) Allows(addon, op string) (bool, hostops.Reason) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.deny[op] {
		return false, hostops.ReasonDeniedByAdmin
	}
	if slices.Contains(g.held, op) {
		return true, hostops.ReasonNone
	}
	for id, s := range g.staged {
		if s.AddonID == addon && slices.Contains(s.Ops, op) && g.m.OperationCompleted(id) {
			return true, hostops.ReasonNone
		}
	}
	return false, hostops.ReasonNotGranted
}
func (g *grantSim) Snapshot(addon string) hostops.EffectiveSet {
	g.mu.Lock()
	ids := make([]string, 0, len(g.staged))
	for id := range g.staged {
		ids = append(ids, id)
	}
	g.mu.Unlock()
	var set hostops.EffectiveSet
	for _, op := range hostops.SupportedOperations() {
		if ok, _ := g.Allows(addon, op); ok {
			set.Operations = append(set.Operations, op)
		}
	}
	return set
}
func (g *grantSim) Entitled(addon string) bool { return len(g.Snapshot(addon).Operations) > 0 }

func (g *grantSim) stagedOps(opID string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.staged[opID].Ops
}

var _ = Describe("install-time host operation grants in the manager", func() {
	// publish builds a release whose manifest asks for the given operations.
	publish := func(r *updateRig, req, opt []string, content string) catalog.Release {
		r.lib.transform = func(m map[string]any) map[string][]byte {
			m["capabilities"] = map[string]any{"service": true, "hostOperations": map[string]any{"required": req, "optional": opt}}
			return nil
		}
		rel := r.lib.publish("1.2.3-dev", "development", content, catalog.Requirements{})
		r.lib.refresh()
		return rel
	}
	install := func(r *updateRig, id string, ap *HostApproval) (OperationStatus, error) {
		return r.m.Submit(ctx, actor, LifecycleCommand{OperationID: id, AddonID: "sample", Action: "install", SourceID: "test", Version: "development", Approval: ap})
	}
	failureOf := func(r *updateRig, id string) string {
		r.m.mu.Lock()
		defer r.m.mu.Unlock()
		return r.m.journal.Operations[id].Status.FailureCode
	}

	Describe("operations this deployment cannot run", func() {
		const why = "this operation works on a single node only"
		var m *Manager
		var g *grantSim
		var cmd LifecycleCommand
		var rc packages.PackageReceipt
		var refused map[string]string
		BeforeEach(func() {
			m = newUpdateRig(false).m
			g = newGrantSim(m)
			refused = map[string]string{}
			m.SetOperationRefusal(func(op string) string { return refused[op] })
			cmd = LifecycleCommand{Action: "install", OperationID: "i1", AddonID: "third", SourceID: "test"}
			rc = packages.PackageReceipt{SourceID: "test", SourceURL: "https://example.invalid/index.yaml", Verification: "sha256", Digest: "sha256:abc"}
			rc.Manifest.ID = "third"
			rc.Manifest.Capabilities.HostOperations = &contract.HostOperations{Required: []string{"workspace.materialize"}, Optional: []string{"egress.audit", "egress.check"}}
		})
		fromIndex := func(reviewed []string, ops ...string) *HostApproval {
			return &HostApproval{Digest: rc.Digest, FromIndex: true, Reviewed: reviewed, Ops: ops, PublisherDecision: publisherDecision(rc)}
		}

		It("passes the approval of an index review that lists every declared operation, one of them unavailable", func() {
			refused["egress.check"] = why
			all := []string{"workspace.materialize", "egress.audit", "egress.check"}
			Expect(approvalMatches(*fromIndex(all), rc)).To(BeTrue())
			// What a filtered Reviewed would do: every install of the package is stale.
			Expect(approvalMatches(*fromIndex([]string{"workspace.materialize", "egress.audit"}), rc)).To(BeFalse())
			cmd.Approval = fromIndex(all, "workspace.materialize", "egress.audit", "egress.check")
			ops, _, err := m.approvedGrant(ctx, cmd, rc)
			Expect(err).NotTo(HaveOccurred())
			Expect(ops).To(Equal([]string{"egress.audit", "workspace.materialize"}), "the unavailable optional operation is not granted")
		})
		It("blocks an unavailable required operation with a typed error before any blanket or grant", func() {
			refused["workspace.materialize"] = why
			g.blanket = []string{"workspace.materialize"}
			_, _, err := m.approvedGrant(ctx, cmd, rc)
			var un *OperationUnavailableError
			Expect(errors.As(err, &un)).To(BeTrue(), "%v", err)
			Expect(un.Op).To(Equal("workspace.materialize"))
			Expect(un.Reason).To(Equal(why))
			Expect(g.blanketCalls).To(BeZero())
			cmd.Approval = fromIndex([]string{"workspace.materialize", "egress.audit", "egress.check"}, "workspace.materialize")
			_, _, err = m.approvedGrant(ctx, cmd, rc)
			Expect(errors.As(err, &un)).To(BeTrue())
			Expect(g.staged).To(BeEmpty())
		})
		It("takes the unavailable operations from the verified manifest, which may declare more than the index listed", func() {
			refused["workspace.materialize"] = why
			// The index listed nothing: the manifest still decides.
			cmd.Approval = fromIndex([]string{})
			_, _, err := m.approvedGrant(ctx, cmd, rc)
			var un *OperationUnavailableError
			Expect(errors.As(err, &un)).To(BeTrue(), "%v", err)
			refused = map[string]string{"egress.check": why}
			_, _, err = m.approvedGrant(ctx, cmd, rc)
			var stale *ApprovalStaleError
			Expect(errors.As(err, &stale)).To(BeTrue(), "an operation the index did not list is still a stale review")
		})
		It("leaves an unavailable optional operation out of the blanket query", func() {
			refused["egress.check"] = why
			g.blanket = []string{"workspace.materialize"}
			_, blanket, err := m.approvedGrant(ctx, cmd, rc)
			Expect(err).NotTo(HaveOccurred())
			Expect(blanket).NotTo(BeEmpty())
			Expect(g.blanketQuery.Optional).To(Equal([]string{"egress.audit"}))
			Expect(g.blanketQuery.Required).To(Equal([]string{"workspace.materialize"}))
		})
		It("changes nothing when the deployment refuses nothing", func() {
			g.blanket = []string{"workspace.materialize"}
			_, _, err := m.approvedGrant(ctx, cmd, rc)
			Expect(err).NotTo(HaveOccurred())
			Expect(g.blanketQuery.Optional).To(Equal([]string{"egress.audit", "egress.check"}))
			m.SetOperationRefusal(nil)
			g.blanketCalls = 0
			_, _, err = m.approvedGrant(ctx, cmd, rc)
			Expect(err).NotTo(HaveOccurred())
			Expect(g.blanketQuery.Optional).To(Equal([]string{"egress.audit", "egress.check"}))
		})
	})

	Describe("official Sandbox first-install defaults", func() {
		var m *Manager
		var g *grantSim
		var cmd LifecycleCommand
		var rc packages.PackageReceipt
		BeforeEach(func() {
			m = newUpdateRig(false).m
			g = newGrantSim(m)
			cmd = LifecycleCommand{Action: "install", OperationID: "i1", AddonID: "sandbox", SourceID: catalog.OfficialLibraryID}
			rc = packages.PackageReceipt{SourceID: catalog.OfficialLibraryID, SourceURL: catalog.OfficialLibraryURL, Verification: "sha256+sigstore", Digest: "sha256:abc"}
			rc.Manifest.ID = "sandbox"
			rc.Manifest.Capabilities.HostOperations = &contract.HostOperations{Optional: []string{"egress.audit", "egress.check", "workspace.admin"}}
		})
		planned := func() []string {
			GinkgoHelper()
			ops, blanket, err := m.approvedGrant(ctx, cmd, rc)
			Expect(err).NotTo(HaveOccurred())
			Expect(blanket).To(BeEmpty())
			return ops
		}
		It("stages exactly the proxy check and audit until the install completes", func() {
			ops := planned()
			Expect(ops).To(Equal([]string{"egress.audit", "egress.check"}))
			Expect(m.stageGrants(ctx, cmd, actor, rc, Status{Identity: "disk-one:sandbox"}, ops, nil, "")).To(Succeed())
			Expect(g.staged["i1"].Generation).To(Equal(uint64(1)))
			allowed, _ := g.Allows("sandbox", "egress.check")
			Expect(allowed).To(BeFalse())
			m.markCompleted("i1")
			allowed, _ = g.Allows("sandbox", "egress.check")
			Expect(allowed).To(BeTrue())
		})
		It("does not add an omitted operation to an explicit approval", func() {
			cmd.Approval = &HostApproval{Digest: rc.Digest, SandboxDefaults: true, Ops: []string{"egress.audit"}}
			Expect(planned()).To(Equal([]string{"egress.audit"}))
		})
		It("never grants undeclared or denied operations or writes under a deployment lock", func() {
			g.deny["egress.check"] = true
			Expect(planned()).To(Equal([]string{"egress.audit"}))
			rc.Manifest.Capabilities.HostOperations.Optional = []string{"egress.check", "workspace.admin"}
			Expect(planned()).To(BeEmpty())
			delete(g.deny, "egress.check")
			g.locked = true
			Expect(planned()).To(BeEmpty())
		})
		It("does not restore a missing grant on upgrade or reinstall", func() {
			m.journal.Addons["sandbox"] = Status{Generation: 1, Installed: true}
			cmd.Action = "upgrade"
			Expect(planned()).To(BeEmpty())
			m.journal.Addons["sandbox"] = Status{Generation: 1}
			cmd.Action = "install"
			Expect(planned()).To(BeEmpty())
		})
		It("requires the official source, signature and exact Sandbox ID", func() {
			rc.SourceURL = "https://example.com/index.yaml"
			Expect(planned()).To(BeEmpty())
			rc.SourceURL, rc.Verification = catalog.OfficialLibraryURL, "sha256"
			Expect(planned()).To(BeEmpty())
			rc.Verification, rc.SourceID = "sha256+sigstore", "third-party"
			Expect(planned()).To(BeEmpty())
			rc.SourceID, rc.Manifest.ID, cmd.AddonID = catalog.OfficialLibraryID, "other", "other"
			Expect(planned()).To(BeEmpty())
		})
		It("does not carry official grants to an approved in-place lookalike", func() {
			m.journal.Addons["sandbox"] = Status{Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: rc}}}
			rc.SourceURL = "https://example.com/index.yaml"
			cmd.Action, cmd.Approval = "upgrade", &HostApproval{Digest: rc.Digest}
			_, _, err := m.approvedGrant(ctx, cmd, rc)
			Expect(err).To(MatchError(ContainSubstring(`uninstall the official add-on "sandbox"`)))
		})
		It("rejects a preselected index approval if the staged receipt is not official", func() {
			cmd.Approval = &HostApproval{SandboxDefaults: true, FromIndex: true, Unpinned: true, Reviewed: rc.Manifest.Capabilities.HostOperations.Optional, Ops: []string{"egress.check"}}
			rc.SourceURL = "https://example.com/index.yaml"
			_, _, err := m.approvedGrant(ctx, cmd, rc)
			var stale *ApprovalStaleError
			Expect(errors.As(err, &stale)).To(BeTrue())
			Expect(g.staged).To(BeEmpty())
		})
		It("plans only the verified defaults when grants are locked by sign-in being off", func() {
			m.LockHostGrants()
			Expect(planned()).To(Equal([]string{"egress.audit", "egress.check"}))
			cmd.Approval = &HostApproval{Digest: rc.Digest, ReviewedSourceID: rc.SourceID, ReviewedSourceFingerprint: sourceFingerprint(rc.SourceURL), ReviewedOfficial: true,
				SandboxDefaults: true, Ops: []string{"egress.check", "workspace.admin"}}
			Expect(planned()).To(Equal([]string{"egress.check"}))
			cmd.Approval.SandboxDefaults = false
			Expect(planned()).To(BeEmpty())
		})
		It("refuses to stage anything but the verified defaults when locked", func() {
			m.LockHostGrants()
			_ = planned()
			err := m.stageGrants(ctx, cmd, actor, rc, Status{Identity: "disk-one:sandbox"}, []string{"workspace.admin"}, nil, "")
			var refusal *HostRequirementsRefusal
			Expect(errors.As(err, &refusal)).To(BeTrue())
			Expect(g.staged).To(BeEmpty())
		})
	})

	Context("with host grants locked", func() {
		var r *updateRig
		var g *grantSim
		var fingerprint string
		const required = "workspace.materialize"
		const optional = "egress.check"
		BeforeEach(func() {
			r = newUpdateRig(false)
			g = newGrantSim(r.m)
			fingerprint = sourceFingerprint(r.lib.server.URL + "/library.yaml")
			g.blanket = []string{required, optional}
			r.m.LockHostGrants()
		})
		AfterEach(func() {
			Expect(g.staged).To(BeEmpty())
			Expect(g.aborted).To(BeEmpty())
			Expect(g.removed).To(BeEmpty())
			Expect(g.blanketCalls).To(BeZero())
			Expect(g.reconcil).To(BeZero())
		})

		It("runs a queued review with no host operations", func() {
			rel := r.lib.publish("1.2.3-dev", "development", "locked", catalog.Requirements{})
			r.lib.refresh()
			cmd := LifecycleCommand{OperationID: "empty", AddonID: "sample", Action: "install", SourceID: "test", Version: "development",
				Approval: &HostApproval{Digest: rel.Digest, ReviewedSourceID: "test", ReviewedSourceFingerprint: fingerprint, FromIndex: true}}
			_, err := r.m.AcceptInstall(ctx, actor, cmd)
			Expect(err).NotTo(HaveOccurred())
			st, err := r.m.RunAccepted(ctx, actor, cmd.OperationID)
			Expect(err).NotTo(HaveOccurred())
			Expect(st.Phase).To(Equal("completed"))
			Expect(st.HostOperations).To(BeNil())
		})

		DescribeTable("installs using only existing access", func(reviewed bool, req []string) {
			g.held = req
			rel := publish(r, req, []string{optional}, "locked")
			var ap *HostApproval
			if reviewed {
				ap = &HostApproval{ReviewedSourceID: "test", ReviewedSourceFingerprint: fingerprint, Digest: rel.Digest, Ops: []string{required, optional}}
			}
			st, err := install(r, "existing", ap)
			Expect(err).NotTo(HaveOccurred())
			Expect(st.Phase).To(Equal("completed"))
			Expect(st.HostOperations.MissingOptional).To(ConsistOf(optional))
		}, Entry("reviewed with no required operations", true, []string{}),
			Entry("reviewed with an existing required permission", true, []string{required}),
			Entry("blanket configured, but not applied", false, []string{required}))

		DescribeTable("refuses missing required access at execution", func(reviewed, denied bool) {
			rel := publish(r, []string{required}, nil, "locked")
			cmd := LifecycleCommand{OperationID: "missing", AddonID: "sample", Action: "install", SourceID: "test", Version: "development"}
			var err error
			if reviewed {
				cmd.Approval = &HostApproval{ReviewedSourceID: "test", ReviewedSourceFingerprint: fingerprint, Digest: rel.Digest, Ops: []string{required}}
				g.held = []string{required}
				_, err = r.m.AcceptInstall(ctx, actor, cmd)
				Expect(err).NotTo(HaveOccurred())
				g.held = nil
			}
			g.deny[required] = denied
			if reviewed {
				_, err = r.m.RunAccepted(ctx, actor, cmd.OperationID)
			} else {
				_, err = r.m.Submit(ctx, actor, cmd)
			}
			var refusal *HostRequirementsRefusal
			Expect(errors.As(err, &refusal)).To(BeTrue())
			Expect(refusal.Blocked()).To(Equal(denied))
			Expect(refusal.Summary.MissingRequired).To(ConsistOf(required))
			st, err := r.m.Status(ctx, "sample")
			Expect(err).NotTo(HaveOccurred())
			Expect(st.Installed).To(BeFalse())
		}, Entry("queued approval, required no longer held", true, false),
			Entry("queued approval, required denied", true, true), Entry("blanket cannot grant required", false, false))

		DescribeTable("refuses stale review before install", func(change func(*HostApproval)) {
			rel := publish(r, nil, []string{optional}, "locked")
			ap := HostApproval{Digest: rel.Digest, ReviewedSourceID: "test", ReviewedSourceFingerprint: fingerprint}
			change(&ap)
			_, err := install(r, "changed", &ap)
			var stale *ApprovalStaleError
			Expect(errors.As(err, &stale)).To(BeTrue())
		}, Entry("other source", func(a *HostApproval) { a.ReviewedSourceID = "other" }),
			Entry("no reviewed source", func(a *HostApproval) { a.ReviewedSourceID = "" }),
			Entry("missing source URL fingerprint", func(a *HostApproval) { a.ReviewedSourceFingerprint = "" }),
			Entry("changed signer", func(a *HostApproval) { a.ReviewedSigner = "other" }),
			Entry("no longer official", func(a *HostApproval) { a.ReviewedOfficial = true }),
			Entry("changed digest", func(a *HostApproval) { a.Digest = "other" }),
			Entry("unreviewed optional operation in verified manifest", func(a *HostApproval) { a.FromIndex, a.Unpinned = true, true }))
	})

	It("refuses an install that needs an operation nobody approved, and says to approve it", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", nil)
		var refusal *HostRequirementsRefusal
		Expect(errors.As(e, &refusal)).To(BeTrue())
		Expect(refusal.Blocked()).To(BeFalse())
		Expect(refusal.Error()).To(ContainSubstring("approve host access"))
		Expect(failureOf(r, "i1")).To(Equal("approval_required"))
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Installed).To(BeFalse())
		Expect(g.staged).To(BeEmpty())
	})

	It("grants only what was approved, declared and registered, and counts it after completion", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, []string{"egress.check", "egress.audit"}, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize", "egress.check", "finetune.start", "no.such.op"}, Revision: 7})
		Expect(e).NotTo(HaveOccurred())
		// The undeclared finetune.start and the unregistered name are dropped;
		// the optional egress.audit was not ticked.
		Expect(g.stagedOps("i1")).To(Equal([]string{"egress.check", "workspace.materialize"}))
		Expect(g.staged["i1"].ExpectedRevision).To(Equal(uint64(7)))
		Expect(g.staged["i1"].Generation).To(Equal(uint64(1)))
		Expect(g.staged["i1"].Identity).To(Equal("disk-one:sample"))
		Expect(r.m.OperationCompleted("i1")).To(BeTrue())
		ok, _ := g.Allows("sample", "workspace.materialize")
		Expect(ok).To(BeTrue())
		ok, _ = g.Allows("sample", "egress.audit")
		Expect(ok).To(BeFalse())
	})

	It("installs a manifest that requests the client job operations once they are approved", func() {
		ops := []string{"client.jobs.cancel", "client.jobs.get", "client.jobs.start"}
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		rel := publish(r, ops, nil, "a")
		_, e := install(r, "i1", nil)
		var refusal *HostRequirementsRefusal
		Expect(errors.As(e, &refusal)).To(BeTrue())
		Expect(refusal.Blocked()).To(BeFalse(), "approval is required, the operations are not unsupported")
		Expect(failureOf(r, "i1")).To(Equal("approval_required"))

		_, e = install(r, "i2", &HostApproval{Digest: rel.Digest, Ops: ops})
		Expect(e).NotTo(HaveOccurred())
		Expect(g.stagedOps("i2")).To(Equal(ops))
	})

	It("never admits another package with the approval of one digest", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		old := publish(r, []string{"workspace.materialize"}, nil, "a")
		publish(r, []string{"workspace.materialize"}, nil, "b")
		_, e := install(r, "i1", &HostApproval{Digest: old.Digest, Ops: []string{"workspace.materialize"}})
		var stale *ApprovalStaleError
		Expect(errors.As(e, &stale)).To(BeTrue())
		Expect(stale.Summary.Required).To(Equal([]string{"workspace.materialize"}))
		Expect(failureOf(r, "i1")).To(Equal("approval_stale"))
		Expect(g.staged).To(BeEmpty())
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Installed).To(BeFalse())
	})

	It("refuses a required operation that is denied, and installs with a denied optional one degraded", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		g.deny["workspace.materialize"] = true
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		var refusal *HostRequirementsRefusal
		Expect(errors.As(e, &refusal)).To(BeTrue())
		Expect(refusal.Blocked()).To(BeTrue())
		Expect(refusal.Error()).To(ContainSubstring("blocks"))
		Expect(failureOf(r, "i1")).To(Equal("blocked_by_policy"))
		Expect(g.staged).To(BeEmpty(), "a denied operation writes nothing")

		delete(g.deny, "workspace.materialize")
		g.deny["egress.check"] = true
		rel = publish(r, []string{"workspace.materialize"}, []string{"egress.check"}, "b")
		_, e = install(r, "i2", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize", "egress.check"}})
		Expect(e).NotTo(HaveOccurred())
		Expect(g.stagedOps("i2")).To(Equal([]string{"workspace.materialize"}))
		st, _ := r.m.Status(ctx, "sample")
		Expect(r.m.requests(st.Generations[0].Receipt).DeniedOptional).To(Equal([]string{"egress.check"}))
	})

	// The candidate calls the host while the manager still holds its lock.
	It("knows the generation of an upgrade as not committed until it is", func() {
		r := newUpdateRig(true)
		newGrantSim(r.m)
		v1 := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: v1.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		v2 := publish(r, []string{"workspace.materialize"}, nil, "b")
		var during []bool
		var operation string
		watched := WithInstallProgress(ctx, func(p InstallProgress) {
			if p.Phase != InstallPhaseStarting {
				return
			}
			op, _, next := r.m.CandidateGeneration("sample", 2)
			_, _, current := r.m.CandidateGeneration("sample", 1)
			operation, during = op, []bool{next, current}
		})
		_, e = r.m.Submit(watched, actor, LifecycleCommand{OperationID: "u1", AddonID: "sample", Action: "upgrade", ExpectedDigest: v1.Digest, CandidateDigest: v2.Digest})
		Expect(e).NotTo(HaveOccurred())
		Expect(during).To(Equal([]bool{true, false}))
		Expect(operation).To(Equal("u1"))
		_, _, left := r.m.CandidateGeneration("sample", 2)
		Expect(left).To(BeFalse())
	})

	It("holds an upgrade that needs more required operations while the old version stays", func() {
		r := newUpdateRig(true)
		g := newGrantSim(r.m)
		v1 := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: v1.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		v2 := publish(r, []string{"workspace.materialize", "workspace.commit"}, nil, "b")
		up := func(id string, ap *HostApproval) error {
			_, e := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: id, AddonID: "sample", Action: "upgrade", ExpectedDigest: v1.Digest, CandidateDigest: v2.Digest, Approval: ap})
			return e
		}
		e = up("u1", nil)
		var refusal *HostRequirementsRefusal
		Expect(errors.As(e, &refusal)).To(BeTrue())
		Expect(refusal.Summary.MissingRequired).To(Equal([]string{"workspace.commit"}))
		Expect(failureOf(r, "u1")).To(Equal("approval_required"))
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Generation).To(Equal(uint64(1)))
		Expect(st.Generations[0].Receipt.Digest).To(Equal(v1.Digest))
		ok, _ := g.Allows("sample", "workspace.materialize")
		Expect(ok).To(BeTrue(), "the old grant keeps working")

		Expect(up("u2", &HostApproval{Digest: v2.Digest, Ops: []string{"workspace.commit"}})).To(Succeed())
		Expect(g.stagedOps("u2")).To(Equal([]string{"workspace.commit"}))
		st, _ = r.m.Status(ctx, "sample")
		Expect(st.Generation).To(Equal(uint64(2)))
		ok, _ = g.Allows("sample", "workspace.commit")
		Expect(ok).To(BeTrue())
	})

	It("runs an upgrade with a new optional operation degraded, and shrinks nothing when fewer are asked", func() {
		r := newUpdateRig(true)
		g := newGrantSim(r.m)
		v1 := publish(r, []string{"workspace.materialize", "workspace.commit"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: v1.Digest, Ops: []string{"workspace.materialize", "workspace.commit"}})
		Expect(e).NotTo(HaveOccurred())
		v2 := publish(r, []string{"workspace.materialize", "workspace.commit"}, []string{"egress.check"}, "b")
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "u1", AddonID: "sample", Action: "upgrade", ExpectedDigest: v1.Digest, CandidateDigest: v2.Digest})
		Expect(e).NotTo(HaveOccurred())
		Expect(g.staged).NotTo(HaveKey("u1"), "nothing is granted without approval")
		ok, _ := g.Allows("sample", "egress.check")
		Expect(ok).To(BeFalse())
		v3 := publish(r, []string{"workspace.materialize"}, nil, "c")
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "u2", AddonID: "sample", Action: "upgrade", ExpectedDigest: v2.Digest, CandidateDigest: v3.Digest})
		Expect(e).NotTo(HaveOccurred())
		ok, _ = g.Allows("sample", "workspace.commit")
		Expect(ok).To(BeTrue(), "an operation the manifest no longer asks for stays")
		Expect(g.removed).To(BeEmpty())
		Expect(g.aborted).To(BeEmpty())
	})

	It("removes the pending entry of an operation that fails after the grants were written", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		// The caller goes away right after the grants are written, so the
		// package cannot be committed.
		cctx, cancel := context.WithCancel(ctx)
		g.onStage = cancel
		_, e := r.m.Submit(cctx, actor, LifecycleCommand{OperationID: "i1", AddonID: "sample", Action: "install", SourceID: "test", Version: "development",
			Approval: &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}}})
		Expect(e).To(HaveOccurred())
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Installed).To(BeFalse())
		Expect(g.aborted).To(ConsistOf("i1"))
		Expect(g.staged).NotTo(HaveKey("i1"))
	})

	It("fails the install when the grants cannot be written, and keeps nothing", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		g.stageErr = errors.New("disk full")
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).To(MatchError(ErrOperationFailed))
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Installed).To(BeFalse())
		g.stageErr = ErrGrantsConflict
		_, e = install(r, "i2", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		var stale *ApprovalStaleError
		Expect(errors.As(e, &stale)).To(BeTrue())
	})

	It("deletes the grants of an add-on when it is uninstalled", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "x1", AddonID: "sample", Action: "uninstall"})
		Expect(e).NotTo(HaveOccurred())
		Expect(g.removed).To(Equal([]string{"sample"}))
		Expect(g.hint).To(Equal([]bool{false}))
		ok, _ := g.Allows("sample", "workspace.materialize")
		Expect(ok).To(BeFalse())
		// A reinstall under the same ID starts with nothing.
		_, e = install(r, "i2", nil)
		Expect(e).To(HaveOccurred())
	})

	It("keeps the add-on installed and its grants when the grants cannot be deleted at uninstall", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		g.mu.Lock()
		g.removeErr = errors.New("store is down")
		g.mu.Unlock()
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "x1", AddonID: "sample", Action: "uninstall"})
		Expect(e).To(HaveOccurred())
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Installed).To(BeTrue(), "the uninstall failed closed")
		// The same operation can be repeated once the store works.
		g.mu.Lock()
		g.removeErr = nil
		g.mu.Unlock()
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "x2", AddonID: "sample", Action: "uninstall"})
		Expect(e).NotTo(HaveOccurred())
		st, _ = r.m.Status(ctx, "sample")
		Expect(st.Installed).To(BeFalse())
		Expect(g.removed).To(Equal([]string{"sample"}))
	})

	It("deletes the records of an add-on with its grants, and fails the uninstall closed when it cannot", func() {
		r := newUpdateRig(false)
		newGrantSim(r.m)
		rec := &recordSim{ids: map[string]bool{"sample": true}}
		r.m.SetAddonRecords(rec)
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())

		rec.err = errors.New("store is down")
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "x1", AddonID: "sample", Action: "uninstall"})
		Expect(e).To(HaveOccurred())
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Installed).To(BeTrue(), "the uninstall failed closed")

		rec.err = nil
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "x2", AddonID: "sample", Action: "uninstall"})
		Expect(e).NotTo(HaveOccurred())
		Expect(rec.deleted).To(Equal([]string{"sample"}))
		Expect(rec.ids).To(BeEmpty())
	})

	It("deletes at reconcile the records of add-ons that are not installed", func() {
		r := newUpdateRig(false)
		newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		rec := &recordSim{ids: map[string]bool{"sample": true, "gone": true}}
		r.m.SetAddonRecords(rec)
		Expect(r.m.ReconcileGrants(ctx)).To(Succeed())
		Expect(rec.deleted).To(Equal([]string{"gone"}))
		Expect(rec.ids).To(HaveKey("sample"))
	})

	It("tells the reminder sources of an installed add-on, enabled or not", func() {
		r := newUpdateRig(false)
		newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		sources := func(id string) []bool {
			installed, declares, e := r.m.ReminderSources(ctx, id)
			Expect(e).NotTo(HaveOccurred())
			return []bool{installed, declares}
		}
		Expect(sources("gone")).To(Equal([]bool{false, false}))
		Expect(sources("sample")).To(Equal([]bool{true, false}))
		r.m.mu.Lock()
		st := r.m.journal.Addons["sample"]
		st.DesiredEnabled = false
		for i := range st.Generations {
			st.Generations[i].Receipt.Manifest.Capabilities.Events = []contract.EventDeclaration{{Type: "sample.note.updated", Recipients: "people"}}
		}
		r.m.journal.Addons["sample"] = st
		r.m.refreshReadView()
		r.m.mu.Unlock()
		Expect(sources("sample")).To(Equal([]bool{true, true}))
	})

	It("holds an upgrade that comes from another library or signer until it is approved", func() {
		for _, change := range []string{"library", "signer"} {
			r := newUpdateRig(false)
			g := newGrantSim(r.m)
			v1 := publish(r, []string{"workspace.materialize"}, nil, "a")
			_, e := install(r, "i1", &HostApproval{Digest: v1.Digest, Ops: []string{"workspace.materialize"}})
			Expect(e).NotTo(HaveOccurred())
			// The installed package now reads as installed from elsewhere, so the
			// next one resolves to a different library or signer.
			r.m.mu.Lock()
			st := r.m.journal.Addons["sample"]
			for i := range st.Generations {
				if change == "library" {
					st.Generations[i].Receipt.SourceID = "elsewhere"
				} else {
					st.Generations[i].Receipt.Verification = "signed-by-someone-else"
				}
			}
			r.m.journal.Addons["sample"] = st
			r.m.mu.Unlock()
			v2 := publish(r, []string{"workspace.materialize"}, nil, "b")
			up := func(id string, ap *HostApproval) error {
				_, e := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: id, AddonID: "sample", Action: "upgrade", SourceID: "test", Version: "development", Approval: ap})
				return e
			}
			e = up("u1", nil)
			var refusal *HostRequirementsRefusal
			Expect(errors.As(e, &refusal)).To(BeTrue(), change)
			Expect(refusal.SourceChanged).To(BeTrue())
			Expect(failureOf(r, "u1")).To(Equal("approval_required"))
			now, _ := r.m.Status(ctx, "sample")
			Expect(now.Generation).To(Equal(uint64(1)), change+": the old version keeps running")
			ok, _ := g.Allows("sample", "workspace.materialize")
			Expect(ok).To(BeTrue())

			Expect(up("u2", &HostApproval{Digest: v2.Digest})).To(Succeed(), change+": a person approved this package")
			now, _ = r.m.Status(ctx, "sample")
			Expect(now.Generation).To(Equal(uint64(2)))
		}
	})

	It("never approves in an automatic upgrade, and does not retry the same candidate", func() {
		r := newUpdateRig(true)
		g := newGrantSim(r.m)
		v1 := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: v1.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		publish(r, []string{"workspace.materialize", "workspace.commit"}, nil, "b")
		res := r.m.AutoUpgrade(ctx)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Upgraded).To(BeFalse())
		Expect(res[0].HeldForApproval).To(BeTrue())
		st, _ := r.m.Status(ctx, "sample")
		Expect(st.Generation).To(Equal(uint64(1)))
		Expect(g.staged).To(HaveLen(1))
		res = r.m.AutoUpgrade(ctx)
		Expect(res).To(HaveLen(1))
		Expect(res[0].SkippedAsFailure).To(BeTrue())
	})

	It("lets the blanket switch grant the required operations of an automatic upgrade", func() {
		r := newUpdateRig(true)
		g := newGrantSim(r.m)
		v1 := publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", &HostApproval{Digest: v1.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		g.blanket = []string{"workspace.commit", "finetune.start"}
		publish(r, []string{"workspace.materialize", "workspace.commit"}, nil, "b")
		res := r.m.AutoUpgrade(ctx)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).NotTo(HaveOccurred())
		Expect(res[0].Upgraded).To(BeTrue())
		var staged GrantStage
		for _, s := range g.staged {
			if s.Action == "upgrade" {
				staged = s
			}
		}
		Expect(staged.Ops).To(Equal([]string{"workspace.commit"}), "only what the manifest declares")
		Expect(staged.Blanket).To(Equal("blanket:test@rev1"))
	})

	It("never lets the blanket switch grant a denied operation", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		g.deny["workspace.materialize"] = true
		g.blanket = []string{"workspace.materialize"}
		publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", nil)
		Expect(e).To(HaveOccurred())
		Expect(failureOf(r, "i1")).To(Equal("blocked_by_policy"))
		Expect(g.staged).To(BeEmpty())
	})

	It("tells the Apps listing which operations are held and which are denied", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, []string{"egress.check", "egress.audit"}, "a")
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "en", AddonID: "sample", Action: "enable"})
		Expect(e).NotTo(HaveOccurred())
		g.mu.Lock()
		g.deny["egress.check"] = true
		g.mu.Unlock()
		apps, e := r.m.Apps(ctx, actor)
		Expect(e).NotTo(HaveOccurred())
		Expect(apps).To(HaveLen(1))
		h := apps[0].Admin.HostOperations
		Expect(h.Granted).To(Equal([]string{"workspace.materialize"}))
		Expect(h.MissingOptional).To(Equal([]string{"egress.audit", "egress.check"}))
		Expect(h.DeniedOptional).To(Equal([]string{"egress.check"}))
	})

	It("keeps a deployment that grants the prefix in the policy file working as before", func() {
		r := newUpdateRig(false)
		r.m.SetHostOps(map[string][]string{"sample": {"workspace."}})
		publish(r, []string{"workspace.materialize"}, nil, "a")
		_, e := install(r, "i1", nil)
		Expect(e).NotTo(HaveOccurred())
	})

	It("is safe to read the grants while installs and changes run", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		rel := publish(r, []string{"workspace.materialize"}, nil, "a")
		var wg sync.WaitGroup
		stop := make(chan struct{})
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						_, _ = r.m.Apps(ctx, actor)
						_ = r.m.OperationCompleted("i1")
						_, _ = g.Allows("sample", "workspace.materialize")
					}
				}
			}()
		}
		_, e := install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		Expect(r.m.HostGrantsChanged(ctx)).To(Succeed())
		close(stop)
		wg.Wait()
	})

	It("stops a running add-on that loses a required operation and starts it again on a grant", func() {
		r := newUpdateRig(false)
		g := newGrantSim(r.m)
		r.m.installer.Host.SDK = 2
		binary := filepath.Join(GinkgoT().TempDir(), "fixture")
		out, e := exec.Command("go", "build", "-o", binary, "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(out))
		executable, e := os.ReadFile(binary)
		Expect(e).NotTo(HaveOccurred())
		r.lib.transform = func(m map[string]any) map[string][]byte {
			m["capabilities"] = map[string]any{"service": true, "hostOperations": map[string]any{"required": []string{"workspace.materialize"}}}
			return map[string][]byte{"bin/sample": executable, "fixture.json": []byte(`{"mode":"normal"}`)}
		}
		rel := r.lib.publish("1.2.3-dev", "development", "live", catalog.Requirements{})
		r.lib.refresh()
		s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(r.cfg.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: time.Second, StableHealth: time.Second})
		Expect(e).NotTo(HaveOccurred())
		Expect(r.m.AttachRuntime(ctx, s)).To(Succeed())
		_, e = install(r, "i1", &HostApproval{Digest: rel.Digest, Ops: []string{"workspace.materialize"}})
		Expect(e).NotTo(HaveOccurred())
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "en", AddonID: "sample", Action: "enable"})
		Expect(e).NotTo(HaveOccurred())
		_, e = r.m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())

		g.mu.Lock()
		g.deny["workspace.materialize"] = true
		g.mu.Unlock()
		started, stopped, e := r.m.HostGrantsChangedReport(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(started).To(BeEmpty())
		Expect(stopped).To(Equal([]string{"sample"}), "the report names the add-on that stopped")
		_, e = r.m.Runtime(ctx, "sample")
		Expect(e).To(HaveOccurred(), "the add-on stopped when its required operation was denied")
		r.m.mu.Lock()
		Expect(r.m.instances).NotTo(HaveKey("sample"))
		r.m.mu.Unlock()
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: "en2", AddonID: "sample", Action: "enable"})
		Expect(e).To(HaveOccurred(), "enabling is refused while the operation is denied")

		g.mu.Lock()
		delete(g.deny, "workspace.materialize")
		g.mu.Unlock()
		started, stopped, e = r.m.HostGrantsChangedReport(ctx)
		Expect(e).NotTo(HaveOccurred())
		Expect(started).To(Equal([]string{"sample"}))
		Expect(stopped).To(BeEmpty())
		_, e = r.m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred(), "the add-on starts again once the operation is allowed")
	})
})

// recordSim stands in for the host's records of add-ons.
type recordSim struct {
	ids     map[string]bool
	deleted []string
	err     error
}

func (r *recordSim) Addons(context.Context) ([]string, error) {
	var out []string
	for id := range r.ids {
		out = append(out, id)
	}
	return out, nil
}

func (r *recordSim) DeleteAddon(_ context.Context, id string) error {
	if r.err != nil {
		return r.err
	}
	delete(r.ids, id)
	r.deleted = append(r.deleted, id)
	return nil
}
