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
		_, list, err := svc.AdminSandboxProfiles(ctx, "ann")
		Expect(err).NotTo(HaveOccurred())
		Expect(list).NotTo(BeEmpty())
		Expect(list[len(list)-1].State.Phase).To(Equal("ready"))
	})
})
