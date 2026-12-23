// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// fakeRunner stands in for the host's unattended runs of saved agents.
type fakeRunner struct {
	mu       sync.Mutex
	starts   []AgentRunStart
	owners   []string
	states   map[string]fakeState
	startErr error
	goingErr error
	nameErr  error
	// hold, when set, keeps the next count waiting after it counted: the
	// count is sent on entered and returned when release closes.
	hold *countHold
	// toolsStuck, when set, keeps Tools waiting whatever its context says,
	// as a connect to an MCP server does.
	toolsStuck chan struct{}
	toolsReads int
	// waitPlace, when set, makes a run that takes a wait start in line at that place.
	waitPlace int
}

type countHold struct {
	entered chan struct{}
	release chan struct{}
}

// fakeState is a run; failing makes a read of it fail while it runs.
type fakeState struct {
	AgentRunState
	failing bool
}

func (r *fakeRunner) Start(_ context.Context, owner string, in AgentRunStart) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.startErr != nil {
		return "", r.startErr
	}
	r.starts = append(r.starts, in)
	r.owners = append(r.owners, owner)
	id := fmt.Sprintf("run-%d", len(r.starts))
	st := AgentRunState{AgentID: in.AgentID, Running: true}
	if in.Wait && r.waitPlace > 0 {
		st.Waiting, st.Place = true, r.waitPlace
	}
	r.states[id+"|"+in.Delegation] = fakeState{AgentRunState: st}
	return id, nil
}

func (r *fakeRunner) State(_ context.Context, owner, delegation, run string) (AgentRunState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.states[run+"|"+delegation]
	if !ok {
		return AgentRunState{}, ErrRunNotFound
	}
	if st.failing {
		return AgentRunState{}, errors.New("the record cannot be read now")
	}
	return st.AgentRunState, nil
}

func (r *fakeRunner) Going(_ context.Context, _, delegation string) (int, error) {
	r.mu.Lock()
	if r.goingErr != nil {
		r.mu.Unlock()
		return 0, r.goingErr
	}
	n := 0
	for k, st := range r.states {
		if strings.HasSuffix(k, "|"+delegation) && (st.Running || st.failing) {
			n++
		}
	}
	hold := r.hold
	r.hold = nil
	r.mu.Unlock()
	if hold != nil {
		close(hold.entered)
		<-hold.release
	}
	return n, nil
}

func (r *fakeRunner) AgentName(_ context.Context, owner, agentID string) (string, bool, error) {
	r.mu.Lock()
	err := r.nameErr
	r.mu.Unlock()
	if err != nil {
		return "", false, err
	}
	switch agentID {
	case "ag1":
		return "Researcher", true, nil
	case "ag2":
		return "Writer", true, nil
	}
	return "", false, nil
}

func (r *fakeRunner) Tools(_ context.Context, _, _, agentID string) ([]contract.DelegationTool, error) {
	r.mu.Lock()
	r.toolsReads++
	stuck := r.toolsStuck
	r.mu.Unlock()
	if stuck != nil {
		<-stuck
	}
	switch agentID {
	case "ag1":
		return []contract.DelegationTool{{Name: "search", Source: contract.ToolSourceMCP, Server: "crm"}, {Name: "web_search", Source: contract.ToolSourceHost}}, nil
	case "ag2":
		return nil, nil
	}
	return nil, errors.New("the tools cannot be read")
}

func (r *fakeRunner) end(run, delegation string, st AgentRunState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states[run+"|"+delegation] = fakeState{AgentRunState: st}
}

func (r *fakeRunner) fail(run, delegation string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states[run+"|"+delegation] = fakeState{AgentRunState: AgentRunState{Running: true}, failing: true}
}

