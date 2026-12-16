package studio_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// remoteOwner is an add-on owner that takes a while to answer, as one does
// from a frontend of a busy cluster.
type remoteOwner struct {
	delay        time.Duration
	lists, reads atomic.Int64
}

func (o *remoteOwner) Apps(context.Context, contract.Actor) (apps.List, error) {
	o.lists.Add(1)
	time.Sleep(o.delay)
	return apps.List{Apps: []apps.App{{ID: "crm", Name: "crm", Title: "CRM", Enabled: true, State: "running", Generation: 1,
		Tools:           []string{"find"},
		ToolDefinitions: []contract.ToolDefinition{{Name: "find", Kind: contract.ToolKindRead, Description: "Finds.", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}},
	}}}, nil
}

func (o *remoteOwner) Dispatch(context.Context, contract.Actor, contract.Request) (contract.Result, error) {
	o.reads.Add(1)
	return contract.Result{Payload: json.RawMessage(`{"found":1}`)}, nil
}

func (o *remoteOwner) Propose(context.Context, contract.Actor, contract.Request) (gateway.Proposal, error) {
	return gateway.Proposal{}, gateway.ErrForbidden
}

// adapterBroker is the broker of the chats over the real tool adapter, so
// that each listing asks the owner as it does in the server.
type adapterBroker struct{ a *addontools.ToolAdapter }

func brokerActor(user string) contract.Actor {
	return contract.Actor{UserID: user, CredentialID: "chats", Mode: "named-user"}
}

func (b adapterBroker) Tools(ctx context.Context, user string) ([]studio.AddonTool, error) {
	defs, err := b.a.Discover(ctx, brokerActor(user))
	var out []studio.AddonTool
	for _, d := range defs {
		out = append(out, studio.AddonTool{Name: d.Name, AddonID: d.AddonID, Tool: d.Tool, Description: d.Description, Schema: json.RawMessage(`{"type":"object"}`)})
	}
	return out, err
}

func (b adapterBroker) Call(ctx context.Context, user, conv, name string, args json.RawMessage) (string, error) {
	res, err := b.a.ExecuteChat(ctx, brokerActor(user), addontools.NewChatCall(user, "conv1"), name, args)
	return fmt.Sprint(res.Kind), err
}

func (b adapterBroker) AddonListings(ctx context.Context, user string) ([]studio.AddonListing, error) {
	_, err := b.a.Listings(ctx, brokerActor(user))
	return nil, err
}

func (b adapterBroker) AddonSkills(ctx context.Context, user string) ([]studio.AddonSkillSet, error) {
	_, err := b.a.Skills(ctx, brokerActor(user))
	return nil, err
}

func (b adapterBroker) AddonProviders(ctx context.Context, user string) ([]studio.AddonProviderSet, error) {
	_, err := b.a.Providers(ctx, brokerActor(user))
	return nil, err
}

func (b adapterBroker) AddonContextFiles(ctx context.Context, user string) ([]studio.AddonContextSet, error) {
	_, err := b.a.ContextFiles(ctx, brokerActor(user))
	return nil, err
}

func (b adapterBroker) AddonShadowers(ctx context.Context, user string) ([]studio.AddonShadower, error) {
	_, err := b.a.Shadowers(ctx, brokerActor(user))
	return nil, err
}

func (b adapterBroker) AddonUserSettings(ctx context.Context, user string) ([]studio.AddonUserSettingSet, error) {
	_, err := b.a.UserSettings(ctx, brokerActor(user))
	return nil, err
}

var _ = Describe("the add-on listings of a build", func() {
	ctx := context.Background()
	const dlg = "dlg_bbbbbbbbbbbbbbbbbbbb"
	const find = "addon__crm__find"

	It("asks the owner once for a build, and again for the call itself", func() {
		owner := &remoteOwner{}
		var ticked []studio.AddonRunTool
		x := newMCPConnRigWith(func(workspace.Actor, string) []studiotest.ToolStep { return nil }, newFakeMCPConnectors(), func(d *studio.Deps) {
			d.AddonTools = adapterBroker{addontools.NewChatToolAdapter(owner)}
			d.AddonRunPolicy = func(_ context.Context, _, _, agent string) (studio.AddonRunPolicy, bool, error) {
				return studio.AddonRunPolicy{AddonID: "crm", AgentID: agent, Tools: ticked}, true, nil
			}
		})
		ag, err := x.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Reader", Model: "m", Addons: []string{"crm"}})
		Expect(err).NotTo(HaveOccurred())
		choices, err := x.svc.AddonRunTools(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		for _, t := range choices.Tools {
			if t.Name == find {
				ticked = []studio.AddonRunTool{t}
			}
		}
		Expect(ticked).To(HaveLen(1))

		owner.delay = 100 * time.Millisecond
		owner.lists.Store(0)
		start := time.Now()
		_, _, err = x.svc.CallAddonTool(ctx, alice, dlg, ag.ID, find, json.RawMessage(`{}`))
		took := time.Since(start)
		Expect(err).NotTo(HaveOccurred())
		AddReportEntry("timing", fmt.Sprintf("tool call with a 100ms owner: %v, %d requests for the list", took, owner.lists.Load()))
		fmt.Fprintf(GinkgoWriter, "TIMING call=%v lists=%d\n", took, owner.lists.Load())
		Expect(owner.reads.Load()).To(Equal(int64(1)))
		// One for the build and one that checks the call.
		Expect(owner.lists.Load()).To(Equal(int64(2)))
	})
})
