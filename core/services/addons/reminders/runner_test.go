// SPDX-License-Identifier: MIT
package reminders_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type chatMessage struct {
	binding, text, hint string
	actions             []contract.MessageAction
}

// fakeHost allows everything unless a spec says otherwise.
type fakeHost struct {
	access    map[string]reminders.Access  // by user
	accessErr map[string]error             // by user
	consent   map[string]reminders.Consent // by purpose
	sent      []chatMessage
	everyone  bool
	gone      map[string]bool // by resource
	silent    map[string]bool // add-ons with no reminder source
	goneErr   error
	remindErr error
	down      map[string]bool // chats that take no message
	name      string          // of the resource, "" for none
	named     int             // how often the name was asked for
	// A hanging chat answers when its context ends, a deaf one when freed.
	hang  map[string]bool
	deaf  map[string]chan struct{}
	asked atomic.Int32 // calls into deaf chats
}

func (h *fakeHost) Access(_ context.Context, user, _, _ string) (reminders.Access, error) {
	return h.access[user], h.accessErr[user]
}

func (h *fakeHost) Consent(_ context.Context, _, _, purpose string) (reminders.Consent, error) {
	return h.consent[purpose], nil
}

func (h *fakeHost) Facts(context.Context, string) (hostops.AddonFacts, bool, error) {
	return hostops.AddonFacts{Name: "Notes", Pages: []string{"folders"}}, true, nil
}

func (h *fakeHost) ResourceName(context.Context, string, string, string) (string, error) {
	h.named++
	if h.name != "" {
		return h.name, nil
	}
	return "", errors.New("no name")
}

func (h *fakeHost) Send(ctx context.Context, binding, text string, actions []contract.MessageAction, hint string) error {
	if free := h.deaf[binding]; free != nil {
		h.asked.Add(1)
		<-free
		return errors.New("too late")
	}
	if h.hang[binding] {
		<-ctx.Done()
		return ctx.Err()
	}
	if h.down[binding] {
		return errors.New("the chat is down")
	}
	h.sent = append(h.sent, chatMessage{binding: binding, text: text, actions: actions, hint: hint})
	return nil
}

func (h *fakeHost) EveryoneIsOwner() bool { return h.everyone }

func (h *fakeHost) ResourceGone(_ context.Context, _, resource string) (bool, error) {
	return h.gone[resource], h.goneErr
}

func (h *fakeHost) Reminds(_ context.Context, addon string) (bool, error) {
	return !h.silent[addon], h.remindErr
}

// world is a runner with a fixed clock, a store, an inbox and a host in memory.
type world struct {
	ctx       context.Context
	now       time.Time
	store     reminders.Store
	host      *fakeHost
	inbox     *notify.Service
	announced []notify.Notification
	runner    *reminders.Runner
}

// day is a Friday.
func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
}

func newWorld() *world {
	w := &world{ctx: context.Background(), now: at(11, 7, 0), host: &fakeHost{
		access: map[string]reminders.Access{}, accessErr: map[string]error{},
		gone: map[string]bool{}, silent: map[string]bool{},
		consent: map[string]reminders.Consent{
			"reminders": {Inbox: true, Chats: []string{"chat1"}},
			"summaries": {Inbox: true, Chats: []string{"chat1"}},
		},
	}}
	var err error
	w.store, err = reminders.NewFileStore("")
	Expect(err).NotTo(HaveOccurred())
	rows, err := notify.NewJSON("")
	Expect(err).NotTo(HaveOccurred())
	w.inbox = notify.NewService(notify.Options{Store: rows, Clock: func() time.Time { return w.now }})
	w.inbox.OnAdd(func(n notify.Notification) { w.announced = append(w.announced, n) })
	w.runner = w.newRunner()
	return w
}

func (w *world) newRunner() *reminders.Runner {
	return &reminders.Runner{Store: w.store, Host: w.host, Inbox: w.inbox, Now: func() time.Time { return w.now }}
}

func (w *world) setting(user string, change ...func(*reminders.Setting)) reminders.Setting {
	s := reminders.Setting{User: user, Addon: "notes", Resource: "r1", Saved: true, AtTime: true,
		SummaryAt: "08:00", Zone: "UTC", Language: "en", ResourceName: "Home", SavedAt: at(1, 0, 0)}
	for _, f := range change {
		f(&s)
	}
	Expect(w.store.PutSetting(w.ctx, s)).To(Succeed())
	return s
}

func withSummary(s *reminders.Setting) { s.Summary = true }

func note(key string, when time.Time, change ...func(*reminders.Thing)) reminders.Thing {
	t := reminders.Thing{ThingID: reminders.ThingID{Addon: "notes", Resource: "r1", Key: key}, At: when, Zone: "UTC",
		Title: "Title " + key, Detail: "Detail " + key, Link: "folders/a?note=" + key, Recipients: []string{"alice"}}
	for _, f := range change {
		f(&t)
	}
	return t
}

func allDay(t *reminders.Thing)  { t.AllDay = true }
func overdue(t *reminders.Thing) { t.Overdue = true }

func (w *world) put(t reminders.Thing) {
	_, err := w.store.PutThing(w.ctx, t, at(2, 0, 0))
	Expect(err).NotTo(HaveOccurred())
}

