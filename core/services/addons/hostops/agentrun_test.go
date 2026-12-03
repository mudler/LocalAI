// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
	states   map[string]AgentRunState
	startErr error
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
	r.states[id+"|"+in.Delegation] = AgentRunState{Running: true}
	return id, nil
}

func (r *fakeRunner) State(_ context.Context, owner, delegation, run string) (AgentRunState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.states[run+"|"+delegation]
	if !ok {
		return AgentRunState{}, ErrRunNotFound
	}
	return st, nil
}

func (r *fakeRunner) AgentName(_ context.Context, owner, agentID string) (string, bool) {
	if agentID == "ag1" {
		return "Researcher", true
	}
	return "", false
}

func (r *fakeRunner) end(run, delegation string, st AgentRunState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states[run+"|"+delegation] = st
}

var _ = Describe("agent.run and agent.result", func() {
	var (
		f  *delegatedFixture
		fr *fakeRunner
	)
	BeforeEach(func() {
		f = newDelegatedFixture()
		fr = &fakeRunner{states: map[string]AgentRunState{}}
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
		Eventually(func() int {
			code, _ := f.call("notes", "bg-later-"+time.Now().String(), contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
			return code
		}, 5*time.Second, 200*time.Millisecond).Should(Equal(http.StatusOK))

		f.host.mu.Lock()
		f.host.runs.running = map[string]map[string]string{}
		for len(f.host.runs.started[id]) < AgentRunsPerHour {
			f.host.runs.started[id] = append(f.host.runs.started[id], time.Now())
		}
		f.host.mu.Unlock()
		code, out = f.call("notes", "bg-hour", contract.AgentRunOp, map[string]any{"delegation": id, "input": "x"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(out.Error.Message).To(ContainSubstring("an hour"))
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
