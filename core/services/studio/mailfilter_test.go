package studio_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// mailReceived is a "message received" event as a mail add-on declares
// it: the sender is a record, the recipients a list of records.
var mailReceived = contract.EventDeclaration{Type: "mail.message.received", Lifecycle: contract.EventOccurred,
	Label: contract.Localized{Text: "A message arrives"}, FieldsVersion: 1, Fields: []contract.EventField{
		{Path: "message.id", Type: contract.FieldText, Label: contract.Localized{Text: "ID"}},
		{Path: "message.subject", Type: contract.FieldText, Label: contract.Localized{Text: "Subject"}},
		{Path: "message.from", Type: contract.FieldRecord, Label: contract.Localized{Text: "From"}, Fields: []contract.EventField{
			{Path: "name", Type: contract.FieldText, Label: contract.Localized{Text: "Name"}},
			{Path: "address", Type: contract.FieldText, Label: contract.Localized{Text: "Address"}}}},
		{Path: "message.to", Type: contract.FieldList, Items: contract.FieldRecord, Label: contract.Localized{Text: "To"}, Fields: []contract.EventField{
			{Path: "address", Type: contract.FieldText, Label: contract.Localized{Text: "Address"}}}},
	}}

func mailFrom(id, from string, to ...string) []byte {
	rcpt := []map[string]any{}
	for _, a := range to {
		rcpt = append(rcpt, map[string]any{"address": a})
	}
	raw, _ := json.Marshal(map[string]any{"message": map[string]any{"id": id, "subject": "Hello " + id,
		"from": map[string]any{"name": "Someone", "address": from}, "to": rcpt}})
	return raw
}

