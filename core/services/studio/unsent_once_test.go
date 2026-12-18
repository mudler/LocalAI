// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// recordingModel answers every request and keeps the last one.
type recordingModel struct {
	mu   sync.Mutex
	last []openai.ChatCompletionMessage
}

func (m *recordingModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer GinkgoRecover()
	var req openai.ChatCompletionRequest
	Expect(json.NewDecoder(r.Body).Decode(&req)).To(Succeed())
	m.mu.Lock()
	m.last = req.Messages
	m.mu.Unlock()
	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
}

// times counts word in the conversation of the last request, without the
// system prompt.
func (m *recordingModel) times(word string) (n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, msg := range m.last {
		if msg.Role != openai.ChatMessageRoleSystem {
			n += strings.Count(msg.Content, word)
		}
	}
	return n
}

// anywhere counts word in all of the last request.
func (m *recordingModel) anywhere(word string) (n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, msg := range m.last {
		n += strings.Count(msg.Content, word)
	}
	return n
}

// A message that never reached the model, because its turn was stopped or
// failed while the harness started, reaches it once after the transcript is
// cut or copied and the model state is rebuilt from it.
var _ = Describe("a message the model never got", func() {
	ctx := context.Background()
	var (
		model *recordingModel
		st    store.Store
		svc   *studio.Service
		id    string
	)
	BeforeEach(func() {
		var err error
		model = &recordingModel{}
		p := provider.New()
		p.Transport().SetHandler(model)
		st, err = store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err = studio.New(studio.Deps{Store: st, Provider: p, StateDir: GinkgoT().TempDir()})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(svc.Close(ctx)).To(Succeed()) })
		id = create(svc, alice)
		sent(svc, alice, id, "first")
		idle(svc, alice, id)
		// A turn that was stopped before the model got its message.
		for _, e := range []session.Entry{
			{Turn: 2, Role: session.RoleUser, Text: "zebra"},
			{Turn: 2, Role: session.RoleCheckpoint, Note: "unsent"},
		} {
			_, err = st.AppendEntry(ctx, id, e)
			Expect(err).NotTo(HaveOccurred())
		}
		rec, err := st.GetChat(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		rec.Turns = 2 // as the end of that turn leaves it
		Expect(st.UpdateChat(ctx, rec)).To(Succeed())
	})

	next := func(chat, text string) {
		GinkgoHelper()
		sent(svc, alice, chat, text)
		idle(svc, alice, chat)
		Expect(model.times(text)).To(Equal(1), "the message of the turn")
	}
	seqOf := func(text string) int64 {
		GinkgoHelper()
		es, err := svc.Messages(ctx, alice, id, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		for _, e := range es {
			if e.Text == text {
				return e.Seq
			}
		}
		Fail("no entry " + text)
		return 0
	}

	It("goes with the next message", func() {
		next(id, "third")
		Expect(model.times("zebra")).To(Equal(1))
	})

	It("reaches the model once in a fork", func() {
		rec, err := svc.Fork(ctx, alice, id, 0, "")
		Expect(err).NotTo(HaveOccurred())
		next(rec.ID, "third")
		Expect(model.times("zebra")).To(Equal(1))
		next(rec.ID, "fourth")
		Expect(model.times("zebra")).To(Equal(1))
	})

	It("reaches the model once in a fork of a chat that has no answer yet", func() {
		bare := create(svc, alice)
		_, err := st.AppendEntry(ctx, bare, session.Entry{Turn: 1, Role: session.RoleUser, Text: "okapi"})
		Expect(err).NotTo(HaveOccurred())
		rec, err := svc.Fork(ctx, alice, bare, 0, "")
		Expect(err).NotTo(HaveOccurred())
		next(rec.ID, "third")
		Expect(model.anywhere("okapi")).To(Equal(1))
	})

	It("does not bring older messages back when a turn of a fork is stopped", func() {
		rec, err := svc.Fork(ctx, alice, id, seqOf("ok"), "")
		Expect(err).NotTo(HaveOccurred())
		for _, e := range []session.Entry{
			{Turn: 2, Role: session.RoleUser, Text: "gnu"},
			{Turn: 2, Role: session.RoleCheckpoint, Note: "unsent"},
		} {
			_, err = st.AppendEntry(ctx, rec.ID, e)
			Expect(err).NotTo(HaveOccurred())
		}
		next(rec.ID, "third")
		Expect(model.times("first")).To(Equal(1))
		Expect(model.times("gnu")).To(Equal(1))
	})

	It("reaches the model once after a later message is edited", func() {
		next(id, "third")
		_, err := svc.EditAndRerun(ctx, alice, id, seqOf("third"), "edited")
		Expect(err).NotTo(HaveOccurred())
		idle(svc, alice, id)
		Expect(model.times("edited")).To(Equal(1))
		Expect(model.times("zebra")).To(Equal(1))
		next(id, "fourth")
		Expect(model.times("zebra")).To(Equal(1))
	})

	It("reaches the model once after the last answer is made again", func() {
		next(id, "third")
		_, err := svc.Regenerate(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		idle(svc, alice, id)
		Expect(model.times("third")).To(Equal(1))
		Expect(model.times("zebra")).To(Equal(1))
	})
})
