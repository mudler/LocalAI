// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// applyFake adds the owner side of an immediate change to the fake owner.
type applyFake struct {
	*actFake
	confirmed  []string
	digests    []string
	cancelled  []string
	actors     []contract.Actor
	confirmErr error
	state      gateway.ProposalState
	payload    json.RawMessage
}

func (f *applyFake) ConfirmProposal(_ context.Context, a contract.Actor, id, digest string) (gateway.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmed = append(f.confirmed, id)
	f.digests = append(f.digests, digest)
	f.actors = append(f.actors, a)
	if f.confirmErr != nil {
		return gateway.Proposal{}, f.confirmErr
	}
	pl := json.RawMessage(`{"inserted":2}`)
	if f.payload != nil {
		pl = f.payload
	}
	r := &contract.Receipt{OperationID: id, State: contract.ReceiptCommitted, Result: contract.Result{Payload: pl}}
	return gateway.Proposal{ID: id, State: f.state, Receipt: r}, nil
}

func (f *applyFake) WithdrawProposal(_ context.Context, _ contract.Actor, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, id)
	return nil
}

var _ = Describe("changes made at once for a chat", func() {
	ctx := context.Background()
	insert := tools.ToolName("tables", "rows-insert")
	rows := args(`{"resourceId":"db-one","table":"t","rows":[{"a":1},{"a":2}]}`)

	build := func() (*applyFake, *tools.ToolAdapter, *tools.ToolAdapter) {
		base := &actFake{fake: &fake{list: newFake().list, proposal: gateway.Proposal{AddonID: "tables", ResourceID: "db-one", Action: "write", Digest: "d1",
			State: gateway.ProposalPending, Effects: gateway.ProposalEffects{Count: 2, Sample: args(`[{"id":1}]`)}}}}
		f := &applyFake{actFake: base, state: gateway.ProposalApplied}
		return f, tools.NewToolAdapter(f), tools.NewChatToolAdapter(f)
	}

	It("applies a row change for the chat adapter, as the actor, with the digest it just stored", func() {
		f, _, chats := build()
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Kind).To(Equal(tools.ResultApplied))
		Expect(res.Proposal).To(BeNil())
		Expect(res.Applied).NotTo(BeNil())
		Expect(res.Applied.ID).To(Equal(f.proposed[0].Request.OperationID))
		Expect(res.Applied.AddonID).To(Equal("tables"))
		Expect(res.Applied.Count).To(Equal(uint64(2)))
		Expect(string(res.Applied.Result)).To(MatchJSON(`{"inserted":2}`))
		Expect(res.Applied.Undoable).To(BeFalse())
		Expect(res.Note).To(ContainSubstring("cannot be undone"))
		Expect(f.confirmed).To(Equal([]string{f.proposed[0].Request.OperationID}))
		Expect(f.digests).To(Equal([]string{"d1"}))
		Expect(f.actors).To(Equal([]contract.Actor{member}))
		Expect(f.cancelled).To(BeEmpty())
	})

	It("leaves a proposal that awaits a person for the person, even for the chat adapter", func() {
		f, _, chats := build()
		f.proposal.AwaitsPerson = true
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Kind).To(Equal(tools.ResultProposal))
		Expect(res.Applied).To(BeNil())
		Expect(f.confirmed).To(BeEmpty())
	})

	It("stores the proposal and applies nothing when the host holds the call for a person", func() {
		f, _, chats := build()
		res, err := chats.ExecuteChat(tools.HoldForPerson(ctx), member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(tools.HeldForPerson(tools.HoldForPerson(ctx))).To(BeTrue())
		Expect(tools.HeldForPerson(ctx)).To(BeFalse())
		Expect(res.Kind).To(Equal(tools.ResultProposal))
		Expect(res.Applied).To(BeNil())
		Expect(f.confirmed).To(BeEmpty())
		Expect(f.cancelled).To(BeEmpty())
	})

	It("tells the model that writes are off when the host refuses the call for that reason", func() {
		f, _, chats := build()
		f.proposeErr = &gateway.CredentialRefusal{Code: gateway.CodeWriteNotAllowed}
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Kind).To(Equal(tools.ResultError))
		Expect(res.Code).To(Equal(tools.CodeWriteNotAllowed))
		Expect(res.Note).To(Equal(tools.WriteNotAllowedNote))
		Expect(f.confirmed).To(BeEmpty())
	})

	It("says a change can be undone when the add-on kept a change set, with the change ID and what undo does", func() {
		f, _, chats := build()
		f.payload = args(`{"inserted":2,"undo":{"id":"t-op-1","available":true,"summary":"Delete the 2 rows added to Entries"}}`)
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied.Undoable).To(BeTrue())
		Expect(res.Applied.ChangeID).To(Equal("t-op-1"))
		Expect(res.Applied.Undo).To(Equal("Delete the 2 rows added to Entries"))
		Expect(res.Applied.Reason).To(BeEmpty())
		Expect(res.Note).To(ContainSubstring("can undo it"))
		Expect(res.Note).NotTo(ContainSubstring("cannot be undone"))
		Expect(res.Note).To(ContainSubstring("you cannot undo it"), "the model is told the undo is the person's")
		Expect(string(res.JSON())).To(ContainSubstring(`"undoable":true`))
	})

	It("says why a change cannot be undone when the add-on says so, and never trusts an undo note with a bad ID", func() {
		f, _, chats := build()
		f.payload = args(`{"undo":{"available":false,"reason":"cannot be undone: the data it changed is too large to keep"}}`)
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied.Undoable).To(BeFalse())
		Expect(res.Applied.ChangeID).To(BeEmpty())
		Expect(res.Applied.Reason).To(ContainSubstring("too large"))
		Expect(res.Note).To(ContainSubstring("cannot be undone"))
		f.payload = args(`{"undo":{"id":"../../etc","available":true,"summary":"x"}}`)
		res, err = chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied.Undoable).To(BeFalse())
		Expect(res.Applied.ChangeID).To(BeEmpty())
	})

	It("gives a reason when the add-on says nothing about undo", func() {
		_, _, chats := build()
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied.Undoable).To(BeFalse())
		Expect(res.Applied.Reason).NotTo(BeEmpty())
	})

	It("keeps the result with the longest undo text small enough for the chat", func() {
		f, _, chats := build()
		long := make([]byte, 400)
		for i := range long {
			long[i] = 'u'
		}
		f.payload = args(`{"undo":{"id":"t-op-1","available":true,"summary":"` + string(long) + `"}}`)
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(len(res.Applied.Undo)).To(BeNumerically("<=", contract.MaxUndoText))
		Expect(len(res.JSON())).To(BeNumerically("<", 1900))
	})

	It("stays under the chat's 2 KiB cap for the tool result even with every excerpt at its largest", func() {
		f, _, chats := build()
		str := func(n int) string {
			b := make([]byte, n)
			for i := range b {
				b[i] = 'q'
			}
			return string(b)
		}
		f.proposal.Effects.Sample = args(`"` + str(tools.MaxAppliedBytes-2) + `"`)
		f.payload = args(`{"r":"` + str(tools.MaxAppliedBytes-30) + `","undo":{"id":"` + str(60) + `","available":true,"summary":"` + str(contract.MaxUndoText) + `"}}`)
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied.Summary).NotTo(BeEmpty())
		Expect(len(res.JSON())).To(BeNumerically("<=", 2048), "the chat cuts a longer result and the card would be lost")
	})

	It("keeps the result small enough for the chat to store as valid JSON", func() {
		f, _, chats := build()
		big := make([]byte, 0, 4000)
		big = append(big, `"`...)
		for range 3000 {
			big = append(big, 'x')
		}
		big = append(big, `"`...)
		f.proposal.Effects.Sample = big
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Applied.Summary).To(BeEmpty())
		Expect(len(res.JSON())).To(BeNumerically("<", 1500))
	})

	It("applies a creation and a schema change too", func() {
		f, _, chats := build()
		_, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), tools.ToolName("tables", "databases-create"), args(`{"name":"Orders"}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), tools.ToolName("tables", "tables-drop"), args(`{"resourceId":"db-one","table":"t"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(f.confirmed).To(HaveLen(2))
	})

	It("never confirms for an adapter that is not the chats one, even over an owner that could", func() {
		f, plain, _ := build()
		res, err := plain.Execute(ctx, member, insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Kind).To(Equal(tools.ResultProposal))
		Expect(f.confirmed).To(BeEmpty())
	})

	It("keeps a proposal when the owner cannot apply, so nothing is lost", func() {
		only := &actFake{fake: &fake{list: newFake().list}}
		res, err := tools.NewChatToolAdapter(only).ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Kind).To(Equal(tools.ResultProposal))
	})

	It("withdraws the proposal and reports the error when the apply is refused as stale", func() {
		f, _, chats := build()
		f.confirmErr = gateway.ErrStale
		_, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).To(MatchError(gateway.ErrStale))
		Expect(f.cancelled).To(Equal([]string{f.proposed[0].Request.OperationID}))
	})

	It("tells the model the call was invalid when the add-on refuses it, and withdraws the proposal", func() {
		f, _, chats := build()
		f.confirmErr = gateway.ErrInvalidRequest
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Kind).To(Equal(tools.ResultError))
		Expect(res.Code).To(Equal(tools.CodeInvalidRequest))
		Expect(f.cancelled).To(HaveLen(1))
	})

	It("does not withdraw, and does not claim success, when the outcome is unknown", func() {
		f, _, chats := build()
		f.confirmErr = &gateway.OutcomeUnknown{OperationID: "x"}
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		var unknown *gateway.OutcomeUnknown
		Expect(errors.As(err, &unknown)).To(BeTrue())
		Expect(res.Applied).To(BeNil())
		Expect(f.cancelled).To(BeEmpty())
	})

	It("does not report a change that the add-on rejected at the apply", func() {
		f, _, chats := build()
		f.state = gateway.ProposalRejected
		res, err := chats.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).To(HaveOccurred())
		Expect(res.Applied).To(BeNil())
	})
})

