package agent_test

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/agent"
)

// flakyAgents fails to read the agent or its chat while the error is set.
type flakyAgents struct {
	*fakeAgents
	agentErr, stateErr error
}

func (f *flakyAgents) Agent(owner, id string) (node.AgentInfo, error) {
	if f.agentErr != nil {
		return node.AgentInfo{}, f.agentErr
	}
	return f.fakeAgents.Agent(owner, id)
}

func (f *flakyAgents) State(ctx context.Context, owner, chat string) (node.AgentState, error) {
	if f.stateErr != nil {
		return node.AgentState{}, f.stateErr
	}
	return f.fakeAgents.State(ctx, owner, chat)
}

var _ = Describe("Agent step on a failing host", func() {
	ctx := context.Background()
	timeout := node.Signal{Type: node.SignalTimeout}

	start := func() (*flakyAgents, *clock, node.Env, node.Config, node.Wait) {
		ag := &flakyAgents{fakeAgents: newAgents()}
		clk := &clock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}
		env := node.Env{Owner: "u1", Run: "r1", Step: "s1", Agents: ag, Clock: clk}
		c := load(`{"agent":"writer"}`)
		res, err := c.Run(ctx, env, nil)
		Expect(err).NotTo(HaveOccurred())
		return ag, clk, env, c, *res.Wait
	}

	DescribeTable("keeps waiting for the chat it started, and stops it at the limit",
		func(fail func(*flakyAgents)) {
			ag, clk, env, c, w := start()
			fail(ag)
			res, err := c.Resume(ctx, env, w, timeout)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Wait).NotTo(BeNil())
			Expect(ag.stopped).To(BeEmpty())

			clk.t = clk.t.Add(agent.DefaultLimit)
			_, err = c.Resume(ctx, env, *res.Wait, timeout)
			Expect(err).To(MatchError(node.ErrUnclear))
			Expect(err).NotTo(MatchError(node.ErrUnavailable))
			Expect(ag.stopped).To(Equal([]string{"chat-s1"}))
		},
		Entry("the agent cannot be read", func(f *flakyAgents) { f.agentErr = errors.New("busy") }),
		Entry("the chat cannot be read", func(f *flakyAgents) { f.stateErr = errors.New("busy") }),
	)

	It("keeps what give_result gave until the agent can be read", func() {
		ag, _, env, c, w := start()
		ag.agentErr = errors.New("busy")
		res, err := c.Resume(ctx, env, w, node.Signal{Type: node.SignalDone, Out: node.Values{"answer": "given"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Wait).NotTo(BeNil())
		ag.agentErr = nil
		res, err = c.Resume(ctx, env, *res.Wait, timeout)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Out).To(Equal(node.Values{"answer": "given"}))
	})
})
