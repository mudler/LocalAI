// SPDX-License-Identifier: MIT

// Package delegations keeps what a person delegated to an add-on: one
// connector binding of theirs that the add-on may write to, and one model it
// may run for them. It also keeps the actions of the messages that add-ons
// sent through a delegation, until a sender answers one and the add-on reads
// the answer.
//
// Authority: per person, shared by all frontends and the add-on owner (the
// account database), so a choice made through one frontend is read where the
// add-on runs, and a tap handled by the frontend that polls a binding is read
// by the add-on owner. Without an account database there is one local owner
// and one file. The store never falls back to a local copy when the database
// is down.
package delegations

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"strings"
	"time"
)

// Delegation is the choice of one person for one add-on. Binding and Model
// may each be empty. ID is random; it changes when the person clears the
// choice and makes it again, so an add-on that kept the old ID loses it.
type Delegation struct {
	ID        string    `gorm:"primaryKey;size:32" json:"id"`
	UserID    string    `gorm:"size:64;uniqueIndex:idx_addon_delegation_owner" json:"userId"`
	AddonID   string    `gorm:"size:64;uniqueIndex:idx_addon_delegation_owner" json:"addonId"`
	Binding   string    `gorm:"size:64" json:"binding"`
	Model     string    `gorm:"size:255" json:"model"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (Delegation) TableName() string { return "addon_delegations" }

// Action is one action of a message an add-on sent. The actions of one
// message share Notification, and one answer consumes them all. The answered
// one gets Via and the sender; the add-on reads it once (DeliveredAt).
type Action struct {
	Token          string `gorm:"primaryKey;size:40"`
	Notification   string `gorm:"size:40;index"`
	AddonID        string `gorm:"size:64;index"`
	Delegation     string `gorm:"size:32"`
	UserID         string `gorm:"size:64"`
	Binding        string `gorm:"size:64;index:idx_addon_action_chat"`
	Chat           string `gorm:"size:255;index:idx_addon_action_chat"`
	Thread         string `gorm:"size:255"`
	Action         string `gorm:"size:32"`
	Label          string `gorm:"size:160"`
	Word           string `gorm:"size:160"`
	CreatedAt      time.Time
	ExpiresAt      time.Time `gorm:"index"`
	ConsumedAt     *time.Time
	Via            string `gorm:"size:16"`
	SenderID       string `gorm:"size:255"`
	SenderName     string `gorm:"size:255"`
	SenderUsername string `gorm:"size:255"`
	DeliveredAt    *time.Time
}

func (Action) TableName() string { return "addon_notify_actions" }

// Sender is who answered an action.
type Sender struct{ ID, Name, Username string }

// Errors of the store.
var (
	// ErrUnavailable means the store could not answer.
	ErrUnavailable = errors.New("delegations are unavailable")
	// ErrNotFound means there is no such record.
	ErrNotFound = errors.New("no such delegation")
)

// Store keeps the delegations and the actions. Every method is safe for
// concurrent use; the gorm store is also safe across processes.
type Store interface {
	// Get returns the delegation of a person for an add-on.
	Get(ctx context.Context, userID, addonID string) (Delegation, bool, error)
	// ByID returns a delegation by its ID.
	ByID(ctx context.Context, id string) (Delegation, bool, error)
	// Put sets the binding and the model of the person's delegation for the
	// add-on, and keeps its ID when one exists.
	Put(ctx context.Context, userID, addonID, binding, model string, now time.Time) (Delegation, error)
	// Delete removes it. Deleting nothing is not an error.
	Delete(ctx context.Context, userID, addonID string) error
	// AddActions stores the actions of one message.
	AddActions(ctx context.Context, actions []Action) error
	// ActionByToken returns one action.
	ActionByToken(ctx context.Context, token string) (Action, bool, error)
	// LatestByWord returns the action, among the unanswered and unexpired
	// actions sent to this chat of the binding, whose word is word, from the
	// newest message that has one.
	LatestByWord(ctx context.Context, binding, chat, word string, now time.Time) (Action, bool, error)
	// Consume marks the message of the action answered, and the action as
	// the answer. It is false when the message was answered already or the
	// action expired: only one answer counts, whichever frontend took it.
	Consume(ctx context.Context, token string, s Sender, via string, now time.Time) (bool, error)
	// Deliver returns the answered actions of an add-on that it has not read
	// yet, oldest first, and marks them read. Each is returned once.
	Deliver(ctx context.Context, addonID string, limit int, now time.Time) ([]Action, error)
	// Sweep removes actions that expired a day ago, and read answers.
	Sweep(ctx context.Context, now time.Time) error
}

// sweepAfter is how long an expired action stays, so that a late tap gets
// "no longer available" instead of silence.
const sweepAfter = 24 * time.Hour

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.ToLower(b32.EncodeToString(b))
}

// NewID returns a new delegation ID: "dlg_" and 20 base32 letters.
func NewID() string { return "dlg_" + random(13)[:20] }

// NewToken returns a new random token for an action or a message.
func NewToken() string { return random(15) }
