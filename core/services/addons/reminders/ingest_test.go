// SPDX-License-Identifier: MIT
package reminders_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// countingStore answers Count with fixed numbers, to stand at a bound.
type countingStore struct {
	reminders.Store
	inResource, inAddon int
}

func (s countingStore) Count(context.Context, string, string) (int, int, error) {
	return s.inResource, s.inAddon, nil
}

var _ = Describe("taking a report of an add-on", func() {
	var (
		ctx       context.Context
		store     reminders.Store
		in        *reminders.Ingest
		now, due  time.Time
		withdrawn []reminders.Mark
		moved     []reminders.ThingID
	)
	BeforeEach(func() {
		ctx = context.Background()
		var err error
		store, err = reminders.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		now = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
		due = now.Add(24 * time.Hour)
		withdrawn, moved = nil, nil
		in = &reminders.Ingest{Store: store, Now: func() time.Time { return now },
			Withdraw: func(_ context.Context, m []reminders.Mark) error { withdrawn = append(withdrawn, m...); return nil },
			Moved:    func(_ context.Context, id reminders.ThingID) error { moved = append(moved, id); return nil }}
	})

	decl := func(lifecycle string) contract.EventDeclaration {
		d := contract.EventDeclaration{Type: "notes.note." + lifecycle, Lifecycle: lifecycle, Key: "note.id", Title: "note.title"}
		if lifecycle != contract.EventDeleted {
			d.Anchor = &contract.EventAnchor{Time: "note.due", Zone: "note.zone", AllDay: "note.allDay", Following: "note.later"}
			d.Recipients, d.Detail, d.Overdue = "note.people", "note.place", true
			d.Link = "folders/{note.folder}?note={key}"
		}
		return d
	}
	payload := func(fields map[string]any) []byte {
		note := map[string]any{"id": "7", "title": "Pay the rent", "due": due.Format(time.RFC3339), "zone": "Europe/Rome",
			"people": []string{"alice", "bob"}, "place": "At the bank", "folder": "home"}
		for k, v := range fields {
			if v == nil {
				delete(note, k)
				continue
			}
			note[k] = v
		}
		raw, err := json.Marshal(map[string]any{"note": note})
		Expect(err).NotTo(HaveOccurred())
		return raw
	}
	report := func(lifecycle string, fields map[string]any) reminders.Report {
		return reminders.Report{Addon: "notes", Resource: "r1", Decl: decl(lifecycle), Payload: payload(fields)}
	}
	apply := func(r reminders.Report) string {
		GinkgoHelper()
		out, err := in.Apply(ctx, r)
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	things := func(resource string) []reminders.Thing {
		GinkgoHelper()
		list, err := store.Things(ctx, "notes", resource)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	only := func() reminders.Thing {
		GinkgoHelper()
		list := things("r1")
		Expect(list).To(HaveLen(1))
		return list[0]
	}
	claim := func(user string) reminders.Mark {
		GinkgoHelper()
		m := reminders.Mark{Token: "token-" + user, ThingID: reminders.ThingID{Addon: "notes", Resource: "r1", Key: "7"},
			User: user, Kind: reminders.MarkAhead, Due: now}
		won, err := store.Claim(ctx, m)
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeTrue())
		return m
	}
	marksOf := func(user string) []reminders.Mark {
		GinkgoHelper()
		list, err := store.Marks(ctx, user, "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		return list
	}

	It("records the thing under the resource of the report", func() {
		Expect(apply(report("created", map[string]any{"later": []string{due.Add(48 * time.Hour).Format(time.RFC3339)}}))).To(BeEmpty())
		Expect(only()).To(Equal(reminders.Thing{
			ThingID: reminders.ThingID{Addon: "notes", Resource: "r1", Key: "7"},
			At:      due, Following: []time.Time{due.Add(48 * time.Hour)}, Zone: "Europe/Rome", Overdue: true,
			Title: "Pay the rent", Detail: "At the bank", Link: "folders/home?note=7",
			Recipients: []string{"alice", "bob"}, Since: now,
		}))
	})

	It("keeps one short line of text, and the first 16 recipients that are text, once each", func() {
		people := []any{"alice", "alice", 4, nil, "", map[string]any{"id": "x"}, strings.Repeat("p", 256)}
		for i := range 20 {
			people = append(people, fmt.Sprintf("u%02d", i))
		}
		apply(report("created", map[string]any{"people": people, "title": strings.Repeat("é", 200) + "\nsecond", "place": "one\u0000\ttwo\nthree"}))
		t := only()
		Expect(t.Recipients).To(HaveLen(contract.MaxReminderRecipients))
		Expect(t.Recipients[:2]).To(Equal([]string{"alice", "u00"}))
		Expect(t.Title).To(Equal(strings.Repeat("é", 140)))
		Expect(t.Detail).To(Equal("onetwo"))
	})

	It("answers skipped and stores nothing for a report with no resource", func() {
		r := report("created", nil)
		r.Resource = ""
		Expect(apply(r)).To(Equal(contract.RemindersSkipped))
		r.Resource = "r" + strings.Repeat("a", 64) // longer than any resource ID of the host
		Expect(apply(r)).To(Equal(contract.RemindersSkipped))
		Expect(store.Addons(ctx)).To(BeEmpty())
	})

	It("leaves an event that is no reminder source alone", func() {
		r := report("created", nil)
		r.Decl.Recipients, r.Decl.Detail, r.Decl.Overdue = "", "", false
		Expect(apply(r)).To(BeEmpty())
		Expect(things("r1")).To(BeEmpty())
	})

	It("refuses a thing with no ID, or an ID the store cannot keep", func() {
		longest := strings.Repeat("k", 255-len("notes:"))
		apply(report("created", map[string]any{"id": longest}))
		Expect(only().Key).To(Equal(longest))
		for _, id := range []any{nil, "", longest + "k", "a\u0000b"} {
			for _, lifecycle := range []string{"created", "deleted"} {
				_, err := in.Apply(ctx, report(lifecycle, map[string]any{"id": id}))
				Expect(err).To(MatchError(reminders.ErrBadReport), "%q %s", id, lifecycle)
			}
		}
		Expect(things("r1")).To(HaveLen(1))
	})

	It("removes the thing and its notices on a deleted event", func() {
		apply(report("created", nil))
		mark := claim("alice")
		Expect(apply(report("deleted", nil))).To(BeEmpty())
		Expect(things("r1")).To(BeEmpty())
		Expect(marksOf("alice")).To(BeEmpty())
		Expect(withdrawn).To(HaveLen(1))
		Expect(withdrawn[0].Token).To(Equal(mark.Token))
	})

	It("never removes the thing of another resource or another add-on", func() {
		apply(report("created", nil))
		r := report("deleted", nil)
		r.Resource = "r2"
		apply(r)
		r = report("deleted", nil)
		r.Addon = "other"
		apply(r)
		Expect(things("r1")).To(HaveLen(1))
		Expect(withdrawn).To(BeEmpty())
	})

	It("removes a thing that no longer has a time", func() {
		apply(report("created", nil))
		claim("alice")
		Expect(apply(report("updated", map[string]any{"due": nil}))).To(BeEmpty())
		Expect(things("r1")).To(BeEmpty())
		Expect(withdrawn).To(HaveLen(1))
	})

	It("withdraws the old notice when the thing moves", func() {
		apply(report("created", nil))
		mark := claim("alice")
		now = now.Add(time.Hour)
		apply(report("updated", map[string]any{"due": due.Add(time.Hour).Format(time.RFC3339)}))
		Expect(withdrawn).To(HaveLen(1))
		Expect(withdrawn[0].Token).To(Equal(mark.Token))
		Expect(moved).To(Equal([]reminders.ThingID{mark.ThingID}))
		Expect(only().Since).To(Equal(now))
		Expect(marksOf("alice")).To(HaveLen(1), "the claim stays: the old reminder is never sent again")
	})

	It("withdraws the notice of a person who is no longer a recipient, and of nobody else", func() {
		apply(report("created", nil))
		claim("alice")
		bob := claim("bob")
		apply(report("updated", map[string]any{"people": []string{"alice", "carol"}}))
		Expect(withdrawn).To(HaveLen(1))
		Expect(withdrawn[0].Token).To(Equal(bob.Token))
	})

	It("keeps the notices when only the words or the people who join change", func() {
		apply(report("created", nil))
		claim("alice")
		apply(report("updated", map[string]any{"title": "Pay it", "people": []string{"alice", "bob", "carol"}}))
		Expect(only().Title).To(Equal("Pay it"))
		Expect(withdrawn).To(BeEmpty())
	})

	It("changes nothing and marks nothing for an identical report", func() {
		apply(report("created", nil))
		claim("alice")
		first, marks := only(), marksOf("alice")
		now = now.Add(time.Hour)
		Expect(apply(report("updated", nil))).To(BeEmpty())
		Expect(only()).To(Equal(first))
		Expect(marksOf("alice")).To(Equal(marks))
		Expect(withdrawn).To(BeEmpty())
		Expect(moved).To(BeEmpty())
	})

	It("stores nothing in an incognito call, answers skipped, and still removes on deleted", func() {
		apply(report("created", nil))
		ctx = privacy.WithLevel(ctx, privacy.ZeroRetention)
		Expect(apply(report("updated", map[string]any{"title": "Secret"}))).To(Equal(contract.RemindersSkipped))
		Expect(apply(report("created", map[string]any{"id": "8"}))).To(Equal(contract.RemindersSkipped))
		Expect(only().Title).To(Equal("Pay the rent"))
		Expect(apply(report("deleted", nil))).To(BeEmpty())
		Expect(things("r1")).To(BeEmpty())
	})

	It("keeps nothing on disk for zero retention", func() {
		path := filepath.Join(GinkgoT().TempDir(), "reminders.json")
		file, err := reminders.NewFileStore(path)
		Expect(err).NotTo(HaveOccurred())
		in.Store = file
		ctx = privacy.WithLevel(ctx, privacy.ZeroRetention)
		apply(report("created", nil))
		_, err = os.Stat(path)
		Expect(os.IsNotExist(err)).To(BeTrue())
	})

	DescribeTable("answers full at the bound, and still takes a change of a known thing",
		func(inResource, inAddon int) {
			apply(report("created", nil))
			in.Store = countingStore{Store: store, inResource: inResource, inAddon: inAddon}
			Expect(apply(report("created", map[string]any{"id": "8"}))).To(Equal(contract.RemindersFull))
			Expect(things("r1")).To(HaveLen(1))
			Expect(apply(report("updated", map[string]any{"title": "Pay it"}))).To(BeEmpty())
			Expect(only().Title).To(Equal("Pay it"))
		},
		Entry("of the resource", 5000, 5000),
		Entry("of the add-on", 1, 20000),
	)

	It("takes the report when a notice cannot be withdrawn: the record is what stops reminders", func() {
		apply(report("created", nil))
		claim("alice")
		in.Withdraw = func(context.Context, []reminders.Mark) error { return errors.New("the inbox is down") }
		apply(report("deleted", nil))
		Expect(things("r1")).To(BeEmpty())
	})

	It("needs no hooks", func() {
		in.Withdraw, in.Moved, in.Now = nil, nil, nil
		apply(report("created", nil))
		claim("alice")
		apply(report("updated", map[string]any{"due": due.Add(time.Hour).Format(time.RFC3339)}))
		apply(report("deleted", nil))
		Expect(things("r1")).To(BeEmpty())
	})
})
