package studio_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// The owner of a bot can type into its chat at the web UI. What that asked for
// is read at the web UI alone: no answer, preview or file of it goes to the
// messaging app, where other people read.
var _ = Describe("the answer to what the owner typed into a messaging chat", func() {
	ctx := context.Background()
	const secret = "SECRET-4711"

	var (
		r       *connRig
		bot     *scriptedBot
		chat    string
		release chan struct{}
		held    chan struct{}
		// next is what the turn of a text that no case names runs, once.
		next   atomic.Pointer[[]studiotest.ToolStep]
		update int
	)

	// private is a turn that works for the owner: it says the secret, writes it
	// into a file, attaches the file and, after a wait, says it again.
	private := func(block <-chan struct{}) []studiotest.ToolStep {
		return []studiotest.ToolStep{
			{Say: secret + " so far"}, write("/out/secret.txt", secret), attach("/out/secret.txt"),
			{Block: block}, {Say: secret + " done"},
		}
	}
	after := func(steps ...studiotest.ToolStep) { next.Store(&steps) }
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		switch {
		case strings.Contains(text, "CHILD-9"):
			return private(release)
		case strings.HasSuffix(text, "child task"):
			return []studiotest.ToolStep{{Say: "CHILD-9"}}
		case strings.HasSuffix(text, "owner asks"):
			return private(release)
		case strings.HasSuffix(text, "owner fails"):
			return []studiotest.ToolStep{{Say: secret + " so far"}, {Block: release}, {Err: errors.New("the model failed")}}
		case strings.HasSuffix(text, "owner delegates"):
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"child task","wait":false}`}, {Say: secret}}
		case strings.HasSuffix(text, "owner promises"):
			after(private(release)...)
			return []studiotest.ToolStep{{Say: "I'll check on it in a few minutes."}}
		case strings.HasSuffix(text, "hold"):
			return []studiotest.ToolStep{{Block: held}, {Say: "held answer"}}
		case strings.HasSuffix(text, "no words"):
			return []studiotest.ToolStep{write("/out/note.txt", "x")}
		}
		if s := next.Swap(nil); s != nil {
			return *s
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}

	// shown is every text the app was given: messages, previews and drafts.
	shown := func() []string {
		out := bot.answers()
		bot.mu.Lock()
		for _, e := range bot.edits {
			out = append(out, e.Text)
		}
		bot.mu.Unlock()
		for _, d := range bot.draftsSent() {
			out = append(out, d.Text)
		}
		return out
	}
	// read says whether the app shows want in n of its messages at least.
	read := func(want string, n int) {
		GinkgoHelper()
		waitFor("the answer "+want, func() bool {
			seen := 0
			for _, t := range bot.answers() {
				if strings.Contains(t, want) {
					seen++
				}
			}
			bot.mu.Lock()
			defer bot.mu.Unlock()
			for _, e := range bot.edits {
				if strings.Contains(e.Text, want) {
					seen++
				}
			}
			return seen >= n
		})
	}
	say := func(text string) {
		update++
		bot.say(update, 11, "Ada", "ada", text)
	}
	typed := func(text string) studio.SendResult {
		GinkgoHelper()
		res, err := r.svc.SendCommand(ctx, alice, chat, text, nil, studio.Command{Typed: true})
		Expect(err).NotTo(HaveOccurred())
		return res
	}
	waits := func(n int) {
		GinkgoHelper()
		waitFor("the messages that wait", func() bool {
			p, err := r.svc.Pending(ctx, alice, chat)
			return err == nil && len(p) == n
		})
	}
	working := func() {
		GinkgoHelper()
		waitFor("the file of the typed turn", func() bool { return len(r.h.ResultsFor("attach_file")) >= 1 })
	}
	// nothingOfIt waits for the chat to rest and for the reply to end.
	nothingOfIt := func() {
		GinkgoHelper()
		idle(r.svc, alice, chat)
		time.Sleep(time.Second)
		Expect(strings.ToLower(strings.Join(shown(), "\n"))).NotTo(ContainSubstring("secret"))
		for _, f := range bot.sentFiles() {
			Expect(f.Name).NotTo(Equal("secret.txt"))
			Expect(string(f.Data)).NotTo(ContainSubstring(secret))
		}
	}
	// setup starts the bot and the chat with a first answered message. It runs
	// hooks before that message: the reply reads the test hooks and can outlive
	// its turn, so a hook set later is a data race.
	setup := func(reply string, hooks ...func()) {
		GinkgoHelper()
		release, held, update = make(chan struct{}), make(chan struct{}), 0
		next.Store(nil)
		sh := newShared()
		bot = newScriptedBot()
		r = newConnRig(sh, connStore(), bot, script, nil)
		r.bind(studio.ConnectorInput{Allow: []string{"11"}, Reply: reply})
		for _, h := range hooks {
			h()
		}
		say("hello")
		read("ok", 1)
		l, err := r.svc.List(ctx, alice, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(l).To(HaveLen(1))
		chat = l[0].ID
		idle(r.svc, alice, chat)
		// The reply to the first message has ended.
		time.Sleep(200 * time.Millisecond)
	}

	modes := []any{
		Entry("with the preview", connectors.ReplyStream),
		Entry("without a preview", connectors.ReplyOff),
	}

	DescribeTable("stays on the web page while the chat is idle", append([]any{func(reply string) {
		setup(reply)
		typed("owner asks")
		working()
		close(release)
		nothingOfIt()
	}}, modes...)...)

	DescribeTable("stays on the web page when it waited behind a sender's turn", append([]any{func(reply string) {
		setup(reply)
		say("hold")
		waitFor("the turn of the sender", func() bool {
			info, err := r.svc.Turn(ctx, alice, chat)
			return err == nil && info.Running
		})
		Expect(typed("owner asks").Started).To(BeFalse())
		close(release)
		close(held)
		read("held answer", 1)
		working()
		nothingOfIt()
	}}, modes...)...)

	DescribeTable("stays on the web page when a sender writes while it runs", append([]any{func(reply string) {
		setup(reply)
		typed("owner asks")
		working()
		say("hi there")
		waits(1)
		close(release)
		// The sender is answered all the same, in a turn of its own.
		read("ok", 2)
		nothingOfIt()
		Expect(r.h.ResultsFor("attach_file")[0].Err).To(MatchError(ContainSubstring("web page only")))
	}}, modes...)...)

	DescribeTable("still answers the sender who wrote during a typed turn that does not finish", func(text string, end func()) {
		setup("")
		typed(text)
		waitFor("the typed turn", func() bool {
			info, err := r.svc.Turn(ctx, alice, chat)
			return err == nil && info.Running
		})
		say("hi there")
		waits(1)
		end()
		read("ok", 2)
		nothingOfIt()
	},
		Entry("it fails", "owner fails", func() { close(release) }),
		Entry("it is stopped", "owner fails", func() { Expect(r.svc.Stop(ctx, alice, chat)).To(Succeed()) }),
	)

	// The next turn takes the message out of the queue while the reply checks
	// whether the chat is done. The reply must not read the chat as idle and
	// empty then.
	DescribeTable("answers a sender whose turn starts while the reply ends", func(text string) {
		var next, checks sync.Once
		gate := make(chan struct{})
		var armed atomic.Bool
		holdTurn := func() {
			r.svc.HoldNextTurnForTest(func() {
				if armed.Load() {
					<-gate
				}
			})
		}
		holdSettle := func() {
			r.conns.HoldSettleForTest(func() {
				if !armed.Load() {
					return
				}
				checks.Do(func() {
					next.Do(func() { close(gate) })
					waitFor("the message that leaves the queue", func() bool {
						p, err := r.svc.Pending(ctx, alice, chat)
						return err == nil && len(p) == 0
					})
				})
			})
		}
		setup("", holdTurn, holdSettle)
		DeferCleanup(func() { next.Do(func() { close(gate) }) })
		typed(text)
		waitFor("the typed turn", func() bool {
			info, err := r.svc.Turn(ctx, alice, chat)
			return err == nil && info.Running
		})
		say("hi there")
		waits(1)
		armed.Store(true)
		close(release)
		read("ok", 2)
		nothingOfIt()
	},
		Entry("after a typed turn that finishes", "owner asks"),
		Entry("after a typed turn that fails", "owner fails"),
	)

	// The turns that go on with what the typed message asked for. A sender
	// writes while each of them runs, so a reply to the app is open.
	DescribeTable("stays on the web page in a turn that goes on with the typed work",
		func(start func()) {
			setup("")
			start()
			working := func() bool {
				info, err := r.svc.Turn(ctx, alice, chat)
				return err == nil && info.Running && len(r.h.ResultsFor("attach_file")) >= 1
			}
			waitFor("the turn that goes on", working)
			say("hi there")
			waits(1)
			close(release)
			read("ok", 2)
			nothingOfIt()
		},
		Entry("the report of a sub-agent", func() { typed("owner delegates") }),
		Entry("the turn after a promise", func() { typed("owner promises") }),
		Entry("a resume of the failed turn", func() {
			done := make(chan struct{})
			close(done)
			blocked := release
			release = done
			typed("owner fails")
			idle(r.svc, alice, chat)
			release = blocked
			after(private(release)...)
			res, err := r.svc.Resume(ctx, alice, chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Started).To(BeTrue())
		}),
		Entry("the answer made again", func() {
			done := make(chan struct{})
			close(done)
			blocked := release
			release = done
			typed("owner asks")
			idle(r.svc, alice, chat)
			waitFor("the first answer", func() bool { return len(r.h.ResultsFor("attach_file")) == 1 })
			release = blocked
			_, err := r.svc.Regenerate(ctx, alice, chat)
			Expect(err).NotTo(HaveOccurred())
			waitFor("the second answer", func() bool { return len(r.h.ResultsFor("attach_file")) == 2 })
		}),
		Entry("the typed message edited and run again", func() {
			done := make(chan struct{})
			close(done)
			blocked := release
			release = done
			typed("owner asks")
			idle(r.svc, alice, chat)
			es, err := r.svc.Messages(ctx, alice, chat, 0, 50)
			Expect(err).NotTo(HaveOccurred())
			i := slices.IndexFunc(es, func(e session.Entry) bool { return e.Text == "owner asks" })
			Expect(i).To(BeNumerically(">=", 0))
			release = blocked
			_, err = r.svc.EditAndRerun(ctx, alice, chat, es[i].Seq, "owner asks")
			Expect(err).NotTo(HaveOccurred())
			waitFor("the second answer", func() bool { return len(r.h.ResultsFor("attach_file")) == 2 })
		}),
	)

	It("is not sent for a sender's turn that writes no words", func() {
		setup("")
		done := make(chan struct{})
		close(done)
		release = done
		typed("owner asks")
		idle(r.svc, alice, chat)
		before := len(shown())
		say("no words")
		waitFor("the reply", func() bool { return len(shown()) > before })
		nothingOfIt()
	})
})
