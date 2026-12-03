package fields_test

import (
	"encoding/json"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

const mail = `{
  "message": {
    "id": 12345678901234567890,
    "subject": "Invoice 42 for March",
    "from": {"name": "Sam", "address": "sam@example.com"},
    "to": [{"name": "Ana", "address": "ana@example.com"}, {"name": "Bo", "address": "bo@example.org"}],
    "labels": ["inbox", "billing"],
    "size": 2048,
    "amount": "199.90",
    "flagged": "true",
    "has_attachment": false,
    "date": "2026-12-01T09:30:00Z",
    "day": "2026-12-01",
    "empty": [],
    "nothing": null
  }
}`

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func doc() any {
	d, err := fields.Decode([]byte(mail))
	Expect(err).NotTo(HaveOccurred())
	return d
}

var _ = Describe("Lookup", func() {
	It("gives the value with the type of its JSON kind", func() {
		d := doc()
		for path, want := range map[string]fields.Type{
			"message.subject": fields.Text, "message.size": fields.Number, "message.has_attachment": fields.YesNo,
			"message.to": fields.List, "message.from": fields.Record, "message.to.1.address": fields.Text,
		} {
			_, typ, ok := fields.Lookup(d, path)
			Expect(ok).To(BeTrue(), path)
			Expect(typ).To(Equal(want), path)
		}
		v, typ, ok := fields.Lookup(d, "message.nothing")
		Expect(ok).To(BeTrue())
		Expect(v).To(BeNil())
		Expect(typ).To(BeEmpty())
		_, _, ok = fields.Lookup(d, "message.to.7.address")
		Expect(ok).To(BeFalse())
		_, _, ok = fields.Lookup(d, "message.subject.more")
		Expect(ok).To(BeFalse())
	})
	It("keeps every digit of a large number", func() {
		v, _, _ := fields.Lookup(doc(), "message.id")
		s, ok := fields.ScalarText(v)
		Expect(ok).To(BeTrue())
		Expect(s).To(Equal("12345678901234567890"))
	})
	It("refuses trailing data", func() {
		_, err := fields.Decode([]byte(`{"a":1} {"b":2}`))
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Object", func() {
	It("uses a JSON object as it is", func() {
		Expect(fields.Object("application/json", []byte(`{"a":1}`))).To(HaveKeyWithValue("a", json.Number("1")))
	})
	It("wraps a JSON array or scalar in body", func() {
		Expect(fields.Object("application/json", []byte(`[1,2]`))).To(Equal(map[string]any{"body": []any{json.Number("1"), json.Number("2")}}))
		Expect(fields.Object("", []byte(`"hi"`))).To(Equal(map[string]any{"body": "hi"}))
	})
	It("reads a form, with a list for a repeated key", func() {
		got := fields.Object("application/x-www-form-urlencoded; charset=utf-8", []byte("a=1&b=x&b=y"))
		Expect(got).To(Equal(map[string]any{"a": "1", "b": []any{"x", "y"}}))
	})
	It("keeps any other body as text", func() {
		Expect(fields.Object("text/plain", []byte("hello {"))).To(Equal(map[string]any{"body": "hello {"}))
	})
})

var _ = Describe("Fields", func() {
	mailFields := []fields.Field{
		{Path: "message.from", Type: fields.Record, Fields: []fields.Field{{Path: "address", Type: fields.Text}, {Path: "name", Type: fields.Text}}},
		{Path: "message.to", Type: fields.List, Items: fields.Record, Fields: []fields.Field{{Path: "address", Type: fields.Text}}},
		{Path: "message.subject", Type: fields.Text},
	}
	It("accepts a valid declaration and finds nested fields", func() {
		Expect(fields.CheckFields(mailFields)).To(Succeed())
		f, ok := fields.Find(mailFields, "message.from.address")
		Expect(ok).To(BeTrue())
		Expect(f.Type).To(Equal(fields.Text))
		f, ok = fields.Find(mailFields, "message.to.address")
		Expect(ok).To(BeTrue())
		Expect(f.Path).To(Equal("address"))
		_, ok = fields.Find(mailFields, "message.cc")
		Expect(ok).To(BeFalse())
	})
	DescribeTable("refuses a bad declaration",
		func(fs []fields.Field) { Expect(fields.CheckFields(fs)).NotTo(Succeed()) },
		Entry("empty path", []fields.Field{{Type: fields.Text}}),
		Entry("bad path", []fields.Field{{Path: "a..b", Type: fields.Text}}),
		Entry("unknown type", []fields.Field{{Path: "a", Type: "date"}}),
		Entry("twice", []fields.Field{{Path: "a", Type: fields.Text}, {Path: "a", Type: fields.Number}}),
		Entry("items on a text", []fields.Field{{Path: "a", Type: fields.Text, Items: fields.Text}}),
		Entry("list of lists", []fields.Field{{Path: "a", Type: fields.List, Items: fields.List}}),
		Entry("fields on a list of text", []fields.Field{{Path: "a", Type: fields.List, Items: fields.Text, Fields: []fields.Field{{Path: "b", Type: fields.Text}}}}),
		Entry("bad nested field", []fields.Field{{Path: "a", Type: fields.Record, Fields: []fields.Field{{Path: "b", Type: "x"}}}}),
	)
})

func holds(c fields.Condition) bool {
	k, err := fields.Compile(c)
	Expect(err).NotTo(HaveOccurred(), "%+v", c)
	return k.Holds(doc(), now)
}

var _ = Describe("Conditions", func() {
	DescribeTable("on each type",
		func(c fields.Condition, want bool) { Expect(holds(c)).To(Equal(want)) },
		// text
		Entry("is, exact", fields.Condition{Path: "message.subject", Type: fields.Text, Op: fields.Is, Value: "Invoice 42 for March"}, true),
		Entry("is, case differs", fields.Condition{Path: "message.subject", Type: fields.Text, Op: fields.Is, Value: "invoice 42 for march"}, false),
		Entry("is, ignore case", fields.Condition{Path: "message.subject", Type: fields.Text, Op: fields.Is, Value: "invoice 42 for march", IgnoreCase: true}, true),
		Entry("is not", fields.Condition{Path: "message.subject", Type: fields.Text, Op: fields.IsNot, Value: "x"}, true),
		Entry("is not on a missing path", fields.Condition{Path: "message.cc", Type: fields.Text, Op: fields.IsNot, Value: "x"}, false),
		Entry("contains", fields.Condition{Path: "message.subject", Type: fields.Text, Op: fields.Contains, Value: "Invoice"}, true),
		Entry("starts with, ignore case", fields.Condition{Path: "message.subject", Op: fields.StartsWith, Value: "INVOICE", IgnoreCase: true}, true),
		Entry("matches", fields.Condition{Path: "message.subject", Type: fields.Text, Op: fields.Matches, Value: `^Invoice \d+`}, true),
		Entry("matches, ignore case", fields.Condition{Path: "message.subject", Type: fields.Text, Op: fields.Matches, Value: `^invoice`, IgnoreCase: true}, true),
		Entry("text op on a number", fields.Condition{Path: "message.size", Type: fields.Text, Op: fields.Is, Value: "2048"}, true),
		Entry("text op on a record", fields.Condition{Path: "message.from", Op: fields.Is, Value: "Sam"}, false),
		// number
		Entry("number gt", fields.Condition{Path: "message.size", Type: fields.Number, Op: fields.Gt, Value: "1000"}, true),
		Entry("number le", fields.Condition{Path: "message.size", Type: fields.Number, Op: fields.Le, Value: "2048"}, true),
		Entry("number from text", fields.Condition{Path: "message.amount", Type: fields.Number, Op: fields.Ge, Value: "199.9"}, true),
		Entry("number from a text that is not one", fields.Condition{Path: "message.subject", Type: fields.Number, Op: fields.Ne, Value: "1"}, false),
		Entry("number eq, large id", fields.Condition{Path: "message.id", Op: fields.Eq, Value: "12345678901234567890"}, true),
		Entry("number eq, large id off by one", fields.Condition{Path: "message.id", Op: fields.Eq, Value: "12345678901234567891"}, false),
		Entry("number on a yes/no", fields.Condition{Path: "message.has_attachment", Op: fields.Eq, Value: "0"}, false),
		// yes/no
		Entry("is no", fields.Condition{Path: "message.has_attachment", Type: fields.YesNo, Op: fields.IsNo}, true),
		Entry("is yes from text", fields.Condition{Path: "message.flagged", Type: fields.YesNo, Op: fields.IsYes}, true),
		Entry("is yes on other text", fields.Condition{Path: "message.subject", Type: fields.YesNo, Op: fields.IsYes}, false),
		// time
		Entry("before", fields.Condition{Path: "message.date", Type: fields.Time, Op: fields.Before, Value: "2026-12-02"}, true),
		Entry("after", fields.Condition{Path: "message.date", Type: fields.Time, Op: fields.After, Value: "2026-12-01T10:00:00+01:00"}, true),
		Entry("a date alone is midnight UTC", fields.Condition{Path: "message.day", Type: fields.Time, Op: fields.Before, Value: "2026-12-01T00:00:01Z"}, true),
		Entry("within the last 3h", fields.Condition{Path: "message.date", Type: fields.Time, Op: fields.WithinLast, Value: "3h"}, true),
		Entry("within the last 2h", fields.Condition{Path: "message.date", Type: fields.Time, Op: fields.WithinLast, Value: "2h"}, false),
		Entry("within the next 1d", fields.Condition{Path: "message.date", Type: fields.Time, Op: fields.WithinNext, Value: "1d"}, false),
		Entry("time on text", fields.Condition{Path: "message.subject", Type: fields.Time, Op: fields.Before, Value: "2030-01-01"}, false),
		// list
		Entry("any item", fields.Condition{Path: "message.labels", Type: fields.List, Items: fields.Text, Op: fields.Is, Value: "billing"}, true),
		Entry("every item", fields.Condition{Path: "message.labels", Type: fields.List, Items: fields.Text, Op: fields.Is, Value: "billing", Every: true}, false),
		Entry("every item, all match", fields.Condition{Path: "message.labels", Type: fields.List, Items: fields.Text, Op: fields.Matches, Value: "^[a-z]+$", Every: true}, true),
		Entry("any item of an undeclared list", fields.Condition{Path: "message.labels", Op: fields.Matches, Value: "^inb"}, true),
		Entry("empty", fields.Condition{Path: "message.empty", Type: fields.List, Op: fields.Empty}, true),
		Entry("not empty", fields.Condition{Path: "message.labels", Type: fields.List, Op: fields.Empty}, false),
		Entry("count", fields.Condition{Path: "message.to", Type: fields.List, Op: fields.Count, Cmp: fields.Eq, Value: "2"}, true),
		Entry("count gt", fields.Condition{Path: "message.to", Op: fields.Count, Cmp: fields.Gt, Value: "2"}, false),
		Entry("any item of an empty list", fields.Condition{Path: "message.empty", Type: fields.List, Op: fields.Is, Value: "x"}, false),
		Entry("every item of an empty list", fields.Condition{Path: "message.empty", Type: fields.List, Op: fields.Is, Value: "x", Every: true}, false),
		Entry("a list op on text", fields.Condition{Path: "message.subject", Op: fields.Empty}, false),
		// record and presence
		Entry("record exists", fields.Condition{Path: "message.from", Type: fields.Record, Op: fields.Exists}, true),
		Entry("record does not exist", fields.Condition{Path: "message.reply_to", Type: fields.Record, Op: fields.NotExists}, true),
		Entry("null does not exist", fields.Condition{Path: "message.nothing", Op: fields.NotExists}, true),
		Entry("null fails is", fields.Condition{Path: "message.nothing", Op: fields.Is, Value: ""}, false),
		Entry("null fails exists", fields.Condition{Path: "message.nothing", Op: fields.Exists}, false),
		Entry("missing fails every other operator", fields.Condition{Path: "message.cc", Op: fields.Empty}, false),
	)

	It("reads a field of each record of a list, for the any-item rule", func() {
		v, typ, ok := fields.Lookup(doc(), "message.to.address")
		Expect(ok).To(BeTrue())
		Expect(typ).To(Equal(fields.List))
		Expect(v).To(Equal([]any{"ana@example.com", "bo@example.org"}))
		Expect(holds(fields.Condition{Path: "message.to.address", Type: fields.List, Items: fields.Text, Op: fields.Matches, Value: `@example\.org$`})).To(BeTrue())
		Expect(holds(fields.Condition{Path: "message.to.address", Type: fields.List, Items: fields.Text, Op: fields.Matches, Value: `@example\.org$`, Every: true})).To(BeFalse())
		Expect(holds(fields.Condition{Path: "message.to.name", Op: fields.Is, Value: "Bo"})).To(BeTrue())
		_, _, ok = fields.Lookup(doc(), "message.to.phone")
		Expect(ok).To(BeFalse(), "no item has it")
		_, _, ok = fields.Lookup(doc(), "message.labels.x")
		Expect(ok).To(BeFalse())
	})

	It("joins a fan-out inside a fan-out, and keeps a list that an item holds", func() {
		d := map[string]any{"threads": []any{
			map[string]any{"messages": []any{map[string]any{"tags": []any{"a", "b"}}, map[string]any{"tags": []any{"c"}}}},
			map[string]any{"messages": []any{map[string]any{"tags": []any{}}}},
		}}
		v, _, ok := fields.Lookup(d, "threads.messages.tags")
		Expect(ok).To(BeTrue())
		Expect(v).To(Equal([]any{[]any{"a", "b"}, []any{"c"}, []any{}}))
	})

	It("works past the stored trim, on the full object", func() {
		big := `{"pad":"` + strings.Repeat("x", 20000) + `","flag":"late"}`
		d, err := fields.Decode([]byte(big))
		Expect(err).NotTo(HaveOccurred())
		k, err := fields.Compile(fields.Condition{Path: "flag", Op: fields.Is, Value: "late"})
		Expect(err).NotTo(HaveOccurred())
		Expect(k.Holds(d, now)).To(BeTrue())
	})

	It("fails an every-item condition when an item lacks the field", func() {
		d := map[string]any{"to": []any{map[string]any{"domain": "corp.com"}, map[string]any{"name": "no domain"}}}
		k, err := fields.Compile(fields.Condition{Path: "to.domain", Type: fields.List, Items: fields.Text, Op: fields.Is, Value: "corp.com", Every: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(k.Holds(d, now)).To(BeFalse(), "an item without the field is not one that matches")
		d["to"] = []any{map[string]any{"domain": "corp.com"}, map[string]any{"domain": "corp.com"}}
		Expect(k.Holds(d, now)).To(BeTrue())
	})

	It("reads a number of outside data in a short time, and a huge exponent is no number", func() {
		list := make([]any, 2000)
		for i := range list {
			list[i] = "1e999999"
		}
		k, err := fields.Compile(fields.Condition{Path: "n", Type: fields.List, Items: fields.Number, Op: fields.Gt, Value: "1", Every: true})
		Expect(err).NotTo(HaveOccurred())
		start := time.Now()
		Expect(k.Holds(map[string]any{"n": list}, now)).To(BeFalse())
		Expect(time.Since(start)).To(BeNumerically("<", time.Second))
		k, err = fields.Compile(fields.Condition{Path: "n", Type: fields.Number, Op: fields.Gt, Value: "1"})
		Expect(err).NotTo(HaveOccurred())
		Expect(k.Holds(map[string]any{"n": strings.Repeat("9", 100000)}, now)).To(BeFalse(), "a text that long is no number")
		Expect(k.Holds(map[string]any{"n": "1e300"}, now)).To(BeTrue())
	})

	It("tests a set of conditions with all and any", func() {
		s, err := fields.CompileAll([]fields.Condition{
			{Path: "message.size", Op: fields.Gt, Value: "1"},
			{Path: "message.subject", Op: fields.Is, Value: "nope"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(s.All(doc(), now)).To(BeFalse())
		Expect(s.Any(doc(), now)).To(BeTrue())
		Expect(fields.Set{}.All(doc(), now)).To(BeTrue())
		Expect(fields.Set{}.Any(doc(), now)).To(BeFalse())
	})

	DescribeTable("refuses a condition at compile time",
		func(c fields.Condition) {
			_, err := fields.Compile(c)
			Expect(err).To(HaveOccurred())
		},
		Entry("no path", fields.Condition{Op: fields.Exists}),
		Entry("unknown type", fields.Condition{Path: "a", Type: "date", Op: fields.Exists}),
		Entry("unknown item type", fields.Condition{Path: "a", Type: fields.List, Items: "x", Op: fields.Empty}),
		Entry("text op on a number", fields.Condition{Path: "a", Type: fields.Number, Op: fields.Contains, Value: "1"}),
		Entry("op on a record", fields.Condition{Path: "a", Type: fields.Record, Op: fields.Is, Value: "1"}),
		Entry("unknown op", fields.Condition{Path: "a", Op: "like"}),
		Entry("bad pattern", fields.Condition{Path: "a", Op: fields.Matches, Value: "("}),
		Entry("backreference is not RE2", fields.Condition{Path: "a", Op: fields.Matches, Value: `(a)\1`}),
		Entry("long pattern", fields.Condition{Path: "a", Op: fields.Matches, Value: strings.Repeat("a", fields.MaxPattern+1)}),
		Entry("bad number", fields.Condition{Path: "a", Op: fields.Gt, Value: "ten"}),
		Entry("a fraction", fields.Condition{Path: "a", Op: fields.Gt, Value: "1/2"}),
		Entry("bad time", fields.Condition{Path: "a", Op: fields.Before, Value: "yesterday"}),
		Entry("bad span", fields.Condition{Path: "a", Op: fields.WithinLast, Value: "-2h"}),
		Entry("count without a comparison", fields.Condition{Path: "a", Op: fields.Count, Value: "2"}),
		Entry("item op of the wrong item type", fields.Condition{Path: "a", Type: fields.List, Items: fields.Number, Op: fields.Contains, Value: "x"}),
	)
	It("names the condition that failed", func() {
		_, err := fields.CompileAll([]fields.Condition{{Path: "a", Op: fields.Exists}, {Path: "b", Op: fields.Matches, Value: "("}})
		Expect(err).To(MatchError(ContainSubstring("condition 2 (b)")))
	})
})
