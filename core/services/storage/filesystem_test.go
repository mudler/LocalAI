package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing/iotest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("FilesystemStore", func() {
	var (
		ctx   = context.Background()
		root  string
		store *FilesystemStore
	)
	BeforeEach(func() {
		root = GinkgoT().TempDir()
		var err error
		store, err = NewFilesystemStore(root)
		Expect(err).NotTo(HaveOccurred())
	})
	read := func(key string) string {
		GinkgoHelper()
		r, err := store.Get(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = r.Close() }()
		b, err := io.ReadAll(r)
		Expect(err).NotTo(HaveOccurred())
		return string(b)
	}

	It("keeps the previous object when a write fails half way", func() {
		Expect(store.Put(ctx, "a/b", strings.NewReader("one"))).To(Succeed())
		broken := io.MultiReader(strings.NewReader("tw"), iotest.ErrReader(errors.New("cut")))
		Expect(store.Put(ctx, "a/b", broken)).To(MatchError(ContainSubstring("cut")))
		Expect(read("a/b")).To(Equal("one"))
		Expect(store.Put(ctx, "a/b", strings.NewReader("two"))).To(Succeed())
		Expect(read("a/b")).To(Equal("two"))
		Expect(os.ReadDir(filepath.Join(root, tmpDir))).To(BeEmpty())
	})

	It("never lists a write in progress, and removes an old one", func() {
		old, young := filepath.Join(root, tmpDir, "old"), filepath.Join(root, tmpDir, "young")
		Expect(os.MkdirAll(filepath.Dir(old), 0o750)).To(Succeed())
		for _, p := range []string{old, young} {
			Expect(os.WriteFile(p, []byte("x"), 0o600)).To(Succeed())
		}
		past := time.Now().Add(-2 * time.Hour)
		Expect(os.Chtimes(old, past, past)).To(Succeed())
		store.RemoveStaleTemp()
		Expect(old).NotTo(BeAnExistingFile())
		Expect(os.WriteFile(old, []byte("x"), 0o600)).To(Succeed())
		Expect(os.Chtimes(old, past, past)).To(Succeed())
		Expect(store.Put(ctx, "a", strings.NewReader("one"))).To(Succeed())
		Expect(store.List(ctx, "")).To(ConsistOf("a"))
		Expect(old).NotTo(BeAnExistingFile())
		Expect(young).To(BeAnExistingFile())
	})

	It("knows the free space of its disk", func() {
		Expect(store.FreeBytes()).To(BeNumerically(">", 0))
	})
})
