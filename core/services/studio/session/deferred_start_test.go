// SPDX-License-Identifier: MIT
package session_test

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/session/sessiontest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// A chat opened with OpenDeferred starts its harness inside the turn: the
// build of the tools is slow, and the person who sent the message must not
// wait for it.
var _ = Describe("a chat that starts its harness inside the turn", func() {
	var (
		h       *sessiontest.FakeHarness
		store   session.Store
		gate    atomic.Pointer[chan struct{}]
		hooked  chan struct{}
		m       *session.Manager
		options session.Options
	)

	BeforeEach(func() {
		h, store = &sessiontest.FakeHarness{}, sessiontest.NewMemoryStore()
		gate.Store(nil)
		hooked = make(chan struct{}, 64)
		options = session.Options{Harness: h, Store: store, StateDir: GinkgoT().TempDir(),
			ChatTools: func(ctx context.Context, x session.Access) (session.TurnTools, error) {
				select {
				case hooked <- struct{}{}:
				default:
				}
				// Only chat c1 is slow.
				if g := gate.Load(); g != nil && x.Actor().ChatID == "c1" {
					select {
					case <-*g:
					case <-ctx.Done():
						return session.TurnTools{}, ctx.Err()
					}
				}
				return session.TurnTools{}, nil
			}}
		var err error
		m, err = session.New(options)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(m.Close(context.Background())).To(Succeed()) })
	})

	block := func() (release func()) {
		ch := make(chan struct{})
		gate.Store(&ch)
		var once atomic.Bool
		release = func() {
			if once.CompareAndSwap(false, true) {
				close(ch)
				gate.Store(nil)
			}
		}
		DeferCleanup(release)
		return release
	}
	open := func(id string, deferred bool) *session.Chat {
		GinkgoHelper()
		ctx := context.Background()
		x, err := m.UserAccess(ctx, workspace.Actor{Principal: "alice", ChatID: id})
		Expect(err).NotTo(HaveOccurred())
		f := m.Open
		if deferred {
			f = m.OpenDeferred
		}
		chat, err := f(ctx, x, id)
		Expect(err).NotTo(HaveOccurred())
		return chat
	}
	// wait reads the events of a turn up to its end.
	wait := func(evs <-chan session.Event) (out []session.Event) {
		GinkgoHelper()
		timer := time.After(10 * time.Second)
		for {
			select {
			case e, ok := <-evs:
				if !ok {
					return out
				}
				out = append(out, e)
				if e.Kind == session.KindTurnEnd {
					return out
				}
			case <-timer:
				Fail("the turn did not end")
			}
		}
	}
	entries := func(id, role string) (out []string) {
		GinkgoHelper()
		es, err := store.Entries(context.Background(), id, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		for _, e := range es {
			if e.Role == role {
				out = append(out, e.Text)
			}
		}
		return out
	}
	// turn runs one turn to its end on a chat that is opened and closed
	// around it, as the service does.
	turn := func(text string) []session.Event {
		GinkgoHelper()
		chat := open("c1", true)
		evs := chat.Events()
		Expect(chat.Send(context.Background(), session.Message{Text: text})).To(Succeed())
		out := wait(evs)
		Expect(chat.Close()).To(Succeed())
		return out
	}

	It("returns from Send with the message stored while the tools are still built", func() {
		release := block()
		chat := open("c1", true)
		Expect(h.Starts()).To(BeEmpty(), "the open started a harness")
		Expect(hooked).To(BeEmpty(), "the open built the tools")
		evs := chat.Events()
		Expect(chat.Send(context.Background(), session.Message{Text: "hello"})).To(Succeed())
		Expect(entries("c1", session.RoleUser)).To(Equal([]string{"hello"}))
		Eventually(hooked).Should(Receive())
		Expect(h.Sent()).To(BeEmpty())
		release()
		wait(evs)
		Expect(h.Sent()).To(HaveLen(1))
		Expect(h.Sent()[0]).To(ContainSubstring("hello"))
		Expect(h.Starts()[0].SystemPrompt).NotTo(ContainSubstring("hello"),
			"the message of the turn must not also be in the summary of the transcript")
	})

	It("stops during the start, and gives the message to the next turn", func() {
		turn("first")
		// A reopened chat keeps the tools of its last turn, so the slow build
		// of this turn is the one at its start.
		block()
		chat := open("c1", true)
		evs := chat.Events()
		Expect(chat.Send(context.Background(), session.Message{Text: "second"})).To(Succeed())
		Eventually(hooked).Should(Receive())
		Expect(chat.Stop(context.Background())).To(Succeed())
		for _, e := range wait(evs) {
			Expect(e.Kind).NotTo(Equal(session.KindError), "a stop is not a failure")
		}
		Expect(chat.Close()).To(Succeed())
		gate.Store(nil)
		Expect(entries("c1", session.RoleUser)).To(Equal([]string{"first", "second"}))
		turn("third")
		sent := h.Sent()
		Expect(sent[len(sent)-1]).To(ContainSubstring("second\n\nthird"))
		turn("fourth")
		sent = h.Sent()
		Expect(sent[len(sent)-1]).NotTo(ContainSubstring("second"), "the message goes to the model once")
	})

	// got counts word in what the last turn gave the model: its message, and
	// the system prompt of the harness that took it.
	got := func(word string) int {
		GinkgoHelper()
		sent, starts := h.Sent(), h.Starts()
		Expect(sent).NotTo(BeEmpty())
		n := strings.Count(sent[len(sent)-1], word)
		if last := starts[len(starts)-1]; last.Resume == nil {
			n += strings.Count(last.SystemPrompt, "user: "+word)
		}
		return n
	}
	// stopWithQueued stops a turn while its tools are built, with a second
	// message waiting for it, and sends the next one.
	stopWithQueued := func() {
		GinkgoHelper()
		for len(hooked) > 0 {
			<-hooked
		}
		release := block()
		chat := open("c1", true)
		evs := chat.Events()
		Expect(chat.Send(context.Background(), session.Message{Text: "second"})).To(Succeed())
		Eventually(hooked).Should(Receive())
		Expect(chat.Send(context.Background(), session.Message{Text: "queued"})).To(Succeed())
		Expect(chat.Stop(context.Background())).To(Succeed())
		wait(evs)
		release()
		Expect(chat.Send(context.Background(), session.Message{Text: "third"})).To(Succeed())
		wait(evs)
		Expect(chat.Close()).To(Succeed())
	}

	It("gives a message that waited for a stopped turn to a resumed harness once", func() {
		turn("first")
		stopWithQueued()
		Expect(got("queued")).To(Equal(1))
		Expect(got("second")).To(Equal(1))
	})

	It("gives a message that waited for a stopped start to a new harness once", func() {
		stopWithQueued()
		Expect(got("queued")).To(Equal(1))
		Expect(got("second")).To(Equal(1))
	})

	It("gives a message that waited for a failed start to the next try once", func() {
		turn("first")
		// Another frontend, which has not built the tools of this chat yet.
		other, err := session.New(options)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(other.Close(context.Background())).To(Succeed()) })
		m = other
		for len(hooked) > 0 {
			<-hooked
		}
		h.FailNextStarts = 2 // the start from the saved state and without it
		release := block()
		chat := open("c1", true)
		evs := chat.Events()
		Expect(chat.Send(context.Background(), session.Message{Text: "second"})).To(Succeed())
		Eventually(hooked).Should(Receive())
		Expect(chat.Send(context.Background(), session.Message{Text: "queued"})).To(Succeed())
		release()
		wait(evs)
		wait(evs)
		Expect(chat.Close()).To(Succeed())
		Expect(got("queued")).To(Equal(1))
		Expect(got("second")).To(Equal(1))
	})

	It("says that the harness did not start, keeps the message and gives it to the next turn", func() {
		turn("first")
		h.FailNextStarts = 8
		evs := turn("second")
		var fatal bool
		for _, e := range evs {
			fatal = fatal || e.Kind == session.KindError && e.Fatal
		}
		Expect(fatal).To(BeTrue(), "no error event: %+v", evs)
		Expect(entries("c1", session.RoleUser)).To(Equal([]string{"first", "second"}))
		Expect(entries("c1", session.RoleFailure)).To(HaveLen(1))
		h.FailNextStarts = 0
		turn("third")
		sent := h.Sent()
		Expect(sent).To(HaveLen(2))
		Expect(sent[1]).To(ContainSubstring("second\n\nthird"))
	})

	It("does not repeat the message of a failed first start, which the summary holds", func() {
		h.FailNextStarts = 8
		turn("first")
		h.FailNextStarts = 0
		turn("second")
		starts := h.Starts()
		Expect(starts[len(starts)-1].SystemPrompt).To(ContainSubstring("user: first"))
		Expect(starts[len(starts)-1].SystemPrompt).NotTo(ContainSubstring("user: second"))
		Expect(h.Sent()).To(HaveLen(1))
		Expect(h.Sent()[0]).NotTo(ContainSubstring("first"))
	})

	It("gives the model the message of a turn that died before it checkpointed", func() {
		turn("first")
		// The frontend that ran the second turn died while it built the tools.
		_, err := store.AppendEntry(context.Background(), "c1", session.Entry{Turn: 2, Role: session.RoleUser, Text: "lost"})
		Expect(err).NotTo(HaveOccurred())
		turn("third")
		sent := h.Sent()
		Expect(sent[len(sent)-1]).To(ContainSubstring("lost\n\nthird"))
	})

	It("lets an open of the running chat through, without a second harness", func() {
		release := block()
		chat := open("c1", true)
		evs := chat.Events()
		Expect(chat.Send(context.Background(), session.Message{Text: "hello"})).To(Succeed())
		Eventually(hooked).Should(Receive())
		Expect(open("c1", false)).To(BeIdenticalTo(chat))
		release()
		wait(evs)
		Expect(h.Starts()).To(HaveLen(1))
	})

	It("starts the harness at a plain open of an idle chat that was opened deferred", func() {
		chat := open("c1", true)
		Expect(h.Starts()).To(BeEmpty())
		Expect(open("c1", false)).To(BeIdenticalTo(chat))
		Expect(h.Starts()).To(HaveLen(1))
	})

	It("does not make one chat wait for the open of another", func() {
		release := block()
		slow := make(chan struct{})
		x, err := m.UserAccess(context.Background(), workspace.Actor{Principal: "alice", ChatID: "c1"})
		Expect(err).NotTo(HaveOccurred())
		go func() {
			defer GinkgoRecover()
			defer close(slow)
			_, err := m.Open(context.Background(), x, "c1")
			Expect(err).NotTo(HaveOccurred())
		}()
		Eventually(hooked).Should(Receive())
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			open("c2", false)
		}()
		Eventually(done, 5*time.Second).Should(BeClosed())
		// Close waits for the open that is under way, so that no chat is
		// registered after it.
		closed := make(chan error, 1)
		go func() { closed <- m.Close(context.Background()) }()
		Consistently(closed, 200*time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(slow).Should(BeClosed())
		Eventually(closed, 10*time.Second).Should(Receive(Succeed()))
	})
})
