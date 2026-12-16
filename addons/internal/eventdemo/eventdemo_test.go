// SPDX-License-Identifier: MIT
package eventdemo_test

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/internal/eventdemo"
	"github.com/mudler/LocalAI/pkg/addons/eventconformance"
)

// recorder keeps the payloads the add-on sends with events.emit.
type recorder struct{ payloads []json.RawMessage }

func (r *recorder) Do(_ context.Context, _, _ string, args, _ any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	var a struct {
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	r.payloads = append(r.payloads, a.Payload)
	return nil
}

var _ = Describe("the demo add-on", func() {
	eventconformance.Register(eventdemo.Manifest(), demoSubject)
})

func demoSubject() eventconformance.Subject {
	rec := &recorder{}
	rt, err := eventdemo.New(rec)
	Expect(err).NotTo(HaveOccurred())
	n := 0
	return eventconformance.Subject{
		Events: rt,
		Emitted: func(ctx context.Context, _ string) ([]json.RawMessage, error) {
			rec.payloads = nil
			if _, err := rt.AddTask(ctx, "op1", "Write the report", 5); err != nil {
				return nil, err
			}
			return rec.payloads, nil
		},
		Change: func(context.Context, string) error {
			n++
			rt.Send("general", eventdemo.Ping{ID: "p" + string(rune('0'+n)), Text: "Hello", At: "2026-12-02T10:00:00Z", Size: 5, Mood: "happy"})
			return nil
		},
		Setup: map[string]map[string]string{eventdemo.PingReceived: {"channel": "general"}},
	}
}
