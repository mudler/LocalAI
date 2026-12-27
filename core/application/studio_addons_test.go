package application

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type changeOwner struct{ app apps.App }

func (o changeOwner) Apps(context.Context, contract.Actor) (apps.List, error) {
	return apps.List{Apps: []apps.App{o.app}}, nil
}
func (changeOwner) Dispatch(context.Context, contract.Actor, contract.Request) (contract.Result, error) {
	return contract.Result{}, nil
}
func (changeOwner) Propose(context.Context, contract.Actor, contract.Request) (gateway.Proposal, error) {
	return gateway.Proposal{}, nil
}

type forbiddenOwner struct{ changeOwner }

func (forbiddenOwner) Apps(context.Context, contract.Actor) (apps.List, error) {
	return apps.List{}, gateway.ErrForbidden
}

var _ = Describe("the studio add-ons", func() {
	It("lets a chat act as its user with the chat credential", func() {
		s := &studioAddons{mode: auth.AddonModeNamedUser}
		a, err := s.actor("alice")
		Expect(err).ToNot(HaveOccurred())
		Expect(a.UserID).To(Equal("alice"))
		Expect(a.CredentialID).To(Equal(auth.AddonChatsCredential))
		Expect(a.Mode).To(Equal(auth.AddonModeNamedUser))
		for _, bad := range []string{"", studio.AnonymousPrincipal, auth.AddonLocalOwnerID, "legacy-api-key"} {
			_, err := s.actor(bad)
			Expect(err).To(HaveOccurred(), "actor(%q) was accepted in named-user mode", bad)
		}
		owner := &studioAddons{mode: auth.AddonModeLocalOwner}
		oa, err := owner.actor(studio.AnonymousPrincipal)
		Expect(err).ToNot(HaveOccurred(), "local-owner actor")
		Expect(oa.UserID).To(Equal(auth.AddonLocalOwnerID))
		_, err = (&studioAddons{}).actor("alice")
		Expect(err).To(HaveOccurred(), "an unknown mode gave an actor")
		_, err = s.actor("")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(gateway.ErrForbidden.Error()), "a refused actor is not a denial")
	})

	It("shows a proposal as a proposal document whose note says nothing changed", func() {
		res := addontools.ToolResult{Kind: addontools.ResultProposal, Tool: "t", Proposal: &addontools.ProposalRef{ID: "p1", AddonID: "tables", Action: "rows-delete"}}
		got := studioAddonText(context.Background(), res)
		// The web chat draws the card of the held change from this document
		// (kind and proposal ID); a sentence alone left it without a button.
		var doc struct {
			Kind     string `json:"kind"`
			Proposal struct {
				ID string `json:"id"`
			} `json:"proposal"`
			Note string `json:"note"`
		}
		Expect(json.Unmarshal([]byte(got), &doc)).To(Succeed(), "the proposal is not a document: %s", got)
		Expect(doc.Kind).To(Equal("proposal"))
		Expect(doc.Proposal.ID).To(Equal("p1"))
		for _, want := range []string{"tables", "rows-delete", "p1", "Nothing has been changed", "Review and confirm"} {
			Expect(doc.Note).To(ContainSubstring(want), "proposal note")
		}
		Expect(doc.Note).NotTo(ContainSubstring("Add-ons page"), "the note sends the person to a page that lists no proposals")
		// The chat stores at most 2 KiB of a tool's output. A proposal with the
		// largest sample, a long ID and a connection name still fits, so the
		// stored document parses and the card can open its proposal.
		big := addontools.ToolResult{Kind: addontools.ResultProposal, Tool: "addon__tracker__update-item", Proposal: &addontools.ProposalRef{
			ID: strings.Repeat("p", 128), AddonID: strings.Repeat("a", 64), ResourceID: strings.Repeat("r", 64), Action: "write",
			Digest: "sha256:" + strings.Repeat("d", 64), State: "pending", Hold: "write_mode_propose",
			Summary:    json.RawMessage(`{"before":"` + strings.Repeat("x", addontools.MaxSummaryBytes-40) + `"}`),
			Connection: "as " + strings.Repeat("W", 80) + ", project " + strings.Repeat("w", 60)}}
		stored := studioAddonText(context.Background(), big)
		Expect(len(stored)).To(BeNumerically("<=", 2048), "the proposal document no longer fits the stored output of a chat")
		Expect(stored).NotTo(ContainSubstring("xxxx"), "the effect sample went to the model")
		with := addontools.ToolResult{Kind: addontools.ResultProposal, Tool: "t", Proposal: &addontools.ProposalRef{ID: "p2", AddonID: "tracker", Action: "write", Connection: "as Work, project acme/widgets"}}
		Expect(studioAddonText(context.Background(), with)).To(ContainSubstring("It will be made as Work, project acme/widgets"), "the connection is in the text the person is told")
		data := addontools.ToolResult{Kind: addontools.ResultData, Tool: "t", Result: []byte(`{"n":1}`)}
		Expect(studioAddonText(context.Background(), data)).To(ContainSubstring(`"n":1`), "a read result lost its content")
	})

	// The web chat draws the card of a held change, with its Review and confirm
	// button, from the stored tool entry. The fixture is that entry exactly as
	// the chat stores it (name, summary, the capped output); the unit tests of
	// the web UI read the same file (tests/unit/chatchange.test.mjs), so a
	// change of this form fails here, and a parser that cannot read it fails
	// there. UPDATE_FIXTURES=1 writes it anew.
	It("stores a held change in the form the web chat reads", func() {
		res := addontools.ToolResult{Kind: addontools.ResultProposal, Tool: "addon__tracker__update-item", Proposal: &addontools.ProposalRef{
			ID: "t2df028cd858e11585979e41c7c04f2fc", AddonID: "tracker", ResourceID: "r0123456789abcdef0123456789abcde", Action: "write",
			Digest: "sha256:" + strings.Repeat("0", 64), State: "pending", Hold: "write_mode_propose",
			Summary:    json.RawMessage(`{"before":"Opening hours","after":"Saturday 9 to 13"}`),
			Connection: "as Front desk"}}
		out := studioAddonText(context.Background(), res)
		entry := "addon__tracker__update-item: {\"id\":\"0\"}\n" + session.CapText(out, 2048)
		const fixture = "../http/react-ui/tests/unit/fixtures/held-change-entry.txt"
		if os.Getenv("UPDATE_FIXTURES") != "" {
			Expect(os.WriteFile(fixture, []byte(entry), 0o644)).To(Succeed())
		}
		want, err := os.ReadFile(fixture)
		Expect(err).ToNot(HaveOccurred())
		Expect(entry).To(Equal(string(want)), "the stored form of a held change changed: run with UPDATE_FIXTURES=1 and check the web chat still draws its card")

		// The same change after the person confirmed it in the browser: the
		// entry the host notes in the chat (NoteApplied → RecordOutputResult),
		// with the operation ID of the held change, so the card draws it as
		// applied. tests/unit/chatchange.test.mjs reads both files.
		confirmed := "addon__tracker__update-item: confirmed\n" + addontools.AppliedOutputResult(context.Background(), "tracker", "update-item", res.Proposal.ID, res.Proposal.ResourceID, json.RawMessage(`{"ok":true}`))
		Expect(len(confirmed)).To(BeNumerically("<=", 2048+len("addon__tracker__update-item: confirmed\n")))
		const confirmedFixture = "../http/react-ui/tests/unit/fixtures/held-change-confirmed-entry.txt"
		if os.Getenv("UPDATE_FIXTURES") != "" {
			Expect(os.WriteFile(confirmedFixture, []byte(confirmed), 0o644)).To(Succeed())
		}
		wantConfirmed, err := os.ReadFile(confirmedFixture)
		Expect(err).ToNot(HaveOccurred())
		Expect(confirmed).To(Equal(string(wantConfirmed)), "the stored form of a confirmed change changed: run with UPDATE_FIXTURES=1")
	})

	DescribeTable("tells the model who can confirm a held change",
		func(surface, hold string, want []string, not []string) {
			ctx := addontools.WithSurface(context.Background(), surface)
			res := addontools.ToolResult{Kind: addontools.ResultProposal, Tool: "t", Proposal: &addontools.ProposalRef{ID: "p1", AddonID: "tracker", Action: "write", Hold: hold}}
			got := studioAddonText(ctx, res)
			for _, w := range want {
				Expect(got).To(ContainSubstring(w))
			}
			for _, n := range not {
				Expect(got).NotTo(ContainSubstring(n))
			}
		},
		Entry("web chat, connection only proposes", "", "write_mode_propose",
			[]string{"for the user to confirm", "because the connection is set to ask", "Review and confirm", "Nothing has been changed"}, []string{"cannot be confirmed from this chat", "Add-ons page"}),
		Entry("messaging chat, the tool always asks", addontools.SurfaceMessaging, "approval_always",
			[]string{"for the owner", "in the web UI, on the Add-ons page", "cannot be confirmed from this chat", "because this tool always asks first"}, []string{"for the user to confirm"}),
		Entry("messaging chat, a rule of the host", addontools.SurfaceMessaging, "held_by_host",
			[]string{"waiting for the owner"}, []string{"because"}),
	)

	It("writes the sentence of a held change in the language of the request, with the words of the buttons", func() {
		res := addontools.ToolResult{Kind: addontools.ResultProposal, Tool: "t", Proposal: &addontools.ProposalRef{ID: "p1", AddonID: "tracker", Action: "write", Hold: "write_mode_propose"}}
		it := studioAddonText(contract.WithLanguage(context.Background(), "it"), res)
		Expect(it).To(ContainSubstring("Controlla e conferma"), "the button of the Italian interface")
		Expect(it).NotTo(ContainSubstring("Review and confirm"))
		Expect(it).NotTo(ContainSubstring("Nothing has been changed"))
		msg := addontools.WithSurface(contract.WithLanguage(context.Background(), "it"), addontools.SurfaceMessaging)
		held := studioAddonText(msg, addontools.ToolResult{Kind: addontools.ResultProposal, Tool: "t", Proposal: &addontools.ProposalRef{ID: "p1", AddonID: "tracker", Action: "write", Hold: "approval_always"}})
		Expect(held).To(ContainSubstring("Componenti aggiuntivi"), "the title of the Italian Add-ons page")
		Expect(held).NotTo(ContainSubstring("Add-ons page"))
	})

	It("lets a chat credential confirm while session and key rules stay the same", func() {
		named := confirmCredential(auth.AddonModeNamedUser)
		chat := contract.Actor{UserID: "alice", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}
		Expect(named(chat)).To(BeTrue(), "the chat credential cannot confirm what the chat stored")
		Expect(named(contract.Actor{UserID: "alice", CredentialID: "session:s1", Mode: auth.AddonModeNamedUser})).To(BeTrue(), "a browser session lost the right to confirm")
		for _, id := range []string{"key:k1", "session:", "", "mcp:1", "Chats"} {
			Expect(named(contract.Actor{UserID: "alice", CredentialID: id, Mode: auth.AddonModeNamedUser})).To(BeFalse(), "credential %q may confirm", id)
		}
		owner := confirmCredential(auth.AddonModeLocalOwner)
		Expect(owner(contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner})).To(BeTrue(), "the local owner cannot confirm")
		Expect(owner(chat)).To(BeFalse(), "the chat credential confirms in local-owner mode, where chats act as the local owner")
	})

	It("marks a change tool as an action, so an unattended run without an agent does not get it", func() {
		schema := json.RawMessage(`{"type":"object","properties":{"resourceId":{"type":"string"},"table":{"type":"string"},"rows":{"type":"array","items":{"type":"object"}}},"required":["resourceId","table","rows"],"additionalProperties":false}`)
		read := json.RawMessage(`{"type":"object","properties":{"resourceId":{"type":"string"}},"required":["resourceId"],"additionalProperties":false}`)
		app := apps.App{ID: "tables", Generation: 1, Enabled: true, State: "running", Tools: []string{"rows-insert", "rows-get"},
			ToolDefinitions: []contract.ToolDefinition{
				{Name: "rows-insert", Kind: contract.ToolKindWrite, Description: "Insert rows.", InputSchema: schema},
				{Name: "rows-get", Kind: contract.ToolKindRead, Description: "Read rows.", InputSchema: read},
			}}
		s := &studioAddons{adapter: addontools.NewChatToolAdapter(changeOwner{app}), mode: auth.AddonModeNamedUser}
		got, err := s.Tools(context.Background(), "alice")
		Expect(err).ToNot(HaveOccurred())
		action := map[string]bool{}
		for _, d := range got {
			action[d.Name] = d.Action
		}
		Expect(action["addon__tables__rows-insert"]).To(BeTrue(), "Action flags = %v, want the write tool marked", action)
		Expect(action["addon__tables__rows-get"]).To(BeFalse(), "Action flags = %v, want the read tool not marked", action)
	})

	It("carries what the Sandbox's bash shadows: the tool that runs commands is the one that shadows bash", func() {
		obj := json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`)
		none := json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
		app := apps.App{ID: "sandbox", Generation: 1, Enabled: true, State: "running", Tools: []string{"bash", "status"},
			ToolDefinitions: []contract.ToolDefinition{
				{Name: "bash", Kind: contract.ToolKindAction, Description: "Run a shell script.", InputSchema: obj, Shadows: "bash"},
				{Name: "status", Kind: contract.ToolKindRead, Description: "Say whether it works.", InputSchema: none},
			}}
		s := &studioAddons{adapter: addontools.NewChatToolAdapter(changeOwner{app}), mode: auth.AddonModeNamedUser}
		got, err := s.Tools(context.Background(), "alice")
		Expect(err).ToNot(HaveOccurred())
		shadows := map[string]string{}
		for _, d := range got {
			shadows[d.Name] = d.Shadows
		}
		Expect(shadows).To(Equal(map[string]string{"addon__sandbox__bash": "bash", "addon__sandbox__status": ""}))
	})

	It("shows an applied change to the model as a document that says it cannot be undone", func() {
		res := addontools.ToolResult{Kind: addontools.ResultApplied, Tool: "t", Applied: &addontools.AppliedRef{ID: "o1", AddonID: "tables", Action: "write", Count: 2}, Note: addontools.AppliedNote}
		got := studioAddonText(context.Background(), res)
		for _, want := range []string{`"kind":"applied"`, `"undoable":false`, "cannot be undone", "tables"} {
			Expect(got).To(ContainSubstring(want), "applied text")
		}
	})

	It("makes an add-on that needs the workspace unavailable while files are off", func() {
		s := &studioAddons{mode: auth.AddonModeNamedUser, hostOps: hostops.NewStaticAuthority(map[string][]string{"sandbox": {"workspace."}, "office": {"workspace."}, "fine-tuning": {"finetune."}})}
		ctx := context.Background()
		for _, id := range []string{"sandbox", "office"} {
			Expect(s.Unavailable(ctx, "alice", id, false)).To(ContainSubstring("workspace"), "%s with files off", id)
		}
		Expect(s.Unavailable(ctx, "alice", "fine-tuning", false)).To(BeEmpty(), "an add-on that does not use the workspace was gated")
		Expect(s.Unavailable(ctx, "alice", "office", true)).To(BeEmpty(), "office with files on")
	})

	It("says why an add-on that runs commands could not start, such as WSL 2 missing", func() {
		s := &studioAddons{mode: auth.AddonModeNamedUser, startFailure: func(id string) string {
			if id == "sandbox" {
				return "WSL is not installed"
			}
			return ""
		}}
		Expect(s.Unavailable(context.Background(), "alice", "sandbox", true)).To(Equal("WSL is not installed"))
	})

	It("gives a user without the add-ons feature no add-on tools", func() {
		s := &studioAddons{adapter: addontools.NewChatToolAdapter(forbiddenOwner{}), mode: auth.AddonModeNamedUser}
		got, err := s.Tools(context.Background(), "alice")
		Expect(err).ToNot(HaveOccurred(), "a refused user is not an error for the chats")
		Expect(got).To(BeEmpty(), "tools")
	})
})

// bindingOwner notes the chat binding of each read that reaches it.
type bindingOwner struct {
	changeOwner
	seen *[]hostops.Binding
}

func (o bindingOwner) Dispatch(ctx context.Context, _ contract.Actor, _ contract.Request) (contract.Result, error) {
	b, _ := hostops.BindingOf(ctx)
	*o.seen = append(*o.seen, b)
	return contract.Result{Payload: json.RawMessage(`{"ok":true}`)}, nil
}

var _ = Describe("a chat's add-on call", func() {
	It("binds a read tool with no resource to the chat it runs in", func() {
		var seen []hostops.Binding
		app := apps.App{ID: "office", Name: "office", Generation: 1, Enabled: true, State: "running", Tools: []string{"read-docx"},
			ToolDefinitions: []contract.ToolDefinition{{Name: "read-docx", Kind: contract.ToolKindRead, Description: "Read a document.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`)}}}
		s := &studioAddons{adapter: addontools.NewChatToolAdapter(bindingOwner{changeOwner: changeOwner{app: app}, seen: &seen}), mode: auth.AddonModeNamedUser}
		_, err := s.Call(context.Background(), "alice", "chat1", addontools.ToolName("office", "read-docx"), json.RawMessage(`{"path":"/a.docx"}`))
		Expect(err).ToNot(HaveOccurred())
		Expect(seen).To(Equal([]hostops.Binding{{Principal: "alice", ChatID: "chat1"}}))
	})
})

