// SPDX-License-Identifier: MIT

//go:build linux

package gvisor

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/ociimage"
)

// copyAsBackup copies src as a data backup and restore of the host do: only
// folders and regular files, which lose their modes.
func copyAsBackup(src, dst string) {
	Expect(filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		case d.Type().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dst, rel), b, 0o600)
		}
		return nil
	})).To(Succeed())
}

var _ = Describe("saved images", func() {
	newLayout := func() (string, string) {
		raw, err := io.ReadAll(tarOf(
			entry{h: tar.Header{Name: "usr/bin/tool", Typeflag: tar.TypeReg, Mode: 0o755}, body: "#!/bin/sh\n"},
			entry{h: tar.Header{Name: "bin", Typeflag: tar.TypeSymlink, Linkname: "usr/bin", Mode: 0o777}},
		))
		Expect(err).NotTo(HaveOccurred())
		layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil })
		Expect(err).NotTo(HaveOccurred())
		img, err := mutate.AppendLayers(empty.Image, layer)
		Expect(err).NotTo(HaveOccurred())
		dir := GinkgoT().TempDir()
		p, err := layout.Write(dir, empty.Index)
		Expect(err).NotTo(HaveOccurred())
		Expect(p.AppendImage(img)).To(Succeed())
		d, err := img.Digest()
		Expect(err).NotTo(HaveOccurred())
		return dir, ociimage.LayoutPrefix + dir + "@" + d.String()
	}
	backend := func(root string) *Backend {
		return &Backend{opts: Options{CacheDir: filepath.Join(root, "images"), UnpackDir: filepath.Join(root, "unpacked")}}
	}
	bootable := func(root string) {
		GinkgoHelper()
		target, err := os.Readlink(filepath.Join(root, "bin"))
		Expect(err).NotTo(HaveOccurred())
		Expect(target).To(Equal("usr/bin"))
		st, err := os.Stat(filepath.Join(root, "bin", "tool"))
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Mode().Perm()).To(Equal(os.FileMode(0o755)))
	}

	It("unpacks a restored image again, with its links and modes and without its source", func() {
		source, ref := newLayout()
		old := GinkgoT().TempDir()
		img, err := backend(old).image(context.Background(), ref)
		Expect(err).NotTo(HaveOccurred())
		bootable(img.Root)

		restored := GinkgoT().TempDir()
		copyAsBackup(filepath.Join(old, "images"), filepath.Join(restored, "images"))
		Expect(os.RemoveAll(source)).To(Succeed())
		b := backend(restored)
		Expect(b.ImageCached(context.Background(), ref)).To(BeTrue())
		got, err := b.image(context.Background(), ref)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Root).To(HavePrefix(filepath.Join(restored, "unpacked")))
		bootable(got.Root)

		Expect(b.ForgetImage(context.Background(), ref)).To(Succeed())
		Expect(b.ImageCached(context.Background(), ref)).To(BeFalse())
		Expect(got.Root).NotTo(BeADirectory())
	})

	It("pulls again an image that has a tree and no archive", func() {
		_, ref := newLayout()
		root := GinkgoT().TempDir()
		b := backend(root)
		img, err := b.image(context.Background(), ref)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Remove(filepath.Join(root, "images", filepath.Base(filepath.Dir(img.Root)), archiveName))).To(Succeed())
		Expect(b.ImageCached(context.Background(), ref)).To(BeFalse())
		_, err = b.image(context.Background(), ref)
		Expect(err).NotTo(HaveOccurred())
		Expect(b.ImageCached(context.Background(), ref)).To(BeTrue())
	})
})
