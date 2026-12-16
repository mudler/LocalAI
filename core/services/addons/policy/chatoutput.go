package policy

import (
	"context"
	"encoding/json"
	"mime"
	"strings"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Publication runs under the same connection grant as the apply. A failed
// transfer never changes the receipt state or triggers a second execution.
func (b *Broker) publishOutputs(ctx context.Context, rt contract.Runtime, chat hostops.Binding, env contract.Envelope, result *contract.Result) {
	doc := gateway.NewChatOutputResult(*result)
	outputs := result.Outputs
	if len(outputs) > contract.MaxChatOutputs {
		doc.PublicationError = "too many outputs"
		outputs = nil
	}
	seen := map[string]bool{}
	for _, o := range outputs {
		f := gateway.PublishedFile{State: "unavailable", Reason: "invalid descriptor"}
		if !contract.ValidChatOutputName(o.Name) {
			doc.Files = append(doc.Files, f)
			continue
		}
		f.Name = o.Name
		media, _, err := mime.ParseMediaType(o.MediaType)
		if err != nil || !strings.Contains(media, "/") || len(media) > 64 || !contract.ValidName(o.Handle) || seen[o.Handle] || o.Size < 0 || o.Size > 64<<20 {
			doc.Files = append(doc.Files, f)
			continue
		}
		seen[o.Handle] = true
		f.MediaType = media
		f.PreviewTruncated = o.PreviewTruncated
		f.Preview = o.Preview
		if len(f.Preview) > contract.MaxOutputPreview {
			f.Preview = f.Preview[:contract.MaxOutputPreview]
			for !utf8.ValidString(f.Preview) {
				f.Preview = f.Preview[:len(f.Preview)-1]
			}
			f.PreviewTruncated = true
		}
		f.Reason = "transfer"
		if chat.Valid() && b.opts.SaveOutput != nil {
			reader, err := rt.OpenOutput(ctx, env, o.Handle)
			if err == nil && reader != nil {
				path, err := b.opts.SaveOutput(ctx, env.Authority.Actor, chat, o, reader)
				_ = reader.Close()
				if err == nil {
					f.Path = path
					f.SavedBytes = o.Size
					f.State = "complete"
					f.Reason = ""
					if o.Partial {
						f.State = "partial"
						if contract.ValidName(o.Reason) && len(o.Reason) <= 24 {
							f.Reason = o.Reason
						}
					}
				}
			}
		}
		doc.Files = append(doc.Files, f)
	}
	payload, _ := json.Marshal(doc)
	*result = contract.Result{Payload: payload}
}

// Only the live confirmation, delivered to its original chat, may carry
// remote text. A replay may return published references but never the preview.
func outputDelivery(ctx context.Context, r proposalRecord, rc contract.Receipt, live bool) contract.Receipt {
	if !r.ChatOutputs {
		return rc
	}
	b, ok := hostops.BindingOf(ctx)
	bound := ok && b == r.Chat
	if live && bound {
		return rc
	}
	return outputReceiptFacts(rc, bound)
}

// Store execution facts and verified references, not an arbitrary payload.
// The unbound management view omits even the workspace references.
func outputReceiptFacts(rc contract.Receipt, refs bool) contract.Receipt {
	var doc gateway.ChatOutputResult
	_ = json.Unmarshal(rc.Result.Payload, &doc)
	doc.Untrusted = true
	doc.PayloadOmitted = doc.PayloadOmitted || len(doc.Payload) > 0
	doc.Payload = nil
	if !refs {
		doc.Files = nil
	}
	for i := range doc.Files {
		doc.Files[i].Preview = ""
	}
	payload, _ := json.Marshal(doc)
	rc.Result = contract.Result{Payload: payload}
	return rc
}

func (b *Broker) deliverBrowserOutput(ctx context.Context, r proposalRecord, rc contract.Receipt) error {
	if !r.BrowserDelivery || rc.State != contract.ReceiptCommitted {
		return nil
	}
	if b.opts.DeliverOutput == nil {
		return ErrUnavailable
	}
	tool, _ := gateway.NamedTool(r.Arguments)
	if err := b.opts.DeliverOutput(ctx, r.Actor, r.Chat, r.ID, r.AddonID, tool, r.ResourceID, rc.Result.Payload); err != nil {
		return ErrUnavailable
	}
	return nil
}

// noteAppliedInChat tells the chat that made a held plain write (no chat
// outputs) that the person confirmed it from the browser. Without it the card
// of that change kept saying it waits, and the model never learned it was made.
// Output tools have their own delivery; a confirmation from a chat turn or a
// messaging chat is recorded by the chats themselves. Best effort: the write is
// made and settled before, and a failure here changes nothing of it.
func (b *Broker) noteAppliedInChat(ctx context.Context, r proposalRecord, rc contract.Receipt) {
	if r.ChatOutputs || !r.Chat.Valid() || rc.State != contract.ReceiptCommitted || b.opts.NoteApplied == nil {
		return
	}
	if _, bound := hostops.BindingOf(ctx); bound || gateway.ChatConfirmed(ctx) || gateway.IsChatTurn(ctx) {
		return
	}
	tool, _ := gateway.NamedTool(r.Arguments)
	_ = b.opts.NoteApplied(context.WithoutCancel(ctx), r.Actor, r.Chat, r.ID, r.AddonID, tool, r.ResourceID, rc.Result.Payload)
}
