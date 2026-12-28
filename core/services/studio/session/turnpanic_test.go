package session_test

import (
	"context"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/session/sessiontest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ = Describe("a panic in a turn", func() {
	// The turn loop runs in its own goroutine, so a panic that no guard of
	// the harness or of a tool catches would end the whole process.
	It("fails that turn only and leaves other chats and later turns working", func() {
		var armed atomic.Bool
		h := &sessiontest.FakeHarness{}
		m, err := session.New(session.Options{
			Store: sessiontest.NewMemoryStore(), Harness: h, StateDir: GinkgoT().TempDir(),
			ProductScope: func(ctx context.Context, _ session.Access) (context.Context, func()) {
				if armed.CompareAndSwap(true, false) {
					panic("boom: secret-detail")
				}
				return ctx, func() {}
			},
		})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(m.Close(context.Background())).To(Succeed()) })
		ctx := context.Background()

		// run sends one message and returns the events up to the end of the turn.
		run := func(id, text string) []session.Event {
			chat, err := openAs(m, ctx, workspace.Actor{Principal: "alice", ChatID: id}, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(chat.Send(ctx, session.Message{Text: text})).To(Succeed())
			var got []session.Event
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			for {
				select {
				case e, open := <-chat.Events():
					Expect(open).To(BeTrue(), "event stream closed before turn end")
					got = append(got, e)
					if e.Kind == session.KindTurnEnd {
						return got
					}
				case <-timer.C:
					Fail("turn did not end")
				}
			}
		}

		armed.Store(true)
		bad := run("bad", "hello")
		var fatal *session.Event
		for i := range bad {
			if bad[i].Kind == session.KindError && bad[i].Fatal {
				fatal = &bad[i]
			}
		}
		Expect(fatal).NotTo(BeNil(), "the panic must be reported as a failed turn")
		Expect(fatal.Code).To(Equal(session.CodeAgent))
		Expect(fatal.Text).NotTo(ContainSubstring("secret-detail"), "the panic value stays in the log")
		Expect(h.Sent()).To(BeEmpty(), "the panicking turn never reached the harness")

		// Another chat and the same chat again both run normally.
		for _, id := range []string{"other", "bad"} {
			evs := run(id, "again")
			for _, e := range evs {
				Expect(e.Kind == session.KindError && e.Fatal).To(BeFalse(), "chat %s failed after the panic", id)
			}
		}
		Expect(h.Sent()).To(Equal([]string{"again", "again"}))
	})
})
