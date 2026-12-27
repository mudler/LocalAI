package tools

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
)

// Fit the serialized card, not raw text lengths. Files and execution status
// go first; the opaque payload is included whole or explicitly omitted.
func fitOutputReceipt(result *ToolResult, payload json.RawMessage) {
	var doc gateway.ChatOutputResult
	ref := result.Applied
	ref.Summary = nil
	if json.Unmarshal(payload, &doc) != nil {
		ref.Result = nil
		return
	}
	// Undo is carried by AppliedRef; do not duplicate it inside Result.
	doc.Undo = nil
	texts := make([][]rune, len(doc.Files))
	short := make([]bool, len(texts))
	hi := 0
	for i, f := range doc.Files {
		texts[i] = []rune(f.Preview)
		short[i] = f.PreviewTruncated
		hi = max(hi, len(texts[i]))
	}
	fit := func(n int) bool {
		for i, text := range texts {
			doc.Files[i].Preview = string(text[:min(n, len(text))])
			doc.Files[i].PreviewTruncated = short[i] || n < len(text)
		}
		ref.Result, _ = json.Marshal(doc)
		return len(result.JSON()) <= 2048
	}
	if !fit(0) {
		doc.PayloadOmitted = doc.PayloadOmitted || len(doc.Payload) > 0
		doc.Payload = nil
	}
	if !fit(0) {
		result.Connection = ""
		result.ConnectionID = ""
		result.Note = ""
		ref.Reason = ""
		for i := range doc.Files {
			doc.Files[i].MediaType = ""
		}
	}
	if !fit(0) {
		for i := range doc.Files {
			doc.Files[i].Reason = ""
		}
	}
	// The ID and resource are needed by the undo action. Shorten only its
	// human-readable explanation after optional card fields have been removed.
	for !fit(0) && len(ref.Undo) > 0 {
		r := []rune(ref.Undo)
		ref.Undo = string(r[:len(r)/2])
	}
	lo := 0
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fit(mid) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	fit(lo)
}

func HeldOutputResult(ctx context.Context, addon, tool, id, resource string, payload json.RawMessage) string {
	r := ToolResult{Kind: ResultApplied, Tool: ToolName(addon, tool), Applied: &AppliedRef{ID: id, ResourceID: resource, AddonID: addon, Action: "write", ChatOutputs: true}}
	r.Note = applyUndoNote(ctx, r.Applied, payload)
	fitOutputReceipt(&r, payload)
	if r.Applied.Result == nil {
		return ""
	}
	return r.JSON()
}

// ConfirmedNote opens the note of a change the person confirmed in the web UI
// after the chat had left it waiting.
const ConfirmedNote = "The person confirmed this change in the web UI. "

// AppliedOutputResult is the entry a chat gets when the person confirmed, in
// the browser, a plain write the chat had left waiting: the "applied" document
// a change made at once gives, with its undo, without the add-on's result. It
// keeps the operation ID of the held change, so the card draws the operation
// once, as applied. It fits the 2 KiB a chat keeps of a tool's output.
func AppliedOutputResult(ctx context.Context, addon, tool, id, resource string, payload json.RawMessage) string {
	r := ToolResult{Kind: ResultApplied, Tool: ToolName(addon, tool), Applied: &AppliedRef{ID: id, ResourceID: resource, AddonID: addon, Action: "write", Count: 1}}
	r.Note = ConfirmedNote + applyUndoNote(ctx, r.Applied, payload)
	for len(r.JSON()) > 2048 && len(r.Applied.Undo) > 0 {
		u := []rune(r.Applied.Undo)
		r.Applied.Undo = string(u[:len(u)/2])
	}
	if len(r.JSON()) > 2048 {
		r.Note, r.Applied.Reason = "", ""
	}
	return r.JSON()
}
