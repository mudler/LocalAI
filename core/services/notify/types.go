// Package notify keeps the inbox of a user: one row for each thing that
// happened while its owner was elsewhere, such as a trigger run that ended, a
// connector that needs the owner, or an update or an operation of LocalAI
// itself. A notification belongs to one user.
//
// Most rows are plain: Add stores one and the store trims them by count and
// age. A keyed row (Upsert) is the exception: a principal has one row for a
// key, which is edited in place, and a set row (one with ids) is never
// trimmed.
//
// Two stores exist: NewJSON (a file under a data directory, or memory) and
// NewGORM (SQLite or PostgreSQL). notifytest.Run checks both. The Service adds
// live delivery on top: every frontend hears every new notification, so a
// client connected to one frontend sees what another frontend stored.
package notify

import (
	"context"
	"errors"
	"time"
)

// Kinds of notification.
const (
	KindRunEnded       = "run_ended"       // a run finished
	KindRunFailed      = "run_failed"      // a run failed or was skipped
	KindNeedsAttention = "needs_attention" // something needs the owner, such as a trigger switched off
)

// Sources of a notification: what sent it. The inbox draws a different icon
// for each one. A row stored before sources existed has none.
const (
	SourceTrigger   = "trigger"   // a trigger and its runs
	SourceConnector = "connector" // a connector, such as a mail or chat account
	SourceSystem    = "system"    // LocalAI itself, such as the conversion of old data
	SourceAddon     = "addon"     // an add-on, for the person who allowed it
)

// Statuses of a notification.
const (
	StatusOK     = "ok"
	StatusFailed = "failed"
)

// Limits. A user keeps at most MaxPerUser notifications, none older than MaxAge
// when the newest one was added. Rows with an Origin are counted apart: a user
// keeps at most MaxPerOrigin of each origin, and they take no place of the
// MaxPerUser, so one origin can push out only its own rows.
const (
	MaxPerUser   = 500
	MaxPerOrigin = 20
	MaxAge       = 90 * 24 * time.Hour
	// MaxListed is the most that one list request returns. The rows of origins
	// are kept on top of the MaxPerUser, so a list that stopped there would
	// hide the host's oldest rows: this leaves room for 50 full origins.
	MaxListed = MaxPerUser + 50*MaxPerOrigin

	MaxTitleRunes = 140
	MaxBodyRunes  = 320
	MaxLinkBytes  = 300
)

// ErrNotFound means a push subscription does not exist.
var ErrNotFound = errors.New("notify: not found")

// AnonymousPrincipal owns the notifications when authentication is off: the
// person at the keyboard is the only user, and a store needs a non-empty owner.
const AnonymousPrincipal = "anonymous"

// Notification is one row of the inbox.
type Notification struct {
	ID        int64  `json:"id"`
	Principal string `json:"-"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	// Source is what sent it: SourceTrigger, SourceConnector, SourceSystem or
	// SourceAddon.
	Source string `json:"source,omitempty"`
	// Origin is the add-on that wrote the row, empty for the host's own rows.
	// It sets the budget the row is counted in (MaxPerOrigin). Not sent to
	// clients.
	Origin string `json:"-"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	// Link is the in-app path that opens the thing, for example /app/chats/<id>.
	Link    string    `json:"link"`
	Read    bool      `json:"read"`
	Created time.Time `json:"created"`
	// Code names a kind of item that the UI words itself from Params, in the
	// language of the person. Title and Body stay in English: they are the
	// fallback, and the text of browser push and Telegram. Empty on the items
	// of triggers, connectors and the conversion.
	Code   string         `json:"code,omitempty"`
	Params map[string]any `json:"params,omitempty"`
	// Key makes the item keyed: a principal has at most one row for a key, and
	// Upsert edits it in place. Keyed rows are not sent to clients.
	Key string `json:"-"`
	// Ids is the set a keyed row shows (see Upsert). A row with ids is a
	// set row: it is never trimmed by count or age, because it is edited in
	// place and removed when its set is empty.
	Ids []string `json:"-"`
	// Hidden is set when the person deleted a keyed row. The row stays so the
	// key and its ids are not forgotten; lists and counts skip it.
	Hidden bool `json:"-"`
	// Op is set only on a live signal that the inbox changed (OpChanged), not
	// on a stored row. Clients that hear it read the list again.
	Op string `json:"op,omitempty"`
	// ToChat asks for a new item of a trigger to go to the notification chats
	// of the owner's connections too. It is not stored: only the OnAdd hooks
	// read it. A run result does not set it: the delivery route of the trigger
	// says which connection gets a result. The one exception is a timer that
	// the person set from a chat and that has no route.
	ToChat bool `json:"-"`
}

// Sticky reports whether the row is a set row, which no trim removes.
func (n Notification) Sticky() bool { return n.Key != "" && len(n.Ids) > 0 }

// OpChanged is the live signal that notifications were read or removed.
const OpChanged = "changed"

// Store is the storage of notifications.
type Store interface {
	// Add stores n (its ID is ignored), gives it an ID that grows with each
	// call, and trims the principal's rows to MaxAge counted back from
	// n.Created, and to MaxPerUser, or for a row with an Origin the rows of
	// that origin to MaxPerOrigin, in the same step.
	Add(ctx context.Context, n Notification) (int64, error)
	// List returns the principal's notifications, newest first. A limit of zero
	// or less means no limit.
	List(ctx context.Context, principal string, unreadOnly bool, limit int) ([]Notification, error)
	// Count returns the number of unread notifications.
	Count(ctx context.Context, principal string) (int, error)
	// MarkRead marks the named notifications read. Another user's ids are ignored.
	MarkRead(ctx context.Context, principal string, ids []int64) error
	// MarkChatRead marks every notification with this link read.
	MarkChatRead(ctx context.Context, principal, link string) error
	MarkAllRead(ctx context.Context, principal string) error
	// Delete removes the named notifications. Another user's ids are ignored.
	Delete(ctx context.Context, principal string, ids []int64) error
	// DeleteAll removes every notification of the principal, or with readOnly
	// only the read ones. It returns how many it removed.
	DeleteAll(ctx context.Context, principal string, readOnly bool) (int, error)
	// Upsert stores a keyed notification (n.Key is required) by the rules of
	// Decide, in one step. It returns the row as stored and what happened. The
	// delete methods hide a keyed row instead of removing it, and lists and
	// counts skip hidden rows.
	Upsert(ctx context.Context, n Notification, mode UpsertMode) (Notification, UpsertResult, error)
	// Origins lists the origins that have rows.
	Origins(ctx context.Context) ([]string, error)
	// DeleteOrigin removes every row of the origin, of every principal.
	DeleteOrigin(ctx context.Context, origin string) error
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Clean cuts a notification's text to its limits.
func Clean(n Notification) Notification {
	n.Title = cutRunes(n.Title, MaxTitleRunes)
	n.Body = cutRunes(n.Body, MaxBodyRunes)
	if len(n.Link) > MaxLinkBytes {
		n.Link = ""
	}
	return n
}
