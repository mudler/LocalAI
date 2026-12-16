// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// chatFilesFixture is a workspace fixture whose host knows the folders of the
// chats of alice: Chats/<chat> for "plain" and the scoped chat "c1". It
// records the chats whose clients were told that their files changed.
type chatFilesFixture struct {
	*wsFixture
	announced []string
}

func newChatFilesFixture() *chatFilesFixture {
	f := &chatFilesFixture{wsFixture: newWSFixture()}
	f.host.ChatFolder = func(ctx context.Context, p, chat string) (string, error) {
		if p != "alice" || (chat != "plain" && chat != "c1") {
			return "", errors.New("no such chat")
		}
		f.put("alice", "/Chats/"+chat+"/.keep", "")
		return f.files.Abs("alice", "/Chats/"+chat)
	}
	f.host.ChatFilesChanged = func(_ context.Context, p, chat string) { f.announced = append(f.announced, p+"/"+chat) }
	f.made("export.pdf", "%PDF-1.4 the invoice")
	Expect(f.files.EnsureHome(context.Background(), "alice")).To(Succeed())
	return f
}

// made writes a file into the data directory of the add-on.
func (f *chatFilesFixture) made(name, content string) {
	Expect(os.WriteFile(filepath.Join(f.data, "sandbox", name), []byte(content), 0o600)).To(Succeed())
}

// apply records a live apply request of the add-on made for a chat, marked as
// the apply of a write tool that declares chatFiles when files is set.
func (f *chatFilesFixture) apply(user string, b Binding, op, scope string, files bool) {
	e := env("sandbox", op, scope, time.Now().Add(time.Minute))
	e.Authority.Actor.UserID = user
	if files {
		DeferCleanup(f.inflight.BeginRuntimeChatFiles(e, b, "", contract.EventChain{}, privacy.Normal))
		return
	}
	DeferCleanup(f.inflight.BeginRuntime(e, b, b.Valid(), ""))
}

func (f *chatFilesFixture) importInto(op string, args map[string]any) (int, contract.HostResponse) {
	body, _ := json.Marshal(args)
	return f.call("secret", op, "workspace.import", string(body))
}

