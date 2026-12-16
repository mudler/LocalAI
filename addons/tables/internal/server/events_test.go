// SPDX-License-Identifier: MIT
package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/mudler/LocalAI/addons/tables/internal/server"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/eventconformance"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type emitted struct {
	op, typ, dedupe string
	raw             json.RawMessage
}

func (e emitted) payload() map[string]any {
	var m map[string]any
	Expect(json.Unmarshal(e.raw, &m)).To(Succeed())
	return m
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

// rowChange runs one row tool through preview and apply, as the host does.
func rowChange(r *exportRig, op string, args map[string]any) contract.Receipt {
	GinkgoHelper()
	ctx := context.Background()
	p, e := r.t.Preview(ctx, r.env("owner", op, "preview", "write", args))
	Expect(e).NotTo(HaveOccurred())
	rc, e := r.t.Apply(ctx, r.env("owner", op, "apply", "write", args), p.Revision)
	Expect(e).NotTo(HaveOccurred())
	return rc
}

var _ = Describe("the row events", func() {
	ctx := context.Background()
	var (
		r  *exportRig
		em *fakeEmitter
	)
	BeforeEach(func() {
		r = newExportRig()
		em = &fakeEmitter{}
		r.t.Emitter = em
	})

	It("reports each added, changed and deleted row under the call that made the change", func() {
		rowChange(r, "op-add", map[string]any{"tool": "rows-insert", "table": "People", "rows": []map[string]any{{"Name": "Ada", "Age": 36}, {"Name": "Bo", "Age": 7}}})
		Expect(em.got).To(HaveLen(2))
		first := em.got[0]
		Expect(first.op).To(Equal("op-add"))
		Expect(first.typ).To(Equal(server.EventRowCreated))
		p := first.payload()
		Expect(p["database"]).To(Equal(map[string]any{"id": dbID, "name": "Sales"}))
		table := p["table"].(map[string]any)
		Expect(table["name"]).To(Equal("People"))
		Expect(table["id"]).NotTo(BeEmpty())
		row := p["row"].(map[string]any)
		Expect(row["title"]).To(Equal("Ada"))
		Expect(row["values"]).To(Equal(map[string]any{"Name": "Ada", "Age": float64(36)}))
		Expect(row["key"]).To(Equal(dbID + "/" + table["id"].(string) + "/" + jsonText(row["id"])))

		id := row["id"]
		em.got = nil
		rowChange(r, "op-set", map[string]any{"tool": "rows-update", "table": "People", "ids": []any{id}, "set": map[string]any{"Age": 37}})
		Expect(em.got).To(HaveLen(1))
		Expect(em.got[0].typ).To(Equal(server.EventRowUpdated))
		Expect(em.got[0].payload()["row"].(map[string]any)["values"]).To(Equal(map[string]any{"Name": "Ada", "Age": float64(37)}))
		Expect(em.got[0].dedupe).NotTo(Equal(first.dedupe))

		em.got = nil
		rowChange(r, "op-del", map[string]any{"tool": "rows-delete", "table": "People", "ids": []any{id}})
		Expect(em.got).To(HaveLen(1))
		Expect(em.got[0].typ).To(Equal(server.EventRowDeleted))
		deleted := em.got[0].payload()["row"].(map[string]any)
		Expect(deleted).NotTo(HaveKey("values"))
		Expect(deleted["id"]).To(Equal(id))
	})

	It("reports nothing for a rejected change, and keeps the change when the report fails", func() {
		args := map[string]any{"tool": "rows-delete", "table": "People", "ids": []any{999}}
		rc, e := r.t.Apply(ctx, r.env("owner", "op-bad", "apply", "write", args), contract.Revision{Schema: 1, Data: 1})
		Expect(e).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptRejected))
		Expect(em.got).To(BeEmpty())
		em.err = errors.New("host down")
		rc = rowChange(r, "op-add", map[string]any{"tool": "rows-insert", "table": "People", "rows": []map[string]any{{"Name": "Ada"}}})
		Expect(rc.State).To(Equal(contract.ReceiptCommitted))
	})

	It("reports at most the first rows of a large change", func() {
		rows := make([]map[string]any, server.MaxRowEvents+5)
		for i := range rows {
			rows[i] = map[string]any{"Name": "n", "Age": i}
		}
		rowChange(r, "op-many", map[string]any{"tool": "rows-insert", "table": "People", "rows": rows})
		Expect(em.got).To(HaveLen(server.MaxRowEvents))
	})

	It("describes the tables of the chosen database and the columns of the chosen table", func() {
		describe := func(setup map[string]string) (contract.EventsResponse, error) {
			return r.t.Events(ctx, contract.EventsRequest{Op: contract.EventsDescribeOp, Type: server.EventRowCreated, Setup: setup})
		}
		out, err := describe(nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Choices["table"]).To(BeEmpty())
		Expect(out.Fields).To(BeEmpty())

		out, err = describe(map[string]string{"database": dbID})
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Choices["table"]).To(HaveLen(1))
		Expect(out.Choices["table"][0].Label.Text).To(Equal("People"))
		Expect(out.Fields).To(BeEmpty(), "no table chosen yet")

		out, err = describe(map[string]string{"database": dbID, "table": out.Choices["table"][0].ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Fields).To(ConsistOf(
			HaveField("Path", "row.values.Name"),
			HaveField("Path", "row.values.Age"),
		))
		for _, f := range out.Fields {
			if f.Path == "row.values.Age" {
				Expect(f.Type).To(Equal(contract.FieldNumber))
			}
		}

		_, err = describe(map[string]string{"database": "nope"})
		Expect(err).To(HaveOccurred())
	})
})

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// The row events pass the conformance suite of typed events, with the
// payloads the row tools really send and the describe of a real database.
var _ = Describe("the tables events", func() {
	// A read error leaves the manifest empty, which the suite refuses.
	manifest, _ := os.ReadFile("../../manifest.json")
	eventconformance.Register(manifest, tablesSubject)
})

