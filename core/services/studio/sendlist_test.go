package studio_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// useShares lets everybody use every shared agent.
type useShares struct{ studio.AgentShares }

func (useShares) Available() bool { return true }
func (useShares) Role(context.Context, string, string) (studio.AgentShareView, error) {
	return studio.AgentShareView{Role: studio.AgentRoleUse}, nil
}
func (useShares) Admit(ctx context.Context, _, _ string, run func(context.Context) error) error {
	return run(ctx)
}

// A saved agent may list the destinations it may send to. The kinds are
// made-up platforms.
var _ = Describe("the destinations an agent can send to", func() {
	ctx := context.Background()
	const bob = "bob"
	var (
		r    *connRig
		fake *postAddon
		team connectors.Binding // answers with an agent that may not post
		open connectors.Binding // a second connection, never listed

		mu    sync.Mutex
		steps []studiotest.ToolStep
	)
	general := connectors.Channel{ID: "G1", Label: "General", Approved: true}
	ops := connectors.Channel{ID: "G2", Label: "Ops"} // listed by the owner, not approved
	news := connectors.Channel{ID: "G3", Label: "News", Approved: true}
	other := connectors.Channel{ID: "S1", Label: "Elsewhere", Approved: true}

	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(text, "CHECK") || strings.HasSuffix(strings.TrimSpace(text), "call") {
			return append(append([]studiotest.ToolStep{}, steps...), studiotest.ToolStep{Say: "done"})
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	do := func(s ...studiotest.ToolStep) {
		mu.Lock()
		steps = s
		mu.Unlock()
	}
	send := func(conn, channel string) studiotest.ToolStep {
		return studiotest.ToolStep{Tool: "send_message", Args: `{"connection":"` + conn + `","channel":"` + channel + `","text":"hello"}`}
	}
	posted := func(channel string) func() []string {
		return func() []string { return fake.texts(channel, "") }
	}

	BeforeEach(func() {
		fake = &postAddon{}
		tp := studiobot.NewTransport(
			studiobot.Addon{ID: "chat-addon", Kind: contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull}, Runtime: fake},
			studiobot.Addon{ID: "service-addon", Kind: contract.ConnectorKind{ID: "servicey", Title: "Servicey", Delivery: contract.DeliveryPull, ToolOnly: true}, Runtime: &postAddon{}},
		)
		sh := newShared()
		sh.deps = func(d *studio.Deps) { d.AgentShares = useShares{} }
		r = newConnRigOpts(sh, connStore(), tp, script, nil, func(o *studio.ConnectorOptions) { o.OutboxPoll = 10 * time.Millisecond })
		// The real gate, so that the grants of the bot's agent count.
		r.svc.SetCapabilityGate(r.conns.CapabilityGate())
		bot, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Bot", Model: "m", Builtins: []string{"memory.write"}})
		Expect(err).NotTo(HaveOccurred())
		team = r.bind(studio.ConnectorInput{Kind: "chatty", Name: "Team chat", Token: "secret-token-1", Allow: []string{"11"}, AgentID: bot.ID, Channels: []connectors.Channel{general, ops, news}})
		open = r.bind(studio.ConnectorInput{Kind: "chatty", Name: "Open", Token: "secret-token-2", Allow: []string{"11"}, Channels: []connectors.Channel{other}})
		do()
	})

	names := 0
	save := func(list []agents.SendTarget, grants ...string) agents.Agent {
		names++
		a, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: fmt.Sprintf("Reporter %d", names), Model: "m", SendTo: list, Builtins: grants})
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		return a
	}
	chatOf := func(user, agentID string) string {
		rec, err := r.svc.Create(ctx, user, studio.CreateInput{AgentID: agentID})
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		return rec.ID
	}
	turn := func(user, chat string, s ...studiotest.ToolStep) []studiotest.ToolResult {
		do(s...)
		before := len(r.h.ResultsFor("send_message"))
		sent(r.svc, user, chat, "call")
		idle(r.svc, user, chat)
		return r.h.ResultsFor("send_message")[before:]
	}
	to := func(conn, channel string) []agents.SendTarget {
		return []agents.SendTarget{{Connection: conn, Channel: channel}}
	}

	Describe("saving", func() {
		It("takes only the owner's own connections and approved channels", func() {
			sb, err := r.conns.CreateConnector(ctx, alice, studio.ConnectorInput{Kind: "servicey", Name: "Code host", Token: "secret-token-3", ConfirmDuplicate: studio.DuplicateConfirmation})
			Expect(err).NotTo(HaveOccurred())
			for _, list := range [][]agents.SendTarget{
				to(team.ID, "G2"), to(team.ID, "nope"), to(team.ID, "General"), to("unknown", "G1"), to(sb.ID, "G1"), to(team.ID, ""),
				append(to(team.ID, "G1"), to(team.ID, "G1")...),
			} {
				_, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Reporter", Model: "m", SendTo: list})
				Expect(err).To(MatchError(agents.ErrInvalid), "%+v", list)
			}
			_, err = r.svc.SaveAgent(ctx, bob, agents.Agent{Name: "Theirs", Model: "m", SendTo: to(team.ID, "G1")})
			Expect(err).To(MatchError(agents.ErrInvalid))
			Expect(save(to(team.ID, "G1")).SendTo).To(Equal(to(team.ID, "G1")))
		})

		It("keeps the list on a write without it, clears it with an empty one, and keeps a stale entry", func() {
			a := save(to(team.ID, "G1"))
			a.SendTo = nil
			a, err := r.svc.SaveAgent(ctx, alice, a)
			Expect(err).NotTo(HaveOccurred())
			Expect(a.SendTo).To(Equal(to(team.ID, "G1")))
			Expect(r.conns.DeleteConnector(ctx, alice, team.ID)).To(Succeed())
			a.SendTo = append(to(team.ID, "G1"), to(open.ID, "S1")...)
			a, err = r.svc.SaveAgent(ctx, alice, a)
			Expect(err).NotTo(HaveOccurred())
			Expect(a.SendTo).To(HaveLen(2))
			a.SendTo = []agents.SendTarget{}
			a, err = r.svc.SaveAgent(ctx, alice, a)
			Expect(err).NotTo(HaveOccurred())
			Expect(a.SendTo).To(BeEmpty())
		})
	})

	Describe("in a chat", func() {
		It("changes nothing for an agent without a list", func() {
			a := save(nil)
			chat := chatOf(alice, a.ID)
			res := turn(alice, chat, send(open.ID, "S1"), send(team.ID, "G1"))
			d := r.h.ToolDescription(chat, "send_message")
			Expect(d).To(ContainSubstring(open.ID))
			Expect(d).NotTo(ContainSubstring(team.ID), "the bot's agent may not post there")
			Expect(res[0].Err).NotTo(HaveOccurred())
			Expect(res[1].Err).To(HaveOccurred())
		})

		It("sends only to the listed destinations, without the grant of the bot's agent", func() {
			a := save(to(team.ID, "G1"))
			chat := chatOf(alice, a.ID)
			res := turn(alice, chat, send(team.ID, "G1"), send(team.ID, "News"), send(open.ID, "S1"),
				studiotest.ToolStep{Tool: "send_message", Args: `{"connection":"` + team.ID + `","text":"no channel"}`})
			d := r.h.ToolDescription(chat, "send_message")
			Expect(d).To(ContainSubstring(team.ID))
			Expect(d).NotTo(ContainSubstring("News"))
			Expect(d).NotTo(ContainSubstring(open.ID))
			Expect(res).To(HaveLen(4))
			Expect(res[0].Err).NotTo(HaveOccurred())
			Expect(res[1].Err).To(HaveOccurred())
			Expect(res[2].Err).To(MatchError(ContainSubstring("may send only to")))
			Expect(res[3].Err).NotTo(HaveOccurred(), "the one listed channel is taken")
			Eventually(posted("G1")).Should(HaveLen(2))
			Consistently(posted("G3"), 100*time.Millisecond).Should(BeEmpty())
			Expect(posted("S1")()).To(BeEmpty())
		})

		It("sends nowhere when no entry of the list is usable", func() {
			a := save(to(team.ID, "G1"))
			b, err := r.store.GetBinding(ctx, team.ID)
			Expect(err).NotTo(HaveOccurred())
			b.Channels = []connectors.Channel{{ID: "G1", Label: "General"}, news}
			Expect(r.store.PutBinding(ctx, b)).To(Succeed())
			chat := chatOf(alice, a.ID)
			turn(alice, chat)
			Expect(r.h.ToolNames(chat)).NotTo(ContainElement("send_message"))
		})

		It("keeps every other check: the connection's own permission", func() {
			a := save(to(team.ID, "G1"))
			b, err := r.store.GetBinding(ctx, team.ID)
			Expect(err).NotTo(HaveOccurred())
			b.Caps = []string{contract.CapMemoryWrite}
			Expect(r.store.PutBinding(ctx, b)).To(Succeed())
			chat := chatOf(alice, a.ID)
			turn(alice, chat)
			Expect(r.h.ToolNames(chat)).NotTo(ContainElement("send_message"))
		})

		It("keeps every other check: talk-back off on the server", func() {
			a := save(to(team.ID, "G1"))
			r.conns.AddCapabilitySwitch(studio.TalkbackSwitch("off"))
			chat := chatOf(alice, a.ID)
			turn(alice, chat)
			Expect(r.h.ToolNames(chat)).NotTo(ContainElement("send_message"))
		})

		It("never gives the owner's connections to another user of a shared agent", func() {
			a := save(to(team.ID, "G1"))
			_, err := r.sh.agents.SetShareRef(ctx, alice, a.ID, "ref-1")
			Expect(err).NotTo(HaveOccurred())
			agB, err := r.svc.SaveAgent(ctx, bob, agents.Agent{Name: "Other", Model: "m"})
			Expect(err).NotTo(HaveOccurred())
			ob, err := r.conns.CreateConnector(ctx, bob, studio.ConnectorInput{Kind: "chatty", Name: "Bob's", Token: "secret-token-4", AgentID: agB.ID, Enabled: true,
				Allow: []string{"11"}, Channels: []connectors.Channel{{ID: "B1", Label: "Bob room", Approved: true}}, ConfirmDuplicate: studio.DuplicateConfirmation, Reply: connectors.ReplyOff})
			Expect(err).NotTo(HaveOccurred())
			r.trust(ob.ID)
			chat := chatOf(bob, a.ID)
			turn(bob, chat)
			Expect(r.h.ToolNames(chat)).NotTo(ContainElement("send_message"))
			needs, err := r.svc.AgentNeeds(ctx, bob, a.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(needs).To(ContainElement(studio.AgentNeed{Kind: "destinations", State: studio.ReferenceUnavailable}))
		})
	})

	Describe("in a run of a trigger", func() {
		run := func(a agents.Agent, acts ...string) string {
			tr := r.schedule(studio.TriggerInput{Prompt: "CHECK the service", AgentID: a.ID, Acts: acts})
			r.due()
			end := r.waitEnded(tr.ID)
			ExpectWithOffset(1, end.ChatID).NotTo(BeEmpty(), "run = %+v", end)
			return end.ChatID
		}

		It("sends to the listed destination only", func() {
			a := save(to(team.ID, "G1"), "act.send")
			do(send(team.ID, "G1"), send(open.ID, "S1"))
			chat := run(a, "act.send")
			Expect(r.h.ToolDescription(chat, "send_message")).NotTo(ContainSubstring(open.ID))
			res := r.h.ResultsFor("send_message")
			Expect(res).To(HaveLen(2))
			Expect(res[0].Err).NotTo(HaveOccurred())
			Expect(res[1].Err).To(HaveOccurred())
			Eventually(posted("G1")).Should(HaveLen(1))
			Expect(posted("S1")()).To(BeEmpty())
		})

		It("does not get act.send from the list", func() {
			a := save(to(team.ID, "G1"))
			Expect(a.Builtins).To(BeEmpty())
			chat := run(a, "act.send")
			Expect(r.h.ToolNames(chat)).NotTo(ContainElement("send_message"))
		})

		It("has no send_message without act.send on the trigger", func() {
			a := save(to(team.ID, "G1"), "act.send")
			chat := run(a)
			Expect(r.h.ToolNames(chat)).NotTo(ContainElement("send_message"))
		})

		It("gives a sub-agent no send_message", func() {
			a := save(to(team.ID, "G1"), "act.send")
			do(studiotest.ToolStep{Tool: "spawn_agent", Args: `{"task":"look at the logs","wait":true}`})
			chat := run(a, "act.send")
			kids := childrenOf(r.svc, alice, chat)
			Expect(kids).To(HaveLen(1))
			Expect(kids[0].Kind).To(Equal(session.KindSubAgent))
			Expect(r.h.ToolNames(kids[0].ID)).NotTo(ContainElement("send_message"))
		})
	})

	Describe("in an agent step of a workflow", func() {
		It("sends to the listed destination only", func() {
			st, err := wfstore.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			r.svc.SetWorkflows(w)
			DeferCleanup(w.Close)
			a := save(to(team.ID, "G1"), "act.send")
			do(send(team.ID, "G1"), send(open.ID, "S1"))
			wf, ps, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Report", KeepDetails: 24 * time.Hour, Acts: []string{"act.send"},
				Steps: []workflows.Step{{ID: "a", Kind: "agent", ConfigVersion: 1, Config: json.RawMessage(`{"agent":"` + a.ID + `","instructions":"CHECK the service","send":true}`)}},
			}, 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(ps).To(BeEmpty())
			run, err := w.RunWorkflow(ctx, alice, wf.ID, map[string]any{})
			Expect(err).NotTo(HaveOccurred())
			until("the workflow run to end", func() bool {
				Expect(w.Engine().Pass(ctx)).To(Succeed())
				w.Engine().Drain()
				got, _, err := w.WorkflowRun(ctx, alice, run.ID)
				Expect(err).NotTo(HaveOccurred())
				return got.Status.Finished()
			})
			res := r.h.ResultsFor("send_message")
			Expect(res).To(HaveLen(2))
			Expect(res[0].Err).NotTo(HaveOccurred())
			Expect(res[1].Err).To(HaveOccurred())
			Eventually(posted("G1")).Should(HaveLen(1))
			Expect(posted("S1")()).To(BeEmpty())
		})
	})

	Describe("as the report of a loop", func() {
		It("refuses a destination that is not listed", func() {
			ls, err := loops.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			h, err := studio.NewLoops(r.svc, studio.LoopOptions{Store: ls, Clock: r.sh.clock.Now, Tick: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			r.svc.SetLoops(h)
			DeferCleanup(h.Close)
			a := save(to(team.ID, "G1"))
			chat := chatOf(alice, a.ID)
			do(studiotest.ToolStep{Tool: "start_loop", Args: `{"prompt":"watch","interval":"1h","report":{"connection":"` + open.ID + `","channel":"S1","mode":"on_done"}}`})
			sent(r.svc, alice, chat, "call")
			idle(r.svc, alice, chat)
			res := r.h.ResultsFor("start_loop")
			Expect(res).To(HaveLen(1))
			Expect(res[0].Err).To(MatchError(ContainSubstring("may send only to")))
		})

		It("does not get around the switch of an automation, nor let a job or a sub-agent send", func() {
			ls, err := loops.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			h, err := studio.NewLoops(r.svc, studio.LoopOptions{Store: ls, Clock: r.sh.clock.Now, Tick: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			r.svc.SetLoops(h)
			DeferCleanup(h.Close)
			a := save(to(team.ID, "G1"), "act.send")
			report := studiotest.ToolStep{Tool: "start_loop", Args: `{"prompt":"watch","interval":"1h","report":{"connection":"` + team.ID + `","channel":"G1","mode":"on_done"}}`}
			do(report)
			tr := r.schedule(studio.TriggerInput{Prompt: "CHECK the service", AgentID: a.ID})
			r.due()
			chat := r.waitEnded(tr.ID).ChatID
			res := r.h.ResultsFor("start_loop")
			Expect(res).To(HaveLen(1))
			Expect(res[0].Err).To(MatchError(ContainSubstring("may not send")))

			trigger, err := r.sh.chats.GetChat(ctx, alice, chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(r.svc.ReportBlockedForTest(ctx, trigger)).To(BeTrue(), "no act.send")
			mine := chatOf(alice, a.ID)
			own, err := r.sh.chats.GetChat(ctx, alice, mine)
			Expect(err).NotTo(HaveOccurred())
			Expect(r.svc.ReportBlockedForTest(ctx, own)).To(BeFalse())
			job := session.ChatRecord{ID: "job", Principal: alice, AgentID: a.ID, Origin: session.OriginJob}
			Expect(r.svc.ReportBlockedForTest(ctx, job)).To(BeTrue())
			for _, agentID := range []string{"", a.ID, save(nil).ID} {
				kid := session.ChatRecord{ID: "kid", Principal: alice, Kind: session.KindSubAgent, ParentID: mine, AgentID: agentID}
				Expect(r.svc.ReportBlockedForTest(ctx, kid)).To(BeTrue(), "sub-agent running as %q", agentID)
			}
		})
	})
})
