// SPDX-License-Identifier: MIT
package preinstall_test

// Install from a file of a signed bundle, on the real owner of this package's
// rig: it has data recovery and needs no add-on process.

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/preinstall"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func withoutTransparency(path string) []byte {
	GinkgoHelper()
	zr, e := zip.OpenReader(path)
	Expect(e).NotTo(HaveOccurred())
	defer zr.Close()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, f := range zr.File {
		if f.Name != bundle.SignatureName {
			Expect(w.Copy(f)).To(Succeed())
			continue
		}
		rc, e := f.Open()
		Expect(e).NotTo(HaveOccurred())
		var d map[string]any
		Expect(json.NewDecoder(rc).Decode(&d)).To(Succeed())
		Expect(rc.Close()).To(Succeed())
		delete(d["verificationMaterial"].(map[string]any), "tlogEntries")
		dst, e := w.Create(f.Name)
		Expect(e).NotTo(HaveOccurred())
		Expect(json.NewEncoder(dst).Encode(d)).To(Succeed())
	}
	Expect(w.Close()).To(Succeed())
	return b.Bytes()
}

func fixedSourceEntries() []map[string]any {
	policy := map[string]any{"issuer": issuer, "identity": signer}
	return []map[string]any{{"id": "fixture", "name": "Fixture", "url": libraryURL, "kind": "addon", "format": "library", "policy": policy}, {"id": "backends", "name": "Backends", "url": "oci://registry.example/backends:1", "kind": "backend", "format": "gallery", "policy": policy}, {"id": "models", "name": "Models", "url": "oci://registry.example/models:1", "kind": "model", "format": "gallery", "policy": policy}}
}

