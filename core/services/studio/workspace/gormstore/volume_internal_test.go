package gormstore

import (
	"context"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

var _ = Describe("VerifyBlobVolume", func() {
	ctx := context.Background()
	var (
		db   *gorm.DB
		root string
	)
	// node opens a store the way one frontend would. SQLite stands in for
	// PostgreSQL, so the shared-filesystem mode is switched on by hand.
	node := func(dir string) *Workspace {
		GinkgoHelper()
		fs, err := blob.NewFS(dir)
		Expect(err).ToNot(HaveOccurred())
		s, err := New(db, fs, Options{Admin: "admin"})
		Expect(err).ToNot(HaveOccurred())
		s.sharedFilesystem = true
		return s
	}

	BeforeEach(func() {
		var err error
		db, err = auth.OpenSQLiteFile(filepath.Join(GinkgoT().TempDir(), "ws.db"))
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if raw, err := db.DB(); err == nil {
				_ = raw.Close()
			}
		})
		root = filepath.Join(GinkgoT().TempDir(), "blobs")
	})

	It("names a new volume and accepts it again on every node that mounts it", func() {
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
	})

	It("refuses a node whose blob folder is another volume", func() {
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
		other := node(filepath.Join(GinkgoT().TempDir(), "other"))
		Expect(other.VerifyBlobVolume(ctx)).To(MatchError(ErrVolumeMismatch))
	})

	It("refuses a node whose folder has another identity", func() {
		first := node(filepath.Join(GinkgoT().TempDir(), "a"))
		Expect(first.VerifyBlobVolume(ctx)).To(Succeed())
		// A second volume that was named before it met this database.
		second := node(filepath.Join(GinkgoT().TempDir(), "b"))
		vol := second.blobs.(blob.Volume)
		Expect(vol.WriteVolumeID(ctx, "someone-else")).To(Succeed())
		Expect(second.VerifyBlobVolume(ctx)).To(MatchError(ErrVolumeMismatch))
	})

	It("adopts the identity of a volume when the database has none", func() {
		fs, err := blob.NewFS(root)
		Expect(err).ToNot(HaveOccurred())
		Expect(fs.(blob.Volume).WriteVolumeID(ctx, "kept")).To(Succeed())
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
		id, err := node(root).volumeID(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(id).To(Equal("kept"))
	})

	It("does nothing without a shared filesystem", func() {
		s := node(root)
		s.sharedFilesystem = false
		Expect(s.VerifyBlobVolume(ctx)).To(Succeed())
		id, err := s.volumeID(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(id).To(BeEmpty())
	})

	objectNodeWith := func(o Options) *Workspace {
		GinkgoHelper()
		obj, err := storage.NewFilesystemStore(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		o.Admin = "admin"
		s, err := New(db, blob.NewObjectStore(obj, GinkgoT().TempDir()), o)
		Expect(err).ToNot(HaveOccurred())
		return s
	}
	objectNode := func() *Workspace { return objectNodeWith(Options{}) }
	backend := func() string {
		GinkgoHelper()
		v, err := node(root).metaValue(ctx, backendKey)
		Expect(err).ToNot(HaveOccurred())
		return v
	}
	// readOnlyMeta makes every later write to studio_ws_meta fail, so a check
	// that writes there fails too.
	readOnlyMeta := func() {
		GinkgoHelper()
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			Expect(db.Exec(`CREATE TRIGGER meta_ro_` + op + ` BEFORE ` + op + ` ON studio_ws_meta BEGIN SELECT RAISE(ABORT, 'meta is read-only'); END`).Error).To(Succeed())
		}
	}

	It("records and accepts matching object-store nodes without writing blob_volume", func() {
		Expect(objectNode().VerifyBlobVolume(ctx)).To(Succeed())
		Expect(objectNode().VerifyBlobVolume(ctx)).To(Succeed())
		id, err := objectNode().volumeID(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(id).To(BeEmpty())
	})

	It("refuses an object-store node when the database uses filesystem", func() {
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
		Expect(objectNode().VerifyBlobVolume(ctx)).To(MatchError(ErrBackendMismatch))
	})

	It("refuses a filesystem node when the database uses object store", func() {
		Expect(objectNode().VerifyBlobVolume(ctx)).To(Succeed())
		Expect(node(root).VerifyBlobVolume(ctx)).To(MatchError(ErrBackendMismatch))
		id, err := objectNode().volumeID(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(id).To(BeEmpty())
	})

	It("refuses an object-store node on a database that only has a legacy blob_volume marker", func() {
		s := objectNode()
		_, err := s.db.ExecContext(ctx, `INSERT INTO studio_ws_meta (key, value) VALUES (?, ?)`, volumeKey, "legacy-vol")
		Expect(err).ToNot(HaveOccurred())
		Expect(s.VerifyBlobVolume(ctx)).To(MatchError(ErrBackendMismatch))
	})

	It("only reads the database when the backend is unchanged", func() {
		Expect(objectNode().VerifyBlobVolume(ctx)).To(Succeed())
		// Opened first: New runs the schema setup, which is not under test.
		again := objectNode()
		readOnlyMeta()
		Expect(again.VerifyBlobVolume(ctx)).To(Succeed())
	})

	It("only reads the database on a shared filesystem that is unchanged", func() {
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
		again := node(root)
		readOnlyMeta()
		Expect(again.VerifyBlobVolume(ctx)).To(Succeed())
	})

	It("accepts a planned switch to the backend that the setting names", func() {
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
		Expect(objectNodeWith(Options{AcceptBlobBackend: BlobBackendObjectStore}).VerifyBlobVolume(ctx)).To(Succeed())
		Expect(backend()).To(Equal(BlobBackendObjectStore))
		id, err := objectNode().volumeID(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(id).To(BeEmpty())
		// The record is changed once: other nodes then pass without the
		// setting, and the old backend is refused.
		Expect(objectNode().VerifyBlobVolume(ctx)).To(Succeed())
		Expect(node(root).VerifyBlobVolume(ctx)).To(MatchError(ErrBackendMismatch))
	})

	It("names a new blob folder after a switch back to the filesystem", func() {
		Expect(objectNode().VerifyBlobVolume(ctx)).To(Succeed())
		// The identity of a folder used before the database moved to S3.
		Expect(db.Exec(`INSERT INTO studio_ws_meta (key, value) VALUES (?, ?)`, volumeKey, "stale").Error).To(Succeed())
		fs, err := blob.NewFS(root)
		Expect(err).ToNot(HaveOccurred())
		s, err := New(db, fs, Options{Admin: "admin", AcceptBlobBackend: BlobBackendFilesystem})
		Expect(err).ToNot(HaveOccurred())
		s.sharedFilesystem = true
		Expect(s.VerifyBlobVolume(ctx)).To(Succeed())
		Expect(backend()).To(Equal(BlobBackendFilesystem))
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
	})

	It("ignores a setting that names a backend this node does not use", func() {
		Expect(node(root).VerifyBlobVolume(ctx)).To(Succeed())
		Expect(objectNodeWith(Options{AcceptBlobBackend: BlobBackendFilesystem}).VerifyBlobVolume(ctx)).To(MatchError(ErrBackendMismatch))
		Expect(backend()).To(Equal(BlobBackendFilesystem))
	})

	It("accepts a switch from a database that only has a legacy blob_volume marker", func() {
		s := objectNodeWith(Options{AcceptBlobBackend: BlobBackendObjectStore})
		_, err := s.db.ExecContext(ctx, `INSERT INTO studio_ws_meta (key, value) VALUES (?, ?)`, volumeKey, "legacy-vol")
		Expect(err).ToNot(HaveOccurred())
		Expect(s.VerifyBlobVolume(ctx)).To(Succeed())
		Expect(backend()).To(Equal(BlobBackendObjectStore))
	})
})
