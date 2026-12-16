// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// recordedInbox keeps the notifications that were added.
type recordedInbox struct {
	*notify.Service
	added []notify.Notification
}

func (r *recordedInbox) Add(ctx context.Context, n notify.Notification) (notify.Notification, error) {
	r.added = append(r.added, n)
	return r.Service.Add(ctx, n)
}

// fakeSpool keeps the staged copies by key.
type fakeSpool struct {
	mu      sync.Mutex
	made    []string
	content map[string]string
}

func (s *fakeSpool) stage(_ context.Context, r io.Reader, max int64) (string, int64, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := fmt.Sprintf("key-%d", len(s.made))
	s.made = append(s.made, key)
	s.content[key] = string(b)
	return key, int64(len(b)), nil
}

func (s *fakeSpool) discard(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.content, key)
	return nil
}

// left are the keys that were not deleted.
func (s *fakeSpool) left() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, k := range s.made {
		if _, ok := s.content[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

var _ = Describe("Files of add-on messages", func() {
	var (
		f     *delegatedFixture
		fc    *fakeConversations
		id    string
		data  string
		spool *fakeSpool
		ops   int
	)
	ctx := context.Background()
	body := "line one\nline two\n"

	write := func(addon, rel, content string) {
		p := filepath.Join(data, addon, rel)
		Expect(os.MkdirAll(filepath.Dir(p), 0o700)).To(Succeed())
		Expect(os.WriteFile(p, []byte(content), 0o600)).To(Succeed())
	}
	sendAll := func(files []connectors.OutboundFile) []contract.MessageFileResult {
		out := make([]contract.MessageFileResult, len(files))
		for i, o := range files {
			out[i] = contract.MessageFileResult{Name: o.Name, State: contract.MessageFileSending}
		}
		return out
	}

	BeforeEach(func() {
		f = newDelegatedFixture()
		data = GinkgoT().TempDir()
		spool = &fakeSpool{content: map[string]string{}}
		ops = 0
		f.host.DataDir = func(addon string) string { return filepath.Join(data, addon) }
		f.host.Stage, f.host.Discard = spool.stage, spool.discard
		f.outcomes = func(p NotifyPost) []contract.MessageFileResult { return sendAll(p.Files) }
		fc = &fakeConversations{places: map[string]ConversationPlace{
			"ann/web": {},
			"ann/tg":  {Connection: &NotifyBinding{ID: "b-ann", Owner: "ann", Kind: "telegram", Name: "Ann's bot", Enabled: true, Buttons: true}, PlatformChat: "100"},
		}}
		f.host.Conversations = fc
		write("notes", "out/run.log", body)
		write("other", "secret.log", "not yours")
		id = f.delegate("ann", "notes", "b-ann", "")
	})

	args := func(files ...map[string]any) map[string]any {
		return map[string]any{"delegation": id, "text": "Done.", "files": files}
	}
	from := func(p string) map[string]any { return map[string]any{"from": p} }
	send := func(a map[string]any) (int, contract.NotifyResult, contract.HostResponse) {
		code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, a)
		var r contract.NotifyResult
		if code == http.StatusOK {
			Expect(json.Unmarshal(out.Result, &r)).To(Succeed())
		}
		return code, r, out
	}
	named := func(name, reason string) contract.MessageFileResult {
		return contract.MessageFileResult{Name: name, State: contract.MessageFileNamed, Reason: reason}
	}
	sending := func(name string) contract.MessageFileResult {
		return contract.MessageFileResult{Name: name, State: contract.MessageFileSending}
	}

	DescribeTable("refuses the whole request, and sends and stages nothing",
		func(path string, prepare func()) {
			prepare()
			// A good file before the bad one is not staged either.
			code, _, out := send(args(from("out/run.log"), from(path)))
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			Expect(f.posts).To(BeEmpty())
			Expect(spool.made).To(BeEmpty())
		},
		Entry("an absolute path", "/etc/hostname", func() {}),
		Entry("an absolute path of its own file", "/out/run.log", func() {}),
		Entry("a parent reference", "../other/secret.log", func() {}),
		Entry("a parent reference inside the path", "out/../../other/secret.log", func() {}),
		Entry("a link to a file outside", "host", func() {
			Expect(os.Symlink("/etc/hostname", filepath.Join(data, "notes", "host"))).To(Succeed())
		}),
		Entry("a link to its own file", "alias", func() {
			Expect(os.Symlink("out/run.log", filepath.Join(data, "notes", "alias"))).To(Succeed())
		}),
		Entry("a linked parent folder", "theirs/secret.log", func() {
			Expect(os.Symlink(filepath.Join(data, "other"), filepath.Join(data, "notes", "theirs"))).To(Succeed())
		}),
		Entry("a folder", "out", func() {}),
		Entry("a missing file", "out/none.log", func() {}),
		Entry("a missing folder", "none/run.log", func() {}),
		Entry("a file over 64 MiB", "big.bin", func() {
			write("notes", "big.bin", "")
			Expect(os.Truncate(filepath.Join(data, "notes", "big.bin"), contract.MaxMessageFileBytes+1)).To(Succeed())
		}),
		Entry("another add-on's file by its name", "secret.log", func() {}),
	)

	It("stages the data file and leaves it to the sender that takes it", func() {
		write("notes", "schermata é 1.png", "png")
		code, r, out := send(args(from("out/run.log"), map[string]any{"from": "schermata é 1.png"}, map[string]any{"from": "out/run.log", "name": "again.txt"}))
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(f.posts).To(HaveLen(1))
		Expect(f.posts[0].Text).To(Equal("Done."))
		Expect(f.posts[0].Files).To(HaveLen(3))
		first := f.posts[0].Files[0]
		Expect(first.Name).To(Equal("run.log"))
		Expect(spool.content[first.Key]).To(Equal(body))
		Expect(first.Size).To(Equal(int64(len(body))))
		Expect(f.posts[0].Files[1].Name).To(Equal("schermata é 1.png"))
		Expect(f.posts[0].Files[1].MIME).To(Equal("image/png"))
		Expect(r.Files).To(Equal([]contract.MessageFileResult{sending("run.log"), sending("schermata é 1.png"), sending("again.txt")}))
		Expect(spool.left()).To(HaveLen(3))
	})

	It("cleans the default name of a file", func() {
		write("notes", "a‮\"b.log", "x")
		_, r, _ := send(args(from("a‮\"b.log")))
		Expect(r.Files).To(Equal([]contract.MessageFileResult{sending("a__b.log")}))
	})

	It("takes a file of exactly the limit", func() {
		write("notes", "full.bin", "")
		Expect(os.Truncate(filepath.Join(data, "notes", "full.bin"), contract.MaxMessageFileBytes)).To(Succeed())
		code, _, out := send(args(from("full.bin")))
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(f.posts[0].Files[0].Size).To(Equal(int64(contract.MaxMessageFileBytes)))
	})

	It("deletes what it staged when no connection takes the message", func() {
		d := f.delegate("ann", "notes", "b-down", "")
		a := args(from("out/run.log"))
		a["delegation"] = d
		code, _, out := send(a)
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(spool.made).To(HaveLen(1))
		Expect(spool.left()).To(BeEmpty())
	})

	It("makes a copy for each connection, and says sending when any takes a file", func() {
		// The binding of the delegation is the first connection.
		id = f.delegate("ann", "notes", "b-sms", "")
		_, err := f.store.SetAgents(ctx, "ann", "notes", nil, time.Now(), delegations.WithConnections([]delegations.Connection{
			{Binding: "b-sms", Purposes: []string{"results"}}, {Binding: "b-ann", Purposes: []string{"results"}},
		}))
		Expect(err).NotTo(HaveOccurred())
		f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Notes", Purposes: []string{"results"}}, true, nil
		}
		f.outcomes = func(p NotifyPost) []contract.MessageFileResult {
			if p.Binding.ID == "b-sms" {
				return []contract.MessageFileResult{named("run.log", contract.FileReasonNoAbility), named("b.txt", contract.FileReasonTooLarge)}
			}
			return []contract.MessageFileResult{sending("run.log"), named("b.txt", contract.FileReasonTurnedOff)}
		}
		write("notes", "b.txt", "b")
		a := args(from("out/run.log"), from("b.txt"))
		a["purpose"] = "results"
		code, r, out := send(a)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(f.posts).To(HaveLen(2))
		// Each send deletes its own copy when it ends, so none is shared. The
		// host deletes those that no connection took.
		Expect(spool.made).To(HaveLen(4))
		Expect(f.posts[1].Binding.ID).To(Equal("b-ann"))
		Expect(spool.left()).To(Equal([]string{f.posts[1].Files[0].Key}))
		Expect(spool.content[f.posts[1].Files[0].Key]).To(Equal(body))
		Expect(r.Files).To(Equal([]contract.MessageFileResult{sending("run.log"), named("b.txt", contract.FileReasonTooLarge)}))
	})

	DescribeTable("says unavailable for a sender that gives no outcome of a file",
		func(outcomes []contract.MessageFileResult) {
			f.outcomes = func(NotifyPost) []contract.MessageFileResult { return outcomes }
			_, r, _ := send(args(from("out/run.log")))
			Expect(r.Files).To(Equal([]contract.MessageFileResult{named("run.log", contract.FileReasonUnavailable)}))
			Expect(spool.left()).To(BeEmpty())
		},
		Entry("an older frontend", nil),
		Entry("too many", []contract.MessageFileResult{{State: contract.MessageFileSending}, {State: contract.MessageFileSending}}),
		Entry("an unknown state", []contract.MessageFileResult{{State: "sent"}}),
	)

	DescribeTable("names the files in the text when the host keeps none",
		func(set func()) {
			set()
			code, r, out := send(args(from("out/run.log")))
			Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
			Expect(r.Files).To(Equal([]contract.MessageFileResult{named("run.log", contract.FileReasonUnavailable)}))
			Expect(f.posts[0].Files).To(BeEmpty())
			Expect(f.posts[0].Text).To(Equal("Done.\nNot sent here: run.log"))
		},
		Entry("without a store", func() { f.host.Stage = nil }),
		Entry("with files off", func() {
			f.host.Stage = func(context.Context, io.Reader, int64) (string, int64, error) {
				return "", 0, ErrNoFileStore
			}
		}),
	)

	It("fails the call when staging fails, and deletes the rest", func() {
		f.host.Stage = func(c context.Context, r io.Reader, max int64) (string, int64, error) {
			if len(spool.made) == 1 {
				return "", 0, errors.New("disk full")
			}
			return spool.stage(c, r, max)
		}
		code, _, _ := send(args(from("out/run.log"), from("out/run.log")))
		Expect(code).To(Equal(http.StatusServiceUnavailable))
		Expect(f.posts).To(BeEmpty())
		Expect(spool.made).To(HaveLen(1))
		Expect(spool.left()).To(BeEmpty())
	})

	It("refuses a file that is swapped for a link while it is opened", func() {
		write("notes", "out/other.log", "another")
		f.host.opening = func() {
			p := filepath.Join(data, "notes", "out", "run.log")
			Expect(os.Remove(p)).To(Succeed())
			Expect(os.Symlink("other.log", p)).To(Succeed())
		}
		code, _, out := send(args(from("out/run.log")))
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
		Expect(f.posts).To(BeEmpty())
		Expect(spool.made).To(BeEmpty())
	})

	// private makes a tool call of an incognito chat live.
	private := func(op string, a map[string]any) (int, contract.HostResponse) {
		ops++
		opID := "private-" + string(rune('a'+ops))
		e := env("notes", opID, "read", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = "ann"
		DeferCleanup(f.inflight.BeginCall(privacy.WithLevel(context.Background(), privacy.ZeroRetention), e, ""))
		return f.call("notes", opID, op, a)
	}

	It("keeps no copy of a file of an incognito call", func() {
		code, out := private(contract.ConnectorNotifyOp, args(from("out/run.log")))
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var r contract.NotifyResult
		Expect(json.Unmarshal(out.Result, &r)).To(Succeed())
		Expect(r.Files).To(Equal([]contract.MessageFileResult{named("run.log", contract.FileReasonPrivate)}))
		Expect(spool.made).To(BeEmpty())
		Expect(f.posts[0].Files).To(BeEmpty())
		Expect(f.posts[0].Text).To(ContainSubstring("run.log"))
	})

	It("names the files in the inbox when no connection can take the message", func() {
		st, err := notify.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		inbox := &recordedInbox{Service: notify.NewService(notify.Options{Store: st})}
		f.host.Inbox = inbox
		f.host.MayUse = func(context.Context, string, string) error { return nil }
		d := f.delegate("ann", "notes", "b-off", "")
		_, err = f.store.SetAgents(ctx, "ann", "notes", nil, time.Now(), delegations.AllowInbox())
		Expect(err).NotTo(HaveOccurred())
		a := args(from("out/run.log"))
		a["delegation"] = d
		// A long body leaves room for the names.
		a["text"] = "Done.\n" + strings.Repeat("word ", 200)
		code, r, out := send(a)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(r.Inbox).To(BeTrue())
		Expect(r.Files).To(Equal([]contract.MessageFileResult{named("run.log", contract.FileReasonNoConnection)}))
		Expect(inbox.added).To(HaveLen(1))
		Expect(inbox.added[0].Title).To(Equal("Done."))
		Expect(inbox.added[0].Body).To(HaveSuffix("\nNot sent here: run.log"))
		Expect(len([]rune(inbox.added[0].Body))).To(BeNumerically("<=", contract.MaxInboxBody))
		Expect(spool.made).To(BeEmpty())
	})

	Describe("conversation.post", func() {
		postArgs := func(chat string, a map[string]any) (int, contract.ConversationPostResult, contract.HostResponse) {
			_, err := f.store.SetAgents(ctx, "ann", "notes", nil, time.Now(), delegations.AllowConversations())
			Expect(err).NotTo(HaveOccurred())
			d, ok, err := f.store.ByID(ctx, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			rec, err := f.store.Conversation(ctx, d, chat, time.Now())
			Expect(err).NotTo(HaveOccurred())
			a["conversation"] = rec.Handle
			code, out := f.call("notes", "bg", contract.ConversationPostOp, a)
			var r contract.ConversationPostResult
			if code == http.StatusOK {
				Expect(json.Unmarshal(out.Result, &r)).To(Succeed())
			}
			return code, r, out
		}
		post := func(chat string, files ...map[string]any) (int, contract.ConversationPostResult, contract.HostResponse) {
			return postArgs(chat, args(files...))
		}

		It("names the files in a conversation without a connection", func() {
			code, r, out := post("web", from("out/run.log"))
			Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
			Expect(r.Files).To(Equal([]contract.MessageFileResult{named("run.log", contract.FileReasonNoConnection)}))
			Expect(fc.posts[0].Files).To(BeEmpty())
			Expect(fc.posts[0].Text).To(Equal("Done.\nNot sent here: run.log"))
			Expect(spool.made).To(BeEmpty())
		})

		It("cuts a full text so that the line that names the files fits the limit", func() {
			a := args(from("out/run.log"))
			a["text"] = strings.Repeat("é", contract.MaxNotifyText)
			code, _, out := postArgs("web", a)
			Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
			Expect(utf8.RuneCountInString(fc.posts[0].Text)).To(Equal(contract.MaxNotifyText))
			Expect(fc.posts[0].Text).To(HaveSuffix("é…\nNot sent here: run.log"))
		})

		It("stages the files for the connection of a conversation", func() {
			fc.outcomes = sendAll
			code, r, out := post("tg", from("out/run.log"))
			Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
			Expect(r.Files).To(Equal([]contract.MessageFileResult{sending("run.log")}))
			Expect(fc.posts[0].Text).To(Equal("Done."))
			Expect(fc.posts[0].Files).To(Equal([]connectors.OutboundFile{{Name: "run.log", MIME: fc.posts[0].Files[0].MIME, Key: spool.made[0], Size: int64(len(body))}}))
			Expect(spool.left()).To(Equal(spool.made))
		})

		It("says unavailable for a frontend that gives no outcome", func() {
			_, r, _ := post("tg", from("out/run.log"))
			Expect(r.Files).To(Equal([]contract.MessageFileResult{named("run.log", contract.FileReasonUnavailable)}))
			Expect(spool.left()).To(BeEmpty())
		})

		It("deletes the files when the post fails", func() {
			fc.postErr = Refusal("busy")
			code, _, out := post("tg", from("out/run.log"))
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(spool.made).To(HaveLen(1))
			Expect(spool.left()).To(BeEmpty())
		})

		It("keeps the files when the message may have been taken", func() {
			fc.postErr = UnknownOutcome("no answer came")
			code, _, out := post("tg", from("out/run.log"))
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(out.Error.Message).To(ContainSubstring("no answer came"))
			Expect(spool.left()).To(HaveLen(1))
		})

		It("refuses a bad file before the message goes", func() {
			code, _, out := post("web", from("../other/secret.log"))
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			Expect(fc.posts).To(BeEmpty())
		})
	})

	It("tells in delegation.get that messages take files", func() {
		f.live("notes", "get", "ann")
		code, out := f.call("notes", "get", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		var v contract.DelegationView
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		Expect(v.SupportsMessageFiles()).To(BeTrue())
		f.live("notes", "get-none", "bob")
		_, out = f.call("notes", "get-none", contract.DelegationGetOp, map[string]any{})
		Expect(string(out.Result)).To(ContainSubstring(`"messageFiles":true`))
	})
})
