// SPDX-License-Identifier: MIT
package gateway

import (
	"bytes"
	"context"
	"net/http"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A test reminder is sent by the owner: only that process runs the reminders. A
// frontend forwards it with the signed actor, whose own setting it is.
//
// With accounts and one local owner, the settings still belong to accounts. So
// this one call carries the named credential of the person, which each side
// checks against the account store, as publisher management does.

// callReminderTest is the capability of an owner that sends test reminders, and
// the action of the call.
const callReminderTest = "reminder-test"

// reasonReminderTestUnsupported is the 503 reason of an owner without it.
const reasonReminderTestUnsupported = "the add-on owner cannot send a test reminder; upgrade the owner"

// ReminderTestCall names the resource of an add-on to test the reminders of.
type ReminderTestCall struct {
	AddonID  string `json:"addonId"`
	Resource string `json:"resource"`
}

func (c ReminderTestCall) valid() bool {
	return contract.ValidAddonID(c.AddonID) && c.Resource != "" && len(c.Resource) <= 256
}

// ReminderTestResult says what a test reminder reached.
type ReminderTestResult struct {
	Inbox       bool `json:"inbox"`
	Connections int  `json:"connections"`
	// NotSaved means the caller has no saved setting, so nothing was sent.
	NotSaved bool `json:"notSaved,omitempty"`
	// RetryAfterSeconds is set when the caller asked too often.
	RetryAfterSeconds int `json:"retryAfterSeconds,omitempty"`
}

// ReminderTester sends a test reminder to the actor.
type ReminderTester interface {
	TestReminder(ctx context.Context, actor contract.Actor, addonID, resource string) (ReminderTestResult, error)
}

type reminderTestReply struct {
	Data *ReminderTestResult `json:"data"`
}

func (r *reminderTestReply) open() (ReminderTestResult, bool, error) {
	if r.Data == nil {
		return ReminderTestResult{}, false, nil
	}
	return *r.Data, true, nil
}

// TestReminder sends the actor a test reminder of a resource, on the owner.
func (g *Gateway) TestReminder(ctx context.Context, a contract.Actor, addonID, resource string) (ReminderTestResult, error) {
	call := ReminderTestCall{AddonID: addonID, Resource: resource}
	if !call.valid() {
		return ReminderTestResult{}, ErrForbidden
	}
	check := g.revalidate
	if g.reminderPerson(a) {
		check = g.checkReminderPerson
	}
	if e := check(ctx, a); e != nil {
		return ReminderTestResult{}, e
	}
	if g.Forward != nil {
		oc := ownerCall{need: callReminderTest, reason: reasonReminderTestUnsupported, action: callReminderTest, limit: 1 << 10}
		return forward[ReminderTestResult, reminderTestReply](ctx, g.Forward, a, oc, wireRequest{ReminderTest: &call})
	}
	return g.reminderTestLocal(ctx, a, call)
}

func (g *Gateway) reminderTestLocal(ctx context.Context, a contract.Actor, call ReminderTestCall) (ReminderTestResult, error) {
	// The add-on list of a named person on a host with one local owner is
	// checked by the reminders, which send nothing without it.
	var e error
	if g.reminderPerson(a) {
		e = g.checkReminderPerson(ctx, a)
	} else {
		e = g.allowAddon(ctx, a, call.AddonID)
	}
	if e != nil {
		return ReminderTestResult{}, e
	}
	if g.ReminderTester == nil {
		return ReminderTestResult{}, ErrUnavailable
	}
	return g.ReminderTester.TestReminder(ctx, a, call.AddonID, call.Resource)
}

func (g *Gateway) reminderPerson(a contract.Actor) bool {
	return g.ReminderPerson != nil && a.Mode == "named-user"
}

func (g *Gateway) checkReminderPerson(ctx context.Context, a contract.Actor) error {
	return ClassifyCheck(g.ReminderPerson(ctx, a))
}

// forwardedReminderTest says whether a forwarded body is a test reminder and
// nothing else, so the person's check covers nothing more.
func forwardedReminderTest(body []byte) bool {
	var w wireRequest
	return decode(bytes.NewReader(body), &w) == nil && w.ReminderTest != nil && w.exclusive() && w.Request.Action == callReminderTest
}

// reminderTestReply runs a forwarded test on the owner and writes the reply.
func (g *Gateway) reminderTestReply(ctx context.Context, w http.ResponseWriter, a contract.Actor, call ReminderTestCall) {
	out, err := g.reminderTestLocal(ctx, a, call)
	writeReply(w, err, reminderTestReply{Data: &out}, func(error) (any, bool) { return nil, false })
}
