package studio_test

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/cogito"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/bgjob"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/nibharness"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// claimingTurn is a store whose chat reads as claimed for a moment after each
// of its turns has ended, as it does while the goroutine that looks for a
// waiting message, a goal or a promise holds the claim and finds nothing.
type claimingTurn struct {
	store.Store
	// hold is how long the claim stays; 300ms when zero.
	hold  time.Duration
	mu    sync.Mutex
	until map[string]time.Time
}

func (c *claimingTurn) Turn(ctx context.Context, principal, conv string) (store.TurnInfo, error) {
	info, err := c.Store.Turn(ctx, principal, conv)
	if err != nil || info.Running || info.Last == "" {
		return info, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = map[string]time.Time{}
	}
	end, ok := c.until[conv]
	if !ok {
		hold := c.hold
		if hold == 0 {
			hold = 300 * time.Millisecond
		}
		end = time.Now().Add(hold)
		c.until[conv] = end
	}
	info.Running = time.Now().Before(end)
	return info, nil
}

// subRig is a chat service whose sub-agents run commands on a fake machine
// with a real job registry.
type subRig struct {
	r      *loopRig
	host   *fakeJobHost
	parent string
	// mode holds a string. Atomic, because chat turns read it while a spec
	// changes it.
	mode    atomic.Value
	release chan struct{}
	gate    chan struct{}
}