var _ = Describe("install from a signed file", func() {
	var r *rig
	var uploadDir string
	var ops int

	useUploads := func() {
		r.manager.SetUploads(&uploads.Store{Root: uploadDir})
	}
	BeforeEach(func() {
		r = newRig()
		uploadDir = filepath.Join(r.dir, "uploads")
		useUploads()
	})

	upload := func(data []byte) (addons.FileView, error) {
		GinkgoHelper()
		id, _, err := r.manager.FileBegin(ctx, admin, "fixture.zip")
		Expect(err).NotTo(HaveOccurred())
		Expect(r.manager.FileChunk(ctx, admin, id, 0, data)).To(Succeed())
		return r.manager.FileFinish(ctx, admin, id)
	}
	uploadFile := func(path string) (addons.FileView, error) {
		GinkgoHelper()
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		return upload(data)
	}
	staged := func(s seed) addons.FileView {
		GinkgoHelper()
		v, err := uploadFile(r.bundleFile(s))
		Expect(err).NotTo(HaveOccurred())
		return v
	}
	// approve submits as the dialog does: with the digest of its preview.
	approve := func(action string, v addons.FileView) error {
		GinkgoHelper()
		rel, err := r.manager.PreviewRelease(addons.WithFileOwner(ctx, admin.UserID), zipformat.SourceID, v.AddonID, v.FileID)
		Expect(err).NotTo(HaveOccurred())
		ops++
		_, err = r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: "file-" + string(rune('a'+ops%26)) + v.FileID, AddonID: v.AddonID, Action: action,
			SourceID: zipformat.SourceID, Version: v.FileID, Approval: &addons.HostApproval{Digest: rel.Digest}})
		return err
	}
	libraries := func() []catalog.Source { return r.sources.Entries() }
	noLibrary := func() {
		GinkgoHelper()
		Expect(libraries()).To(BeEmpty())
	}
	emptyDir := func(dir string) {
		GinkgoHelper()
		found, err := filepath.Glob(filepath.Join(dir, "*"))
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeEmpty())
	}
	cause := func(err error, code string) {
		GinkgoHelper()
		var typed *addons.FailureCause
		Expect(errors.As(err, &typed)).To(BeTrue(), "%v", err)
		Expect(typed.Code).To(Equal(code))
	}
	fileRefusal := func(err error, code string) {
		GinkgoHelper()
		var refused *packages.FileError
		Expect(errors.As(err, &refused)).To(BeTrue(), "%v", err)
		Expect(refused.Code).To(Equal(code))
		Expect(refused.Msg).NotTo(ContainSubstring(r.dir))
		emptyDir(uploadDir)
	}
	// unsigned is an add-on zip of the fixture, as `make addons-zip` writes it.
	unsigned := func(version string, sources ...map[string]any) []byte {
		GinkgoHelper()
		one := map[string]int{"min": 1, "max": 1}
		doc := map[string]any{"schemaVersion": 1, "id": addonID, "version": version, "executable": "bin/sample", "os": "linux", "arch": "amd64",
			"host": map[string]int{"min": 1, "max": 2}, "api": map[string]uint64{"min": contract.HostAPIVersion, "max": contract.HostAPIVersion}, "protocol": one,
			"dataFormat": map[string]int{"min": 1, "max": 2}, "capabilities": map[string]any{"service": true}}
		if sources != nil {
			doc["featureLevel"] = 23
			doc["librarySources"] = sources
		}
		manifest, err := json.Marshal(doc)
		Expect(err).NotTo(HaveOccurred())
		var b bytes.Buffer
		Expect(zipformat.Write(&b, addonID, version, "linux", "amd64", "bin/sample", []zipformat.Entry{
			{Name: "manifest.json", Data: manifest}, {Name: "bin/sample", Data: []byte("unsigned " + version), Exec: true},
		})).To(Succeed())
		return b.Bytes()
	}

	It("shows the verified signer and library, and adds nothing before the approval", func() {
		v := staged(seed{version: "1.2.3"})
		Expect(v.Signed).To(BeTrue())
		Expect(v.Signer).To(Equal(signer))
		Expect(v.Issuer).To(Equal(issuer))
		Expect(v.LibraryID).To(Equal("fixture"))
		Expect(v.LibraryURL).To(Equal(libraryURL))
		Expect(v.NewLibrary).To(BeTrue())
		Expect(v.Official).To(BeFalse())
		Expect(v.Source).To(Equal(zipformat.SourceID))
		Expect(v.Origin).To(Equal(addons.SignedOrigin))
		rel, err := r.manager.PreviewRelease(addons.WithFileOwner(ctx, admin.UserID), zipformat.SourceID, addonID, v.FileID)
		Expect(err).NotTo(HaveOccurred())
		Expect(rel.Signer).To(Equal(signer))
		noLibrary()
		// Abandoned: nothing stays.
		Expect(r.manager.FileDrop(ctx, admin, v.FileID)).To(Succeed())
		emptyDir(uploadDir)
		emptyDir(filepath.Join(r.dir, "owner", "packages"))
		noLibrary()
	})

	DescribeTable("refuses library sources before manual approval", func(reason string) {
		grants := &grantStore{}
		r.manager.SetGrantStore(grants)
		path := r.bundleFile(seed{version: "1.2.3", sources: fixedSourceEntries(), required: []string{"events.emit"}})
		var data []byte
		if reason == packages.MissingTransparency {
			data = withoutTransparency(path)
		} else {
			var err error
			data, err = os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			r.installer.SignatureTrust, err = signing.New()
			Expect(err).NotTo(HaveOccurred())
		}
		session := contract.Actor{UserID: "admin", CredentialID: "session:one", Mode: "named-user"}
		review, err := r.manager.ReviewManualFile(ctx, session, "fixture.zip", bytes.NewReader(data))
		Expect(err).To(MatchError(ContainSubstring("librarySources requires a verified signed bundle")))
		Expect(review.Handle).To(BeEmpty())
		Expect(grants.staged).To(BeEmpty())
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
	}, Entry("missing transparency", packages.MissingTransparency), Entry("unknown authority", packages.UnknownAuthority))

	It("refuses fixed sources from an unsigned add-on zip", func() {
		_, err := upload(unsigned("1.2.3", fixedSourceEntries()...))
		Expect(err).To(MatchError(ContainSubstring("librarySources requires a verified signed bundle")))
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
	})

	DescribeTable("fixed sources from a repository-signed file", func(revoke bool) {
		const repo = "registry.example/team/sample"
		private, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		raw, err := private.TrustedRootJSON()
		Expect(err).NotTo(HaveOccurred())
		draft := publishers.Draft{Label: "Fixture publisher", TrustedRoot: raw, Issuer: issuer, Identity: signer, Repositories: []string{repo}}
		store := r.manager.PublisherStore()
		review, err := store.Preview(admin.UserID, draft)
		Expect(err).NotTo(HaveOccurred())
		saved, err := store.Save(admin.UserID, publishers.Enrollment{Draft: draft, ReviewToken: review.ReviewToken, ExpectedFingerprint: review.Publisher.Fingerprint})
		Expect(err).NotTo(HaveOccurred())
		r.authority = private // Signs the file, not part of the installer's public trust.
		entries := fixedSourceEntries()
		v := staged(seed{version: "1.2.3", sources: entries, publisherRepo: repo})
		rel, err := r.manager.PreviewRelease(addons.WithFileOwner(ctx, admin.UserID), zipformat.SourceID, addonID, v.FileID)
		Expect(err).NotTo(HaveOccurred())
		Expect(rel.PublisherDecision).NotTo(BeEmpty())
		body, err := json.Marshal(entries)
		Expect(err).NotTo(HaveOccurred())
		Expect(rel.LibrarySources).To(MatchJSON(body))
		approval := addons.HostApproval{Digest: rel.Digest, ReviewedSourceFingerprint: rel.SourceFingerprint, ReviewedSourceID: rel.SignedSourceID, ReviewedSigner: rel.Signer, PublisherDecision: rel.PublisherDecision}
		cmd := addons.LifecycleCommand{OperationID: "without-consent", AddonID: addonID, Action: "install", SourceID: zipformat.SourceID, Version: v.FileID, Approval: &approval}
		seen := 0
		r.manager.SetApplyLibraries(func() error { seen++; return nil })
		_, err = r.manager.Submit(ctx, admin, cmd)
		cause(err, "library_sources_not_approved")
		noLibrary()
		Expect(r.status().Installed).To(BeFalse())
		Expect(seen).To(BeZero())
		cmd.OperationID = "with-consent"
		approval.ApproveLibrarySources = true
		installCtx := ctx
		removed := false
		if revoke {
			installCtx = addons.WithInstallProgress(ctx, func(p addons.InstallProgress) {
				if p.Phase == addons.InstallPhaseCommitting {
					_, err := store.Remove(admin.UserID, saved.Publisher.ID, saved.Revision)
					Expect(err).NotTo(HaveOccurred())
					removed = true
				}
			})
		}
		status, err := r.manager.Submit(installCtx, admin, cmd)
		if revoke {
			Expect(removed).To(BeTrue(), "publisher removal must run before commit")
			Expect(err).To(HaveOccurred())
			Expect(status.FailureCode).To(Equal("publisher_policy_changed"))
			Expect(r.status().Installed).To(BeFalse())
			noLibrary()
			Expect(seen).To(BeZero())
			return
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(r.status().Installed).To(BeTrue())
		Expect(r.status().Generations[0].Receipt.Verification).To(Equal(packages.PublisherVerification))
		Expect(libraries()).To(HaveLen(3))
		for _, entry := range entries {
			src, ok := r.sources.Configured(entry["id"].(string))
			Expect(ok).To(BeTrue())
			Expect(src.URL).To(Equal(entry["url"]))
			Expect(src.Fixed).To(BeTrue())
		}
		Expect(seen).To(Equal(1))
	}, Entry("registers the three reviewed sources only with explicit consent", false), Entry("registers nothing when the publisher is removed before commit", true))

	It("applies all fixed sources only after approval of the signed set", func() {
		entries := fixedSourceEntries()
		seen := 0
		r.manager.SetApplyLibraries(func() error { seen++; return nil })
		file := r.bundleFile(seed{version: "1.2.3", sources: entries})
		seedOwner := newRig()
		seedOwner.authority = r.authority
		seedOwner.trust = r.trust
		seedOwner.restart()
		seedOwner.manager.SetApplyLibraries(func() error { return nil })
		deploy := seedOwner.file(file, "")
		fails := preinstall.Apply(ctx, seedOwner.manager, deploy)
		Expect(fails).To(HaveLen(1))
		Expect(fails[0].Code).To(Equal(preinstall.CodeApproval))
		Expect(seedOwner.sources.Entries()).To(BeEmpty())
		v, err := uploadFile(file)
		Expect(err).NotTo(HaveOccurred())
		noLibrary()
		rel, err := r.manager.PreviewRelease(addons.WithFileOwner(ctx, admin.UserID), zipformat.SourceID, addonID, v.FileID)
		Expect(err).NotTo(HaveOccurred())
		body, err := json.Marshal(entries)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rel.LibrarySources)).To(MatchJSON(string(body)))
		deploy.Addons[0].LibrarySourcesDigest = rel.Digest
		Expect(preinstall.Apply(ctx, seedOwner.manager, deploy)).To(BeEmpty())
		Expect(seedOwner.sources.Entries()).To(HaveLen(3))
		Expect(preinstall.Apply(ctx, seedOwner.manager, deploy)).To(BeEmpty())
		Expect(seedOwner.sources.Entries()).To(HaveLen(3))
		submit := func(id string, approved bool) error {
			_, err := r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: id, AddonID: addonID, Action: "install", SourceID: zipformat.SourceID, Version: v.FileID, Approval: &addons.HostApproval{ApproveLibrarySources: approved, Digest: rel.Digest, ReviewedSourceFingerprint: rel.SourceFingerprint, ReviewedSourceID: rel.SignedSourceID, ReviewedSigner: rel.Signer}})
			return err
		}
		Expect(submit("no", false)).NotTo(Succeed())
		noLibrary()
		Expect(submit("yes", true)).To(Succeed())
		Expect(libraries()).To(HaveLen(3))
		Expect(seen).To(Equal(1))
		Expect(r.status().Installed).To(BeTrue())
		Expect(libraries()[0].FromFile).To(BeFalse())
	})

	It("binds both installations of one file to the caller of the shared signer", func() {
		const caller = "https://code.invalid/fixture/release"
		const pattern = `^builder@example\.invalid$`
		authority := r.authority
		file := r.bundleFile(seed{version: "1.2.3", regex: pattern, repository: caller})
		deployment := r.file(file, "")
		lib := &deployment.Addons[0].Library
		lib.Identity, lib.IdentityRegex, lib.SourceRepository = "", pattern, caller
		// The deployment has its own policy; the signed file cannot change it.
		good := deployment.Addons[0]
		deployment.Addons[0].Bundle = r.bundleFile(seed{version: "1.2.3", regex: pattern, repository: caller + "-other"})
		failures := preinstall.Apply(ctx, r.manager, deployment)
		Expect(failures).To(HaveLen(1))
		Expect(failures[0].Code).To(Equal(preinstall.CodeBundle))
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
		deployment.Addons[0] = good
		Expect(preinstall.Apply(ctx, r.manager, deployment)).To(BeEmpty())
		seeded := r.status().Generations[0].Receipt
		Expect(seeded.Signer).To(Equal(caller))
		Expect(seeded.LibraryIdentity()).NotTo(BeEmpty())

		r = newRig()
		// Both independent owners trust the same disposable CA.
		// Restart the manual owner before uploading the same bytes.
		r.authority = authority
		r.restart()
		useUploads()
		v, err := uploadFile(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Signer).To(Equal(caller))
		noLibrary()
		Expect(approve("install", v)).To(Succeed())
		manual := r.status().Generations[0].Receipt
		Expect(manual.Digest).To(Equal(seeded.Digest))
		Expect(manual.Policy).To(Equal(seeded.Policy))
		Expect(manual.LibraryIdentity()).To(Equal(seeded.LibraryIdentity()))
		Expect(manual.GrantKey()).To(Equal(seeded.GrantKey()))
		Expect(libraries()).To(HaveLen(1))
		Expect(libraries()[0].FileAddons).To(Equal([]string{addonID}))
	})

	It("installs with the receipt of the library and then adds the library", func() {
		v := staged(seed{version: "1.2.3"})
		Expect(approve("install", v)).To(Succeed())
		rc := r.status().Generations[0].Receipt
		Expect(rc.SourceID).To(Equal("fixture"))
		Expect(rc.SourceURL).To(Equal(libraryURL))
		Expect(rc.Verification).To(Equal("sha256+sigstore"))
		Expect(rc.Signer).To(Equal(signer))
		have, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeTrue())
		Expect(have.URL).To(Equal(libraryURL))
		Expect(have.Policy).To(Equal(catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}))
		emptyDir(uploadDir)
		// The next release of the same signer is an ordinary upgrade, and the
		// library is now the host's.
		next := staged(seed{version: "1.3.0"})
		Expect(next.NewLibrary).To(BeFalse())
		r.keepData()
		Expect(approve("upgrade", next)).To(Succeed())
		Expect(r.version()).To(Equal("1.3.0"))
		emptyDir(uploadDir)
		Expect(libraries()).To(HaveLen(1))
	})

	It("adds the library after an upgrade that goes through data recovery", func() {
		Expect(approve("install", staged(seed{version: "1.2.3"}))).To(Succeed())
		r.keepData()
		r.removeFixtureLibrary()
		Expect(approve("upgrade", staged(seed{version: "1.3.0"}))).To(Succeed())
		_, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeTrue())
		emptyDir(uploadDir)
	})

	It("takes no signed file without the approval of the dialog", func() {
		v := staged(seed{version: "1.2.3"})
		_, err := r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: "typed", AddonID: addonID, Action: "install", SourceID: zipformat.SourceID, Version: v.FileID})
		Expect(err).To(MatchError(addons.ErrForbidden))
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
	})

	It("adds no library when the install fails", func() {
		v := staged(seed{version: "1.2.3", required: []string{"events.emit"}})
		Expect(approve("install", v)).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
	})

	It("refuses a signature of another trust root, without naming paths", func() {
		other, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		mine := r.authority
		r.authority = other
		path := r.bundleFile(seed{version: "1.2.3"})
		r.authority = mine
		_, err = uploadFile(path)
		fileRefusal(err, "publisher_unrecognized")
		emptyDir(filepath.Join(r.dir, "owner", "packages"))
		noLibrary()
	})

	// Only a shipped library leaves a record of its removal; one a user added
	// is deleted, and then the host does not know it.
	shipThenRemove := func() {
		GinkgoHelper()
		r.removeLibrary()
		_, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeFalse())
		Expect(r.sources.Removed("fixture")).To(BeTrue())
	}
	ship := func() {
		GinkgoHelper()
		_, err := r.sources.SeedDefaults(catalog.Source{ID: "fixture", Name: "Shipped", URL: libraryURL, Enabled: true,
			Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}})
		Expect(err).NotTo(HaveOccurred())
	}

	It("refuses a file of a library an administrator removed", func() {
		ship()
		shipThenRemove()
		_, err := uploadFile(r.bundleFile(seed{version: "1.2.3"}))
		fileRefusal(err, "library_removed")
	})

	It("refuses at the approval when the library was removed after the upload", func() {
		ship()
		v := staged(seed{version: "1.2.3"})
		rel, err := r.manager.PreviewRelease(addons.WithFileOwner(ctx, admin.UserID), zipformat.SourceID, addonID, v.FileID)
		Expect(err).NotTo(HaveOccurred())
		shipThenRemove()
		_, err = r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: "late", AddonID: addonID, Action: "install",
			SourceID: zipformat.SourceID, Version: v.FileID, Approval: &addons.HostApproval{Digest: rel.Digest}})
		Expect(err).To(HaveOccurred())
		Expect(r.status().Installed).To(BeFalse())
		_, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeFalse())
	})

	Describe("over what is already here", func() {
		BeforeEach(func() {
			Expect(approve("install", staged(seed{version: "1.2.3"}))).To(Succeed())
			// The user removed the library, so only the recorded signer tells.
			r.removeFixtureLibrary()
		})

		It("refuses another signer for an installed add-on", func() {
			cause(approve("upgrade", staged(seed{version: "1.3.0", signer: other})), addons.CauseIdentityChanged)
			Expect(r.version()).To(Equal("1.2.3"))
			noLibrary()
		})

		It("refuses another signer over retained data", func() {
			r.keepData()
			r.command("gone", "uninstall")
			cause(approve("install", staged(seed{version: "1.3.0", signer: other})), addons.CauseIdentityChanged)
			Expect(r.status().Installed).To(BeFalse())
			noLibrary()
		})

		It("refuses another channel", func() {
			cause(approve("upgrade", staged(seed{version: "1.3.0", channel: "beta"})), addons.CauseIdentityChanged)
			noLibrary()
		})

		It("refuses an older data format, installed or retained", func() {
			cause(approve("upgrade", staged(seed{version: "1.3.0", dataMax: 1})), addons.CauseDataFormat)
			r.keepData()
			r.command("gone", "uninstall")
			cause(approve("install", staged(seed{version: "1.3.0", dataMax: 1})), addons.CauseDataFormat)
			noLibrary()
		})
	})

	// The open check of the design: an add-on first installed from an unsigned
	// zip, then from a signed bundle, with its data kept in between.
	It("does not hand the data of an unsigned install to a signed one", func() {
		v, err := upload(unsigned("1.0.0"))
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Signed).To(BeFalse())
		Expect(approve("install", v)).To(Succeed())
		r.keepData()
		r.command("gone", "uninstall")
		next := staged(seed{version: "1.3.0"})
		cause(approve("install", next), addons.CauseIdentityChanged)
		Expect(r.status().Installed).To(BeFalse())
		data := filepath.Join(r.dir, "owner", "data", addonID, "kept")
		Expect(os.ReadFile(data)).To(Equal([]byte("data")))
		noLibrary()
		// Without the data there is nothing to protect.
		Expect(os.RemoveAll(filepath.Dir(data))).To(Succeed())
		Expect(approve("install", staged(seed{version: "1.3.0"}))).To(Succeed())
	})

	It("refuses a signed file over an installed unsigned add-on", func() {
		v, err := upload(unsigned("1.0.0"))
		Expect(err).NotTo(HaveOccurred())
		Expect(approve("install", v)).To(Succeed())
		cause(approve("upgrade", staged(seed{version: "1.3.0"})), addons.CauseIdentityChanged)
		noLibrary()
	})

	Describe("of a required add-on", func() {
		BeforeEach(func() {
			r.deployment = r.file(r.bundleFile(seed{version: "1.2.3"}), "")
			r.deployment.Addons[0].Required = true
			r.restart()
			useUploads()
			Expect(preinstall.Apply(ctx, r.manager, r.deployment)).To(BeEmpty())
		})

		It("refuses a signed file of another signer and an unsigned one", func() {
			r.removeFixtureLibrary()
			cause(approve("upgrade", staged(seed{version: "1.3.0", signer: other})), addons.CauseRequiredByDeployment)
			v, err := upload(unsigned("1.4.0"))
			Expect(err).NotTo(HaveOccurred())
			cause(approve("upgrade", v), addons.CauseRequiredByDeployment)
			Expect(r.version()).To(Equal("1.2.3"))
			noLibrary()
		})

		It("takes the next release of the required identity", func() {
			Expect(approve("upgrade", staged(seed{version: "1.3.0"}))).To(Succeed())
			Expect(r.version()).To(Equal("1.3.0"))
		})
	})

	Describe("with a library address that is taken", func() {
		address := func(url string) {
			GinkgoHelper()
			Expect(r.sources.Save(ctx, admin, catalog.Source{ID: "theirs", Name: "Theirs", URL: url, Enabled: true})).To(Succeed())
		}

		It("refuses the same address under a new ID at upload", func() {
			address(libraryURL)
			_, err := uploadFile(r.bundleFile(seed{version: "1.2.3"}))
			fileRefusal(err, "library_url_in_use")
			Expect(libraries()).To(HaveLen(1))
			emptyDir(uploadDir)
		})

		It("sees through another spelling of it", func() {
			address(libraryURL)
			_, err := uploadFile(r.bundleFile(seed{version: "1.2.3", library: "fixture", url: "oci://REGISTRY.example:443/lib"}))
			fileRefusal(err, "library_url_in_use")
		})

		It("refuses the address of a removed library", func() {
			ship()
			have := libraries()[0]
			shipThenRemove()
			_, err := uploadFile(r.bundleFile(seed{version: "1.2.3", library: "newname", url: have.URL}))
			fileRefusal(err, "library_url_in_use")
		})

		It("refuses at the approval when the address was taken after the upload", func() {
			v := staged(seed{version: "1.2.3"})
			rel, err := r.manager.PreviewRelease(addons.WithFileOwner(ctx, admin.UserID), zipformat.SourceID, addonID, v.FileID)
			Expect(err).NotTo(HaveOccurred())
			address(libraryURL)
			_, err = r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: "taken", AddonID: addonID, Action: "install",
				SourceID: zipformat.SourceID, Version: v.FileID, Approval: &addons.HostApproval{Digest: rel.Digest}})
			Expect(err).To(HaveOccurred())
			Expect(r.status().Installed).To(BeFalse())
			Expect(libraries()).To(HaveLen(1))
		})
	})

	It("limits the library a file adds to its add-on", func() {
		Expect(approve("install", staged(seed{version: "1.2.3"}))).To(Succeed())
		have, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeTrue())
		Expect(have.FromFile).To(BeTrue())
		Expect(have.FileAddons).To(Equal([]string{addonID}))
	})

	It("lets an administrator add the library of a file again by hand", func() {
		Expect(approve("install", staged(seed{version: "1.2.3"}))).To(Succeed())
		have, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeTrue())
		byHand := catalog.Source{ID: have.ID, Name: have.Name, URL: have.URL, Enabled: true, Policy: have.Policy}
		other := byHand
		other.ID = "byhand"
		_, err := r.manager.SaveSource(ctx, admin, other)
		Expect(err).NotTo(HaveOccurred())
		gone := byHand
		gone.Removed = true
		_, err = r.manager.SaveSource(ctx, admin, gone)
		Expect(err).NotTo(HaveOccurred())
		_, err = r.manager.SaveSource(ctx, admin, byHand)
		Expect(err).NotTo(HaveOccurred())
		have, ok = r.sources.Configured("fixture")
		Expect(ok).To(BeTrue())
		Expect(have.FromFile).To(BeFalse())
		Expect(approve("upgrade", staged(seed{version: "1.3.0"}))).To(Succeed())
	})

	It("does not limit the library a deployment adds", func() {
		Expect(preinstall.Apply(ctx, r.manager, r.file(r.bundleFile(seed{version: "1.2.3"}), ""))).To(BeEmpty())
		have, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeTrue())
		Expect(have.FromFile).To(BeFalse())
	})

	DescribeTable("compares the whole signer policy with the installed one",
		func(change func(*seed), retained bool) {
			base := func(version string) seed {
				return seed{version: version, regex: "^builder@example\\.invalid$", repository: "https://code.invalid/o/r"}
			}
			Expect(approve("install", staged(base("1.2.3")))).To(Succeed())
			r.removeFixtureLibrary()
			next := base("1.3.0")
			change(&next)
			action := "upgrade"
			if retained {
				r.keepData()
				r.command("gone", "uninstall")
				action = "install"
			}
			cause(approve(action, staged(next)), addons.CauseIdentityChanged)
			noLibrary()
		},
		Entry("a broader pattern, installed", func(s *seed) { s.regex = "^.*@example\\.invalid$" }, false),
		Entry("a broader pattern, retained data", func(s *seed) { s.regex = "^.*@example\\.invalid$" }, true),
		Entry("another issuer, installed", func(s *seed) { s.issuer = "https://elsewhere.invalid" }, false),
		Entry("another issuer, retained data", func(s *seed) { s.issuer = "https://elsewhere.invalid" }, true),
	)

	It("takes the same policy from a library that was removed", func() {
		Expect(approve("install", staged(seed{version: "1.2.3"}))).To(Succeed())
		r.removeFixtureLibrary()
		Expect(approve("upgrade", staged(seed{version: "1.3.0"}))).To(Succeed())
	})

	It("holds an approval to the library and signer that were reviewed", func() {
		v := staged(seed{version: "1.2.3"})
		rel, err := r.manager.PreviewRelease(addons.WithFileOwner(ctx, admin.UserID), zipformat.SourceID, addonID, v.FileID)
		Expect(err).NotTo(HaveOccurred())
		Expect(rel.SignedSourceID).To(Equal("fixture"))
		submit := func(op string, ap addons.HostApproval) error {
			_, err := r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: op, AddonID: addonID, Action: "install",
				SourceID: zipformat.SourceID, Version: v.FileID, Approval: &ap})
			return err
		}
		reviewed := addons.HostApproval{Digest: rel.Digest, ReviewedSourceID: rel.SignedSourceID, ReviewedSourceFingerprint: rel.SourceFingerprint, ReviewedSigner: rel.Signer}
		for i, change := range []func(*addons.HostApproval){
			func(a *addons.HostApproval) { a.ReviewedSigner = other },
			func(a *addons.HostApproval) { a.ReviewedSourceID = "elsewhere" },
			func(a *addons.HostApproval) { a.ReviewedSourceFingerprint = "0" },
		} {
			ap := reviewed
			change(&ap)
			var stale *addons.ApprovalStaleError
			Expect(errors.As(submit("stale"+string(rune('a'+i)), ap), &stale)).To(BeTrue())
			Expect(r.status().Installed).To(BeFalse())
			noLibrary()
		}
		Expect(submit("fresh", reviewed)).To(Succeed())
	})

	It("refuses a known library with another address at upload", func() {
		Expect(r.sources.Save(ctx, admin, catalog.Source{ID: "fixture", Name: "Mine", URL: "oci://registry.example/elsewhere:latest", Enabled: true,
			Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}})).To(Succeed())
		_, err := uploadFile(r.bundleFile(seed{version: "1.2.3"}))
		fileRefusal(err, "bundle_refused")
		emptyDir(uploadDir)
	})

	It("answers bad_bundle, not unsigned, for a bundle that lost its signature", func() {
		data, err := os.ReadFile(r.bundleFile(seed{version: "1.2.3"}))
		Expect(err).NotTo(HaveOccurred())
		in, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		Expect(err).NotTo(HaveOccurred())
		var out bytes.Buffer
		zw := zip.NewWriter(&out)
		for _, f := range in.File {
			if f.Name != bundle.SignatureName {
				Expect(zw.Copy(f)).To(Succeed())
			}
		}
		Expect(zw.Close()).To(Succeed())
		Expect(out.Len()).To(BeNumerically("<", len(data)))
		_, err = upload(out.Bytes())
		fileRefusal(err, "bad_bundle")
		noLibrary()
		emptyDir(uploadDir)
	})

	It("leaves a library the host has as it is", func() {
		mine := catalog.Source{ID: "fixture", Name: strings.ToUpper("mine"), URL: libraryURL, Enabled: true, Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}}
		Expect(r.sources.Save(ctx, admin, mine)).To(Succeed())
		v := staged(seed{version: "1.2.3"})
		Expect(v.NewLibrary).To(BeFalse())
		Expect(approve("install", v)).To(Succeed())
		have, _ := r.sources.Configured("fixture")
		Expect(have.Name).To(Equal("MINE"))
	})
})

