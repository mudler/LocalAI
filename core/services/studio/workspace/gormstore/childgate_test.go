package gormstore_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/gormstore"
	"github.com/mudler/LocalAI/core/services/studio/workspace/wstest"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"gorm.io/gorm"
)

var _ = Describe("a folder whose children are gated per principal", func() {
	ctx := context.Background()
	const layer = "/addon-skills"
	var (
		s       *gormstore.Workspace
		mu      sync.Mutex
		allowed map[string]bool
		gateErr error
		asked   []string
	)
	allow := func(ids ...string) {
		mu.Lock()
		defer mu.Unlock()
		allowed, gateErr = map[string]bool{}, nil
		for _, id := range ids {
			allowed[id] = true
		}
	}
	put := func(p, body string) {
		GinkgoHelper()
		_, err := s.Put(ctx, wstest.AdminActor, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
		Expect(err).NotTo(HaveOccurred())
	}
	names := func(a workspace.Actor, p string) []string {
		GinkgoHelper()
		kids, err := s.List(ctx, a, p)
		Expect(err).NotTo(HaveOccurred())
		out := []string{}
		for _, k := range kids {
			out = append(out, k.Name)
		}
		return out
	}
	statErr := func(a workspace.Actor, p string) error {
		_, err := s.Stat(ctx, a, p)
		return err
	}
	materialized := func(a workspace.Actor) []string {
		GinkgoHelper()
		v, err := s.View(ctx, a, []workspace.MountRequest{{Path: layer, At: "shared-addon-skills", Mode: workspace.ModeRead}})
		Expect(err).NotTo(HaveOccurred())
		dir := filepath.Join(GinkgoT().TempDir(), "view")
		_, err = s.Materialize(ctx, v, dir)
		Expect(err).NotTo(HaveOccurred())
		var out []string
		Expect(filepath.Walk(dir, func(p string, _ os.FileInfo, err error) error {
			if err == nil && p != dir {
				rel, _ := filepath.Rel(dir, p)
				out = append(out, filepath.ToSlash(rel))
			}
			return err
		})).To(Succeed())
		return out
	}

	BeforeEach(func() {
		asked = nil
		allow("a")
		db, err := auth.OpenSQLiteFile(filepath.Join(GinkgoT().TempDir(), "ws.db"))
		Expect(err).NotTo(HaveOccurred())
		blobs, err := blob.NewFS(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		s, err = gormstore.New(db, blobs, gormstore.Options{Admin: wstest.Admin, Gate: &workspace.ChildGate{Folder: layer,
			Allow: func(_ context.Context, principal, child string) (bool, error) {
				mu.Lock()
				defer mu.Unlock()
				asked = append(asked, principal+"/"+child)
				return allowed[child], gateErr
			}}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = s.Close() })
		for _, id := range []string{"a", "b"} {
			put(layer+"/"+id+"/s/SKILL.md", "skill of "+id)
			put(layer+"/"+id+"/s/scripts/run.sh", "echo "+id)
		}
		Expect(s.Grant(ctx, wstest.AdminActor, wstest.Alice.Principal, layer, workspace.ModeRead)).To(Succeed())
	})

	It("lists, reads and stats a refused child as a missing one", func() {
		Expect(names(wstest.Alice, layer)).To(ConsistOf("a"))
		_, _, err := s.Open(ctx, wstest.Alice, layer+"/a/s/SKILL.md")
		Expect(err).NotTo(HaveOccurred())
		missing := statErr(wstest.Alice, layer+"/zzz/s/SKILL.md")
		Expect(missing).To(MatchError(workspace.ErrNotFound))
		for _, p := range []string{layer + "/b", layer + "/b/s/SKILL.md", layer + "/B/s/SKILL.md", "/ADDON-SKILLS/b/s"} {
			Expect(statErr(wstest.Alice, p)).To(Equal(missing), p)
		}
		_, _, err = s.Open(ctx, wstest.Alice, layer+"/b/s/SKILL.md")
		Expect(err).To(Equal(missing))
		_, err = s.List(ctx, wstest.Alice, layer+"/b/s")
		Expect(err).To(Equal(missing))
		Expect(statErr(wstest.Alice, layer+"/a/../b/s")).To(Equal(statErr(wstest.Alice, layer+"/a/../zzz/s")))
		b, err := s.Stat(ctx, wstest.AdminActor, layer+"/b/s/SKILL.md")
		Expect(err).NotTo(HaveOccurred())
		_, err = s.NodeByID(ctx, wstest.Alice, b.ID)
		Expect(err).To(Equal(missing))
	})

	It("applies to a fenced actor and to a mount of a refused child", func() {
		top, err := s.Stat(ctx, wstest.AdminActor, layer)
		Expect(err).NotTo(HaveOccurred())
		fenced := wstest.AliceChat.Fenced(workspace.FenceRoot{Node: top.ID, Mode: workspace.ModeRead})
		Expect(names(fenced, layer)).To(ConsistOf("a"))
		Expect(statErr(fenced, layer+"/b/s/SKILL.md")).To(MatchError(workspace.ErrNotFound))
		_, err = s.View(ctx, fenced, []workspace.MountRequest{{Path: layer + "/b", At: "b", Mode: workspace.ModeRead}})
		Expect(err).To(MatchError(workspace.ErrNotFound))
	})

	It("materializes only the allowed children, with their scripts", func() {
		Expect(materialized(wstest.Alice)).To(ConsistOf("shared-addon-skills", "shared-addon-skills/a", "shared-addon-skills/a/s",
			"shared-addon-skills/a/s/SKILL.md", "shared-addon-skills/a/s/scripts", "shared-addon-skills/a/s/scripts/run.sh"))
		Expect(materialized(wstest.AdminActor)).To(ContainElement("shared-addon-skills/b/s/scripts/run.sh"))
	})

	It("reads the gate at every call, and shows nothing when it cannot answer", func() {
		allow("b")
		Expect(names(wstest.Alice, layer)).To(ConsistOf("b"))
		Expect(statErr(wstest.Alice, layer+"/a/s/SKILL.md")).To(MatchError(workspace.ErrNotFound))
		allow("a", "b")
		mu.Lock()
		gateErr = errors.New("store down")
		mu.Unlock()
		Expect(names(wstest.Alice, layer)).To(BeEmpty())
		Expect(statErr(wstest.Alice, layer+"/a/s/SKILL.md")).To(MatchError(workspace.ErrNotFound))
		Expect(materialized(wstest.Alice)).To(ConsistOf("shared-addon-skills"))
		Expect(asked).To(ContainElement("user:alice/a"))
	})

	It("does not show the creation of a refused child in the history", func() {
		sets, err := s.ChangesSince(ctx, wstest.Alice, 0, 100)
		Expect(err).NotTo(HaveOccurred())
		for _, cs := range sets {
			for _, op := range cs.Ops {
				Expect(op.NewPath+op.OldPath).NotTo(ContainSubstring(layer+"/b"), cs.Title)
			}
		}
		Expect(names(wstest.AdminActor, layer)).To(ConsistOf("a", "b"))
	})

	It("materializes a mount of the gated folder filtered whatever its recorded path", func() {
		view := func(v workspace.View) []string {
			GinkgoHelper()
			dir := filepath.Join(GinkgoT().TempDir(), "view")
			_, err := s.Materialize(ctx, v, dir)
			Expect(err).NotTo(HaveOccurred())
			var out []string
			Expect(filepath.Walk(dir, func(p string, _ os.FileInfo, err error) error {
				if err == nil && p != dir {
					rel, _ := filepath.Rel(dir, p)
					out = append(out, filepath.ToSlash(rel))
				}
				return err
			})).To(Succeed())
			return out
		}
		// A case variant of the path.
		v, err := s.View(ctx, wstest.Alice, []workspace.MountRequest{{Path: layer, At: "m", Mode: workspace.ModeRead}})
		Expect(err).NotTo(HaveOccurred())
		v.Mounts[0].Path = "/Addon-Skills"
		Expect(view(v)).To(ContainElement("m/a/s/SKILL.md"))
		Expect(view(v)).NotTo(ContainElement(HavePrefix("m/b")))

		// A path that went stale: the mounted folder became the gated folder.
		put("/staging/b/s/SKILL.md", "staged b")
		Expect(s.Grant(ctx, wstest.AdminActor, wstest.Alice.Principal, "/staging", workspace.ModeRead)).To(Succeed())
		v, err = s.View(ctx, wstest.Alice, []workspace.MountRequest{{Path: "/staging", At: "m", Mode: workspace.ModeRead}})
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Move(ctx, wstest.AdminActor, layer, "/gone")
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Move(ctx, wstest.AdminActor, "/staging", layer)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Mounts[0].Path).To(Equal("/staging"))
		Expect(view(v)).To(ConsistOf("m"))
	})

	It("hides a refused child created before the gated folder got its name", func() {
		_, err := s.Move(ctx, wstest.AdminActor, layer, "/old")
		Expect(err).NotTo(HaveOccurred())
		put("/old/c/s/SKILL.md", "skill of c")
		_, err = s.Move(ctx, wstest.AdminActor, "/old", layer)
		Expect(err).NotTo(HaveOccurred())
		Expect(names(wstest.AdminActor, layer)).To(ConsistOf("a", "b", "c"))
		sets, err := s.ChangesSince(ctx, wstest.Alice, 0, 100)
		Expect(err).NotTo(HaveOccurred())
		seen := false
		for _, cs := range sets {
			for _, op := range cs.Ops {
				Expect(op.NewPath+op.OldPath).NotTo(ContainSubstring("/old/c"), cs.Title)
				Expect(op.NewPath+op.OldPath).NotTo(ContainSubstring(layer+"/c"), cs.Title)
				seen = seen || strings.Contains(op.NewPath, layer+"/a")
			}
		}
		Expect(seen).To(BeTrue())
	})

	It("asks the gate only for a view that holds the gated folder", func() {
		put("/home/alice/x.txt", "x")
		Expect(s.Grant(ctx, wstest.AdminActor, wstest.Alice.Principal, "/home/alice", workspace.ModeWrite)).To(Succeed())
		mu.Lock()
		asked = nil
		mu.Unlock()
		v, err := s.View(ctx, wstest.Alice, []workspace.MountRequest{{Path: "/home/alice", At: "home", Mode: workspace.ModeWrite}})
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Materialize(ctx, v, filepath.Join(GinkgoT().TempDir(), "view"))
		Expect(err).NotTo(HaveOccurred())
		_, err = s.Put(ctx, wstest.Alice, "/home/alice/y.txt", strings.NewReader("y"), workspace.PutOptions{})
		Expect(err).NotTo(HaveOccurred())
		mu.Lock()
		defer mu.Unlock()
		Expect(asked).To(BeEmpty())
	})
})

// The gate of the server reads the account database, which can be the
// workspace's own in-memory SQLite database with one connection. A check
// asked while a transaction holds that connection would wait for ever.
var _ = Describe("a gate on the workspace's own in-memory database", func() {
	It("is never asked while a transaction holds the connection", func() {
		ctx := context.Background()
		db, err := sqlitedb.Open(":memory:", &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		blobs, err := blob.NewFS(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		var mu sync.Mutex
		var gateErrs []error
		calls := 0
		s, err := gormstore.New(db, blobs, gormstore.Options{Admin: wstest.Admin, Gate: &workspace.ChildGate{Folder: "/addon-skills",
			Allow: func(ctx context.Context, _, child string) (bool, error) {
				// Read the database as the account check does.
				c, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				var one int
				err := db.WithContext(c).Raw("SELECT 1").Scan(&one).Error
				mu.Lock()
				defer mu.Unlock()
				calls++
				if err != nil {
					gateErrs = append(gateErrs, err)
				}
				return child == "a", err
			}}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = s.Close() })
		for _, id := range []string{"a", "b"} {
			_, err := s.Put(ctx, wstest.AdminActor, "/addon-skills/"+id+"/s/SKILL.md", strings.NewReader(id), workspace.PutOptions{})
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(s.Grant(ctx, wstest.AdminActor, wstest.Alice.Principal, "/addon-skills", workspace.ModeRead)).To(Succeed())
		sets, err := s.History(ctx, wstest.AdminActor, workspace.HistoryQuery{Path: "/addon-skills", Limit: 10})
		Expect(err).NotTo(HaveOccurred())
		Expect(sets).NotTo(BeEmpty())

		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			_, err := s.Put(ctx, wstest.Alice, "/addon-skills/a/s/new.md", strings.NewReader("x"), workspace.PutOptions{})
			Expect(err).To(HaveOccurred())
			Expect(s.Delete(ctx, wstest.Alice, "/addon-skills/a/s/SKILL.md")).NotTo(Succeed())
			_, err = s.Move(ctx, wstest.Alice, "/addon-skills/a/s/SKILL.md", "/addon-skills/a/s/moved.md")
			Expect(err).To(HaveOccurred())
			for _, cs := range sets {
				// The user may not change the layer: what matters is that the
				// undo returns.
				_, _, _ = s.Undo(ctx, wstest.Alice, cs.Rev, workspace.UndoOptions{})
			}
			// Outside a transaction the gate is asked and answers.
			_, _, err = s.Open(ctx, wstest.Alice, "/addon-skills/a/s/SKILL.md")
			Expect(err).NotTo(HaveOccurred())
			_, err = s.Stat(ctx, wstest.Alice, "/addon-skills/b/s/SKILL.md")
			Expect(err).To(MatchError(workspace.ErrNotFound))
		}()
		Eventually(done, 20*time.Second).Should(BeClosed(), "a write of the user waited for the gate")
		mu.Lock()
		defer mu.Unlock()
		Expect(gateErrs).To(BeEmpty(), "the gate was asked while a transaction held the connection")
		Expect(calls).To(BeNumerically(">", 0))
	})
})
