//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	moveIssuer = "https://issuer.example"
	moveSigner = "release@example.org"
)

// failingExport is a policy whose backup cannot be taken.
type failingExport struct{ upgradePolicy }

func (*failingExport) Export(context.Context, string) (recovery.PolicyExport, error) {
	return recovery.PolicyExport{}, errors.New("no space for the access state")
}

type moveRig struct {
	*updateRig
	authority *signing.Authority
	repo      string
	records   *delegations.FileStore
	ops       int
}

// newMoveRig is an owner with data recovery, uploads and one library that
// requires a signature. With scoped the signature is trusted only through an
// enrolled publisher, not through public trust.
func newMoveRig(scoped bool, policy recovery.PolicyPort) *moveRig {
	GinkgoHelper()
	r := &moveRig{updateRig: newUpdateRig(false)}
	reg := httptest.NewServer(registry.New())
	DeferCleanup(reg.Close)
	r.repo = strings.TrimPrefix(reg.URL, "http://") + "/team/addon"
	var e error
	r.authority, e = signing.New()
	Expect(e).NotTo(HaveOccurred())
	if scoped {
		r.m.installer.SignatureTrust, e = signing.New()
		Expect(e).NotTo(HaveOccurred())
		raw, e := r.authority.TrustedRootJSON()
		Expect(e).NotTo(HaveOccurred())
		draft := publishers.Draft{Label: "fixture", Issuer: moveIssuer, Identity: moveSigner, Repositories: []string{r.repo}, TrustedRoot: raw}
		review, e := r.m.PublisherStore().Preview(actor.UserID, draft)
		Expect(e).NotTo(HaveOccurred())
		_, e = r.m.PublisherStore().Save(actor.UserID, publishers.Enrollment{Draft: draft, ExpectedFingerprint: review.Publisher.Fingerprint, ReviewToken: review.ReviewToken})
		Expect(e).NotTo(HaveOccurred())
	} else {
		r.m.installer.SignatureTrust = r.authority
	}
	r.setPolicy(catalog.VerificationPolicy{RequireSignature: true, Issuer: moveIssuer, Identity: moveSigner})
	if policy == nil {
		policy = &upgradePolicy{}
	}
	rec, e := recovery.New(recovery.Config{Root: r.m.config.Root, Host: r.m.RecoveryHost(), Policy: policy, Admin: admin})
	Expect(e).NotTo(HaveOccurred())
	r.m.SetRecovery(rec)
	r.m.SetUploads(&uploads.Store{Root: filepath.Join(GinkgoT().TempDir(), "uploads")})
	r.records, e = delegations.NewFileStore(filepath.Join(GinkgoT().TempDir(), "delegations.json"))
	Expect(e).NotTo(HaveOccurred())
	r.m.SetAddonRecords(r.records)
	return r
}

func (r *moveRig) setPolicy(p catalog.VerificationPolicy) {
	GinkgoHelper()
	src, ok := r.lib.sources.Configured("test")
	Expect(ok).To(BeTrue())
	src.Policy = p
	Expect(r.lib.sources.Save(ctx, actor, src)).To(Succeed())
}

func manifestOf(version string, dataMax int) func(map[string]any) {
	return func(m map[string]any) {
		m["version"] = version
		m["dataFormat"] = map[string]int{"min": 1, "max": dataMax}
	}
}

// publish makes version the only entry of the library, signed or not.
func (r *moveRig) publish(version string, dataMax int, binary string, signed bool) {
	GinkgoHelper()
	artifact := "oci://" + r.repo + ":build"
	digest := pushFixture(artifact, binary, manifestOf(version, dataMax))
	if signed {
		sig, e := r.authority.Bundle(strings.TrimPrefix(digest, "sha256:"), moveSigner, moveIssuer)
		Expect(e).NotTo(HaveOccurred())
		attachSignature(r.repo, digest, sig)
	}
	r.lib.mu.Lock()
	r.lib.releases = []catalog.Release{{ID: "sample", Name: "Sample", Version: version, Artifact: artifact, Digest: digest, OS: "linux", Arch: "amd64"}}
	r.lib.mu.Unlock()
	r.lib.refresh()
}

