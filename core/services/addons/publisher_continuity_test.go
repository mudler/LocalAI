//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/publishers"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("catalog publisher continuity without host grants", func() {
	DescribeTable("holds the previous generation's principal", func(retained, replace, move bool) {
		r := newUpdateRig(false)
		reg := httptest.NewServer(registry.New())
		DeferCleanup(reg.Close)
		host := strings.TrimPrefix(reg.URL, "http://")
		repo := host + "/team/addon"
		other := host + "/team/sibling"
		const issuer = "https://issuer.example"
		const signer = "release@example.org"
		authority, e := signing.New()
		Expect(e).NotTo(HaveOccurred())
		r.m.installer.SignatureTrust, e = signing.New()
		Expect(e).NotTo(HaveOccurred())
		raw, e := authority.TrustedRootJSON()
		Expect(e).NotTo(HaveOccurred())
		draft := publishers.Draft{Label: "fixture", Issuer: issuer, Identity: signer, Repositories: []string{repo, other}, TrustedRoot: raw}
		store := r.m.PublisherStore()
		enroll := func() publishers.Review {
			GinkgoHelper()
			rev, e := store.Preview(actor.UserID, draft)
			Expect(e).NotTo(HaveOccurred())
			saved, e := store.Save(actor.UserID, publishers.Enrollment{Draft: draft, ExpectedFingerprint: rev.Publisher.Fingerprint, ReviewToken: rev.ReviewToken})
			Expect(e).NotTo(HaveOccurred())
			return saved
		}
		saved := enroll()
		src, ok := r.lib.sources.Configured("test")
		Expect(ok).To(BeTrue())
		src.Policy = catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}
		Expect(r.lib.sources.Save(ctx, actor, src)).To(Succeed())
		publish := func(repo, version string) {
			GinkgoHelper()
			artifact := "oci://" + repo + ":build"
			digest := pushDevelopment(artifact, version, "release-"+version)
			sig, e := authority.Bundle(strings.TrimPrefix(digest, "sha256:"), signer, issuer)
			Expect(e).NotTo(HaveOccurred())
			ref, e := name.NewRepository(repo)
			Expect(e).NotTo(HaveOccurred())
			const media = "application/vnd.dev.sigstore.bundle.v0.3+json"
			img, e := mutate.AppendLayers(empty.Image, static.NewLayer(sig, types.MediaType(media)))
			Expect(e).NotTo(HaveOccurred())
			Expect(remote.Write(ref.Tag("signature"), img)).To(Succeed())
			hash, e := img.Digest()
			Expect(e).NotTo(HaveOccurred())
			size, e := img.Size()
			Expect(e).NotTo(HaveOccurred())
			idx := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Digest: hash, Size: size, MediaType: types.DockerManifestSchema2, ArtifactType: media}})
			Expect(remote.WriteIndex(ref.Tag(strings.Replace(digest, ":", "-", 1)), idx)).To(Succeed())
			r.lib.mu.Lock()
			r.lib.releases = []catalog.Release{{ID: "sample", Name: "Sample", Version: version, Artifact: artifact, Digest: digest, OS: "linux", Arch: "amd64"}}
			r.lib.mu.Unlock()
			r.lib.refresh()
		}
		cmd := LifecycleCommand{AddonID: "sample", SourceID: "test", Version: "1.2.3", OperationID: "first", Action: "install"}
		publish(repo, cmd.Version)
		_, e = r.m.Submit(ctx, actor, cmd)
		Expect(e).NotTo(HaveOccurred())
		first, e := r.m.Status(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		rc := first.Generations[0].Receipt
		Expect(rc.Publisher.Issuer).To(Equal(issuer))
		Expect(rc.Publisher.Identity).To(Equal(signer))
		cmd.Action = "upgrade"
		marker := filepath.Join(first.DataDirectory, "retained")
		if retained {
			Expect(os.MkdirAll(first.DataDirectory, 0700)).To(Succeed())
			Expect(os.WriteFile(marker, []byte("existing"), 0600)).To(Succeed())
			_, e = r.m.Submit(ctx, actor, LifecycleCommand{AddonID: "sample", Action: "uninstall", OperationID: "remove"})
			Expect(e).NotTo(HaveOccurred())
			cmd.Action = "install"
		}
		if replace {
			_, e = store.Remove(actor.UserID, saved.Publisher.ID, saved.Revision)
			Expect(e).NotTo(HaveOccurred())
			enroll()
		}
		if move {
			repo = other
		}
		cmd.Version = "1.2.4"
		cmd.OperationID = "next"
		publish(repo, cmd.Version)
		op, e := r.m.Submit(ctx, actor, cmd)
		if replace || move {
			Expect(e).To(HaveOccurred())
			Expect(op.FailureCode).To(Equal(CauseIdentityChanged))
			after, e := r.m.Status(ctx, "sample")
			Expect(e).NotTo(HaveOccurred())
			Expect(after.Generations).To(HaveLen(1))
			Expect(after.Installed).To(Equal(!retained))
		} else {
			Expect(e).NotTo(HaveOccurred())
			Expect(op.Phase).To(Equal("completed"))
		}
		if retained {
			contents, e := os.ReadFile(marker)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(contents)).To(Equal("existing"))
		}
	},
		Entry("known source: replacement profile", false, true, false),
		Entry("known source: sibling in same profile", false, false, true),
		Entry("known source: new release by same principal", false, false, false),
		Entry("retained data: replacement profile", true, true, false),
		Entry("retained data: same principal", true, false, false))
})
