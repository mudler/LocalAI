// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	chatstore "github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// openStore changes what Open gives back, to fail a copy midway or to answer
// with another node than the one asked for.
type openStore struct {
	workspace.Store
	change func(io.ReadSeekCloser, workspace.Node) (io.ReadSeekCloser, workspace.Node)
}

func (s openStore) Open(ctx context.Context, a workspace.Actor, p string) (io.ReadSeekCloser, workspace.Node, error) {
	rc, n, err := s.Store.Open(ctx, a, p)
	if err != nil {
		return nil, n, err
	}
	rc, n = s.change(rc, n)
	return rc, n, nil
}

// brokenReader gives a few bytes and then the error err.
type brokenReader struct {
	io.ReadSeekCloser
	sent bool
	err  error
}

func (r *brokenReader) Read(p []byte) (int, error) {
	if r.sent {
		return 0, r.err
	}
	r.sent = true
	return copy(p, "ha"), nil
}

const outsideMessage = "path is outside the folder of this chat; copy the file there first"

var _ = Describe("workspace.export.chat", func() {
	var (
		f    *wsFixture
		save func(chat, name, content string) string
		ops  int
	)
	// BeforeEach makes a scoped chat c1 and an unscoped chat "plain" of
	// alice, each with its folder, and files all around them.
	BeforeEach(func() {
		ctx := context.Background()
		f = newWSFixture()
		f.scopedChat(workspace.ModeWrite)
		for rel, content := range map[string]string{
			"/secret.txt":                   outsideMarker,
			"/Acme/secret.txt":              outsideMarker,
			"/Chats/other/secret.txt":       outsideMarker,
			"/Chats/c1-other/secret.txt":    outsideMarker,
			"/Chats/plain-other/x":          outsideMarker,
			"/Chats/c1/work/a b é 1.png":    "mine",
			"/Chats/plain/work/a b é 1.png": "mine",
		} {
			f.put("alice", rel, content)
		}
		admin := workspace.Actor{Principal: files.AdminPrincipal}
		ws := f.files.Store()
		for _, dir := range []string{"/shared/team", "/builtin-skills"} {
			_, err := ws.Mkdir(ctx, admin, dir)
			if err != nil {
				Expect(err).To(MatchError(workspace.ErrExists))
			}
			_, err = ws.Put(ctx, admin, dir+"/secret.txt", strings.NewReader(outsideMarker), workspace.PutOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(ws.Grant(ctx, admin, "alice", dir, workspace.ModeRead)).To(Succeed())
		}
		// plain and ghost are chats without an agent folder. ghost has no
		// folder to give: it stands for an incognito chat.
		for _, id := range []string{"plain", "ghost"} {
			f.chats[id] = func() (session.Access, error) {
				a := files.UserActor("alice")
				a.ChatID = id
				v, err := session.BuildView(ctx, ws, a, session.HomePath("alice"), "", []session.SharedRoot{{Path: "/shared/team", Mode: workspace.ModeRead}}, slog.New(slog.DiscardHandler))
				if err != nil {
					return session.Access{}, err
				}
				return session.NewAccess(a, v)
			}
		}
		folders := map[string]string{"c1": "/Chats/c1", "plain": "/Chats/plain"}
		f.host.ChatFolder = func(_ context.Context, principal, chat string) (string, error) {
			rel, ok := folders[chat]
			if !ok || principal != "alice" {
				return "", errors.New("this chat keeps no file")
			}
			return f.files.Abs(principal, rel)
		}
		chats, err := chatstore.NewJSON("")
		Expect(err).ToNot(HaveOccurred())
		f.files.SetOutputStore(chats)
		for _, c := range []string{"c1", "plain", "ghost"} {
			Expect(chats.CreateChat(ctx, session.ChatRecord{Principal: "alice", ID: c})).To(Succeed())
		}
		f.host.Outputs = func(ctx context.Context, a workspace.Actor, guest string) (io.ReadCloser, int64, bool, error) {
			if !strings.HasPrefix(guest, files.OutputPrefix) {
				return nil, 0, false, nil
			}
			rd, n, err := f.files.OpenOutput(ctx, a, guest)
			if err != nil {
				return nil, 0, true, err
			}
			return rd, n.Size, true, nil
		}
		save = func(chat, name, content string) string {
			p, err := f.files.SaveOutput(ctx, workspace.Actor{Principal: "alice", ChatID: chat}, name, int64(len(content)), strings.NewReader(content))
			Expect(err).ToNot(HaveOccurred())
			return p
		}
	})

	// export makes the call under a live read request of the chat.
	export := func(chat, path, to string) (int, contract.HostResponse) {
		ops++
		op := fmt.Sprintf("chatexport-%d", ops)
		f.bound("alice", chat, op, "read")
		body, err := json.Marshal(contract.ChatExportRequest{Path: path, To: to})
		Expect(err).ToNot(HaveOccurred())
		return f.call("secret", op, "workspace.export.chat", string(body))
	}
	data := func(rel string) string { return filepath.Join(f.data, "sandbox", rel) }
	result := func(code int, out contract.HostResponse) contract.ChatExportResult {
		ExpectWithOffset(1, code).To(Equal(http.StatusOK), "%+v", out.Error)
		var r contract.ChatExportResult
		ExpectWithOffset(1, json.Unmarshal(out.Result, &r)).To(Succeed())
		return r
	}
	refused := func(code int, out contract.HostResponse, note string) {
		ExpectWithOffset(1, code).To(Equal(http.StatusBadRequest), "%s: %+v", note, out.Error)
		ExpectWithOffset(1, out.Error.Code).To(Equal(contract.HostBadRequest), note)
		ExpectWithOffset(1, f.dataHolds(outsideMarker)).To(BeFalse(), note)
		ExpectWithOffset(1, data("out")).ToNot(BeADirectory(), "%s: a refused call writes nothing", note)
	}

	DescribeTable("copies a file of the folder of the chat",
		func(chat, path string) {
			r := result(export(chat, path, "in/got.png"))
			Expect(r.Name).To(Equal("a b é 1.png"))
			Expect(r.Size).To(BeEquivalentTo(4))
			Expect(r.Version).To(Equal(f.stat("alice", "/Chats/"+chat+"/work/a b é 1.png").Version))
			Expect(r.Version).To(BeNumerically(">", 0))
			Expect(os.ReadFile(data("in/got.png"))).To(BeEquivalentTo("mine"))
		},
		Entry("scoped, chat mount", "c1", "/workspace/chat/work/a b é 1.png"),
		Entry("scoped, home spelling", "c1", "/workspace/home/Chats/c1/work/a b é 1.png"),
		Entry("scoped, short home spelling", "c1", "/Chats/c1/work/a b é 1.png"),
		Entry("unscoped, home spelling", "plain", "/workspace/home/Chats/plain/work/a b é 1.png"),
		Entry("unscoped, short home spelling", "plain", "/Chats/plain/work/a b é 1.png"),
	)

	It("copies a file that a tool published to the same chat", func() {
		for _, chat := range []string{"c1", "plain"} {
			p := save(chat, "report.txt", "published "+chat)
			Expect(result(export(chat, p, chat+".txt"))).To(Equal(contract.ChatExportResult{Name: "report.txt", Size: int64(len("published " + chat))}))
			Expect(os.ReadFile(data(chat + ".txt"))).To(BeEquivalentTo("published " + chat))
		}
	})

	It("refuses every file outside the folder of the chat", func() {
		common := []string{
			"", "/", "secret.txt", "/secret.txt", "/workspace/home/secret.txt",
			"/users/alice/secret.txt", "/workspace/home", "/Chats",
			"/Chats/other/secret.txt", "/workspace/home/Chats/other/secret.txt",
			"/workspace/shared-team/secret.txt", "/workspace/shared-builtin-skills/secret.txt",
			"/workspace/shared-skills/secret.txt", "/workspace/nowhere/x",
			save("ghost", "secret.txt", outsideMarker),
			files.OutputPrefix, files.OutputPrefix + "../home/secret.txt",
		}
		for chat, paths := range map[string][]string{
			"plain": {
				"/Chats/plain", "/Chats/plain/", "/workspace/home/Chats/plain",
				"Chats/plain/../secret.txt", "/Chats/plain/../other/secret.txt",
				"/workspace/home/Chats/plain-other/x", "/Chats/plain-other/x",
				"/Chats/c1/work/a b é 1.png",
				save("c1", "secret.txt", outsideMarker),
			},
			"c1": {
				"/workspace/chat", "/workspace/chat/", "/Chats/c1", "/workspace/home/Chats/c1",
				"Chats/c1/../x", "/workspace/chat/../home/secret.txt",
				"/workspace/home/Chats/c1-other/secret.txt", "/Chats/c1-other/secret.txt",
				"/a.txt", "a.txt", "/workspace/home/a.txt", "/workspace/home/secret.txt",
				save("plain", "secret.txt", outsideMarker),
			},
		} {
			for _, p := range append(paths, common...) {
				code, out := export(chat, p, "out/x")
				refused(code, out, chat+" "+p)
			}
		}
	})

	It("refuses places that the access of the chat does reach", func() {
		x, err := f.chats["plain"]()
		Expect(err).ToNot(HaveOccurred())
		for _, p := range []string{"/secret.txt", "/workspace/shared-team/secret.txt", "/workspace/shared-builtin-skills/secret.txt"} {
			// The file tools read it, so the refusal is of this operation.
			t, err := x.Place().Resolve(p)
			Expect(err).ToNot(HaveOccurred(), p)
			rc, _, err := f.host.Store.Open(context.Background(), x.Actor(), t.Abs)
			Expect(err).ToNot(HaveOccurred(), p)
			Expect(rc.Close()).To(Succeed())
			code, out := export("plain", p, "out/x")
			refused(code, out, p)
		}
	})

	It("says what to do about a path outside the folder", func() {
		code, out := export("plain", "/secret.txt", "out/x")
		refused(code, out, "home file")
		Expect(out.Error.Message).To(Equal(outsideMessage))
	})

	It("keeps paths that only look like a way out inside the folder", func() {
		for _, p := range escapes {
			code, out := export("plain", "/Chats/plain/"+p, "out/x")
			Expect(code).To(BeElementOf(http.StatusBadRequest, http.StatusNotFound), "%q: %+v", p, out.Error)
			code, out = export("c1", p, "out/x")
			Expect(code).To(BeElementOf(http.StatusBadRequest, http.StatusNotFound), "%q: %+v", p, out.Error)
		}
		Expect(f.dataHolds(outsideMarker)).To(BeFalse())
	})

	It("refuses a folder inside the chat folder", func() {
		code, out := export("plain", "/Chats/plain/work", "out/x")
		refused(code, out, "folder")
	})

	It("answers not_found for a file the folder does not hold", func() {
		code, out := export("plain", "/Chats/plain/none.txt", "out/x")
		Expect(code).To(Equal(http.StatusNotFound), "%+v", out.Error)
		Expect(out.Error.Code).To(Equal(contract.HostNotFound))
	})

	It("does not translate the chat mount where the chat has none", func() {
		code, out := export("plain", "/workspace/chat/work/a b é 1.png", "out/x")
		refused(code, out, "no chat mount")
		Expect(out.Error.Message).To(Equal(outsideMessage))
	})

	It("refuses a call that no usable chat made", func() {
		own := "/Chats/plain/work/a b é 1.png"
		published := save("ghost", "mine.txt", "mine")
		for _, p := range []string{own, published} {
			// A chat that keeps no file.
			code, out := export("ghost", p, "out/x")
			refused(code, out, "incognito "+p)
		}
		// A chat that does not exist.
		code, out := export("gone", own, "out/x")
		refused(code, out, "no such chat")

		body := `{"path":"` + own + `","to":"out/x"}`
		// No chat binding.
		f.live("alice", "unbound", "read")
		code, out = f.call("secret", "unbound", "workspace.export.chat", body)
		refused(code, out, "no binding")
		// A binding that names another user.
		e := env("sandbox", "theirs", "read", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = "alice"
		DeferCleanup(f.inflight.BeginBound(e, Binding{Principal: "bob", ChatID: "plain"}))
		code, out = f.call("secret", "theirs", "workspace.export.chat", body)
		refused(code, out, "another user's binding")
		// A host that cannot name chat folders.
		f.host.ChatFolder = nil
		code, out = export("plain", own, "out/x")
		refused(code, out, "no ChatFolder")
	})

	It("refuses an act call without a chat binding, whatever its resource names", func() {
		f.host.Chat = func(context.Context, string, string) string { return "plain" }
		e := env("sandbox", "unbound-act", "act", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = "alice"
		e.Request.ResourceID = "resource-of-plain"
		DeferCleanup(f.inflight.Begin(e))
		code, out := f.call("secret", "unbound-act", "workspace.export.chat", `{"path":"/Chats/plain/work/a b é 1.png","to":"out/x"}`)
		refused(code, out, "unbound act call")
	})

	// Each of these keeps the binding of the chat, so only its kind refuses it.
	DescribeTable("refuses a request that is not a call of the chat itself",
		func(begin func(contract.Envelope, Binding), errCode string) {
			e := env("sandbox", "other-kind", "read", time.Now().Add(time.Minute))
			e.Authority.Actor.UserID = "alice"
			begin(e, Binding{Principal: "alice", ChatID: "plain"})
			code, out := f.call("secret", "other-kind", "workspace.export.chat", `{"path":"/Chats/plain/work/a b é 1.png","to":"out/x"}`)
			Expect(code).To(Equal(http.StatusForbidden), "%+v", out.Error)
			Expect(out.Error.Code).To(Equal(errCode))
			Expect(data("out")).ToNot(BeADirectory())
		},
		Entry("a job lease", func(e contract.Envelope, b Binding) {
			end := f.inflight.BeginRuntime(e, b, true, "inc")
			Expect(f.inflight.Lease("sandbox", e.Request.OperationID, "inc", "job-1", time.Now().Add(time.Minute))).To(Succeed())
			end()
		}, contract.HostScope),
		Entry("a paired client", func(e contract.Envelope, b Binding) {
			e.Authority.Actor.CredentialID = contract.ClientCredentialPrefix + "phone"
			DeferCleanup(f.inflight.BeginBound(e, b))
		}, contract.HostUnknownOp),
		Entry("a delivered event", func(e contract.Envelope, _ Binding) {
			end, err := f.inflight.BeginDelivery(e, "inc", contract.EventChain{Trace: "ev-1", Hops: 1}, privacy.Normal)
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(end)
		}, contract.HostScope),
	)

	It("refuses a chat folder that the host names as empty", func() {
		f.host.ChatFolder = func(context.Context, string, string) (string, error) { return "", nil }
		code, out := export("plain", "/secret.txt", "out/x")
		refused(code, out, "empty folder")
	})

	It("keeps no copy for a zero-retention call", func() {
		e := env("sandbox", "private", "read", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = "alice"
		ctx := WithBinding(privacy.WithLevel(context.Background(), privacy.ZeroRetention), Binding{Principal: "alice", ChatID: "plain"})
		DeferCleanup(f.inflight.BeginCall(ctx, e, ""))
		code, out := f.call("secret", "private", "workspace.export.chat", `{"path":"/Chats/plain/work/a b é 1.png","to":"out/x"}`)
		refused(code, out, "zero retention")
	})

	It("writes nothing outside the data directory", func() {
		outside := GinkgoT().TempDir()
		host := filepath.Join(outside, "host.txt")
		Expect(os.WriteFile(host, []byte("host"), 0o600)).To(Succeed())
		Expect(os.Symlink(host, data("link"))).To(Succeed())
		Expect(os.Symlink(outside, data("linkdir"))).To(Succeed())
		for _, to := range []string{"", "/x", filepath.Join(outside, "x"), "../x", "a/../../x", "a/..", "dir/", "link", "linkdir/x"} {
			code, out := export("plain", "/Chats/plain/work/a b é 1.png", to)
			Expect(code).To(Equal(http.StatusBadRequest), "to %q: %+v", to, out.Error)
		}
		Expect(os.ReadFile(host)).To(BeEquivalentTo("host"))
		entries, err := os.ReadDir(outside)
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(HaveLen(1))
		Expect(filepath.Join(f.data, "x")).ToNot(BeAnExistingFile())
	})

	DescribeTable("leaves no file when the copy fails",
		func(failure error) {
			Expect(os.WriteFile(data("x"), []byte("an earlier copy"), 0o600)).To(Succeed())
			f.host.Store = openStore{f.host.Store, func(rc io.ReadSeekCloser, n workspace.Node) (io.ReadSeekCloser, workspace.Node) {
				return &brokenReader{ReadSeekCloser: rc, err: failure}, n
			}}
			code, out := export("plain", "/Chats/plain/work/a b é 1.png", "x")
			Expect(code).To(Equal(http.StatusServiceUnavailable), "%+v", out.Error)
			Expect(data("x")).ToNot(BeAnExistingFile())
		},
		Entry("a read error", errors.New("disk gone")),
		Entry("a source shorter than its size", io.EOF),
	)

	It("checks the file that it opened, not only the path that was asked", func() {
		secret := f.stat("alice", "/secret.txt")
		for note, change := range map[string]func(*workspace.Node){
			"a node outside the folder": func(n *workspace.Node) { n.Path = secret.Path },
			"a node that is no file":    func(n *workspace.Node) { n.Kind = workspace.KindDir },
			"a node over the limit":     func(n *workspace.Node) { n.Size = maxCopyBytes + 1 },
		} {
			store := f.host.Store
			f.host.Store = openStore{store, func(rc io.ReadSeekCloser, n workspace.Node) (io.ReadSeekCloser, workspace.Node) {
				change(&n)
				return rc, n
			}}
			code, out := export("plain", "/Chats/plain/work/a b é 1.png", "out/x")
			refused(code, out, note)
			f.host.Store = store
		}
	})

	It("is not covered by a grant of its own for workspace.export", func() {
		f.h = f.b.Handler("sandbox", "secret", []string{"workspace.export.chat"})
		result(export("plain", "/Chats/plain/work/a b é 1.png", "x"))
		f.bound("alice", "plain", "wide", "read")
		code, out := f.call("secret", "wide", "workspace.export", `{"path":"/secret.txt","to":"y"}`)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(out.Error.Code).To(Equal(contract.HostUnknownOp))
		Expect(f.dataHolds(outsideMarker)).To(BeFalse())
	})

	DescribeTable("is told by delegation.get",
		func(grants []string, delegated, want bool) {
			store, err := delegations.NewFileStore("")
			Expect(err).ToNot(HaveOccurred())
			Expect(RegisterDelegated(f.b, &DelegatedHost{
				Store:     store,
				Principal: func(a contract.Actor) string { return a.UserID },
				Binding:   func(context.Context, string) (NotifyBinding, error) { return NotifyBinding{}, ErrNotFound },
				Post:      func(context.Context, NotifyPost) (bool, []contract.MessageFileResult, error) { return false, nil, nil },
			})).To(Succeed())
			if delegated {
				_, err = store.Put(context.Background(), "alice", "sandbox", "", "m1", time.Now())
				Expect(err).ToNot(HaveOccurred())
			}
			f.h = f.b.Handler("sandbox", "secret", grants)
			f.live("alice", "get", "read")
			code, out := f.call("secret", "get", contract.DelegationGetOp, `{}`)
			Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
			var v contract.DelegationView
			Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
			Expect(v.Delegation != "").To(Equal(delegated))
			Expect(v.ChatExport).ToNot(BeNil())
			Expect(v.SupportsChatExport()).To(Equal(want))
		},
		Entry("granted", []string{"delegation.", "workspace.export.chat"}, true, true),
		Entry("granted, no delegation", []string{"delegation.", "workspace.export.chat"}, false, true),
		Entry("covered by workspace.export", []string{"delegation.", "workspace.export"}, true, true),
		Entry("not granted", []string{"delegation.", "workspace.import"}, true, false),
		Entry("not granted, no delegation", []string{"delegation."}, false, false),
	)
})
