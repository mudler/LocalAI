package studio_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("answering a worker's question from the chat", func() {
	const task = "research the thing"
	ctx := context.Background()

	var (
		sh    *shared
		st    connectors.Store
		hs    handover.Store
		mu    sync.Mutex
		steps map[string][]studiotest.ToolStep
	)
	on := func(text string, s ...studiotest.ToolStep) {
		mu.Lock()
		defer mu.Unlock()
		steps[text] = s
	}
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		mu.Lock()
		defer mu.Unlock()
		for suffix, s := range steps {
			if strings.HasSuffix(text, suffix) {
				return s
			}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	askStep := func(q string) studiotest.ToolStep {
		return studiotest.ToolStep{Tool: "ask_person", Args: fmt.Sprintf(`{"question":%q}`, q)}
	}

	BeforeEach(func() {
		sh, st = newShared(), connStore()
		var err error
		hs, err = handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		steps = map[string][]studiotest.ToolStep{}
		on("go", studiotest.ToolStep{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"` + task + `"}`}, studiotest.ToolStep{Say: "handed"})
		on(task, askStep("Which year?"), studiotest.ToolStep{Say: "asked"})
	})

	// start hands the task over and waits until n questions are sent and their
	// messages are known.
	start := func(n int) (*handoverRig, string, handover.Job) {
		GinkgoHelper()
		r := newHandoverRig(sh, st, hs, script)
		parent := r.message(11, "go")
		var j handover.Job
		waitFor("the questions to be sent", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			j = r.job(parent)
			return len(j.Requests) == n && len(j.Messages) == n && j.State == handover.StateWaitingAnswer
		})
		return r, parent, j
	}
	// questionID is the platform ID of the message that asked the request.
	questionID := func(j handover.Job, code string) int64 {
		GinkgoHelper()
		for _, m := range j.Messages {
			if m.Request == code {
				id, err := strconv.ParseInt(m.ID, 10, 64)
				Expect(err).NotTo(HaveOccurred())
				return id
			}
		}
		Fail("no message for the request " + code)
		return 0
	}
	// said tells whether the bot said a text with sub in it.
	said := func(r *handoverRig, sub string) bool {
		for _, a := range r.bot.answers() {
			if strings.Contains(a, sub) {
				return true
			}
		}
		return false
	}
	direct := func(r *handoverRig, m contract.ConnectorMessage) (string, bool) {
		GinkgoHelper()
		b, err := st.GetBinding(ctx, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		return r.conns.AnswerHandoverForTest(ctx, b, m, hostmsg.Voice{})
	}
	msg := func(from, text string) contract.ConnectorMessage {
		return contract.ConnectorMessage{Chat: "11", Direct: true, SenderID: from, Text: text}
	}

	It("answers a reply to the question, drops the quote, and starts no turn of the bot", func() {
		on("only 2025>>>", studiotest.ToolStep{Say: "used 2025"})
		r, parent, j := start(1)
		q := j.Requests[0]
		r.bot.sayWithID(5, 11, "> Researcher asks (#"+q.Code+"): Which year?\n> more\nonly 2025", questionID(j, q.Code))
		waitFor("the answer", func() bool { return r.job(parent).Requests[0].Status == handover.RequestAnswered })
		got := r.job(parent)
		Expect(got.Requests[0].Answer).To(Equal("only 2025"))
		Expect(got.Requests[0].By).To(Equal("11"))
		waitFor("the host message", func() bool { return said(r, "#"+q.Code) && said(r, "Researcher") })
		Expect(r.words(parent)).To(Equal([]string{"go"}), "the reply is not a message of the bot's chat")
		done := r.drive(parent)
		Expect(done.State).To(Equal(handover.StateDone))
		Expect(r.words(j.WorkerChat)[1]).To(HaveSuffix("<<<only 2025>>>"))
	})

	It("takes a reply of yes as the answer to the question it replies to", func() {
		r, parent, j := start(1)
		r.bot.sayWithID(5, 11, "yes", questionID(j, j.Requests[0].Code))
		waitFor("the answer", func() bool { return r.job(parent).Requests[0].Status == handover.RequestAnswered })
		Expect(r.job(parent).Requests[0].Answer).To(Equal("yes"))
	})

	It("sends a bare yes, ok or no, and a code without the hash, to the bot", func() {
		r, parent, j := start(1)
		code := j.Requests[0].Code
		for i, text := range []string{"yes", "ok", "no", strings.ToLower(code) + " blue"} {
			r.bot.say(10+i, 11, "Ada", "ada", text)
			waitFor("a turn of the bot for "+text, func() bool { return len(r.words(parent)) == i+2 })
			idle(r.svc, alice, parent)
		}
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen))
	})

	It("answers #CODE in any case and sends a bare code to the bot", func() {
		on("blue>>>", studiotest.ToolStep{Say: "painted"})
		r, parent, j := start(1)
		code := j.Requests[0].Code
		r.bot.say(10, 11, "Ada", "ada", "#"+code)
		r.bot.say(11, 11, "Ada", "ada", "#"+code+"   ")
		waitFor("two turns of the bot", func() bool { return len(r.words(parent)) == 3 })
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen), "a code with no answer is not an answer")
		r.bot.say(12, 11, "Ada", "ada", "#"+strings.ToLower(code)+" blue")
		waitFor("the answer", func() bool { return r.job(parent).Requests[0].Status == handover.RequestAnswered })
		Expect(r.job(parent).Requests[0].Answer).To(Equal("blue"))
		Expect(r.words(parent)).To(HaveLen(3))
	})

	It("answers #JOB with the oldest open question", func() {
		on(task, askStep("First?"), askStep("Second?"), studiotest.ToolStep{Say: "asked"})
		r, parent, j := start(2)
		r.bot.say(10, 11, "Ada", "ada", "#"+j.Code+" one")
		waitFor("the answer", func() bool { return r.job(parent).Requests[0].Status == handover.RequestAnswered })
		got := r.job(parent)
		Expect(got.Requests[0].Text).To(Equal("First?"))
		Expect(got.Requests[1].Status).To(Equal(handover.RequestOpen))
	})

	It("answers the question that a reply points at when two are open", func() {
		on(task, askStep("First?"), askStep("Second?"), studiotest.ToolStep{Say: "asked"})
		r, parent, j := start(2)
		r.bot.sayWithID(5, 11, "the second one", questionID(j, j.Requests[1].Code))
		waitFor("the answer", func() bool { return r.job(parent).Requests[1].Status == handover.RequestAnswered })
		got := r.job(parent)
		Expect(got.Requests[1].Answer).To(Equal("the second one"))
		Expect(got.Requests[0].Status).To(Equal(handover.RequestOpen))
	})

	It("answers a thread reply under the question, as Slack sends it", func() {
		r, parent, j := start(1)
		q := j.Requests[0]
		text, ok := direct(r, contract.ConnectorMessage{Chat: "11", Thread: j.Messages[0].ID, SenderID: "11", Text: "from the thread"})
		Expect(ok).To(BeTrue())
		Expect(text).NotTo(BeEmpty())
		Expect(r.job(parent).Requests[0].Answer).To(Equal("from the thread"))
		Expect(r.job(parent).Requests[0].Code).To(Equal(q.Code))
	})

	It("keeps a quote line of a thread message that is no reply, and drops it only with a reply", func() {
		r, parent, j := start(1)
		_, ok := direct(r, contract.ConnectorMessage{Chat: "11", Thread: j.Messages[0].ID, SenderID: "11", Text: "> not a quote\nreal"})
		Expect(ok).To(BeTrue())
		Expect(r.job(parent).Requests[0].Answer).To(Equal("> not a quote\nreal"))
	})

	It("refuses another sender, says so, and changes nothing", func() {
		r, parent, j := start(1)
		before := r.job(parent)
		// Sender 22 is paired but did not start the job and is not the owner.
		text, ok := direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: j.Messages[0].ID, SenderID: "22", Text: "blue"})
		Expect(ok).To(BeTrue())
		Expect(text).To(ContainSubstring("Only"))
		text, ok = direct(r, msg("22", "#"+j.Requests[0].Code+" blue"))
		Expect(ok).To(BeTrue())
		Expect(text).To(ContainSubstring("Only"))
		Expect(r.job(parent).Requests).To(Equal(before.Requests))
		Expect(r.words(parent)).To(Equal([]string{"go"}))
	})

	It("refuses a sender whose pairing ended, even the one who started the job", func() {
		r, parent, j := start(1)
		b, err := st.GetBinding(ctx, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		b.Paired = slicesDeleteSender(b.Paired, "11")
		b.Paired = append(b.Paired, connectors.PairedSender{SenderID: "33", At: sh.clock.Now()})
		Expect(st.PutBinding(ctx, b)).To(Succeed())
		j2 := j
		Expect(j2.Sender.ID).To(Equal("11"))
		text, ok := direct(r, msg("11", "#"+j.Requests[0].Code+" blue"))
		Expect(ok).To(BeTrue())
		Expect(text).To(ContainSubstring("Only"))
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen))
	})

	It("lets the sender of the job answer while paired, though not marked as the owner", func() {
		r, parent, _ := start(1)
		j := r.job(parent)
		// A job started by the paired sender 22.
		_, err := hs.Update(ctx, j.ID, func(w *handover.Job) error { w.Sender.ID = "22"; return nil })
		Expect(err).NotTo(HaveOccurred())
		_, ok := direct(r, msg("22", "#"+j.Requests[0].Code+" mine"))
		Expect(ok).To(BeTrue())
		Expect(r.job(parent).Requests[0].Answer).To(Equal("mine"))
		Expect(r.job(parent).Requests[0].By).To(Equal("22"))
	})

	It("sends a code typed in another chat of the binding to the bot", func() {
		r, parent, j := start(1)
		m := msg("11", "#"+j.Requests[0].Code+" blue")
		m.Chat = "999"
		_, ok := direct(r, m)
		Expect(ok).To(BeFalse())
		m = contract.ConnectorMessage{Chat: "999", SenderID: "11", ReplyTo: j.Messages[0].ID, Text: "blue"}
		_, ok = direct(r, m)
		Expect(ok).To(BeFalse())
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen))
	})

	It("sends a thread of another place to the bot", func() {
		r, _, _ := start(1)
		_, ok := direct(r, contract.ConnectorMessage{Chat: "11", Thread: "somewhere-else", SenderID: "11", Text: "blue"})
		Expect(ok).To(BeFalse())
	})

	It("sends a reply to the message of a finished job to the bot", func() {
		on(task, studiotest.ToolStep{Say: "all done"})
		r := newHandoverRig(sh, st, hs, script)
		parent := r.message(11, "go")
		got := r.drive(parent)
		Expect(got.State).To(Equal(handover.StateDone))
		waitFor("the notice", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			return len(r.job(parent).Messages) > 0
		})
		j := r.job(parent)
		r.bot.sayWithID(5, 11, "thanks", questionIDOfFirst(j))
		waitFor("a turn of the bot", func() bool { return len(r.words(parent)) == 2 })
	})

	It("says that a question no longer waits when it expired, and sends the answer nowhere", func() {
		r, parent, j := start(1)
		sh.clock.Advance(25 * time.Hour)
		r.bot.sayWithID(5, 11, "late", questionID(j, j.Requests[0].Code))
		waitFor("the host message", func() bool { return said(r, "no longer") })
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen))
		Expect(r.job(parent).Requests[0].Answer).To(BeEmpty())
		Expect(r.words(parent)).To(Equal([]string{"go"}))
	})

	It("sends a reply to a question that is answered already to the bot, and changes nothing", func() {
		r, parent, j := start(1)
		code := j.Requests[0].Code
		Expect(r.handoff.AnswerForTest(ctx, j.ID, code, "first", "11")).To(Succeed())
		text, ok := direct(r, msg("11", "#"+code+" second"))
		Expect(ok).To(BeFalse(), "a closed code is only a word for the bot")
		Expect(text).To(BeEmpty())
		before := r.job(parent)
		text, ok = direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: j.Messages[0].ID, SenderID: "11", Text: "thanks"})
		Expect(ok).To(BeFalse(), "the next line may be for the bot")
		Expect(text).To(BeEmpty())
		Expect(r.job(parent)).To(Equal(before))
		Expect(r.job(parent).Requests[0].Answer).To(Equal("first"))
	})

	It("tells a reply to a question that expired that it no longer waits", func() {
		r, parent, j := start(1)
		sh.clock.Advance(25 * time.Hour)
		text, ok := direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: j.Messages[0].ID, SenderID: "11", Text: "late"})
		Expect(ok).To(BeTrue())
		Expect(text).To(ContainSubstring("no longer"))
		Expect(r.job(parent).Requests[0].Answer).To(BeEmpty())
	})

	It("keeps the first of two answers in a row and sends the second to the bot", func() {
		r, parent, j := start(1)
		reply := func(text string) bool {
			_, ok := direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: j.Messages[0].ID, SenderID: "11", Text: text})
			return ok
		}
		Expect(reply("one")).To(BeTrue())
		Expect(reply("two")).To(BeFalse())
		Expect(r.job(parent).Requests[0].Answer).To(Equal("one"))
	})

	It("lets an account marked as the owner answer a job that another sender started", func() {
		r, parent, j := start(1)
		_, err := hs.Update(ctx, j.ID, func(w *handover.Job) error { w.Sender.ID = "22"; return nil })
		Expect(err).NotTo(HaveOccurred())
		b, err := st.GetBinding(ctx, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(b.IsMe("11", sh.clock.Now())).To(BeTrue())
		_, ok := direct(r, msg("11", "#"+j.Requests[0].Code+" from the owner"))
		Expect(ok).To(BeTrue())
		got := r.job(parent).Requests[0]
		Expect(got.Answer).To(Equal("from the owner"))
		Expect(got.By).To(Equal("11"))
	})

	It("records an answer that arrives while the worker's turn runs, and gives it after the turn", func() {
		release := make(chan struct{})
		on("run>>>", studiotest.ToolStep{Say: "used it"})
		on(task, askStep("Which year?"), studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "asked"})
		r := newHandoverRig(sh, st, hs, script)
		parent := r.message(11, "go")
		var j handover.Job
		waitFor("the question while the turn runs", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			j = r.job(parent)
			return len(j.Requests) == 1 && len(j.Messages) == 1
		})
		Expect(turn(r.svc, alice, j.WorkerChat).Running).To(BeTrue())
		_, ok := direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: j.Messages[0].ID, SenderID: "11", Text: "run"})
		Expect(ok).To(BeTrue())
		Expect(r.job(parent).Requests[0].Answer).To(Equal("run"))
		Expect(r.words(j.WorkerChat)).To(HaveLen(1), "the answer starts no turn")
		close(release)
		done := r.drive(parent)
		Expect(done.State).To(Equal(handover.StateDone))
		words := r.words(j.WorkerChat)
		Expect(words).To(HaveLen(2))
		Expect(words[1]).To(HaveSuffix("<<<run>>>"))
	})

	It("sends a reply to a message that asked no question to the bot", func() {
		r, parent, j := start(1)
		_, err := hs.Update(ctx, j.ID, func(w *handover.Job) error {
			w.Messages = append(w.Messages, handover.Posted{ID: "777"})
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		_, ok := direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: "777", SenderID: "11", Text: "hm"})
		Expect(ok).To(BeFalse())
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen))
	})

	It("drops blank quote lines of a reply", func() {
		r, parent, j := start(1)
		_, ok := direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: j.Messages[0].ID, SenderID: "11", Text: "> Researcher asks\n>\n> more\nthe answer"})
		Expect(ok).To(BeTrue())
		Expect(r.job(parent).Requests[0].Answer).To(Equal("the answer"))
	})

	It("asks for a reply to the question when a code matches two open questions", func() {
		on("task a", askStep("A?"), studiotest.ToolStep{Say: "asked"})
		on("task b", askStep("B?"), studiotest.ToolStep{Say: "asked"})
		on("go", studiotest.ToolStep{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"task a"}`},
			studiotest.ToolStep{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"task b"}`}, studiotest.ToolStep{Say: "handed"})
		r := newHandoverRig(sh, st, hs, script)
		parent := r.message(11, "go")
		var jobs []handover.Job
		waitFor("two waiting jobs", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			jobs = r.jobs(parent)
			return len(jobs) == 2 && jobs[0].State == handover.StateWaitingAnswer && jobs[1].State == handover.StateWaitingAnswer
		})
		code := jobs[0].Requests[0].Code
		_, err := hs.Update(ctx, jobs[1].ID, func(w *handover.Job) error { w.Requests[0].Code = code; return nil })
		Expect(err).NotTo(HaveOccurred())
		text, ok := direct(r, msg("11", "#"+code+" blue"))
		Expect(ok).To(BeTrue())
		Expect(text).To(ContainSubstring("Reply to the question"))
		for _, j := range r.jobs(parent) {
			Expect(j.Requests[0].Status).To(Equal(handover.RequestOpen))
		}
	})

	It("caps the answer at 2000 characters", func() {
		r, parent, j := start(1)
		_, ok := direct(r, msg("11", "#"+j.Requests[0].Code+" "+strings.Repeat("x", 3000)))
		Expect(ok).To(BeTrue())
		Expect([]rune(r.job(parent).Requests[0].Answer)).To(HaveLen(2001), "2000 and the ellipsis, as answer() cuts")
	})

	It("sends an answer that is empty after the quote to the bot", func() {
		r, parent, j := start(1)
		_, ok := direct(r, contract.ConnectorMessage{Chat: "11", ReplyTo: j.Messages[0].ID, SenderID: "11", Text: "> Researcher asks\n> more\n  "})
		Expect(ok).To(BeFalse())
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen))
	})
})

func slicesDeleteSender(in []connectors.PairedSender, id string) []connectors.PairedSender {
	var out []connectors.PairedSender
	for _, p := range in {
		if p.SenderID != id {
			out = append(out, p)
		}
	}
	return out
}

func questionIDOfFirst(j handover.Job) int64 {
	id, err := strconv.ParseInt(j.Messages[0].ID, 10, 64)
	Expect(err).NotTo(HaveOccurred())
	return id
}
