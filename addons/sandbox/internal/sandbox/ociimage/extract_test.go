package ociimage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// tarOf writes the files, given as name and body pairs, in order.
func tarOf(pairs ...string) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i := 0; i < len(pairs); i += 2 {
		name, body := pairs[i], pairs[i+1]
		h := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}
		if strings.HasSuffix(name, "/") {
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		}
		Expect(tw.WriteHeader(h)).To(Succeed())
		_, err := io.WriteString(tw, body)
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(tw.Close()).To(Succeed())
	return buf.Bytes()
}

// gzipOfLength compresses b into exactly n bytes, padding with the extra field
// of the gzip header.
func gzipOfLength(b []byte, n int) []byte {
	pack := func(pad int) []byte {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		zw.Extra = make([]byte, pad)
		_, err := zw.Write(b)
		Expect(err).NotTo(HaveOccurred())
		Expect(zw.Close()).To(Succeed())
		return buf.Bytes()
	}
	out := pack(1 + n - len(pack(1)))
	Expect(out).To(HaveLen(n))
	return out
}

func imageOf(tars ...[]byte) v1.Image {
	img := empty.Image
	for _, b := range tars {
		l, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil })
		Expect(err).NotTo(HaveOccurred())
		img, err = mutate.AppendLayers(img, l)
		Expect(err).NotTo(HaveOccurred())
	}
	return img
}

// pushTampered pushes a two layer image to a registry. When bad is not nil, the
// registry serves it, at the same length, under the digest of the lower layer.
func pushTampered(good, bad []byte) string {
	const size = 2048
	blob := gzipOfLength(good, size)
	layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(blob)), nil })
	Expect(err).NotTo(HaveOccurred())
	img, err := mutate.AppendLayers(empty.Image, layer)
	Expect(err).NotTo(HaveOccurred())
	img, err = mutate.AppendLayers(img, testLayer(map[string]string{"top": "y"}))
	Expect(err).NotTo(HaveOccurred())
	cfg, err := img.ConfigFile()
	Expect(err).NotTo(HaveOccurred())
	cfg.OS, cfg.Architecture = "linux", runtime.GOARCH
	img, err = mutate.ConfigFile(img, cfg)
	Expect(err).NotTo(HaveOccurred())
	ld, err := layer.Digest()
	Expect(err).NotTo(HaveOccurred())

	reg := registry.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bad != nil && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/blobs/"+ld.String()) {
			_, _ = w.Write(gzipOfLength(bad, size))
			return
		}
		reg.ServeHTTP(w, r)
	}))
	DeferCleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	tag, err := name.NewTag(host + "/guest:test")
	Expect(err).NotTo(HaveOccurred())
	Expect(remote.Write(tag, img)).To(Succeed())
	d, err := img.Digest()
	Expect(err).NotTo(HaveOccurred())
	return host + "/guest@" + d.String()
}

// readTar returns the entries of a tar stream. Like a real consumer, it stops
// at the end of the archive.
func readTar(r io.Reader) (map[string]string, error) {
	got := map[string]string{}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return got, nil
		}
		if err != nil {
			return got, err
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return got, err
		}
		got[h.Name] = string(b)
	}
}

// failingImage has one layer whose read fails with err.
type failingImage struct {
	v1.Image
	err error
}

func (f failingImage) Layers() ([]v1.Layer, error) { return []v1.Layer{failingLayer{err: f.err}}, nil }

type failingLayer struct {
	v1.Layer
	err error
}

func (f failingLayer) Uncompressed() (io.ReadCloser, error) { return nil, f.err }

var _ = Describe("layer verification", func() {
	prepare := func(ref string) (string, error) {
		cache := GinkgoT().TempDir()
		_, _, err := PrepareTar(context.Background(), cache, ref, func(r io.Reader, _ string) error {
			_, err := readTar(r)
			return err
		})
		return cache, err
	}
	good := func() []byte { return tarOf("a", "x") }

	DescribeTable("refuses a registry that serves other content under a layer digest",
		func(bad func() []byte) {
			cache, err := prepare(pushTampered(good(), bad()))
			Expect(err).To(MatchError(ContainSubstring("error verifying sha256 checksum")))
			assertNoCacheEntry(cache)
		},
		Entry("another file", func() []byte { return tarOf("a", "x", "evil", "x") }),
		Entry("other bytes after the end of the archive", func() []byte { return append(good(), "evil"...) }),
	)

	It("accepts the same image from an honest registry", func() {
		_, err := prepare(pushTampered(good(), nil))
		Expect(err).NotTo(HaveOccurred())
	})

	// An overlay reads two images, so the digests of both must be compared.
	overlayOf := func(tamperBase, tamperCustom bool) string {
		push := func(entries []te, tamper bool) string {
			var bad []byte
			if tamper {
				bad = tarBytes(append(entries[:len(entries):len(entries)], file("evil", "x")))
			}
			return pushTampered(tarBytes(entries), bad)
		}
		return OverlayRef(push(baseEntries(), tamperBase), push(customEntries(), tamperCustom))
	}
	DescribeTable("refuses an overlay when a registry serves other content for one input",
		func(tamperBase, tamperCustom bool) {
			_, _, cache, err := prepareTree(overlayOf(tamperBase, tamperCustom))
			Expect(err).To(MatchError(ContainSubstring("error verifying sha256 checksum")))
			assertNoCacheEntry(cache)
		},
		Entry("the base", true, false),
		Entry("the custom image", false, true),
	)

	It("accepts an overlay from an honest registry", func() {
		_, _, _, err := prepareTree(overlayOf(false, false))
		Expect(err).NotTo(HaveOccurred())
	})

	// A reader of a tar stream takes io.EOF as the end of a complete archive.
	It("never ends a failed stream with an error that reads as the end", func() {
		rc := Extract(failingImage{err: fmt.Errorf("connection closed: %w", io.EOF)})
		defer func() { _ = rc.Close() }()
		_, err := tar.NewReader(rc).Next()
		Expect(err).To(MatchError(ContainSubstring("connection closed")))
		Expect(errors.Is(err, io.EOF)).To(BeFalse())
	})

	It("keeps whiteouts and the upper layer's entry", func() {
		img := imageOf(
			tarOf("a", "old", "gone", "x", "d/", "", "d/in", "x", "o/", "", "o/in", "x"),
			tarOf("a", "new", ".wh.gone", "", ".wh.d", "", "o", "file"))
		read := func(rc io.ReadCloser) map[string]string {
			defer func() { _ = rc.Close() }()
			got, err := readTar(rc)
			Expect(err).NotTo(HaveOccurred())
			return got
		}
		Expect(read(Extract(img))).To(Equal(map[string]string{"a": "new", "o": "file"}))
		Expect(read(Extract(img))).To(Equal(read(mutate.Extract(img))))
	})
})
