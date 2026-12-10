package files_test

import (
	"context"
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

var _ = Describe("Staged blobs", func() {
	ctx := context.Background()
	open := func(grace time.Duration) (*files.Service, blob.Store) {
		blobs, err := blob.NewFS(filepath.Join(GinkgoT().TempDir(), "blobs"))
		Expect(err).NotTo(HaveOccurred())
		ws, err := jsonstore.New(filepath.Join(GinkgoT().TempDir(), "index"), blobs, jsonstore.Options{Admin: files.AdminPrincipal, BlobGrace: grace})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = ws.Close() })
		return files.New(ws, files.WithBlobs(blobs)), blobs
	}
	has := func(b blob.Store, sha string) func() bool {
		return func() bool {
			ok, err := b.Exists(ctx, sha)
			Expect(err).NotTo(HaveOccurred())
			return ok
		}
	}

	It("keeps a blob until the last hold is released", func() {
		f, blobs := open(-1)
		sha, size, first, err := f.StageBlob(ctx, strings.NewReader("abc"), 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(size).To(Equal(int64(3)))
		_, _, second, err := f.StageBlob(ctx, strings.NewReader("abc"), 10)
		Expect(err).NotTo(HaveOccurred())
		third := f.HoldBlob(sha)
		first()
		first() // a release counts once
		second()
		Expect(has(blobs, sha)()).To(BeTrue())
		third()
		Expect(has(blobs, sha)()).To(BeFalse())
	})

	It("keeps a blob that was staged again while its removal waited", func() {
		f, blobs := open(50 * time.Millisecond)
		sha, _, release, err := f.StageBlob(ctx, strings.NewReader("abc"), 10)
		Expect(err).NotTo(HaveOccurred())
		release()
		_, _, again, err := f.StageBlob(ctx, strings.NewReader("abc"), 10)
		Expect(err).NotTo(HaveOccurred())
		Consistently(has(blobs, sha), 200*time.Millisecond).Should(BeTrue())
		again()
		Eventually(has(blobs, sha)).Should(BeFalse())
	})

	It("refuses more than the limit", func() {
		f, _ := open(-1)
		_, _, _, err := f.StageBlob(ctx, strings.NewReader("abcd"), 3)
		Expect(err).To(MatchError(workspace.ErrTooLarge))
	})

	It("says that files are off", func() {
		_, _, _, err := files.Disabled("no").StageBlob(ctx, strings.NewReader("a"), 3)
		Expect(err).To(MatchError(files.ErrUnavailable))
	})
})
