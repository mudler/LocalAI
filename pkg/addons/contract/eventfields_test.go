// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Typed event fields", func() {
	withEvents := func(level uint64, ds ...EventDeclaration) Manifest {
		m, e := ParseManifest(fixture())
		Expect(e).NotTo(HaveOccurred())
		m.FeatureLevel = level
		m.Capabilities.Events = ds
		return m
	}
	en := func(s string) Localized { return Localized{Text: s} }
	typed := func() EventDeclaration {
		return EventDeclaration{Type: "sample.message.received", Lifecycle: EventOccurred, Label: en("A message arrives"),
			Icon: "mail", FieldsVersion: 1, Detect: DetectWatch, MinIntervalSeconds: 60,
			Fields: []EventField{
				{Path: "message.id", Type: FieldText, Label: en("ID"), Example: json.RawMessage(`"m1"`)},
				{Path: "message.size", Type: FieldNumber, Label: en("Size"), Example: json.RawMessage(`120`)},
				{Path: "message.unread", Type: FieldYesNo, Label: en("Unread"), Example: json.RawMessage(`true`)},
				{Path: "message.date", Type: FieldTime, Label: en("Date"), Example: json.RawMessage(`"2026-12-02T10:00:00Z"`)},
				{Path: "message.from", Type: FieldRecord, Label: en("From"), Example: json.RawMessage(`{"name":"Sam","address":"sam@example.com"}`),
					Fields: []EventField{{Path: "address", Type: FieldText, Label: en("Address")}, {Path: "name", Type: FieldText, Label: en("Name")}}},
				{Path: "message.to", Type: FieldList, Items: FieldRecord, Label: en("To"), Example: json.RawMessage(`[{"address":"a@example.com"}]`),
					Fields: []EventField{{Path: "address", Type: FieldText, Label: en("Address")}}},
				{Path: "message.labels", Type: FieldList, Items: FieldText, Label: en("Labels"), Example: json.RawMessage(`["inbox"]`)},
			},
			Setup: []EventSetup{{Name: "folder", Type: SetupChoice, Label: en("Folder"), From: SetupFromDescribe}},
		}
	}

	It("accepts a typed declaration at feature level 19 and refuses it below", func() {
		Expect(HostFeatureLevel).To(BeNumerically(">=", EventFeatureLevel))
		Expect(ValidateManifest(withEvents(19, typed()), compatible())).To(Succeed())
		Expect(ValidateManifest(withEvents(18, typed()), compatible())).To(MatchError(ContainSubstring("must declare featureLevel 19")))
		h := compatible()
		h.FeatureLevel = 18
		Expect(ValidateManifest(withEvents(19, typed()), h)).To(MatchError("needs a newer LocalAI"))
	})

	It("keeps a level-12 declaration valid and derives its fields", func() {
		d := EventDeclaration{Type: "sample.item.created", Lifecycle: EventCreated, Key: "item.id", Title: "item.name",
			Anchor: &EventAnchor{Time: "item.due", Zone: "item.zone", AllDay: "item.allDay", Following: "item.next"}, Label: en("An item is added")}
		Expect(ValidateManifest(withEvents(12, d), compatible())).To(Succeed())
		fs := EffectiveFields(d)
		paths := map[string]string{}
		for _, f := range fs {
			paths[f.Path] = f.Type + "/" + f.Items
		}
		Expect(paths).To(Equal(map[string]string{"item.id": "text/", "item.name": "text/", "item.due": "time/", "item.zone": "text/",
			"item.allDay": "yesno/", "item.next": "list/time"}))
		Expect(d.Watchable()).To(BeTrue())
		Expect(d.Detection()).To(Equal(DetectEmit))
		Expect(EffectiveFields(typed())).To(HaveLen(7))
	})

	It("lets an occurred event leave out the key and the title, and no watch can take it", func() {
		d := typed()
		Expect(d.Key).To(BeEmpty())
		Expect(d.Watchable()).To(BeFalse())
		Expect(d.Describes()).To(BeTrue())
		d.Lifecycle = EventCreated
		Expect(ValidateManifest(withEvents(19, d), compatible())).To(MatchError(ContainSubstring("key")))
	})

	DescribeTable("refuses a typed declaration the host cannot use",
		func(change func(*EventDeclaration), want string) {
			d := typed()
			change(&d)
			Expect(ValidateManifest(withEvents(19, d), compatible())).To(MatchError(ContainSubstring(want)))
		},
		Entry("an unknown field type", func(d *EventDeclaration) { d.Fields[0].Type = "blob" }, "type must be"),
		Entry("a list without items", func(d *EventDeclaration) { d.Fields[6].Items = "" }, "list needs items"),
		Entry("a list of lists", func(d *EventDeclaration) { d.Fields[6].Items = FieldList }, "list needs items"),
		Entry("items on a text", func(d *EventDeclaration) { d.Fields[0].Items = FieldText }, "only a list"),
		Entry("fields on a number", func(d *EventDeclaration) {
			d.Fields[1].Fields = []EventField{{Path: "x", Type: FieldText, Label: en("X")}}
		}, "only a record"),
		Entry("a path twice", func(d *EventDeclaration) { d.Fields[1].Path = "message.id" }, "declared twice"),
		Entry("a bad path", func(d *EventDeclaration) { d.Fields[0].Path = "a..b" }, "dot path"),
		Entry("a field without a label", func(d *EventDeclaration) { d.Fields[0].Label = Localized{} }, "label"),
		Entry("an example of another type", func(d *EventDeclaration) { d.Fields[1].Example = json.RawMessage(`"many"`) }, "example does not match"),
		Entry("an example that is not a time", func(d *EventDeclaration) { d.Fields[3].Example = json.RawMessage(`"Tuesday"`) }, "example does not match"),
		Entry("an example that is not JSON", func(d *EventDeclaration) { d.Fields[0].Example = json.RawMessage(`{`) }, "not JSON"),
		Entry("a nested example of another type", func(d *EventDeclaration) { d.Fields[5].Example = json.RawMessage(`[{"address":7}]`) }, "example does not match"),
		Entry("fields without a version", func(d *EventDeclaration) { d.FieldsVersion = 0 }, "fieldsVersion"),
		Entry("an unknown detection", func(d *EventDeclaration) { d.Detect = "push" }, "detect"),
		Entry("an interval on an emitted event", func(d *EventDeclaration) { d.Detect = DetectEmit }, "minIntervalSeconds"),
		Entry("an interval over a day", func(d *EventDeclaration) { d.MinIntervalSeconds = MaxEventMinInterval + 1 }, "minIntervalSeconds"),
		Entry("a bad icon", func(d *EventDeclaration) { d.Icon = "Mail Icon" }, "icon"),
		Entry("a hint with markup", func(d *EventDeclaration) { d.Hint = "<b>now</b>" }, "hint"),
		Entry("a choice with no values", func(d *EventDeclaration) { d.Setup[0].From = "" }, "needs choices"),
		Entry("a choice with values and describe", func(d *EventDeclaration) {
			d.Setup[0].Choices = []EventChoice{{ID: "inbox", Label: en("Inbox")}}
		}, "not both"),
		Entry("a connection on an add-on without connections", func(d *EventDeclaration) {
			d.Setup = append(d.Setup, EventSetup{Name: "account", Type: SetupConnection, Label: en("Account")})
		}, "holds connections"),
		Entry("a setup name twice", func(d *EventDeclaration) { d.Setup = append(d.Setup, d.Setup[0]) }, "declared twice"),
		Entry("a bad setup name", func(d *EventDeclaration) { d.Setup[0].Name = "a folder" }, "identifier"),
		Entry("records nested too deep", func(d *EventDeclaration) {
			leaf := EventField{Path: "d", Type: FieldText, Label: en("D")}
			c := EventField{Path: "c", Type: FieldRecord, Label: en("C"), Fields: []EventField{leaf}}
			b := EventField{Path: "b", Type: FieldRecord, Label: en("B"), Fields: []EventField{c}}
			d.Fields = append(d.Fields, EventField{Path: "a", Type: FieldRecord, Label: en("A"), Fields: []EventField{b}})
		}, "nest at most"),
	)

	It("accepts a connection setup on an add-on that holds connections", func() {
		d := typed()
		d.Setup = append(d.Setup, EventSetup{Name: "account", Type: SetupConnection, Label: en("Account")})
		Expect(validateTypedEvent(d, Capabilities{Connector: &ConnectorCapability{}})).To(Succeed())
	})

	It("accepts a resource setup on an add-on with resources, and refuses values or a path on a connection", func() {
		d := typed()
		d.Setup = append(d.Setup, EventSetup{Name: "db", Type: SetupResource, Label: en("Database"), Path: "database.id"})
		Expect(validateTypedEvent(d, Capabilities{})).To(MatchError(ContainSubstring("declares resources")))
		Expect(validateTypedEvent(d, Capabilities{Resources: &ResourceTools{}})).To(Succeed())
		d.Setup[len(d.Setup)-1].Path = "a..b"
		Expect(validateTypedEvent(d, Capabilities{Resources: &ResourceTools{}})).To(MatchError(ContainSubstring("dot path")))
		d.Setup[len(d.Setup)-1].Path = ""
		d.Setup[len(d.Setup)-1].Choices = []EventChoice{{ID: "a", Label: en("A")}}
		Expect(validateTypedEvent(d, Capabilities{Resources: &ResourceTools{}})).To(MatchError(ContainSubstring("host lists the resources")))
		d = typed()
		d.Setup = append(d.Setup, EventSetup{Name: "account", Type: SetupConnection, Label: en("Account"), Path: "account"})
		Expect(validateTypedEvent(d, Capabilities{Connector: &ConnectorCapability{}})).To(MatchError(ContainSubstring("no path")))
	})

	It("needs feature level 21 for a setup path", func() {
		d := typed()
		d.Setup[0].Path = "message.id"
		Expect(ValidateManifest(withEvents(19, d), compatible())).To(MatchError(ContainSubstring("must declare featureLevel 21")))
		Expect(withEvents(21, d).RequiredFeatureLevel()).To(Equal(ActionsFeatureLevel))
	})

	It("matches a payload against the setup choices that name a path", func() {
		d := EventDeclaration{Setup: []EventSetup{{Name: "db", Path: "database.id"}, {Name: "table", Path: "table.id"}, {Name: "note"}}}
		doc := map[string]string{"database.id": "db-1", "table.id": "t1"}
		lookup := func(p string) (string, bool) { v, ok := doc[p]; return v, ok }
		Expect(d.SetupMatches(nil, lookup)).To(BeTrue(), "no choice takes every event")
		Expect(d.SetupMatches(map[string]string{"db": "db-1"}, lookup)).To(BeTrue())
		Expect(d.SetupMatches(map[string]string{"db": "db-1", "table": "t1", "note": "x"}, lookup)).To(BeTrue(), "a setup with no path filters nothing")
		Expect(d.SetupMatches(map[string]string{"db": "db-2"}, lookup)).To(BeFalse())
		Expect(d.SetupMatches(map[string]string{"db": "db-1", "table": "t2"}, lookup)).To(BeFalse())
		delete(doc, "table.id")
		Expect(d.SetupMatches(map[string]string{"table": "t1"}, lookup)).To(BeFalse(), "a missing field does not match")
	})

	It("keeps examples compact so a manifest matches its own echo", func() {
		raw := strings.Replace(string(fixture()), `"schemaVersion"`, `"featureLevel":19,"schemaVersion"`, 1)
		var doc map[string]any
		Expect(json.Unmarshal([]byte(raw), &doc)).To(Succeed())
		caps := doc["capabilities"].(map[string]any)
		caps["events"] = []any{map[string]any{"type": doc["id"].(string) + ".job.done", "lifecycle": "occurred", "label": "A job ends", "fieldsVersion": 1,
			"fields": []any{map[string]any{"path": "job", "type": "record", "label": "Job", "example": json.RawMessage(`{ "id" :  "j1" }`),
				"fields": []any{map[string]any{"path": "id", "type": "text", "label": "ID"}}}}}}
		b, err := json.MarshalIndent(doc, "", "  ")
		Expect(err).NotTo(HaveOccurred())
		m, err := ParseManifest(b)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(m.Capabilities.Events[0].Fields[0].Example)).To(Equal(`{"id":"j1"}`))
		echo, err := json.Marshal(m.Capabilities)
		Expect(err).NotTo(HaveOccurred())
		var back Capabilities
		Expect(json.Unmarshal(echo, &back)).To(Succeed())
		Expect(back.Events).To(Equal(m.Capabilities.Events))
	})
})

