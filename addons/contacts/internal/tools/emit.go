// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/addons/contacts/internal/store"
)

// The event types of the contact book. The manifest declares them under
// capabilities.events, with the fields of the payload.
const (
	EventCreated = "contacts.contact.created"
	EventUpdated = "contacts.contact.updated"
	EventDeleted = "contacts.contact.deleted"
)

// Emitter reports a change of the book to the host (the events.emit host
// operation) for the live call operationID.
type Emitter interface {
	Emit(ctx context.Context, operationID, typ string, payload any, dedupe string) error
}

// contactPayload is what the host and the automations read of a changed
// contact. A removal carries the ID and the name only.
type contactPayload struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Org      string        `json:"organisation,omitempty"`
	Emails   []store.Entry `json:"emails,omitempty"`
	Phones   []store.Entry `json:"phones,omitempty"`
	Birthday string        `json:"birthday,omitempty"`
	Address  string        `json:"address,omitempty"`
	Notes    string        `json:"notes,omitempty"`
}

// emit reports one change. A failure is logged and never fails the change:
// the book is the owner's data.
func (r *Runtime) emit(ctx context.Context, operationID, typ string, c store.Contact) {
	if r.Events == nil || operationID == "" {
		return
	}
	p := contactPayload{ID: c.ID, Name: c.Name}
	if typ != EventDeleted {
		p.Org, p.Emails, p.Phones, p.Birthday, p.Address, p.Notes = c.Org, c.Emails, c.Phones, c.Birthday, c.Address, c.Notes
	}
	payload := map[string]any{"contact": p}
	// Two changes in the same second differ in what they hold.
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	dedupe := c.ID + "@" + typ + "@" + c.Updated + "@" + hex.EncodeToString(sum[:8])
	if err := r.Events.Emit(ctx, operationID, typ, payload, dedupe); err != nil {
		xlog.Debug("contacts: the change was not reported", "type", typ, "error", err)
	}
}
