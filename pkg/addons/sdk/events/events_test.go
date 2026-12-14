// SPDX-License-Identifier: MIT
package events_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
	"github.com/mudler/LocalAI/pkg/addons/sdk/idle"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func en(s string) contract.Localized { return contract.Localized{Text: s} }

// decls are the events of a made-up add-on "inbox": one emitted, one watched
// with a folder from describe and dynamic fields.
func decls() []contract.EventDeclaration {
	return []contract.EventDeclaration{
		{Type: "inbox.note.created", Lifecycle: contract.EventCreated, Key: "note.id", Title: "note.title", Label: en("A note is added"), FieldsVersion: 1,
			Fields: []contract.EventField{{Path: "note.id", Type: contract.FieldText, Label: en("ID")}, {Path: "note.words", Type: contract.FieldNumber, Label: en("Words")}}},
		{Type: "inbox.message.received", Lifecycle: contract.EventOccurred, Label: en("A message arrives"), FieldsVersion: 1, Detect: contract.DetectWatch,
			DynamicFields: true, Setup: []contract.EventSetup{{Name: "folder", Type: contract.SetupChoice, Label: en("Folder"), From: contract.SetupFromDescribe}},
			Fields: []contract.EventField{{Path: "subject", Type: contract.FieldText, Label: en("Subject")}}},
	}
}

type hostCall struct {
	op, operationID string
	args            json.RawMessage
}

type fakeHost struct {
	calls []hostCall
	// answer is what the host replies with, empty for nothing.
	answer string
}

func (h *fakeHost) Do(_ context.Context, operationID, op string, args, out any) error {
	raw, _ := json.Marshal(args)
	h.calls = append(h.calls, hostCall{op: op, operationID: operationID, args: raw})
	if h.answer != "" && out != nil {
		return json.Unmarshal([]byte(h.answer), out)
	}
	return nil
}

// source is a mailbox of numbered messages; the cursor is the count seen.
type source struct {
	n    int
	fail error
}

func (s *source) watch() events.Source {
	return events.Source{
		Current: func(context.Context, contract.EventsRequest) (string, error) { return events.EncodeCursor(s.n) },
		Poll: func(_ context.Context, _ contract.EventsRequest, cursor string) (events.Batch, error) {
			if s.fail != nil {
				return events.Batch{}, s.fail
			}
			var seen int
			if err := events.DecodeCursor(cursor, &seen); err != nil {
				return events.Batch{}, err
			}
			var b events.Batch
			for i := seen + 1; i <= s.n; i++ {
				c, _ := events.EncodeCursor(i)
				b.Events = append(b.Events, events.Event{Payload: map[string]any{"subject": fmt.Sprintf("m%d", i)}, DedupeKey: fmt.Sprint(i), Cursor: c})
			}
			b.Cursor, _ = events.EncodeCursor(s.n)
			return b, nil
		},
		Describe: func(context.Context, contract.EventsRequest) (contract.EventsResponse, error) {
			return contract.EventsResponse{Fields: []contract.EventField{{Path: "columns.status", Type: contract.FieldText, Label: en("Status")}},
				Choices: map[string][]contract.EventChoice{"folder": {{ID: "inbox", Label: en("Inbox")}}}}, nil
		},
	}
}