// removeFixtureLibrary deletes a library the user owns, which leaves no
// tombstone, unlike removeLibrary on an ID the store does not hold.
func (r *rig) removeFixtureLibrary() {
	GinkgoHelper()
	Expect(r.sources.RemoveSource("fixture")).To(Succeed())
}

var _ = Describe("review-only signing authority", func() {
	session := contract.Actor{UserID: "admin", CredentialID: "session:one", Mode: "named-user"}
	var r *rig
	var v addons.ManualFileReview
	var grants *grantStore
	BeforeEach(func() {
		r = newRig()
		grants = &grantStore{}
		r.manager.SetGrantStore(grants)
		r.manager.SetUploads(&uploads.Store{Root: filepath.Join(r.dir, "uploads")})
		path := r.bundleFile(seed{version: "1.2.3", required: []string{"events.emit"}})
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		r.installer.SignatureTrust, err = signing.New()
		Expect(err).NotTo(HaveOccurred())
		// The live check exercises the default public TUF trust with no owner flags.
		// Offline CI uses an unrelated fixture as ordinary host trust.
		if os.Getenv("LOCALAI_COSIGN_LIVE") == "1" {
			r.installer.SignatureTrust = nil
		}
		upload := func() string {
			id, _, err := r.manager.FileBegin(ctx, session, "fixture.zip")
			Expect(err).NotTo(HaveOccurred())
			Expect(r.manager.FileChunk(ctx, session, id, 0, data)).To(Succeed())
			return id
		}
		_, err = r.manager.FileFinish(ctx, session, upload())
		Expect(err).To(HaveOccurred())
		view, err := r.manager.FileFinishInteractive(ctx, session, upload())
		Expect(err).NotTo(HaveOccurred())
		Expect(view.ManualReview).NotTo(BeNil())
		v = *view.ManualReview
		Expect(v.Reason).To(Equal(packages.UnknownAuthority))
		Expect(v.Digest).To(Equal(fmt.Sprintf("sha256:%x", sha256.Sum256(data))))
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		Expect(grants.staged).To(BeEmpty())
	})
	confirm := func() error {
		_, err := r.manager.CommitManualFile(ctx, session, v.Handle, addons.ManualFileConsent{Digest: v.Digest, ConfirmInstall: true, Operations: []string{"events.emit"}})
		return err
	}
	It("records the diagnosed reason without granting signer or library privileges", func() {
		Expect(confirm()).To(Succeed())
		rc := r.status().Generations[0].Receipt
		Expect(rc.ManualApproval.Reason).To(Equal(v.Reason))
		Expect(rc.ManualApproval.Operations).To(Equal([]string{"events.emit"}))
		Expect(rc.Verification).To(Equal(packages.ManualVerification))
		Expect(rc.Signer).To(BeEmpty())
		Expect(rc.LibraryIdentity()).To(BeEmpty())
		Expect(r.sources.Entries()).To(BeEmpty())
	})
	It("refuses an unfamiliar file once its source has a signer pin", func() {
		src := catalog.Source{ID: "fixture", Name: "Fixture", URL: libraryURL, Enabled: true, Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: "another@example.invalid"}}
		Expect(r.sources.Save(ctx, admin, src)).To(Succeed())
		data, err := os.ReadFile(r.bundleFile(seed{version: "1.2.3"}))
		Expect(err).NotTo(HaveOccurred())
		_, err = r.manager.ReviewManualFile(ctx, session, "fixture.zip", bytes.NewReader(data))
		Expect(err).To(HaveOccurred())
		Expect(confirm()).NotTo(Succeed())
		Expect(grants.staged).To(BeEmpty())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("rejects a changed payload even before an unfamiliar file is reviewed", func() {
		path := r.bundleFile(seed{version: "1.2.3"})
		zr, err := zip.OpenReader(path)
		Expect(err).NotTo(HaveOccurred())
		defer zr.Close()
		var out bytes.Buffer
		w := zip.NewWriter(&out)
		changed := false
		for _, f := range zr.File {
			if !changed && strings.HasPrefix(f.Name, "blobs/sha256/") {
				changed = true
				dst, err := w.Create(f.Name)
				Expect(err).NotTo(HaveOccurred())
				_, err = dst.Write([]byte("different payload"))
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(w.Copy(f)).To(Succeed())
			}
		}
		Expect(changed).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		_, err = r.manager.ReviewManualFile(ctx, session, "fixture.zip", bytes.NewReader(out.Bytes()))
		Expect(err).To(HaveOccurred())
		Expect(grants.staged).To(BeEmpty())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("obeys strict opt-out", func() {
		r.manager.RequireVerifiedFiles()
		Expect(confirm()).NotTo(Succeed())
		Expect(grants.staged).To(BeEmpty())
		Expect(r.status().Installed).To(BeFalse())
	})
})

var _ = Describe("manual file approval", func() {
	var r *rig
	var v addons.ManualFileReview
	var reviewBytes []byte
	var session = contract.Actor{UserID: "admin", CredentialID: "session:one", Mode: "named-user"}
	BeforeEach(func() {
		r = newRig()
		r.manager.SetUploads(&uploads.Store{Root: filepath.Join(r.dir, "uploads")})
		r.manager.SetGrantStore(&grantStore{})
		path := r.bundleFile(seed{version: "1.2.3", required: []string{"events.emit"}})
		reviewBytes = withoutTransparency(path)
		id, _, e := r.manager.FileBegin(ctx, session, "fixture.zip")
		Expect(e).NotTo(HaveOccurred())
		Expect(r.manager.FileChunk(ctx, session, id, 0, reviewBytes)).To(Succeed())
		view, e := r.manager.FileFinishInteractive(ctx, session, id)
		Expect(e).NotTo(HaveOccurred())
		Expect(view.ManualReview).NotTo(BeNil())
		v = *view.ManualReview
		Expect(e).NotTo(HaveOccurred())
		Expect(v.Digest).To(Equal(fmt.Sprintf("sha256:%x", sha256.Sum256(reviewBytes))))
		Expect(v.Required).To(Equal([]string{"events.emit"}))
		Expect(r.status().Installed).To(BeFalse())
	})
	confirm := func(a contract.Actor, ops []string) error {
		_, e := r.manager.CommitManualFile(ctx, a, v.Handle, addons.ManualFileConsent{Digest: v.Digest, ConfirmInstall: true, Operations: ops})
		return e
	}
	It("binds acknowledgement to the session and grants only on a separate commit", func() {
		other := session
		other.CredentialID = "session:two"
		Expect(r.manager.AllowManualFile(ctx, other, v.Handle, v.Digest)).NotTo(Succeed())
		Expect(confirm(session, []string{"events.emit"})).NotTo(Succeed())
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		Expect(r.status().Installed).To(BeFalse())
		Expect(confirm(other, []string{"events.emit"})).NotTo(Succeed())
		Expect(confirm(session, []string{"events.emit"})).To(Succeed())
		rc := r.status().Generations[0].Receipt
		Expect(rc.ManualApproval.By).To(Equal("admin"))
		Expect(rc.ManualApproval.Operations).To(Equal([]string{"events.emit"}))
		Expect(rc.Digest).To(Equal(v.Digest))
		Expect(r.sources.Entries()).To(BeEmpty())
		Expect(confirm(session, []string{"events.emit"})).To(Succeed())
		Expect(r.status().Generations).To(HaveLen(1))
		out, e := r.manager.ManualFileStatus(ctx, session, v.Handle)
		Expect(e).NotTo(HaveOccurred())
		Expect(out.State).To(Equal("installed"))
		raw, e := os.ReadFile(filepath.Join(r.dir, "owner", "journal.json"))
		Expect(e).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring(session.CredentialID))
		Expect(string(raw)).NotTo(ContainSubstring(v.Handle))
		var journal struct {
			Operations map[string]struct {
				ManualApproval *packages.ManualApproval `json:"manualApproval"`
			}
		}
		Expect(json.Unmarshal(raw, &journal)).To(Succeed())
		Expect(journal.Operations).To(HaveLen(1))
		for _, op := range journal.Operations {
			Expect(op.ManualApproval).To(Equal(rc.ManualApproval))
		}

	})
	It("rejects changed zip bytes before touching grants", func() {
		files, e := filepath.Glob(filepath.Join(r.dir, "uploads", "*.zip"))
		Expect(e).NotTo(HaveOccurred())
		Expect(files).To(HaveLen(1))
		f, e := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0)
		Expect(e).NotTo(HaveOccurred())
		_, e = f.Write([]byte("new zip trailer"))
		Expect(e).NotTo(HaveOccurred())
		Expect(f.Close()).To(Succeed())
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		Expect(confirm(session, []string{"events.emit"})).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("serializes concurrent confirmations", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- confirm(session, []string{"events.emit"}) }()
		}
		x, y := <-results, <-results
		Expect(x).NotTo(HaveOccurred())
		Expect(y).NotTo(HaveOccurred())
		Expect(r.status().Generations).To(HaveLen(1))
	})
	It("returns the winning outcome when cancel races commit", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		start := make(chan struct{})
		results := make(chan error, 2)
		go func() { <-start; results <- confirm(session, []string{"events.emit"}) }()
		go func() { <-start; results <- r.manager.CancelManualFile(ctx, session, v.Handle) }()
		close(start)
		Expect(<-results).NotTo(HaveOccurred())
		Expect(<-results).NotTo(HaveOccurred())
		v, e := r.manager.ManualFileStatus(ctx, session, v.Handle)
		Expect(e).NotTo(HaveOccurred())
		switch v.State {
		case "installed":
			Expect(r.status().Generations).To(HaveLen(1))
		case "cancelled":
			Expect(r.status().Installed).To(BeFalse())
		default:
			Fail("unexpected outcome: " + v.State)
		}
	})
	It("rejects a revoked administrator session", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		r.revoked = session.CredentialID
		Expect(confirm(session, []string{"events.emit"})).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("invalidates an acknowledged review when a source becomes configured", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		src := catalog.Source{ID: "fixture", Name: "Fixture", URL: libraryURL, Enabled: true, Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}}
		Expect(r.sources.Save(ctx, admin, src)).To(Succeed())
		Expect(confirm(session, []string{"events.emit"})).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("refuses an indeterminate retained-data directory", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		p := filepath.Join(r.dir, "owner", "data", addonID)
		Expect(os.MkdirAll(filepath.Dir(p), 0700)).To(Succeed())
		Expect(os.WriteFile(p, []byte("not a directory"), 0600)).To(Succeed())
		Expect(confirm(session, []string{"events.emit"})).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("recovers only a read-only outcome after owner restart", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		Expect(confirm(session, []string{"events.emit"})).To(Succeed())
		r.restart()
		out, e := r.manager.ManualFileStatus(ctx, session, v.Handle)
		Expect(e).NotTo(HaveOccurred())
		Expect(out.State).To(Equal("installed"))
		other := session
		other.CredentialID = "session:two"
		_, e = r.manager.ManualFileStatus(ctx, other, v.Handle)
		Expect(e).To(HaveOccurred())
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).NotTo(Succeed())
		Expect(r.status().Generations).To(HaveLen(1))
	})
	It("does not recover pending approval after restart", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		r.restart()
		Expect(confirm(session, []string{"events.emit"})).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("keeps cancellation readable after restart", func() {
		Expect(r.manager.CancelManualFile(ctx, session, v.Handle)).To(Succeed())
		r.restart()
		out, e := r.manager.ManualFileStatus(ctx, session, v.Handle)
		Expect(e).NotTo(HaveOccurred())
		Expect(out.State).To(Equal("cancelled"))
	})
	It("binds every unfinished upload call to its initiating credential", func() {
		other := session
		other.CredentialID = "session:two"
		id, _, e := r.manager.FileBegin(ctx, session, "fixture.zip")
		Expect(e).NotTo(HaveOccurred())
		Expect(r.manager.FileChunk(ctx, other, id, 0, []byte("x"))).NotTo(Succeed())
		r.manager.FileAbort(ctx, other, id)
		Expect(r.manager.FileChunk(ctx, session, id, 0, []byte("x"))).To(Succeed())
		_, e = r.manager.FileFinishInteractive(ctx, other, id)
		Expect(e).To(MatchError(uploads.ErrNotFound))
		r.manager.FileAbort(ctx, session, id)
	})
	It("only reports strict denial for an otherwise eligible upload", func() {
		r.manager.RequireVerifiedFiles()
		finish := func(data []byte) string {
			id, _, e := r.manager.FileBegin(ctx, session, "fixture.zip")
			Expect(e).NotTo(HaveOccurred())
			Expect(r.manager.FileChunk(ctx, session, id, 0, data)).To(Succeed())
			_, e = r.manager.FileFinishInteractive(ctx, session, id)
			var fe *packages.FileError
			Expect(errors.As(e, &fe)).To(BeTrue())
			return fe.Code
		}
		Expect(finish(reviewBytes)).To(Equal("verified_publisher_required"))
		zr, e := zip.NewReader(bytes.NewReader(reviewBytes), int64(len(reviewBytes)))
		Expect(e).NotTo(HaveOccurred())
		var bad bytes.Buffer
		w := zip.NewWriter(&bad)
		for _, f := range zr.File {
			if f.Name != bundle.SignatureName {
				Expect(w.Copy(f)).To(Succeed())
				continue
			}
			dst, e := w.Create(f.Name)
			Expect(e).NotTo(HaveOccurred())
			_, e = dst.Write([]byte("{}"))
			Expect(e).NotTo(HaveOccurred())
		}
		Expect(w.Close()).To(Succeed())
		Expect(finish(bad.Bytes())).To(Equal("publisher_invalid_evidence"))
	})
	It("rejects commit after strict policy changes", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		r.manager.RequireVerifiedFiles()
		Expect(confirm(session, []string{"events.emit"})).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("cannot grant a declined mandatory operation", func() {
		Expect(r.manager.AllowManualFile(ctx, session, v.Handle, v.Digest)).To(Succeed())
		Expect(confirm(session, []string{})).NotTo(Succeed())
		Expect(r.status().Installed).To(BeFalse())
	})
	It("cannot install after cancellation", func() {
		Expect(r.manager.CancelManualFile(ctx, session, v.Handle)).To(Succeed())
		st, e := r.manager.CommitManualFile(ctx, session, v.Handle, addons.ManualFileConsent{Digest: v.Digest, ConfirmInstall: true, Operations: []string{"events.emit"}})
		Expect(e).NotTo(HaveOccurred())
		Expect(st.Phase).To(Equal("cancelled"))
		Expect(r.status().Installed).To(BeFalse())
	})
})
