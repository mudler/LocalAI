// SPDX-License-Identifier: MIT
package hostops

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/session/sessiontest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/gormstore"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type wsFixture struct {
	*fixture
	files *files.Service
	data  string
	host  *WorkspaceHost
	mgr   *session.Manager
	// chats makes the access of a chat of alice by its ID. A chat that is not
	// here and not "plain" or "chat1" does not exist.
	chats map[string]func() (session.Access, error)
}

func newWSFixture() *wsFixture {
	tmp := GinkgoT().TempDir()
	db, err := sqlitedb.Open("file:"+filepath.Join(tmp, "ws.db")+"?_busy_timeout=5000&_txlock=immediate", &gorm.Config{})
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() {
		if raw, err := db.DB(); err == nil {
			_ = raw.Close()
		}
	})
	// The blobs live under the same file system as the data directory, so a
	// hard link between them works.
	blobs, err := blob.NewFS(filepath.Join(tmp, "blobs"))
	Expect(err).ToNot(HaveOccurred())
	ws, err := gormstore.New(db, blobs, gormstore.Options{Admin: files.AdminPrincipal})
	Expect(err).ToNot(HaveOccurred())
	fs := files.New(ws)
	data := filepath.Join(tmp, "data")
	Expect(os.MkdirAll(filepath.Join(data, "sandbox"), 0o700)).To(Succeed())
	mgr, err := session.New(session.Options{Store: sessiontest.NewMemoryStore(), Workspace: ws, Harness: &sessiontest.FakeHarness{}, StateDir: filepath.Join(tmp, "state")})
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() { _ = mgr.Close(context.Background()) })
	f := &wsFixture{fixture: &fixture{inflight: NewInFlight(), seen: &Call{}}, files: fs, data: data, mgr: mgr, chats: map[string]func() (session.Access, error){}}
	f.b = New(f.inflight, always, contract.DefaultLimits())
	f.host = &WorkspaceHost{
		Store:     ws,
		Principal: func(a contract.Actor) string { return a.UserID }, // empty means no files
		DataDir:   func(id string) string { return filepath.Join(data, id) },
		// As the chats service does: a person's own call is user-wide, a
		// chat's call takes the chat's access.
		Access: func(ctx context.Context, p, chat string) (session.Access, error) {
			if chat == "" {
				if err := fs.EnsureHome(ctx, p); err != nil {
					return session.Access{}, err
				}
				return mgr.PersonAccess(ctx, files.UserActor(p))
			}
			if mk, ok := f.chats[chat]; ok && p == "alice" {
				return mk()
			}
			if chat == "plain" || chat == "chat1" {
				a := files.UserActor(p)
				a.ChatID = chat
				return mgr.UserAccess(ctx, a)
			}
			return session.Access{}, session.ErrNotFound
		},
	}
	Expect(RegisterWorkspace(f.b, f.host)).To(Succeed())
	f.h = f.b.Handler("sandbox", "secret", []string{"workspace."})
	return f
}

// put writes a file into the home of a user.
func (f *wsFixture) put(user, rel, content string) {
	ctx := context.Background()
	Expect(f.files.EnsureHome(ctx, user)).To(Succeed())
	abs, err := f.files.Abs(user, rel)
	Expect(err).ToNot(HaveOccurred())
	_, err = f.files.Store().Put(ctx, f.files.Actor(user), abs, strings.NewReader(content), workspace.PutOptions{})
	Expect(err).ToNot(HaveOccurred())
}

func (f *wsFixture) live(user, op, scope string) {
	e := env("sandbox", op, scope, time.Now().Add(time.Minute))
	e.Authority.Actor.UserID = user
	DeferCleanup(f.inflight.Begin(e))
}

// slowCommitStore takes longer to commit than any limit, as a store does for a
// layer with very many files.
type slowCommitStore struct{ workspace.Store }

func (slowCommitStore) CommitUpper(ctx context.Context, _ workspace.View, _ workspace.Actor, _ int64, _ workspace.UpperSource, _ workspace.UpperOptions) (workspace.ChangeSet, []workspace.Conflict, error) {
	<-ctx.Done()
	return workspace.ChangeSet{}, nil, ctx.Err()
}

