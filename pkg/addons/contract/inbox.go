// SPDX-License-Identifier: MIT
package contract

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// InboxPostOp adds, updates or withdraws a notification in the LocalAI inbox
// of the delegating person. It is a delegated operation.
const InboxPostOp = "inbox.post"

// InboxFeatureLevel is the feature level of InboxPostOp, with
// DelegationView.Inbox. It adds no manifest field. An add-on that cannot work
// without it declares the level, so an older host refuses to install it. An
// add-on that works with both asks DelegationView.SupportsInbox.
const InboxFeatureLevel uint64 = 26

// Limits of an inbox notification. The title and body are the limits of every
// row of the inbox.
const (
	MaxInboxTitle = 140
	MaxInboxBody  = 320
	MaxInboxKey   = 64
	MaxInboxPage  = 256
)

// The statuses of an inbox notification.
const (
	// InboxStatusOK is something that ended well, or plain news.
	InboxStatusOK = "ok"
	// InboxStatusFailed is something that failed.
	InboxStatusFailed = "failed"
	// InboxStatusAttention is something that waits for the person.
	InboxStatusAttention = "attention"
)

// The outcomes of InboxPostOp.
const (
	// InboxCreated: a new notification, announced.
	InboxCreated = "created"
	// InboxRenewed: the notification of the key came back as new, unread and
	// announced, because the status changed or Announce was set.
	InboxRenewed = "renewed"
	// InboxUpdated: the notification of the key changed in place, quietly.
	InboxUpdated = "updated"
	// InboxUnchanged: nothing differs, or there was nothing to withdraw.
	InboxUnchanged = "unchanged"
	// InboxWithdrawn: the notification of the key was removed.
	InboxWithdrawn = "withdrawn"
)

// InboxPostRequest is the argument object of InboxPostOp.
type InboxPostRequest struct {
	// Delegation may be left out during a request of the person.
	Delegation string `json:"delegation,omitempty"`
	// Key names the notification, so a later call updates or withdraws it.
	// Without a key every call adds one.
	Key string `json:"key,omitempty"`
	// Title is one line of plain text, and Body is plain text.
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	// Status is one of the InboxStatus values, ok when left out.
	Status string `json:"status,omitempty"`
	// Page is where a click goes: a page of the add-on's own
	// capabilities.ui.pages, with an optional path below it and query, such as
	// "runs/42?tab=log". It is not a URL. The host builds the address.
	Page string `json:"page,omitempty"`
	// Announce brings the notification of Key back as new even when its
	// status did not change.
	Announce bool `json:"announce,omitempty"`
	// Withdraw removes the notification of Key. It takes no other field but
	// Delegation.
	Withdraw bool `json:"withdraw,omitempty"`
}

// InboxPostResult is the result of InboxPostOp.
type InboxPostResult struct {
	Delegation string `json:"delegation"`
	Outcome    string `json:"outcome"`
}

var (
	inboxKey = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	// A segment cannot be "." or "..", and holds no percent sign, so no
	// browser or router can read it as a step up.
	inboxPagePath  = regexp.MustCompile(`^[A-Za-z0-9_~-][A-Za-z0-9._~-]*(/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)*$`)
	inboxPageQuery = regexp.MustCompile(`^[A-Za-z0-9._~=&%+,:-]*$`)
)

// Validate checks the shape of a request and fills the default status. The
// host also checks that Page is a page of the add-on.
func (r *InboxPostRequest) Validate() error {
	if r.Delegation != "" && !ValidDelegationID(r.Delegation) {
		return errors.New("delegation")
	}
	if r.Key != "" && (len(r.Key) > MaxInboxKey || !inboxKey.MatchString(r.Key)) {
		return fmt.Errorf("key must be 1 to %d letters, digits, '.', '_' or '-'", MaxInboxKey)
	}
	if r.Withdraw {
		if r.Key == "" || r.Title != "" || r.Body != "" || r.Status != "" || r.Page != "" || r.Announce {
			return errors.New("withdraw takes a key and nothing else")
		}
		return nil
	}
	if r.Announce && r.Key == "" {
		return errors.New("announce needs a key")
	}
	if !inboxText(r.Title, MaxInboxTitle, false) {
		return fmt.Errorf("title must be one line of 1 to %d characters without control characters", MaxInboxTitle)
	}
	if r.Body != "" && !inboxText(r.Body, MaxInboxBody, true) {
		return fmt.Errorf("body must be at most %d characters without control characters", MaxInboxBody)
	}
	switch r.Status {
	case "":
		r.Status = InboxStatusOK
	case InboxStatusOK, InboxStatusFailed, InboxStatusAttention:
	default:
		return errors.New("status must be ok, failed or attention")
	}
	if r.Page != "" {
		path, query, _ := strings.Cut(r.Page, "?")
		if len(r.Page) > MaxInboxPage || !inboxPagePath.MatchString(path) || !inboxPageQuery.MatchString(query) {
			return errors.New("page must be a page of the add-on, with an optional path and query, not a URL")
		}
	}
	return nil
}

// inboxText is text that hides nothing from the person who reads it: no
// control or format character, but line breaks and tabs when lines is set.
func inboxText(s string, limit int, lines bool) bool {
	n := utf8.RuneCountInString(s)
	if !utf8.ValidString(s) || n > limit || strings.TrimSpace(s) == "" {
		return false
	}
	for _, c := range s {
		if lines && (c == '\n' || c == '\t') {
			continue
		}
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) || unicode.Is(unicode.Zl, c) || unicode.Is(unicode.Zp, c) {
			return false
		}
	}
	return true
}
