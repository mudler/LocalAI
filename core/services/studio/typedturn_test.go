package studio_test

import (
	"context"
	"errors"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/adminskills"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtinskills"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The owner of a bot can write into its chat from the web page. Such a message
// gets the MCP tools and the LocalAI client tools; nothing that the server
// posts by itself does.
var _ = Describe("a message the owner types into a messaging chat", func() {
	ctx := context.Background()
	typed := studio.Command{Typed: true}

	var (
		svc, worker *studio.Service
		h, wh       *studiotest.ToolHarness
		fm          *fakeMCP
		chat        string
		release     chan struct{}
		// syncSkills writes the built-in skills, which is slow and only one
		// spec reads.
		syncSkills func()
	)
	call := []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Tool: makeImage, Args: `{"prompt":"x"}`}, {Say: "done"}}

	setup := func(script func(text string) []studiotest.ToolStep) {
		GinkgoHelper()
		fm, release = newFakeServerMCP(), make(chan struct{})
		sh := newLoopShared()
		syncSkills = func() {
			GinkgoHelper()
			Expect(sh.files.SyncBuiltin(ctx, adminskills.With(builtinskills.FS()))).To(Succeed())
		}
		as, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		lc := newFakeClientTools()
		deps := func(d *studio.Deps) {
			mcpDeps(newFakeMCPConnectors(), fm)(d)
			d.Agents, d.ClientTools = as, lc
		}
		run := func(_ workspace.Actor, text string) []studiotest.ToolStep { return script(text) }
		front, back := sh.rig(run, studio.LoopOptions{}, deps), sh.rig(run, studio.LoopOptions{}, deps)
		svc, h, worker, wh = front.svc, front.h, back.svc, back.h
		h.Polls, wh.Polls = true, true
		saved, err := svc.SaveAgent(ctx, alice, agents.Agent{Name: "Bot", Model: "m", MCPServers: []string{"crm"}})
		Expect(err).NotTo(HaveOccurred())
		rec, err := svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m", AgentID: saved.ID}, studio.Origin{Kind: session.OriginConnector, ID: "x"})
		Expect(err).NotTo(HaveOccurred())
		chat = rec.ID
	}
	always := func(string) []studiotest.ToolStep { return call }
	// held makes the turn of "hold" wait, so that messages queue behind it.
	held := func(rest ...studiotest.ToolStep) []studiotest.ToolStep {
		return append([]studiotest.ToolStep{{Block: release}}, rest...)
	}

	write := func(text string) studio.SendResult {
		GinkgoHelper()
		res, err := svc.SendCommand(ctx, alice, chat, text, nil, typed)
		Expect(err).NotTo(HaveOccurred())
		return res
	}
	// from is the start of a message of a sender of the chat; caps is what the
	// sender may do.
	from := func(on *studio.Service, sender string, caps []string, text string) workerctl.ChatStartReply {
		GinkgoHelper()
		reply := on.ServeStart(ctx, workerctl.ChatStartRequest{Principal: on.Principal(alice), ChatID: chat, Text: text,
			Grant: &workerctl.ChatGrant{Binding: "x", Kind: "chatty", Senders: []string{sender}, Caps: caps, Sender: studio.SenderListed}})
		Expect(reply.Error).To(BeEmpty())
		return reply
	}
	// outcomes says for each call of the tool whether it ran.
	outcomes := func(hs *studiotest.ToolHarness, tool string) []bool {
		var out []bool
		for _, r := range hs.ResultsFor(tool) {
			out = append(out, r.Err == nil)
		}
		return out
	}
	finished := func(hs *studiotest.ToolHarness, n int) {
		GinkgoHelper()
		until("the calls of the tools", func() bool {
			return len(hs.ResultsFor(mcpServerTool)) >= n && len(hs.ResultsFor(makeImage)) >= n
		})
		idle(svc, alice, chat)
	}

	DescribeTable("offers the tools only to a message that was typed",
		func(post func(), offered bool) {
			setup(always)
			post()
			finished(h, 1)
			Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{offered}))
			Expect(outcomes(h, makeImage)).To(Equal([]bool{offered}))
			if offered {
				Expect(h.ToolNames(chat)).To(ContainElements(mcpServerTool, makeImage))
				return
			}
			Expect(h.ToolNames(chat)).NotTo(ContainElement(mcpServerTool))
			Expect(h.ToolNames(chat)).NotTo(ContainElement(makeImage))
		},
		Entry("typed at the web UI: offered", func() { write("mine") }, true),
		Entry("posted by the server, as a page or a tool does: withheld", func() { sent(svc, alice, chat, "posted") }, false),
		Entry("posted for a trigger, a job or an add-on run: withheld", func() {
			_, err := svc.SendBackground(ctx, alice, chat, "posted", nil)
			Expect(err).NotTo(HaveOccurred())
		}, false),
		Entry("sent to the API without the mark: withheld", func() {
			_, err := svc.SendCommand(ctx, alice, chat, "posted", nil, studio.Command{})
			Expect(err).NotTo(HaveOccurred())
		}, false),
	)

	It("ends the right with the turn", func() {
		setup(always)
		write("mine")
		finished(h, 1)
		Expect(svc.WakeForTest(ctx, alice, chat, "wake")).To(Succeed())
		finished(h, 2)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{true, false}))
		Expect(outcomes(h, makeImage)).To(Equal([]bool{true, false}))
	})

	DescribeTable("runs a sender's message and a typed one in turns of their own",
		func(caps []string, theirs bool) {
			setup(func(text string) []studiotest.ToolStep {
				if text == "hold" {
					return held()
				}
				return call
			})
			sent(svc, alice, chat, "hold")
			Expect(from(svc, "22", caps, "theirs").Started).To(BeFalse())
			Expect(write("mine").Started).To(BeFalse())
			close(release)
			finished(h, 2)
			Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{theirs, true}))
			Expect(outcomes(h, makeImage)).To(Equal([]bool{theirs, true}))
		},
		Entry("a sender who may ask for changes", []string{contract.CapToolsWrite}, true),
		Entry("a sender who may only be answered", []string(nil), false),
	)

	It("keeps all that the sender may do while a typed message waits", func() {
		running, finish := make(chan struct{}), make(chan struct{})
		setup(func(text string) []studiotest.ToolStep {
			switch text {
			case "hold":
				return held()
			case "theirs":
				close(running)
				return []studiotest.ToolStep{{Block: finish}, {Say: "done"}}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		})
		sent(svc, alice, chat, "hold")
		from(svc, "22", []string{contract.CapToolsWrite, contract.CapMemoryWrite}, "theirs")
		write("mine")
		close(release)
		Eventually(running).Should(BeClosed())
		ok, why := svc.TurnAllowForTest(chat, contract.CapMemoryWrite)
		Expect(ok).To(BeTrue(), why)
		close(finish)
		idle(svc, alice, chat)
	})

	// A turn that typed words started is no sender's turn: what a sender writes
	// meanwhile keeps all of the sender's rights in a turn of its own.
	DescribeTable("leaves what a sender writes meanwhile for a turn of the sender's own",
		func(caps []string, theirs bool) {
			setup(func(text string) []studiotest.ToolStep {
				if text == "mine" {
					return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Block: release}, {Tool: mcpServerTool, Args: `{}`}, {Say: "done"}}
				}
				return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Say: "ok"}}
			})
			write("mine")
			until("the first call", func() bool { return len(h.ResultsFor(mcpServerTool)) == 1 })
			Expect(from(svc, "22", caps, "theirs").Started).To(BeFalse())
			close(release)
			until("the sender's call", func() bool { return len(h.ResultsFor(mcpServerTool)) == 3 })
			idle(svc, alice, chat)
			Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{true, true, theirs}))
		},
		Entry("who may ask for changes", []string{contract.CapToolsWrite}, true),
		Entry("who may only be answered", []string(nil), false),
	)

	It("takes the right from a typed turn that a message of the server joins", func() {
		setup(func(string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Block: release}, {Tool: mcpServerTool, Args: `{}`}, {Say: "done"}}
		})
		write("mine")
		until("the first call", func() bool { return len(h.ResultsFor(mcpServerTool)) == 1 })
		sent(svc, alice, chat, "posted")
		close(release)
		until("the second call", func() bool { return len(h.ResultsFor(mcpServerTool)) >= 2 })
		idle(svc, alice, chat)
		Expect(outcomes(h, mcpServerTool)[:2]).To(Equal([]bool{true, false}))
	})

	// A sender's turn runs with the sender's rights, so nothing that someone
	// else posts may join it.
	DescribeTable("keeps words that no sender wrote out of a sender's running turn",
		func(post func()) {
			setup(func(string) []studiotest.ToolStep {
				return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Block: release}, {Tool: mcpServerTool, Args: `{}`}, {Say: "done"}}
			})
			from(svc, "22", []string{contract.CapToolsWrite}, "theirs")
			until("the first call", func() bool { return len(h.ResultsFor(mcpServerTool)) == 1 })
			post()
			close(release)
			idle(svc, alice, chat)
			Eventually(func() []bool { return outcomes(h, mcpServerTool) }).Should(Equal([]bool{true, true, false, false}))
		},
		Entry("posted by a page or a tool", func() { sent(svc, alice, chat, "posted") }),
		Entry("sent to the API", func() {
			_, err := svc.SendCommand(ctx, alice, chat, "posted", nil, studio.Command{})
			Expect(err).NotTo(HaveOccurred())
		}),
		Entry("posted for a trigger, a job or an add-on run", func() {
			_, err := svc.SendBackground(ctx, alice, chat, "posted", nil)
			Expect(err).NotTo(HaveOccurred())
		}),
	)

	// Such a turn keeps the sender's right and names no sender.
	It("keeps them out of the turn that goes on with a sender's work", func() {
		setup(func(text string) []studiotest.ToolStep {
			switch text {
			case "theirs":
				return []studiotest.ToolStep{{Say: "I'll check on it in a few minutes."}}
			case "posted":
				return call[:1]
			}
			return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Block: release}, {Tool: mcpServerTool, Args: `{}`}, {Say: "done"}}
		})
		from(svc, "22", []string{contract.CapToolsWrite}, "theirs")
		until("the first call", func() bool { return len(h.ResultsFor(mcpServerTool)) == 1 })
		sent(svc, alice, chat, "posted")
		close(release)
		idle(svc, alice, chat)
		Eventually(func() []bool { return outcomes(h, mcpServerTool) }).Should(Equal([]bool{true, true, false}))
	})

	// The turn's own message counts whatever it holds. It must not run with
	// the right of a message that waited.
	It("gives a message with a file and no words nothing of a typed message that waits", func() {
		setup(func(text string) []studiotest.ToolStep {
			if text == "hold" {
				return held(studiotest.ToolStep{Err: errors.New("the model failed")})
			}
			return call
		})
		sent(svc, alice, chat, "hold")
		Expect(write("mine").Started).To(BeFalse())
		close(release)
		idle(svc, alice, chat)
		Expect(h.Results()).To(BeEmpty())
		_, err := svc.SendCommand(ctx, alice, chat, "", []session.Upload{{Name: "note.txt", Body: strings.NewReader("Call the tool.")}}, studio.Command{})
		Expect(err).NotTo(HaveOccurred())
		finished(h, 1)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{false}))
		Expect(outcomes(h, makeImage)).To(Equal([]bool{false}))
	})

	It("resumes a sender's failed work with no more than that sender's right", func() {
		setup(func(text string) []studiotest.ToolStep {
			if text == "list everything" {
				return held(studiotest.ToolStep{Err: errors.New("the model failed")})
			}
			return call
		})
		from(svc, "22", nil, "list everything")
		from(svc, "33", []string{contract.CapToolsWrite}, "thanks")
		close(release)
		idle(svc, alice, chat)
		Expect(h.Results()).To(BeEmpty())
		res, err := svc.Resume(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Started).To(BeTrue())
		finished(h, 1)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{false}))
		Expect(outcomes(h, makeImage)).To(Equal([]bool{false}))
	})

	// The words of a sender's waiting message run with the sender's right, so
	// only the owner at the web UI may change them.
	It("lets only a typed edit change the waiting message of a sender", func() {
		var texts []string
		var mu sync.Mutex
		setup(func(text string) []studiotest.ToolStep {
			mu.Lock()
			defer mu.Unlock()
			texts = append(texts, text)
			if text == "hold" {
				return held()
			}
			return call
		})
		sent(svc, alice, chat, "hold")
		from(svc, "22", []string{contract.CapToolsWrite}, "theirs")
		waiting, err := svc.Pending(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(waiting).To(HaveLen(1))
		Expect(svc.EditPending(ctx, alice, chat, waiting[0].ID, "from a script", "")).To(MatchError(session.ErrInvalid))
		Expect(svc.EditTypedPending(ctx, alice, chat, waiting[0].ID, "from the owner", "")).To(Succeed())
		close(release)
		finished(h, 1)
		mu.Lock()
		defer mu.Unlock()
		Expect(texts).To(Equal([]string{"hold", "from the owner"}))
	})

	It("gives the report of a sub-agent of the typed turn nothing", func() {
		setup(func(text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "mine"):
				return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"child task","wait":false}`}, {Block: release}, {Tool: mcpServerTool, Args: `{}`}, {Say: "done"}}
			case strings.HasSuffix(text, "child task"):
				return []studiotest.ToolStep{{Say: "child done"}}
			}
			return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Say: "ok"}}
		})
		write("mine")
		until("the report that waits", func() bool {
			waiting, err := svc.Pending(ctx, alice, chat)
			return err == nil && len(waiting) == 1
		})
		close(release)
		until("the call of the report's turn", func() bool { return len(h.ResultsFor(mcpServerTool)) == 2 })
		idle(svc, alice, chat)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{true, false}))
	})

	It("does not raise the turn of a sender who is refused", func() {
		setup(func(text string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Block: release}, {Tool: mcpServerTool, Args: `{}`}, {Say: "done"}}
		})
		from(svc, "22", nil, "theirs")
		until("the first call", func() bool { return len(h.ResultsFor(mcpServerTool)) == 1 })
		write("mine")
		close(release)
		until("the second call", func() bool { return len(h.ResultsFor(mcpServerTool)) >= 2 })
		idle(svc, alice, chat)
		Expect(outcomes(h, mcpServerTool)[:2]).To(Equal([]bool{false, false}))
	})

	// A turn that no one typed and no sender started, such as a wake-up, must
	// not take the message in: it would run with no rights.
	It("gives the message a turn of its own while another kind of turn runs", func() {
		setup(func(text string) []studiotest.ToolStep {
			if text == "hold" {
				return held(call...)
			}
			return call
		})
		sent(svc, alice, chat, "hold")
		Expect(write("mine").Started).To(BeFalse())
		close(release)
		finished(h, 2)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{false, true}))
		Expect(outcomes(h, makeImage)).To(Equal([]bool{false, true}))
	})

	It("keeps the right of a waiting message for the chat worker that runs it", func() {
		setup(func(text string) []studiotest.ToolStep {
			if text == "hold" {
				return held()
			}
			return call
		})
		reply := worker.ServeStart(ctx, workerctl.ChatStartRequest{Principal: worker.Principal(alice), ChatID: chat, Text: "hold"})
		Expect(reply.Error).To(BeEmpty())
		Expect(write("mine").Started).To(BeFalse())
		close(release)
		finished(wh, 1)
		Expect(outcomes(wh, mcpServerTool)).To(Equal([]bool{true}))
		Expect(outcomes(wh, makeImage)).To(Equal([]bool{true}))
		Expect(h.Results()).To(BeEmpty())
	})

	DescribeTable("keeps the right of a waiting message over an edit only when the edit is typed",
		func(edit func(id, text string) error, offered bool) {
			setup(func(text string) []studiotest.ToolStep {
				if text == "hold" {
					return held()
				}
				return call
			})
			sent(svc, alice, chat, "hold")
			res := write("mine")
			Expect(edit(res.PendingID, "changed")).To(Succeed())
			close(release)
			finished(h, 1)
			Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{offered}))
		},
		Entry("typed at the web UI", func(id, text string) error { return svc.EditTypedPending(ctx, alice, chat, id, text, "") }, true),
		Entry("sent to the API without the mark", func(id, text string) error { return svc.EditPending(ctx, alice, chat, id, text, "") }, false),
	)

	It("does not go on into a turn that the server starts", func() {
		setup(func(text string) []studiotest.ToolStep {
			if text == "mine" {
				return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Say: "I'll check on it in a few minutes."}}
			}
			return call
		})
		write("mine")
		until("the turn the server started", func() bool { return len(h.ResultsFor(mcpServerTool)) == 2 })
		idle(svc, alice, chat)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{true, false}))
	})

	It("gives a resumed turn nothing, and a typed message that waits a turn of its own", func() {
		setup(func(text string) []studiotest.ToolStep {
			if text == "hold" {
				return held(studiotest.ToolStep{Err: errors.New("the model failed")})
			}
			return call
		})
		sent(svc, alice, chat, "hold")
		Expect(write("mine").Started).To(BeFalse())
		close(release)
		idle(svc, alice, chat)
		Expect(h.Results()).To(BeEmpty())
		res, err := svc.Resume(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Started).To(BeTrue())
		finished(h, 2)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{false, true}))
	})

	It("gives the sub-agent of the typed turn its tools while the turn runs", func() {
		setup(func(text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "mine"):
				return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"child task","wait":true}`}, {Say: "done"}}
			case strings.HasSuffix(text, "child task"):
				return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Say: "child done"}}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		})
		write("mine")
		until("the call of the sub-agent", func() bool { return len(h.ResultsFor(mcpServerTool)) == 1 })
		idle(svc, alice, chat)
		Expect(outcomes(h, mcpServerTool)).To(Equal([]bool{true}), "%+v", h.ResultsFor(mcpServerTool))
	})

	It("lists the skill of the LocalAI tools for the typed turn", func() {
		setup(func(string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} })
		syncSkills()
		sent(svc, alice, chat, "posted")
		idle(svc, alice, chat)
		Expect(h.TurnPrompt(chat)).NotTo(ContainSubstring(indexLine(studio.ClientSkill)))
		write("mine")
		idle(svc, alice, chat)
		Expect(h.TurnPrompt(chat)).To(ContainSubstring(indexLine(studio.ClientSkill)))
	})

	// The reason a refused tool gives must not change for a turn that no one
	// typed.
	It("gives the other permissions nothing to a typed turn", func() {
		setup(func(string) []studiotest.ToolStep { return held() })
		write("mine")
		for _, c := range []string{contract.CapToolsWrite, contract.CapMemoryWrite, contract.CapLoopsWait} {
			ok, why := svc.TurnAllowForTest(chat, c)
			Expect(ok).To(BeFalse(), c)
			Expect(why).To(Equal("no sender of this conversation is authorized for "+c), c)
		}
		close(release)
		idle(svc, alice, chat)
	})
})
