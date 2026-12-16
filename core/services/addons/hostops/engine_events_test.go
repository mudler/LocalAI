// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/privacy"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeEvents struct {
	calls     []EmitCall
	reminders string
	err       error
}

func (f *fakeEvents) Emit(_ context.Context, c EmitCall) (string, error) {
	f.calls = append(f.calls, c)
	return f.reminders, f.err
}

var _ = Describe("events.emit", func() {
	var (
		f    *fixture
		host *fakeEvents
	)
	BeforeEach(func() {
		host = &fakeEvents{}
		f = &fixture{inflight: NewInFlight(), seen: &Call{}}
		f.b = New(f.inflight, func(_, feature string) bool { return feature == "addons" }, contract.DefaultLimits())
		Expect(RegisterEvents(f.b, host)).To(Succeed())
		f.h = f.b.Handler("notes", "secret", []string{"events."})
	})
	live := func(op string, actor contract.Actor) {
		e := env("notes", op, "read", time.Now().Add(time.Minute))
		e.Authority.Actor = actor
		DeferCleanup(f.inflight.Begin(e))
	}
	owner := contract.Actor{UserID: "owner-1", CredentialID: "c1", Mode: "named-user"}

	It("hands the event to the host with the owner and credential of the live call", func() {
		live("op1", owner)
		code, out := f.call("secret", "op1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7","name":"Report"},"dedupe_key":"k1"}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(host.calls).To(HaveLen(1))
		c := host.calls[0]
		Expect(c.AddonID).To(Equal("notes"))
		Expect(c.OwnerID).To(Equal("owner-1"))
		Expect(c.CredentialID).To(Equal("c1"))
		Expect(c.Type).To(Equal("notes.item.created"))
		Expect(c.DedupeKey).To(Equal("k1"))
		Expect(string(c.Payload)).To(Equal(`{"id":"7","name":"Report"}`))
	})

	It("lets a paired client's call report a change", func() {
		live("op1", contract.Actor{UserID: "owner-1", CredentialID: contract.ClientCredentialPrefix + "k9", Mode: "named-user"})
		code, _ := f.call("secret", "op1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusOK))
		Expect(host.calls[0].CredentialID).To(Equal(contract.ClientCredentialPrefix + "k9"))
	})

	It("refuses an argument that tries to name who made the change, and a bad payload", func() {
		live("op1", owner)
		for _, body := range []string{
			`{"type":"notes.item.created","payload":{"id":"7"},"actor":"owner"}`,
			`{"type":"notes.item.created","payload":{"id":"7"},"user":"bob"}`,
			`{"type":"","payload":{"id":"7"}}`,
			`{"type":"notes.item.created","payload":[1,2]}`,
			`{"type":"notes.item.created","payload":"text"}`,
			`{"type":"notes.item.created"}`,
			`{"type":"notes.item.created","payload":{"id":"7"},"dedupe_key":"a` + "\\u0001" + `"}`,
		} {
			code, _ := f.call("secret", "op1", "events.emit", body)
			Expect(code).To(Equal(http.StatusBadRequest), body)
		}
		Expect(host.calls).To(BeEmpty())
	})

	It("refuses a payload larger than 256 KiB", func() {
		live("op1", owner)
		big := strings.Repeat("x", contract.MaxEventPayload)
		code, _ := f.call("secret", "op1", "events.emit", fmt.Sprintf(`{"type":"notes.item.created","payload":{"t":%q}}`, big))
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(host.calls).To(BeEmpty())
	})

	It("passes a refusal of the host back as a bad request", func() {
		live("op1", owner)
		host.err = fmt.Errorf("%w: the add-on does not declare this event", ErrBadRequest)
		code, _ := f.call("secret", "op1", "events.emit", `{"type":"notes.item.gone","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusBadRequest))
	})

	It("gives an event emitted in a call the chain of reactions the host recorded for it", func() {
		e := env("notes", "op1", "read", time.Now().Add(time.Minute))
		e.Authority.Actor = owner
		chain := contract.EventChain{Trace: "ev-first", Hops: 3}
		DeferCleanup(f.inflight.BeginRuntimeChain(e, Binding{}, false, "inc", chain, privacy.Normal))
		code, out := f.call("secret", "op1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(host.calls).To(HaveLen(1))
		Expect(host.calls[0].Chain).To(Equal(chain))
		Expect(host.calls[0].Mode).To(Equal("named-user"))
	})

	It("lets an add-on that handles a delivered event report under it, one hop further, and do nothing else", func() {
		Expect(f.b.Register(Spec{Op: "notes.other", Scope: "read", Feature: "chats", Handler: func(context.Context, Call) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		}})).To(Succeed())
		f.h = f.b.Handler("notes", "secret", []string{"events.", "notes."})
		e := env("notes", "deliver-1", "read", time.Now().Add(time.Minute))
		e.Authority.Actor = owner
		end, err := f.inflight.BeginDelivery(e, "inc", contract.EventChain{Trace: "ev-first", Hops: 2}, privacy.Normal)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(end)
		code, out := f.call("secret", "deliver-1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(host.calls[0].Chain).To(Equal(contract.EventChain{Trace: "ev-first", Hops: 2}))
		code, _ = f.call("secret", "deliver-1", "notes.other", `{}`)
		Expect(code).To(Equal(http.StatusForbidden))
		// The operation is the host's: it cannot be taken twice, or leased.
		_, err = f.inflight.BeginDelivery(e, "inc", contract.EventChain{Trace: "ev-first", Hops: 1}, privacy.Normal)
		Expect(err).To(HaveOccurred())
		Expect(f.inflight.Lease("notes", "deliver-1", "inc", "job", time.Now().Add(time.Minute))).NotTo(Succeed())
		end()
		code, _ = f.call("secret", "deliver-1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusForbidden), "the delivery ended")
	})

	It("does not take a request whose operation ID another chain shares", func() {
		e := env("notes", "op1", "read", time.Now().Add(time.Minute))
		e.Authority.Actor = owner
		DeferCleanup(f.inflight.BeginRuntimeChain(e, Binding{}, false, "inc", contract.EventChain{Trace: "ev-first", Hops: 5}, privacy.Normal))
		DeferCleanup(f.inflight.BeginRuntimeChain(e, Binding{}, false, "inc", contract.EventChain{}, privacy.Normal))
		code, _ := f.call("secret", "op1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(host.calls).To(BeEmpty())
	})

	It("takes the resource of the live call, and only from there", func() {
		e := env("notes", "op1", "read", time.Now().Add(time.Minute))
		e.Authority.Actor = owner
		e.Request.ResourceID = "r1"
		DeferCleanup(f.inflight.Begin(e))
		code, out := f.call("secret", "op1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"},"state":true}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(host.calls[0].ResourceID).To(Equal("r1"))
		Expect(host.calls[0].State).To(BeTrue())
		for _, body := range []string{
			`{"type":"notes.item.created","payload":{"id":"7"},"resourceId":"r2"}`,
			`{"type":"notes.item.created","payload":{"id":"7"},"resource":"r2"}`,
		} {
			code, _ = f.call("secret", "op1", "events.emit", body)
			Expect(code).To(Equal(http.StatusBadRequest), body)
		}
		Expect(host.calls).To(HaveLen(1))
	})

	It("takes no resource from an action, whose key stands for its chat", func() {
		e := env("notes", "op1", "act", time.Now().Add(time.Minute))
		e.Authority.Actor = owner
		e.Request.ResourceID = "c-0123"
		DeferCleanup(f.inflight.Begin(e))
		code, out := f.call("secret", "op1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(host.calls[0].ResourceID).To(BeEmpty())
	})

	It("answers what became of the reminder", func() {
		live("op1", owner)
		body := `{"type":"notes.item.created","payload":{"id":"7"}}`
		_, out := f.call("secret", "op1", "events.emit", body)
		Expect(string(out.Result)).To(MatchJSON(`{"ok":true}`))
		host.reminders = contract.RemindersFull
		_, out = f.call("secret", "op1", "events.emit", body)
		Expect(string(out.Result)).To(MatchJSON(`{"ok":true,"reminders":"full"}`))
	})

	It("needs a live call", func() {
		code, _ := f.call("secret", "nope", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(host.calls).To(BeEmpty())
	})
})