func tablesSubject() eventconformance.Subject {
	r := newExportRig()
	tb := r.t
	em := &fakeEmitter{}
	tb.Emitter = em
	return eventconformance.Subject{
		Events: tb,
		Setup: map[string]map[string]string{
			server.EventRowCreated: {"database": dbID},
			server.EventRowUpdated: {"database": dbID},
			server.EventRowDeleted: {"database": dbID},
		},
		Emitted: func(ctx context.Context, typ string) ([]json.RawMessage, error) {
			em.got = nil
			changes := []map[string]any{
				{"tool": "rows-insert", "table": "People", "rows": []map[string]any{{"Name": "Ada", "Age": 36}}},
			}
			if err := applyAll(ctx, r, "conf-"+typ[len("tables.row."):], changes); err != nil {
				return nil, err
			}
			if len(em.got) == 0 {
				return nil, errors.New("the insert reported nothing")
			}
			var first struct {
				Row struct {
					ID int64 `json:"id"`
				} `json:"row"`
			}
			if err := json.Unmarshal(em.got[0].raw, &first); err != nil {
				return nil, err
			}
			id := first.Row.ID
			if err := applyAll(ctx, r, "conf2-"+typ[len("tables.row."):], []map[string]any{
				{"tool": "rows-update", "table": "People", "ids": []any{id}, "set": map[string]any{"Age": 37}},
				{"tool": "rows-delete", "table": "People", "ids": []any{id}},
			}); err != nil {
				return nil, err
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

func applyAll(ctx context.Context, r *exportRig, op string, changes []map[string]any) error {
	for i, args := range changes {
		id := op + "-" + jsonText(i)
		p, err := r.t.Preview(ctx, r.env("owner", id, "preview", "write", args))
		if err != nil {
			return err
		}
		if _, err := r.t.Apply(ctx, r.env("owner", id, "apply", "write", args), p.Revision); err != nil {
			return err
		}
	}
	return nil
}
