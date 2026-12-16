// SPDX-License-Identifier: MIT
package eventconformance

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func en(s string) contract.Localized               { return contract.Localized{Text: s} }
func langs(m map[string]string) contract.Localized { return contract.Localized{ByLanguage: m} }

func watched() contract.EventDeclaration {
	return contract.EventDeclaration{Type: "demo.ping.received", Lifecycle: contract.EventOccurred, Label: en("A ping"), FieldsVersion: 1,
		Detect: contract.DetectWatch, Fields: []contract.EventField{{Path: "id", Type: contract.FieldText, Label: en("ID"), Example: json.RawMessage(`"p1"`)}}}
}

// fakeSource answers polls with a fixed script.
type fakeSource struct {
	first, again, next contract.EventsResponse
	keys               int
	changed            bool
}

func (f *fakeSource) change(context.Context, string) error { f.changed = true; return nil }

func (f *fakeSource) Events(_ context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	switch req.Cursor {
	case "":
		return f.first, nil
	case f.first.Cursor:
		if f.changed && f.next.Cursor != "" {
			r := f.next
			if f.keys > 0 { // a source whose keys change from one poll to the next
				f.keys++
				r.Events = []contract.PolledEvent{{Payload: json.RawMessage(`{"id":"p1"}`), DedupeKey: fmt.Sprint(f.keys)}}
			}
			return r, nil
		}
		if f.again.Cursor == "" {
			return contract.EventsResponse{Cursor: f.first.Cursor}, nil
		}
		return f.again, nil
	}
	return contract.EventsResponse{Cursor: req.Cursor}, nil
}

// failure is what a check reports, or "" when it passes.
func failure(check func()) string {
	if err := InterceptGomegaFailure(check); err != nil {
		return err.Error()
	}
	return ""
}

var _ = Describe("the conformance checks", func() {
	It("report missing fields, examples and descriptions", func() {
		d := watched()
		d.Fields[0].Example = nil
		Expect(failure(func() { checkFields(d) })).To(And(ContainSubstring("no example"), ContainSubstring("no description")))
		Expect(failure(func() { checkFields(contract.EventDeclaration{}) })).To(ContainSubstring("no fields"))
	})

	It("check the labels per language", func() {
		d := watched()
		d.Label = langs(map[string]string{"en": "A ping", "it": "Un ping"})
		Expect(failure(func() { checkLabels(d, []string{"it", "de"}) })).To(And(
			ContainSubstring("the label has no de text"),
			Not(ContainSubstring("the label has no it text")),
			ContainSubstring("field id has no it text"),
		))
	})

	ev := []contract.PolledEvent{{Payload: json.RawMessage(`{"id":"p1"}`), DedupeKey: "k1"}}
	DescribeTable("refuse a source that breaks the poll rules",
		func(src *fakeSource, want string) {
			s := Subject{Events: src, Change: src.change}
			Expect(failure(func() { checkPoll(s, watched(), time.Second) })).To(ContainSubstring(want))
		},
		Entry("a backlog on the first poll", &fakeSource{first: contract.EventsResponse{Cursor: "c1", Events: ev}}, "first poll"),
		Entry("a cursor that moves with no change", &fakeSource{first: contract.EventsResponse{Cursor: "c1"}, again: contract.EventsResponse{Cursor: "c2"}}, "unchanged source"),
		Entry("dedupe keys that change", &fakeSource{first: contract.EventsResponse{Cursor: "c1"}, next: contract.EventsResponse{Cursor: "c2", Events: ev}, keys: 1}, "dedupe key changed"),
		Entry("no events after a change", &fakeSource{first: contract.EventsResponse{Cursor: "c1"}, again: contract.EventsResponse{Cursor: "c1"}}, "returned no events"),
	)

	It("pass a good source", func() {
		good := &fakeSource{first: contract.EventsResponse{Cursor: "c1"}, next: contract.EventsResponse{Cursor: "c2", Events: ev}}
		Expect(failure(func() { checkPoll(Subject{Events: good, Change: good.change}, watched(), time.Second) })).To(BeEmpty())
	})

	It("take the shipped languages from the manifest", func() {
		title := langs(map[string]string{"en": "Demo", "it": "Demo", "de": "Demo"})
		got := shippedLanguages(contract.Manifest{Capabilities: contract.Capabilities{UI: &contract.UI{Title: &title}}})
		Expect(got).To(Equal([]string{"de", "it"}))
	})
})