type heldReportBroker struct{ gateway.ProposalBroker }

func (heldReportBroker) Confirm(ctx context.Context, a contract.Actor, id, digest string) (gateway.Proposal, error) {
	b, ok := hostops.BindingOf(ctx)
	if !ok || b.ChatID != "report-chat" || b.Principal != a.UserID || !gateway.ChatConfirmed(ctx) {
		return gateway.Proposal{}, gateway.ErrForbidden
	}
	return gateway.Proposal{ID: id, ResourceID: "resource-one", ChatOutputs: true, Arguments: json.RawMessage(`{"tool":"generate"}`), AddonID: "reports", State: gateway.ProposalApplied, Receipt: &contract.Receipt{State: contract.ReceiptCommitted, Result: contract.Result{Payload: json.RawMessage(`{"untrusted":true,"undo":{"available":true,"id":"change-one","summary":"Remove report"},"payloadOmitted":true,"status":{"rows":7},"files":[{"name":"report.txt","preview":"example","path":"/workspace/output/fixture/report.txt"}]}`)}}}, nil
}

var _ = It("returns the file receipt from ConfirmHeld rather than a generic confirmation", func() {
	s := &studioAddons{mode: auth.AddonModeNamedUser, gw: &gateway.Gateway{Proposals: heldReportBroker{}, Revalidate: func(context.Context, contract.Actor) error { return nil }}}
	ctx := hostops.WithBinding(context.Background(), hostops.Binding{Principal: "alice", ChatID: "report-chat"})
	r, err := s.ConfirmHeld(ctx, "alice", "op", "digest")
	Expect(err).NotTo(HaveOccurred())
	Expect(r.Applied).To(BeTrue())
	Expect(r.Undoable).To(BeTrue())
	Expect(r.OutputResult).To(ContainSubstring(`"changeId":"change-one"`))
	Expect(r.OutputResult).To(ContainSubstring(`"resourceId":"resource-one"`))
	Expect(r.OutputResult).To(ContainSubstring(`"rows":7`))
	Expect(r.OutputResult).To(ContainSubstring(`"preview":"example"`))
	Expect(r.OutputResult).To(ContainSubstring(`"path":"/workspace/output/fixture/report.txt"`))
})

