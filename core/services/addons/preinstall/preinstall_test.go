// SPDX-License-Identifier: MIT
package preinstall_test

import (
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/preinstall"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("preinstall", func() {
	var r *rig
	BeforeEach(func() { r = newRig() })

	apply := func(path, who string) []preinstall.Failure {
		GinkgoHelper()
		return preinstall.Apply(ctx, r.manager, r.file(path, who))
	}
	install := func(s seed) {
		GinkgoHelper()
		Expect(apply(r.bundleFile(s), s.signer)).To(BeEmpty())
	}
	failed := func(f []preinstall.Failure, code string) {
		GinkgoHelper()
		Expect(f).To(HaveLen(1))
		Expect(f[0].AddonID).To(Equal(addonID))
		Expect(f[0].Code).To(Equal(code))
		Expect(f[0].Reason).NotTo(BeEmpty())
		// The reason is for the API: no path or address of the deployment.
		Expect(f[0].Reason).NotTo(ContainSubstring(r.dir))
		Expect(f[0].Reason).NotTo(ContainSubstring("registry.example"))
	}
	noLibrary := func() {
		GinkgoHelper()
		_, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeFalse())
	}
	leftovers := func() []string {
		GinkgoHelper()
		found, err := filepath.Glob(filepath.Join(r.dir, "owner", "packages", "stage-*"))
		Expect(err).NotTo(HaveOccurred())
		return found
	}

	It("never substitutes enrolled trust for deployment trust on install or upgrade", func() {
		const repo = "registry.example/team/sample"
		deployment := r.authority
		private, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		raw, err := private.TrustedRootJSON()
		Expect(err).NotTo(HaveOccurred())
		draft := publishers.Draft{Label: "different authority", TrustedRoot: raw, Issuer: issuer, Identity: signer, Repositories: []string{repo}}
		store := r.manager.PublisherStore()
		review, err := store.Preview("admin", draft)
		Expect(err).NotTo(HaveOccurred())
		_, err = store.Save("admin", publishers.Enrollment{Draft: draft, ReviewToken: review.ReviewToken, ExpectedFingerprint: review.Publisher.Fingerprint})
		Expect(err).NotTo(HaveOccurred())
		r.authority = private
		foreign := r.bundleFile(seed{version: "2.0.0", publisherRepo: repo})
		r.authority = deployment
		// Same pins and a valid signed repo proof: ordinary interactive staging works.
		stage, err := r.installer.StageSigned(ctx, foreign, nil, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(stage.Receipt().Publisher).NotTo(BeNil())
		Expect(r.installer.Discard(stage)).To(Succeed())
		failed(apply(foreign, signer), preinstall.CodeBundle)
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
		install(seed{version: "1.0.0"})
		r.restart()
		failed(apply(foreign, signer), preinstall.CodeBundle)
		Expect(r.version()).To(Equal("1.0.0"))
		Expect(leftovers()).To(BeEmpty())
	})
	It("adds the library, installs and enables a missing add-on", func() {
		install(seed{version: "1.2.3"})
		s := r.status()
		Expect(s.Installed).To(BeTrue())
		Expect(s.DesiredEnabled).To(BeTrue())
		receipt := s.Generations[0].Receipt
		Expect(receipt.SourceID).To(Equal("fixture"))
		Expect(receipt.Verification).To(Equal("sha256+sigstore"))
		src, ok := r.sources.Configured("fixture")
		Expect(ok).To(BeTrue())
		Expect(src.URL).To(Equal(libraryURL))
		Expect(src.Enabled).To(BeTrue())
		Expect(src.Policy).To(Equal(catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}))
		Expect(leftovers()).To(BeEmpty())
	})

	It("does nothing on a second start", func() {
		path := r.bundleFile(seed{version: "1.2.3"})
		Expect(apply(path, "")).To(BeEmpty())
		before := r.status()
		r.restart()
		Expect(apply(path, "")).To(BeEmpty())
		Expect(r.status().Generation).To(Equal(before.Generation))
		Expect(r.status().Generations).To(HaveLen(1))
		Expect(leftovers()).To(BeEmpty())
	})

	It("leaves a disabled add-on of the same version disabled", func() {
		path := r.bundleFile(seed{version: "1.2.3"})
		Expect(apply(path, "")).To(BeEmpty())
		r.command("off", "disable")
		Expect(apply(path, "")).To(BeEmpty())
		Expect(r.status().DesiredEnabled).To(BeFalse())
	})

	It("never downgrades, on repeated starts too", func() {
		old := r.bundleFile(seed{version: "1.0.0", dataMax: 1})
		install(seed{version: "2.0.0"})
		r.keepData()
		for range 3 {
			r.restart()
			Expect(apply(old, "")).To(BeEmpty())
			Expect(r.version()).To(Equal("2.0.0"))
			Expect(r.status().Generations).To(HaveLen(1))
		}
	})

	It("upgrades an older installed version", func() {
		install(seed{version: "1.2.3"})
		r.restart()
		install(seed{version: "1.3.0"})
		Expect(r.version()).To(Equal("1.3.0"))
		Expect(r.status().DesiredEnabled).To(BeTrue())
	})

	It("upgrades an add-on with data through recovery, with a backup", func() {
		install(seed{version: "1.2.3"})
		r.keepData()
		install(seed{version: "1.3.0"})
		Expect(r.version()).To(Equal("1.3.0"))
		backups, err := filepath.Glob(filepath.Join(r.dir, "owner", "backups", addonID, "*"))
		Expect(err).NotTo(HaveOccurred())
		Expect(backups).NotTo(BeEmpty())
	})

	It("reports a truncated bundle once and installs nothing", func() {
		path := r.bundleFile(seed{version: "1.2.3"})
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(path, data[:len(data)/2], 0o600)).To(Succeed())
		failed(apply(path, ""), preinstall.CodeBundle)
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
		Expect(leftovers()).To(BeEmpty())
	})

	It("reports a missing bundle and a missing trust root", func() {
		failed(apply(filepath.Join(r.dir, "none.zip"), ""), preinstall.CodeBundle)
		p := r.file(r.bundleFile(seed{version: "1.2.3"}), "")
		p.TrustedRoot = filepath.Join(r.dir, "none.json")
		failed(preinstall.Apply(ctx, r.manager, p), preinstall.CodeTrust)
		Expect(r.status().Installed).To(BeFalse())
	})

	It("holds the bundle to the signer of the file, not to its own", func() {
		failed(apply(r.bundleFile(seed{version: "1.2.3", signer: other}), signer), preinstall.CodeBundle)
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
	})

	It("refuses a bundle of another library, address, channel or add-on", func() {
		for _, s := range []seed{
			{version: "1.2.3", library: "elsewhere", url: libraryURL},
			{version: "1.2.3", library: "fixture", url: "oci://registry.example/else:latest"},
			{version: "1.2.3", channel: "beta"},
		} {
			failed(apply(r.bundleFile(s), ""), preinstall.CodeMismatch)
		}
		p := r.file(r.bundleFile(seed{version: "1.2.3"}), "")
		p.Addons[0].ID = "fixture-two"
		f := preinstall.Apply(ctx, r.manager, p)
		Expect(f).To(HaveLen(1))
		Expect(f[0].Code).To(Equal(preinstall.CodeMismatch))
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
	})

	DescribeTable("refuses a host library with the same ID and",
		func(change func(*catalog.Source)) {
			src := catalog.Source{ID: "fixture", Name: "Mine", URL: libraryURL, Enabled: true, Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}}
			change(&src)
			Expect(r.sources.Save(ctx, admin, src)).To(Succeed())
			failed(apply(r.bundleFile(seed{version: "1.2.3"}), ""), preinstall.CodeLibrary)
			Expect(r.status().Installed).To(BeFalse())
			have, _ := r.sources.Configured("fixture")
			Expect(have.Name).To(Equal("Mine"))
		},
		Entry("another URL", func(s *catalog.Source) { s.URL = "oci://registry.example/else:latest" }),
		Entry("another signer", func(s *catalog.Source) { s.Policy.Identity = other }),
		Entry("no signature requirement", func(s *catalog.Source) {
			s.URL, s.Policy = "https://registry.example/index.yaml", catalog.VerificationPolicy{}
		}),
	)

	It("installs with the grants of the host policy only", func() {
		r.grants[addonID] = []string{"events."}
		r.restart()
		install(seed{version: "1.2.3", required: []string{"events.emit"}})
		Expect(r.status().Installed).To(BeTrue())
	})

	It("fails an entry whose required operation the host policy does not grant", func() {
		f := apply(r.bundleFile(seed{version: "1.2.3", required: []string{"events.emit"}}), "")
		failed(f, preinstall.CodeApproval)
		Expect(f[0].Reason).To(ContainSubstring("events.emit"))
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
		Expect(leftovers()).To(BeEmpty())
	})

	It("keeps the installed version when an upgrade needs an ungranted operation", func() {
		install(seed{version: "1.2.3"})
		failed(apply(r.bundleFile(seed{version: "1.3.0", required: []string{"events.emit"}}), ""), preinstall.CodeApproval)
		Expect(r.version()).To(Equal("1.2.3"))
	})

	It("refuses an upgrade by another signer, again at the next start", func() {
		install(seed{version: "1.2.3"})
		r.removeLibrary()
		path := r.bundleFile(seed{version: "1.3.0", signer: other})
		for range 2 {
			failed(apply(path, other), preinstall.CodeIdentity)
			Expect(r.version()).To(Equal("1.2.3"))
			Expect(r.status().Generations).To(HaveLen(1))
			// Adding the library would let the next start pass the check.
			noLibrary()
			r.restart()
		}
	})

	It("refuses a reinstall over retained data by another signer", func() {
		install(seed{version: "1.2.3"})
		r.keepData()
		r.command("gone", "uninstall")
		r.removeLibrary()
		failed(apply(r.bundleFile(seed{version: "1.3.0", signer: other}), other), preinstall.CodeIdentity)
		Expect(r.status().Installed).To(BeFalse())
		noLibrary()
	})

	It("does not add the library of another signer when there is nothing to install", func() {
		install(seed{version: "2.0.0"})
		r.removeLibrary()
		Expect(apply(r.bundleFile(seed{version: "1.0.0", signer: other}), other)).To(BeEmpty())
		noLibrary()
	})

	It("refuses an upgrade with an incompatible identity", func() {
		install(seed{version: "1.2.3"})
		p := r.file(r.bundleFile(seed{version: "1.3.0", channel: "beta"}), "")
		p.Addons[0].Library.Channel = "beta"
		failed(preinstall.Apply(ctx, r.manager, p), preinstall.CodeIdentity)
		Expect(r.version()).To(Equal("1.2.3"))
	})

	It("refuses an upgrade that goes back to an older data format", func() {
		install(seed{version: "1.2.3"})
		r.keepData()
		failed(apply(r.bundleFile(seed{version: "1.3.0", dataMax: 1}), ""), preinstall.CodeData)
		Expect(r.version()).To(Equal("1.2.3"))
	})

	It("goes on with the other entries after one fails", func() {
		p := r.file(r.bundleFile(seed{version: "1.2.3"}), "")
		broken := p.Addons[0]
		broken.ID, broken.Bundle = "fixture-two", filepath.Join(r.dir, "none.zip")
		p.Addons = append([]config.AddonPreinstallEntry{broken}, p.Addons...)
		f := preinstall.Apply(ctx, r.manager, p)
		Expect(f).To(HaveLen(1))
		Expect(f[0].AddonID).To(Equal("fixture-two"))
		Expect(r.status().Installed).To(BeTrue())
	})

	It("installs missing add-ons at once and upgrades only when told to", func() {
		install(seed{version: "1.2.3"})
		run := preinstall.Start(ctx, r.manager, r.file(r.bundleFile(seed{version: "1.3.0"}), ""))
		Expect(r.version()).To(Equal("1.2.3"))
		Expect(run.Finish(ctx)).To(BeEmpty())
		Expect(r.version()).To(Equal("1.3.0"))
	})

	Describe("grants of a seed", func() {
		var store *grantStore
		BeforeEach(func() { store = &grantStore{} })
		start := func() {
			GinkgoHelper()
			r.store = store
			r.restart()
		}

		It("takes nothing from a blanket approval", func() {
			start()
			failed(apply(r.bundleFile(seed{version: "1.2.3", required: []string{"events.emit"}}), ""), preinstall.CodeApproval)
			Expect(r.status().Installed).To(BeFalse())
			Expect(store.staged).To(BeEmpty())
		})

		It("keeps a deny rule over the host policy and the blanket", func() {
			r.grants[addonID], r.deny = []string{"events."}, []string{"events.emit"}
			start()
			f := apply(r.bundleFile(seed{version: "1.2.3", required: []string{"events.emit"}}), "")
			failed(f, preinstall.CodeApproval)
			Expect(f[0].Reason).To(ContainSubstring("blocks"))
			Expect(store.staged).To(BeEmpty())
		})

		It("installs with the host policy under the UI-grant lock, and nothing else", func() {
			r.locked = true
			start()
			path := r.bundleFile(seed{version: "1.2.3", required: []string{"events.emit"}})
			failed(apply(path, ""), preinstall.CodeApproval)
			r.grants[addonID] = []string{"events."}
			r.restart()
			Expect(apply(path, "")).To(BeEmpty())
			Expect(store.staged).To(BeEmpty())
		})

		DescribeTable("stages no first-install default of an official add-on",
			func(locked bool) {
				// The shipped defaults apply to this ID from the official library only.
				const id = "sandbox"
				policy := catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}
				Expect(r.sources.Save(ctx, admin, catalog.Source{ID: catalog.OfficialLibraryID, Name: "Official", URL: catalog.OfficialLibraryURL, Enabled: true, Policy: policy})).To(Succeed())
				r.locked = locked
				start()
				path := r.bundleFile(seed{id: id, version: "1.2.3", library: catalog.OfficialLibraryID, url: catalog.OfficialLibraryURL, optional: []string{"egress.check"}})
				p := r.file(path, "")
				p.Addons[0].ID = id
				p.Addons[0].Library.ID, p.Addons[0].Library.URL = catalog.OfficialLibraryID, catalog.OfficialLibraryURL
				// Optional, so the install goes on: a default would show in
				// the store.
				Expect(preinstall.Apply(ctx, r.manager, p)).To(BeEmpty())
				Expect(store.staged).To(BeEmpty())
			},
			Entry("with UI grants open", false),
			Entry("under the UI-grant lock", true),
		)
	})

	DescribeTable("keeps a disabled add-on disabled across an upgrade",
		func(data bool) {
			install(seed{version: "1.2.3"})
			r.command("off", "disable")
			if data {
				r.keepData()
			}
			install(seed{version: "1.3.0"})
			Expect(r.version()).To(Equal("1.3.0"))
			Expect(r.status().DesiredEnabled).To(BeFalse())
		},
		Entry("without data", false),
		Entry("with data", true),
	)

	Describe("a data upgrade that fails", func() {
		backups := func() []string {
			GinkgoHelper()
			found, err := filepath.Glob(filepath.Join(r.dir, "owner", "backups", addonID, "*"))
			Expect(err).NotTo(HaveOccurred())
			return found
		}
		// breakCommit makes the publication fail once the backup is taken.
		breakCommit := func() {
			r.exporting = func() {
				found, err := filepath.Glob(filepath.Join(r.dir, "owner", "packages", "stage-*"))
				Expect(err).NotTo(HaveOccurred())
				for _, dir := range found {
					writableAgain(dir)
					Expect(os.RemoveAll(dir)).To(Succeed())
				}
			}
		}

		It("is not tried again for the same bundle, and is for another one", func() {
			install(seed{version: "1.2.3"})
			r.keepData()
			bad := r.bundleFile(seed{version: "1.3.0"})
			breakCommit()
			failed(apply(bad, ""), preinstall.CodeInstall)
			taken := backups()
			Expect(taken).NotTo(BeEmpty())
			r.exporting = nil
			for range 4 {
				r.restart()
				failed(apply(bad, ""), preinstall.CodeFailedBefore)
				Expect(backups()).To(Equal(taken))
				Expect(r.version()).To(Equal("1.2.3"))
				Expect(leftovers()).To(BeEmpty())
			}
			install(seed{version: "1.3.1"})
			Expect(r.version()).To(Equal("1.3.1"))
		})

		It("does not hold a bundle that was refused before any backup", func() {
			install(seed{version: "1.2.3"})
			r.keepData()
			next := r.bundleFile(seed{version: "1.3.0", required: []string{"events.emit"}})
			failed(apply(next, ""), preinstall.CodeApproval)
			r.grants[addonID] = []string{"events."}
			r.restart()
			Expect(apply(next, "")).To(BeEmpty())
			Expect(r.version()).To(Equal("1.3.0"))
		})

		It("does not upgrade when the record of failed bundles is unreadable", func() {
			install(seed{version: "1.2.3"})
			r.keepData()
			Expect(os.WriteFile(filepath.Join(r.dir, "owner", "preinstall-failed.json"), []byte("{"), 0o600)).To(Succeed())
			failed(apply(r.bundleFile(seed{version: "1.3.0"}), ""), preinstall.CodeInstall)
			Expect(r.version()).To(Equal("1.2.3"))
			Expect(backups()).To(BeEmpty())
		})
	})

	It("does not install over retained data of a newer version", func() {
		install(seed{version: "2.0.0"})
		r.keepData()
		r.command("gone", "uninstall")
		old := r.bundleFile(seed{version: "1.0.0"})
		for range 2 {
			failed(apply(old, ""), preinstall.CodeDowngrade)
			Expect(r.status().Installed).To(BeFalse())
			data, err := os.ReadFile(filepath.Join(r.dir, "owner", "data", addonID, "kept"))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).To(Equal("data"))
			r.restart()
		}
	})

	It("installs an uninstalled add-on again", func() {
		path := r.bundleFile(seed{version: "1.2.3"})
		Expect(apply(path, "")).To(BeEmpty())
		r.keepData()
		r.command("gone", "uninstall")
		r.restart()
		Expect(apply(path, "")).To(BeEmpty())
		Expect(r.status().Installed).To(BeTrue())
	})

	DescribeTable("lets an administrator's removal of a library win",
		func(installed, data bool) {
			src := catalog.Source{ID: "fixture", Name: "Shipped", URL: libraryURL, Enabled: true, Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}}
			_, err := r.sources.SeedDefaults(src)
			Expect(err).NotTo(HaveOccurred())
			if installed {
				install(seed{version: "1.2.3"})
			}
			if data {
				r.keepData()
			}
			r.removeLibrary()
			path := r.bundleFile(seed{version: "1.3.0"})
			for range 2 {
				failed(apply(path, ""), preinstall.CodeLibrary)
				Expect(r.status().Installed).To(Equal(installed))
				if installed {
					Expect(r.version()).To(Equal("1.2.3"))
					Expect(r.status().Generations).To(HaveLen(1))
				} else {
					Expect(r.status().Generations).To(BeEmpty())
				}
				Expect(filepath.Join(r.dir, "owner", "backups", addonID)).NotTo(BeADirectory())
				noLibrary()
				Expect(leftovers()).To(BeEmpty())
				r.restart()
			}
		},
		Entry("for a missing add-on", false, false),
		Entry("for an installed add-on", true, false),
		Entry("for an installed add-on with data", true, true),
	)

	It("reads a record of failed upgrades that holds null as empty", func() {
		install(seed{version: "1.2.3"})
		r.keepData()
		Expect(os.WriteFile(filepath.Join(r.dir, "owner", "preinstall-failed.json"), []byte("null"), 0o600)).To(Succeed())
		install(seed{version: "1.3.0"})
		Expect(r.version()).To(Equal("1.3.0"))
	})

	It("lists the failures for administrators", func() {
		f := apply(filepath.Join(r.dir, "none.zip"), "")
		r.manager.SetPreinstallFailures(f)
		got, err := r.manager.PreinstallFailures(ctx, admin)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(f))
	})
})
