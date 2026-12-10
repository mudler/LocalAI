// SPDX-License-Identifier: MIT
package reminders

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// ErrBadReport is a report the add-on must correct: the records cannot keep
// the thing it describes.
var ErrBadReport = errors.New("reminders: the report cannot be kept")

const (
	maxThingsPerResource = 5000
	maxThingsPerAddon    = 20000
	maxTitle             = 140
	// maxResourceID is the longest resource ID of the host, and the size of
	// its column.
	maxResourceID = 64
	// maxRecipient is the size of the column of a user ID.
	maxRecipient = 255
)

// Report is one event of an add-on. Addon and Resource are what the host knows
// of the live call that reported it, never a value the add-on chose; Decl is
// the declaration of the event, and Payload was validated against it.
type Report struct {
	Addon, Resource string
	Decl            contract.EventDeclaration
	Payload         []byte
}

// Ingest turns the reports of add-ons into records. It keeps no state of its
// own, so any frontend may take any report.
type Ingest struct {
	Store Store
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Withdraw takes back the notices of reminders that no longer hold; nil
	// for none.
	Withdraw func(ctx context.Context, marks []Mark) error
	// Moved is told of a known thing whose time or recipients changed; nil
	// for none.
	Moved func(ctx context.Context, id ThingID) error
}

// Apply adds, changes or removes the record of the thing of r. The outcome is
// "", contract.RemindersSkipped or contract.RemindersFull. An event that is
// neither a reminder source nor a removal changes nothing.
func (in *Ingest) Apply(ctx context.Context, r Report) (string, error) {
	removal := r.Decl.Lifecycle == contract.EventDeleted
	if !removal && (r.Decl.Recipients == "" || r.Decl.Anchor == nil) {
		return "", nil
	}
	// A thing with no resource has nobody the host can check, so it is not
	// kept.
	if r.Resource == "" || len(r.Resource) > maxResourceID {
		return contract.RemindersSkipped, nil
	}
	doc, err := triggers.DecodePayload(r.Payload)
	if err != nil {
		return "", fmt.Errorf("%w: the payload is not JSON", ErrBadReport)
	}
	key, ok := triggers.LookupPath(doc, r.Decl.Key)
	switch {
	case !ok || key == "":
		return "", fmt.Errorf("%w: the payload has no %s", ErrBadReport, r.Decl.Key)
	// The bound of the watches, so that one report is not kept here and
	// refused there.
	case len(r.Addon)+1+len(key) > triggers.MaxThingKey:
		return "", fmt.Errorf("%w: the id is too long", ErrBadReport)
	case strings.ContainsFunc(key, unicode.IsControl):
		return "", fmt.Errorf("%w: the id has control characters", ErrBadReport)
	}
	id := ThingID{Addon: r.Addon, Resource: r.Resource, Key: key}
	if removal {
		return "", in.remove(ctx, id)
	}
	t := Thing{ThingID: id, Overdue: r.Decl.Overdue}
	t.At, t.Zone, t.AllDay, t.Following = triggers.ReadAnchor(doc, r.Decl.Anchor)
	if t.At.IsZero() {
		// A thing that lost its time has nothing to remind of.
		return "", in.remove(ctx, id)
	}
	// Only the write is guarded: a removal keeps no content.
	if !privacy.Allows(ctx, privacy.StoreContent) {
		return contract.RemindersSkipped, nil
	}
	if title, ok := triggers.LookupPath(doc, r.Decl.Title); ok {
		t.Title = triggers.OneLine(title, maxTitle)
	}
	if detail, ok := triggers.LookupPath(doc, r.Decl.Detail); ok {
		t.Detail = triggers.OneLine(detail, contract.MaxReminderDetail)
	}
	t.Link = linkOf(r, doc, key)
	t.Recipients = recipientsOf(doc, r.Decl.Recipients)
	return in.put(ctx, t)
}

func (in *Ingest) put(ctx context.Context, t Thing) (string, error) {
	old, known, err := in.Store.Thing(ctx, t.ThingID)
	if err != nil {
		return "", err
	}
	if !known {
		inResource, inAddon, err := in.Store.Count(ctx, t.Addon, t.Resource)
		if err != nil {
			return "", err
		}
		if inResource >= maxThingsPerResource || inAddon >= maxThingsPerAddon {
			return contract.RemindersFull, nil
		}
	}
	var marks []Mark
	if known {
		if marks, err = in.Store.ThingMarks(ctx, t.ThingID); err != nil {
			return "", err
		}
	}
	now := time.Now
	if in.Now != nil {
		now = in.Now
	}
	moved, err := in.Store.PutThing(ctx, t, now())
	if err != nil {
		return "", err
	}
	if !known {
		return "", nil
	}
	// A new time makes every notice of the thing wrong. Otherwise only the
	// people who are no longer recipients lose theirs: people who join, or new
	// words, must not take a notice away from anybody.
	next := t.clean()
	if next.At.Equal(old.At) && next.AllDay == old.AllDay && (!next.AllDay || next.Zone == old.Zone) {
		marks = slices.DeleteFunc(marks, func(m Mark) bool {
			return !slices.Contains(old.Recipients, m.User) || slices.Contains(next.Recipients, m.User)
		})
	}
	in.withdraw(ctx, t.ThingID, marks)
	if moved && in.Moved != nil {
		if err := in.Moved(ctx, t.ThingID); err != nil {
			xlog.Warn("add-on reminder: a moved thing was not handled", "addon", t.Addon, "resource", t.Resource, "error", err)
		}
	}
	return "", nil
}

func (in *Ingest) remove(ctx context.Context, id ThingID) error {
	marks, _, err := in.Store.DeleteThing(ctx, id)
	if err != nil {
		return err
	}
	in.withdraw(ctx, id, marks)
	return nil
}

// withdraw does not fail the report: the record is already right, and a report
// sent again would find no marks to withdraw.
func (in *Ingest) withdraw(ctx context.Context, id ThingID, marks []Mark) {
	if in.Withdraw == nil || len(marks) == 0 {
		return
	}
	if err := in.Withdraw(ctx, marks); err != nil {
		xlog.Warn("add-on reminder notices not withdrawn", "addon", id.Addon, "resource", id.Resource, "error", err)
	}
}

// linkOf is the route of the add-on page that opens the thing, or "" when the
// declaration gives none that a notice can carry.
func linkOf(r Report, doc any, key string) string {
	if r.Decl.Link == "" {
		return ""
	}
	route, ok := contract.ExpandEventLink(r.Decl.Link, key, func(p string) (string, bool) { return triggers.LookupPath(doc, p) })
	if !ok || len("/app/addons/"+url.PathEscape(r.Addon)+"/"+route) > notify.MaxLinkBytes {
		return ""
	}
	return route
}

// recipientsOf reads the user IDs at path: texts only, once each, at most
// contract.MaxReminderRecipients.
func recipientsOf(doc any, path string) []string {
	v, _ := fields.Follow(doc, strings.Split(path, "."))
	list, _ := v.([]any)
	var out []string
	for _, e := range list {
		if len(out) == contract.MaxReminderRecipients {
			break
		}
		if s, ok := e.(string); ok && s != "" && len(s) <= maxRecipient && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
