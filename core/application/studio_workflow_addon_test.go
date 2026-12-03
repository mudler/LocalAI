package application

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// stepOwner is an add-on owner that answers every call with what a spec set.
type stepOwner struct {
	app     apps.App
	out     contract.Result
	err     error
	hold    bool
	receipt json.RawMessage
	acted   *contract.Request
	calls   *int
}

func (o stepOwner) Apps(context.Context, contract.Actor) (apps.List, error) {
	return apps.List{Apps: []apps.App{o.app}}, nil
}
func (o stepOwner) Dispatch(context.Context, contract.Actor, contract.Request) (contract.Result, error) {
	*o.calls++
	return o.out, o.err
}
func (o stepOwner) Act(_ context.Context, _ contract.Actor, r contract.Request) (contract.Result, error) {
	*o.acted = r
	return o.out, o.err
}
func (o stepOwner) Propose(context.Context, contract.Actor, contract.Request) (gateway.Proposal, error) {
	return gateway.Proposal{ID: "p1", AddonID: "notes", AwaitsPerson: o.hold, Digest: "d"}, o.err
}
func (o stepOwner) ConfirmProposal(context.Context, contract.Actor, string, string) (gateway.Proposal, error) {
	return gateway.Proposal{ID: "p1", State: gateway.ProposalApplied, Receipt: &contract.Receipt{Result: contract.Result{Payload: o.receipt}}}, nil
}
func (o stepOwner) CancelProposal(context.Context, contract.Actor, string) (gateway.Proposal, error) {
	return gateway.Proposal{}, nil
}

var _ = Describe("the add-on call of a workflow step", func() {
	obj := json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	newOwner := func() stepOwner {
		return stepOwner{calls: new(int), acted: &contract.Request{}, app: apps.App{ID: "notes", Generation: 1, Enabled: true, State: "running",
			Tools: []string{"get", "put", "run"}, ToolDefinitions: []contract.ToolDefinition{
				{Name: "get", Kind: contract.ToolKindRead, Description: "Read.", InputSchema: obj},
				{Name: "put", Kind: contract.ToolKindWrite, Description: "Write.", InputSchema: obj},
				{Name: "run", Kind: contract.ToolKindAction, Description: "Run.", InputSchema: obj},
			}}}
	}
	call := func(o stepOwner, tool string) (json.RawMessage, error) {
		b := &studioAddons{adapter: addontools.NewChatToolAdapter(o), mode: auth.AddonModeNamedUser}
		return callWorkflowAddon(context.Background(), b, nil, "alice", "notes", tool, json.RawMessage(`{}`), "wf:r:s:0")
	}

	It("gives only the result of the tool", func() {
		o := newOwner()
		o.out = contract.Result{Payload: json.RawMessage(`{"n":1}`)}
		raw, err := call(o, "get")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(MatchJSON(`{"n":1}`))
	})

	It("gives the whole receipt of an applied change", func() {
		o := newOwner()
		long := `{"text":"` + strings.Repeat("x", 2000) + `"}`
		o.receipt = json.RawMessage(long)
		raw, err := call(o, "put")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(MatchJSON(long))
	})

	It("runs an action tool", func() {
		o := newOwner()
		o.out = contract.Result{Payload: json.RawMessage(`{"ok":true}`)}
		raw, err := call(o, "run")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(MatchJSON(`{"ok":true}`))
		Expect(o.acted.ResourceID).NotTo(BeEmpty())
	})

	It("fails a change that is held for a person, and does not retry it", func() {
		o := newOwner()
		o.hold = true
		_, err := call(o, "put")
		Expect(err).To(MatchError(ContainSubstring("Nothing has been changed")))
		Expect(err).NotTo(MatchError(node.ErrUnavailable))
		Expect(err).NotTo(MatchError(node.ErrUnclear))
	})

	DescribeTable("classes a failed call",
		func(cause error, want error) {
			o := newOwner()
			o.err = cause
			_, err := call(o, "get")
			Expect(err).To(HaveOccurred())
			for _, class := range []error{node.ErrUnavailable, node.ErrUnclear} {
				if class == want {
					Expect(err).To(MatchError(class))
				} else {
					Expect(err).NotTo(MatchError(class))
				}
			}
		},
		Entry("not running", gateway.ErrNotSent, node.ErrUnavailable),
		Entry("rate limited", &contract.ErrRateLimited{RetryAfter: 3}, node.ErrUnavailable),
		Entry("owner unavailable", gateway.ErrUnavailable, node.ErrUnclear),
		Entry("unknown outcome", &gateway.OutcomeUnknown{OperationID: "o"}, node.ErrUnclear),
		Entry("transport", context.DeadlineExceeded, node.ErrUnclear),
		Entry("not permitted", gateway.ErrNotPermitted, nil),
		Entry("forbidden", gateway.ErrForbidden, nil),
	)

	It("does not call an add-on the owner may not use", func() {
		o := newOwner()
		b := &studioAddons{adapter: addontools.NewChatToolAdapter(o), mode: auth.AddonModeNamedUser,
			hostOps: hostops.NewStaticAuthority(map[string][]string{"notes": {"finetune."}}), has: func(string, string) bool { return false }}
		_, err := callWorkflowAddon(context.Background(), b, nil, "alice", "notes", "get", json.RawMessage(`{}`), "")
		Expect(err).To(MatchError(gateway.ErrForbidden))
		Expect(*o.calls).To(BeZero())
	})
})
