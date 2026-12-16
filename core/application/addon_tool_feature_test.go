// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type actorApps struct {
	gateway.Discovery
	apps func(context.Context, contract.Actor) (apps.List, error)
}

func (d actorApps) Apps(ctx context.Context, actor contract.Actor) (apps.List, error) {
	return d.apps(ctx, actor)
}

var _ = Describe("Owner policy for tool discovery", func() {
	grants := hostops.NewStaticAuthority(map[string][]string{"training": {"finetune."}, "convert": {"quantize."}})
	account := func(_ context.Context, actor contract.Actor, feature string) error {
		if actor.UserID == "alice" && feature == auth.FeatureFineTuning {
			return nil
		}
		return gateway.ErrForbidden
	}
	policy := addonToolPolicy(grants, account)
	catalog := []apps.App{{ID: "training"}, {ID: "convert"}, {ID: "notes"}}
	DescribeTable("filters the catalog before it reaches the tool adapter", func(user, mode string, want []string) {
		actor := contract.Actor{UserID: user, Mode: mode}
		backend := addonToolBackend{discovery: actorApps{apps: func(ctx context.Context, caller contract.Actor) (apps.List, error) {
			Expect(caller).To(Equal(actor))
			access := map[string]bool{}
			for _, app := range catalog {
				allowed, err := policy(ctx, caller, app.ID)
				if err != nil {
					return apps.List{}, err
				}
				access[app.ID] = allowed
			}
			return apps.List{Apps: catalog, ToolAccess: access}, nil
		}}}
		got, err := backend.Apps(context.Background(), actor)
		Expect(err).NotTo(HaveOccurred())
		var ids []string
		for _, app := range got.Apps {
			ids = append(ids, app.ID)
		}
		Expect(ids).To(Equal(want))
	}, Entry("a member with fine tuning", "alice", auth.AddonModeNamedUser, []string{"training", "notes"}), Entry("a member without either feature", "bob", auth.AddonModeNamedUser, []string{"notes"}), Entry("local owner", auth.AddonLocalOwnerID, auth.AddonModeLocalOwner, []string{"training", "convert", "notes"}))
	It("does not infer tool access from a visible app or a missing policy", func() {
		actor := contract.Actor{UserID: "alice", Mode: auth.AddonModeNamedUser}
		broken := failClosed{g: &addonHostGrants{storeErr: gateway.ErrUnavailable}}
		checks := []func(context.Context, contract.Actor, string) (bool, error){
			addonToolPolicy(grants, nil),
			addonToolPolicy(nil, account),
			addonToolPolicy(broken, account),
			addonToolPolicy(grants, func(context.Context, contract.Actor, string) error { return context.DeadlineExceeded }),
		}
		for _, check := range checks {
			allowed, err := check(context.Background(), actor, "training")
			Expect(allowed).To(BeFalse())
			Expect(err).To(MatchError(gateway.ErrUnavailable))
		}
		backend := addonToolBackend{discovery: actorApps{apps: func(context.Context, contract.Actor) (apps.List, error) { return apps.List{Apps: catalog}, nil }}}
		got, err := backend.Apps(context.Background(), actor)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Apps).To(BeEmpty())
	})
	It("uses the chat actor's owner decision for skills, context files, provider slots and shadowers", func() {
		app := func(id string) apps.App {
			return apps.App{ID: id, Skills: []contract.SkillDefinition{{Name: id}},
				ContextFiles: []contract.ContextFile{{Path: "index.md"}},
				Provides:     []contract.ProviderDeclaration{{Slot: contract.SlotModelSearch}},
				Tools:        []string{"run"}, ToolDefinitions: []contract.ToolDefinition{{Name: "run", Kind: contract.ToolKindAction, Shadows: "bash", InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)}},
			}
		}
		// The same installed catalog is visible to both people. Neither app has
		// to be running to contribute a declaration to the permitted user's list.
		catalog := []apps.App{app("first"), app("second")}
		backend := addonToolBackend{discovery: actorApps{apps: func(_ context.Context, actor contract.Actor) (apps.List, error) {
			Expect(actor.Mode).To(Equal(auth.AddonModeNamedUser))
			Expect(actor.CredentialID).To(Equal(auth.AddonChatsCredential))
			return apps.List{Apps: catalog, ToolAccess: map[string]bool{"first": actor.UserID == "alice", "second": actor.UserID == "bob"}}, nil
		}}}
		broker := studioAddons{mode: auth.AddonModeNamedUser, adapter: addontools.NewChatToolAdapter(backend)}
		ctx := context.Background()
		for user, want := range map[string]string{"alice": "first", "bob": "second"} {
			skills, err := broker.AddonSkills(ctx, user)
			Expect(err).NotTo(HaveOccurred())
			Expect(skills).To(HaveLen(1))
			Expect(skills[0].AddonID).To(Equal(want))
			files, err := broker.AddonContextFiles(ctx, user)
			Expect(err).NotTo(HaveOccurred())
			Expect(files).To(HaveLen(1))
			Expect(files[0].AddonID).To(Equal(want))
			providers, err := broker.AddonProviders(ctx, user)
			Expect(err).NotTo(HaveOccurred())
			Expect(providers).To(HaveLen(1))
			Expect(providers[0].AddonID).To(Equal(want))
			shadows, err := broker.AddonShadowers(ctx, user)
			Expect(err).NotTo(HaveOccurred())
			Expect(shadows).To(HaveLen(1))
			Expect(shadows[0].AddonID).To(Equal(want))
		}
	})
	It("checks access before the cap and again before a guessed tool can dispatch", func() {
		app := func(id string) apps.App {
			return apps.App{ID: id, Enabled: true, State: "running", Generation: 1, Tools: []string{"lookup"}, ToolDefinitions: []contract.ToolDefinition{{Name: "lookup", Kind: contract.ToolKindRead, Description: "Look up an item.", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}}}
		}
		list := apps.List{Apps: []apps.App{app("restricted"), app("notes")}, ToolAccess: map[string]bool{"notes": true}}
		backend := addonToolBackend{discovery: actorApps{apps: func(context.Context, contract.Actor) (apps.List, error) { return list, nil }}}
		actor := contract.Actor{UserID: "alice", CredentialID: "session:test", Mode: auth.AddonModeNamedUser}
		for _, adapter := range []*addontools.ToolAdapter{addontools.NewToolAdapter(backend), addontools.NewChatToolAdapter(backend)} {
			defs, report, err := adapter.WithToolLimit(func() int { return 1 }).DiscoverWithReport(context.Background(), actor, nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(defs).To(HaveLen(1))
			Expect(defs[0].AddonID).To(Equal("notes"))
			Expect(report.Cut).To(BeZero())
			_, err = adapter.ExecuteIn(context.Background(), actor, "", addontools.ToolName("restricted", "lookup"), json.RawMessage(`{}`))
			Expect(err).To(MatchError(addontools.ErrUnknownTool))
		}
	})
})
