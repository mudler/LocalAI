package application

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/toolargs"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

// The views without a chat (the agent editor, the administrator's list) read
// the Sandbox's status through the real broker and tool adapter, which refuse a
// chat call that names no chat. Only the owner behind them is fake.
var _ = Describe("the sandbox status without a chat over the chats broker", func() {
	var (
		ctx   = context.Background()
		owner *searchOwner
		svc   *studio.Service
		image = "registry.example/go@sha256:" + strings.Repeat("a", 64)
	)
	BeforeEach(func() {
		raw, err := os.ReadFile("../../addons/sandbox/manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		owner = &searchOwner{app: apps.App{ID: "sandbox", Name: "sandbox", Generation: 1, Enabled: true, State: "running",
			Tools: m.Capabilities.Tools, ToolDefinitions: m.Capabilities.ToolDefinitions}}
		st, err := store.NewJSON(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		svc, err = studio.New(studio.Deps{Builtins: builtins.NewRegistry(), Store: st, Provider: provider.New(), StateDir: GinkgoT().TempDir(),
			AddonTools: &studioAddons{adapter: addontools.NewChatToolAdapter(owner), mode: auth.AddonModeLocalOwner, ids: func() []string { return nil }},
			SandboxCustomProfiles: func(context.Context) ([]sandboxpolicy.CustomProfile, error) {
				return []sandboxpolicy.CustomProfile{{ID: "golang", Title: "Go", Description: "Go.", Image: image, Tools: []string{"go"}}}, nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(svc.Close(ctx)).To(Succeed()) })
	})
	ids := func(list []studio.SandboxProfileInfo) (out []string) {
		for _, p := range list {
			out = append(out, p.ID)
		}
		return out
	}

	DescribeTable("offers custom profiles by the backend the status names",
		func(status string, offered bool) {
			owner.payload = json.RawMessage(status)
			_, list, _, err := svc.SandboxProfileChoices(ctx, "ann")
			Expect(err).NotTo(HaveOccurred())
			Expect(ids(list)).To(ContainElement("base"))
			if offered {
				Expect(ids(list)).To(ContainElement("golang"))
			} else {
				Expect(ids(list)).NotTo(ContainElement("golang"))
			}
			Expect(owner.dispatched).NotTo(BeEmpty())
			var sent map[string]any
			Expect(json.Unmarshal(owner.dispatched[0].Arguments, &sent)).To(Succeed())
			Expect(sent).To(Equal(map[string]any{"tool": "status", "conversation": ""}))
		},
		Entry("host", `{"ok":true,"setting":"host","active":"host"}`, false),
		Entry("off", `{"ok":true,"setting":"off","active":""}`, false),
		Entry("isolated", `{"ok":true,"setting":"auto","active":"gvisor"}`, true),
	)

	It("gives the administrator's view the state of the images", func() {
		owner.payload = json.RawMessage(`{"ok":true,"setting":"auto","active":"gvisor","profiles":[{"id":"golang","phase":"ready","rev":"` + contract.ImageRev(image) + `"}]}`)
		_, list, _, err := svc.AdminSandboxProfiles(ctx, "ann")
		Expect(err).NotTo(HaveOccurred())
		Expect(list).NotTo(BeEmpty())
		Expect(list[len(list)-1].State.Phase).To(Equal("ready"))
	})

	// The pull error of a custom image is for the settings alone. The Sandbox
	// gives it only to a status read with an argument that no schema declares.
	Describe("the flag that asks for the image errors", func() {
		name := addontools.ToolName("sandbox", "status")
		flagOf := func(r contract.Request) any {
			var in map[string]any
			Expect(json.Unmarshal(r.Arguments, &in)).To(Succeed())
			return in["hostImageErrors"]
		}

		It("is sent by the host for the administrator's view and by no other view", func() {
			owner.payload = json.RawMessage(`{"ok":true,"setting":"auto","active":"gvisor"}`)
			_, _, _, err := svc.SandboxProfileChoices(ctx, "ann")
			Expect(err).NotTo(HaveOccurred())
			for _, r := range owner.dispatched {
				Expect(flagOf(r)).To(BeNil())
			}
			owner.dispatched = nil
			_, _, _, err = svc.AdminSandboxProfiles(ctx, "ann")
			Expect(err).NotTo(HaveOccurred())
			last := owner.dispatched[len(owner.dispatched)-1]
			Expect(last.Action).To(Equal("read"))
			Expect(last.Arguments).To(MatchJSON(`{"tool":"status","hostImageErrors":true}`))
		})

		It("is refused on every path that takes the arguments of a model", func() {
			broker := &studioAddons{adapter: addontools.NewChatToolAdapter(owner), mode: auth.AddonModeLocalOwner, ids: func() []string { return nil }}
			actor, err := broker.actor("ann")
			Expect(err).NotTo(HaveOccurred())
			// The tools of /v1 chat completions and MCP.
			openai := addontools.NewToolAdapter(owner)
			for _, args := range []json.RawMessage{json.RawMessage(`{"hostImageErrors":true}`), json.RawMessage(`{"HostImageErrors":true}`)} {
				_, err = broker.Call(ctx, "ann", "chat1", name, args)
				Expect(err).To(HaveOccurred())
				_, err = broker.CallProvider(ctx, "ann", name, args)
				Expect(err).To(HaveOccurred())
				_, err = openai.ExecuteIn(ctx, actor, "", name, args)
				Expect(err).To(HaveOccurred())
				_, err = openai.ExecuteIn(ctx, actor, "chat1", name, args)
				Expect(err).To(HaveOccurred())
			}
			Expect(owner.dispatched).To(BeEmpty())
			// The same paths do reach the add-on without it.
			_, err = openai.ExecuteIn(ctx, actor, "", name, json.RawMessage(`{}`))
			Expect(err).NotTo(HaveOccurred())
			Expect(owner.dispatched).To(HaveLen(1))
		})

		It("is read only from a commands provider that takes custom profiles", func() {
			broker := &studioAddons{adapter: addontools.NewChatToolAdapter(owner), mode: auth.AddonModeLocalOwner, ids: func() []string { return nil }}
			_, err := broker.ImageErrorStatus(ctx, "ann", "other")
			Expect(err).To(HaveOccurred())
			for i := range owner.app.ToolDefinitions {
				if e := owner.app.ToolDefinitions[i].Execution; e != nil {
					old := *e
					old.CustomProfiles = false
					owner.app.ToolDefinitions[i].Execution = &old
				}
			}
			_, err = broker.ImageErrorStatus(ctx, "ann", "sandbox")
			Expect(err).To(HaveOccurred())
			Expect(owner.dispatched).To(BeEmpty())
		})
	})

	// No chat is open on the settings page, so the preparation names a constant
	// scope. This goes through the real adapter, which checks that scope.
	It("prepares a custom profile from the settings", func() {
		acting := &actingOwner{searchOwner: owner}
		owner.payload = json.RawMessage(`{"ok":true,"setting":"auto","active":"gvisor"}`)
		st, err := store.NewJSON(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		real, err := studio.New(studio.Deps{Builtins: builtins.NewRegistry(), Store: st, Provider: provider.New(), StateDir: GinkgoT().TempDir(),
			AddonTools: &studioAddons{adapter: addontools.NewChatToolAdapter(acting), mode: auth.AddonModeLocalOwner, ids: func() []string { return nil }},
			SandboxCustomProfiles: func(context.Context) ([]sandboxpolicy.CustomProfile, error) {
				return []sandboxpolicy.CustomProfile{{ID: "golang", Title: "Go", Description: "Go.", Image: image, Tools: []string{"go"}}}, nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(real.Close(ctx)).To(Succeed()) })

		Expect(real.PrepareSandboxProfile(ctx, "ann", "golang")).To(Succeed())
		Expect(acting.acted).To(HaveLen(1))
		Expect(acting.bound).To(Equal(hostops.Binding{Principal: "ann", ChatID: "sandbox-settings"}))
		Expect(acting.acted[0].ResourceID).To(Equal(toolargs.ActionResourceID("sandbox-settings")))
		var sent struct {
			Tool      string                 `json:"tool"`
			Key       string                 `json:"key"`
			Execution contract.ExecutionCall `json:"execution"`
		}
		Expect(json.Unmarshal(acting.acted[0].Arguments, &sent)).To(Succeed())
		Expect(sent.Tool).To(Equal("prepare-profile"))
		Expect(sent.Key).To(Equal("golang"))
		Expect(sent.Execution.Custom.Selected.Image).To(Equal(image))
	})
})

// actingOwner is searchOwner that also takes action calls.
type actingOwner struct {
	*searchOwner
	acted []contract.Request
	bound hostops.Binding
}

func (o *actingOwner) Act(ctx context.Context, _ contract.Actor, r contract.Request) (contract.Result, error) {
	o.acted = append(o.acted, r)
	o.bound, _ = hostops.BindingOf(ctx)
	return contract.Result{Payload: json.RawMessage(`{"ok":true}`)}, nil
}
