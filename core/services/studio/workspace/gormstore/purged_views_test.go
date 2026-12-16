// SPDX-License-Identifier: MIT

package gormstore_test

import (
	"context"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/gormstore"
	"github.com/mudler/LocalAI/core/services/studio/workspace/wstest"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("A purge that cannot be placed", func() {
	It("counts for every view", func() {
		ctx := context.Background()
		db, err := sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "ws.db")+"?_txlock=immediate", &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		raw, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = raw.Close() })
		blobs, err := blob.NewFS(filepath.Join(GinkgoT().TempDir(), "blobs"))
		Expect(err).ToNot(HaveOccurred())
		s, err := gormstore.New(db, blobs, gormstore.Options{Admin: wstest.Admin})
		Expect(err).ToNot(HaveOccurred())

		for _, p := range []string{"/a/f.txt", "/b/g.txt"} {
			_, err := s.Put(ctx, wstest.AdminActor, p, strings.NewReader("x"), workspace.PutOptions{})
			Expect(err).ToNot(HaveOccurred())
		}
		view := func() workspace.View {
			v, err := s.View(ctx, wstest.AdminActor, []workspace.MountRequest{{Path: "/b", At: "b", Mode: workspace.ModeRead}})
			Expect(err).ToNot(HaveOccurred())
			return v
		}
		base, err := s.Materialize(ctx, view(), GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		key := workspace.ViewKey(view())
		Expect(s.Delete(ctx, wstest.AdminActor, "/a/f.txt")).To(Succeed())
		// A journal that no longer says where the folder of the file was.
		Expect(db.Exec(`UPDATE studio_ws_journal SET old_parent = NULL, new_parent = NULL WHERE node_id = (SELECT id FROM studio_ws_nodes WHERE name = 'a')`).Error).To(Succeed())
		_, err = s.PurgeAll(ctx, wstest.AdminActor, "/a", false)
		Expect(err).ToNot(HaveOccurred())

		d, err := s.ViewDelta(ctx, view(), base, 100)
		Expect(err).ToNot(HaveOccurred())
		Expect(d.Truncated).To(BeTrue())
		Expect(workspace.ViewKey(view())).ToNot(Equal(key))
	})
})
