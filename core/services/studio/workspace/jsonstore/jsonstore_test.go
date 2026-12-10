package jsonstore_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/jsonstore"
	"github.com/mudler/LocalAI/core/services/studio/workspace/wstest"
)

func TestJSONStore(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workspace JSON Store Suite")
}

// openStore opens a store on dir, with blobs in the same folder, and closes it
// with DeferCleanup.
func openStore(dir string, o jsonstore.Options) *jsonstore.Store {
	GinkgoHelper()
	blobs, err := blob.NewFS(filepath.Join(dir, "blobs"))
	Expect(err).ToNot(HaveOccurred())
	o.Admin = wstest.Admin
	s, err := jsonstore.New(filepath.Join(dir, "index"), blobs, o)
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() { _ = s.Close() })
	return s
}

var _ = Describe("The JSON store", func() {
	Describe("on a folder meets the contract", func() {
		wstest.RunStoreSuite(func() workspace.Store {
			return openStore(GinkgoT().TempDir(), jsonstore.Options{})
		})
	})

	Describe("in memory meets the contract", func() {
		wstest.RunStoreSuite(func() workspace.Store {
			blobs, err := blob.NewFS(GinkgoT().TempDir())
			Expect(err).ToNot(HaveOccurred())
			s, err := jsonstore.New("", blobs, jsonstore.Options{Admin: wstest.Admin})
			Expect(err).ToNot(HaveOccurred())
			return s
		})
	})

	Describe("purge frees blob bytes", func() {
		for _, kind := range []string{"fs", "objectstore"} {
			Describe("on the "+kind+" blob store", func() {
				newBlobs := func() blob.Store {
					if kind == "fs" {
						b, err := blob.NewFS(GinkgoT().TempDir())
						Expect(err).ToNot(HaveOccurred())
						return b
					}
					objects, err := storage.NewFilesystemStore(GinkgoT().TempDir())
					Expect(err).ToNot(HaveOccurred())
					return blob.NewObjectStore(objects, GinkgoT().TempDir())
				}
				wstest.RunPurgeBlobs(func() (workspace.Store, blob.Store) {
					blobs := newBlobs()
					s, err := jsonstore.New(filepath.Join(GinkgoT().TempDir(), "index"), blobs, jsonstore.Options{Admin: wstest.Admin, BlobGrace: -1})
					Expect(err).ToNot(HaveOccurred())
					DeferCleanup(func() { _ = s.Close() })
					return s, blobs
				})
			})
		}
	})

	It("a purge survives a restart and keeps the log usable", func() {
		dir := GinkgoT().TempDir()
		ctx := context.Background()
		s := openStore(dir, jsonstore.Options{BlobGrace: -1})
		for _, p := range []string{"/a.txt", "/b.txt"} {
			_, err := s.Put(ctx, wstest.AdminActor, p, strings.NewReader(p), workspace.PutOptions{})
			Expect(err).ToNot(HaveOccurred())
		}
		Expect(s.Delete(ctx, wstest.AdminActor, "/a.txt")).To(Succeed())
		res, err := s.PurgeAll(ctx, wstest.AdminActor, "/", false)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Files).To(Equal(1))
		_, err = s.Put(ctx, wstest.AdminActor, "/c.txt", strings.NewReader("c"), workspace.PutOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Close()).To(Succeed())

		again := openStore(dir, jsonstore.Options{BlobGrace: -1})
		Expect(wstest.Tree(again)).To(Equal(map[string]string{"/b.txt": "/b.txt", "/c.txt": "c"}))
		hist, err := again.History(ctx, wstest.AdminActor, workspace.HistoryQuery{})
		Expect(err).ToNot(HaveOccurred())
		Expect(hist).To(HaveLen(2), "the purged file left its change sets behind or the others were lost")
	})

	It("a prune of old versions survives a restart", func() {
		dir := GinkgoT().TempDir()
		ctx := context.Background()
		s := openStore(dir, jsonstore.Options{BlobGrace: -1})
		for i := 0; i < 8; i++ {
			_, err := s.Put(ctx, wstest.AdminActor, "/a.txt", strings.NewReader(fmt.Sprint("v", i)), workspace.PutOptions{Overwrite: true})
			Expect(err).ToNot(HaveOccurred())
		}
		n, err := s.PruneVersions(ctx, wstest.AdminActor, "/a.txt", 2)
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(5))
		_, err = s.Put(ctx, wstest.AdminActor, "/b.txt", strings.NewReader("b"), workspace.PutOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Close()).To(Succeed())

		again := openStore(dir, jsonstore.Options{BlobGrace: -1})
		Expect(wstest.Tree(again)).To(Equal(map[string]string{"/a.txt": "v7", "/b.txt": "b"}))
		hist, err := again.History(ctx, wstest.AdminActor, workspace.HistoryQuery{})
		Expect(err).ToNot(HaveOccurred())
		Expect(hist).To(HaveLen(4), "the create, two kept writes and the other file")
	})

	It("a file over the limit is refused and leaves nothing", func() {
		s := openStore(GinkgoT().TempDir(), jsonstore.Options{MaxFileSize: 10})
		_, err := s.Put(context.Background(), wstest.AdminActor, "/big.txt", strings.NewReader(strings.Repeat("x", 100)), workspace.PutOptions{})
		Expect(err).To(MatchError(workspace.ErrTooLarge), "Put over the limit")
		_, err = s.Stat(context.Background(), wstest.AdminActor, "/big.txt")
		Expect(err).To(MatchError(workspace.ErrNotFound), "the refused file exists")
	})

	// A restart keeps the files, the trash and the history: the index folder and
	// the blob folder are all there is.
	It("files survive reopening the folder", func() {
		dir := GinkgoT().TempDir()
		ctx := context.Background()
		first := openStore(dir, jsonstore.Options{})
		wstest.MustPut(first, wstest.AdminActor, "/Docs/kept.txt", "still here")
		Expect(first.Delete(ctx, wstest.AdminActor, "/Docs/kept.txt")).To(Succeed())
		wstest.MustPut(first, wstest.AdminActor, "/Docs/other.txt", "me too")
		Expect(first.Grant(ctx, wstest.AdminActor, "user:alice", "/Docs", workspace.ModeRead)).To(Succeed())
		Expect(first.Close()).To(Succeed())

		second := openStore(dir, jsonstore.Options{})
		Expect(wstest.MustRead(second, wstest.AdminActor, "/Docs/other.txt")).To(Equal("me too"), "after reopening, other.txt")
		Expect(wstest.MustRead(second, wstest.Alice, "/Docs/other.txt")).To(Equal("me too"), "after reopening, alice reads: the grant was lost")
		hist, err := second.History(ctx, wstest.AdminActor, workspace.HistoryQuery{Path: "/Docs", Limit: 10})
		Expect(err).ToNot(HaveOccurred())
		var deleteRev int64
		for _, cs := range hist {
			for _, op := range cs.Ops {
				if op.Kind == workspace.OpDelete {
					deleteRev = cs.Rev
				}
			}
		}
		Expect(deleteRev).ToNot(BeZero(), "the delete is not in the history after reopening: %+v", hist)
		_, _, err = second.Undo(ctx, wstest.AdminActor, deleteRev, workspace.UndoOptions{})
		Expect(err).ToNot(HaveOccurred(), "undo after reopening")
		Expect(wstest.MustRead(second, wstest.AdminActor, "/Docs/kept.txt")).To(Equal("still here"), "after the undo, kept.txt")
	})

	// The mode data and the page mark are part of the grant that the log
	// keeps; read and write keep the numbers they always had.
	It("data grants and the page mark survive reopening the folder", func() {
		dir := GinkgoT().TempDir()
		ctx := context.Background()
		first := openStore(dir, jsonstore.Options{})
		wstest.MustPut(first, wstest.AdminActor, "/Docs/index.html", "<p>x</p>")
		Expect(first.GrantPage(ctx, wstest.AdminActor, "user:alice", "/Docs", workspace.ModeData)).To(Succeed())
		Expect(first.Grant(ctx, wstest.AdminActor, "user:bob", "/Docs", workspace.ModeWrite)).To(Succeed())
		Expect(first.Close()).To(Succeed())

		second := openStore(dir, jsonstore.Options{})
		got, err := second.Grants(ctx, wstest.AdminActor, "/Docs")
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(ConsistOf(
			workspace.Grant{Principal: "user:alice", Mode: workspace.ModeData, Page: true},
			workspace.Grant{Principal: "user:bob", Mode: workspace.ModeWrite}))
		_, err = second.Put(ctx, wstest.Alice, "/Docs/index.html", strings.NewReader("x"), workspace.PutOptions{Overwrite: true})
		Expect(err).To(MatchError(workspace.ErrReadOnly), "the data grant still narrows the writes")
		Expect(second.Revoke(ctx, wstest.AdminActor, "user:alice", "/Docs")).To(Succeed())
		Expect(second.Close()).To(Succeed())

		third := openStore(dir, jsonstore.Options{})
		got, err = third.Grants(ctx, wstest.AdminActor, "/Docs")
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(ConsistOf(workspace.Grant{Principal: "user:bob", Mode: workspace.ModeWrite}))
	})

	// A crash can cut the last record of the log. The store drops that record,
	// keeps a copy of the damaged log, and opens with everything before it.
	It("a torn last record is dropped", func() {
		dir := GinkgoT().TempDir()
		first := openStore(dir, jsonstore.Options{})
		wstest.MustPut(first, wstest.AdminActor, "/a.txt", "one")
		wstest.MustPut(first, wstest.AdminActor, "/b.txt", "two")
		Expect(first.Close()).To(Succeed())
		logPath := filepath.Join(dir, "index", "index.log")
		raw, err := os.ReadFile(logPath)
		Expect(err).ToNot(HaveOccurred())
		Expect(os.WriteFile(logPath, raw[:len(raw)-20], 0o600)).To(Succeed())

		second := openStore(dir, jsonstore.Options{})
		Expect(wstest.MustRead(second, wstest.AdminActor, "/a.txt")).To(Equal("one"))
		_, err = second.Stat(context.Background(), wstest.AdminActor, "/b.txt")
		Expect(err).To(MatchError(workspace.ErrNotFound), "the cut write is visible")
		damaged, _ := filepath.Glob(logPath + ".damaged-*")
		Expect(damaged).To(HaveLen(1), "damaged copies")
		// The store writes on after the cut and a third start sees all of it.
		wstest.MustPut(second, wstest.AdminActor, "/c.txt", "three")
		Expect(second.Close()).To(Succeed())
		third := openStore(dir, jsonstore.Options{})
		Expect(wstest.MustRead(third, wstest.AdminActor, "/c.txt")).To(Equal("three"))
	})

	It("a folder open twice in one process is refused", func() {
		dir := GinkgoT().TempDir()
		first := openStore(dir, jsonstore.Options{})
		blobs, err := blob.NewFS(filepath.Join(dir, "blobs"))
		Expect(err).ToNot(HaveOccurred())
		_, err = jsonstore.New(filepath.Join(dir, "index"), blobs, jsonstore.Options{})
		Expect(err).To(HaveOccurred(), "a second store on the same folder opened")
		Expect(first.Close()).To(Succeed())
		again, err := jsonstore.New(filepath.Join(dir, "index"), blobs, jsonstore.Options{})
		Expect(err).ToNot(HaveOccurred(), "reopen after close")
		_ = again.Close()
	})

	// The log is folded into a snapshot when it grows. A restart reads the
	// snapshot and the rest of the log, and a log that a crash left whole after
	// the snapshot was written does not apply twice.
	It("the log is folded into a snapshot", func() {
		dir := GinkgoT().TempDir()
		first := openStore(dir, jsonstore.Options{CompactAt: 2000})
		for i := range 30 {
			wstest.MustPut(first, wstest.AdminActor, "/f"+strings.Repeat("x", i)+".txt", "body")
		}
		Expect(first.Close()).To(Succeed())
		index := filepath.Join(dir, "index")
		_, err := os.Stat(filepath.Join(index, "index.json"))
		Expect(err).ToNot(HaveOccurred(), "no snapshot after many writes")
		log, err := os.ReadFile(filepath.Join(index, "index.log"))
		Expect(err).ToNot(HaveOccurred())
		Expect(len(log)).To(BeNumerically("<=", 4000), "the log should have been folded")

		second := openStore(dir, jsonstore.Options{CompactAt: 2000})
		Expect(wstest.Tree(second)).To(HaveLen(30), "files after reopening")
		hist, err := second.History(context.Background(), wstest.AdminActor, workspace.HistoryQuery{Limit: 100})
		Expect(err).ToNot(HaveOccurred())
		Expect(hist).To(HaveLen(30), "history change sets")
		// A log written before the snapshot (a crash between the two steps) is skipped.
		Expect(second.Close()).To(Succeed())
		Expect(os.WriteFile(filepath.Join(index, "index.log"), log, 0o600)).To(Succeed())
		third := openStore(dir, jsonstore.Options{CompactAt: 2000})
		Expect(wstest.Tree(third)).To(HaveLen(30), "files after replaying a stale log")
	})
})

var _ = Describe("The JSON store releases staged blobs", func() {
	wstest.RunReleaseSuite(func() (workspace.Store, blob.Store) {
		blobs, err := blob.NewFS(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		s, err := jsonstore.New(filepath.Join(GinkgoT().TempDir(), "index"), blobs, jsonstore.Options{Admin: wstest.Admin, BlobGrace: -1})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = s.Close() })
		return s, blobs
	})
})