var _ = Describe("Event payload validation", func() {
	en := func(s string) Localized { return Localized{Text: s} }
	d := EventDeclaration{Type: "sample.message.received", Lifecycle: EventOccurred, Label: en("A message arrives"), FieldsVersion: 1,
		Fields: []EventField{
			{Path: "message.subject", Type: FieldText, Label: en("Subject")},
			{Path: "message.size", Type: FieldNumber, Label: en("Size")},
			{Path: "message.unread", Type: FieldYesNo, Label: en("Unread")},
			{Path: "message.date", Type: FieldTime, Label: en("Date")},
			{Path: "message.from", Type: FieldRecord, Label: en("From"), Fields: []EventField{{Path: "address", Type: FieldText, Label: en("Address")}}},
			{Path: "message.to", Type: FieldList, Items: FieldRecord, Label: en("To"), Fields: []EventField{{Path: "address", Type: FieldText, Label: en("Address")}}},
			{Path: "message.labels", Type: FieldList, Items: FieldText, Label: en("Labels")},
		}}

	DescribeTable("accepts payloads whose declared fields have their types",
		func(payload string) { Expect(ValidateEventPayload(d, []byte(payload))).To(Succeed()) },
		Entry("every field", `{"message":{"subject":"Hi","size":12345678901234567890,"unread":false,"date":"2026-12-02T10:00:00+01:00",
			"from":{"address":"a@example.com","extra":1},"to":[{"address":"b@example.com"},null],"labels":["inbox","work"]},"other":[1,"x"]}`),
		Entry("a date alone", `{"message":{"date":"2026-12-02"}}`),
		Entry("missing and null fields", `{"message":{"subject":null}}`),
		Entry("an empty object", `{}`),
	)

	DescribeTable("refuses a payload that breaks its declaration, naming the path",
		func(payload, path string) {
			err := ValidateEventPayload(d, []byte(payload))
			var pe *EventPayloadError
			Expect(err).To(BeAssignableToTypeOf(pe))
			Expect(err.(*EventPayloadError).Path).To(Equal(path))
		},
		Entry("text as a number", `{"message":{"subject":7}}`, "message.subject"),
		Entry("a number as text", `{"message":{"size":"12"}}`, "message.size"),
		Entry("yes/no as text", `{"message":{"unread":"true"}}`, "message.unread"),
		Entry("a time that is not one", `{"message":{"date":"yesterday"}}`, "message.date"),
		Entry("a record as a list", `{"message":{"from":["a"]}}`, "message.from"),
		Entry("a nested field of another type", `{"message":{"from":{"address":false}}}`, "message.from.address"),
		Entry("a list item of another type", `{"message":{"labels":["inbox",3]}}`, "message.labels.1"),
		Entry("a record in a list with a bad field", `{"message":{"to":[{"address":1}]}}`, "message.to.0.address"),
		Entry("a list as a record", `{"message":{"to":{"address":"x"}}}`, "message.to"),
		Entry("not an object", `[1]`, ""),
		Entry("not JSON", `{"a":`, ""),
	)

	It("requires the key of an event about a thing, and checks only the key without fields", func() {
		old := EventDeclaration{Type: "sample.item.created", Lifecycle: EventCreated, Key: "item.id", Title: "item.name", Label: en("Added")}
		Expect(ValidateEventPayload(old, []byte(`{"item":{"id":"7","name":3}}`))).To(Succeed())
		Expect(ValidateEventPayload(old, []byte(`{"item":{"id":42}}`))).To(Succeed())
		Expect(ValidateEventPayload(old, []byte(`{"item":{"name":"x"}}`))).To(MatchError(ContainSubstring("item.id")))
		Expect(ValidateEventPayload(old, []byte(`{"item":{"id":""}}`))).To(MatchError(ContainSubstring("key")))
		big := `{"x":"` + strings.Repeat("a", MaxEventPayload) + `"}`
		Expect(ValidateEventPayload(old, []byte(big))).To(MatchError(ContainSubstring("larger than")))
	})
})

