// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/session/sessiontest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// export copies the file at p into the add-on's data directory and returns
// its content and version.
func (f *wsFixture) export(p string) (int, string, int64) {
	body, _ := json.Marshal(map[string]string{"path": p, "to": "in.txt"})
	code, out := f.call("secret", "op1", "workspace.export", string(body))
	if code != http.StatusOK {
		return code, "", 0
	}
	var got struct{ Version int64 }
	Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
	b, err := os.ReadFile(filepath.Join(f.data, "sandbox", "in.txt"))
	Expect(err).ToNot(HaveOccurred())
	return code, string(b), got.Version
}

// save writes content to p as an add-on does, and returns the path the host
// answers with.
func (f *wsFixture) save(p, content string, base int64) (int, string) {
	Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "out.txt"), []byte(content), 0o600)).To(Succeed())
	body, _ := json.Marshal(map[string]any{"from": "out.txt", "path": p, "baseVersion": base})
	code, out := f.call("secret", "op1", "workspace.import", string(body))
	if code != http.StatusOK {
		return code, ""
	}
	var got struct{ Path string }
	Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
	return code, got.Path
}

var _ = Describe("workspace operations of a chat with the file tools' paths", func() {
	chat := func() *wsFixture {
		f := newWSFixture()
		f.put("alice", "/Docs/a.txt", "old")
		f.bound("alice", "plain", "op1", "act")
		return f
	}
	spellings := []string{
		"/workspace/home/Docs/", "workspace/home/Docs/", "home/Docs/", "Docs/", "/Docs/",
	}

	It("reads and edits the file that the file tools name", func() {
		for _, dir := range spellings {
			f := chat()
			code, content, version := f.export(dir + "a.txt")
			Expect(code).To(Equal(http.StatusOK), dir)
			Expect(content).To(Equal("old"), dir)
			code, got := f.save(dir+"a.txt", "new", version)
			Expect(code).To(Equal(http.StatusOK), dir)
			Expect(got).To(Equal("/Docs/a.txt"), dir)
			Expect(f.read("alice", "/Docs/a.txt")).To(Equal("new"), dir)
		}
	})

	It("creates the file in the home, not a copy under a folder named workspace", func() {
		f := chat()
		code, got := f.save("/workspace/home/Docs/new.txt", "made", 0)
		Expect(code).To(Equal(http.StatusOK))
		Expect(got).To(Equal("/Docs/new.txt"))
		Expect(f.read("alice", "/Docs/new.txt")).To(Equal("made"))
		Expect(f.read("alice", "/workspace/home/Docs/new.txt")).To(BeEmpty())
	})

	It("mounts and commits a folder named by its guest path", func() {
		f := chat()
		mounts := `"mounts":[{"path":"/workspace/home/Docs","at":"d","write":true}]`
		code, out := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(os.ReadFile(filepath.Join(f.data, "sandbox", "run1", "d", "a.txt"))).To(BeEquivalentTo("old"))
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "run1", "upper.tar"), upperTar("d/b.txt", "built"), 0o600)).To(Succeed())
		code, out = f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(f.read("alice", "/Docs/b.txt")).To(Equal("built"))
	})

	// The file tools reach a real folder "workspace" of the home only as
	// /workspace/home/workspace, so the answers must spell it that way for the
	// add-on to name the same file again.
	It("keeps a real folder named workspace apart and names it so it can be read again", func() {
		f := chat()
		f.put("alice", "/workspace/notes.txt", "real folder")
		f.put("alice", "/workspace/home/notes.txt", "deeper")
		f.put("alice", "/notes.txt", "top")

		code, _, _ := f.export("/workspace/notes.txt")
		Expect(code).To(Equal(http.StatusBadRequest), "as the file tools, not a place")
		code, content, _ := f.export("/workspace/home/notes.txt")
		Expect(code).To(Equal(http.StatusOK))
		Expect(content).To(Equal("top"))

		for p, want := range map[string]string{
			"/workspace/home/workspace/notes.txt":      "real folder",
			"/workspace/home/workspace/home/notes.txt": "deeper",
		} {
			code, content, version := f.export(p)
			Expect(code).To(Equal(http.StatusOK), p)
			Expect(content).To(Equal(want), p)
			code, got := f.save(p, want+" edited", version)
			Expect(code).To(Equal(http.StatusOK), p)
			Expect(got).To(Equal(p))
			_, content, _ = f.export(got)
			Expect(content).To(Equal(want+" edited"), p)
		}
		Expect(f.read("alice", "/notes.txt")).To(Equal("top"))
	})

	It("reaches a shared folder, and writes only where the grant allows", func() {
		f := newWSFixture()
		ctx := context.Background()
		ws := f.files.Store()
		granter, ok := ws.(interface {
			Grant(context.Context, workspace.Actor, string, string, workspace.Mode) error
		})
		Expect(ok).To(BeTrue())
		admin := workspace.Actor{Principal: files.AdminPrincipal}
		for dir, mode := range map[string]workspace.Mode{"/shared/team": workspace.ModeWrite, "/shared/ref": workspace.ModeRead} {
			_, err := ws.Mkdir(ctx, admin, dir)
			if err != nil {
				_, err = ws.Mkdir(ctx, admin, "/shared")
				Expect(err).ToNot(HaveOccurred())
				_, err = ws.Mkdir(ctx, admin, dir)
			}
			Expect(err).ToNot(HaveOccurred())
			_, err = ws.Put(ctx, admin, dir+"/s.txt", strings.NewReader("shared"), workspace.PutOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(granter.Grant(ctx, admin, "alice", dir, mode)).To(Succeed())
		}
		mgr, err := session.New(session.Options{Store: sessiontest.NewMemoryStore(), Workspace: ws, Harness: &sessiontest.FakeHarness{}, StateDir: GinkgoT().TempDir(),
			Shared: func(context.Context, workspace.Actor) ([]session.SharedRoot, error) {
				return []session.SharedRoot{{Path: "/shared/team", Mode: workspace.ModeWrite}, {Path: "/shared/ref", Mode: workspace.ModeRead}}, nil
			}})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = mgr.Close(context.Background()) })
		f.chats["team"] = func() (session.Access, error) {
			Expect(f.files.EnsureHome(ctx, "alice")).To(Succeed())
			a := files.UserActor("alice")
			a.ChatID = "team"
			return mgr.UserAccess(ctx, a)
		}
		f.bound("alice", "team", "op1", "act")

		code, content, version := f.export("/workspace/shared-team/s.txt")
		Expect(code).To(Equal(http.StatusOK))
		Expect(content).To(Equal("shared"))
		code, got := f.save("/workspace/shared-team/s.txt", "edited", version)
		Expect(code).To(Equal(http.StatusOK))
		Expect(got).To(Equal("/workspace/shared-team/s.txt"))

		code, content, version = f.export("/workspace/shared-ref/s.txt")
		Expect(code).To(Equal(http.StatusOK))
		Expect(content).To(Equal("shared"))
		code, _ = f.save("/workspace/shared-ref/s.txt", "edited", version)
		Expect(code).To(Equal(http.StatusBadRequest))
		code, _ = f.save("/workspace/shared-ref/new.txt", "new", 0)
		Expect(code).To(Equal(http.StatusBadRequest))
		code, _ = f.save("/workspace/skills/new.txt", "new", 0)
		Expect(code).To(Equal(http.StatusBadRequest))
	})

	It("takes home/x as the top level and /home/x as a real folder named home", func() {
		f := chat()
		f.put("alice", "/home/n.txt", "real folder")
		f.put("alice", "/n.txt", "top")
		for p, want := range map[string][2]string{
			"home/n.txt":                 {"top", "/n.txt"},
			"/home/n.txt":                {"real folder", "/home/n.txt"},
			"/workspace/home/home/n.txt": {"real folder", "/home/n.txt"},
		} {
			code, content, version := f.export(p)
			Expect(code).To(Equal(http.StatusOK), p)
			Expect(content).To(Equal(want[0]), p)
			code, got := f.save(p, content, version)
			Expect(code).To(Equal(http.StatusOK), p)
			Expect(got).To(Equal(want[1]), p)
		}
	})

	It("refuses an import and a commit into project memory", func() {
		f := newWSFixture()
		f.put("alice", "/Projects/Acme/files/a.txt", "file")
		f.put("alice", "/Projects/Acme/memory/index.md", "memory")
		f.chats["proj"] = func() (session.Access, error) {
			a := files.UserActor("alice")
			a.ChatID = "proj"
			// The mounts of a chat of a project.
			return f.mgr.UserAccessProjects(context.Background(), a, []workspace.MountRequest{
				{Path: f.stat("alice", "/Projects/Acme/files").Path, At: session.GuestProjectName, Mode: workspace.ModeWrite},
				{Path: f.stat("alice", "/Projects/Acme/memory").Path, At: session.GuestProjectName + "-memory", Mode: workspace.ModeRead},
			}, nil)
		}
		f.bound("alice", "proj", "op1", "act")

		code, content, version := f.export("/workspace/project-memory/index.md")
		Expect(code).To(Equal(http.StatusOK))
		Expect(content).To(Equal("memory"))
		code, _ = f.save("/workspace/project-memory/index.md", "changed", version)
		Expect(code).To(Equal(http.StatusBadRequest))
		code, _ = f.save("/workspace/project-memory/new.md", "new", 0)
		Expect(code).To(Equal(http.StatusBadRequest))

		// A mount that asks to write gets the folder read only.
		mounts := `"mounts":[{"path":"/workspace/project-memory","at":"m","write":true}]`
		code, out := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "run1", "upper.tar"), upperTar("m/new.md", "new"), 0o600)).To(Succeed())
		code, out = f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(string(out.Result)).To(ContainSubstring(`"reason":"` + workspace.ReasonReadOnly + `"`))

		Expect(f.read("alice", "/Projects/Acme/memory/index.md")).To(Equal("memory"))
		Expect(f.read("alice", "/Projects/Acme/memory/new.md")).To(BeEmpty())

		code, _ = f.save("/workspace/project/new.txt", "new", 0)
		Expect(code).To(Equal(http.StatusOK))
		Expect(f.read("alice", "/Projects/Acme/files/new.txt")).To(Equal("new"))
	})

	It("refuses parents, control characters, other users and places that are no mount", func() {
		f := chat()
		f.put("bob", "/secret.txt", "bob's")
		for _, p := range []string{
			"../bob/secret.txt", "/workspace/home/../../bob/secret.txt", "/workspace/home/..",
			"/workspace/home/Docs/a\x01.txt", "/Docs/a\x00.txt",
			"/workspace/shared-bob/secret.txt", "/workspace/bob/secret.txt", "/workspace/chat/x",
			"/workspace/output/1/x.txt",
		} {
			code, _, _ := f.export(p)
			Expect(code).To(Equal(http.StatusBadRequest), "export %q", p)
			code, _ = f.save(p, "x", 0)
			Expect(code).To(Equal(http.StatusBadRequest), "save %q", p)
		}
		code, _, _ := f.export("/users/bob/secret.txt")
		Expect(code).To(Equal(http.StatusNotFound))
		Expect(f.read("bob", "/secret.txt")).To(Equal("bob's"))
	})

	It("takes a chat folder file name with outer spaces", func() {
		f := newWSFixture()
		f.put("alice", "/Docs/a.txt", "x")
		f.host.ChatFolder = func(ctx context.Context, p, chat string) (string, error) {
			f.put(p, "/Chats/"+chat+"/keep.txt", "x")
			return f.files.Abs(p, "/Chats/"+chat)
		}
		f.bound("alice", "plain", "op1", "act")
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "out.txt"), []byte("y"), 0o600)).To(Succeed())
		code, out := f.call("secret", "op1", "workspace.import", `{"from":"out.txt","path":"report.txt ","chatFolder":true}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(f.read("alice", "/Chats/plain/report.txt")).To(Equal("y"))
	})

	// A call that no chat made comes from a page, which names files as the
	// Files page lists them.
	It("keeps paths literal for a call that no chat made", func() {
		f := newWSFixture()
		f.put("alice", "/workspace/notes.txt", "real folder")
		f.live("alice", "op1", "act")
		code, content, _ := f.export("/workspace/notes.txt")
		Expect(code).To(Equal(http.StatusOK))
		Expect(content).To(Equal("real folder"))
	})
})
