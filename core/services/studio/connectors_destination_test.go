package studio_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// placeAddon is a connector add-on of a made-up platform that records where
// every call of the host goes.
type placeAddon struct {
	mu   sync.Mutex
	next int
	ops  []contract.ConnectorRequest
}

func (a *placeAddon) Connector(ctx context.Context, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	if req.Op == contract.ConnectorOpPoll {
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
		return contract.ConnectorResponse{NextOffset: req.Offset}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ops = append(a.ops, req)
	a.next++
	return contract.ConnectorResponse{MessageID: fmt.Sprintf("out%d", a.next)}, nil
}

// at is what went to the thread: the texts of the calls with the op, or the
// file names for send_file.
func (a *placeAddon) at(thread string, ops ...string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, r := range a.ops {
		if r.Thread != thread || !slices.Contains(ops, r.Op) {
			continue
		}
		if r.Op == contract.ConnectorOpSendFile && r.Transfer != nil {
			out = append(out, r.Transfer.Name)
			continue
		}
		out = append(out, r.Text)
	}
	return out
}

func (a *placeAddon) said(thread string) string {
	return strings.Join(a.at(thread, contract.ConnectorOpSend, contract.ConnectorOpEdit), "\n")
}

// brokenQueue fails to queue a message while broken is set.
type brokenQueue struct {
	store.Store
	mu     sync.Mutex
	broken bool
}

func (q *brokenQueue) AddPendingFrom(ctx context.Context, principal, chatID, text string, sender *session.Sender) (store.Pending, error) {
	q.mu.Lock()
	broken := q.broken
	q.mu.Unlock()
	if broken {
		return store.Pending{}, errors.New("the queue is broken")
	}
	return q.Store.AddPendingFrom(ctx, principal, chatID, text, sender)
}

var _ = Describe("a chat that is written from two threads", func() {
	ctx := context.Background()
	var (
		fake         *placeAddon
		sh           *shared
		r            *connRig
		b            connectors.Binding
		holdA, holdB chan struct{}
		openA, openB func()
		queue        *brokenQueue
	)
	gate := func() (chan struct{}, func()) {
		ch := make(chan struct{})
		var once sync.Once
		open := func() { once.Do(func() { close(ch) }) }
		return ch, open
	}
	script := func(a, bb chan struct{}) func(workspace.Actor, string) []studiotest.ToolStep {
		return func(_ workspace.Actor, text string) []studiotest.ToolStep {
			switch {
			case strings.Contains(text, "warm"):
				return []studiotest.ToolStep{{Say: "warmed"}}
			case strings.Contains(text, "alpha"):
				return []studiotest.ToolStep{
					write("/out/alpha.txt", "a"), {Block: a},
					{Tool: "send_message", Args: `{"text":"note of alpha"}`}, {Say: "answer alpha"},
				}
			case strings.Contains(text, "bravo"):
				return []studiotest.ToolStep{write("/out/bravo.txt", "b"), {Block: bb}, {Say: "answer bravo"}}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		}
	}
	setup := func(h *studiotest.GateHarness, in studio.ConnectorInput) {
		fake = &placeAddon{}
		sh = newShared()
		queue = &brokenQueue{Store: sh.chats}
		sh.chats = queue
		if h != nil {
			sh.deps = func(d *studio.Deps) { d.Harness = h }
		}
		holdA, openA = gate()
		holdB, openB = gate()
		DeferCleanup(openA)
		DeferCleanup(openB)
		kind := contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull}
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Kind: kind, Runtime: fake,
			Files: &contract.ConnectorFiles{Send: &contract.FileAbility{MaxBytes: 1 << 20}}})
		r = newConnRigWith(sh, connStore(), tr, script(holdA, holdB), nil)
		in.Kind, in.Token, in.Allow = "chatty", "tok", []string{"11", "U1"}
		b = r.bind(in)
	}
	msg := func(sender, thread, id, text, replyTo string) contract.ConnectorMessage {
		return contract.ConnectorMessage{Chat: "C1", Thread: thread, Mention: true, MessageID: id, ReplyTo: replyTo, SenderID: sender, SenderName: "S" + sender, Text: text}
	}
	ingest := func(m contract.ConnectorMessage) {
		Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: b.ID, ConnectorMessage: m})).To(Succeed())
	}
	idle := func() {
		Eventually(func() bool { return r.conns.RepliesActiveForTest() }, "10s", "10ms").Should(BeFalse())
	}
	// warm makes the chat of thread 7 and returns the ID of the answer in it,
	// which a reply from another thread names.
	warm := func() string {
		ingest(msg("11", "7", "m1", "warm", ""))
		waitFor("the first answer", func() bool { return strings.Contains(fake.said("7"), "warmed") })
		idle()
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for i, o := range fake.ops {
			if o.Op == contract.ConnectorOpSend && o.Text == "warmed" {
				if o.MessageID != "" {
					return o.MessageID
				}
				return fmt.Sprintf("out%d", i+1)
			}
			if o.Op == contract.ConnectorOpEdit && o.Text == "warmed" {
				return o.MessageID
			}
		}
		return ""
	}
	thread := studio.ConnectorInput{Conversation: connectors.ConversationThread, Reply: connectors.ReplyProgress}

	It("sends each answer, preview, typing, file and tool message to the thread that asked", func() {
		setup(nil, thread)
		answer := warm()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the preview of alpha", func() bool { return strings.Contains(fake.said("7"), "write_file") })
		ingest(msg("U1", "8", "m3", "bravo", answer))
		Expect(r.svc.List(ctx, alice, 10)).To(HaveLen(1), "the reply goes on in the chat of the answer")
		Expect(fake.at("8", contract.ConnectorOpSend, contract.ConnectorOpEdit, contract.ConnectorOpTyping)).To(BeEmpty(),
			"nothing of the turn of alpha shows in the other thread")

		openA()
		waitFor("the preview of bravo", func() bool { return strings.Contains(fake.said("8"), "write_file") })
		Expect(fake.at("8", contract.ConnectorOpTyping)).NotTo(BeEmpty())
		openB()
		waitFor("the answer of bravo", func() bool { return strings.Contains(fake.said("8"), "answer bravo") })
		idle()

		Expect(fake.said("7")).To(ContainSubstring("answer alpha"))
		Expect(fake.said("7")).To(ContainSubstring("note of alpha"))
		Expect(fake.said("7")).NotTo(ContainSubstring("bravo"))
		Expect(fake.said("8")).NotTo(ContainSubstring("alpha"))
		Expect(fake.at("7", contract.ConnectorOpSendFile)).To(Equal([]string{"alpha.txt"}))
		Expect(fake.at("8", contract.ConnectorOpSendFile)).To(Equal([]string{"bravo.txt"}))
	})

	It("keeps a message of another thread out of the running turn, also at its next model request", func() {
		h := studiotest.NewGateHarness()
		setup(h, studio.ConnectorInput{Conversation: connectors.ConversationThread})
		h.Gate <- struct{}{}
		ingest(msg("11", "7", "m1", "warm", ""))
		waitFor("the first answer", func() bool { return fake.said("7") != "" })
		idle()

		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the turn of alpha", func() bool { return len(h.Sent()) == 2 })
		ingest(msg("U1", "8", "m3", "bravo", "m1"))
		h.Gate <- struct{}{}
		waitFor("the turn of bravo", func() bool { return len(h.Sent()) == 3 })
		Expect(h.Delivered()).To(BeEmpty())
		h.Gate <- struct{}{}
		waitFor("the answer of bravo", func() bool { return fake.said("8") != "" })
		idle()
		Expect(h.Sent()[2]).To(Equal("bravo"))
		Expect(fake.at("7", contract.ConnectorOpSend)).To(HaveExactElements(HaveSuffix("warmdone"), HaveSuffix("alphadone")))
		Expect(fake.at("8", contract.ConnectorOpSend)).To(HaveExactElements(HaveSuffix("bravodone")))
	})

	It("still lets a message of the same thread join the running turn", func() {
		h := studiotest.NewGateHarness()
		setup(h, studio.ConnectorInput{Conversation: connectors.ConversationThread})
		ingest(msg("11", "7", "m1", "alpha", ""))
		waitFor("the turn", func() bool { return len(h.Sent()) == 1 })
		ingest(msg("U1", "7", "m2", "and more", ""))
		h.Gate <- struct{}{}
		idle()
		Expect(h.Delivered()).To(Equal([][]string{{"and more"}}))
		Expect(h.Sent()).To(HaveLen(1))
		Expect(fake.at("7", contract.ConnectorOpSend)).To(HaveLen(1))
	})

	It("leaves the turn of one thread intact when a message of another cannot start", func() {
		setup(nil, thread)
		answer := warm()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the preview of alpha", func() bool { return strings.Contains(fake.said("7"), "write_file") })
		queue.mu.Lock()
		queue.broken = true
		queue.mu.Unlock()
		ingest(msg("U1", "8", "m3", "bravo", answer))
		Expect(fake.at("8", contract.ConnectorOpSend)).To(HaveLen(1), "the person is told")
		openA()
		waitFor("the answer of alpha", func() bool { return strings.Contains(fake.said("7"), "answer alpha") })
		idle()
		Expect(fake.said("7")).To(ContainSubstring("note of alpha"), "the grant of the running turn is kept")
		Expect(fake.said("8")).NotTo(ContainSubstring("alpha"))
	})
})