func (r *moveRig) next() string {
	r.ops++
	return fmt.Sprintf("move-op-%d", r.ops)
}

// upload installs or upgrades an unsigned zip, as the dialog does.
func (r *moveRig) upload(action, version string, binary []byte) {
	GinkgoHelper()
	var doc map[string]any
	raw, e := os.ReadFile("../../../tests/addons/fixtures/packages/manifest.json")
	Expect(e).NotTo(HaveOccurred())
	Expect(json.Unmarshal(raw, &doc)).To(Succeed())
	manifestOf(version, 2)(doc)
	raw, e = json.Marshal(doc)
	Expect(e).NotTo(HaveOccurred())
	var b bytes.Buffer
	Expect(zipformat.Write(&b, "sample", version, "linux", "amd64", "bin/sample", []zipformat.Entry{
		{Name: "manifest.json", Data: raw}, {Name: "bin/sample", Data: binary, Exec: true},
	})).To(Succeed())
	id, _, e := r.m.FileBegin(ctx, actor, "sample.zip")
	Expect(e).NotTo(HaveOccurred())
	for at, data := 0, b.Bytes(); at < len(data); at += 1 << 20 {
		Expect(r.m.FileChunk(ctx, actor, id, int64(at), data[at:min(at+1<<20, len(data))])).To(Succeed())
	}
	_, e = r.m.FileFinish(ctx, actor, id)
	Expect(e).NotTo(HaveOccurred())
	rel, e := r.m.PreviewRelease(WithFileOwner(ctx, actor.UserID), zipformat.SourceID, "sample", id)
	Expect(e).NotTo(HaveOccurred())
	_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: action, SourceID: zipformat.SourceID, Version: id, Approval: &HostApproval{Digest: rel.Digest}})
	Expect(e).NotTo(HaveOccurred())
}

func (r *moveRig) status() Status {
	GinkgoHelper()
	s, e := r.m.Status(ctx, "sample")
	Expect(e).NotTo(HaveOccurred())
	return s
}

func (r *moveRig) installed() apps.Installed {
	GinkgoHelper()
	list, e := r.m.Installed(ctx, actor)
	Expect(e).NotTo(HaveOccurred())
	Expect(list).To(HaveLen(1))
	return list[0]
}

func (r *moveRig) dataFile() string { return filepath.Join(r.status().DataDirectory, "kept") }

// seed gives the add-on data and a person's choices.
func (r *moveRig) seed() {
	GinkgoHelper()
	Expect(os.MkdirAll(r.status().DataDirectory, 0700)).To(Succeed())
	Expect(os.WriteFile(r.dataFile(), []byte("precious bytes"), 0600)).To(Succeed())
	_, e := r.records.Put(ctx, "person", "sample", "binding", "model", time.Now())
	Expect(e).NotTo(HaveOccurred())
}

func (r *moveRig) expectUntouched(generation uint64) {
	GinkgoHelper()
	Expect(os.ReadFile(r.dataFile())).To(Equal([]byte("precious bytes")))
	Expect(r.status().Generation).To(Equal(generation))
}

func (r *moveRig) hasDelegation() bool {
	GinkgoHelper()
	_, ok, e := r.records.Get(ctx, "person", "sample")
	Expect(e).NotTo(HaveOccurred())
	return ok
}

// command is the command the host access owner builds from a move preview.
func (r *moveRig) command(version string) (LifecycleCommand, error) {
	rel, move, e := r.m.PreviewMove(ctx, "test", "sample", version)
	if e != nil {
		return LifecycleCommand{}, e
	}
	action := "install"
	if rel.Installed {
		action = "upgrade"
	}
	return LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: action, SourceID: "test", Version: version, MoveFrom: move.PreviousReceipt,
		Approval: &HostApproval{Digest: rel.Digest, PublisherDecision: rel.PublisherDecision, ReviewedSourceID: "test",
			ReviewedSourceFingerprint: rel.SourceFingerprint, ReviewedSigner: rel.Signer, ReviewedOfficial: rel.Official}}, nil
}