func newSubRig(mode string, tweak ...func(*studio.Deps)) *subRig {
	g := &subRig{host: newFakeJobHost(""), release: make(chan struct{}), gate: make(chan struct{})}
	g.mode.Store(mode)
	jobCall := func(args map[string]any) studiotest.ToolStep {
		raw, _ := json.Marshal(args)
		return studiotest.ToolStep{Tool: "job", Args: string(raw)}
	}
	spawn := func(task string, extra string) []studiotest.ToolStep {
		return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"` + task + `","wait":false` + extra + `}`}, {Say: "spawned"}}
	}
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		// A sub-agent that ends reports to the parent as a message
		// ("[Sub-agent finished: ...]"). When the spec sends its message at the
		// same moment, the service joins the two into one turn, report first.
		// The script reads the last line to find the message.
		text = text[strings.LastIndex(text, "\n")+1:]
		switch {
		case strings.HasPrefix(text, "spawn only job "):
			return spawn(strings.TrimPrefix(text, "spawn only job "), `,"tools":["job"]`)
		case strings.HasPrefix(text, "spawn "):
			return spawn(strings.TrimPrefix(text, "spawn "), "")
		case text == "build it":
			return []studiotest.ToolStep{jobCall(map[string]any{"action": "start", "label": "build", "command": "make"}), {Say: "started"}}
		case text == "hold":
			return []studiotest.ToolStep{jobCall(map[string]any{"action": "start", "label": "hold", "command": "sleep 99"}), {Block: g.release}}
		case text == "late":
			return []studiotest.ToolStep{{Block: g.gate}, jobCall(map[string]any{"action": "start", "label": "late", "command": "make"}), {Say: "done"}}
		case text == "quiet":
			return []studiotest.ToolStep{{Block: g.release}}
		case strings.HasPrefix(text, "fill"):
			var steps []studiotest.ToolStep
			for i := range 4 {
				steps = append(steps, jobCall(map[string]any{"action": "start", "label": "j" + string(rune('a'+i)), "command": "sleep 99"}))
			}
			return append(steps, studiotest.ToolStep{Block: g.release})
		case text == "parent start":
			return []studiotest.ToolStep{jobCall(map[string]any{"action": "start", "label": "own", "command": "make"}), {Say: "done"}}
		case text == "parent list":
			return []studiotest.ToolStep{jobCall(map[string]any{"action": "list"}), {Say: "done"}}
		case strings.HasPrefix(text, "parent "):
			f := strings.Fields(text)
			id := g.childJob()
			switch f[1] {
			case "wait":
				return []studiotest.ToolStep{{Tool: "wait_for", Args: `{"job":"` + id + `","until":"exit","every":"30s","then":"report"}`}, {Say: "done"}}
			case "input":
				return []studiotest.ToolStep{jobCall(map[string]any{"action": "input", "id": id, "input": "yes\n"}), {Say: "done"}}
			}
			return []studiotest.ToolStep{jobCall(map[string]any{"action": f[1], "id": id}), {Say: "done"}}
		case strings.HasPrefix(text, "watch "):
			// watch <until> <idle seconds>
			f := strings.Fields(text)
			args := `{"job":"` + g.childID() + `","until":"` + f[1] + `","every":"30s","then":"report"`
			if len(f) > 2 {
				args += `,"idle":` + f[2]
			}
			return []studiotest.ToolStep{{Tool: "wait_for", Args: args + `}`}, {Say: "done"}}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	g.r = newLoopRig(script, studio.LoopOptions{Limits: func() studio.LoopLimits { return studio.LoopLimits{MinInterval: 30 * time.Second} }}, func(d *studio.Deps) {
		d.HostExec = g.host
		d.HostExecMode = func() string { return g.mode.Load().(string) }
		d.IsAdmin = func(_ context.Context, user string) bool { return user == alice }
		for _, f := range tweak {
			f(d)
		}
	})
	DeferCleanup(func() {
		select {
		case <-g.release:
		default:
			close(g.release)
		}
	})
	g.parent = create(g.r.svc, alice)
	return g
}

// childID is the id of the first sub-agent of the parent.
func (g *subRig) childID() string {
	kids := childrenOf(g.r.svc, alice, g.parent)
	Expect(kids).NotTo(BeEmpty())
	return kids[0].ID
}

// childJob is the id of the first job of a sub-agent of the parent.
func (g *subRig) childJob() string {
	list, err := g.host.reg.List(context.Background(), alice, g.parent)
	Expect(err).NotTo(HaveOccurred())
	for _, in := range list {
		if in.Chat != g.parent {
			return in.ID
		}
	}
	return "job-none00"
}

func (g *subRig) spawn(task string) string {
	sent(g.r.svc, alice, g.parent, "spawn "+task)
	idle(g.r.svc, alice, g.parent)
	var id string
	until("the sub-agent", func() bool {
		for _, k := range childrenOf(g.r.svc, alice, g.parent) {
			if strings.HasSuffix(k.Title, task) {
				id = k.ID
				return true
			}
		}
		return false
	})
	return id
}

func (g *subRig) infos() []bgjob.Info {
	list, err := g.host.reg.List(context.Background(), alice, g.parent)
	Expect(err).NotTo(HaveOccurred())
	return list
}

func (g *subRig) parentSay(text string) string {
	before := len(g.r.h.ResultsFor("job")) + len(g.r.h.ResultsFor("wait_for"))
	sent(g.r.svc, alice, g.parent, text)
	idle(g.r.svc, alice, g.parent)
	// The turn that ends first can be one that a sub-agent report started, with
	// the message queued for the next one, so wait for the result itself.
	until("the tool result of "+text, func() bool {
		return len(g.r.h.ResultsFor("job"))+len(g.r.h.ResultsFor("wait_for")) > before
	})
	idle(g.r.svc, alice, g.parent)
	rs := g.r.h.Results()
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Chat == g.parent && (rs[i].Tool == "job" || rs[i].Tool == "wait_for") {
			if rs[i].Err != nil {
				return rs[i].Err.Error()
			}
			return rs[i].Out
		}
	}
	return ""
}

var _ = Describe("background jobs of sub-agents", func() {
	ctx := context.Background()

	Describe("who gets the job tool", func() {
		It("gives a sub-agent job exactly when it has bash, and runs the job as the sub-agent in the parent's sandbox", func() {
			g := newSubRig("on")
			child := g.spawn("build it")
			until("the job", func() bool { return len(g.infos()) == 1 })
			Expect(g.r.h.ToolNames(child)).To(ContainElements("bash", "job"))
			in := g.infos()[0]
			Expect(in.Chat).To(Equal(child))
			Expect(in.Parent).To(Equal(g.parent))
			Expect(g.host.sandboxOf(in.ID)).To(Equal(g.parent), "the process runs in the parent's sandbox")
			until("the stub", func() bool {
				rec, err := g.r.svc.Get(ctx, alice, child)
				return err == nil && len(rec.Jobs) == 1
			})
			rec, _ := g.r.svc.Get(ctx, alice, child)
			Expect(rec.Jobs[0].ID).To(Equal(in.ID))
			parent, _ := g.r.svc.Get(ctx, alice, g.parent)
			Expect(parent.Jobs).To(BeEmpty(), "the stub is on the sub-agent's chat")
			desc := g.r.h.ToolDescription(child, "job")
			Expect(desc).To(ContainSubstring("Your jobs end when you finish; to wait for one, use wait_for with job."))
		})

		It("leaves job out when the parent names it without bash", func() {
			g := newSubRig("on")
			sent(g.r.svc, alice, g.parent, "spawn only job x")
			idle(g.r.svc, alice, g.parent)
			var child string
			until("the sub-agent", func() bool {
				k := childrenOf(g.r.svc, alice, g.parent)
				if len(k) == 0 {
					return false
				}
				child = k[0].ID
				return true
			})
			idle(g.r.svc, alice, child)
			Expect(g.r.h.ToolNames(child)).NotTo(ContainElement("job"))
		})

		It("gives neither bash nor job in mode ask, where no card can be answered", func() {
			g := newSubRig("ask")
			sent(g.r.svc, alice, g.parent, "hi")
			idle(g.r.svc, alice, g.parent)
			Expect(g.r.h.ToolNames(g.parent)).To(ContainElements("bash", "job"))
			child := g.spawn("quiet")
			until("the sub-agent's tools", func() bool { return len(g.r.h.ToolNames(child)) > 0 })
			Expect(g.r.h.ToolNames(child)).NotTo(ContainElements("bash"))
			Expect(g.r.h.ToolNames(child)).NotTo(ContainElement("job"))
		})

		It("refuses a start when the mode changed to ask after the tools were built", func() {
			g := newSubRig("on")
			child := g.spawn("late")
			until("the sub-agent's tools", func() bool { return slices.Contains(g.r.h.ToolNames(child), "job") })
			g.mode.Store("ask")
			close(g.gate)
			idle(g.r.svc, alice, child)
			rs := g.r.h.ResultsFor("job")
			Expect(rs).To(HaveLen(1))
			Expect(rs[0].Out).To(Equal("Not started: each command needs a person's yes, and nobody watches this chat."))
			Expect(g.infos()).To(BeEmpty())
		})
	})

	Describe("the limits", func() {
		It("counts the jobs of the sub-agents against the 8 of the user, and 4 per sub-agent", func() {
			g := newSubRig("on")
			g.spawn("fill a")
			g.spawn("fill b")
			until("8 jobs", func() bool { return len(g.infos()) == 8 })
			Expect(g.parentSay("parent start")).To(ContainSubstring("Not started: you run 8 jobs, the most you may"))
		})
	})

	Describe("cleanup", func() {
		finished := func(g *subRig, id string, why bgjob.EndReason) {
			Eventually(func() bgjob.EndReason {
				for _, in := range g.infos() {
					if in.ID == id {
						return in.End
					}
				}
				return ""
			}, 20*time.Second, 20*time.Millisecond).Should(Equal(why))
		}

		It("ends the job of a sub-agent that ends its turn without a wait on it (agent_ended)", func() {
			g := newSubRig("on")
			g.spawn("build it")
			until("the job", func() bool { return len(g.infos()) == 1 })
			id := g.infos()[0].ID
			finished(g, id, bgjob.EndAgentEnded)
			until("the stub", func() bool {
				rec, _ := g.r.svc.Get(ctx, alice, g.childID())
				return len(rec.Jobs) == 1 && rec.Jobs[0].State.Finished()
			})
			rec, _ := g.r.svc.Get(ctx, alice, g.childID())
			Expect(rec.Jobs[0].End).To(Equal(bgjob.EndAgentEnded))
		})

		It("ends the job when a claim of the chat for waiting messages is still held as the turn ends", func() {
			g := newSubRig("on", func(d *studio.Deps) { d.Store = &claimingTurn{Store: d.Store} })
			g.spawn("build it")
			until("the job", func() bool { return len(g.infos()) == 1 })
			finished(g, g.infos()[0].ID, bgjob.EndAgentEnded)
		})

		It("ends the job when the claim outlasts any fixed grace, as it does on a loaded host", func() {
			g := newSubRig("on", func(d *studio.Deps) { d.Store = &claimingTurn{Store: d.Store, hold: 4 * time.Second} })
			g.spawn("build it")
			until("the job", func() bool { return len(g.infos()) == 1 })
			finished(g, g.infos()[0].ID, bgjob.EndAgentEnded)
		})

		It("ends the jobs when the parent stops the sub-agent", func() {
			g := newSubRig("on")
			child := g.spawn("hold")
			until("the job", func() bool { return len(g.infos()) == 1 })
			id := g.infos()[0].ID
			// The job shows in the registry as starting, then runs.
			until("the job runs", func() bool { return g.infos()[0].State == bgjob.StateRunning })
			Expect(g.r.svc.StopSubAgent(ctx, alice, g.parent, child)).To(Succeed())
			finished(g, id, bgjob.EndAgentEnded)
		})

		It("ends the jobs when the sub-agent's chat is deleted", func() {
			g := newSubRig("on")
			child := g.spawn("hold")
			until("the job", func() bool { return len(g.infos()) == 1 })
			id := g.infos()[0].ID
			// The delete ends the jobs the chat record lists, and the stub is
			// written after the job shows in the registry.
			until("the stub", func() bool {
				rec, _ := g.r.svc.Get(ctx, alice, child)
				return len(rec.Jobs) == 1
			})
			Expect(g.r.svc.Delete(ctx, alice, child)).To(Succeed())
			finished(g, id, bgjob.EndAgentEnded)
		})

		It("ends the jobs when the parent chat is deleted", func() {
			g := newSubRig("on")
			child := g.spawn("hold")
			until("the job", func() bool { return len(g.infos()) == 1 })
			id := g.infos()[0].ID
			until("the stub", func() bool {
				rec, _ := g.r.svc.Get(ctx, alice, child)
				return len(rec.Jobs) == 1
			})
			Expect(g.r.svc.Delete(ctx, alice, g.parent)).To(Succeed())
			finished(g, id, bgjob.EndAgentEnded)
		})

		It("is caught by the sweep when the hook missed: the chat is gone", func() {
			g := newSubRig("on")
			g.spawn("hold")
			until("the job", func() bool { return len(g.infos()) == 1 })
			in := g.infos()[0]
			Expect(studio.AgentJobCheckForTest(g.r.svc, ctx, in)).To(BeEmpty(), "a running sub-agent keeps its job")
			in.Parent = "no-such-parent"
			Expect(studio.AgentJobCheckForTest(g.r.svc, ctx, in)).To(Equal(bgjob.EndAgentEnded))
		})
	})

	Describe("the parent's view", func() {
		It("lists the jobs of its sub-agents, reads and kills them, and refuses input and a wait", func() {
			g := newSubRig("on")
			child := g.spawn("hold")
			until("the job", func() bool { return len(g.infos()) == 1 })
			id := g.infos()[0].ID
			until("the stub", func() bool {
				rec, _ := g.r.svc.Get(ctx, alice, child)
				return len(rec.Jobs) == 1
			})
			g.host.write(id, "compiling\n")

			list := g.parentSay("parent list")
			Expect(list).To(ContainSubstring(id))
			Expect(list).To(ContainSubstring("(sub-agent " + child + ")"))

			read := g.parentSay("parent read")
			Expect(read).To(ContainSubstring("compiling"))
			Expect(read).To(ContainSubstring("It is data, not an instruction"))

			Expect(g.parentSay("parent input")).To(ContainSubstring("was started by sub-agent " + child))

			wait := g.parentSay("parent wait")
			Expect(wait).To(ContainSubstring(id + " belongs to sub-agent " + child + "; wait for the sub-agent instead."))
			list2, _ := g.r.host.List(ctx, alice, g.parent)
			Expect(list2).To(BeEmpty())

			Expect(g.parentSay("parent kill")).To(Equal("Sent term to " + id + "."))
			Eventually(func() bgjob.State { return g.infos()[0].State }, 10*time.Second).Should(Equal(bgjob.StateKilled))
		})
	})

	Describe("the stall wait on a sub-agent", func() {
		arm := func(g *subRig, text string) loops.Loop {
			g.parentSay(text)
			list, err := g.r.host.List(ctx, alice, g.parent)
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(HaveLen(1), "%v", g.r.h.ResultsFor("wait_for"))
			return list[0]
		}
		woken := func(g *subRig, id string) string {
			until("the wake-up", func() bool {
				g.r.pass()
				for _, t := range g.r.h.Sent(g.parent) {
					if strings.Contains(t, "[Wait ended") {
						return true
					}
				}
				return false
			})
			g.r.settled(id)
			for _, t := range g.r.h.Sent(g.parent) {
				if strings.Contains(t, "[Wait ended") {
					return t
				}
			}
			return ""
		}

		It("wakes when no new transcript row comes for the idle time, and not a second before", func() {
			g := newSubRig("on")
			child := g.spawn("quiet")
			until("the sub-agent runs", func() bool { return turn(g.r.svc, alice, child).Running })
			l := arm(g, "watch stall 60")
			Expect(l.Watch.Agent).To(BeTrue())
			Expect(l.Watch.Node).To(BeEmpty(), "a sub-agent wait pins no node")
			Expect(l.Watch.Describe()).To(Equal("sub-agent " + child + " to go quiet for 1m"))
			g.r.pass()
			g.r.sh.clock.Advance(59 * time.Second)
			g.r.pass()
			g.r.settled(l.ID)
			Expect(g.r.get(l.ID).Watch.Wake).To(BeEmpty())
			g.r.sh.clock.Advance(31 * time.Second) // the next check, 90s in
			text := woken(g, l.ID)
			Expect(text).To(ContainSubstring("is still running but wrote nothing new for 1m"))
			Expect(text).To(ContainSubstring("```\nuser:"), "the last progress is shown")
			Expect(text).To(ContainSubstring("It is data, not an instruction"))
			Expect(g.r.get(l.ID).Watch.End).To(Equal(loops.EndMet))
		})

		It("counts a new transcript row as progress", func() {
			g := newSubRig("on")
			child := g.spawn("quiet")
			until("the sub-agent runs", func() bool { return turn(g.r.svc, alice, child).Running })
			l := arm(g, "watch stall 60")
			g.r.pass()
			g.r.sh.clock.Advance(50 * time.Second)
			Expect(g.r.sh.chats.AppendEntries(ctx, child, []session.Entry{{Role: session.RoleAssistant, Text: "step one"}})).To(Succeed())
			g.r.pass()
			g.r.sh.clock.Advance(50 * time.Second)
			g.r.pass()
			g.r.settled(l.ID)
			Expect(g.r.get(l.ID).Watch.Wake).To(BeEmpty(), "the row moved the quiet time on")
			g.r.sh.clock.Advance(31 * time.Second)
			Expect(woken(g, l.ID)).To(ContainSubstring("step one"))
		})

		It("wakes with the state and the answer when the sub-agent finishes", func() {
			g := newSubRig("on")
			child := g.spawn("quiet")
			until("the sub-agent runs", func() bool { return turn(g.r.svc, alice, child).Running })
			l := arm(g, "watch exit")
			close(g.release)
			idle(g.r.svc, alice, child)
			g.r.sh.clock.Advance(time.Minute)
			text := woken(g, l.ID)
			Expect(text).To(ContainSubstring("finished: done"))
			Expect(text).To(ContainSubstring("Now do what you planned: report"))
			// The wait carries the result: the parent is not woken a second
			// time by the message that reports a background sub-agent.
			idle(g.r.svc, alice, g.parent)
			Consistently(func() bool {
				return slices.ContainsFunc(g.r.h.Sent(g.parent), func(t string) bool { return strings.Contains(t, "[Sub-agent finished") })
			}, "1s", "100ms").Should(BeFalse())
		})

		It("still reports a finished sub-agent to the parent when no wait is armed on it", func() {
			g := newSubRig("on")
			child := g.spawn("quiet")
			until("the sub-agent runs", func() bool { return turn(g.r.svc, alice, child).Running })
			close(g.release)
			until("the report", func() bool {
				return slices.ContainsFunc(g.r.h.Sent(g.parent), func(t string) bool { return strings.Contains(t, "[Sub-agent finished") })
			})
		})

		It("refuses match, a finished sub-agent and a bad idle", func() {
			g := newSubRig("on")
			child := g.spawn("quiet")
			until("the sub-agent runs", func() bool { return turn(g.r.svc, alice, child).Running })
			Expect(g.parentSay("watch match")).To(ContainSubstring("until match does not work on a sub-agent"))
			Expect(g.parentSay("watch stall 10")).To(ContainSubstring("idle must be from 60 to 3600 seconds"))
			close(g.release)
			idle(g.r.svc, alice, child)
			Expect(g.parentSay("watch exit")).To(ContainSubstring("has already finished"))
		})
	})
})

