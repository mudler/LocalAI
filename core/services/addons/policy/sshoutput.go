package policy

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Publication runs under the same connection grant as the apply. A failed
// transfer never changes the receipt state or triggers a second execution.
func (b *Broker) publishSSH(ctx context.Context, rt contract.Runtime, chat hostops.Binding, env contract.Envelope, result *contract.Result) {
	outputs := result.Outputs
	result.Outputs = nil
	var doc struct {
		Source    string         `json:"source"`
		Untrusted bool           `json:"untrusted"`
		Data      map[string]any `json:"data"`
	}
	if json.Unmarshal(result.Payload, &doc) != nil || doc.Data == nil {
		return
	}
	for _, o := range outputs {
		if o.Name != "stdout.txt" && o.Name != "stderr.txt" {
			continue
		}
		k := strings.TrimSuffix(o.Name, ".txt")
		doc.Data[k+"SavedBytes"] = 0
		doc.Data[k+"State"] = "unavailable"
		delete(doc.Data, k+"Path")
		reason, partial := doc.Data[k+"Reason"]
		doc.Data[k+"Reason"] = "transfer"
		r, err := rt.OpenOutput(ctx, env, o.Handle)
		if err != nil {
			continue
		}
		if b.opts.SaveOutput != nil && chat.Valid() {
			path, err := b.opts.SaveOutput(ctx, env.Authority.Actor, chat, o, r)
			if err == nil {
				doc.Data[k+"Path"] = path
				doc.Data[k+"SavedBytes"] = o.Size
				doc.Data[k+"State"] = "complete"
				delete(doc.Data, k+"Reason")
				if partial {
					doc.Data[k+"Reason"] = reason
					doc.Data[k+"State"] = "partial"
				}
			}
		}
		_ = r.Close()
	}
	result.Payload, _ = json.Marshal(doc)
}

// Only the live confirmation, delivered to its original chat, may carry
// remote text. A replay may return published references but never the preview.
func sshDelivery(ctx context.Context, r proposalRecord, rc contract.Receipt, live bool) contract.Receipt {
	if r.AddonID != "ssh" {
		return rc
	}
	b, ok := hostops.BindingOf(ctx)
	bound := ok && b == r.Chat
	if live && bound {
		return rc
	}
	return sshReceiptFacts(rc, bound)
}

// Store execution facts and verified references, not an arbitrary payload.
// The unbound management view omits even the workspace references.
func sshReceiptFacts(rc contract.Receipt, refs bool) contract.Receipt {
	var doc struct {
		Data struct {
			ExitCode                                                                     *int
			TimedOut, Cancelled                                                          bool
			StdoutPath, StderrPath, StdoutState, StderrState, StdoutReason, StderrReason string
			StdoutSavedBytes, StderrSavedBytes                                           int64
		}
	}
	_ = json.Unmarshal(rc.Result.Payload, &doc)
	v := doc.Data
	d := map[string]any{"exitCode": v.ExitCode, "timedOut": v.TimedOut, "cancelled": v.Cancelled}
	for i, k := range []string{"stdout", "stderr"} {
		p := []string{v.StdoutPath, v.StderrPath}[i]
		state := []string{v.StdoutState, v.StderrState}[i]
		n := int64(0)
		if refs && p != "" {
			d[k+"Path"] = p
			n = []int64{v.StdoutSavedBytes, v.StderrSavedBytes}[i]
			if state != "partial" {
				state = "complete"
			}
		} else if state != "empty" {
			state = "unavailable"
		}
		d[k+"State"] = state
		d[k+"SavedBytes"] = n
		switch reason := []string{v.StdoutReason, v.StderrReason}[i]; reason {
		case "quota", "transfer", "interrupted", "cancelled":
			d[k+"Reason"] = reason
		}
	}
	payload, _ := json.Marshal(map[string]any{"source": "ssh", "untrusted": true, "data": d})
	rc.Result = contract.Result{Payload: payload}
	return rc
}

func (b *Broker) deliverBrowserSSH(ctx context.Context, r proposalRecord, rc contract.Receipt) error {
	if !r.BrowserDelivery || rc.State != contract.ReceiptCommitted {
		return nil
	}
	if b.opts.DeliverSSH == nil {
		return ErrUnavailable
	}
	if err := b.opts.DeliverSSH(ctx, r.Actor, r.Chat, r.ID, rc.Result.Payload); err != nil {
		return ErrUnavailable
	}
	return nil
}
