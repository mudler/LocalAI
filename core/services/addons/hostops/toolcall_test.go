// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("tool.call", func() {
	var (
		f     *delegatedFixture
		fr    *fakeRunner
		mu    sync.Mutex
		calls []ToolCall
		owner []string
		fail  error
		out   ToolOutcome
		block chan struct{}
		id    string
	)
	ctx := context.Background()
	choose := func(user string, opts ...delegations.SetOption) {
		_, err := f.store.SetAgents(ctx, user, "notes", []delegations.DelegatedAgent{{Agent: "ag1",
			Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "h"}}}}, time.Now(), opts...)
		Expect(err).NotTo(HaveOccurred())
	}
	BeforeEach(func() {
		f = newDelegatedFixture()
		fr = &fakeRunner{states: map[string]fakeState{}}
		f.host.Agents = fr
		calls, owner, fail, block = nil, nil, nil, nil
		out = ToolOutcome{OK: true, Output: "three results"}
		f.host.CallTool = func(_ context.Context, who string, in ToolCall) (ToolOutcome, error) {
			mu.Lock()
			calls, owner = append(calls, in), append(owner, who)
			wait := block
			mu.Unlock()
			if wait != nil {
				<-wait
			}
			return out, fail
		}
		id = f.delegate("ann", "notes", "", "")
		choose("ann", delegations.AllowToolCalls())
	})
	call := func(addon string, args map[string]any) (int, contract.HostResponse) {
		return f.call(addon, "bg", contract.ToolCallOp, args)
	}
	args := func() map[string]any {
		return map[string]any{"delegation": id, "name": "web_search", "arguments": map[string]any{"q": "x"}}
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(calls) }

	It("runs the tool as the person of the delegation, with no request in progress", func() {
		code, res := call("notes", args())
		Expect(code).To(Equal(http.StatusOK), "%+v", res)
		var r contract.ToolCallResult
		Expect(json.Unmarshal(res.Result, &r)).To(Succeed())
		Expect(r).To(Equal(contract.ToolCallResult{Delegation: id, Name: "web_search", OK: true, Output: "three results"}))
		Expect(owner).To(Equal([]string{"ann"}))
		Expect(calls[0].AgentID).To(Equal("ag1"))
		Expect(calls[0].Delegation).To(Equal(id))
		Expect(calls[0].AddonID).To(Equal("notes"))
		Expect(string(calls[0].Arguments)).To(MatchJSON(`{"q":"x"}`))
	})

	It("answers in time when the tool does not, and keeps its place until it ends", func() {
		wait := toolCallWait
		toolCallWait = 50 * time.Millisecond
		stuck := make(chan struct{})
		DeferCleanup(func() { toolCallWait = wait })
		f.host.ToolLimits = func() (int, int) { return 100, 1 }
		mu.Lock()
		block = stuck
		mu.Unlock()

		code, res := call("notes", args())
		refusedWith(code, res, http.StatusConflict, contract.HostConflict)
		Expect(res.Error.Message).To(ContainSubstring("in time"))
		code, res = call("notes", args())
		refusedWith(code, res, http.StatusConflict, contract.HostConflict)
		Expect(res.Error.Message).To(ContainSubstring("at once"))
		Expect(count()).To(Equal(1), "a stuck tool is not started again")

		mu.Lock()
		block = nil
		mu.Unlock()
		close(stuck)
		Eventually(func() int { code, _ := call("notes", args()); return code }).Should(Equal(http.StatusOK))
	})

	It("survives a tool that panics, and frees its place", func() {
		f.host.ToolLimits = func() (int, int) { return 10, 1 }
		f.host.CallTool = func(context.Context, string, ToolCall) (ToolOutcome, error) { panic("boom") }
		for range 2 {
			code, res := call("notes", args())
			Expect(code).NotTo(Equal(http.StatusOK))
			Expect(res.Error).NotTo(BeNil())
			Expect(res.Error.Message).NotTo(ContainSubstring("at once"))
		}
	})

	It("is refused until the person allows direct calls, whatever they ticked for runs", func() {
		choose("ann", delegations.ShowToolNames())
		code, res := call("notes", args())
		refusedWith(code, res, http.StatusForbidden, contract.HostScope)
		Expect(count()).To(BeZero())
	})

	It("is refused for a delegation of another add-on, an unknown one and a revoked one, with the same words", func() {
		_, other := call("other", args())
		a := args()
		a["delegation"] = "dlg_aaaaaaaaaaaaaaaaaaaa"
		code, unknown := call("notes", a)
		refusedWith(code, unknown, http.StatusForbidden, contract.HostScope)
		Expect(f.store.Delete(ctx, "ann", "notes")).To(Succeed())
		code, gone := call("notes", args())
		refusedWith(code, gone, http.StatusForbidden, contract.HostScope)
		Expect(other.Error).To(Equal(unknown.Error))
		Expect(gone.Error).To(Equal(unknown.Error))
		Expect(count()).To(BeZero())
	})

	It("is refused for another person's delegation during a request", func() {
		f.live("notes", "r", "bob")
		code, res := f.call("notes", "r", contract.ToolCallOp, args())
		refusedWith(code, res, http.StatusForbidden, contract.HostScope)
		Expect(count()).To(BeZero())
	})

	It("is refused for an owner that lost the agents feature", func() {
		f.denied["ann"] = true
		code, res := call("notes", args())
		refusedWith(code, res, http.StatusForbidden, contract.HostScope)
		Expect(count()).To(BeZero())
	})

	It("is refused for an agent the person did not choose", func() {
		a := args()
		a["agentId"] = "ag2"
		code, res := call("notes", a)
		refusedWith(code, res, http.StatusForbidden, contract.HostScope)
		Expect(count()).To(BeZero())
	})

	It("is refused without the grant of the operation", func() {
		code, res := f.call("nogrant", "bg", contract.ToolCallOp, args())
		refusedWith(code, res, http.StatusForbidden, contract.HostUnknownOp)
	})

	It("refuses arguments that are no object or too large, and names of identity", func() {
		for _, bad := range []map[string]any{
			{"delegation": id},
			{"delegation": id, "name": "web_search", "arguments": []int{1}},
			{"delegation": id, "name": "web_search", "arguments": map[string]any{"q": strings.Repeat("x", contract.MaxToolArgumentsBytes)}},
			{"delegation": id, "name": "web_search", "userId": "bob"},
			{"delegation": id, "name": "web_search", "extra": true},
		} {
			code, res := call("notes", bad)
			refusedWith(code, res, http.StatusBadRequest, contract.HostBadRequest)
		}
		Expect(count()).To(BeZero())
	})

	It("says which of the host's refusals applies", func() {
		for _, c := range []struct {
			err    error
			status int
			code   string
			words  string
		}{
			{ErrToolNotAllowed, http.StatusForbidden, contract.HostScope, "not allowed"},
			{ErrToolWrites, http.StatusConflict, contract.HostConflict, "only read"},
			{ErrAgentGone, http.StatusConflict, contract.HostConflict, "no longer exists"},
		} {
			fail = c.err
			code, res := call("notes", args())
			refusedWith(code, res, c.status, c.code)
			Expect(res.Error.Message).To(ContainSubstring(c.words))
		}
		fail = errors.New("/var/lib/secret broke")
		code, res := call("notes", args())
		Expect(code).To(Equal(http.StatusServiceUnavailable))
		Expect(res.Error.Message).NotTo(ContainSubstring("secret"))
	})

	It("cuts a large result at a character boundary", func() {
		out = ToolOutcome{OK: true, Output: strings.Repeat("é", contract.MaxToolResultBytes)}
		code, res := call("notes", args())
		Expect(code).To(Equal(http.StatusOK), "%+v", res)
		var r contract.ToolCallResult
		Expect(json.Unmarshal(res.Result, &r)).To(Succeed())
		Expect(r.Truncated).To(BeTrue())
		Expect(len(r.Output)).To(BeNumerically("<=", contract.MaxToolResultBytes))
		Expect(utf8.ValidString(r.Output)).To(BeTrue())
	})

	It("limits the calls an hour, from the settings as they are now", func() {
		perHour := 2
		f.host.ToolLimits = func() (int, int) { return perHour, 4 }
		for range 2 {
			code, res := call("notes", args())
			Expect(code).To(Equal(http.StatusOK), "%+v", res)
		}
		code, res := call("notes", args())
		refusedWith(code, res, http.StatusConflict, contract.HostConflict)
		perHour = 3
		code, res = call("notes", args())
		Expect(code).To(Equal(http.StatusOK), "%+v", res)
	})

	It("limits the calls at once", func() {
		f.host.ToolLimits = func() (int, int) { return 100, 1 }
		wait := make(chan struct{})
		mu.Lock()
		block = wait
		mu.Unlock()
		done := make(chan int, 1)
		go func() {
			defer GinkgoRecover()
			code, _ := call("notes", args())
			done <- code
		}()
		Eventually(count).Should(Equal(1))
		code, res := f.call("notes", "bg2", contract.ToolCallOp, args())
		refusedWith(code, res, http.StatusConflict, contract.HostConflict)
		close(wait)
		Eventually(done).Should(Receive(Equal(http.StatusOK)))
		mu.Lock()
		block = nil
		mu.Unlock()
		code, res = call("notes", args())
		Expect(code).To(Equal(http.StatusOK), "%+v", res)
	})

	It("tells delegation.get whether the person allowed it", func() {
		get := func(op string) contract.DelegationView {
			f.live("notes", op, "ann")
			_, res := f.call("notes", op, contract.DelegationGetOp, map[string]any{})
			var v contract.DelegationView
			Expect(json.Unmarshal(res.Result, &v)).To(Succeed())
			return v
		}
		v := get("a")
		Expect(v.SupportsToolCalls()).To(BeTrue())
		Expect(*v.ToolCalls).To(BeTrue())
		choose("ann")
		Expect(*get("b").ToolCalls).To(BeFalse())
	})

	It("is refused on a process that runs no agents", func() {
		f.host.AgentsOff = "this add-on owner runs no agents"
		code, res := call("notes", args())
		refusedWith(code, res, http.StatusConflict, contract.HostConflict)
	})
})