// report is a report of the add-on, taken now, with the runner as the hook.
func (w *world) report(t reminders.Thing, lifecycle string) {
	in := &reminders.Ingest{Store: w.store, Now: func() time.Time { return w.now }, Withdraw: w.runner.Withdraw}
	d := contract.EventDeclaration{Type: "notes.note." + lifecycle, Lifecycle: lifecycle, Key: "id", Title: "title"}
	if lifecycle != contract.EventDeleted {
		d.Anchor = &contract.EventAnchor{Time: "due", Zone: "zone"}
		d.Recipients, d.Overdue = "people", t.Overdue
	}
	raw, err := json.Marshal(map[string]any{"id": t.Key, "title": t.Title, "due": t.At.Format(time.RFC3339), "zone": t.Zone, "people": t.Recipients})
	Expect(err).NotTo(HaveOccurred())
	_, err = in.Apply(w.ctx, reminders.Report{Addon: t.Addon, Resource: t.Resource, Decl: d, Payload: raw})
	Expect(err).NotTo(HaveOccurred())
}

func (w *world) pass(when time.Time) {
	w.now = when
	Expect(w.runner.Pass(w.ctx)).To(Succeed())
}

func (w *world) rows(user string) []notify.Notification {
	list, err := w.inbox.List(w.ctx, user, false, 0)
	Expect(err).NotTo(HaveOccurred())
	return list
}

func (w *world) titles(user string) []string {
	var out []string
	for _, n := range w.rows(user) {
		out = append(out, n.Title)
	}
	return out
}

func (w *world) texts() []string {
	var out []string
	for _, m := range w.host.sent {
		out = append(out, m.text)
	}
	return out
}

func (w *world) marks(user string) []reminders.Mark {
	m, err := w.store.Marks(w.ctx, user, "notes", "r1")
	Expect(err).NotTo(HaveOccurred())
	return m
}

func (w *world) token(user, key string, kind reminders.MarkKind) string {
	for _, m := range w.marks(user) {
		if m.Key == key && m.Kind == kind {
			return m.Token
		}
	}
	Fail("no mark for " + key)
	return ""
}