func upperTar(name, content string) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	Expect(tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))})).To(Succeed())
	_, _ = tw.Write([]byte(content))
	Expect(tw.Close()).To(Succeed())
	return buf.Bytes()
}

var _ = Describe("Workspace host operations", func() {
	mounts := `"mounts":[{"path":"/proj","at":"proj","write":true}]`

	It("materializes the folders of the user of the live request", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "hello")
		f.live("alice", "op1", "act")
		code, out := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		got, err := os.ReadFile(filepath.Join(f.data, "sandbox", "run1", "proj", "a.txt"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(got)).To(Equal("hello"))
	})

	Describe("the key of a view", func() {
		key := func(f *wsFixture, op, body string) (string, string) {
			code, out := f.call("secret", op, "workspace.materialize", body)
			Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
			var got struct {
				Revision int64  `json:"revision"`
				ViewKey  string `json:"viewKey"`
			}
			Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
			return got.ViewKey, string(out.Result)
		}

		It("answers without building anything, and the same key with the tree", func() {
			f := newWSFixture()
			f.put("alice", "/proj/a.txt", "hello")
			f.live("alice", "op1", "act")
			only, raw := key(f, "op1", `{`+mounts+`,"key":true}`)
			Expect(only).To(HaveLen(64))
			Expect(raw).ToNot(ContainSubstring("revision"))
			Expect(filepath.Join(f.data, "sandbox", "run1")).ToNot(BeADirectory())
			built, _ := key(f, "op1", `{`+mounts+`,"key":true,"dir":"run1"}`)
			Expect(built).To(Equal(only))
			Expect(filepath.Join(f.data, "sandbox", "run1", "proj", "a.txt")).To(BeAnExistingFile())
		})

		It("is shared by two chats of a user and by nobody else", func() {
			f := newWSFixture()
			f.put("alice", "/proj/a.txt", "alice's")
			f.put("bob", "/proj/a.txt", "bob's")
			chatLive := func(user, op, chat string) {
				e := env("sandbox", op, "act", time.Now().Add(time.Minute))
				e.Authority.Actor.UserID = user
				e.Request.ResourceID = "c-" + chat
				DeferCleanup(f.inflight.Begin(e))
			}
			f.host.Chat = func(_ context.Context, _, rid string) string { return strings.TrimPrefix(rid, "c-") }
			chatLive("alice", "op1", "plain")
			chatLive("alice", "op2", "chat1")
			f.live("bob", "op3", "act")
			k1, _ := key(f, "op1", `{`+mounts+`,"key":true}`)
			k2, _ := key(f, "op2", `{`+mounts+`,"key":true}`)
			k3, _ := key(f, "op3", `{`+mounts+`,"key":true}`)
			Expect(k2).To(Equal(k1))
			Expect(k3).ToNot(Equal(k1))
		})

		It("refuses a key of only some paths", func() {
			f := newWSFixture()
			f.put("alice", "/proj/a.txt", "x")
			f.live("alice", "op1", "act")
			code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"key":true,"dir":"run1","paths":["proj/a.txt"]}`)
			Expect(code).To(Equal(http.StatusBadRequest))
		})
	})

	It("refuses every operation when the host maps the actor to no user", func() {
		f := newWSFixture()
		f.live("", "op1", "act")
		for _, op := range []string{"workspace.materialize", "workspace.commit", "workspace.export", "workspace.import", "workspace.changes"} {
			code, _ := f.call("secret", "op1", op, `{`+mounts+`,"dir":"run1","path":"/proj/a.txt","to":"x","from":"x","base":0}`)
			Expect(code).To(Equal(http.StatusBadRequest), op)
		}
	})

	It("never reaches the files of another user", func() {
		f := newWSFixture()
		f.put("bob", "/proj/secret.txt", "bob's")
		f.live("alice", "op1", "act")
		code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(BeNumerically(">=", 400))
		_, err := os.Stat(filepath.Join(f.data, "sandbox", "run1", "proj", "secret.txt"))
		Expect(err).To(HaveOccurred())
		code, _ = f.call("secret", "op1", "workspace.materialize", `{"mounts":[{"path":"../bob/proj","at":"x"}],"dir":"run2"}`)
		Expect(code).To(Equal(http.StatusBadRequest))
	})

	It("refuses a directory outside the data directory of the add-on", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "x")
		Expect(os.Symlink(f.data, filepath.Join(f.data, "sandbox", "link"))).To(Succeed())
		f.live("alice", "op1", "act")
		for _, dir := range []string{"../other", "/etc", "a/../../b", "link", "link/x", "", "a\\b", "./x"} {
			body, _ := json.Marshal(map[string]any{"mounts": []map[string]any{{"path": "/proj", "at": "proj"}}, "dir": dir})
			code, _ := f.call("secret", "op1", "workspace.materialize", string(body))
			Expect(code).To(Equal(http.StatusBadRequest), "dir %q", dir)
		}
	})

	It("builds the tree in the folder it opened when a folder above it is swapped for a link", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "hello")
		outside := GinkgoT().TempDir()
		dir, err := f.host.dataDir("sandbox", "a/b", true)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = dir.Close() }()
		// The add-on owns its data directory: after the check it replaces "a"
		// with a link to a folder of the host.
		Expect(os.Rename(filepath.Join(f.data, "sandbox", "a"), filepath.Join(f.data, "sandbox", "a.old"))).To(Succeed())
		Expect(os.Symlink(outside, filepath.Join(f.data, "sandbox", "a"))).To(Succeed())

		abs, err := f.files.Abs("alice", "/proj")
		Expect(err).ToNot(HaveOccurred())
		v, err := f.files.Store().View(context.Background(), f.files.Actor("alice"), []workspace.MountRequest{{Path: abs, At: "proj", Mode: workspace.ModeRead}})
		Expect(err).ToNot(HaveOccurred())
		_, err = f.host.Store.(workspace.RootStore).MaterializeRoot(context.Background(), v, dir)
		Expect(err).ToNot(HaveOccurred())
		Expect(filepath.Join(f.data, "sandbox", "a.old", "b", "proj", "a.txt")).To(BeAnExistingFile())
		Expect(filepath.Join(outside, "b")).ToNot(BeADirectory())
	})

	It("commits the upper layer as the user of the request", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "hello")
		f.live("alice", "op1", "act")
		code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK))
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "run1", "upper.tar"), upperTar("proj/new.txt", "made by the sandbox"), 0o600)).To(Succeed())
		code, out := f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0,"title":"sandbox run"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		abs, _ := f.files.Abs("alice", "/proj/new.txt")
		rc, _, err := f.files.Store().Open(context.Background(), f.files.Actor("alice"), abs)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = rc.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rc)
		Expect(buf.String()).To(Equal("made by the sandbox"))
	})

	It("commits for the chat of the request and names the paths it did not save in the add-on's terms", func() {
		f := newWSFixture()
		f.host.Chat = func(_ context.Context, principal, rid string) string {
			if principal == "alice" && rid == "c-chat1" {
				return "chat1"
			}
			return ""
		}
		f.put("alice", "/proj/a.txt", "hello")
		e := env("sandbox", "op1", "act", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = "alice"
		e.Request.ResourceID = "c-chat1"
		DeferCleanup(f.inflight.Begin(e))
		code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK))
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for name, body := range map[string]string{"proj/new.txt": "made by the sandbox", "outside.docx": "lost"} {
			Expect(tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})).To(Succeed())
			_, _ = tw.Write([]byte(body))
		}
		Expect(tw.Close()).To(Succeed())
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "run1", "upper.tar"), buf.Bytes(), 0o600)).To(Succeed())
		code, out := f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0,"title":"Sandbox: bash"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var got struct {
			Revision  int64 `json:"revision"`
			Conflicts []struct{ Path, Reason, Kept string }
		}
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Conflicts).To(ConsistOf(HaveField("Path", "/outside.docx")))
		home, _ := f.files.Abs("alice", "/")
		sets, err := f.files.Store().History(context.Background(), f.files.Actor("alice"), workspace.HistoryQuery{Path: home, ChatID: "chat1", Limit: 5})
		Expect(err).ToNot(HaveOccurred())
		Expect(sets).To(HaveLen(1), "the change set belongs to the chat")
		Expect(sets[0].Rev).To(Equal(got.Revision))
	})

	It("does not commit an upper layer that is a link or not a regular file", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "hello")
		f.live("alice", "op1", "act")
		code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK))
		// A valid archive outside the data directory, reached through a link.
		outside := filepath.Join(GinkgoT().TempDir(), "other.tar")
		Expect(os.WriteFile(outside, upperTar("proj/stolen.txt", "from outside"), 0o600)).To(Succeed())
		upper := filepath.Join(f.data, "sandbox", "run1", "upper.tar")
		Expect(os.Symlink(outside, upper)).To(Succeed())
		code, _ = f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0}`)
		Expect(code).To(Equal(http.StatusBadRequest))
		abs, _ := f.files.Abs("alice", "/proj/stolen.txt")
		_, _, err := f.files.Store().Open(context.Background(), f.files.Actor("alice"), abs)
		Expect(err).To(HaveOccurred())
		Expect(os.Remove(upper)).To(Succeed())
		Expect(os.Mkdir(upper, 0o700)).To(Succeed())
		code, _ = f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0}`)
		Expect(code).To(Equal(http.StatusBadRequest))
	})

	It("lets a read envelope materialize but not commit", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "x")
		f.live("alice", "op1", "read")
		code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK))
		code, out := f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0}`)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(out.Error.Code).To(Equal("scope"))
	})

	It("takes the user from the request, never from the arguments", func() {
		f := newWSFixture()
		f.live("alice", "op1", "act")
		code, out := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1","userId":"bob"}`)
		Expect(code).To(Equal(http.StatusBadRequest))
		Expect(out.Error.Code).To(Equal("bad_request"))
	})

	It("tells an administrator apart from anybody else", func() {
		f := newWSFixture()
		f.b.SetAdminCheck(func(a contract.Actor) bool { return a.UserID == "root" })
		f.live("root", "op1", "read")
		code, out := f.call("secret", "op1", "workspace.admin", `{}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		f.live("alice", "op2", "read")
		code, out = f.call("secret", "op2", "workspace.admin", `{}`)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(out.Error.Code).To(Equal("feature"))
	})

	It("lists the changes after a revision", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "x")
		f.live("alice", "op1", "act")
		code, out := f.call("secret", "op1", "workspace.changes", `{"since":0}`)
		Expect(code).To(Equal(http.StatusOK))
		Expect(string(out.Result)).To(ContainSubstring(`"changes"`))
	})

	It("names the changed paths in the terms of the mounts, and leaves out what no mount reaches", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "x")
		f.live("alice", "op1", "act")
		code, out := f.call("secret", "op1", "workspace.changes", `{"since":0,`+mounts+`}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var base struct {
			Changes []struct {
				Revision int64    `json:"revision"`
				Paths    []string `json:"paths"`
			} `json:"changes"`
		}
		Expect(json.Unmarshal(out.Result, &base)).To(Succeed())
		Expect(base.Changes).ToNot(BeEmpty())
		since := base.Changes[len(base.Changes)-1].Revision

		f.put("alice", "/proj/sub/b.txt", "y")
		f.put("alice", "/elsewhere/c.txt", "z") // outside every mount
		code, out = f.call("secret", "op1", "workspace.changes", `{"since":`+strconv.FormatInt(since, 10)+`,`+mounts+`}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var got struct {
			Changes []struct {
				Paths []string `json:"paths"`
			} `json:"changes"`
			Truncated bool `json:"truncated"`
		}
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Changes).To(HaveLen(1))
		Expect(got.Changes[0].Paths).To(ConsistOf("proj/sub", "proj/sub/b.txt"), "the new folder and the file; nothing from outside the mount")
		Expect(got.Truncated).To(BeFalse())
	})

	It("materializes only the paths it is given", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "x")
		f.put("alice", "/proj/sub/b.txt", "y")
		f.live("alice", "op1", "act")
		code, out := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1","paths":["proj/sub"]}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		got, err := os.ReadFile(filepath.Join(f.data, "sandbox", "run1", "proj", "sub", "b.txt"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(got)).To(Equal("y"))
		_, err = os.Stat(filepath.Join(f.data, "sandbox", "run1", "proj", "a.txt"))
		Expect(os.IsNotExist(err)).To(BeTrue(), "a path that was not asked for is built: %v", err)
	})

	It("refuses paths that leave the tree", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "x")
		f.live("alice", "op1", "act")
		for _, bad := range []string{`"../x"`, `"/abs"`, `""`, `"a/../../x"`} {
			code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run`+strconv.Itoa(len(bad))+`","paths":[`+bad+`]}`)
			Expect(code).To(Equal(http.StatusBadRequest), bad)
		}
	})

	It("exports a file of the user and never one of another user", func() {
		f := newWSFixture()
		f.put("alice", "/doc.txt", "mine")
		f.put("bob", "/doc.txt", "bob's")
		f.live("alice", "op1", "read")
		code, out := f.call("secret", "op1", "workspace.export", `{"path":"/doc.txt","to":"out/doc.txt"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		got, err := os.ReadFile(filepath.Join(f.data, "sandbox", "out", "doc.txt"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(got)).To(Equal("mine"))
		code, _ = f.call("secret", "op1", "workspace.export", `{"path":"../bob/doc.txt","to":"out/x.txt"}`)
		Expect(code).To(Equal(http.StatusBadRequest))
		for _, to := range []string{"../x.txt", "/tmp/x.txt", "out/../../x.txt", "out/", ""} {
			body, _ := json.Marshal(map[string]string{"path": "/doc.txt", "to": to})
			code, _ = f.call("secret", "op1", "workspace.export", string(body))
			Expect(code).To(Equal(http.StatusBadRequest), "to %q", to)
		}
	})

	It("imports a file as the user of the request and refuses a link", func() {
		f := newWSFixture()
		f.live("alice", "op1", "act")
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "made.txt"), []byte("from the add-on"), 0o600)).To(Succeed())
		code, out := f.call("secret", "op1", "workspace.import", `{"from":"made.txt","path":"/made.txt"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		abs, _ := f.files.Abs("alice", "/made.txt")
		_, node, err := f.files.Store().Open(context.Background(), f.files.Actor("alice"), abs)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.Size).To(BeNumerically("==", len("from the add-on")))
		secret := filepath.Join(GinkgoT().TempDir(), "secret.txt")
		Expect(os.WriteFile(secret, []byte("host secret"), 0o600)).To(Succeed())
		Expect(os.Symlink(secret, filepath.Join(f.data, "sandbox", "evil.txt"))).To(Succeed())
		code, _ = f.call("secret", "op1", "workspace.import", `{"from":"evil.txt","path":"/evil.txt"}`)
		Expect(code).To(BeNumerically(">=", 400))
		code, _ = f.call("secret", "op1", "workspace.import", `{"from":"../outside.txt","path":"/o.txt"}`)
		Expect(code).To(Equal(http.StatusBadRequest))
	})

	It("names the change of an imported file after the write, not as an upload by the person", func() {
		f := newWSFixture()
		f.live("alice", "op1", "act")
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "plan.docx"), []byte("x"), 0o600)).To(Succeed())
		code, out := f.call("secret", "op1", "workspace.import", `{"from":"plan.docx","path":"/plan.docx"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		abs, _ := f.files.Abs("alice", "/plan.docx")
		hist, err := f.files.Store().History(context.Background(), f.files.Actor("alice"), workspace.HistoryQuery{Path: abs, Limit: 5})
		Expect(err).ToNot(HaveOccurred())
		Expect(hist).ToNot(BeEmpty())
		Expect(hist[0].Title).To(Equal("Write plan.docx"))
	})

	It("keeps both files when the file changed after the add-on read it", func() {
		f := newWSFixture()
		f.put("alice", "/doc.txt", "first")
		f.live("alice", "op1", "act")
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "mine.txt"), []byte("mine"), 0o600)).To(Succeed())
		// The add-on read version 1 of the file; the user then saved another.
		abs, _ := f.files.Abs("alice", "/doc.txt")
		_, err := f.files.Store().Put(context.Background(), f.files.Actor("alice"), abs, strings.NewReader("second"), workspace.PutOptions{Overwrite: true})
		Expect(err).ToNot(HaveOccurred())
		code, out := f.call("secret", "op1", "workspace.import", `{"from":"mine.txt","path":"/doc.txt","baseVersion":1}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var got struct {
			Path       string `json:"path"`
			ConflictOf string `json:"conflictOf"`
		}
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.ConflictOf).To(Equal("/doc.txt"))
		Expect(got.Path).ToNot(Equal("/doc.txt"))
	})

	It("commits once for a repeated operation", func() {
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "hello")
		f.live("alice", "op1", "act")
		code, _ := f.call("secret", "op1", "workspace.materialize", `{`+mounts+`,"dir":"run1"}`)
		Expect(code).To(Equal(http.StatusOK))
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "run1", "upper.tar"), upperTar("proj/new.txt", "x"), 0o600)).To(Succeed())
		body := `{` + mounts + `,"dir":"run1","base":0,"title":"run"}`
		_, first := f.call("secret", "op1", "workspace.commit", body)
		_, second := f.call("secret", "op1", "workspace.commit", body)
		Expect(string(second.Result)).To(Equal(string(first.Result)))
	})

	It("saves each of two different layers that one call commits", func() {
		// A call commits twice when its sandbox is brought up to date first:
		// what an earlier call left, then what its own command wrote.
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "hello")
		f.live("alice", "op1", "act")
		for i, name := range []string{"proj/first.txt", "proj/second.txt"} {
			dir := "run" + strconv.Itoa(i)
			Expect(os.MkdirAll(filepath.Join(f.data, "sandbox", dir), 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(f.data, "sandbox", dir, "upper.tar"), upperTar(name, "x"), 0o600)).To(Succeed())
			code, out := f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"`+dir+`","base":0,"title":"run"}`)
			Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		}
		for _, name := range []string{"/proj/first.txt", "/proj/second.txt"} {
			abs, err := f.files.Abs("alice", name)
			Expect(err).ToNot(HaveOccurred())
			_, err = f.files.Store().Stat(context.Background(), f.files.Actor("alice"), abs)
			Expect(err).ToNot(HaveOccurred(), "%s was not saved", name)
		}
	})

	It("says that a commit ran out of time, and logs the cause", func() {
		var log bytes.Buffer
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(&log, nil), xlog.LogLevelInfo))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text")) })
		f := newWSFixture()
		f.put("alice", "/proj/a.txt", "hello")
		f.live("alice", "op1", "act")
		Expect(os.MkdirAll(filepath.Join(f.data, "sandbox", "run1"), 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(f.data, "sandbox", "run1", "upper.tar"), upperTar("proj/new.txt", "x"), 0o600)).To(Succeed())
		f.host.Store = slowCommitStore{f.host.Store}
		spec := f.b.specs["workspace.commit"]
		spec.Timeout = 50 * time.Millisecond
		f.b.specs["workspace.commit"] = spec
		code, out := f.call("secret", "op1", "workspace.commit", `{`+mounts+`,"dir":"run1","base":0,"title":"run"}`)
		Expect(code).To(Equal(http.StatusGatewayTimeout))
		Expect(out.Error).ToNot(BeNil())
		Expect(out.Error.Code).To(Equal("timeout"))
		Expect(out.Error.Message).To(ContainSubstring("longer than its limit"))
		Expect(log.String()).To(And(ContainSubstring("workspace.commit"), ContainSubstring("addon=sandbox"), ContainSubstring("deadline exceeded")))
	})

	It("gives an add-on outside the allowlist no workspace operation", func() {
		f := newWSFixture()
		h := f.b.Handler("sandbox", "secret", []string{"finetune."})
		f.h = h
		f.live("alice", "op1", "act")
		code, out := f.call("secret", "op1", "workspace.changes", `{}`)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(out.Error.Code).To(Equal("unknown_op"))
	})
})

var _ = Describe("The time of the operations that move a whole tree", func() {
	It("leaves the add-on's own deadline in charge for as long as an action call runs", func() {
		b := &Broker{specs: map[string]Spec{}}
		Expect(RegisterWorkspace(b, &WorkspaceHost{
			Store:     &admissionWorkspaceStore{},
			Principal: func(contract.Actor) string { return "" },
			DataDir:   func(string) string { return "" },
			Access:    func(context.Context, string, string) (session.Access, error) { return session.Access{}, nil },
		})).To(Succeed())
		Expect(b.specs["workspace.materialize"].Timeout).To(BeNumerically(">=", contract.ActTimeout))
		Expect(b.specs["workspace.commit"].Timeout).To(BeNumerically(">=", contract.ActTimeout))
	})
})