var _ = Describe("workspace.import from the apply of a chat's write tool", Label("chatfiles"), func() {
	alicePlain := Binding{Principal: "alice", ChatID: "plain"}
	save := map[string]any{"from": "export.pdf", "path": "invoice-7.pdf", "chatFolder": true}

	It("saves a new file into the folder of an unscoped chat", func() {
		f := newChatFilesFixture()
		f.apply("alice", alicePlain, "op1", "apply", true)
		code, out := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var got struct {
			Path       string `json:"path"`
			ConflictOf string `json:"conflictOf"`
		}
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Path).To(Equal("/Chats/plain/invoice-7.pdf"))
		Expect(got.ConflictOf).To(BeEmpty())
		Expect(f.read("alice", "/Chats/plain/invoice-7.pdf")).To(Equal("%PDF-1.4 the invoice"))
		Expect(f.announced).To(Equal([]string{"alice/plain"}))
	})

	It("saves into the chat folder of a scoped chat, never into the agent's folder", func() {
		f := newChatFilesFixture()
		f.scopedChat(workspace.ModeWrite)
		before := f.outsideFiles()
		f.apply("alice", Binding{Principal: "alice", ChatID: "c1"}, "op1", "apply", true)
		code, out := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var got struct{ Path string }
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Path).To(Equal("/workspace/chat/invoice-7.pdf"))
		Expect(f.read("alice", "/Chats/c1/invoice-7.pdf")).To(Equal("%PDF-1.4 the invoice"))
		Expect(f.read("alice", "/Acme/invoice-7.pdf")).To(BeEmpty())
		Expect(f.outsideFiles()).To(Equal(before))
	})

	It("never replaces a file: a taken name gives the new file another name", func() {
		f := newChatFilesFixture()
		f.put("alice", "/Chats/plain/invoice-7.pdf", "the person's own file")
		f.apply("alice", alicePlain, "op1", "apply", true)
		code, out := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var got struct {
			Path       string `json:"path"`
			ConflictOf string `json:"conflictOf"`
		}
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.ConflictOf).To(Equal("/Chats/plain/invoice-7.pdf"))
		Expect(got.Path).ToNot(Equal(got.ConflictOf))
		Expect(f.read("alice", "/Chats/plain/invoice-7.pdf")).To(Equal("the person's own file"))
		Expect(f.read("alice", got.Path)).To(Equal("%PDF-1.4 the invoice"))
	})

	It("refuses an overwrite, a version, or a path outside the chat folder", func() {
		f := newChatFilesFixture()
		f.put("alice", "/Chats/plain/invoice-7.pdf", "the person's own file")
		f.put("alice", "/notes.txt", "home file")
		f.apply("alice", alicePlain, "op1", "apply", true)
		for _, args := range []map[string]any{
			{"from": "export.pdf", "path": "invoice-7.pdf", "chatFolder": true, "overwrite": true},
			{"from": "export.pdf", "path": "invoice-7.pdf", "chatFolder": true, "baseVersion": 1},
			{"from": "export.pdf", "path": "/notes.txt"},
			{"from": "export.pdf", "path": "/notes.txt", "overwrite": true},
			{"from": "export.pdf", "path": "/Chats/plain/x.pdf"},
		} {
			code, _ := f.importInto("op1", args)
			Expect(code).To(Equal(http.StatusBadRequest), "%v", args)
		}
		Expect(f.read("alice", "/Chats/plain/invoice-7.pdf")).To(Equal("the person's own file"))
		Expect(f.read("alice", "/notes.txt")).To(Equal("home file"))
		Expect(f.read("alice", "/Chats/plain/x.pdf")).To(BeEmpty())
		Expect(f.announced).To(BeEmpty())
	})

	It("takes a file name only", func() {
		f := newChatFilesFixture()
		f.scopedChat(workspace.ModeWrite)
		before := f.outsideFiles()
		f.apply("alice", Binding{Principal: "alice", ChatID: "c1"}, "op1", "apply", true)
		for _, p := range append([]string{"", ".", "..", "a/b.pdf", "/x.pdf", "x/", "../x.pdf", `..\x.pdf`, `a\b.pdf`, "/workspace/home/x.pdf"}, escapes...) {
			code, out := f.importInto("op1", map[string]any{"from": "export.pdf", "path": p, "chatFolder": true})
			if code == http.StatusOK {
				// An encoded or look-alike name is one literal name in the
				// chat folder.
				var got struct{ Path string }
				Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
				Expect(filepath.Dir(got.Path)).To(Equal("/workspace/chat"), "path %q", p)
				continue
			}
			Expect(code).To(Equal(http.StatusBadRequest), "path %q: %+v", p, out.Error)
		}
		Expect(f.outsideFiles()).To(Equal(before), "nothing outside the folders changed")
	})

	It("refuses an apply that is not marked, as before", func() {
		f := newChatFilesFixture()
		f.apply("alice", alicePlain, "op1", "apply", false)
		code, out := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(out.Error.Code).To(Equal(contract.HostScope))
		Expect(f.read("alice", "/Chats/plain/invoice-7.pdf")).To(BeEmpty())
	})

	It("refuses a marked request that is no apply, or that no chat made", func() {
		f := newChatFilesFixture()
		for i, c := range []struct {
			scope string
			b     Binding
		}{
			{"preview", alicePlain},
			{"read", alicePlain},
			{"apply", Binding{}},
			{"apply", Binding{Principal: "alice"}},
		} {
			op := "op" + string(rune('a'+i))
			f.apply("alice", c.b, op, c.scope, true)
			code, out := f.importInto(op, save)
			Expect(code).To(Equal(http.StatusForbidden), "%+v", c)
			Expect(out.Error.Code).To(Equal(contract.HostScope))
		}
		Expect(f.read("alice", "/Chats/plain/invoice-7.pdf")).To(BeEmpty())
	})

	It("refuses a chat of another user, or a chat the host does not know", func() {
		f := newChatFilesFixture()
		f.put("bob", "/x.txt", "bob")
		// The binding names bob's chat while the actor is alice.
		f.apply("alice", Binding{Principal: "bob", ChatID: "plain"}, "op1", "apply", true)
		code, _ := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusBadRequest))
		// A chat that exists for the access but has no folder for the host.
		f.apply("alice", Binding{Principal: "alice", ChatID: "chat1"}, "op2", "apply", true)
		code, _ = f.importInto("op2", save)
		Expect(code).To(Equal(http.StatusBadRequest))
		Expect(f.read("alice", "/Chats/plain/invoice-7.pdf")).To(BeEmpty())
		Expect(f.read("alice", "/Chats/chat1/invoice-7.pdf")).To(BeEmpty())
		Expect(f.announced).To(BeEmpty())
	})

	It("refuses a chat folder import of a call that no chat made", func() {
		f := newChatFilesFixture()
		f.live("alice", "op1", "act")
		code, _ := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusBadRequest))
	})

	It("needs the grant of workspace.import", func() {
		f := newChatFilesFixture()
		f.h = f.b.Handler("sandbox", "secret", []string{"workspace.export"})
		f.apply("alice", alicePlain, "op1", "apply", true)
		code, out := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(out.Error.Code).To(Equal(contract.HostUnknownOp))
	})

	It("needs the chats feature of the actor", func() {
		f := newChatFilesFixture()
		f.b.has = func(string, string) bool { return false }
		f.apply("alice", alicePlain, "op1", "apply", true)
		code, out := f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(out.Error.Code).To(Equal(contract.HostFeature))
	})

	It("keeps the act route of an action as it was", func() {
		f := newChatFilesFixture()
		f.bound("alice", "plain", "op1", "act")
		code, out := f.importInto("op1", map[string]any{"from": "export.pdf", "path": "/Reports/a.pdf"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(f.read("alice", "/Reports/a.pdf")).To(Equal("%PDF-1.4 the invoice"))
		Expect(f.announced).To(BeEmpty())
		code, out = f.importInto("op1", save)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(f.read("alice", "/Chats/plain/invoice-7.pdf")).To(Equal("%PDF-1.4 the invoice"))
	})

	It("lets only an act operation run under the apply of a chat's write tool", func() {
		b := New(NewInFlight(), always, contract.DefaultLimits())
		err := b.Register(Spec{Op: "x.y", Scope: "read", Feature: "chats", ChatFiles: true, Handler: func(context.Context, Call) (json.RawMessage, error) { return nil, nil }})
		Expect(err).To(HaveOccurred())
	})

	It("never marks a leased or a mixed entry", func() {
		in := NewInFlight()
		e := env("sandbox", "op1", "apply", time.Now().Add(time.Minute))
		end := in.BeginRuntimeChatFiles(e, alicePlain, "inc", contract.EventChain{}, privacy.Normal)
		got := in.find("sandbox", "op1")
		Expect(got.ok && got.chatFiles).To(BeTrue())
		Expect(in.Lease("sandbox", "op1", "inc", "job", time.Now().Add(time.Minute))).To(Succeed())
		end()
		got = in.find("sandbox", "op1")
		Expect(got.ok && got.leased).To(BeTrue())
		Expect(got.chatFiles).To(BeFalse(), "a job lease saves no file")

		e2 := env("sandbox", "op2", "apply", time.Now().Add(time.Minute))
		DeferCleanup(in.BeginRuntimeChatFiles(e2, alicePlain, "inc", contract.EventChain{}, privacy.Normal))
		DeferCleanup(in.BeginRuntime(e2, alicePlain, true, "inc"))
		Expect(in.find("sandbox", "op2").ok).To(BeFalse(), "two requests that disagree on the mark are not live")
	})

	It("refuses an operation that is both System and runs under a chat's write tool", func() {
		b := New(NewInFlight(), always, contract.DefaultLimits())
		err := b.Register(Spec{Op: "finetune.both", Scope: "act", System: true, ChatFiles: true, Handler: func(context.Context, Call) (json.RawMessage, error) { return nil, nil }})
		Expect(err).To(MatchError(ContainSubstring("System operation cannot run under the apply of a chat's write tool")))
	})

	It("keeps the chat-files mark of a call that the runtime client records", func() {
		in := NewInFlight()
		e := env("sandbox", "op1", "apply", time.Now().Add(time.Minute))
		ctx := WithChatFiles(WithBinding(context.Background(), alicePlain))
		DeferCleanup(in.BeginCall(ctx, e, "inc"))
		got := in.find("sandbox", "op1")
		Expect(got.ok && got.chatFiles).To(BeTrue())
		Expect(got.page).To(BeFalse())

		read := env("sandbox", "op2", "read", time.Now().Add(time.Minute))
		DeferCleanup(in.BeginCall(ctx, read, "inc"))
		Expect(in.find("sandbox", "op2").chatFiles).To(BeFalse(), "only an apply request is marked")
	})

	It("makes an entry mixed when a page call and a chat-files call share the ID", func() {
		in := NewInFlight()
		e := env("sandbox", "op1", "apply", time.Now().Add(time.Minute))
		DeferCleanup(in.BeginCall(WithChatFiles(WithBinding(context.Background(), alicePlain)), e, "inc"))
		DeferCleanup(in.BeginCall(WithPageCall(WithBinding(context.Background(), alicePlain)), e, "inc"))
		got := in.find("sandbox", "op1")
		Expect(got.ok).To(BeFalse(), "neither mark may be borrowed")
		Expect(got.chatFiles).To(BeFalse())
	})
})
