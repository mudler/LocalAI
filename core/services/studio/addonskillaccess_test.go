//go:build linux || darwin

package studio_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/gormstore"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// The add-on skill layer shows a user only the add-ons on the user's list,
// to the file tools and to the commands, in a chat with or without an agent
// folder. A refused add-on looks like one that is not installed.
var _ = Describe("the add-on skills a user may not use", func() {
	var (
		r       *commandRig
		mu      sync.Mutex
		allowed map[string]bool
	)
	BeforeEach(func() {
		allowed = map[string]bool{"a": true}
		access := func(_ context.Context, principal, addonID string) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			Expect(principal).To(Equal(alice))
			return allowed[addonID], nil
		}
		dsn := "file:" + filepath.Join(GinkgoT().TempDir(), "ws.db") + "?_busy_timeout=5000&_txlock=immediate"
		db, err := sqlitedb.Open(dsn, &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		blobs, err := blob.NewFS(filepath.Join(GinkgoT().TempDir(), "blobs"))
		Expect(err).NotTo(HaveOccurred())
		ws, err := gormstore.New(db, blobs, gormstore.Options{Admin: files.AdminPrincipal, Gate: files.AddonSkillsGate(access)})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = ws.Close() })
		f := files.New(ws, files.WithBlobs(blobs), files.WithAddonAccess(access))
		for _, id := range []string{"a", "b"} {
			Expect(f.SyncAddonSkills(context.Background(), id, fstest.MapFS{
				"s/SKILL.md":         {Data: []byte("---\nname: s\ndescription: S.\n---\nskill-of-" + id + "\n")},
				"s/scripts/run.sh":   {Data: []byte("echo script-of-" + id + "\n")},
				"s/references/x.txt": {Data: []byte("ref-of-" + id + "\n")},
			})).To(Succeed())
		}
		r = newCommandRigOn(f)
	})

	tool := func(x session.Access, name string, args map[string]string) (string, error) {
		GinkgoHelper()
		for _, tl := range r.f.Tools(x) {
			if tl.Name == name {
				raw, _ := json.Marshal(args)
				return tl.Run(r.ctx, raw)
			}
		}
		Fail("no tool " + name)
		return "", nil
	}
	chats := func() map[string]string {
		GinkgoHelper()
		plain, err := r.svc.Create(r.ctx, alice, studio.CreateInput{Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		return map[string]string{"no agent folder": plain.ID, "agent folder": r.scopedChat(agents.FolderRead).ID}
	}

	It("hides a refused add-on from the file tools as a missing one", func() {
		for kind, conv := range chats() {
			x, err := r.svc.ChatAccess(r.ctx, alice, conv)
			Expect(err).NotTo(HaveOccurred())
			out, err := tool(x, "read_file", map[string]string{"path": "/workspace/shared-addon-skills/a/s/SKILL.md"})
			Expect(err).NotTo(HaveOccurred(), kind)
			Expect(out).To(ContainSubstring("skill-of-a"), kind)
			_, missing := tool(x, "read_file", map[string]string{"path": "/workspace/shared-addon-skills/zzz/s/SKILL.md"})
			Expect(missing).To(HaveOccurred(), kind)
			for _, p := range []string{"/workspace/shared-addon-skills/b/s/SKILL.md", "/workspace/shared-addon-skills/B/s/SKILL.md"} {
				_, err = tool(x, "read_file", map[string]string{"path": p})
				Expect(err).To(Equal(missing), kind+" "+p)
			}
			_, err = tool(x, "read_file", map[string]string{"path": "/workspace/shared-addon-skills/a/../b/s/SKILL.md"})
			Expect(err).To(HaveOccurred(), kind)
			out, err = tool(x, "list_files", map[string]string{"path": "/workspace/shared-addon-skills"})
			Expect(err).NotTo(HaveOccurred(), kind)
			Expect(out).To(Equal("a/\n"), kind)
			out, err = tool(x, "list_files", map[string]string{"path": "/workspace/shared-addon-skills", "pattern": "*.sh"})
			Expect(err).NotTo(HaveOccurred(), kind)
			Expect(out).To(ContainSubstring("a/s/scripts/run.sh"), kind)
			Expect(out).NotTo(ContainSubstring("b/"), kind)
		}
	})

	It("runs the scripts of an allowed add-on and shows no file of a refused one to a command", func() {
		convs := chats()
		for kind, conv := range convs {
			out, err := r.bash(conv, "ls ../shared-addon-skills; sh ../shared-addon-skills/a/s/scripts/run.sh; cat ../shared-addon-skills/b/s/SKILL.md 2>&1; ls -R .. 2>/dev/null | grep -c skill-of-b; grep -r skill-of-b .. 2>/dev/null; true")
			Expect(err).NotTo(HaveOccurred(), kind)
			Expect(out).To(HavePrefix("a\nscript-of-a\n"), kind)
			Expect(out).To(ContainSubstring("No such file"), kind)
			Expect(out).NotTo(ContainSubstring("skill-of-b"), kind)
			Expect(out).NotTo(ContainSubstring("script-of-b"), kind)
		}
		By("following a change of the list at the next command")
		mu.Lock()
		allowed = map[string]bool{"b": true}
		mu.Unlock()
		for kind, conv := range convs {
			out, err := r.bash(conv, "ls ../shared-addon-skills")
			Expect(err).NotTo(HaveOccurred(), kind)
			Expect(out).To(Equal("b\n"), kind)
		}
	})
})
