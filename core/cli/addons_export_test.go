// SPDX-License-Identifier: MIT
package cli

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("local-ai addons export", func() {
	const identity, issuer = "signer@registry.example", "https://issuer.example"
	var (
		dataPath, out, host string
		authority           *signing.Authority
		digest              v1.Hash
		index               string
	)

	BeforeEach(func() {
		reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/index.yaml" {
				_, _ = io.WriteString(w, index)
				return
			}
			reg.ServeHTTP(w, r)
		}))
		DeferCleanup(srv.Close)
		host = strings.TrimPrefix(srv.URL, "http://")
		dataPath = GinkgoT().TempDir()
		out = filepath.Join(GinkgoT().TempDir(), "fixture.zip")

		img, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{OS: "linux", Architecture: runtime.GOARCH})
		Expect(err).NotTo(HaveOccurred())
		img, err = mutate.AppendLayers(img, static.NewLayer([]byte("fixture layer"), types.OCILayer))
		Expect(err).NotTo(HaveOccurred())
		idx := mutate.AppendManifests(mutate.IndexMediaType(empty.Index, types.OCIImageIndex),
			mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: runtime.GOARCH}}})
		repo, err := name.NewRepository(host + "/fixture-distro")
		Expect(err).NotTo(HaveOccurred())
		Expect(remote.WriteIndex(repo.Tag("1.2.3"), idx)).To(Succeed())
		digest, err = idx.Digest()
		Expect(err).NotTo(HaveOccurred())
		authority, err = signing.New()
		Expect(err).NotTo(HaveOccurred())

		var b bytes.Buffer
		Expect(catalog.WriteIndex(&b, []catalog.Release{{ID: "fixture-distro", Name: "Fixture", Version: "1.2.3", OS: "linux", Arch: runtime.GOARCH,
			Artifact: "oci://" + host + "/fixture-distro:1.2.3", Digest: digest.String()}})).To(Succeed())
		index = b.String()
		store, err := catalog.OpenStore(catalog.StorePath(dataPath))
		Expect(err).NotTo(HaveOccurred())
		Expect(store.AddUser(catalog.Source{ID: "fixture", Name: "fixture", URL: "http://" + host + "/index.yaml", Enabled: true,
			Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: identity}})).To(Succeed())
	})

	// sign publishes a Sigstore bundle as a referrer of the index, by the tag
	// scheme of a registry that has no referrers API.
	sign := func() {
		GinkgoHelper()
		blob, err := authority.Bundle(digest.Hex, identity, issuer)
		Expect(err).NotTo(HaveOccurred())
		bundleType := types.MediaType("application/vnd.dev.sigstore.bundle.v0.3+json")
		img, err := mutate.AppendLayers(empty.Image, static.NewLayer(blob, bundleType))
		Expect(err).NotTo(HaveOccurred())
		repo, err := name.NewRepository(host + "/fixture-distro")
		Expect(err).NotTo(HaveOccurred())
		Expect(remote.Write(repo.Tag("signature"), img)).To(Succeed())
		hash, err := img.Digest()
		Expect(err).NotTo(HaveOccurred())
		size, err := img.Size()
		Expect(err).NotTo(HaveOccurred())
		referrers := mutate.AppendManifests(empty.Index, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Digest: hash, Size: size, MediaType: types.DockerManifestSchema2, ArtifactType: string(bundleType)}})
		Expect(remote.WriteIndex(repo.Tag("sha256-"+digest.Hex), referrers)).To(Succeed())
	}
	export := func(args ...string) (string, error) {
		GinkgoHelper()
		var command struct {
			Addons AddonsCMD `cmd:"" name:"addons"`
		}
		p, err := kong.New(&command, kong.Vars{"basepath": GinkgoT().TempDir()})
		Expect(err).NotTo(HaveOccurred())
		_, err = p.Parse(append([]string{"addons", "export", "--data-path", dataPath, "--out", out, "--platform", "linux/" + runtime.GOARCH}, args...))
		Expect(err).NotTo(HaveOccurred())
		var w bytes.Buffer
		command.Addons.Export.output = &w
		err = command.Addons.Export.Run(nil)
		return w.String(), err
	}

	It("writes a bundle whose signature verifies without the registry", func() {
		sign()
		output, err := export("fixture-distro", "--source", "fixture", "--version", "1.2.3")
		Expect(err).NotTo(HaveOccurred())
		Expect(output).To(ContainSubstring("fixture-distro 1.2.3"))
		Expect(output).To(ContainSubstring(digest.String()))

		got, err := bundle.Open(out, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Descriptor()).To(Equal(bundle.Descriptor{Format: 1, AddonID: "fixture-distro", Version: "1.2.3", OS: "linux", Arch: runtime.GOARCH,
			Reference: "oci://" + host + "/fixture-distro:1.2.3", Digest: digest.String(),
			Library: bundle.Library{ID: "fixture", URL: "http://" + host + "/index.yaml", Issuer: issuer, Identity: identity}}))
		Expect(cosignverify.VerifyDigest(cosignverify.Policy{Issuer: issuer, Identity: identity}, authority, digest, got.Signature())).To(Succeed())
		info, err := os.Stat(out)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Size()).To(BeNumerically(">", 0))
		Expect(os.ReadDir(filepath.Dir(out))).To(HaveLen(1))
	})

	It("writes nothing for an unsigned package, an unknown version or an unknown library", func() {
		_, err := export("fixture-distro", "--source", "fixture", "--version", "1.2.3")
		Expect(err).To(MatchError(ContainSubstring("signature")))
		sign()
		_, err = export("fixture-distro", "--source", "fixture", "--version", "9.9.9")
		Expect(err).To(MatchError(ContainSubstring("9.9.9")))
		_, err = export("fixture-distro", "--source", "absent", "--version", "1.2.3")
		Expect(err).To(MatchError(ContainSubstring("absent")))
		Expect(os.ReadDir(filepath.Dir(out))).To(BeEmpty())
	})

	It("refuses a library that requires no signature", func() {
		sign()
		store, err := catalog.OpenStore(catalog.StorePath(dataPath))
		Expect(err).NotTo(HaveOccurred())
		Expect(store.AddUser(catalog.Source{ID: "unsigned", Name: "unsigned", URL: "http://" + host + "/index.yaml", Enabled: true})).To(Succeed())
		Expect(store.RemoveSource("fixture")).To(Succeed())
		_, err = export("fixture-distro", "--source", "unsigned", "--version", "1.2.3")
		Expect(err).To(MatchError(ContainSubstring("requires no signature")))
	})
})
