package files_test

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

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/jsonstore"
)

var _ = Describe("Staged files", func() {
	ctx := context.Background()
	var (
		f    *files.Service
		root string
	)
	BeforeEach(func() {
		root = GinkgoT().TempDir()
		blobs, err := blob.NewFS(filepath.Join(root, "blobs"))
		Expect(err).NotTo(HaveOccurred())
		// The most eager purge there is: it removes at once.
		ws, err := jsonstore.New(filepath.Join(root, "index"), blobs, jsonstore.Options{Admin: files.AdminPrincipal, BlobGrace: -1})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = ws.Close() })
		f = files.New(ws, files.WithBlobs(blobs), files.WithSpool(blob.NewFSSpool(filepath.Join(root, "blobs", "spool"))))
		Expect(f.EnsureHome(ctx, "alice")).To(Succeed())
	})
	age := func() {
		old := time.Now().Add(-48 * time.Hour)
		Expect(filepath.WalkDir(filepath.Join(root, "blobs"), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			return os.Chtimes(p, old, old)
		})).To(Succeed())
	}
	actor := workspace.Actor{Principal: "alice"}
	put := func(name, content string) string {
		abs, err := f.Abs("alice", name)
		Expect(err).NotTo(HaveOccurred())
		_, err = f.Store().Put(ctx, actor, abs, strings.NewReader(content), workspace.PutOptions{})
		Expect(err).NotTo(HaveOccurred())
		return abs
	}
	content := func(abs string) string {
		r, _, err := f.Store().Open(ctx, actor, abs)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = r.Close() }()
		b, err := io.ReadAll(r)
		Expect(err).NotTo(HaveOccurred())
		return string(b)
	}

	It("never touch a file of a person with the same bytes", func() {
		before := put("/before.txt", "same bytes")
		first, size, err := f.StageFile(ctx, strings.NewReader("same bytes"), 100)
		Expect(err).NotTo(HaveOccurred())
		Expect(size).To(Equal(int64(10)))
		second, _, err := f.StageFile(ctx, strings.NewReader("only staged"), 100)
		Expect(err).NotTo(HaveOccurred())
		// Written while the copy waits.
		during := put("/during.txt", "only staged")

		Expect(f.DeleteStaged(ctx, first)).To(Succeed())
		age()
		n, err := f.SweepStaged(ctx, files.StagedMaxAge)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(Equal(1))
		_, err = f.OpenStaged(ctx, second)
		Expect(err).To(MatchError(workspace.ErrNotFound))
		Expect(content(before)).To(Equal("same bytes"))
		Expect(content(during)).To(Equal("only staged"))
	})

	It("are swept at start and then again until the context ends", func() {
		key, _, err := f.StageFile(ctx, strings.NewReader("orphan"), 100)
		Expect(err).NotTo(HaveOccurred())
		age()
		run, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); f.RunStagedSweep(run) }()
		Eventually(func() error {
			r, err := f.OpenStaged(ctx, key)
			if err == nil {
				_ = r.Close()
			}
			return err
		}).Should(MatchError(workspace.ErrNotFound))
		cancel()
		Eventually(done).Should(BeClosed())
	})

	It("say that files are off", func() {
		off := files.Disabled("no")
		_, _, err := off.StageFile(ctx, strings.NewReader("a"), 3)
		Expect(err).To(MatchError(files.ErrUnavailable))
		_, err = off.OpenStaged(ctx, "x")
		Expect(err).To(MatchError(files.ErrUnavailable))
		Expect(off.DeleteStaged(ctx, "x")).To(MatchError(files.ErrUnavailable))
	})
})
