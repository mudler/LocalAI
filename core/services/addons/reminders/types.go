// SPDX-License-Identifier: MIT

// Package reminders reminds people of the timed things that add-ons report,
// with no model. It keeps the things, what each person chose per resource, and
// a mark for every reminder that was claimed.
//
// Authority: shared by all frontends and the add-on owner (the account
// database). Without an account database there is one local file. The store
// never falls back to a local copy when the database is down.
package reminders

import "time"

// ThingID names a thing. Key is unique only inside one resource of one add-on.
type ThingID struct {
	Addon    string `json:"addon"`
	Resource string `json:"resource"`
	Key      string `json:"key"`
}

// ResourceRef names a resource of an add-on.
type ResourceRef struct{ Addon, Resource string }

// Thing is a timed thing as the add-on last reported it.
type Thing struct {
	ThingID
	At        time.Time   `json:"at"`
	Following []time.Time `json:"following,omitempty"`
	Zone      string      `json:"zone,omitempty"`
	AllDay    bool        `json:"allDay,omitempty"`
	Overdue   bool        `json:"overdue,omitempty"`
	Title     string      `json:"title"`
	Detail    string      `json:"detail,omitempty"`
	// Link is the route of the add-on page that opens the thing.
	Link       string   `json:"link,omitempty"`
	Recipients []string `json:"recipients,omitempty"`
	// Since is the last change of time or recipients. The store sets it.
	Since time.Time `json:"since"`
}

// Setting is what a person chose for one resource of an add-on.
type Setting struct {
	// User is the delegation owner name.
	User      string `json:"user"`
	Addon     string `json:"addon"`
	Resource  string `json:"resource"`
	Saved     bool   `json:"saved,omitempty"`
	Dismissed bool   `json:"dismissed,omitempty"`
	AtTime    bool   `json:"atTime,omitempty"`
	// LeadMinutes is how long ahead to remind: 0 for none, at most 10080.
	LeadMinutes int  `json:"leadMinutes,omitempty"`
	Summary     bool `json:"summary,omitempty"`
	// SummaryAt is "HH:MM".
	SummaryAt    string    `json:"summaryAt,omitempty"`
	Zone         string    `json:"zone,omitempty"`
	Language     string    `json:"language,omitempty"`
	ResourceName string    `json:"resourceName,omitempty"`
	SavedAt      time.Time `json:"savedAt"`
}

// MarkKind is which reminder of a thing a mark stands for.
type MarkKind string

const (
	MarkAt      MarkKind = "at"
	MarkAhead   MarkKind = "ahead"
	MarkAgain   MarkKind = "again"
	MarkSummary MarkKind = "summary"
	MarkOverdue MarkKind = "overdue"
	// MarkGroup remembers a grouped notice, so that it can be withdrawn. Like
	// a summary mark it names no thing: its Key is empty.
	MarkGroup MarkKind = "group"
	// MarkPast stands for the notice of an occurrence that a thing has rolled
	// past. It only serves to withdraw that notice.
	MarkPast MarkKind = "past"
)

// Mark records that one reminder was claimed, so that it is never sent twice.
type Mark struct {
	// Token is random, 20 characters, and names the chat buttons.
	Token string `json:"token"`
	ThingID
	User string    `json:"user"`
	Kind MarkKind  `json:"kind"`
	Due  time.Time `json:"due"`
	// Again is when the person asked to be reminded once more.
	Again time.Time `json:"again"`
	// Told are the connections that got a message with buttons for this mark,
	// at ToldAt. A reply word answers only such a message.
	Told   []string  `json:"told,omitempty"`
	ToldAt time.Time `json:"toldAt"`
}