// The notes that a model reads follow the language of the request, and name
// the controls of the interface as the person sees them.
var _ = Describe("the notes of a change, in the language of the request", func() {
	insert := tools.ToolName("tables", "rows-insert")
	rows := args(`{"resourceId":"db-one","table":"t","rows":[{"a":1},{"a":2}]}`)

	build := func(payload string) *tools.ToolAdapter {
		base := &actFake{fake: &fake{list: newFake().list, proposal: gateway.Proposal{AddonID: "tables", ResourceID: "db-one", Action: "write", Digest: "d1",
			State: gateway.ProposalPending, Effects: gateway.ProposalEffects{Count: 2, Sample: args(`[{"id":1}]`)}}}}
		f := &applyFake{actFake: base, state: gateway.ProposalApplied}
		if payload != "" {
			f.payload = args(payload)
		}
		return tools.NewChatToolAdapter(f)
	}
	run := func(a *tools.ToolAdapter, lang string) tools.ToolResult {
		ctx := context.Background()
		if lang != "" {
			ctx = contract.WithLanguage(ctx, lang)
		}
		res, err := a.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), insert, rows)
		Expect(err).NotTo(HaveOccurred())
		return res
	}
	undoable := `{"inserted":2,"undo":{"id":"t-op-1","available":true,"summary":"Delete the 2 rows"}}`

	It("names the Undo button with the word of the interface of each language", func() {
		for lang, button := range map[string]string{"it": "«Annulla»", "de": "„Rückgängig“", "es": "«Deshacer»", "fr": "« Annuler »", "pt-BR": "«Desfazer»", "en": `"Undo"`} {
			res := run(build(undoable), lang)
			Expect(res.Applied.Undoable).To(BeTrue(), lang)
			Expect(res.Note).To(ContainSubstring(button), lang)
		}
		it := run(build(undoable), "it").Note
		Expect(it).NotTo(ContainSubstring("Undo"), "no English word of the interface is left in an Italian note")
		Expect(it).To(ContainSubstring("tu non puoi annullarla"), "the model is still told the undo is the person's")
	})

	It("keeps the English note for English, for no language and for a language the catalog lacks", func() {
		for _, lang := range []string{"", "en", "en-GB", "ja", "zh-CN"} {
			Expect(run(build(undoable), lang).Note).To(Equal(tools.UndoableNote), lang)
		}
	})

	It("says in the language of the request that a change cannot be undone", func() {
		res := run(build(""), "it")
		Expect(res.Applied.Undoable).To(BeFalse())
		Expect(res.Note).To(ContainSubstring("non si può annullare"))
		Expect(run(build(""), "").Note).To(Equal(tools.AppliedNote))
	})

	It("says in the language of the request that a proposal needs a person", func() {
		a := build("")
		base := &actFake{fake: &fake{list: newFake().list, proposal: gateway.Proposal{AddonID: "tables", ResourceID: "db-one", Action: "write", Digest: "d1", AwaitsPerson: true,
			State: gateway.ProposalPending, Effects: gateway.ProposalEffects{Count: 2}}}}
		a = tools.NewChatToolAdapter(&applyFake{actFake: base, state: gateway.ProposalApplied})
		res := run(a, "it")
		Expect(res.Kind).To(Equal(tools.ResultProposal))
		Expect(res.Note).To(ContainSubstring("Non è cambiato nulla"))
		Expect(run(a, "").Note).To(Equal(tools.ProposalNote))
	})

	It("writes the note of a chat output the person confirmed in the language of the request", func() {
		payload := args(undoable)
		it := tools.AppliedOutputResult(contract.WithLanguage(context.Background(), "it"), "tables", "rows-insert", "op1", "db-one", payload)
		Expect(it).To(ContainSubstring("Annulla"))
		en := tools.AppliedOutputResult(context.Background(), "tables", "rows-insert", "op1", "db-one", payload)
		Expect(en).To(ContainSubstring(`\"Undo\"`))
	})
})
