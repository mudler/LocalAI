package skills

import (
	"context"
	"path/filepath"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/gormstore"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// listOnly hides the folder walker of a store, so Resolve walks with one List
// for each folder.
type listOnly struct{ workspace.Store }

// countingStore keeps the folder walker and counts the folders listed by List.
type countingStore struct {
	*gormstore.Workspace
	mu     sync.Mutex
	listed []string
}

func (c *countingStore) List(ctx context.Context, a workspace.Actor, p string) ([]workspace.Node, error) {
	c.mu.Lock()
	c.listed = append(c.listed, p)
	c.mu.Unlock()
	return c.Workspace.List(ctx, a, p)
}

var _ = Describe("The folder walk with a folder walker", func() {
	var st *gormstore.Workspace
	var hidden map[string]bool

	BeforeEach(func() {
		hidden = map[string]bool{"off": true}
		db, err := sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "ws.db")+"?_busy_timeout=5000&_txlock=immediate", &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		blobs, err := blob.NewFS(filepath.Join(GinkgoT().TempDir(), "blobs"))
		Expect(err).NotTo(HaveOccurred())
		st, err = gormstore.New(db, blobs, gormstore.Options{Admin: "admin", Gate: &workspace.ChildGate{
			Folder: "/gated",
			Allow:  func(_ context.Context, _, child string) (bool, error) { return !hidden[child], nil },
		}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			_ = st.Close()
			if raw, err := db.DB(); err == nil {
				_ = raw.Close()
			}
		})

		for _, p := range []string{
			"/home/.skills/root",
			"/home/b/.skills/b",
			"/home/a/.skills/a",
			"/home/a/.skills/dup",
			"/home/a/deep/.skills/dup",
			"/home/a/deep/er/est/.skills/four",
			"/home/1/2/3/4/5/6/.skills/six",
			"/home/1/2/3/4/5/6/7/.skills/seven",
			"/home/Z/x/.skills/upper",
			"/home/Chats/c1/.skills/chat",
			"/home/trashed/.skills/gone",
			"/home/a/.skills/nested/.skills/inner",
			"/team/p/.skills/team",
			"/private/.skills/private",
			"/gated/on/.skills/on",
			"/gated/off/.skills/off",
		} {
			put(st, p+"/SKILL.md", skillText(p[strings.LastIndex(p, "/")+1:], "In "+p+"."))
		}
		put(st, "/home/a/file.txt", "x")
		Expect(st.Delete(context.Background(), admin, "/home/trashed")).To(Succeed())
		grant(st, "alice", "/home", workspace.ModeWrite)
		grant(st, "alice", "/team/p", workspace.ModeRead)
		grant(st, "alice", "/gated", workspace.ModeRead)
	})

	roots := func() []Root {
		var out []Root
		for _, p := range []string{"/home", "/team", "/team/p", "/private", "/gated", "/nope", "/home/a/deep"} {
			out = append(out, Root{Layer: LayerFolder, Path: p, Guest: "/g" + p, Skip: []string{"/home/Chats"}})
		}
		return out
	}

	It("finds what one List for each folder finds, at every limit", func() {
		ctx := context.Background()
		home, err := st.Stat(ctx, admin, "/home/a")
		Expect(err).NotTo(HaveOccurred())
		actors := []workspace.Actor{
			alice,
			admin,
			{Principal: "nobody"},
			alice.Fenced(workspace.FenceRoot{Node: home.ID, Mode: workspace.ModeRead}),
		}
		oldFolders, oldDepth := maxWalkFolders, maxWalkDepth
		DeferCleanup(func() { maxWalkFolders, maxWalkDepth = oldFolders, oldDepth })
		check := func(a workspace.Actor) {
			GinkgoHelper()
			want, wantNotes, err := Resolve(ctx, listOnly{st}, a, roots(), Options{})
			Expect(err).NotTo(HaveOccurred())
			got, notes, err := Resolve(ctx, st, a, roots(), Options{})
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(want), "%+v folders %d depth %d", a, maxWalkFolders, maxWalkDepth)
			Expect(notes).To(Equal(wantNotes), "%+v folders %d depth %d", a, maxWalkFolders, maxWalkDepth)
		}
		for _, a := range actors {
			check(a)
			for maxWalkFolders = 0; maxWalkFolders <= 45; maxWalkFolders++ {
				check(a)
			}
			maxWalkFolders = oldFolders
			for maxWalkDepth = 0; maxWalkDepth <= 7; maxWalkDepth++ {
				check(a)
			}
			maxWalkDepth = oldDepth
		}
		// The comparison is not of two empty lists.
		got, _, err := Resolve(ctx, st, alice, roots(), Options{})
		Expect(err).NotTo(HaveOccurred())
		var names []string
		for _, sk := range got {
			names = append(names, sk.Name)
		}
		Expect(names).To(ContainElements("root", "a", "six", "upper", "team", "on"))
		Expect(names).NotTo(ContainElements("seven", "chat", "gone", "inner", "private", "off"))
	})

	It("lists only the folders that hold skills", func() {
		c := &countingStore{Workspace: st}
		_, _, err := Resolve(context.Background(), c, alice, []Root{{Layer: LayerFolder, Path: "/home", Guest: "/g", Skip: []string{"/home/Chats"}}}, Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(c.listed).NotTo(BeEmpty())
		for _, p := range c.listed {
			Expect(p).To(HaveSuffix("/" + SkillsDir))
		}
	})
})