var _ = Describe("The /events route", func() {
	en := func(s string) Localized { return Localized{Text: s} }
	d := EventDeclaration{Type: "sample.message.received", Lifecycle: EventOccurred, Label: en("A message arrives"), FieldsVersion: 1,
		Detect: DetectWatch, DynamicFields: true,
		Fields: []EventField{{Path: "subject", Type: FieldText, Label: en("Subject")}},
		Setup:  []EventSetup{{Name: "folder", Type: SetupChoice, Label: en("Folder"), From: SetupFromDescribe}, {Name: "query", Type: SetupText, Label: en("Query")}}}
	poll := EventsRequest{Op: EventsPollOp, Type: d.Type, Cursor: "c1", Setup: map[string]string{"folder": "inbox"}}

	It("checks a request against the declaration", func() {
		Expect(poll.Validate(d)).To(Succeed())
		Expect(EventsRequest{Op: EventsDescribeOp, Type: d.Type}.Validate(d)).To(Succeed())
		Expect(EventsRequest{Op: "events.other", Type: d.Type}.Validate(d)).To(MatchError(ContainSubstring("unknown")))
		Expect(EventsRequest{Op: EventsPollOp, Type: "sample.other"}.Validate(d)).To(MatchError(ContainSubstring("another event type")))
		Expect(EventsRequest{Op: EventsPollOp, Type: d.Type, Setup: map[string]string{"box": "x"}}.Validate(d)).To(MatchError(ContainSubstring("no setup")))
		Expect(EventsRequest{Op: EventsPollOp, Type: d.Type, Cursor: strings.Repeat("c", MaxEventCursor+1)}.Validate(d)).To(MatchError(ContainSubstring("cursor")))
		emitted := d
		emitted.Detect, emitted.DynamicFields, emitted.Setup = DetectEmit, false, nil
		Expect(EventsRequest{Op: EventsPollOp, Type: d.Type}.Validate(emitted)).To(MatchError(ContainSubstring("not watched")))
		Expect(EventsRequest{Op: EventsDescribeOp, Type: d.Type}.Validate(emitted)).To(MatchError(ContainSubstring("nothing to describe")))
	})

	It("checks a poll answer: a cursor, no backlog on the first poll, the cap, dedupe keys and typed payloads", func() {
		ev := func(k, p string) PolledEvent { return PolledEvent{DedupeKey: k, Payload: json.RawMessage(p)} }
		Expect(EventsResponse{Cursor: "c2", Events: []PolledEvent{ev("1", `{"subject":"Hi"}`)}}.Validate(poll, d)).To(Succeed())
		Expect(EventsResponse{Cursor: "c1"}.Validate(poll, d)).To(Succeed())
		Expect(EventsResponse{}.Validate(poll, d)).To(MatchError(ContainSubstring("cursor")))
		first := poll
		first.Cursor = ""
		Expect(EventsResponse{Cursor: "c0", Events: []PolledEvent{ev("1", `{}`)}}.Validate(first, d)).To(MatchError(ContainSubstring("first poll")))
		many := make([]PolledEvent, MaxPollEvents+1)
		for i := range many {
			many[i] = ev(strings.Repeat("k", i+1), `{}`)
		}
		Expect(EventsResponse{Cursor: "c2", Events: many}.Validate(poll, d)).To(MatchError(ContainSubstring("at most 50")))
		Expect(EventsResponse{Cursor: "c2", Events: []PolledEvent{ev("1", `{}`), ev("1", `{}`)}}.Validate(poll, d)).To(MatchError(ContainSubstring("dedupe_key")))
		Expect(EventsResponse{Cursor: "c2", Events: []PolledEvent{ev("", `{}`)}}.Validate(poll, d)).To(MatchError(ContainSubstring("dedupe_key")))
		Expect(EventsResponse{Cursor: "c2", Events: []PolledEvent{ev("1", `{"subject":1}`)}}.Validate(poll, d)).To(MatchError(ContainSubstring("subject")))
		Expect(EventsResponse{Cursor: "c2", RetryAfter: -1}.Validate(poll, d)).To(MatchError(ContainSubstring("retry_after")))
	})

	It("checks a describe answer: new fields and values only for describe choices", func() {
		desc := EventsRequest{Op: EventsDescribeOp, Type: d.Type}
		ok := EventsResponse{Fields: []EventField{{Path: "columns.status", Type: FieldText, Label: en("Status")}},
			Choices: map[string][]EventChoice{"folder": {{ID: "inbox", Label: en("Inbox")}}}}
		Expect(ok.Validate(desc, d)).To(Succeed())
		Expect(EventsResponse{Fields: []EventField{{Path: "subject", Type: FieldText, Label: en("S")}}}.Validate(desc, d)).To(MatchError(ContainSubstring("repeat")))
		Expect(EventsResponse{Choices: map[string][]EventChoice{"query": {{ID: "x", Label: en("X")}}}}.Validate(desc, d)).To(MatchError(ContainSubstring("does not take values")))
		Expect(EventsResponse{Cursor: "c"}.Validate(desc, d)).To(MatchError(ContainSubstring("no events")))
		Expect(EventsResponse{Fields: []EventField{{Path: "x", Type: "blob", Label: en("X")}}}.Validate(desc, d)).To(MatchError(ContainSubstring("type must be")))
	})
})

var _ = Describe("Sample payloads", func() {
	It("builds a payload from the examples that validates", func() {
		en := Localized{Text: "x"}
		d := EventDeclaration{Type: "sample.job.done", Lifecycle: EventOccurred, Label: en, FieldsVersion: 1, Fields: []EventField{
			{Path: "job.id", Type: FieldText, Label: en, Example: json.RawMessage(`"j1"`)},
			{Path: "job.took", Type: FieldNumber, Label: en, Example: json.RawMessage(`12`)},
			{Path: "job.owner", Type: FieldRecord, Label: en, Fields: []EventField{{Path: "name", Type: FieldText, Label: en, Example: json.RawMessage(`"Sam"`)}}},
			{Path: "job.note", Type: FieldText, Label: en},
		}}
		p, err := SamplePayload(d)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(p)).To(MatchJSON(`{"job":{"id":"j1","took":12,"owner":{"name":"Sam"}}}`))
		Expect(ValidateEventPayload(d, p)).To(Succeed())
	})
})
