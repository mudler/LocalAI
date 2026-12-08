// SPDX-License-Identifier: MIT
package packages_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type lookupPublisher func(context.Context, string) ([]cosignverify.PublisherProfile, error)

func (f lookupPublisher) LookupPublishers(ctx context.Context, r string) ([]cosignverify.PublisherProfile, error) {
	return f(ctx, r)
}

type noNetwork struct{}

func (noNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no network")
}

var _ = Describe("a signed bundle", func() {
	const (
		signer   = "builder@example.invalid"
		attacker = "attacker@example.invalid"
		issuer   = "https://issuer.invalid"
	)
	var (
		ctx       = context.Background()
		authority *signing.Authority
		manifest  []byte
		artifact  string
		digest    string
		signature []byte
		inst      *packages.Installer
		release   catalog.Release
		desc      bundle.Descriptor
		policy    catalog.VerificationPolicy
	)

	policyFor := func(identity string) catalog.VerificationPolicy {
		return catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: identity}
	}
	sign := func(identity string) []byte {
		GinkgoHelper()
		b, err := authority.Bundle(strings.TrimPrefix(digest, "sha256:"), identity, issuer)
		Expect(err).NotTo(HaveOccurred())
		return b
	}
	write := func(d bundle.Descriptor, sig []byte) string {
		GinkgoHelper()
		ref, err := name.ParseReference(strings.TrimPrefix(artifact, "oci://"))
		Expect(err).NotTo(HaveOccurred())
		var b bytes.Buffer
		Expect(bundle.Write(ctx, &b, d, bundle.Remote(ref.Context()), sig)).To(Succeed())
		p := filepath.Join(GinkgoT().TempDir(), "sample.zip")
		Expect(os.WriteFile(p, b.Bytes(), 0o600)).To(Succeed())
		return p
	}
	// publish puts data in a local registry and signs it.
	publish := func(data []byte) {
		GinkgoHelper()
		artifact, digest, _ = packages.TestLocalOCI(data)
		signature = sign(signer)
		inst, release = packages.TestFixture(data, func(r *catalog.Release, s *catalog.Source) {
			r.Artifact, r.Digest = artifact, digest
			s.Policy = policy
		})
		inst.SignatureTrust = authority
		desc = bundle.Descriptor{Format: bundle.Format, AddonID: "sample", Version: "1.2.3", OS: "linux", Arch: "amd64",
			Reference: artifact, Digest: digest,
			Library: bundle.Library{ID: "test", URL: release.SourceURL, Channel: "latest", Issuer: issuer, Identity: signer}}
	}
	// unknown makes the bundle claim a library that the host does not have.
	unknown := func(d bundle.Descriptor) bundle.Descriptor {
		d.Library.ID, d.Library.URL = "elsewhere", "https://registry.example/index.yaml"
		return d
	}
	left := func() []string {
		GinkgoHelper()
		found, err := filepath.Glob(filepath.Join(inst.Root, "*"))
		Expect(err).NotTo(HaveOccurred())
		return found
	}
	refusal := func(path string, required *catalog.VerificationPolicy, reason string) error {
		GinkgoHelper()
		_, err := inst.StageSigned(ctx, path, nil, required, nil)
		Expect(err).To(MatchError(packages.ErrPackage))
		Expect(err.Error()).To(ContainSubstring(reason))
		Expect(left()).To(BeEmpty())
		return err
	}
	refuse := func(path string, required *catalog.VerificationPolicy, reason string) {
		GinkgoHelper()
		_ = refusal(path, required, reason)
	}
	staged := func(path string, required *catalog.VerificationPolicy) packages.StagedPackage {
		GinkgoHelper()
		s, err := inst.StageSigned(ctx, path, nil, required, nil)
		Expect(err).NotTo(HaveOccurred())
		return s
	}
	saveSource := func(id, url string, p catalog.VerificationPolicy) {
		GinkgoHelper()
		Expect(inst.Catalog.Sources.Save(ctx, contract.Actor{}, catalog.Source{ID: id, Name: id, URL: url, Enabled: true, Policy: p})).To(Succeed())
	}

	BeforeEach(func() {
		var err error
		authority, err = signing.New()
		Expect(err).NotTo(HaveOccurred())
		manifest, err = os.ReadFile("../../../../tests/addons/fixtures/packages/manifest.json")
		Expect(err).NotTo(HaveOccurred())
		policy = policyFor(signer)
		publish(packages.TestArchive(nil, manifest))
		// The registry publishes the signature too, for the library install.
		ref, err := name.ParseReference(strings.TrimPrefix(artifact, "oci://"))
		Expect(err).NotTo(HaveOccurred())
		img, err := mutate.AppendLayers(empty.Image, static.NewLayer(signature, types.MediaType("application/vnd.dev.sigstore.bundle.v0.3+json")))
		Expect(err).NotTo(HaveOccurred())
		Expect(remote.Write(ref.Context().Tag("signature"), img)).To(Succeed())
		hash, err := img.Digest()
		Expect(err).NotTo(HaveOccurred())
		size, err := img.Size()
		Expect(err).NotTo(HaveOccurred())
		index := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Digest: hash, Size: size, MediaType: types.DockerManifestSchema2, ArtifactType: "application/vnd.dev.sigstore.bundle.v0.3+json"}})
		Expect(remote.WriteIndex(ref.Context().Tag(strings.Replace(digest, ":", "-", 1)), index)).To(Succeed())
	})

	It("stages private OCI and detached proofs but cannot publish under stale policy", func() {
		ref, e := name.ParseReference(strings.TrimPrefix(artifact, "oci://"))
		Expect(e).NotTo(HaveOccurred())
		repo := ref.Context().Name()
		root, e := authority.TrustedRootJSON()
		Expect(e).NotTo(HaveOccurred())
		profile := cosignverify.PublisherProfile{ID: "id", Revision: 1, Issuer: issuer, Identity: signer, TrustedRootJSON: root, Repositories: []string{repo}}
		inst.SignatureTrust, e = signing.New()
		Expect(e).NotTo(HaveOccurred())
		inst.Publishers = lookupPublisher(func(_ context.Context, requested string) ([]cosignverify.PublisherProfile, error) {
			Expect(requested).To(Equal(repo))
			return []cosignverify.PublisherProfile{profile}, nil
		})
		image, e := inst.Stage(ctx, release, nil)
		Expect(e).NotTo(HaveOccurred())
		Expect(image.Receipt().Publisher.Repository).To(Equal(repo))
		Expect(image.Receipt().Verification).To(Equal(packages.PublisherVerification))
		Expect(image.Receipt().LibraryIdentity()).To(BeEmpty())
		Expect(inst.Discard(image)).To(Succeed())
		raw, e := v1.NewHash(digest)
		Expect(e).NotTo(HaveOccurred())
		statement, e := cosignverify.RepositoryStatement(repo, raw)
		Expect(e).NotTo(HaveOccurred())
		sig, e := authority.Bundle(fmt.Sprintf("%x", sha256.Sum256(statement)), signer, issuer)
		Expect(e).NotTo(HaveOccurred())
		path := write(desc, sig)
		refuse(write(desc, signature), nil, "does not establish an OCI repository")
		other := policyFor(attacker)
		refuse(path, &other, "source signer policy")
		stage := staged(path, nil)
		defer inst.Discard(stage)
		_, e = inst.Commit(ctx, stage)
		Expect(e).To(MatchError(ContainSubstring("policy unavailable")))
		match := stage.Receipt().Publisher
		match.Revision++
		inst.AcquirePublisher = func(_ context.Context, m cosignverify.PublisherMatch) (func(), error) {
			Expect(m.Revision).To(Equal(uint64(1)))
			return nil, errors.New("removed")
		}
		_, e = inst.Commit(ctx, stage)
		Expect(e).To(MatchError(ContainSubstring("policy changed")))
		released := false
		inst.AcquirePublisher = func(_ context.Context, m cosignverify.PublisherMatch) (func(), error) {
			Expect(m.Digest).To(Equal(digest))
			return func() { released = true }, nil
		}
		rc, e := inst.Commit(ctx, stage)
		Expect(e).NotTo(HaveOccurred())
		Expect(released).To(BeTrue())
		Expect(rc.Publisher.Repository).To(Equal(repo))
	})
	It("gives the receipt that the library install gives", func() {
		s, err := inst.Stage(ctx, release, nil)
		Expect(err).NotTo(HaveOccurred())
		fromLibrary, err := inst.Commit(ctx, s)
		Expect(err).NotTo(HaveOccurred())

		var phases []string
		b, err := inst.StageSigned(ctx, write(desc, signature), nil, nil, func(p packages.Progress) { phases = append(phases, p.Phase) })
		Expect(err).NotTo(HaveOccurred())
		Expect(b.UnknownSource()).To(BeFalse())
		fromBundle, err := inst.Commit(ctx, b)
		Expect(err).NotTo(HaveOccurred())

		Expect(recovery.CheckCompatible(fromBundle, fromLibrary)).To(Succeed())
		Expect(recovery.CheckCompatible(fromLibrary, fromBundle)).To(Succeed())
		expected := fromLibrary
		expected.Directory = fromBundle.Directory
		Expect(fromBundle).To(Equal(expected))
		Expect(phases).To(ContainElements("verifying", "download", "verified"))
		Expect(filepath.Join(fromBundle.Directory, "bin/sample")).To(BeAnExistingFile())
	})

	It("keeps a manual review bound to the whole zip and outside publisher trust", func() {
		var doc map[string]any
		Expect(json.Unmarshal(signature, &doc)).To(Succeed())
		delete(doc["verificationMaterial"].(map[string]any), "tlogEntries")
		missing, err := json.Marshal(doc)
		Expect(err).NotTo(HaveOccurred())
		p := write(desc, missing)
		raw, err := os.ReadFile(p)
		Expect(err).NotTo(HaveOccurred())
		d := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
		st, err := inst.StageManualReview(ctx, p, d)
		Expect(err).NotTo(HaveOccurred())
		r := st.Receipt()
		Expect(r.Digest).To(Equal(d))
		Expect(r.LibraryIdentity()).To(BeEmpty())
		Expect(r.Signer).To(BeEmpty())
		Expect(st.Library().ID).To(BeEmpty())
		_, err = inst.Commit(ctx, st)
		Expect(err).To(MatchError(packages.ErrPackage))
		Expect(inst.Discard(st)).To(Succeed())
		Expect(os.WriteFile(p, append(raw, 0), 0600)).To(Succeed())
		_, err = inst.StageManualReview(ctx, p, d)
		Expect(err).To(MatchError(packages.ErrPackage))
		Expect(left()).To(BeEmpty())
	})

	It("inspects without extracting", func() {
		d, who, err := inst.InspectSigned(ctx, write(desc, signature), nil, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(d).To(Equal(desc))
		Expect(who).To(Equal(signer))
		Expect(left()).To(BeEmpty())
		_, _, err = inst.InspectSigned(ctx, write(desc, sign(attacker)), nil, nil)
		Expect(err).To(MatchError(packages.ErrPackage))
	})

	It("refuses a tampered blob and keeps the bundle error", func() {
		p := write(desc, signature)
		zr, err := zip.OpenReader(p)
		Expect(err).NotTo(HaveOccurred())
		var out bytes.Buffer
		zw := zip.NewWriter(&out)
		for _, f := range zr.File {
			rc, err := f.Open()
			Expect(err).NotTo(HaveOccurred())
			data, err := io.ReadAll(rc)
			Expect(err).NotTo(HaveOccurred())
			Expect(rc.Close()).To(Succeed())
			if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
				data[len(data)-1] ^= 0xff
			}
			w, err := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store})
			Expect(err).NotTo(HaveOccurred())
			_, err = w.Write(data)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(zr.Close()).To(Succeed())
		Expect(zw.Close()).To(Succeed())
		Expect(os.WriteFile(p, out.Bytes(), 0o600)).To(Succeed())
		err = refusal(p, nil, "does not match its digest")
		var be *bundle.Error
		Expect(errors.As(err, &be)).To(BeTrue())
		Expect(be.Code).To(Equal(bundle.CodeDigestMismatch))
	})

	It("holds the signature to the required policy, whatever the bundle states", func() {
		d := unknown(desc)
		d.Library.Identity = attacker
		other := policyFor(signer)
		refuse(write(d, sign(attacker)), &other, "signature check")
		staged(write(d, signature), &other)
	})

	It("checks the caller in the certificate against the signed-file preview policy", func() {
		const caller = "https://code.invalid/fixture/release"
		d := unknown(desc)
		d.Library.Identity, d.Library.IdentityRegex, d.Library.SourceRepository = "", `^builder@example\.invalid$`, caller
		cert, err := authority.BundleFor(strings.TrimPrefix(digest, "sha256:"), signer, issuer, caller+"-other")
		Expect(err).NotTo(HaveOccurred())
		refuse(write(d, cert), nil, "signature check")
	})

	It("refuses another signer, and a stated policy that cannot verify an add-on", func() {
		refuse(write(unknown(desc), sign(attacker)), nil, "signature check")
		d := unknown(desc)
		d.Library.Identity, d.Library.IdentityRegex = "", `^builder@example\.invalid$`
		refuse(write(d, signature), nil, "signer policy")
	})

	It("refuses when no trust can be loaded", func() {
		path := write(desc, signature)
		previous := http.DefaultTransport
		http.DefaultTransport = noNetwork{}
		cosignverify.SetDefaultTUFCachePath(GinkgoT().TempDir())
		DeferCleanup(func() {
			http.DefaultTransport = previous
			cosignverify.SetDefaultTUFCachePath("")
		})
		inst.SignatureTrust = nil
		refuse(path, nil, "signature check")
	})

	It("takes the given trust before the installer's", func() {
		other, err := signing.New()
		Expect(err).NotTo(HaveOccurred())
		_, err = inst.StageSigned(ctx, write(desc, signature), other, nil, nil)
		Expect(err).To(MatchError(packages.ErrPackage))
		Expect(left()).To(BeEmpty())
	})

	DescribeTable("refuses a descriptor that differs from the package or the host",
		func(change func(*bundle.Descriptor), reason string) {
			d := desc
			change(&d)
			refuse(write(d, signature), nil, reason)
		},
		Entry("another add-on", func(d *bundle.Descriptor) { d.AddonID = "other" }, "the bundle names"),
		Entry("the local file source", func(d *bundle.Descriptor) { d.Library.ID = "local-file" }, "library ID"),
		Entry("an ID that is no source ID", func(d *bundle.Descriptor) { d.Library.ID = "Not An ID" }, "library ID"),
	)

	It("refuses a bundle for another platform than the host", func() {
		path := write(desc, signature)
		inst.Host.Arch = "arm64"
		refuse(path, nil, "platform")
	})

	It("takes the version from the signed manifest", func() {
		d := desc
		d.Version = "development"
		Expect(staged(write(d, signature), nil).Receipt().Manifest.Version).To(Equal("1.2.3"))
	})

	It("selects the manifest version, not the descriptor's, when there is no channel", func() {
		d := desc
		d.Version, d.Library.Channel = "9.9.9", ""
		receipt := staged(write(d, signature), nil).Receipt()
		Expect(receipt.Selection).To(Equal("1.2.3"))
	})

	It("applies the byte and layer limits", func() {
		path := write(desc, signature)
		inst.MaxBytes = 64
		_, err := inst.StageSigned(ctx, path, nil, nil, nil)
		Expect(err).To(MatchError(packages.ErrPackage))
		Expect(left()).To(BeEmpty())
		// The expanded tar is over a limit that the compressed bundle fits in.
		publish(packages.TestArchive(nil, append(bytes.Clone(manifest), bytes.Repeat([]byte(" "), 32<<10)...)))
		path = write(desc, signature)
		inst.MaxBytes = 16 << 10
		_, err = inst.StageSigned(ctx, path, nil, nil, nil)
		Expect(err).To(MatchError(packages.ErrPackage))
		Expect(left()).To(BeEmpty())
	})

	Describe("a claim of a library the host has", func() {
		It("requires the URL of that library", func() {
			d := desc
			d.Library.URL = "https://registry.example/index.yaml"
			refuse(write(d, signature), nil, "another address")
		})

		It("requires the signature to satisfy the policy of that library too", func() {
			d := desc
			d.Library.Identity = attacker
			refuse(write(d, sign(attacker)), nil, "signature check")
			given := policyFor(attacker)
			refuse(write(d, sign(attacker)), &given, "signature check")
		})

		DescribeTable("refuses a library of another kind",
			func(kind catalog.Kind) {
				Expect(inst.Catalog.Sources.Save(ctx, contract.Actor{}, catalog.Source{ID: "test", Name: "test", Kind: kind, URL: desc.Library.URL, Enabled: true, Policy: policy})).To(Succeed())
				refuse(write(desc, signature), nil, "not an add-on library")
			},
			Entry("backends", catalog.KindBackend),
			Entry("models", catalog.KindModel),
		)

		It("refuses a library that names no signer", func() {
			saveSource("test", desc.Library.URL, catalog.VerificationPolicy{})
			refuse(write(desc, signature), nil, "signer policy")
		})
	})

	Describe("a claim of the official library", func() {
		var own bundle.Descriptor
		claim := func(id, url string) string {
			own = desc
			own.Library.ID, own.Library.URL, own.Library.Identity = id, url, attacker
			return write(own, sign(attacker))
		}

		It("refuses a self-signed bundle on a host with the official library", func() {
			official := catalog.OfficialLibrary()
			official.URL = catalog.OfficialLibraryURL
			saveSource(official.ID, official.URL, official.Policy)
			refuse(claim(catalog.OfficialLibraryID, catalog.OfficialLibraryURL), nil, "signature check")
		})

		It("refuses it on a host without the official library, by ID and by URL", func() {
			refuse(claim(catalog.OfficialLibraryID, catalog.OfficialLibraryURL), nil, "official")
			refuse(claim(catalog.OfficialLibraryID, "https://registry.example/index.yaml"), nil, "official")
			refuse(claim("elsewhere", catalog.OfficialLibraryURL), nil, "official")
		})

		It("refuses it when the host's library of that name is not the official one", func() {
			saveSource(catalog.OfficialLibraryID, "https://registry.example/index.yaml", policyFor(attacker))
			refuse(claim(catalog.OfficialLibraryID, "https://registry.example/index.yaml"), nil, "official")
		})

		It("accepts it when the host has the official library and its policy passes", func() {
			saveSource(catalog.OfficialLibraryID, catalog.OfficialLibraryURL, policyFor(signer))
			d := desc
			d.Library.ID, d.Library.URL = catalog.OfficialLibraryID, catalog.OfficialLibraryURL
			receipt := staged(write(d, signature), nil).Receipt()
			Expect(catalog.IsOfficialPackage(receipt.SourceID, receipt.SourceURL, receipt.Verification)).To(BeTrue())
			Expect(receipt.Signer).To(BeEmpty())
		})
	})

	Describe("a claim of a library the host does not have", func() {
		It("is refused as a changed identity when the signer differs from the recorded one", func() {
			first := staged(write(unknown(desc), signature), nil)
			Expect(first.UnknownSource()).To(BeTrue())
			d := unknown(desc)
			d.Library.Identity = attacker
			second := staged(write(d, sign(attacker)), nil)
			// CheckCompatible alone does not see the change.
			Expect(recovery.CheckCompatible(first.Receipt(), second.Receipt())).To(Succeed())
			Expect(recovery.CheckSigner(first.Receipt(), second)).To(MatchError(recovery.ErrIdentityChanged))
			Expect(recovery.CheckSigner(first.Receipt(), staged(write(unknown(desc), signature), nil))).To(Succeed())
			Expect(recovery.CheckSigner(packages.PackageReceipt{}, second)).To(Succeed(), "nothing is recorded")
		})

		It("leaves a library the host has to that library's policy", func() {
			prev := staged(write(desc, signature), nil).Receipt()
			prev.Signer = "former@example.invalid"
			Expect(recovery.CheckSigner(prev, staged(write(desc, signature), nil))).To(Succeed())
		})
	})

	It("writes the descriptor claims into the receipt only as listed", func() {
		receipt := staged(write(unknown(desc), signature), nil).Receipt()
		raw, err := json.Marshal(receipt)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring(`"origin"`))
		Expect(receipt.SourceID).To(Equal("elsewhere"))
		Expect(receipt.SourceURL).To(Equal("https://registry.example/index.yaml"))
		Expect(receipt.Channel).To(Equal("latest"))
		Expect(receipt.Selection).To(Equal("latest"))
		Expect(receipt.Digest).To(Equal(digest))
		Expect(receipt.Reference).To(Equal(artifact))
		Expect(receipt.Verification).To(Equal("sha256+sigstore"))
		Expect(receipt.Signer).To(Equal(signer))
	})
})
