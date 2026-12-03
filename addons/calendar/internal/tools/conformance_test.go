// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"

	"github.com/mudler/LocalAI/addons/calendar/internal/store"
	"github.com/mudler/LocalAI/addons/calendar/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/eventconformance"
)

type rawEmitter struct{ got map[string][]json.RawMessage }

func (r *rawEmitter) Emit(_ context.Context, _, typ string, payload any, _ string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	r.got[typ] = append(r.got[typ], raw)
	return nil
}

// The calendar's events pass the conformance suite of typed events, with the
// payloads its tools really send: a timed event, an all-day one that repeats,
// a change and a removal.
var _ = Describe("the calendar's events", func() {
	// A read error leaves the manifest empty, which the suite refuses.
	manifest, _ := os.ReadFile("../../manifest.json")
	eventconformance.Register(manifest, calendarSubject)
})

func calendarSubject() eventconformance.Subject {
	return eventconformance.Subject{
		Emitted: func(ctx context.Context, typ string) ([]json.RawMessage, error) {
			st, err := store.Open(GinkgoT().TempDir())
			if err != nil {
				return nil, err
			}
			defer func() { _ = st.Close() }()
			st.Now = func() time.Time { return time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC) }
			if err := st.SetZone(ctx, "ann", "Europe/Rome"); err != nil {
				return nil, err
			}
			rt := tools.New(st)
			em := &rawEmitter{got: map[string][]json.RawMessage{}}
			rt.Events = em
			call := func(args map[string]any) (map[string]any, error) {
				res, err := rt.Read(ctx, env("ann", "read", "read", args))
				if err != nil {
					return nil, err
				}
				var out map[string]any
				return out, json.Unmarshal(res.Payload, &out)
			}
			out, err := call(map[string]any{"tool": "ui-event-create", "title": "Call with Lea", "start": "2026-11-06T09:30", "attendees": "Lea", "place": "Room 2", "notes": "Slides"})
			if err != nil {
				return nil, err
			}
			id := out["event"].(map[string]any)["id"].(string)
			if _, err := call(map[string]any{"tool": "ui-event-create", "title": "Holiday", "start": "2026-11-08", "allDay": true, "repeat": map[string]any{"freq": "yearly"}}); err != nil {
				return nil, err
			}
			if _, err := call(map[string]any{"tool": "ui-event-update", "id": id, "start": "2026-11-06T10:00"}); err != nil {
				return nil, err
			}
			if _, err := call(map[string]any{"tool": "ui-event-delete", "id": id}); err != nil {
				return nil, err
			}
			return em.got[typ], nil
		},
	}
}