var _ = Describe("agent.run and agent.result", func() {
	var (
		f  *delegatedFixture
		fr *fakeRunner
	)
	BeforeEach(func() {
		f = newDelegatedFixture()
		fr = &fakeRunner{states: map[string]fakeState{}}
		f.host.Agents = fr
	})
	withAgent := func(user, addon, binding, agent string) string {
		id := f.delegate(user, addon, binding, "")
		_, err := f.store.SetAgent(context.Background(), user, addon, agent, delegations.AgentChoice{Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "h"}}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		return id
	}
	result := func(out contract.HostResponse) contract.AgentRunResult {
		var r contract.AgentRunResult
		ExpectWithOffset(1, json.Unmarshal(out.Result, &r)).To(Succeed())
		return r
	}

	Describe("with several delegated agents", func() {
		var id string
		BeforeEach(func() {
			id = f.delegate("ann", "notes", "", "")
			_, err := f.store.SetAgents(context.Background(), "ann", "notes",
				[]delegations.DelegatedAgent{{Agent: "ag1"}, {Agent: "ag2"}, {Agent: "deleted"}}, time.Now())
			Expect(err).NotTo(HaveOccurred())
		})
		start := func(op string, args map[string]any) (int, contract.HostResponse) {
			args["delegation"], args["input"] = id, "x"
			return f.call("notes", op, contract.AgentRunOp, args)
		}

		It("lists them by ID and name, and nothing else", func() {
			f.live("notes", "g", "ann")
			code, out := f.call("notes", "g", contract.DelegationGetOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			var view map[string]json.RawMessage
			Expect(json.Unmarshal(out.Result, &view)).To(Succeed())
			Expect(string(view["agents"])).To(MatchJSON(`[{"id":"ag1","name":"Researcher","tools":null},{"id":"ag2","name":"Writer","tools":null}]`))
			Expect(string(view["agent"])).To(MatchJSON(`{"name":"Researcher","tools":0}`))
		})

		It("lists the tools of each only after the person agreed, as names and sources", func() {
			get := func(op string) []map[string]json.RawMessage {
				f.live("notes", op, "ann")
				code, out := f.call("notes", op, contract.DelegationGetOp, map[string]any{})
				Expect(code).To(Equal(http.StatusOK), "%+v", out)
				var view struct {
					Agents []map[string]json.RawMessage `json:"agents"`
				}
				Expect(json.Unmarshal(out.Result, &view)).To(Succeed())
				return view.Agents
			}
			for _, a := range get("before") {
				Expect(string(a["tools"])).To(Equal("null"), "a choice saved before says nothing")
			}
			_, err := f.store.SetAgents(context.Background(), "ann", "notes",
				[]delegations.DelegatedAgent{{Agent: "ag1"}, {Agent: "ag2"}}, time.Now(), delegations.ShowToolNames())
			Expect(err).NotTo(HaveOccurred())
			agents := get("after")
			Expect(string(agents[0]["tools"])).To(MatchJSON(`[{"name":"search","source":"mcp","server":"crm"},{"name":"web_search","source":"host"}]`))
			Expect(string(agents[1]["tools"])).To(MatchJSON(`[]`), "no tool is not the same as unknown")
			Expect(agents[0]).To(HaveLen(3), "id, name and tools only")
		})

		It("counts the tools a run has for an agent that follows its tools, not the stored list", func() {
			was := f.host.Addon
			f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
				return AddonFacts{Name: "Notes", RunTools: true}, true, nil
			}
			DeferCleanup(func() { f.host.Addon = was })
			_, err := f.store.SetAgents(context.Background(), "ann", "notes",
				[]delegations.DelegatedAgent{{Agent: "ag1", Mode: delegations.ModeInherit}}, time.Now(), delegations.ShowToolNames())
			Expect(err).NotTo(HaveOccurred())
			f.live("notes", "counted", "ann")
			code, out := f.call("notes", "counted", contract.DelegationGetOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			var v contract.DelegationView
			Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
			Expect(v.Agent.Tools).To(Equal(2))
		})

		It("runs the one that is named, and names it in the result", func() {
			code, out := start("a", map[string]any{"agentId": "ag2"})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			Expect(result(out).Agent).To(Equal("Writer"))
			Expect(fr.starts).To(HaveLen(1))
			Expect(fr.starts[0].AgentID).To(Equal("ag2"))
			code, out = f.call("notes", "r", contract.AgentResultOp, map[string]any{"delegation": id, "run": "run-1"})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			Expect(result(out).Agent).To(Equal("Writer"))
		})

		It("asks for a name when none is given, and starts nothing", func() {
			code, out := start("a", map[string]any{})
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			Expect(out.Error.Message).To(ContainSubstring("several agents"))
			Expect(out.Error.Message).To(ContainSubstring("agentId"))
			Expect(fr.starts).To(BeEmpty())
		})

		It("refuses every other ID with the same words, and starts nothing", func() {
			_, bobs := f.store.SetAgent(context.Background(), "bob", "notes", "ag-of-bob", delegations.AgentChoice{}, time.Now())
			Expect(bobs).NotTo(HaveOccurred())
			var messages []string
			for i, other := range []string{"ag-of-bob", "nothing", "ag3"} {
				code, out := start(fmt.Sprintf("a%d", i), map[string]any{"agentId": other})
				refusedWith(code, out, http.StatusForbidden, contract.HostScope)
				messages = append(messages, out.Error.Message)
			}
			Expect(messages).To(HaveEach(messages[0]))
			Expect(fr.starts).To(BeEmpty())
		})

		It("shares the limits across the agents", func() {
			f.host.RunLimits = func() (int, int) { return 10, 1 }
			code, _ := start("a", map[string]any{"agentId": "ag1"})
			Expect(code).To(Equal(http.StatusOK))
			code, out := start("b", map[string]any{"agentId": "ag2"})
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		})

		It("needs no name once only one of them still exists", func() {
			_, err := f.store.SetAgents(context.Background(), "ann", "notes",
				[]delegations.DelegatedAgent{{Agent: "deleted"}, {Agent: "ag2"}}, time.Now())
			Expect(err).NotTo(HaveOccurred())
			code, out := start("a", map[string]any{})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			Expect(fr.starts[0].AgentID).To(Equal("ag2"))
		})

		It("does not take an agent ID that is not an ID", func() {
			code, out := start("a", map[string]any{"agentId": "../ag1"})
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
		})
	})

	It("answers in time, with one reading at a time, when the tools do not come", func() {
		wait, grace := toolsWait, toolsGrace
		toolsWait, toolsGrace = 50*time.Millisecond, 50*time.Millisecond
		stuck := make(chan struct{})
		fr.toolsStuck = stuck
		DeferCleanup(func() {
			close(stuck)
			toolsWait, toolsGrace = wait, grace
		})
		f.delegate("ann", "notes", "", "")
		_, err := f.store.SetAgents(context.Background(), "ann", "notes",
			[]delegations.DelegatedAgent{{Agent: "ag1"}}, time.Now(), delegations.ShowToolNames())
		Expect(err).NotTo(HaveOccurred())
		for _, op := range []string{"a", "b", "c"} {
			f.live("notes", op, "ann")
			code, out := f.call("notes", op, contract.DelegationGetOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			var v contract.DelegationView
			Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
			Expect(v.Agents).To(HaveLen(1))
			Expect(v.Agents[0].ToolsKnown()).To(BeFalse())
		}
		fr.mu.Lock()
		defer fr.mu.Unlock()
		Expect(fr.toolsReads).To(Equal(1))
	})

	It("names no tool of a person who may no longer run agents", func() {
		f.delegate("ann", "notes", "", "")
		_, err := f.store.SetAgents(context.Background(), "ann", "notes",
			[]delegations.DelegatedAgent{{Agent: "ag1"}}, time.Now(), delegations.ShowToolNames())
		Expect(err).NotTo(HaveOccurred())
		f.denied["ann"] = true
		f.live("notes", "a", "ann")
		code, out := f.call("notes", "a", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var v contract.DelegationView
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		Expect(v.Agents).To(HaveLen(1))
		Expect(v.Agents[0].ToolsKnown()).To(BeFalse())
		fr.mu.Lock()
		defer fr.mu.Unlock()
		Expect(fr.toolsReads).To(BeZero())
	})

	It("always sends the list of agents, so that an add-on can tell this host from an older one", func() {
		get := func(op string) contract.DelegationView {
			f.live("notes", op, "ann")
			code, out := f.call("notes", op, contract.DelegationGetOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			var v contract.DelegationView
			Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
			return v
		}
		v := get("none")
		Expect(v.Delegation).To(BeEmpty())
		Expect(v.ListsAgents()).To(BeTrue())
		f.delegate("ann", "notes", "", "m")
		v = get("no-agent")
		Expect(v.Delegation).NotTo(BeEmpty())
		Expect(v.ListsAgents()).To(BeTrue())
		Expect(v.Agents).To(BeEmpty())
	})

	It("tells an add-on of level 28 that its run waits, and counts it against the hour only when it starts", func() {
		f.host.Addon = func(_ context.Context, addonID string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Notes", FeatureLevel: contract.AgentRunWaitFeatureLevel}, addonID == "notes", nil
		}
		DeferCleanup(func() { f.host.Addon = nil })
		f.host.RunLimits = func() (int, int) { return 1, 10 }
		DeferCleanup(func() { f.host.RunLimits = nil })
		id := withAgent("ann", "notes", "", "ag1")
		fr.waitPlace = 2 // the agent has no free place
		code, out := f.call("notes", "w1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(fr.starts[0].Wait).To(BeTrue())
		// The run waits at place 2.
		code, out = f.call("notes", "w1", contract.AgentResultOp, map[string]any{"delegation": id, "run": "run-1"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(result(out).Status).To(Equal(contract.AgentRunWaiting))
		Expect(result(out).Place).To(Equal(2))
		// A waiting run does not use the hourly limit: another may be asked for.
		code, _ = f.call("notes", "w2", contract.AgentRunOp, map[string]any{"delegation": id, "input": "y"})
		Expect(code).To(Equal(http.StatusOK))
	})

	It("does not tell an add-on without the level that runs wait", func() {
		id := withAgent("ann", "notes", "", "ag1")
		code, out := f.call("notes", "n1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(fr.starts[0].Wait).To(BeFalse())
	})

	It("lets a caller name the only delegated agent, or leave it out", func() {
		id := withAgent("ann", "notes", "", "ag1")
		for op, args := range map[string]map[string]any{"a": {}, "b": {"agentId": "ag1"}} {
			args["delegation"], args["input"] = id, "x"
			code, out := f.call("notes", op, contract.AgentRunOp, args)
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
		}
		code, out := f.call("notes", "c", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x", "agentId": "ag2"})
		refusedWith(code, out, http.StatusForbidden, contract.HostScope)
	})

	It("starts the delegated agent as the owner, with the input as data, and reads its reply", func() {
		id := withAgent("ann", "notes", "", "ag1")
		code, out := f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "summarize", "data": map[string]any{"n": 1}})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		r := result(out)
		Expect(r.Status).To(Equal(contract.AgentRunRunning))
		Expect(r.Agent).To(Equal("Researcher"))
		Expect(r.Delegation).To(Equal(id))
		Expect(fr.owners).To(Equal([]string{"ann"}))
		st := fr.starts[0]
		Expect([]string{st.Delegation, st.AddonID, st.AgentID, st.Input}).To(Equal([]string{id, "notes", "ag1", "summarize"}))
		Expect(string(fr.starts[0].Data)).To(MatchJSON(`{"n":1}`))

		fr.end(r.Run, id, AgentRunState{Status: contract.AgentRunDone, Reply: "two items"})
		code, out = f.call("notes", "bg2", contract.AgentResultOp, map[string]any{"delegation": id, "run": r.Run})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		done := result(out)
		Expect(done.Status).To(Equal(contract.AgentRunDone))
		Expect(done.Reply).To(Equal("two items"))
	})

	It("waits for the end when asked", func() {
		id := withAgent("ann", "notes", "", "ag1")
		go func() {
			defer GinkgoRecover()
			time.Sleep(300 * time.Millisecond)
			fr.end("run-1", id, AgentRunState{Status: contract.AgentRunDone, Reply: "ok"})
		}()
		code, out := f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x", "waitSeconds": 5})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(result(out).Status).To(Equal(contract.AgentRunDone))
	})

	It("refuses a run with no agent chosen, an agent that is gone, an owner without the feature, and another add-on's delegation", func() {
		none := f.delegate("ann", "notes", "", "m1")
		code, out := f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": none, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(ContainSubstring("no agent"))

		gone := withAgent("bob", "notes", "", "deleted-agent")
		code, out = f.call("notes", "bg2", contract.AgentRunOp, map[string]any{"delegation": gone, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(ContainSubstring("no longer exists"))

		denied := withAgent("cid", "notes", "", "ag1")
		f.denied["cid"] = true
		code, out = f.call("notes", "bg3", contract.AgentRunOp, map[string]any{"delegation": denied, "input": "x"})
		refusedWith(code, out, http.StatusForbidden, contract.HostScope)

		code, out = f.call("other", "bg4", contract.AgentRunOp, map[string]any{"delegation": none, "input": "x"})
		refusedWith(code, out, http.StatusForbidden, contract.HostScope)
		code, out = f.call("notes", "bg5", contract.AgentRunOp, map[string]any{"input": "x"})
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
		code, out = f.call("notes", "bg6", contract.AgentRunOp, map[string]any{"delegation": none})
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
		code, out = f.call("nogrant", "bg7", contract.AgentRunOp, map[string]any{"delegation": none, "input": "x"})
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(fr.starts).To(BeEmpty())
	})

	It("reads only the runs of the add-on's own delegation", func() {
		id := withAgent("ann", "notes", "", "ag1")
		_, out := f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		run := result(out).Run
		other := withAgent("ann", "other", "", "ag1")
		code, out := f.call("other", "bg2", contract.AgentResultOp, map[string]any{"delegation": other, "run": run})
		refusedWith(code, out, http.StatusForbidden, contract.HostScope)
		code, out = f.call("other", "bg3", contract.AgentResultOp, map[string]any{"delegation": id, "run": run})
		refusedWith(code, out, http.StatusForbidden, contract.HostScope)
		code, out = f.call("notes", "bg4", contract.AgentResultOp, map[string]any{"run": run})
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
	})

	It("limits the runs of a delegation at once and in an hour", func() {
		id := withAgent("ann", "notes", "", "ag1")
		for i := 0; i < AgentRunsAtOnce; i++ {
			code, out := f.call("notes", fmt.Sprintf("bg%d", i), contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
		}
		code, out := f.call("notes", "bgx", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(ContainSubstring("at once"))
		// A run that ends frees its place.
		fr.end("run-1", id, AgentRunState{Status: contract.AgentRunDone})
		code, out = f.call("notes", "bg-later", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)

		fr.mu.Lock()
		fr.states = map[string]fakeState{}
		fr.mu.Unlock()
		f.host.mu.Lock()
		for len(f.host.runs.started[id]) < AgentRunsPerHour {
			f.host.runs.started[id] = append(f.host.runs.started[id], time.Now())
		}
		f.host.mu.Unlock()
		code, out = f.call("notes", "bg-hour", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(ContainSubstring("an hour"))
	})

	It("applies the limits that the host gives at each start", func() {
		perHour, atOnce := 3, 1
		f.host.RunLimits = func() (int, int) { return perHour, atOnce }
		id := withAgent("ann", "notes", "", "ag1")
		start := func(op string) (int, contract.HostResponse) {
			return f.call("notes", op, contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		}
		code, _ := start("a")
		Expect(code).To(Equal(http.StatusOK))
		code, out := start("b")
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(Equal("at most 1 agent runs at once; wait for one to end"))
		atOnce = 10 // a raise applies to the next start
		for _, op := range []string{"c", "d"} {
			code, _ = start(op)
			Expect(code).To(Equal(http.StatusOK))
		}
		code, out = start("e")
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(Equal("at most 3 agent runs an hour"))
	})

	It("keeps the default limits when the host gives none", func() {
		f.host.RunLimits = func() (int, int) { return 0, -1 }
		perHour, atOnce := f.host.runLimits()
		Expect([]int{perHour, atOnce}).To(Equal([]int{120, 4}))
	})

	It("counts and admits the starts of one delegation one at a time", func() {
		id := withAgent("ann", "notes", "", "ag1")
		for i := 0; i < AgentRunsAtOnce-1; i++ {
			code, _ := f.call("notes", fmt.Sprintf("bg-first%d", i), contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
			Expect(code).To(Equal(http.StatusOK))
		}
		// One place is left. A start counts, and waits before it is admitted.
		hold := &countHold{entered: make(chan struct{}), release: make(chan struct{})}
		fr.mu.Lock()
		fr.hold = hold
		fr.mu.Unlock()
		codes := make(chan int, 2)
		go func() {
			defer GinkgoRecover()
			c, _ := f.call("notes", "bg-slow", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
			codes <- c
		}()
		Eventually(hold.entered).Should(BeClosed())
		// Another start of the same delegation meanwhile.
		go func() {
			defer GinkgoRecover()
			c, _ := f.call("notes", "bg-fast", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
			codes <- c
		}()
		Consistently(codes, 300*time.Millisecond).ShouldNot(Receive(), "the second start waits for the first")
		close(hold.release)
		var got []int
		for i := 0; i < 2; i++ {
			var c int
			Eventually(codes, 5*time.Second).Should(Receive(&c))
			got = append(got, c)
		}
		Expect(got).To(ConsistOf(http.StatusOK, http.StatusConflict))
		Expect(fr.starts).To(HaveLen(AgentRunsAtOnce))
	})

	It("gives the lock of a delegation's starts back when a start panics", func() {
		func() {
			defer func() { _ = recover() }()
			_, _ = f.host.startRun(context.Background(), "ann", "dlg_x", time.Now(), false, func() (string, error) { panic("start failed") })
		}()
		done := make(chan error, 1)
		go func() {
			_, err := f.host.startRun(context.Background(), "ann", "dlg_x", time.Now(), false, func() (string, error) { return "run-x", nil })
			done <- err
		}()
		Eventually(done, 2*time.Second).Should(Receive(BeNil()), "the next start of the delegation is not blocked")
	})

	It("keeps the place of a run whose state cannot be read, and of runs another process started", func() {
		id := withAgent("ann", "notes", "", "ag1")
		for i := 0; i < AgentRunsAtOnce; i++ {
			code, _ := f.call("notes", fmt.Sprintf("bg%d", i), contract.AgentRunOp, map[string]any{"delegation": id, "input": "x", "post": false})
			Expect(code).To(Equal(http.StatusOK))
		}
		// A run whose record cannot be read for a while has not ended.
		fr.fail("run-1", id)
		Consistently(func() int {
			code, _ := f.call("notes", "bg-"+strings.ReplaceAll(time.Now().Format("150405.000000"), ".", ""), contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
			return code
		}, 2500*time.Millisecond, 500*time.Millisecond).Should(Equal(http.StatusConflict))

		// The record is the count: a run this process never saw takes a
		// place too, as after a restart or on another process.
		other := withAgent("bob", "notes", "", "ag1")
		fr.mu.Lock()
		for i := 0; i < AgentRunsAtOnce; i++ {
			fr.states[fmt.Sprintf("elsewhere-%d|%s", i, other)] = fakeState{AgentRunState: AgentRunState{Running: true}}
		}
		fr.mu.Unlock()
		code, out := f.call("notes", "bg-other", contract.AgentRunOp, map[string]any{"delegation": other, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)

		// A count that fails refuses the start.
		fr.mu.Lock()
		fr.goingErr = errors.New("down")
		fr.mu.Unlock()
		third := withAgent("cid", "notes", "", "ag1")
		code, out = f.call("notes", "bg-down", contract.AgentRunOp, map[string]any{"delegation": third, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(fr.starts).To(HaveLen(AgentRunsAtOnce))
	})

	It("posts the reply to the delegated connection only when asked and only once it is done", func() {
		noBinding := withAgent("ann", "other", "", "ag1")
		code, out := f.call("other", "bg0", contract.AgentRunOp, map[string]any{"delegation": noBinding, "input": "x", "post": true})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)

		id := withAgent("ann", "notes", "b-ann", "ag1")
		code, out = f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x", "post": true})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		code, _ = f.call("notes", "bg2", contract.AgentRunOp, map[string]any{"delegation": id, "input": "y"})
		Expect(code).To(Equal(http.StatusOK))
		fr.end("run-1", id, AgentRunState{Status: contract.AgentRunDone, Reply: "the summary"})
		fr.end("run-2", id, AgentRunState{Status: contract.AgentRunDone, Reply: "not posted"})
		Eventually(func() int {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.posts)
		}, 5*time.Second, 50*time.Millisecond).Should(Equal(1))
		Consistently(func() int {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.posts)
		}, 1500*time.Millisecond, 100*time.Millisecond).Should(Equal(1))
		Expect(f.posts[0].Text).To(Equal("the summary"))
		Expect(f.posts[0].Binding.ID).To(Equal("b-ann"))
	})

	It("does not post the reply of a run whose delegation was taken back", func() {
		id := withAgent("ann", "notes", "b-ann", "ag1")
		code, _ := f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x", "post": true})
		Expect(code).To(Equal(http.StatusOK))
		Expect(f.store.Delete(context.Background(), "ann", "notes")).To(Succeed())
		fr.end("run-1", id, AgentRunState{Status: contract.AgentRunDone, Reply: "late"})
		Consistently(func() int {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.posts)
		}, 1500*time.Millisecond, 100*time.Millisecond).Should(BeZero())
	})

	It("tells an outage of the runner from a deleted agent, in agent.run and delegation.get", func() {
		fr.mu.Lock()
		fr.nameErr = Refuse("no frontend answered")
		fr.mu.Unlock()
		defer func() { fr.mu.Lock(); fr.nameErr = nil; fr.mu.Unlock() }()
		id := withAgent("ann", "notes", "", "ag1")
		code, out := f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(Equal("no frontend answered"), "not the words for a deleted agent")
		f.live("notes", "live-2", "ann")
		code, out = f.call("notes", "live-2", contract.DelegationGetOp, map[string]any{})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(Equal("no frontend answered"), "the agents are not hidden as if none existed")
	})

	It("refuses clearly where no agent runs, and names the agent in delegation.get", func() {
		f.host.AgentsOff = "this add-on owner runs no agents"
		id := withAgent("ann", "notes", "", "ag1")
		code, out := f.call("notes", "bg1", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(Equal("this add-on owner runs no agents"))
		f.host.AgentsOff = ""

		f.live("notes", "live-1", "ann")
		code, out = f.call("notes", "live-1", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var v contract.DelegationView
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		Expect(v.Agent).To(Equal(&contract.DelegationAgent{Name: "Researcher", Tools: 1}))
	})
})