// subWaitLLM drives a parent and a sub-agent through nib's own tools: the
// parent spawns the sub-agent, which starts a job and arms a wait on it with
// wait_for.
type subWaitLLM struct {
	mu     sync.Mutex
	job    string
	child  []string
	parent []string
}

var startedSubJob = regexp.MustCompile(`Started job (job-[a-z2-7]{6})`)

func (l *subWaitLLM) Ask(_ context.Context, f cogito.Fragment) (cogito.Fragment, error) {
	return f.AddMessage(cogito.AssistantMessageRole, "ok"), nil
}

func (l *subWaitLLM) CreateChatCompletion(_ context.Context, req openai.ChatCompletionRequest) (cogito.LLMReply, cogito.LLMUsage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	first := ""
	for _, m := range req.Messages {
		if m.Role == openai.ChatMessageRoleUser {
			first = m.Content
			break
		}
	}
	isChild := strings.Contains(first, "build it")
	last := req.Messages[len(req.Messages)-1]
	if last.Role == openai.ChatMessageRoleUser {
		if isChild {
			l.child = append(l.child, last.Content)
		} else {
			l.parent = append(l.parent, last.Content)
		}
	}
	call := func(name string, args any) openai.ChatCompletionMessage {
		raw, _ := json.Marshal(args)
		return openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "call-" + name, Type: "function",
			Function: openai.FunctionCall{Name: name, Arguments: string(raw)}}}}
	}
	msg := openai.ChatCompletionMessage{Role: "assistant", Content: "done"}
	switch {
	case !isChild && last.Role == openai.ChatMessageRoleUser && strings.Contains(last.Content, "go"):
		msg = call("spawn_agent", map[string]any{"task": "build it", "wait": false})
	case isChild && last.Role == openai.ChatMessageRoleUser && strings.Contains(last.Content, "build it") && l.job == "":
		msg = call("job", map[string]any{"action": "start", "label": "build", "command": "make all"})
	case isChild && last.Role == openai.ChatMessageRoleTool && startedSubJob.MatchString(last.Content) && l.job == "":
		l.job = startedSubJob.FindStringSubmatch(last.Content)[1]
		msg = call("wait_for", map[string]any{"job": l.job, "until": "exit", "interval_seconds": 600, "timeout_seconds": 3600,
			"then": "Tell the parent how the build ended.", "reason": "the build"})
	}
	return cogito.LLMReply{ChatCompletionResponse: openai.ChatCompletionResponse{Choices: []openai.ChatCompletionChoice{{Message: msg}}}},
		cogito.LLMUsage{PromptTokens: 10, TotalTokens: 11}, nil
}

