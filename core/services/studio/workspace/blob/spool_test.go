package blob_test

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

var _ = Describe("Spool", func() {
	ctx := context.Background()
	// age makes every file under dir two days old.
	age := func(dir string) {
		old := time.Now().Add(-48 * time.Hour)
		Expect(filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			return os.Chtimes(p, old, old)
		})).To(Succeed())
	}
	// files are the regular files under dir.
	files := func(dir string) (out []string) {
		Expect(filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				out = append(out, p)
			}
			return err
		})).To(Succeed())
		return out
	}
	write := func(p string) {
		Expect(os.MkdirAll(filepath.Dir(p), 0o700)).To(Succeed())
		Expect(os.WriteFile(p, []byte("keep"), 0o600)).To(Succeed())
	}
	read := func(s blob.Spool, key string) string {
		r, err := s.Open(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		defer func() { Expect(r.Close()).To(Succeed()) }()
		b, err := io.ReadAll(r)
		Expect(err).NotTo(HaveOccurred())
		_, err = r.Seek(0, io.SeekStart)
		Expect(err).NotTo(HaveOccurred())
		again, err := io.ReadAll(r)
		Expect(err).NotTo(HaveOccurred())
		Expect(again).To(Equal(b))
		return string(b)
	}

	type backend struct {
		open func() blob.Spool // another frontend on the same storage
		// entries is the folder of the entries; outside are files of the
		// same storage that a sweep must not touch.
		entries string
		outside []string
		root    string
	}
	backends := map[string]func() backend{
		"a shared folder": func() backend {
			root := GinkgoT().TempDir()
			dir := filepath.Join(root, "blobs", "spool")
			return backend{root: root, entries: dir,
				open:    func() blob.Spool { return blob.NewFSSpool(dir) },
				outside: []string{filepath.Join(root, "blobs", "ab", "cd", strings.Repeat("a", 64)), filepath.Join(root, "blobs", ".volume-id"), filepath.Join(dir, "notes.txt")}}
		},
		"an object store": func() backend {
			root := GinkgoT().TempDir()
			objects, err := storage.NewFilesystemStore(filepath.Join(root, "objects"))
			Expect(err).NotTo(HaveOccurred())
			return backend{root: root, entries: filepath.Join(root, "objects", "workspace", "spool"),
				open:    func() blob.Spool { return blob.NewObjectSpool(objects, filepath.Join(root, "cache")) },
				outside: []string{filepath.Join(root, "objects", "workspace", "blobs", strings.Repeat("a", 64)), filepath.Join(root, "objects", "workspace", "spoolother"), filepath.Join(root, "objects", "workspace", "spool", "notes.txt")}}
		},
	}

	for name, setup := range backends {
		Describe("on "+name, func() {
			var b backend
			var s blob.Spool
			BeforeEach(func() { b = setup(); s = b.open() })

			It("keeps each copy under its own key until it is deleted", func() {
				one, size, err := s.Put(ctx, strings.NewReader("same"), 10)
				Expect(err).NotTo(HaveOccurred())
				Expect(size).To(Equal(int64(4)))
				two, _, err := s.Put(ctx, strings.NewReader("same"), 10)
				Expect(err).NotTo(HaveOccurred())
				Expect(two).NotTo(Equal(one))
				// Another frontend reads and deletes it.
				other := b.open()
				Expect(read(other, one)).To(Equal("same"))
				Expect(other.Delete(ctx, one)).To(Succeed())
				Expect(other.Delete(ctx, one)).To(Succeed())
				_, err = s.Open(ctx, one)
				Expect(err).To(MatchError(workspace.ErrNotFound))
				Expect(read(s, two)).To(Equal("same"))
			})

			It("streams the start of a copy without a local copy of it", func() {
				key, _, err := s.Put(ctx, strings.NewReader("<!DOCTYPE html>"+strings.Repeat("a", 1<<20)), 0)
				Expect(err).NotTo(HaveOccurred())
				before := files(b.root)
				r, err := b.open().Stream(ctx, key)
				Expect(err).NotTo(HaveOccurred())
				head := make([]byte, 5)
				_, err = io.ReadFull(r, head)
				Expect(err).NotTo(HaveOccurred())
				Expect(string(head)).To(Equal("<!DOC"))
				Expect(files(b.root)).To(Equal(before))
				Expect(r.Close()).To(Succeed())
				Expect(s.Delete(ctx, key)).To(Succeed())
				for _, gone := range []string{key, "notes.txt"} {
					_, err = s.Stream(ctx, gone)
					Expect(err).To(MatchError(workspace.ErrNotFound))
				}
			})

			It("keeps nothing of a file over the limit", func() {
				_, _, err := s.Put(ctx, strings.NewReader("abcd"), 3)
				Expect(err).To(MatchError(workspace.ErrTooLarge))
				left, _ := os.ReadDir(b.entries)
				Expect(left).To(BeEmpty())
			})

			It("reaches nothing by a key it did not make", func() {
				for _, p := range b.outside {
					write(p)
				}
				for _, key := range []string{"", "notes.txt", "..", "../blobs/.volume-id", "../" + strings.Repeat("a", 64)} {
					_, err := s.Open(ctx, key)
					Expect(err).To(MatchError(workspace.ErrNotFound), key)
					Expect(s.Delete(ctx, key)).To(Succeed(), key)
				}
				for _, p := range b.outside {
					Expect(p).To(BeARegularFile())
				}
			})

			It("sweeps old copies only, and nothing outside the spool", func() {
				old, _, err := s.Put(ctx, strings.NewReader("old"), 10)
				Expect(err).NotTo(HaveOccurred())
				for _, p := range b.outside {
					write(p)
				}
				age(b.root)
				fresh, _, err := s.Put(ctx, strings.NewReader("fresh"), 10)
				Expect(err).NotTo(HaveOccurred())
				n, err := b.open().Sweep(ctx, 24*time.Hour)
				Expect(err).NotTo(HaveOccurred())
				Expect(n).To(Equal(1))
				_, err = s.Open(ctx, old)
				Expect(err).To(MatchError(workspace.ErrNotFound))
				Expect(read(s, fresh)).To(Equal("fresh"))
				for _, p := range b.outside {
					Expect(p).To(BeARegularFile())
				}
			})

			It("sweeps a spool that was never used", func() {
				n, err := s.Sweep(ctx, time.Hour)
				Expect(err).NotTo(HaveOccurred())
				Expect(n).To(BeZero())
			})
		})
	}
})
