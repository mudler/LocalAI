// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// A reminder source is an event declaration with recipients: the host can
// remind the people it names of the time of the thing, with no agent and no
// model.

// RemindersFeatureLevel is the feature level of the recipients, detail and
// overdue of capabilities.events[]. A host older than it refuses the manifest
// fields, so an add-on that uses them declares the level.
const RemindersFeatureLevel uint64 = 30

const (
	// MaxReminderRecipients is how many people of one thing the host reminds.
	MaxReminderRecipients = 16
	// MaxReminderDetail bounds the second line of a reminder, in characters.
	MaxReminderDetail = 140
)

// The values of EventsEmitResult.Reminders other than "".
const (
	RemindersSkipped = "skipped" // not stored now; report it again later
	RemindersFull    = "full"    // the bound is reached; do not retry
)

// EventsEmitRequest is the arguments of EventsEmitOp.
type EventsEmitRequest struct {
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	DedupeKey string          `json:"dedupe_key,omitempty"`
	State     bool            `json:"state,omitempty"` // current state: records only
}

// EventsEmitResult is the answer of EventsEmitOp.
type EventsEmitResult struct {
	OK        bool   `json:"ok"`
	Reminders string `json:"reminders,omitempty"` // "", RemindersSkipped, RemindersFull
}

func (d EventDeclaration) usesReminders() bool {
	return d.Recipients != "" || d.Detail != "" || d.Overdue
}

// usesLinkPaths reports whether the link has a placeholder other than {key},
// which an older host would leave in the route as it is.
func (d EventDeclaration) usesLinkPaths() bool {
	return slices.ContainsFunc(linkPlaceholder.FindAllString(d.Link, -1), func(m string) bool {
		name := m[1 : len(m)-1]
		return name != "key" && ValidEventPath(name)
	})
}

// HasReminderSources reports whether an event names the people to remind.
func (c Capabilities) HasReminderSources() bool {
	return slices.ContainsFunc(c.Events, func(d EventDeclaration) bool { return d.Recipients != "" })
}

// validateReminderEvent checks the reminder fields of one declaration.
func validateReminderEvent(d EventDeclaration, c Capabilities) error {
	if d.Recipients == "" {
		if d.usesReminders() {
			return fmt.Errorf("detail and overdue need recipients")
		}
		return nil
	}
	if !ValidEventPath(d.Recipients) {
		return fmt.Errorf("recipients must be a dot path into the payload")
	}
	if d.Detail != "" && !ValidEventPath(d.Detail) {
		return fmt.Errorf("detail must be a dot path into the payload")
	}
	if d.Lifecycle != EventCreated && d.Lifecycle != EventUpdated {
		return fmt.Errorf("recipients need the lifecycle %s or %s", EventCreated, EventUpdated)
	}
	if d.Anchor == nil {
		return fmt.Errorf("recipients need an anchor: a reminder is for a time")
	}
	// The host can only check who may read a thing through a resource of its
	// own.
	if c.Resources == nil {
		return fmt.Errorf("recipients need capabilities.resources")
	}
	return nil
}

var linkPlaceholder = regexp.MustCompile(`\{[^{}]*\}`)

// ExpandEventLink replaces {key} (query-escaped, as before) and {dot.path}
// (a scalar, path-escaped before the first "?" and query-escaped after it,
// where "+", "&" and "=" have a meaning). ok is false when a path is missing or not a scalar.
// It is also false when a value is empty or makes a "." or ".." step in the
// path of the route. lookup reads the scalar at a path and may be nil.
func ExpandEventLink(link, key string, lookup func(string) (string, bool)) (route string, ok bool) {
	ok = true
	expand := func(part string, escape func(string) string) string {
		return linkPlaceholder.ReplaceAllStringFunc(part, func(m string) string {
			name := m[1 : len(m)-1]
			switch {
			case name == "key":
				return url.QueryEscape(key)
			case !ValidEventPath(name):
				return m
			}
			var v string
			found := false
			if lookup != nil {
				v, found = lookup(name)
			}
			if !found || v == "" {
				ok = false
			}
			return escape(v)
		})
	}
	before, query, hasQuery := strings.Cut(link, "?")
	route = expand(before, url.PathEscape)
	if hasQuery {
		route += "?" + expand(query, url.QueryEscape)
	}
	// Escaping leaves dots alone, and a browser would resolve these steps to
	// a page outside the add-on.
	path := route
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	for seg := range strings.SplitSeq(path, "/") {
		if seg == "." || seg == ".." {
			ok = false
		}
	}
	if !ok {
		return "", false
	}
	return route, true
}