var _ = Describe("Emitter", func() {
	It("sends a thing as current state and returns what the host did with its reminders", func() {
		h := &fakeHost{answer: `{"ok":true,"reminders":"full"}`}
		e := events.NewEmitter(decls(), h)
		note := map[string]any{"note": map[string]any{"id": "n1", "words": 3}}
		got, err := e.Report(context.Background(), "op1", "inbox.note.created", note, "n1@1", true)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(contract.EventsEmitResult{OK: true, Reminders: contract.RemindersFull}))
		Expect(string(h.calls[0].args)).To(MatchJSON(`{"type":"inbox.note.created","payload":{"note":{"id":"n1","words":3}},"dedupe_key":"n1@1","state":true}`))

		_, err = e.Report(context.Background(), "op1", "inbox.nothing", note, "", true)
		Expect(err).To(MatchError(events.ErrUndeclared))
		Expect(h.calls).To(HaveLen(1))
	})

	It("checks the payload against the manifest and sends events.emit for the live call", func() {
		h := &fakeHost{}
		e := events.NewEmitter(decls(), h)
		Expect(e.Emit(context.Background(), "op1", "inbox.note.created", map[string]any{"note": map[string]any{"id": "n1", "words": 3}}, "n1@1")).To(Succeed())
		Expect(h.calls).To(HaveLen(1))
		Expect(h.calls[0].op).To(Equal(contract.EventsEmitOp))
		Expect(h.calls[0].operationID).To(Equal("op1"))
		Expect(string(h.calls[0].args)).To(MatchJSON(`{"type":"inbox.note.created","payload":{"note":{"id":"n1","words":3}},"dedupe_key":"n1@1"}`))
	})

	It("sends nothing for an undeclared type or a payload of the wrong type", func() {
		h := &fakeHost{}
		e := events.NewEmitter(decls(), h)
		Expect(e.Emit(context.Background(), "op1", "inbox.note.gone", map[string]any{}, "")).To(MatchError(events.ErrUndeclared))
		err := e.Emit(context.Background(), "op1", "inbox.note.created", map[string]any{"note": map[string]any{"id": "n1", "words": "three"}}, "")
		Expect(err).To(MatchError(ContainSubstring("note.words")))
		Expect(e.Emit(context.Background(), "op1", "inbox.note.created", map[string]any{"note": map[string]any{}}, "")).To(MatchError(ContainSubstring("key")))
		Expect(h.calls).To(BeEmpty())
	})
})

var _ = Describe("Watcher", func() {
	ctx := context.Background()
	typ := "inbox.message.received"
	poll := func(w *events.Watcher, cursor string) (contract.EventsResponse, error) {
		return w.Events(ctx, contract.EventsRequest{Op: contract.EventsPollOp, Type: typ, Cursor: cursor, Setup: map[string]string{"folder": "inbox"}})
	}
	newWatcher := func(s *source) *events.Watcher {
		w := events.NewWatcher(decls())
		Expect(w.Handle(typ, s.watch())).To(Succeed())
		return w
	}

	It("answers the first poll with the current cursor and no backlog, then the new events", func() {
		s := &source{n: 3}
		w := newWatcher(s)
		first, err := poll(w, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Events).To(BeEmpty())
		again, err := poll(w, first.Cursor)
		Expect(err).NotTo(HaveOccurred())
		Expect(again.Events).To(BeEmpty())
		Expect(again.Cursor).To(Equal(first.Cursor), "an unchanged source keeps its cursor")
		s.n = 5
		next, err := poll(w, first.Cursor)
		Expect(err).NotTo(HaveOccurred())
		Expect(next.Events).To(HaveLen(2))
		Expect(next.Events[0].DedupeKey).To(Equal("4"))
		Expect(string(next.Events[1].Payload)).To(MatchJSON(`{"subject":"m5"}`))
	})

	It("returns at most 50 events, oldest first, and goes on from the last one returned", func() {
		s := &source{}
		w := newWatcher(s)
		first, _ := poll(w, "")
		s.n = 120
		a, err := poll(w, first.Cursor)
		Expect(err).NotTo(HaveOccurred())
		Expect(a.Events).To(HaveLen(contract.MaxPollEvents))
		Expect(a.Events[49].DedupeKey).To(Equal("50"))
		b, _ := poll(w, a.Cursor)
		Expect(b.Events[0].DedupeKey).To(Equal("51"))
	})

	It("never sends an event that breaks the declaration, and passes a source failure on", func() {
		w := events.NewWatcher(decls())
		bad := (&source{}).watch()
		bad.Poll = func(context.Context, contract.EventsRequest, string) (events.Batch, error) {
			return events.Batch{Events: []events.Event{{Payload: map[string]any{"subject": 7}, DedupeKey: "1"}}, Cursor: "c2"}, nil
		}
		Expect(w.Handle(typ, bad)).To(Succeed())
		_, err := poll(w, "c1")
		Expect(err).To(MatchError(ContainSubstring("subject")))

		s := &source{fail: errors.New("the server is down")}
		_, err = poll(newWatcher(s), "c1")
		Expect(err).To(MatchError("the server is down"))
	})

	It("describes the dynamic fields and the folders", func() {
		r, err := newWatcher(&source{}).Events(ctx, contract.EventsRequest{Op: contract.EventsDescribeOp, Type: typ})
		Expect(err).NotTo(HaveOccurred())
		Expect(r.Fields[0].Path).To(Equal("columns.status"))
		Expect(r.Choices["folder"][0].ID).To(Equal("inbox"))
	})

	It("refuses a request the declaration does not allow as a bad request", func() {
		w := newWatcher(&source{})
		_, err := w.Events(ctx, contract.EventsRequest{Op: contract.EventsPollOp, Type: "inbox.note.created", Cursor: "c"})
		Expect(err).To(MatchError(protocol.ErrBadRequest))
		_, err = w.Events(ctx, contract.EventsRequest{Op: contract.EventsPollOp, Type: "inbox.other"})
		Expect(err).To(MatchError(protocol.ErrBadRequest))
		_, err = poll(w, "not base64 !")
		Expect(err).To(MatchError(protocol.ErrBadRequest))
	})

	It("refuses a source without the functions its declaration needs", func() {
		w := events.NewWatcher(decls())
		Expect(w.Handle(typ, events.Source{})).To(MatchError(ContainSubstring("Current and Poll")))
		Expect(w.Handle("inbox.other", events.Source{})).To(MatchError(events.ErrUndeclared))
	})

	It("is served on the /events route of the add-on", func() {
		rt := struct {
			idle.Runtime
			*events.Watcher
		}{Watcher: newWatcher(&source{n: 2})}
		startup := protocol.Startup{Registration: protocol.Registration{AddonID: "inbox", Generation: 1, Incarnation: "inc", Protocol: 1},
			Credential: "secret", Limits: contract.DefaultLimits()}
		b, _ := json.Marshal(contract.EventsRequest{Op: contract.EventsPollOp, Type: typ})
		req := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("X-LocalAI-Incarnation", "inc")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		protocol.Handler(startup, rt).ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var out contract.EventsResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		Expect(out.Cursor).NotTo(BeEmpty())
		Expect(out.Events).To(BeEmpty())
	})
})

