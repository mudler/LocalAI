// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Reminder sources", func() {
	// manifest builds a manifest of the notes add-on with one event. extra is
	// appended inside capabilities.
	manifest := func(level uint64, event, extra string) []byte {
		return []byte(`{"schemaVersion":1,"id":"notes","version":"1.0.0","executable":"bin/x","os":"linux","arch":"amd64","host":{"min":1,"max":1},"api":{"min":2,"max":2},"protocol":{"min":1,"max":1},"dataFormat":{"min":1,"max":1},"featureLevel":` +
			strconv.FormatUint(level, 10) + `,"capabilities":{"service":true,"tools":["lookup"],"hostOperations":{"optional":["events.emit"]},"events":[` + event + `]` + extra + `}}`)
	}
	const (
		resources = `,"resources":{"noun":"folder","list":{"tool":"list-folders"}}`
		anchor    = `,"anchor":{"time":"note.due"}`
		purposes  = `,"delegation":{"notifyPurposes":[{"id":"due","title":"What is due"}]}`
	)
	event := func(lifecycle, more string) string {
		return `{"type":"notes.note.changed","lifecycle":"` + lifecycle + `","key":"note.id","title":"note.title","label":"A note changes"` + more + `}`
	}
	source := event("updated", anchor+`,"recipients":"note.people","detail":"note.place","overdue":true`)

	It("needs level 30 for recipients, detail and overdue", func() {
		m, err := ParseManifest(manifest(30, source, resources))
		Expect(err).NotTo(HaveOccurred())
		d := m.Capabilities.Events[0]
		Expect(d.Recipients).To(Equal("note.people"))
		Expect(d.Detail).To(Equal("note.place"))
		Expect(d.Overdue).To(BeTrue())
		Expect(m.Capabilities.HasReminderSources()).To(BeTrue())
		Expect(m.usedFeatureLevel()).To(Equal(RemindersFeatureLevel))
		Expect(HostFeatureLevel).To(BeNumerically(">=", RemindersFeatureLevel))

		for _, field := range []string{`,"recipients":"note.people"`, `,"detail":"note.place"`, `,"overdue":true`} {
			_, err = ParseManifest(manifest(28, event("updated", anchor+field), resources))
			Expect(err).To(MatchError(ContainSubstring("featureLevel 30")), field)
		}
	})

	DescribeTable("refuses recipients without an anchor, on deleted and occurred, and without capabilities.resources",
		func(ev, extra, want string) {
			_, err := ParseManifest(manifest(30, ev, extra))
			Expect(err).To(MatchError(ContainSubstring(want)))
		},
		Entry("no anchor", event("created", `,"recipients":"note.people"`), resources, "anchor"),
		Entry("deleted", event("deleted", anchor+`,"recipients":"note.people"`), resources, "created or updated"),
		Entry("occurred", event("occurred", anchor+`,"recipients":"note.people"`), resources, "created or updated"),
		Entry("no resources", event("created", anchor+`,"recipients":"note.people"`), "", "capabilities.resources"),
		Entry("a bad recipients path", event("created", anchor+`,"recipients":"note..people"`), resources, "recipients must be a dot path"),
		Entry("a bad detail path", event("created", anchor+`,"recipients":"note.people","detail":"a b"`), resources, "detail must be a dot path"),
	)

	It("refuses detail or overdue without recipients", func() {
		for _, field := range []string{`,"detail":"note.place"`, `,"overdue":true`} {
			_, err := ParseManifest(manifest(30, event("updated", anchor+field), resources))
			Expect(err).To(MatchError(ContainSubstring("need recipients")), field)
		}
	})

	It("needs level 30 for a link placeholder other than {key}", func() {
		linked := func(link string) string { return event("updated", `,"link":"`+link+`"`) }
		for _, link := range []string{"notes/{note.id}", "notes?id={key}&at={note.due}"} {
			_, err := ParseManifest(manifest(28, linked(link), resources))
			Expect(err).To(MatchError(ContainSubstring("featureLevel 30")), link)
			m, err := ParseManifest(manifest(30, linked(link), resources))
			Expect(err).NotTo(HaveOccurred(), link)
			Expect(m.usedFeatureLevel()).To(Equal(RemindersFeatureLevel))
		}
		// {key} is as old as events, and braces that are no path stay text.
		for _, link := range []string{"notes?id={key}", "notes/{}"} {
			_, err := ParseManifest(manifest(28, linked(link), resources))
			Expect(err).NotTo(HaveOccurred(), link)
		}
	})

	It("allows notifyPurposes without connector.notify when there is a reminder source", func() {
		_, err := ParseManifest(manifest(30, source, resources+purposes))
		Expect(err).NotTo(HaveOccurred())

		plain := event("updated", anchor)
		_, err = ParseManifest(manifest(30, plain, resources+purposes))
		Expect(err).To(MatchError(ContainSubstring("connector.notify")))
		Expect(Capabilities{Events: []EventDeclaration{{}}}.HasReminderSources()).To(BeFalse())
	})

	It("round-trips EventsEmitRequest with state=true", func() {
		in := EventsEmitRequest{Type: "notes.note.changed", Payload: json.RawMessage(`{"note":{"id":"1"}}`), DedupeKey: "1@2", State: true}
		raw, err := json.Marshal(in)
		Expect(err).NotTo(HaveOccurred())
		Expect(raw).To(MatchJSON(`{"type":"notes.note.changed","payload":{"note":{"id":"1"}},"dedupe_key":"1@2","state":true}`))
		var out EventsEmitRequest
		Expect(json.Unmarshal(raw, &out)).To(Succeed())
		Expect(out).To(Equal(in))

		raw, err = json.Marshal(EventsEmitResult{OK: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(raw).To(MatchJSON(`{"ok":true}`))
	})

	DescribeTable("link expansion",
		func(link, key string, paths map[string]string, want string, wantOK bool) {
			got, ok := ExpandEventLink(link, key, func(p string) (string, bool) {
				v, ok := paths[p]
				return v, ok
			})
			Expect(ok).To(Equal(wantOK))
			Expect(got).To(Equal(want))
		},
		Entry("key", "a?x={key}", "1/2", nil, "a?x=1%2F2", true),
		Entry("paths", "agenda/{item.res}/day/{item.date}", "k", map[string]string{"item.res": "r1", "item.date": "2026-03-01"}, "agenda/r1/day/2026-03-01", true),
		Entry("a slash in a value stays in its segment", "a/{p}", "k", map[string]string{"p": "x/y"}, "a/x%2Fy", true),
		Entry("a value in a query keeps its + and &", "a/{p}?at={at}&q={p}", "k", map[string]string{"p": "R&D", "at": "2026-03-01T09:00:00+01:00"}, "a/R&D?at=2026-03-01T09%3A00%3A00%2B01%3A00&q=R%26D", true),
		Entry("traversal", "a/{p}", "k", map[string]string{"p": ".."}, "", false),
		Entry("a current-directory step", "a/{p}", "k", map[string]string{"p": "."}, "", false),
		Entry("a step made with the text of the link", "a/.{p}/b", "k", map[string]string{"p": "."}, "", false),
		Entry("a key that is a step", "a/{key}", "..", nil, "", false),
		Entry("missing", "a/{p}", "k", nil, "", false),
		Entry("empty", "a/{p}", "k", map[string]string{"p": ""}, "", false),
		Entry("braces that are no path stay", "a/{ }", "k", nil, "a/{ }", true),
		Entry("a value is not expanded again", "a/{p}?x={key}", "{p}", map[string]string{"p": "{key}"}, "a/%7Bkey%7D?x=%7Bp%7D", true),
	)
})