var _ = Describe("sending the reminders", func() {
	var w *world
	BeforeEach(func() { w = newWorld() })

	It("sends once across two passes and a new runner on the same store", func() {
		w.setting("alice")
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 30))
		w.pass(at(11, 10, 30))
		w.runner = w.newRunner()
		w.pass(at(11, 10, 31))
		Expect(w.host.sent).To(HaveLen(1))
		Expect(w.announced).To(HaveLen(1))
		token := w.token("alice", "1", reminders.MarkAt)
		Expect(token).To(HaveLen(20))
		m := w.host.sent[0]
		Expect(m.hint).To(Equal("thing.hint"))
		Expect(m.actions).To(Equal([]contract.MessageAction{
			{ID: "thing:" + token + ":1h", Label: "In 1 hour"}, {ID: "thing:" + token + ":ok", Label: "Got it"}}))
		Expect(contract.ValidMessageActions(m.actions)).To(Succeed())
		n := w.rows("alice")[0]
		Expect(n.Origin).To(Equal("notes"))
		Expect(n.Source).To(Equal(notify.SourceAddon))
		Expect(n.Code).To(Equal("addon.notice"))
		Expect(n.Params).To(HaveKeyWithValue("addon", "notes"))
		Expect(n.Params).To(HaveKeyWithValue("name", "Notes"))
		Expect(n.Link).To(Equal("/app/addons/notes/folders/a?note=1"))
	})

	It("sends nothing without a saved setting, without consent, or with access withheld", func() {
		w.put(note("1", at(11, 10, 30), func(t *reminders.Thing) { t.Recipients = []string{"alice", "bob", "carol"} }))
		w.setting("alice", func(s *reminders.Setting) { s.Saved = false })
		w.setting("bob")
		w.host.access["bob"] = reminders.AccessWithheld
		w.pass(at(11, 10, 30))
		w.host.consent = map[string]reminders.Consent{}
		w.setting("carol")
		w.pass(at(11, 10, 31))
		Expect(w.host.sent).To(BeEmpty())
		Expect(w.announced).To(BeEmpty())
		Expect(w.marks("alice")).To(BeEmpty())
		Expect(w.marks("bob")).To(BeEmpty())
		Expect(w.marks("carol")).To(BeEmpty())
	})

	It("sends nothing while the add-on is disabled, and keeps everything", func() {
		w.setting("alice")
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 30))
		w.host.access["alice"] = reminders.AccessPaused
		w.put(note("2", at(11, 11, 0)))
		w.pass(at(11, 11, 0))
		Expect(w.host.sent).To(HaveLen(1))
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.marks("alice")).To(HaveLen(1))
	})

	It("withdraws the notices and keeps the setting when access is withheld", func() {
		w.setting("alice", withSummary)
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 8, 0))
		w.pass(at(11, 10, 30))
		Expect(w.rows("alice")).To(HaveLen(2))
		w.host.access["alice"] = reminders.AccessWithheld
		w.pass(at(11, 10, 31))
		w.pass(at(11, 10, 32))
		Expect(w.rows("alice")).To(BeEmpty())
		_, found, err := w.store.Setting(w.ctx, "alice", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		w.host.access["alice"] = reminders.AccessOK
		w.pass(at(11, 10, 33))
		Expect(w.host.sent).To(HaveLen(2))
	})

	It("deletes the setting and withdraws the notices when the grant is gone", func() {
		w.setting("alice", withSummary)
		for i := range 6 {
			w.put(note(fmt.Sprint(i), at(11, 10, 30)))
		}
		w.put(note("single", at(11, 9, 0)))
		w.pass(at(11, 8, 0))
		w.pass(at(11, 9, 0))
		w.pass(at(11, 10, 30))
		_, _, err := w.runner.Test(w.ctx, w.setting("alice", withSummary))
		Expect(err).NotTo(HaveOccurred())
		Expect(w.rows("alice")).To(HaveLen(4))
		sent, said := len(w.host.sent), len(w.announced)
		w.host.access["alice"] = reminders.AccessGone
		w.put(note("later", at(11, 11, 0)))
		w.pass(at(11, 11, 0))
		Expect(w.rows("alice")).To(BeEmpty())
		Expect(w.host.sent).To(HaveLen(sent))
		Expect(w.announced).To(HaveLen(said))
		Expect(w.marks("alice")).To(BeEmpty())
		_, found, err := w.store.Setting(w.ctx, "alice", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("keeps everything when access cannot be checked, and goes on with the others", func() {
		w.setting("alice")
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 30))
		w.setting("bob")
		w.put(note("2", at(11, 11, 0), func(t *reminders.Thing) { t.Recipients = []string{"alice", "bob"} }))
		w.host.accessErr["alice"] = errors.New("down")
		w.host.access["alice"] = reminders.AccessGone
		w.pass(at(11, 11, 0))
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.marks("alice")).To(HaveLen(1))
		Expect(w.rows("bob")).To(HaveLen(1))
	})

	It("uses the inbox only, the chat only, or both, as consented", func() {
		w.setting("alice")
		w.host.consent["reminders"] = reminders.Consent{Inbox: true}
		w.put(note("1", at(11, 9, 0)))
		w.pass(at(11, 9, 0))
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.host.sent).To(BeEmpty())
		w.host.consent["reminders"] = reminders.Consent{Chats: []string{"chat1", "chat2"}}
		w.put(note("2", at(11, 10, 0)))
		w.pass(at(11, 10, 0))
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.host.sent).To(HaveLen(2))
		w.host.consent["reminders"] = reminders.Consent{Inbox: true, Chats: []string{"chat1"}}
		w.put(note("3", at(11, 11, 0)))
		w.pass(at(11, 11, 0))
		Expect(w.rows("alice")).To(HaveLen(2))
		Expect(w.host.sent).To(HaveLen(3))
	})

	It("records the chats that got a message with buttons, and when", func() {
		w.setting("alice")
		w.host.consent["reminders"] = reminders.Consent{Inbox: true, Chats: []string{"chat1", "chat2"}}
		w.host.down = map[string]bool{"chat2": true}
		w.put(note("a", at(11, 9, 0)))
		w.pass(at(11, 9, 1))
		m := w.marks("alice")[0]
		Expect(m.Told).To(Equal([]string{"chat1"}))
		Expect(m.ToldAt).To(Equal(at(11, 9, 1)))
	})

	It("records no send of a grouped, a missed or an inbox-only reminder", func() {
		w.setting("alice")
		for i := range 6 {
			w.put(note(fmt.Sprintf("g%d", i), at(11, 9, 0)))
		}
		w.pass(at(11, 9, 0))
		w.put(note("missed", at(11, 10, 0)))
		w.pass(at(11, 11, 0))
		w.host.consent["reminders"] = reminders.Consent{Inbox: true}
		w.put(note("inbox", at(11, 12, 0)))
		w.pass(at(11, 12, 0))
		Expect(w.marks("alice")).To(HaveLen(9)) // eight things and the group
		for _, m := range w.marks("alice") {
			Expect(m.Told).To(BeEmpty(), m.Key)
			Expect(m.ToldAt.IsZero()).To(BeTrue(), m.Key)
		}
	})

	It("makes one grouped notice of six, with no buttons", func() {
		w.setting("alice")
		for i := range 6 {
			w.put(note(fmt.Sprint(i), at(11, 10, 30)))
		}
		w.pass(at(11, 10, 30))
		w.pass(at(11, 10, 31))
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.rows("alice")[0].Link).To(Equal("/app/addons/notes/folders"))
		Expect(w.host.sent).To(HaveLen(1))
		Expect(w.host.sent[0].actions).To(BeEmpty())
		Expect(w.host.sent[0].hint).To(BeEmpty())
		Expect(w.host.sent[0].text).To(ContainSubstring("6 reminders"))
		Expect(w.host.sent[0].text).To(ContainSubstring("Title 5"))
	})

	It("brings back a notice the person deleted when the next reminder fires", func() {
		w.setting("alice", func(s *reminders.Setting) { s.LeadMinutes = 60 })
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 9, 30))
		Expect(w.inbox.Delete(w.ctx, "alice", []int64{w.rows("alice")[0].ID})).To(Succeed())
		Expect(w.rows("alice")).To(BeEmpty())
		w.pass(at(11, 10, 30))
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.announced).To(HaveLen(2))
	})

	It("sends one message when the summary and an 08:00 reminder coincide", func() {
		w.setting("alice", withSummary)
		w.put(note("1", at(11, 0, 0), allDay))
		w.pass(at(11, 8, 0))
		w.pass(at(11, 8, 1))
		Expect(w.host.sent).To(HaveLen(1))
		Expect(w.host.sent[0].text).To(ContainSubstring("Today"))
		Expect(w.rows("alice")).To(HaveLen(2))
	})

	It("sends the 08:00 reminder to a chat that the summary does not reach", func() {
		w.setting("alice", withSummary)
		w.host.consent["summaries"] = reminders.Consent{Inbox: true}
		w.put(note("1", at(11, 0, 0), allDay))
		w.pass(at(11, 8, 0))
		Expect(w.host.sent).To(HaveLen(1))
		Expect(w.host.sent[0].actions).To(HaveLen(2))
		w.host.consent["summaries"] = reminders.Consent{Chats: []string{"chat2"}}
		w.host.consent["reminders"] = reminders.Consent{Chats: []string{"chat1", "chat2"}}
		w.put(note("2", at(12, 0, 0), allDay))
		w.pass(at(12, 8, 0))
		Expect(w.host.sent).To(HaveLen(3))
		Expect(w.host.sent[1].binding).To(Equal("chat2"))
		Expect(w.host.sent[1].text).To(ContainSubstring("Today"))
		Expect(w.host.sent[2].binding).To(Equal("chat1"))
		Expect(w.host.sent[2].actions).To(HaveLen(2))
		// The reminder that only the summary told is still claimed.
		w.pass(at(13, 9, 0))
		Expect(w.host.sent).To(HaveLen(3))
	})

	It("does not post a group of reminders the summary already told", func() {
		w.setting("alice", withSummary)
		for i := range 6 {
			w.put(note(fmt.Sprint(i), at(11, 0, 0), allDay))
		}
		w.pass(at(11, 8, 0))
		Expect(w.host.sent).To(HaveLen(1))
		Expect(w.host.sent[0].text).To(ContainSubstring("Today"))
		Expect(w.rows("alice")).To(HaveLen(2))
	})

	It("lists in a grouped chat message only what the summary did not say", func() {
		w.setting("alice", withSummary, func(s *reminders.Setting) { s.LeadMinutes = 1440 })
		for i := range 3 {
			w.put(note(fmt.Sprintf("today%d", i), at(11, 0, 0), allDay))
			w.put(note(fmt.Sprintf("next%d", i), at(12, 0, 0), allDay))
		}
		w.pass(at(10, 8, 0))
		Expect(w.host.sent).To(HaveLen(3))
		w.pass(at(11, 8, 0))
		Expect(w.host.sent).To(HaveLen(5))
		Expect(w.host.sent[4].text).To(ContainSubstring("3 reminders"))
		Expect(w.host.sent[4].text).To(ContainSubstring("Title next2"))
		Expect(w.host.sent[4].text).NotTo(ContainSubstring("Title today"))
	})

	It("changes the notice to Overdue without announcing it", func() {
		w.setting("alice")
		w.put(note("1", at(11, 10, 30), overdue))
		w.pass(at(11, 10, 30))
		first := w.rows("alice")[0]
		w.pass(at(12, 8, 0))
		Expect(w.titles("alice")).To(Equal([]string{"Overdue · 10:30 · Title 1"}))
		Expect(w.rows("alice")[0].ID).To(Equal(first.ID))
		Expect(w.announced).To(HaveLen(1))
		Expect(w.host.sent).To(HaveLen(1))
	})

	It("posts no new notices when a grouped thing turns overdue", func() {
		w.setting("alice")
		for i := range 6 {
			w.put(note(fmt.Sprint(i), at(11, 10, 30), overdue))
		}
		w.pass(at(11, 10, 30))
		w.pass(at(12, 8, 0))
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.announced).To(HaveLen(1))
	})

	It("never sends to a person who is not a recipient", func() {
		w.setting("alice")
		w.setting("mallory")
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 30))
		Expect(w.rows("mallory")).To(BeEmpty())
		Expect(w.marks("mallory")).To(BeEmpty())
		Expect(w.host.sent).To(HaveLen(1))
	})

	It("gives no title to a recipient without read access", func() {
		w.setting("alice")
		w.setting("mallory", withSummary)
		w.host.access["mallory"] = reminders.AccessGone
		w.put(note("1", at(11, 10, 30), func(t *reminders.Thing) { t.Recipients = []string{"mallory"} }))
		w.pass(at(11, 10, 30))
		_, n, err := w.runner.Test(w.ctx, w.setting("mallory"))
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(BeZero())
		Expect(w.rows("mallory")).To(BeEmpty())
		Expect(w.host.sent).To(BeEmpty())
	})

	It("treats every thing as the owner's when everyone is the owner", func() {
		w.host.everyone = true
		w.setting("local")
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 30))
		Expect(w.rows("local")).To(HaveLen(1))
	})

	It("withdraws the same marks again without harm", func() {
		w.setting("alice")
		w.put(note("1", at(11, 10, 30)))
		w.put(note("2", at(11, 10, 30)))
		w.pass(at(11, 10, 30))
		marks, err := w.store.ThingMarks(w.ctx, note("1", at(11, 10, 30)).ThingID)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.runner.Withdraw(w.ctx, marks)).To(Succeed())
		Expect(w.runner.Withdraw(w.ctx, marks)).To(Succeed())
		Expect(w.titles("alice")).To(Equal([]string{"10:30 · Title 2"}))
	})

	Describe("when a thing changes after its reminder", func() {
		var t reminders.Thing
		BeforeEach(func() {
			w.setting("alice")
			t = note("1", at(11, 10, 30), overdue)
			w.put(t)
			w.pass(at(11, 10, 30))
		})

		It("does not remind once more of the old time", func() {
			token := w.token("alice", "1", reminders.MarkAt)
			Expect(w.store.SetAgain(w.ctx, token, at(11, 11, 30))).To(Succeed())
			w.now = at(11, 10, 40)
			t.At = at(14, 10, 30)
			w.report(t, contract.EventUpdated)
			w.pass(at(11, 11, 30))
			Expect(w.host.sent).To(HaveLen(1))
		})

		It("keeps the notice of an occurrence that passed when the thing rolls forward", func() {
			token := w.token("alice", "1", reminders.MarkAt)
			for _, day := range []int{12, 13} {
				w.now = at(day-1, 10, 40)
				t.At = at(day, 10, 30)
				w.report(t, contract.EventUpdated)
				Expect(w.titles("alice")).To(Equal([]string{"10:30 · Title 1"}))
				Expect(w.marks("alice")).To(HaveLen(1), "one mark finds the notice")
				w.pass(at(day, 10, 30))
			}
			Expect(w.host.sent).To(HaveLen(3))
			_, found, err := w.store.MarkByToken(w.ctx, token)
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeFalse(), "an old button names nothing")
			w.report(t, contract.EventDeleted)
			Expect(w.rows("alice")).To(BeEmpty())
		})

		It("withdraws the kept notice of a person who is no longer a recipient", func() {
			w.now = at(11, 10, 40)
			t.At = at(14, 10, 30)
			w.report(t, contract.EventUpdated)
			t.Recipients = []string{"bob"}
			w.report(t, contract.EventUpdated)
			Expect(w.rows("alice")).To(BeEmpty())
		})

		It("ignores a snooze on the notice of the old time", func() {
			token := w.token("alice", "1", reminders.MarkAt)
			w.now = at(11, 10, 40)
			t.At = at(14, 10, 30)
			w.report(t, contract.EventUpdated)
			Expect(w.store.SetAgain(w.ctx, token, at(11, 11, 30))).To(Succeed())
			_, found, err := w.store.MarkByToken(w.ctx, token)
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeFalse())
			w.pass(at(11, 11, 30))
			Expect(w.host.sent).To(HaveLen(1))
		})

		It("does not call the new time overdue before it was reminded", func() {
			w.now = at(11, 10, 40)
			t.At = at(11, 10, 20)
			w.report(t, contract.EventUpdated)
			w.pass(at(12, 8, 0))
			Expect(w.rows("alice")).To(BeEmpty())
			Expect(w.announced).To(HaveLen(1))
		})

		It("does not send the old reminder again when the thing moves back", func() {
			w.now = at(11, 10, 40)
			t.At = at(14, 10, 30)
			w.report(t, contract.EventUpdated)
			t.At = at(11, 10, 30)
			w.now = at(11, 10, 41)
			w.report(t, contract.EventUpdated)
			w.pass(at(11, 10, 42))
			Expect(w.host.sent).To(HaveLen(1))
		})

		It("still reminds once more when only the recipients changed", func() {
			token := w.token("alice", "1", reminders.MarkAt)
			Expect(w.store.SetAgain(w.ctx, token, at(11, 11, 30))).To(Succeed())
			w.now = at(11, 10, 40)
			t.Recipients = []string{"alice", "bob"}
			w.report(t, contract.EventUpdated)
			w.pass(at(11, 11, 30))
			Expect(w.host.sent).To(HaveLen(2))
		})
	})

	It("withdraws the notice sent ahead when a thing that is still to come moves", func() {
		w.setting("alice", func(s *reminders.Setting) { s.LeadMinutes = 60 })
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 9, 30))
		Expect(w.rows("alice")).To(HaveLen(1))
		w.report(note("1", at(14, 10, 30)), contract.EventUpdated)
		Expect(w.rows("alice")).To(BeEmpty())
	})

	It("asks for the name of the resource only when it writes", func() {
		w.host.name = "Groceries"
		w.setting("alice", withSummary, func(s *reminders.Setting) { s.AtTime = false })
		w.put(note("1", at(11, 10, 0)))
		w.put(note("2", at(11, 11, 0)))
		w.pass(at(11, 7, 0))
		Expect(w.host.named).To(BeZero())
		w.pass(at(11, 8, 0))
		Expect(w.host.named).To(Equal(1))
		Expect(w.rows("alice")[0].Title).To(ContainSubstring("Groceries"))
		w.pass(at(11, 8, 1))
		w.runner = w.newRunner()
		w.pass(at(11, 8, 2))
		Expect(w.host.named).To(Equal(1))
		w.report(note("1", at(11, 10, 0)), contract.EventDeleted)
		w.pass(at(11, 8, 3))
		Expect(w.host.named).To(Equal(2))
		Expect(w.rows("alice")[0].Title).To(ContainSubstring("Groceries"))
		Expect(w.rows("alice")[0].Body).NotTo(ContainSubstring("Title 1"))
	})

	It("does not let a chat that never answers hold up the others", func() {
		w.runner.SendTimeout = 20 * time.Millisecond
		w.host.consent["reminders"] = reminders.Consent{Chats: []string{"stuck", "chat1"}}
		w.host.hang = map[string]bool{"stuck": true}
		w.setting("alice")
		w.put(note("1", at(11, 10, 30)))
		w.now = at(11, 10, 30)
		done := make(chan error, 1)
		go func() { done <- w.runner.Pass(w.ctx) }()
		Eventually(done, "5s").Should(Receive(BeNil()))
		Expect(w.texts()).To(HaveLen(1))
	})

	It("waits no longer for a chat that ignores the end of its context, and does not call it again meanwhile", func() {
		w.runner.SendTimeout = 20 * time.Millisecond
		w.host.consent["reminders"] = reminders.Consent{Chats: []string{"stuck", "chat1"}}
		free := make(chan struct{})
		w.host.deaf = map[string]chan struct{}{"stuck": free}
		DeferCleanup(func() { close(free) })
		w.setting("alice")
		for i, when := range []time.Time{at(11, 10, 30), at(11, 10, 31)} {
			w.put(note(fmt.Sprint(i), when))
			w.now = when
			done := make(chan error, 1)
			go func() { done <- w.runner.Pass(w.ctx) }()
			Eventually(done, "5s").Should(Receive(BeNil()))
		}
		Expect(w.texts()).To(HaveLen(2))
		Expect(w.host.asked.Load()).To(Equal(int32(1)))
	})

	Describe("the morning summary notice", func() {
		BeforeEach(func() {
			w.setting("alice", withSummary, func(s *reminders.Setting) { s.AtTime = false })
			w.put(note("1", at(11, 10, 0)))
			w.put(note("2", at(11, 11, 0)))
			w.pass(at(11, 8, 0))
			Expect(w.rows("alice")).To(HaveLen(1))
		})

		It("stays when the next one is not due yet", func() {
			w.pass(at(11, 9, 0))
			w.pass(at(12, 7, 0))
			Expect(w.rows("alice")).To(HaveLen(1))
			Expect(w.announced).To(HaveLen(1))
		})

		It("is removed by a day with nothing", func() {
			w.pass(at(12, 8, 0))
			Expect(w.rows("alice")).To(BeEmpty())
		})

		It("is replaced by the next one", func() {
			w.put(note("3", at(12, 10, 0)))
			w.pass(at(12, 8, 0))
			Expect(w.rows("alice")).To(HaveLen(1))
			Expect(w.rows("alice")[0].Body).To(ContainSubstring("Title 3"))
			Expect(w.announced).To(HaveLen(2))
		})

		It("is rewritten quietly when a listed thing goes, moves or loses the recipient", func() {
			w.now = at(11, 8, 30)
			w.report(note("1", at(11, 10, 0)), contract.EventDeleted)
			w.pass(at(11, 8, 31))
			Expect(w.rows("alice")[0].Body).NotTo(ContainSubstring("Title 1"))
			Expect(w.rows("alice")[0].Body).To(ContainSubstring("Title 2"))
			w.report(note("2", at(11, 11, 0), func(t *reminders.Thing) { t.Recipients = []string{"bob"} }), contract.EventUpdated)
			w.pass(at(11, 8, 32))
			Expect(w.rows("alice")).To(BeEmpty())
			Expect(w.announced).To(HaveLen(1))
		})

		It("loses a thing that is gone, also after the consent for summaries ended", func() {
			w.host.consent["summaries"] = reminders.Consent{}
			w.now = at(12, 7, 0)
			w.report(note("1", at(11, 10, 0)), contract.EventDeleted)
			w.report(note("2", at(11, 11, 0)), contract.EventDeleted)
			w.put(note("3", at(12, 10, 0)))
			w.pass(at(12, 8, 0))
			Expect(w.rows("alice")).To(BeEmpty())
		})

		It("does not come back after the person deleted it", func() {
			Expect(w.inbox.Delete(w.ctx, "alice", []int64{w.rows("alice")[0].ID})).To(Succeed())
			w.report(note("1", at(11, 10, 0)), contract.EventDeleted)
			w.pass(at(11, 8, 31))
			Expect(w.rows("alice")).To(BeEmpty())
			Expect(w.announced).To(HaveLen(1))
		})
	})

	It("keeps a bounded number of marks that belong to no thing", func() {
		w.setting("alice", withSummary)
		for day := 1; day <= 30; day++ {
			w.now = at(1, 0, 0).AddDate(0, 1, day)
			for i := range 6 {
				_, err := w.store.PutThing(w.ctx, note(fmt.Sprint(i), w.now.Add(10*time.Hour)), w.now)
				Expect(err).NotTo(HaveOccurred())
			}
			w.pass(w.now.Add(8 * time.Hour))
			w.pass(w.now.Add(2 * time.Hour))
		}
		loose := map[reminders.MarkKind]int{}
		for _, m := range w.marks("alice") {
			if m.Key == "" {
				loose[m.Kind]++
			}
		}
		Expect(loose[reminders.MarkSummary]).To(BeNumerically("<=", 2))
		Expect(loose[reminders.MarkGroup]).To(BeNumerically("<=", notify.MaxPerOrigin+1))
	})

	It("drops the things that are past keeping, also without any setting", func() {
		w.put(note("old", at(8, 10, 0)))
		w.put(note("fresh", at(10, 10, 0)))
		w.put(note("open", at(8, 10, 0), overdue))
		w.put(note("repeats", at(8, 10, 0), func(t *reminders.Thing) { t.Following = []time.Time{at(20, 10, 0)} }))
		w.pass(at(11, 7, 0))
		things, err := w.store.Things(w.ctx, "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		var keys []string
		for _, t := range things {
			keys = append(keys, t.Key)
		}
		Expect(keys).To(ConsistOf("fresh", "open", "repeats"))
		w.pass(at(8, 10, 0).AddDate(0, 0, 401))
		things, err = w.store.Things(w.ctx, "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(things).To(BeEmpty())
	})

	It("passes at once and then on every tick, until its context ends", func() {
		w.setting("alice")
		w.put(note("1", at(11, 10, 30)))
		w.now = at(11, 10, 30)
		w.runner.Tick = time.Millisecond
		ctx, cancel := context.WithCancel(w.ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.runner.Run(ctx)
		}()
		Eventually(func() ([]reminders.Mark, error) { return w.store.Marks(w.ctx, "alice", "notes", "r1") }).Should(HaveLen(1))
		cancel()
		Eventually(done).Should(BeClosed())
		Expect(w.host.sent).To(HaveLen(1))
	})

	It("does not group a new reminder with old ones that no channel can take", func() {
		w.host.consent["reminders"] = reminders.Consent{Chats: []string{"chat1"}}
		w.setting("alice")
		for i := range 6 {
			w.put(note(fmt.Sprint(i), at(11, 9, 0)))
		}
		w.pass(at(11, 12, 0))
		Expect(w.host.sent).To(BeEmpty())
		w.put(note("new", at(11, 13, 0)))
		w.pass(at(11, 13, 0))
		Expect(w.host.sent).To(HaveLen(1))
		Expect(w.host.sent[0].text).To(ContainSubstring("Title new"))
		Expect(w.host.sent[0].actions).To(HaveLen(2))
	})

	It("can still withdraw the notice of a thing that is past keeping", func() {
		w.setting("alice", func(s *reminders.Setting) { s.LeadMinutes = 60 })
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 9, 30))
		w.pass(at(11, 10, 30))
		w.pass(at(14, 7, 0))
		w.pass(at(14, 7, 1))
		Expect(w.store.Things(w.ctx, "notes", "r1")).To(BeEmpty())
		Expect(w.rows("alice")).To(HaveLen(1))
		Expect(w.marks("alice")).To(HaveLen(1), "one mark is enough to find the notice")
		w.host.access["alice"] = reminders.AccessWithheld
		w.pass(at(14, 7, 2))
		Expect(w.rows("alice")).To(BeEmpty())
	})

	It("keeps the marks of as many past things as an inbox has room for", func() {
		w.setting("alice")
		for i := range notify.MaxPerOrigin + 5 {
			w.put(note(fmt.Sprintf("%02d", i), at(11, 9, i)))
			w.pass(at(11, 9, i))
		}
		for i := range 6 {
			w.put(note(fmt.Sprintf("group%d", i), at(11, 12, 0)))
		}
		w.pass(at(11, 12, 0))
		w.pass(at(14, 13, 0))
		w.pass(at(14, 13, 1))
		var keys []string
		for _, m := range w.marks("alice") {
			if m.Key != "" {
				keys = append(keys, m.Key)
			}
		}
		// A thing told only in a group has no notice of its own to find.
		Expect(keys).To(HaveLen(notify.MaxPerOrigin))
		Expect(keys).NotTo(ContainElement(HavePrefix("group")))
		Expect(keys).To(ContainElement("24"))
		w.host.access["alice"] = reminders.AccessGone
		w.pass(at(14, 13, 2))
		Expect(w.rows("alice")).To(BeEmpty())
	})

	It("sends a test to every allowed channel, with no buttons", func() {
		w.host.consent["reminders"] = reminders.Consent{Inbox: true, Chats: []string{"chat1", "chat2"}}
		inbox, chats, err := w.runner.Test(w.ctx, w.setting("alice"))
		Expect(err).NotTo(HaveOccurred())
		Expect(inbox).To(BeTrue())
		Expect(chats).To(Equal(2))
		Expect(w.host.sent[0].actions).To(BeEmpty())
		Expect(strings.Join(w.texts(), " ")).To(ContainSubstring("Home"))
	})
})