var _ = Describe("Filtering the mail that arrives by its sender", func() {
	ctx := context.Background()
	var (
		r *trigRig
		w *studio.Workflows
	)
	BeforeEach(func() {
		r = newShared().rig(saySummary, studio.TriggerOptions{Catalog: func(context.Context) ([]studio.CatalogSource, error) {
			return []studio.CatalogSource{{ID: "mail", Events: []contract.EventDeclaration{mailReceived}}}, nil
		}})
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err = studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(w.Close)
	})
	onMail := func(name string, when ...fields.Condition) triggers.Trigger {
		return r.schedule(studio.TriggerInput{Kind: triggers.KindEvent, Name: name, Source: "mail", EventType: mailReceived.Type, Conditions: when})
	}
	// arrive hands three messages to the owner's triggers, one after the
	// other: settle waits for the runs of one, so that none merges into the
	// run of another.
	arrive := func(settle func(n int)) {
		for i, from := range []string{"ann@example.com", "Sam@Example.com", "bob@other.org"} {
			Expect(r.host.Emit(ctx, studio.EmitInput{Owner: alice, Addon: "mail", Decl: mailReceived, DedupeKey: fmt.Sprintf("m%d", i),
				Payload: mailFrom(fmt.Sprintf("m%d", i), from, "team@example.com", "x@other.org")})).To(Succeed())
			r.sh.clock.Advance(time.Hour)
			r.pass()
			if settle != nil {
				settle(i + 1)
			}
		}
	}
	senders := func(t triggers.Trigger) []string {
		var out []string
		until("the runs of "+t.Name+" to end", func() bool {
			r.pass()
			runs, err := r.sh.trg.ListRuns(ctx, t.ID, 0)
			Expect(err).NotTo(HaveOccurred())
			out = nil
			for _, run := range runs {
				if !run.Status.Final() {
					return false
				}
				for _, a := range []string{"ann@example.com", "Sam@Example.com", "bob@other.org"} {
					if strings.Contains(run.Payload, a) {
						out = append(out, a)
					}
				}
			}
			return true
		})
		return out
	}

	It("starts only for the senders that its \"Only when\" takes: is, contains, matches a pattern", func() {
		addr := "message.from.address"
		is := onMail("Is Ann", fields.Condition{Path: addr, Type: fields.Text, Op: fields.Is, Value: "ann@example.com"})
		contains := onMail("Ours", fields.Condition{Path: addr, Type: fields.Text, Op: fields.Contains, Value: "@example.com", IgnoreCase: true})
		matches := onMail("Pattern", fields.Condition{Path: addr, Type: fields.Text, Op: fields.Matches, Value: `^(ann|bob)@`})
		arrive(func(int) {
			for _, t := range []triggers.Trigger{is, contains, matches} {
				senders(t)
			}
		})
		for _, t := range []triggers.Trigger{is, contains, matches} {
			runs, err := r.sh.trg.ListRuns(ctx, t.ID, 0)
			Expect(err).NotTo(HaveOccurred())
			for _, run := range runs {
				Expect(run.Status).To(Equal(triggers.StatusDone), "%s: one run for each message it takes, none merged", t.Name)
			}
		}
		Expect(senders(is)).To(ConsistOf("ann@example.com"))
		Expect(senders(contains)).To(ConsistOf("ann@example.com", "Sam@Example.com"))
		Expect(senders(matches)).To(ConsistOf("ann@example.com", "bob@other.org"))
	})

	It("goes on past a Filter step only for the senders it takes, and keeps the recipients that match", func() {
		t := onMail("Any mail")
		cfg := func(v any) json.RawMessage {
			raw, err := json.Marshal(v)
			Expect(err).NotTo(HaveOccurred())
			return raw
		}
		cond := func(op fields.Op, value string) map[string]any {
			return map[string]any{"path": "message.from.address", "type": "text", "op": op, "value": value, "ignore_case": true}
		}
		wf, problems, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Mail filters", KeepDetails: 24 * time.Hour,
			Start: workflows.Start{TriggerID: t.ID},
			Steps: []workflows.Step{
				{ID: "start", Kind: "start", ConfigVersion: 1, Config: cfg(map[string]any{})},
				{ID: "is", Kind: "filter", ConfigVersion: 1, Config: cfg(map[string]any{"when": []any{cond(fields.Is, "ann@example.com")}})},
				{ID: "contains", Kind: "filter", ConfigVersion: 1, Config: cfg(map[string]any{"when": []any{cond(fields.Contains, "@example.com")}})},
				{ID: "matches", Kind: "filter", ConfigVersion: 1, Config: cfg(map[string]any{"when": []any{cond(fields.Matches, `^(ann|bob)@`)}})},
				{ID: "ours", Kind: "filter", ConfigVersion: 1, Config: cfg(map[string]any{"items": "message.to",
					"when": []any{map[string]any{"path": "address", "type": "text", "op": "contains", "value": "@example.com"}}})},
				{ID: "n_is", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "is {sender}"})},
				{ID: "n_contains", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "contains {sender}"})},
				{ID: "n_matches", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "matches {sender}"})},
				{ID: "n_ours", Kind: "inbox", ConfigVersion: 1, Config: cfg(map[string]any{"title": "{count} of ours: {who}"})},
			},
			Links: []workflows.Link{
				{From: "start", Field: "message", To: "is", Input: "message"},
				{From: "start", Field: "message", To: "contains", Input: "message"},
				{From: "start", Field: "message", To: "matches", Input: "message"},
				{From: "start", Field: "message", To: "ours", Input: "message"},
				{From: "is", Field: "passed.message.from.address", To: "n_is", Input: "sender"},
				{From: "contains", Field: "passed.message.from.address", To: "n_contains", Input: "sender"},
				{From: "matches", Field: "passed.message.from.address", To: "n_matches", Input: "sender"},
				{From: "ours", Field: "count", To: "n_ours", Input: "count"},
				{From: "ours", Field: "items.address", To: "n_ours", Input: "who"},
			},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(problems).To(BeEmpty())
		Expect(wf.Enabled).To(BeTrue())

		arrive(func(n int) {
			until(fmt.Sprintf("workflow run %d to end", n), func() bool {
				r.pass()
				Expect(w.Engine().Pass(ctx)).To(Succeed())
				w.Engine().Drain()
				runs, err := w.WorkflowRuns(ctx, alice, wf.ID, 0)
				Expect(err).NotTo(HaveOccurred())
				done := 0
				for _, run := range runs {
					if run.Status.Finished() {
						done++
					}
				}
				return done == n
			})
		})
		var titles []string
		for _, n := range r.notes() {
			titles = append(titles, n.Title)
		}
		Expect(titles).To(ConsistOf(
			"is ann@example.com",
			"contains ann@example.com", "contains Sam@Example.com",
			"matches ann@example.com", "matches bob@other.org",
			`1 of ours: ["team@example.com"]`, `1 of ours: ["team@example.com"]`, `1 of ours: ["team@example.com"]`,
		))
	})
})
