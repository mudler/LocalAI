// SPDX-License-Identifier: MIT
package tools

import (
	"context"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The notes that tell the model what happened to a call are written in the
// language of the request (contract.LanguageFrom), from the host message
// catalog. A model answers in the language of the person, and it copies the
// words of a note that name a control of the interface; with an English note
// an Italian chat said "Undo" for the button the person sees as "Annulla".
// So a note that names a control carries the label the interface shows in
// that language (the ui.* keys, which a test keeps equal to the interface
// locale files). A language the catalog lacks gets English.

// voiceFor is the voice of the notes for the request of ctx.
func voiceFor(ctx context.Context) hostmsg.Voice { return hostmsg.In(contract.LanguageFrom(ctx)) }

// appliedNote is AppliedNote in the language of ctx.
func appliedNote(ctx context.Context) string { return voiceFor(ctx).T("note.applied") }

// undoableNote is UndoableNote in the language of ctx, with the label of the
// Undo button as the interface shows it.
func undoableNote(ctx context.Context) string {
	v := voiceFor(ctx)
	return v.T("note.undoable", "undo", v.T("ui.undo"))
}

// proposalNote is ProposalNote in the language of ctx.
func proposalNote(ctx context.Context) string { return voiceFor(ctx).T("note.proposal") }

// HeldNote tells the model why a change waits and who can confirm it, in the
// language of ctx. A person in the web chat confirms it with the review button
// on the change; in a messaging chat only the owner can, on the Add-ons page.
// hold is the Hold of the proposal.
func HeldNote(ctx context.Context, surface, hold string) string {
	v := voiceFor(ctx)
	why := ""
	switch hold {
	case "write_mode_propose":
		why = v.T("note.why.ask")
	case "approval_always":
		why = v.T("note.why.always")
	}
	if surface == SurfaceMessaging {
		return v.T("note.held_messaging", "why", why, "addons", v.T("ui.addons"))
	}
	return v.T("note.held_web", "why", why, "review", v.T("ui.review"))
}

// selectNote tells the model that no resource is selected and what to do:
// call the listing tool of the add-on and retry, and ask the person only when
// the list holds several resources or none. listTool is the name of that
// tool, or empty when the add-on declares no listing.
func selectNote(ctx context.Context, a apps.App, listTool string) string {
	v := voiceFor(ctx)
	noun := "resource"
	if a.Resources != nil && a.Resources.Noun != "" {
		noun, _ = contract.ResolveResourceNouns(a.Resources.Noun, a.Resources.NounPlural, a.ResourceTexts, contract.LanguageFrom(ctx))
	}
	if listTool == "" {
		return v.T("note.select", "noun", noun, "arg", contract.ResourceArgument)
	}
	return v.T("note.select_list", "noun", noun, "list", listTool, "arg", contract.ResourceArgument)
}