var _ = Describe("Cursors", func() {
	It("round-trips a value and refuses one that is too large or not a cursor", func() {
		c, err := events.EncodeCursor(map[string]int{"uid": 42})
		Expect(err).NotTo(HaveOccurred())
		var v map[string]int
		Expect(events.DecodeCursor(c, &v)).To(Succeed())
		Expect(v["uid"]).To(Equal(42))
		_, err = events.EncodeCursor(bytes.Repeat([]byte("x"), contract.MaxEventCursor))
		Expect(err).To(HaveOccurred())
		Expect(events.DecodeCursor("%%%", &v)).To(MatchError(protocol.ErrBadRequest))
	})
})

var _ = Describe("Deliveries", func() {
	ctx := context.Background()
	ev := contract.DeliveredEvent{ID: "e1", Type: "calendar.event.created", Source: "calendar", Owner: "u1",
		Payload: json.RawMessage(`{"event":{"id":"1"}}`), Trace: "e1"}
	req := func(e contract.DeliveredEvent) contract.EventsRequest {
		return contract.EventsRequest{Op: contract.EventsDeliverOp, Type: e.Type, Event: &e}
	}

	It("hands a subscribed event to the handler and passes its failure on", func() {
		w := events.NewWatcher(decls())
		var got []string
		fail := false
		w.OnDeliver("inbox", []contract.EventSubscription{{Type: "calendar.event.created"}}, func(_ context.Context, e contract.DeliveredEvent) error {
			got = append(got, e.ID)
			if fail {
				return errors.New("busy")
			}
			return nil
		})
		_, err := w.Events(ctx, req(ev))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]string{"e1"}))
		fail = true
		_, err = w.Events(ctx, req(ev))
		Expect(err).To(MatchError("busy"))
	})

	It("refuses an event it does not subscribe to, its own, and any delivery without a handler", func() {
		w := events.NewWatcher(decls())
		_, err := w.Events(ctx, req(ev))
		Expect(err).To(MatchError(protocol.ErrNotFound))
		w.OnDeliver("inbox", []contract.EventSubscription{{Type: "calendar.event.created"}}, func(context.Context, contract.DeliveredEvent) error { return nil })
		other := ev
		other.Type = "calendar.event.deleted"
		_, err = w.Events(ctx, req(other))
		Expect(err).To(MatchError(protocol.ErrBadRequest))
		own := ev
		own.Source = "inbox"
		_, err = w.Events(ctx, req(own))
		Expect(err).To(MatchError(protocol.ErrBadRequest))
	})
})
