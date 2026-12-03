// SPDX-License-Identifier: MIT
package bundle_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"log"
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
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type entry struct {
	name string
	data []byte
	mode fs.FileMode
}

func readEntries(p string) []entry {
	GinkgoHelper()
	zr, err := zip.OpenReader(p)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = zr.Close() }()
	var out []entry
	for _, f := range zr.File {
		rc, err := f.Open()
		Expect(err).NotTo(HaveOccurred())
		b, err := io.ReadAll(rc)
		Expect(err).NotTo(HaveOccurred())
		_ = rc.Close()
		out = append(out, entry{f.Name, b, f.Mode()})
	}
	return out
}

func writeEntries(p string, entries []entry) {
	GinkgoHelper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store}
		h.SetMode(e.mode)
		w, err := zw.CreateHeader(h)
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Write(e.data)
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(zw.Close()).To(Succeed())
	Expect(os.WriteFile(p, b.Bytes(), 0o600)).To(Succeed())
}

func platformImage(arch string, layer []byte) v1.Image {
	GinkgoHelper()
	img, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{OS: "linux", Architecture: arch, RootFS: v1.RootFS{Type: "layers"}})
	Expect(err).NotTo(HaveOccurred())
	img, err = mutate.AppendLayers(img, static.NewLayer(layer, types.OCILayer))
	Expect(err).NotTo(HaveOccurred())
	return mutate.MediaType(img, types.OCIManifestSchema1)
}

func blobName(h v1.Hash) string { return "blobs/sha256/" + h.Hex }