// actorBroker notes who confirms and cancels, and whether the call is marked
// as taken from a chat.
type actorBroker struct {
	gateway.ProposalBroker
	seen *[]string
}

func (b actorBroker) note(ctx context.Context, a contract.Actor) {
	mark := "page"
	if gateway.ChatConfirmed(ctx) {
		mark = "chat"
	}
	*b.seen = append(*b.seen, mark+" "+a.CredentialID)
}

func (b actorBroker) Confirm(ctx context.Context, a contract.Actor, id, _ string) (gateway.Proposal, error) {
	b.note(ctx, a)
	return gateway.Proposal{ID: id, State: gateway.ProposalApplied}, nil
}

func (b actorBroker) Cancel(ctx context.Context, a contract.Actor, id string) (gateway.Proposal, error) {
	*b.seen = append(*b.seen, "cancel "+a.CredentialID)
	return gateway.Proposal{ID: id}, nil
}

var _ = It("decides a held write as the person's browser session, not as a chat", func() {
	var seen []string
	s := &studioAddons{mode: auth.AddonModeNamedUser, gw: &gateway.Gateway{Proposals: actorBroker{seen: &seen}, Revalidate: func(context.Context, contract.Actor) error { return nil }}}
	page := studio.WithPersonConfirm(context.Background(), contract.Actor{UserID: "alice", CredentialID: "session:s1", Mode: auth.AddonModeNamedUser})
	_, err := s.ConfirmHeld(page, "alice", "op", "digest")
	Expect(err).NotTo(HaveOccurred())
	Expect(s.CancelHeld(page, "alice", "op")).To(Succeed())
	Expect(seen).To(Equal([]string{"page session:s1", "cancel session:s1"}))

	// A person of another account confirms nothing for this one.
	_, err = s.ConfirmHeld(page, "bob", "op", "digest")
	Expect(err).To(HaveOccurred())
	Expect(seen).To(HaveLen(2))
})
