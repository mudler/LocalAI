package triggers

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

var _ = Describe("Only when", func() {
	call := func(contentType, body string) Event {
		return Event{Source: "anything", Type: "event", Hook: true, ContentType: contentType, Payload: []byte(body)}
	}
	trigger := func(cs ...fields.Condition) Trigger {
		t := goodEvent()
		t.Source, t.EventType, t.Matches, t.Conditions = SourceWebhook, "", nil, cs
		return t
	}

	It("takes any sender on a webhook, and only hook calls that way", func() {
		Expect(trigger().MatchesEvent(call("application/json", `{}`))).To(BeTrue())
		Expect(trigger().MatchesEvent(Event{Source: "other", Payload: []byte(`{}`)})).To(BeFalse())
	})

	It("tests typed conditions and patterns on the whole object", func() {
		t := trigger(fields.Condition{Path: "room", Op: fields.Matches, Value: `^room-\d+$`},
			fields.Condition{Path: "guests", Type: fields.Number, Op: fields.Gt, Value: "2"})
		Expect(t.MatchesEvent(call("application/json", `{"room":"room-7","guests":3}`))).To(BeTrue())
		Expect(t.MatchesEvent(call("application/json", `{"room":"hall","guests":3}`))).To(BeFalse())
		Expect(t.MatchesEvent(call("application/json", `{"room":"room-7"}`))).To(BeFalse())
		Expect(t.MatchesEvent(call("application/x-www-form-urlencoded", `room=room-7&guests=5`))).To(BeTrue())
	})

	It("starts nothing without a required field", func() {
		t := trigger()
		t.Fields = []DataField{{Field: fields.Field{Path: "name", Type: fields.Text}, Required: true}}
		Expect(t.MatchesEvent(call("application/json", `{"name":"Sam"}`))).To(BeTrue())
		Expect(t.MatchesEvent(call("application/json", `{"name":null}`))).To(BeFalse())
	})

	It("leaves the conditions of a watch to the reminder pass", func() {
		t := trigger(fields.Condition{Path: "title", Op: fields.Is, Value: "a"})
		t.Watch = &WatchRule{}
		Expect(t.MatchesEvent(call("application/json", `{}`))).To(BeTrue())
		Expect(t.ConditionsHold(call("application/json", `{}`))).To(BeFalse())
	})

	It("refuses a bad pattern, too many conditions and conditions on a schedule", func() {
		Expect(trigger(fields.Condition{Path: "a", Op: fields.Matches, Value: "(?=x)"}).Validate()).To(MatchError(ContainSubstring("pattern")))
		many := make([]fields.Condition, MaxConditions+1)
		for i := range many {
			many[i] = fields.Condition{Path: "a", Op: fields.Exists}
		}
		Expect(trigger(many...).Validate()).To(HaveOccurred())
		s := sampleSchedule()
		s.Conditions = []fields.Condition{{Path: "a", Op: fields.Exists}}
		Expect(s.Validate()).To(MatchError(ContainSubstring("take")))
	})
})

func sampleSchedule() Trigger {
	return Trigger{ID: "s", Owner: "u", Name: "n", Prompt: "p", Kind: KindSchedule, Schedule: "daily 08:00", TZ: "UTC", Model: "m"}
}
