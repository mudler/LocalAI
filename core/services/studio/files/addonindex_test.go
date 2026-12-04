package files_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/extract/extracttest"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/textindex"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/gormstore"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// The text index finds documents by what they say. Its hits and its count of
// documents still being read must leave out the skills of an add-on the user
// may not use, as the store does.
var _ = Describe("the text index on the skills of a refused add-on", func() {
	ctx := context.Background()
	var (
		f  *files.Service
		ix *textindex.Indexer
		b  *toolBox
	)
	BeforeEach(func() {
		access := func(_ context.Context, _, addonID string) (bool, error) { return addonID == "a", nil }
		dsn := "file:" + filepath.Join(GinkgoT().TempDir(), "ws.db") + "?_busy_timeout=5000&_txlock=immediate"
		db, err := sqlitedb.Open(dsn, &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			if raw, err := db.DB(); err == nil {
				_ = raw.Close()
			}
		})
		blobs, err := blob.NewFS(filepath.Join(GinkgoT().TempDir(), "blobs"))
		Expect(err).NotTo(HaveOccurred())
		ws, err := gormstore.New(db, blobs, gormstore.Options{Admin: files.AdminPrincipal, Gate: files.AddonSkillsGate(access)})
		Expect(err).NotTo(HaveOccurred())
		st, err := textindex.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		f = files.New(ws, files.WithAddonAccess(access))
		ix = textindex.New(textindex.Options{Store: st, Workspace: ws, Admin: workspace.Actor{Principal: files.AdminPrincipal}})
		f.SetTextIndex(ix)
		b = newToolBox(f, "alice", "c1")
	})
	// sync gives the add-on id n documents and queues them for the index.
	sync := func(id string, n int) {
		GinkgoHelper()
		tree := fstest.MapFS{"s/SKILL.md": {Data: []byte(skillMD("s", "S"))}}
		for i := range n {
			tree[fmt.Sprintf("s/references/doc%02d.pdf", i)] = &fstest.MapFile{Data: extracttest.TextPDF("zebra notes of " + id)}
		}
		Expect(f.SyncAddonSkills(ctx, id, tree)).To(Succeed())
		admin := workspace.Actor{Principal: files.AdminPrincipal}
		for i := range n {
			node, err := f.Store().Stat(ctx, admin, fmt.Sprintf("%s/%s/s/references/doc%02d.pdf", files.AddonSkillsPath, id, i))
			Expect(err).NotTo(HaveOccurred())
			f.Written(ctx, node, files.AdminPrincipal)
		}
	}

	It("finds the documents of an allowed add-on only", func() {
		sync("a", 1)
		sync("b", 1)
		Expect(ix.Pass(ctx)).To(Succeed())
		got, err := b.run("search_files", map[string]any{"query": "zebra", "path": "/workspace/shared-addon-skills"})
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(ContainSubstring("zebra notes of a"))
		Expect(got).NotTo(ContainSubstring("of b"))
		Expect(got).NotTo(ContainSubstring("/b/"))
	})

	It("does not count the waiting documents of a refused add-on", func() {
		sync("a", 3)
		sync("b", 55)
		got, err := b.run("search_files", map[string]any{"query": "zebra", "path": "/workspace/shared-addon-skills"})
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HavePrefix("Nothing found yet: 3 files are still being indexed."))
		Expect(strings.Count(got, "\n")).To(BeNumerically("<=", 1))
	})

	It("counts the waiting documents of refused add-ons only below the search root", func() {
		sync("a", 0)
		sync("b", 0)
		// The documents waiting below each path.
		st := pendingCounts{n: map[string]int{
			"/":                            60,
			files.AddonSkillsPath:          53,
			files.AddonSkillsPath + "/a":   3,
			files.AddonSkillsPath + "/a/s": 3,
			files.AddonSkillsPath + "/b":   50,
		}}
		alice := files.UserActor("alice")
		count := func(root string) int {
			return files.UncheckedPending(f, ctx, st, alice, root, nil, st.n[root])
		}
		Expect(count("/")).To(Equal(10), "a root that holds the layer")
		Expect(count(files.AddonSkillsPath)).To(Equal(3))
		Expect(count(files.AddonSkillsPath+"/a/s")).To(Equal(3), "a root inside an allowed add-on")
		Expect(files.UncheckedPending(f, ctx, st, workspace.Actor{Principal: files.AdminPrincipal}, "/", nil, 60)).To(Equal(60))
	})
})

// pendingCounts is a text index store that only counts the waiting
// documents at or below a path.
type pendingCounts struct {
	textindex.Store
	n map[string]int
}

func (p pendingCounts) CountPending(_ context.Context, prefix string) (int, error) {
	return p.n[prefix], nil
}