var _ = Describe("signed bundle", func() {
	var (
		ctx        = context.Background()
		content    bundle.OCIContent
		desc       bundle.Descriptor
		amd, arm   v1.Image
		signature  = []byte(`{"fixture":"signature"}`)
		layerBytes = []byte("layer for amd64")
		dir, file  string
	)

	BeforeEach(func() {
		srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
		DeferCleanup(srv.Close)
		repo, err := name.NewRepository(strings.TrimPrefix(srv.URL, "http://") + "/fixtures/fixture-distro")
		Expect(err).NotTo(HaveOccurred())
		amd, arm = platformImage("amd64", layerBytes), platformImage("arm64", []byte("layer for arm64"))
		idx := mutate.AppendManifests(mutate.IndexMediaType(empty.Index, types.OCIImageIndex),
			mutate.IndexAddendum{Add: arm, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}}},
			mutate.IndexAddendum{Add: amd, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}}})
		Expect(remote.WriteIndex(repo.Tag("v1"), idx)).To(Succeed())
		digest, err := idx.Digest()
		Expect(err).NotTo(HaveOccurred())
		content = bundle.Remote(repo)
		desc = bundle.Descriptor{Format: 1, AddonID: "fixture-distro", Version: "1.2.3", OS: "linux", Arch: "amd64",
			Reference: "oci://registry.example/fixture-distro:1.2.3", Digest: digest.String(),
			Library: bundle.Library{ID: "fixture", URL: "oci://registry.example/lib:latest", Issuer: "https://issuer.example", Identity: "signer@registry.example"}}
		dir = GinkgoT().TempDir()
		var b bytes.Buffer
		Expect(bundle.Write(ctx, &b, desc, content, signature)).To(Succeed())
		file = filepath.Join(dir, "fixture.zip")
		Expect(os.WriteFile(file, b.Bytes(), 0o600)).To(Succeed())
	})

	hashes := func(img v1.Image) (v1.Hash, v1.Hash, v1.Hash) {
		GinkgoHelper()
		m, err := img.Manifest()
		Expect(err).NotTo(HaveOccurred())
		d, err := img.Digest()
		Expect(err).NotTo(HaveOccurred())
		return d, m.Config.Digest, m.Layers[0].Digest
	}

	// refused rewrites the bundle and expects Open to refuse it with a code.
	refused := func(code string, change func([]entry) []entry) {
		GinkgoHelper()
		writeEntries(file, change(readEntries(file)))
		_, err := bundle.Open(file, 0, 0)
		var be *bundle.Error
		Expect(err).To(HaveOccurred())
		Expect(err).To(BeAssignableToTypeOf(be))
		Expect(err.(*bundle.Error).Code).To(Equal(code), err.Error())
	}
	replace := func(n string, data []byte) func([]entry) []entry {
		return func(es []entry) []entry {
			for i := range es {
				if es[i].name == n {
					es[i].data = data
					return es
				}
			}
			Fail("no entry " + n)
			return nil
		}
	}
	without := func(n string) func([]entry) []entry {
		return func(es []entry) []entry {
			var out []entry
			for _, e := range es {
				if e.name != n {
					out = append(out, e)
				}
			}
			Expect(out).To(HaveLen(len(es) - 1))
			return out
		}
	}
	add := func(n string, data []byte, mode fs.FileMode) func([]entry) []entry {
		return func(es []entry) []entry { return append(es, entry{n, data, mode}) }
	}

	It("reads back the descriptor, the signature and one platform of the signed index", func() {
		b, err := bundle.Open(file, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(b.Descriptor()).To(Equal(desc))
		Expect(b.Signature()).To(Equal(signature))

		root := b.Layout().Root()
		Expect(root.Digest.String()).To(Equal(desc.Digest))
		raw, err := b.Layout().Manifest(ctx, root.Digest)
		Expect(err).NotTo(HaveOccurred())
		sum := sha256.Sum256(raw)
		Expect("sha256:" + hex.EncodeToString(sum[:])).To(Equal(desc.Digest))

		img, err := b.Layout().Image()
		Expect(err).NotTo(HaveOccurred())
		manifest, config, layer := hashes(amd)
		Expect(img.Digest()).To(Equal(manifest))
		Expect(img.ConfigName()).To(Equal(config))
		cfg, err := img.ConfigFile()
		Expect(err).NotTo(HaveOccurred())
		Expect(cfg.Architecture).To(Equal("amd64"))
		layers, err := img.Layers()
		Expect(err).NotTo(HaveOccurred())
		Expect(layers).To(HaveLen(1))
		Expect(layers[0].Digest()).To(Equal(layer))
		rc, err := layers[0].Compressed()
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = rc.Close() }()
		Expect(io.ReadAll(rc)).To(Equal(layerBytes))

		var names []string
		for _, e := range readEntries(file) {
			names = append(names, e.name)
		}
		_, _, armLayer := hashes(arm)
		Expect(names).To(ConsistOf("localai-bundle.json", "signature.sigstore.json", "oci-layout", "index.json",
			blobName(root.Digest), blobName(manifest), blobName(config), blobName(layer)))
		Expect(names).NotTo(ContainElement(blobName(armLayer)))
	})

	It("can be written again from an opened bundle", func() {
		b, err := bundle.Open(file, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		var again bytes.Buffer
		Expect(bundle.Write(ctx, &again, b.Descriptor(), b.Layout(), b.Signature())).To(Succeed())
		Expect(os.ReadFile(file)).To(Equal(again.Bytes()))
	})

	It("accepts a signed single manifest", func() {
		b, err := bundle.Open(file, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		manifest, _, _ := hashes(amd)
		single := b.Descriptor()
		single.Digest = manifest.String()
		var out bytes.Buffer
		Expect(bundle.Write(ctx, &out, single, content, signature)).To(Succeed())
		p := filepath.Join(dir, "single.zip")
		Expect(os.WriteFile(p, out.Bytes(), 0o600)).To(Succeed())
		got, err := bundle.Open(p, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Layout().Root().Digest).To(Equal(manifest))
	})

	It("does not write without a signature or for a platform the index does not hold", func() {
		Expect(bundle.Write(ctx, io.Discard, desc, content, nil)).To(MatchError(ContainSubstring("signature")))
		other := desc
		other.Arch = "riscv64"
		Expect(bundle.Write(ctx, io.Discard, other, content, signature)).To(MatchError(ContainSubstring("linux/riscv64")))
		single := desc
		manifest, _, _ := hashes(arm)
		single.Digest = manifest.String()
		Expect(bundle.Write(ctx, io.Discard, single, content, signature)).To(MatchError(ContainSubstring("linux/arm64")))
	})

	It("tells a bundle from other files", func() {
		Expect(bundle.Is(file)).To(BeTrue())
		other := filepath.Join(dir, "other.zip")
		writeEntries(other, []entry{{"zip-manifest.json", []byte("{}"), 0o644}, {"localai-bundle.json", []byte("{}"), 0o644}})
		Expect(bundle.Is(other)).To(BeFalse())
		Expect(os.WriteFile(other, []byte("not a zip"), 0o600)).To(Succeed())
		Expect(bundle.Is(other)).To(BeFalse())
		Expect(bundle.Is(filepath.Join(dir, "absent"))).To(BeFalse())
		// A bundle that lost its signature is still a bundle, so it is refused
		// as one and never read as an unsigned package.
		writeEntries(file, without("signature.sigstore.json")(readEntries(file)))
		Expect(bundle.Is(file)).To(BeTrue())
	})

	It("refuses unsafe paths and entries it does not know", func() {
		original, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		for _, c := range []struct {
			code   string
			change func([]entry) []entry
		}{
			{"unsafe_path", add("../escape", []byte("x"), 0o644)},
			{"unsafe_path", add("/abs", []byte("x"), 0o644)},
			{"unsafe_path", add("blobs/sha256/../../x", []byte("x"), 0o644)},
			{"unsafe_path", add(`blobs\x`, []byte("x"), 0o644)},
			{"unsafe_path", add("INDEX.json", []byte("x"), 0o644)},
			{"unsafe_path", add("index.json", []byte("x"), 0o644)},
			{"unsupported_entry", add("link", []byte("index.json"), fs.ModeSymlink|0o777)},
			{"unsupported_entry", add("extra.txt", []byte("x"), 0o644)},
			{"unsupported_entry", add("blobs/sha256/short", []byte("x"), 0o644)},
		} {
			Expect(os.WriteFile(file, original, 0o600)).To(Succeed())
			refused(c.code, c.change)
		}
	})

	It("refuses a blob whose content does not match its name", func() {
		_, _, layer := hashes(amd)
		bad := bytes.Repeat([]byte("z"), len(layerBytes))
		refused("digest_mismatch", replace(blobName(layer), bad))
	})

	It("refuses a blob that nothing refers to", func() {
		sum := sha256.Sum256([]byte("stray"))
		refused("digest_mismatch", add("blobs/sha256/"+hex.EncodeToString(sum[:]), []byte("stray"), 0o644))
	})

	It("refuses a missing blob", func() {
		_, _, layer := hashes(amd)
		refused("digest_mismatch", without(blobName(layer)))
	})

	It("refuses a missing or empty signature", func() {
		original, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		refused("bad_bundle", without("signature.sigstore.json"))
		Expect(os.WriteFile(file, original, 0o600)).To(Succeed())
		refused("bad_bundle", replace("signature.sigstore.json", nil))
	})

	It("refuses a descriptor that does not fit the content", func() {
		original, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		var raw []byte
		for _, e := range readEntries(file) {
			if e.name == "localai-bundle.json" {
				raw = e.data
			}
		}
		other, _, _ := hashes(arm)
		for _, change := range [][2]string{
			{desc.Digest, other.String()},
			{`"format":1`, `"format":2`},
			{`"format":1`, `"format":1,"extra":true`},
			{`"addonId":"fixture-distro"`, `"addonId":"../x"`},
			{`"identity":"signer@registry.example"`, `"identity":""`},
			{`"arch":"amd64"`, `"arch":"arm64"`},
		} {
			Expect(string(raw)).To(ContainSubstring(change[0]))
			Expect(os.WriteFile(file, original, 0o600)).To(Succeed())
			writeEntries(file, replace("localai-bundle.json", []byte(strings.Replace(string(raw), change[0], change[1], 1)))(readEntries(file)))
			_, err := bundle.Open(file, 0, 0)
			Expect(err).To(HaveOccurred(), change[1])
		}
	})

	It("refuses a file, files or a file count over the limit", func() {
		info, err := os.Stat(file)
		Expect(err).NotTo(HaveOccurred())
		_, err = bundle.Open(file, info.Size()-1, 0)
		Expect(err).To(MatchError(ContainSubstring("limit")))
		_, err = bundle.Open(file, 0, 7)
		Expect(err).To(MatchError(ContainSubstring("too many")))
		_, err = bundle.Open(file, info.Size(), 8)
		Expect(err).NotTo(HaveOccurred())
	})

	It("refuses a link to a bundle", func() {
		link := filepath.Join(dir, "link.zip")
		if err := os.Symlink(file, link); err != nil {
			Skip("this system does not allow the test to make a link")
		}
		_, err := bundle.Open(link, 0, 0)
		Expect(err).To(MatchError(ContainSubstring("regular file")))
	})

	It("checks a blob again when it is read, after the file changed", func() {
		b, err := bundle.Open(file, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		_, _, layer := hashes(amd)
		writeEntries(file, replace(blobName(layer), bytes.Repeat([]byte("z"), len(layerBytes)))(readEntries(file)))
		rc, err := b.Layout().Blob(ctx, layer)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = rc.Close() }()
		_, err = io.ReadAll(rc)
		Expect(err).To(MatchError(ContainSubstring("does not match")))
	})
})