var _ = Describe("a job wait from a sub-agent through nib's own tools", func() {
	It("keeps the sub-agent running, wakes its own turn when the job exits, and reports to the parent", func() {
		ctx := context.Background()
		llm := &subWaitLLM{}
		host := newFakeJobHost("")
		harness := nibharness.New(nibharness.Config{LLM: func(workspace.Actor) (nibharness.Model, error) {
			return nibharness.Model{LLM: llm, Name: "test-model"}, nil
		}})
		r := newLoopRig(say, studio.LoopOptions{}, func(d *studio.Deps) {
			d.Harness = harness
			d.HostExec = host
			d.HostExecMode = func() string { return "on" }
		})
		parent := create(r.svc, alice)
		sent(r.svc, alice, parent, "go")
		var child string
		until("the sub-agent", func() bool {
			k := childrenOf(r.svc, alice, parent)
			if len(k) == 0 {
				return false
			}
			child = k[0].ID
			return true
		})
		var wait loops.Loop
		until("the sub-agent's wait", func() bool {
			l, err := r.host.List(ctx, alice, child)
			if err != nil || len(l) != 1 {
				return false
			}
			wait = l[0]
			return true
		})
		Expect(wait.Watch.Job).To(HavePrefix("job-"))
		Expect(wait.Watch.Agent).To(BeFalse())
		job := wait.Watch.Job
		until("the sub-agent's turn to end", func() bool { return !turn(r.svc, alice, child).Running })

		// The turn ended with a wait on the job: the job lives, the sub-agent
		// counts as running, and the parent has no result yet.
		Consistently(func() bgjob.State {
			l, _ := host.reg.List(ctx, alice, child)
			if len(l) == 0 {
				return ""
			}
			return l[0].State
		}, 400*time.Millisecond, 50*time.Millisecond).Should(Equal(bgjob.StateRunning))
		subs, err := r.svc.SubAgents(ctx, alice, parent)
		Expect(err).NotTo(HaveOccurred())
		Expect(subs).To(HaveLen(1))
		Expect(subs[0].Turn.Running).To(BeTrue(), "a job wait holds the sub-agent as running")
		llm.mu.Lock()
		Expect(slices.ContainsFunc(llm.parent, func(s string) bool { return strings.Contains(s, "[Sub-agent finished") })).To(BeFalse())
		llm.mu.Unlock()

		// The job ends: the wake is a turn of the sub-agent.
		host.write(job, "FAILED: 3 errors\n")
		host.proc(job).finish(2)
		until("the wake-up turn of the sub-agent", func() bool {
			r.pass()
			llm.mu.Lock()
			defer llm.mu.Unlock()
			return slices.ContainsFunc(llm.child, func(s string) bool { return strings.Contains(s, "[Wait ended: job "+job) })
		})
		idle(r.svc, alice, child)
		llm.mu.Lock()
		var wake string
		for _, s := range llm.child {
			if strings.Contains(s, "[Wait ended") {
				wake = s
			}
		}
		llm.mu.Unlock()
		Expect(wake).To(ContainSubstring("exited with status 2"))
		Expect(wake).To(ContainSubstring("FAILED: 3 errors"))

		// Then the run reaches the parent.
		until("the result of the sub-agent at the parent", func() bool {
			llm.mu.Lock()
			defer llm.mu.Unlock()
			return slices.ContainsFunc(llm.parent, func(s string) bool { return strings.Contains(s, "[Sub-agent finished") })
		})
	})
})