func (r *moveRig) move(version string) (OperationStatus, error) {
	GinkgoHelper()
	cmd, e := r.command(version)
	Expect(e).NotTo(HaveOccurred())
	return r.m.Submit(ctx, actor, cmd)
}

func refusedWith(e error, code string) {
	GinkgoHelper()
	var cause *FailureCause
	Expect(errors.As(e, &cause)).To(BeTrue(), "%v", e)
	Expect(cause.Code).To(Equal(code))
}

var _ = Describe("moving the data of an uploaded add-on to a library", func() {
	DescribeTable("upgrades in place and keeps the data and the delegations", func(scoped, retained bool) {
		r := newMoveRig(scoped, nil)
		r.upload("install", "1.0.0", []byte("unsigned"))
		r.seed()
		before := r.status()
		old := before.Generations[0].Receipt
		Expect(old.PlainUpload()).To(BeTrue())
		// No library offers it yet, so the page offers no move.
		Expect(r.installed().MoveTargets).To(BeEmpty())
		r.publish("1.1.0", 2, "signed", true)
		Expect(r.installed().MoveTargets).To(Equal([]apps.MoveTarget{{SourceID: "test", SourceName: "Test", Version: "1.1.0", Selection: "1.1.0"}}))
		if retained {
			_, e := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: "uninstall"})
			Expect(e).NotTo(HaveOccurred())
		}

		_, move, e := r.m.PreviewMove(ctx, "test", "sample", "1.1.0")
		Expect(e).NotTo(HaveOccurred())
		Expect(move.FromOrigin).To(Equal(zipformat.OriginLabel))
		Expect(move.FromVersion).To(Equal("1.0.0"))
		Expect(move.FromDigest).To(Equal(old.Digest))
		Expect(move.ToSourceName).To(Equal("Test"))

		cmd, e := r.command("1.1.0")
		Expect(e).NotTo(HaveOccurred())
		op, e := r.m.Submit(ctx, actor, cmd)
		Expect(e).NotTo(HaveOccurred())
		Expect(op.Phase).To(Equal("completed"))

		after := r.status()
		Expect(after.Installed).To(BeTrue())
		Expect(after.DesiredEnabled).To(Equal(before.DesiredEnabled && !retained))
		Expect(after.Identity).To(Equal(before.Identity))
		got := after.Generations[len(after.Generations)-1].Receipt
		Expect(got.SourceID).To(Equal("test"))
		if scoped {
			Expect(got.Verification).To(Equal(packages.PublisherVerification))
		} else {
			Expect(got.Verification).To(Equal("sha256+sigstore"))
		}
		Expect(r.installed().MoveTargets).To(BeEmpty())
		// A grant bound to the package does not carry over to the new signer.
		Expect(got.GrantKey()).NotTo(Equal(old.GrantKey()))
		Expect(os.ReadFile(r.dataFile())).To(Equal([]byte("precious bytes")))
		// An uninstall already removed the delegations; a move removes none.
		Expect(r.hasDelegation()).To(Equal(!retained))

		record := r.m.journal.Operations[cmd.OperationID].Move
		Expect(record).NotTo(BeNil())
		Expect(record.FromDigest).To(Equal(old.Digest))
		Expect(record.ToDigest).To(Equal(got.Digest))
		Expect(record.ToSourceID).To(Equal("test"))
		Expect(record.By).To(Equal(actor.UserID))
		persisted, e := os.ReadFile(filepath.Join(r.m.config.Root, "journal.json"))
		Expect(e).NotTo(HaveOccurred())
		Expect(string(persisted)).To(ContainSubstring(`"move":{`))

		backups, e := r.m.DataRecovery().List(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(backups).NotTo(BeEmpty())
		// The same request again answers from the record and moves nothing.
		replay, e := r.m.Submit(ctx, actor, cmd)
		Expect(e).NotTo(HaveOccurred())
		Expect(replay.Phase).To(Equal("completed"))
		Expect(r.status().Generations).To(HaveLen(len(after.Generations)))
	},
		Entry("public trust, installed", false, false),
		Entry("public trust, retained data", false, true),
		Entry("scoped publisher, installed", true, false),
		Entry("scoped publisher, retained data", true, true))

	DescribeTable("compares versions as the contract does", func(installed, offered string, newer bool) {
		r := newMoveRig(false, nil)
		r.upload("install", installed, []byte("unsigned"))
		r.seed()
		r.publish(offered, 2, "signed", true)
		if !newer {
			_, e := r.command(offered)
			refusedWith(e, CauseMoveOlder)
			r.expectUntouched(1)
			return
		}
		_, e := r.move(offered)
		Expect(e).NotTo(HaveOccurred())
	},
		Entry("a release after a development prerelease", "0.3.6-dev.4", "0.4.0", true),
		Entry("the same version", "1.0.0", "1.0.0", true),
		Entry("an older release", "0.4.0", "0.3.9", false),
		Entry("a development prerelease of an older release", "0.4.0", "0.3.6-dev.4", false),
		Entry("a prerelease of the installed release", "1.0.0", "1.0.0-rc.1", false))

	It("refuses an unsigned target, another add-on, a lower data format and a library that is off", func() {
		r := newMoveRig(false, nil)
		r.upload("install", "1.0.0", []byte("unsigned"))
		r.seed()

		r.publish("1.1.0", 1, "signed", true)
		_, e := r.command("1.1.0")
		refusedWith(e, CauseDataFormat)

		// The library requires a signature and the package has none.
		r.publish("1.2.0", 2, "nobody signed this", false)
		_, e = r.command("1.2.0")
		Expect(e).To(HaveOccurred())

		r.publish("1.3.0", 2, "signed", true)
		good, e := r.command("1.3.0")
		Expect(e).NotTo(HaveOccurred())
		_, _, e = r.m.PreviewMove(ctx, "test", "other", "1.3.0")
		Expect(e).To(HaveOccurred())

		r.setPolicy(catalog.VerificationPolicy{})
		r.lib.refresh()
		_, e = r.command("1.3.0")
		refusedWith(e, CauseMoveTarget)
		// A command built before the library stopped requiring signatures.
		good.OperationID = r.next()
		_, e = r.m.Submit(ctx, actor, good)
		Expect(e).To(HaveOccurred())
		r.expectUntouched(1)
		Expect(r.hasDelegation()).To(BeTrue())
	})

	It("refuses data that is not from a plain upload", func() {
		r := newMoveRig(false, nil)
		r.publish("1.0.0", 2, "signed", true)
		_, e := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: "install", SourceID: "test", Version: "1.0.0"})
		Expect(e).NotTo(HaveOccurred())
		r.seed()
		r.publish("1.1.0", 2, "signed two", true)
		_, e = r.command("1.1.0")
		refusedWith(e, CauseMoveSource)
		r.expectUntouched(1)
	})

	It("never moves between two signed publishers, even through an upload in between", func() {
		r := newMoveRig(false, nil)
		r.publish("1.0.0", 2, "first publisher", true)
		_, e := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: "install", SourceID: "test", Version: "1.0.0"})
		Expect(e).NotTo(HaveOccurred())
		// No data files yet, so a normal upload may replace the signed package.
		r.upload("upgrade", "1.1.0", []byte("unsigned"))
		r.seed()
		// The same library now names another signer.
		r.setPolicy(catalog.VerificationPolicy{RequireSignature: true, Issuer: moveIssuer, Identity: "second@example.org"})
		r.publish("1.2.0", 2, "second publisher", false)
		sig := r.lib.releases[0].Digest
		bundle, e := r.authority.Bundle(strings.TrimPrefix(sig, "sha256:"), "second@example.org", moveIssuer)
		Expect(e).NotTo(HaveOccurred())
		attachSignature(r.repo, sig, bundle)
		_, e = r.command("1.2.0")
		refusedWith(e, CauseMovePublisher)
		r.expectUntouched(2)
	})

	It("never moves past a file that was allowed once with an unverified publisher", func() {
		r := newMoveRig(false, nil)
		r.upload("install", "1.0.0", []byte("unsigned"))
		r.seed()
		r.publish("1.1.0", 2, "signed", true)
		// An earlier generation, as an upload over a one-file approval leaves it.
		st := r.m.journal.Addons["sample"]
		manual := st.Generations[0]
		manual.Number = 0
		manual.Receipt.Verification, manual.Receipt.ManualApproval = packages.ManualVerification, &packages.ManualApproval{}
		st.Generations = append([]Generation{manual}, st.Generations...)
		r.m.journal.Addons["sample"] = st
		_, e := r.command("1.1.0")
		refusedWith(e, CauseMovePublisher)
		r.expectUntouched(1)
	})

	It("is a decision of an administrator, never of the owner, a queue or an update", func() {
		r := newMoveRig(false, nil)
		r.upload("install", "1.0.0", []byte("unsigned"))
		r.seed()
		r.publish("1.1.0", 2, "signed", true)
		cmd, e := r.command("1.1.0")
		Expect(e).NotTo(HaveOccurred())

		stranger := contract.Actor{UserID: "viewer", CredentialID: "key", Mode: "named-user"}
		_, e = r.m.Submit(ctx, stranger, cmd)
		Expect(e).To(MatchError(ErrForbidden))
		_, e = r.m.submit(ctx, actor, cmd, true)
		Expect(e).To(MatchError(ErrForbidden))
		_, e = r.m.AcceptInstall(ctx, actor, cmd)
		Expect(e).To(HaveOccurred())
		pinned := cmd
		pinned.ExpectedDigest, pinned.CandidateDigest = r.status().Generations[0].Receipt.Digest, cmd.Approval.Digest
		_, e = r.m.SubmitUpgrade(ctx, actor, pinned)
		Expect(e).To(HaveOccurred())

		for _, strip := range []func(*LifecycleCommand){
			func(c *LifecycleCommand) { c.Approval = nil },
			func(c *LifecycleCommand) {
				ap := *c.Approval
				ap.ReviewedSourceID = ""
				c.Approval = &ap
			},
		} {
			bad := cmd
			strip(&bad)
			_, e = r.m.Submit(ctx, actor, bad)
			Expect(e).To(MatchError(ErrForbidden))
		}
		r.m.LockHostGrants()
		_, e = r.m.Submit(ctx, actor, cmd)
		Expect(e).To(MatchError(ErrForbidden))
		r.expectUntouched(1)
		Expect(r.m.journal.Operations).NotTo(HaveKey(cmd.OperationID))
	})

	It("keeps the refusals of the normal upgrade and reinstall", func() {
		for _, scoped := range []bool{false, true} {
			r := newMoveRig(scoped, nil)
			r.upload("install", "1.0.0", []byte("unsigned"))
			r.seed()
			r.publish("1.1.0", 2, "signed", true)
			cmd := LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: "upgrade", SourceID: "test", Version: "1.1.0"}
			_, e := r.m.Submit(ctx, actor, cmd)
			Expect(e).To(MatchError(ErrOperationFailed))
			r.expectUntouched(1)
			_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: "uninstall"})
			Expect(e).NotTo(HaveOccurred())
			cmd.OperationID, cmd.Action = r.next(), "install"
			_, e = r.m.Submit(ctx, actor, cmd)
			Expect(e).To(MatchError(ErrOperationFailed))
			Expect(r.status().Installed).To(BeFalse())
		}
	})

	It("refuses a confirmation for a package that is no longer the installed one", func() {
		r := newMoveRig(false, nil)
		r.upload("install", "1.0.0", []byte("unsigned"))
		r.seed()
		r.publish("2.0.0", 2, "signed", true)
		cmd, e := r.command("2.0.0")
		Expect(e).NotTo(HaveOccurred())
		r.upload("upgrade", "1.5.0", []byte("another upload"))
		_, e = r.m.Submit(ctx, actor, cmd)
		var stale *ApprovalStaleError
		Expect(errors.As(e, &stale)).To(BeTrue(), "%v", e)
		Expect(r.m.journal.Operations).NotTo(HaveKey(cmd.OperationID))
		r.expectUntouched(2)
	})

	It("refuses another package than the one that was reviewed", func() {
		r := newMoveRig(false, nil)
		r.upload("install", "1.0.0", []byte("unsigned"))
		r.seed()
		r.publish("1.1.0", 2, "signed", true)
		cmd, e := r.command("1.1.0")
		Expect(e).NotTo(HaveOccurred())
		r.publish("1.1.0", 2, "swapped after the review", true)
		_, e = r.m.Submit(ctx, actor, cmd)
		var stale *ApprovalStaleError
		Expect(errors.As(e, &stale)).To(BeTrue(), "%v", e)
		r.expectUntouched(1)
	})

	It("stops when the backup cannot be taken", func() {
		r := newMoveRig(false, &failingExport{})
		r.upload("install", "1.0.0", []byte("unsigned"))
		r.seed()
		r.publish("1.1.0", 2, "signed", true)
		_, e := r.move("1.1.0")
		Expect(e).To(MatchError(ErrOperationFailed))
		r.expectUntouched(1)
		Expect(r.hasDelegation()).To(BeTrue())
	})

	DescribeTable("puts the data back and runs the previous generation when the new package does not start", func(dataMax int) {
		r := newMoveRig(false, nil)
		dir := GinkgoT().TempDir()
		binary := filepath.Join(dir, "fixture")
		out, e := exec.Command("go", "build", "-o", binary, "../../../tests/addons/fixture/cmd").CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(out))
		fixtureBinary, e := os.ReadFile(binary)
		Expect(e).NotTo(HaveOccurred())
		s, e := addonruntime.NewSupervisor(addonruntime.Config{StateRoot: filepath.Join(r.m.config.Root, "runtime"), Limits: contract.DefaultLimits(), ReadyTimeout: 5 * time.Second, StableHealth: time.Second})
		Expect(e).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close(ctx)).To(Succeed()) })
		Expect(r.m.AttachRuntime(ctx, s)).To(Succeed())
		r.upload("install", "1.0.0", fixtureBinary)
		r.seed()
		_, e = r.m.Submit(ctx, actor, LifecycleCommand{OperationID: r.next(), AddonID: "sample", Action: "enable", Generation: 1})
		Expect(e).NotTo(HaveOccurred())
		// The candidate damages the data and exits before the handshake.
		r.publish("2.0.0", dataMax, "#!/bin/sh\necho damaged > '"+r.dataFile()+"'\nexit 3\n", true)

		cmd, e := r.command("2.0.0")
		Expect(e).NotTo(HaveOccurred())
		op, e := r.m.Submit(ctx, actor, cmd)
		Expect(e).To(MatchError(ErrOperationFailed))
		Expect(op.Phase).To(Equal("failed"))

		r.expectUntouched(1)
		Expect(r.hasDelegation()).To(BeTrue())
		running, e := r.m.Runtime(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(running.Generation).To(Equal(uint64(1)))
		Expect(r.m.DataRecovery().StateOf("sample")).To(Equal(string(recovery.StateReady)))
	},
		Entry("with the same data format", 2),
		Entry("with a newer data format", 3))
})

// attachSignature publishes a signature bundle of digest in repo.
func attachSignature(repo, digest string, bundle []byte) {
	GinkgoHelper()
	ref, e := name.NewRepository(repo)
	Expect(e).NotTo(HaveOccurred())
	const media = "application/vnd.dev.sigstore.bundle.v0.3+json"
	img, e := mutate.AppendLayers(empty.Image, static.NewLayer(bundle, types.MediaType(media)))
	Expect(e).NotTo(HaveOccurred())
	Expect(remote.Write(ref.Tag("signature"), img)).To(Succeed())
	hash, e := img.Digest()
	Expect(e).NotTo(HaveOccurred())
	size, e := img.Size()
	Expect(e).NotTo(HaveOccurred())
	idx := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Digest: hash, Size: size, MediaType: types.DockerManifestSchema2, ArtifactType: media}})
	Expect(remote.WriteIndex(ref.Tag(strings.Replace(digest, ":", "-", 1)), idx)).To(Succeed())
}
