package studio_test

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// addonThatSaves is an add-on whose write tool saves a file into the chat's
// files, as the apply of a tool that declares chatFiles does through
// workspace.import: one change set of the chat.
type addonThatSaves struct {
	*fakeAddons
	files *files.Service
	write map[string]string
}

func (a *addonThatSaves) Call(ctx context.Context, user, conv, name string, args json.RawMessage) (string, error) {
	out, err := a.fakeAddons.Call(ctx, user, conv, name, args)
	saveAsCommand(a.files, user, conv, a.write)
	return out, err
}

var _ = Describe("the files an add-on write tool saved into the chat", func() {
	export := func(chatFiles bool) []studio.AddonTool {
		t := addonTool("business", "file_export")
		t.Action, t.ChatFiles = true, chatFiles
		return []studio.AddonTool{t}
	}
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		if text == "export the invoice" {
			return []studiotest.ToolStep{{Tool: "addon__business__file_export", Args: `{}`}, {Say: "Saved."}}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}

	It("go on the card of a tool that declares chatFiles, and in the chat's files", func() {
		f := newFiles()
		ad := &addonThatSaves{fakeAddons: &fakeAddons{tools: map[string][]studio.AddonTool{alice: export(true)}}, files: f,
			write: map[string]string{"/Chats/inv/invoice-7.pdf": "%PDF-1.4"}}
		svc, _ := newToolService(script, func(d *studio.Deps) { d.Files = f; d.AddonTools = ad })
		id := create(svc, alice)
		sent(svc, alice, id, "export the invoice")
		idle(svc, alice, id)
		card := toolOf(svc, alice, id)
		Expect(card).NotTo(BeNil())
		Expect(card.Kind).To(Equal(session.FilesCardKind))
		Expect(cardFile(card, "/Chats/inv/invoice-7.pdf").Op).To(Equal(session.ToolFileCreated))
		Expect(chatFiles(svc, alice, id)).To(HaveKey("invoice-7.pdf"))
	})

	It("leave the card of a tool without chatFiles as it was", func() {
		f := newFiles()
		ad := &addonThatSaves{fakeAddons: &fakeAddons{tools: map[string][]studio.AddonTool{alice: export(false)}}, files: f,
			write: map[string]string{"/Chats/inv/invoice-7.pdf": "%PDF-1.4"}}
		svc, _ := newToolService(script, func(d *studio.Deps) { d.Files = f; d.AddonTools = ad })
		id := create(svc, alice)
		sent(svc, alice, id, "export the invoice")
		idle(svc, alice, id)
		card := toolOf(svc, alice, id)
		if card != nil {
			Expect(card.Files).To(BeEmpty())
		}
	})
})
