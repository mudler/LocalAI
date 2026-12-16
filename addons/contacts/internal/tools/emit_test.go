// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/contacts/internal/store"
	"github.com/mudler/LocalAI/addons/contacts/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/eventconformance"
)

type emitted struct {
	op, typ, dedupe string
	raw             json.RawMessage
}

type fakeEmitter struct {
	got []emitted
	err error
}

func (f *fakeEmitter) Emit(_ context.Context, op, typ string, payload any, dedupe string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	f.got = append(f.got, emitted{op: op, typ: typ, dedupe: dedupe, raw: raw})
	return f.err
}

func (e emitted) contact() map[string]any {
	var p struct {
		Contact map[string]any `json:"contact"`
	}
	_ = json.Unmarshal(e.raw, &p)
	return p.Contact
}

func newEmitting(dir string) (*tools.Runtime, *fakeEmitter, func(), error) {
	st, err := store.Open(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	st.Now = func() time.Time { return time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC) }
	rt := tools.New(st)
	em := &fakeEmitter{}
	rt.Events = em
	return rt, em, func() { _ = st.Close() }, nil
}

func call(ctx context.Context, rt *tools.Runtime, args map[string]any) (map[string]any, error) {
	var res []byte
	switch args["tool"] {
	case tools.ToolContactCreate, tools.ToolContactUpdate, tools.ToolContactDelete:
		r, err := rt.Act(ctx, env("ann", "act", "act", args))
		if err != nil {
			return nil, err
		}
		res = r.Payload
	default:
		r, err := rt.Read(ctx, env("ann", "read", "read", args))
		if err != nil {
			return nil, err
		}
		res = r.Payload
	}
	var out map[string]any
	return out, json.Unmarshal(res, &out)
}

var _ = Describe("the book's reports of changes", func() {
	var (
		rt  *tools.Runtime
		em  *fakeEmitter
		ctx = context.Background()
	)
	BeforeEach(func() {
		var done func()
		var err error
		rt, em, done, err = newEmitting(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(done)
	})
	do := func(args map[string]any) map[string]any {
		GinkgoHelper()
		out, err := call(ctx, rt, args)
		Expect(err).NotTo(HaveOccurred())
		return out
	}

	It("reports an added, changed and deleted contact under the live call, the removal with its name", func() {
		out := do(map[string]any{"tool": tools.ToolContactCreate, "name": "Sam Rossi", "emails": []map[string]any{{"label": "work", "value": "sam@example.com"}}})
		id := out["contact"].(map[string]any)["id"].(string)
		do(map[string]any{"tool": tools.ToolUIContactUpdate, "id": id, "organisation": "Acme"})
		do(map[string]any{"tool": tools.ToolUIContactDelete, "id": id})
		Expect(em.got).To(HaveLen(3))
		Expect(em.got[0].op).To(Equal("op-1"))
		Expect(em.got[0].typ).To(Equal(tools.EventCreated))
		Expect(em.got[0].contact()["name"]).To(Equal("Sam Rossi"))
		Expect(em.got[0].contact()["emails"]).To(Equal([]any{map[string]any{"label": "work", "value": "sam@example.com"}}))
		Expect(em.got[1].typ).To(Equal(tools.EventUpdated))
		Expect(em.got[1].contact()["organisation"]).To(Equal("Acme"))
		Expect(em.got[1].dedupe).NotTo(Equal(em.got[0].dedupe))
		Expect(em.got[2].typ).To(Equal(tools.EventDeleted))
		Expect(em.got[2].contact()).To(Equal(map[string]any{"id": id, "name": "Sam Rossi"}))
	})

	It("reports nothing for a change that fails or a read, and keeps the change when the report fails", func() {
		do(map[string]any{"tool": tools.ToolContactDelete, "id": "missing"})
		do(map[string]any{"tool": tools.ToolContactsSearch, "query": "x"})
		Expect(em.got).To(BeEmpty())
		em.err = errors.New("host down")
		out := do(map[string]any{"tool": tools.ToolContactCreate, "name": "Ada"})
		Expect(out["ok"]).To(BeTrue())
	})
})

// The book's events pass the conformance suite of typed events, with the
// payloads its tools really send.
var _ = Describe("the book's events", func() {
	// A read error leaves the manifest empty, which the suite refuses.
	manifest, _ := os.ReadFile("../../manifest.json")
	eventconformance.Register(manifest, contactsSubject)
})

func contactsSubject() eventconformance.Subject {
	return eventconformance.Subject{
		Emitted: func(ctx context.Context, typ string) ([]json.RawMessage, error) {
			rt, em, done, err := newEmitting(GinkgoT().TempDir())
			if err != nil {
				return nil, err
			}
			defer done()
			out, err := call(ctx, rt, map[string]any{"tool": tools.ToolUIContactCreate, "name": "Sam Rossi", "organisation": "Acme", "birthday": "--04-12",
				"emails": []map[string]any{{"label": "work", "value": "sam@example.com"}}, "phones": []map[string]any{{"value": "+39 333 0000000"}},
				"address": "Via Roma 1", "notes": "Met at the conference"})
			if err != nil {
				return nil, err
			}
			id := out["contact"].(map[string]any)["id"].(string)
			for _, args := range []map[string]any{{"tool": tools.ToolUIContactUpdate, "id": id, "name": "Sam R."}, {"tool": tools.ToolUIContactDelete, "id": id}} {
				if _, err := call(ctx, rt, args); err != nil {
					return nil, err
				}
			}
			var ps []json.RawMessage
			for _, e := range em.got {
				if e.typ == typ {
					ps = append(ps, e.raw)
				}
			}
			return ps, nil
		},
	}
}