var _ = Describe("records that no longer belong to anything", func() {
	var w *world
	BeforeEach(func() {
		w = newWorld()
		w.setting("alice", withSummary)
		w.put(note("a", at(11, 9, 0)))
		w.pass(at(11, 9, 0))
		Expect(w.rows("alice")).NotTo(BeEmpty())
	})

	gone := func() {
		Expect(w.store.Things(w.ctx, "notes", "r1")).To(BeEmpty())
		Expect(w.store.Settings(w.ctx)).To(BeEmpty())
		Expect(w.marks("alice")).To(BeEmpty())
		Expect(w.rows("alice")).To(BeEmpty())
	}

	It("removes everything of a resource that is gone, things and notices too", func() {
		w.host.gone["r1"] = true
		w.pass(at(11, 9, 1))
		gone()
	})

	It("removes everything of an add-on with no reminder source", func() {
		w.host.silent["notes"] = true
		w.pass(at(11, 9, 1))
		gone()
		Expect(w.store.Addons(w.ctx)).To(BeEmpty())
	})

	// What is left when reminders are off and the things are past keeping: a
	// setting that is not saved, and the marks of the notices.
	leftovers := func() {
		s := w.setting("alice", func(s *reminders.Setting) { s.Saved = false })
		_, _, err := w.runner.Test(w.ctx, s)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.store.ExpireThing(w.ctx, note("a", at(11, 9, 0)).ThingID)).To(Succeed())
		Expect(len(w.rows("alice"))).To(BeNumerically(">=", 2))
	}
	nothing := func() {
		_, found, err := w.store.Setting(w.ctx, "alice", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
		gone()
	}

	It("removes a setting that is off and the notices of expired things with their resource", func() {
		leftovers()
		w.host.gone["r1"] = true
		w.pass(at(11, 9, 1))
		nothing()
	})

	It("removes them too for an add-on with no reminder source", func() {
		leftovers()
		w.host.silent["notes"] = true
		w.pass(at(11, 9, 1))
		nothing()
		Expect(w.store.Addons(w.ctx)).To(BeEmpty())
	})

	It("removes a lone setting that is off", func() {
		w.setting("bob", func(s *reminders.Setting) { s.Resource, s.Saved, s.Dismissed = "r9", false, true })
		w.host.gone["r9"] = true
		w.pass(at(11, 9, 1))
		_, found, err := w.store.Setting(w.ctx, "bob", "notes", "r9")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	DescribeTable("removes nothing when the host cannot tell",
		func(fail func(*fakeHost)) {
			fail(w.host)
			rows := len(w.rows("alice"))
			w.pass(at(11, 9, 1))
			Expect(w.store.Things(w.ctx, "notes", "r1")).To(HaveLen(1))
			Expect(w.store.Settings(w.ctx)).To(HaveLen(1))
			Expect(w.marks("alice")).NotTo(BeEmpty())
			Expect(w.rows("alice")).To(HaveLen(rows))
		},
		// The answer beside the error would remove: only the error holds it.
		Entry("whether the resource is gone", func(h *fakeHost) { h.gone["r1"], h.goneErr = true, errors.New("down") }),
		Entry("whether the add-on reminds", func(h *fakeHost) { h.silent["notes"], h.remindErr = true, errors.New("down") }),
	)

	It("removes a resource with things that nobody chose to be reminded of", func() {
		w.put(note("b", at(20, 9, 0), func(t *reminders.Thing) { t.Resource = "r2" }))
		w.host.gone["r2"] = true
		// Only a sweep looks at a resource that has nothing but things.
		w.pass(at(11, 9, 10))
		Expect(w.store.Things(w.ctx, "notes", "r2")).To(BeEmpty())
		Expect(w.store.Things(w.ctx, "notes", "r1")).To(HaveLen(1))
	})
})

var _ = Describe("long lists in a chat", func() {
	It("keeps a grouped and a summary message within the limit of an add-on message", func() {
		w := newWorld()
		w.setting("alice", withSummary)
		long := strings.Repeat("é", 140)
		for i := range 30 {
			w.put(note(fmt.Sprintf("%02d", i), at(11, 9, 0), func(t *reminders.Thing) { t.Title = long }))
		}
		w.host.consent["summaries"] = reminders.Consent{Chats: []string{"other"}}
		w.pass(at(11, 8, 0))
		w.pass(at(11, 9, 0))
		Expect(len(w.host.sent)).To(BeNumerically(">=", 2))
		for _, m := range w.host.sent {
			Expect(utf8.RuneCountInString(m.text)).To(BeNumerically("<=", contract.MaxNotifyText))
		}
	})
})

// stuckInbox removes no notice while stuck.
type stuckInbox struct {
	reminders.Inbox
	stuck bool
}

func (i *stuckInbox) Upsert(ctx context.Context, n notify.Notification, mode notify.UpsertMode) (notify.Notification, notify.UpsertResult, error) {
	if i.stuck && mode == notify.ModeRemove {
		var none notify.UpsertResult
		return n, none, errors.New("the inbox is down")
	}
	return i.Inbox.Upsert(ctx, n, mode)
}

func forAnn(t *reminders.Thing) { t.Recipients = []string{"ann"} }

var _ = Describe("a person who turned reminders off", func() {
	var w *world
	BeforeEach(func() { w = newWorld() })

	It("is left no notice by a pass that ran across the change", func() {
		w.setting("ann")
		w.put(note("a", at(11, 8, 0), forAnn))
		w.pass(at(11, 8, 0))
		Expect(w.rows("ann")).To(HaveLen(1))

		// The setting is off but the notice is still there: no access check
		// reads it again, so the pass removes the notice and its marks.
		Expect(w.store.PutSetting(w.ctx, reminders.Setting{User: "ann", Addon: "notes", Resource: "r1", Dismissed: true})).To(Succeed())
		w.pass(at(11, 8, 1))
		Expect(w.rows("ann")).To(BeEmpty())
		Expect(w.marks("ann")).To(BeEmpty())
	})

	It("loses the notices at once when asked", func() {
		w.setting("ann")
		w.put(note("a", at(11, 8, 0), forAnn))
		w.pass(at(11, 8, 0))
		Expect(w.runner.WithdrawPerson(w.ctx, reminders.Setting{User: "ann", Addon: "notes", Resource: "r1"})).To(Succeed())
		Expect(w.rows("ann")).To(BeEmpty())
	})

	It("keeps no test notice after a dismiss that could not remove it", func() {
		w.setting("ann")
		inbox := &stuckInbox{Inbox: w.inbox}
		w.runner.Inbox = inbox
		got, err := w.runner.TestFor(w.ctx, "ann", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Inbox).To(BeTrue())
		off := reminders.Setting{User: "ann", Addon: "notes", Resource: "r1", Dismissed: true}
		Expect(w.store.PutSetting(w.ctx, off)).To(Succeed())
		inbox.stuck = true
		Expect(w.runner.WithdrawPerson(w.ctx, off)).NotTo(Succeed())
		Expect(w.rows("ann")).To(HaveLen(1))

		inbox.stuck = false
		w.pass(at(11, 8, 1))
		Expect(w.rows("ann")).To(BeEmpty())
	})

	It("gets no test message", func() {
		for _, s := range []reminders.Setting{{}, {User: "ann", Addon: "notes", Resource: "r1", Dismissed: true}} {
			if s.User != "" {
				Expect(w.store.PutSetting(w.ctx, s)).To(Succeed())
			}
			got, err := w.runner.TestFor(w.ctx, "ann", "notes", "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got.NotSaved).To(BeTrue())
		}
		Expect(w.rows("ann")).To(BeEmpty())
		Expect(w.host.sent).To(BeEmpty())
	})

	It("limits the test messages of one person to five an hour", func() {
		w.setting("ann")
		w.setting("ann", func(s *reminders.Setting) { s.Resource = "r2" })
		w.setting("bob")
		w.put(note("a", at(12, 8, 0), forAnn))
		for i := range reminders.TestsPerHour {
			got, err := w.runner.TestFor(w.ctx, "ann", "notes", []string{"r1", "r2"}[i%2])
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(reminders.TestResult{Inbox: true, Chats: 1}))
		}
		// A test message carries nothing of a thing.
		for _, m := range w.host.sent {
			Expect(m.text).NotTo(ContainSubstring("Title"))
		}
		got, err := w.runner.TestFor(w.ctx, "ann", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.RetryAfter).To(BeNumerically("~", time.Hour, time.Second))
		Expect(w.host.sent).To(HaveLen(reminders.TestsPerHour))

		got, err = w.runner.TestFor(w.ctx, "bob", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Inbox).To(BeTrue())
		w.now = w.now.Add(time.Hour + time.Second)
		got, err = w.runner.TestFor(w.ctx, "ann", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Inbox).To(BeTrue())
	})
})
