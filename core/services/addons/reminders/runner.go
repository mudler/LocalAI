// SPDX-License-Identifier: MIT
package reminders

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// Access is what a person may get of a resource of an add-on right now.
type Access int

const (
	AccessOK Access = iota
	// AccessPaused is a disabled add-on: send nothing, keep everything.
	AccessPaused
	// AccessWithheld is an account that is off or lost the add-on: send
	// nothing and withdraw the notices.
	AccessWithheld
	// AccessGone is a grant or resource that is no longer there: delete the
	// setting and withdraw the notices.
	AccessGone
)

// Consent is where a person allowed an add-on to reach them for one purpose.
type Consent struct {
	Inbox bool
	Chats []string // binding IDs
}

func (c Consent) none() bool { return !c.Inbox && len(c.Chats) == 0 }

// The purposes of the add-on contract that reminders use.
const (
	PurposeReminders = "reminders"
	purposeSummaries = "summaries"
)

// Host is what the runner needs of the host.
type Host interface {
	// Access answers for one person and one resource. An error means that it
	// cannot tell; the runner then does nothing.
	Access(ctx context.Context, user, addon, resource string) (Access, error)
	Consent(ctx context.Context, user, addon, purpose string) (Consent, error)
	Facts(ctx context.Context, addon string) (hostops.AddonFacts, bool, error)
	ResourceName(ctx context.Context, user, addon, resource string) (string, error)
	// Send posts to the chat of a binding. hintKey is the host message that
	// says which words to reply where there are no buttons, "" for none.
	Send(ctx context.Context, binding, text string, actions []contract.MessageAction, hintKey string) error
	// EveryoneIsOwner is true without accounts: every thing is for the one
	// person of the host.
	EveryoneIsOwner() bool
	// ResourceGone is true for a resource that no longer exists. Reminds is
	// false for an installed add-on whose package declares no reminder
	// source. Both lead to the removal of records, so a host that cannot
	// tell returns an error.
	ResourceGone(ctx context.Context, addon, resource string) (bool, error)
	Reminds(ctx context.Context, addon string) (bool, error)
}

// Runner sends the reminders that are due. One process of a deployment runs
// it. Its only state is the count of the test messages (see TestFor).
type Runner struct {
	Store Store
	Host  Host
	Inbox hostops.Inbox
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Tick is the time between two passes; zero is 30 seconds.
	Tick time.Duration

	mu     sync.Mutex
	tested map[string][]time.Time // by person
}

const (
	defaultTick = 30 * time.Second
	tokenLength = 20
)

// ActionID is the ID of a chat button of a reminder; verb is "1h" or "ok".
func ActionID(token, verb string) string { return "thing:" + token + ":" + verb }

// Run passes until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	tick := r.Tick
	if tick <= 0 {
		tick = defaultTick
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		if err := r.Pass(ctx); err != nil && ctx.Err() == nil {
			xlog.Warn("add-on reminders: the pass failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Pass removes what belongs to nothing any more, sends what is due for every
// saved setting, then drops the things that are past keeping. A person who
// fails does not stop the others.
func (r *Runner) Pass(ctx context.Context) error {
	// What could not be removed now must not stop the reminders of others.
	if err := r.cleanup(ctx); err != nil && ctx.Err() == nil {
		xlog.Warn("add-on reminders: old records not removed", "error", err)
	}
	settings, err := r.Store.Settings(ctx)
	if err != nil {
		return err
	}
	for _, s := range settings {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.person(ctx, s); err != nil {
			xlog.Warn("add-on reminders not handled", "addon", s.Addon, "resource", s.Resource, "error", err)
		}
	}
	return r.expire(ctx)
}

// cleanup removes the records of resources that are gone and of add-ons that
// no longer declare a reminder source, notices first.
func (r *Runner) cleanup(ctx context.Context) error {
	resources, err := r.Store.Resources(ctx)
	if err != nil {
		return err
	}
	addons, err := r.Store.Addons(ctx)
	if err != nil {
		return err
	}
	var errs []error
	silent := map[string]bool{}
	for _, addon := range addons {
		reminds, err := r.Host.Reminds(ctx, addon)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		silent[addon] = !reminds
	}
	// An add-on keeps its records until every notice of it is withdrawn.
	failed := map[string]bool{}
	for _, ref := range resources {
		if !silent[ref.Addon] {
			gone, err := r.Host.ResourceGone(ctx, ref.Addon, ref.Resource)
			if err != nil || !gone {
				errs = append(errs, err, r.turnedOff(ctx, ref))
				continue
			}
		}
		if err := r.forget(ctx, ref); err != nil {
			errs = append(errs, err)
			failed[ref.Addon] = true
		}
	}
	for addon, drop := range silent {
		if drop && !failed[addon] {
			errs = append(errs, r.Store.DeleteAddon(ctx, addon))
		}
	}
	return errors.Join(errs...)
}

// forget withdraws every notice about a resource, whoever got it, and removes
// its records. The marks name the notices, so they stay when a notice could not
// be removed. A setting that is off counts too: a test notice has no mark.
func (r *Runner) forget(ctx context.Context, ref ResourceRef) error {
	marks, err := r.Store.ResourceMarks(ctx, ref.Addon, ref.Resource)
	if err != nil {
		return err
	}
	settings, err := r.Store.ResourceSettings(ctx, ref.Addon, ref.Resource)
	if err != nil {
		return err
	}
	errs := []error{r.Withdraw(ctx, marks)}
	for _, s := range settings {
		errs = append(errs,
			r.removeRow(ctx, s.User, summaryRow(s.Addon, s.Resource, s.User)),
			r.removeRow(ctx, s.User, testRow(s.Addon, s.Resource, s.User)))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return r.Store.DeleteResource(ctx, ref.Addon, ref.Resource)
}

// turnedOff withdraws what is left for people who have no saved setting for a
// resource. Their access is not checked any more, so no notice may stay. This
// happens when the setting was turned off while a pass or a test was sending,
// or when the inbox did not answer then. A test notice has no mark, so it is
// removed by its key.
func (r *Runner) turnedOff(ctx context.Context, ref ResourceRef) error {
	settings, err := r.Store.ResourceSettings(ctx, ref.Addon, ref.Resource)
	if err != nil {
		return err
	}
	marks, err := r.Store.ResourceMarks(ctx, ref.Addon, ref.Resource)
	if err != nil {
		return err
	}
	saved := map[string]bool{}
	for _, s := range settings {
		saved[s.User] = saved[s.User] || s.Saved
	}
	var errs []error
	for _, s := range settings {
		if !saved[s.User] {
			errs = append(errs, r.removeRow(ctx, s.User, testRow(s.Addon, s.Resource, s.User)))
		}
	}
	var stray []Mark
	var tokens []string
	for _, m := range marks {
		if !saved[m.User] {
			stray = append(stray, m)
			tokens = append(tokens, m.Token)
		}
	}
	if len(stray) > 0 {
		if err := r.Withdraw(ctx, stray); err != nil {
			errs = append(errs, err)
		} else {
			errs = append(errs, r.Store.DeleteMarks(ctx, tokens...))
		}
	}
	return errors.Join(errs...)
}

func (r *Runner) expire(ctx context.Context) error {
	resources, err := r.Store.Resources(ctx)
	if err != nil {
		return err
	}
	now := r.now()
	for _, ref := range resources {
		things, err := r.Store.Things(ctx, ref.Addon, ref.Resource)
		if err != nil {
			return err
		}
		for _, t := range things {
			if !expired(now, t) {
				continue
			}
			// Their notices stay, as they were true when they were sent. The
			// marks stay too: a person who loses access must lose them.
			if err := r.Store.ExpireThing(ctx, t.ThingID); err != nil {
				return err
			}
		}
	}
	return nil
}

// things lists the things of a resource that are for this person.
func (r *Runner) things(ctx context.Context, s Setting) ([]Thing, error) {
	things, err := r.Store.Things(ctx, s.Addon, s.Resource)
	if err != nil || r.Host.EveryoneIsOwner() {
		return things, err
	}
	return slices.DeleteFunc(things, func(t Thing) bool { return !slices.Contains(t.Recipients, s.User) }), nil
}

// delivery is what the messages of one person for one resource need.
type delivery struct {
	r     *Runner
	s     Setting
	words words
	// page is the main page of the add-on, pages all that it declares.
	page  string
	pages []string
	name  string // of the add-on
}

// delivery is false when the add-on has no record, so nothing can be sent.
func (r *Runner) delivery(ctx context.Context, s Setting, things []Thing) (delivery, bool, error) {
	facts, ok, err := r.Host.Facts(ctx, s.Addon)
	if err != nil || !ok {
		return delivery{}, false, err
	}
	resource, err := r.Host.ResourceName(ctx, s.User, s.Addon, s.Resource)
	if err != nil || resource == "" {
		resource = s.ResourceName
	}
	d := delivery{r: r, s: s, name: cmp.Or(facts.Name, s.Addon), pages: facts.Pages,
		words: newWords(s, resource, things, r.now())}
	if len(facts.Pages) > 0 {
		d.page = d.link(facts.Pages[0])
	}
	return d, true, nil
}

func (d delivery) link(route string) string {
	link, err := hostops.InboxLink(d.s.Addon, route, d.pages)
	if err != nil {
		return ""
	}
	return link
}

func (r *Runner) person(ctx context.Context, s Setting) error {
	// Nothing of a thing is read for a person who may not see it.
	access, err := r.Host.Access(ctx, s.User, s.Addon, s.Resource)
	if err != nil {
		return err
	}
	switch access {
	case AccessOK:
	case AccessWithheld:
		return r.WithdrawPerson(ctx, s)
	case AccessGone:
		// The marks name the notices, so they go only after the notices.
		if err := r.WithdrawPerson(ctx, s); err != nil {
			return err
		}
		return r.Store.DeleteSetting(ctx, s.User, s.Addon, s.Resource)
	default:
		return nil
	}
	things, err := r.things(ctx, s)
	if err != nil {
		return err
	}
	marks, err := r.Store.Marks(ctx, s.User, s.Addon, s.Resource)
	if err != nil {
		return err
	}
	if err := r.prune(ctx, marks, things); err != nil {
		return err
	}
	sends, summary := Plan(r.now(), s, things, marks)
	posted := postedSummary(marks)
	if len(sends) == 0 && summary == nil && !s.Summary && posted.IsZero() {
		return nil
	}
	sums, err := r.Host.Consent(ctx, s.User, s.Addon, purposeSummaries)
	if err != nil {
		return err
	}
	d, ok, err := r.delivery(ctx, s, things)
	if err != nil || !ok {
		return err
	}
	// covered are the chats that today's summary reaches: they need no copy of
	// a reminder that it replaces.
	covered := sums.Chats
	var errs []error
	if summary == nil || sums.none() {
		errs = append(errs, d.refreshSummary(ctx, things, posted, sums))
	} else {
		won, err := d.claim(ctx, Mark{ThingID: d.resource(), Kind: MarkSummary, Due: summary.Due}, "")
		if err != nil {
			return err
		}
		if won {
			covered, err = d.summary(ctx, summary, sums)
			errs = append(errs, err)
		}
	}
	if len(sends) == 0 {
		return errors.Join(errs...)
	}
	consent, err := r.Host.Consent(ctx, s.User, s.Addon, PurposeReminders)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	// What no channel of the person can take is not claimed, so the plan
	// returns it again and again: it must not make a group of what is new.
	sends = slices.DeleteFunc(sends, func(s Send) bool { return !consent.Inbox && len(chatsFor(s, consent)) == 0 })
	grouped := Grouped(sends)
	var group []Send
	for _, send := range sends {
		if grouped && send.Kind != MarkOverdue && send.Kind != MarkAgain {
			group = append(group, send)
			continue
		}
		errs = append(errs, d.single(ctx, send, consent, covered))
	}
	if len(group) > 0 {
		errs = append(errs, d.group(ctx, group, consent, covered))
	}
	return errors.Join(errs...)
}

// resource is the ID of the marks that name no thing.
func (d delivery) resource() ThingID { return ThingID{Addon: d.s.Addon, Resource: d.s.Resource} }

// prune bounds the marks that no stored thing accounts for. It keeps the newest
// summary mark, which says what the summary notice lists, the marks of as many
// grouped notices as an inbox keeps, and one mark for as many things that are
// gone, to find their notices.
func (r *Runner) prune(ctx context.Context, marks []Mark, things []Thing) error {
	stored := map[ThingID]bool{}
	for _, t := range things {
		stored[t.ThingID] = true
	}
	grouped := map[time.Time]bool{}
	for _, m := range marks {
		if m.Kind == MarkGroup {
			grouped[m.Due] = true
		}
	}
	newest := slices.SortedFunc(slices.Values(marks), func(a, b Mark) int { return b.Due.Compare(a.Due) })
	var stale []string
	summaries, groups := 0, 0
	gone := map[ThingID]bool{}
	for _, m := range newest {
		keep := true
		switch {
		case m.Kind == MarkSummary:
			summaries++
			keep = summaries == 1
		case m.Kind == MarkGroup:
			groups++
			keep = groups <= notify.MaxPerOrigin
		case !stored[m.ThingID]:
			// A thing told only in a group has no notice of its own.
			keep = !grouped[m.Due] && !gone[m.ThingID] && len(gone) < notify.MaxPerOrigin
			if keep {
				gone[m.ThingID] = true
			}
		}
		if !keep {
			stale = append(stale, m.Token)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	return r.Store.DeleteMarks(ctx, stale...)
}

// claim adds the mark of this person. Only the caller that wins may deliver.
func (d delivery) claim(ctx context.Context, m Mark, token string) (bool, error) {
	if token == "" {
		token = newToken()
	}
	m.Token, m.User = token, d.s.User
	return d.r.Store.Claim(ctx, m)
}

func newToken() string { return rand.Text()[:tokenLength] }

// chatsFor are the chats that a reminder may go to at all: what has passed is
// told in the inbox only, and so is a change to overdue.
func chatsFor(send Send, consent Consent) []string {
	if send.Missed || send.Kind == MarkOverdue {
		return nil
	}
	return consent.Chats
}

// told reports whether the summary already tells this reminder in the chat.
func told(send Send, chat string, covered []string) bool {
	return send.Quiet && slices.Contains(covered, chat)
}

func (d delivery) mark(send Send) Mark {
	return Mark{ThingID: send.Thing.ThingID, Kind: send.Kind, Due: send.Due}
}

func (d delivery) single(ctx context.Context, send Send, consent Consent, covered []string) error {
	chats := chatsFor(send, consent)
	token := newToken()
	if won, err := d.claim(ctx, d.mark(send), token); err != nil || !won {
		return err
	}
	var errs []error
	if consent.Inbox {
		title, body := d.words.notice(send)
		// An overdue update changes the notice that is there; a thing that
		// has none, such as one of a group, gets none now.
		mode := notify.ModeKeyedRenew
		if send.Kind == MarkOverdue {
			mode = notify.ModeKeyedEdit
		}
		errs = append(errs, d.post(ctx, d.thingRow(send.Thing.ThingID), title, body, d.link(send.Thing.Link), mode))
	}
	text := d.words.message(d.name, send)
	actions := []contract.MessageAction{
		{ID: ActionID(token, "1h"), Label: d.words.v.T("thing.in_1h")},
		{ID: ActionID(token, "ok"), Label: d.words.v.T("reminder.ok")},
	}
	var got []string
	for _, chat := range chats {
		if told(send, chat, covered) {
			continue
		}
		if err := d.r.Host.Send(ctx, chat, text, actions, "thing.hint"); err != nil {
			errs = append(errs, err)
			continue
		}
		got = append(got, chat)
	}
	if len(got) > 0 {
		errs = append(errs, d.r.Store.SetTold(ctx, token, got, d.r.now()))
	}
	return errors.Join(errs...)
}

// group tells many reminders as one notice and one message, with no buttons.
func (d delivery) group(ctx context.Context, sends []Send, consent Consent, covered []string) error {
	var claimed []Send
	var due time.Time
	var errs []error
	for _, send := range sends {
		won, err := d.claim(ctx, d.mark(send), "")
		if err != nil {
			// What was claimed before is still told.
			errs = append(errs, err)
			break
		}
		if won {
			claimed = append(claimed, send)
			if send.Due.After(due) {
				due = send.Due
			}
		}
	}
	if len(claimed) == 0 {
		return errors.Join(errs...)
	}
	if consent.Inbox {
		// Without the mark the notice could not be withdrawn.
		if _, err := d.claim(ctx, Mark{ThingID: d.resource(), Kind: MarkGroup, Due: due}, ""); err != nil {
			errs = append(errs, err)
		} else {
			title, body := d.words.groupNotice(claimed)
			errs = append(errs, d.post(ctx, d.groupRow(due), title, body, d.page, notify.ModeKeyedRenew))
		}
	}
	for _, chat := range consent.Chats {
		said := slices.DeleteFunc(slices.Clone(claimed), func(s Send) bool { return s.Missed || told(s, chat, covered) })
		if len(said) > 0 {
			errs = append(errs, d.r.Host.Send(ctx, chat, d.words.groupMessage(d.name, said), nil, ""))
		}
	}
	return errors.Join(errs...)
}

// summary sends the morning list and returns the chats that got it.
func (d delivery) summary(ctx context.Context, sum *Summary, consent Consent) ([]string, error) {
	var errs []error
	if consent.Inbox {
		title, body := d.words.summaryNotice(sum)
		errs = append(errs, d.post(ctx, d.summaryRow(), title, body, d.page, notify.ModeKeyedRenew))
	}
	text := d.words.summaryMessage(d.name, sum)
	var reached []string
	for _, chat := range consent.Chats {
		if err := d.r.Host.Send(ctx, chat, text, nil, ""); err != nil {
			errs = append(errs, err)
			continue
		}
		reached = append(reached, chat)
	}
	return reached, errors.Join(errs...)
}

// postedSummary is the time of the newest summary, zero for none.
func postedSummary(marks []Mark) (due time.Time) {
	for _, m := range marks {
		if m.Kind == MarkSummary && m.Due.After(due) {
			due = m.Due
		}
	}
	return due
}

// refreshSummary keeps the posted summary notice true, quietly: a thing it
// lists may be gone, moved or no longer for this person. A day with nothing
// removes it. A plan with no summary does not say so by itself: it may also be
// not due or already sent.
func (d delivery) refreshSummary(ctx context.Context, things []Thing, posted time.Time, consent Consent) error {
	local := resourceZone(d.s, things)
	empty := func(s *Summary) bool { return len(s.Today)+len(s.Overdue) == 0 }
	if due, ok := summaryDue(d.r.now(), d.s, local); ok {
		if today, _ := summarize(due, d.s, things, local); empty(today) {
			return d.remove(ctx, d.summaryRow())
		}
	}
	if posted.IsZero() {
		return nil
	}
	sum, _ := summarize(posted, d.s, things, local)
	switch {
	case empty(sum):
		return d.remove(ctx, d.summaryRow())
	case !consent.Inbox:
		return nil
	}
	title, body := d.words.summaryNotice(sum)
	return d.post(ctx, d.summaryRow(), title, body, d.page, notify.ModeKeyedEdit)
}

func (d delivery) post(ctx context.Context, key, title, body, link string, mode notify.UpsertMode) error {
	_, _, err := d.r.Inbox.Upsert(ctx, notify.Notification{Principal: d.s.User, Key: key,
		Origin: d.s.Addon, Source: notify.SourceAddon, Kind: notify.KindNeedsAttention, Status: notify.StatusOK,
		Title: title, Body: body, Link: link,
		Code: "addon.notice", Params: map[string]any{"addon": d.s.Addon, "name": d.name}}, mode)
	return err
}

func (d delivery) remove(ctx context.Context, key string) error {
	return d.r.removeRow(ctx, d.s.User, key)
}

func (r *Runner) removeRow(ctx context.Context, user, key string) error {
	_, _, err := r.Inbox.Upsert(ctx, notify.Notification{Principal: user, Key: key}, notify.ModeRemove)
	return err
}

// rowKey is the key of an inbox row. The parts are told apart by their number
// and by the third one, which is empty for a row that is not of a thing.
func rowKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "reminder:" + hex.EncodeToString(sum[:])[:48]
}

func thingRow(id ThingID, user string) string { return rowKey(id.Addon, id.Resource, id.Key, user) }
func summaryRow(addon, resource, user string) string {
	return rowKey(addon, resource, "", user)
}
func groupRow(addon, resource, user string, due time.Time) string {
	return rowKey(addon, resource, "", user, stamp(due).Format(time.RFC3339Nano))
}
func testRow(addon, resource, user string) string {
	return rowKey(addon, resource, "", user, "test")
}

func (d delivery) thingRow(id ThingID) string { return thingRow(id, d.s.User) }
func (d delivery) summaryRow() string         { return summaryRow(d.s.Addon, d.s.Resource, d.s.User) }
func (d delivery) groupRow(due time.Time) string {
	return groupRow(d.s.Addon, d.s.Resource, d.s.User, due)
}

// Withdraw removes the notices that these marks stand for. It changes no
// record, so it may be called again with the same marks.
func (r *Runner) Withdraw(ctx context.Context, marks []Mark) error {
	rows := map[[2]string]bool{}
	for _, m := range marks {
		switch m.Kind {
		case MarkSummary:
			rows[[2]string{m.User, summaryRow(m.Addon, m.Resource, m.User)}] = true
		case MarkGroup:
			rows[[2]string{m.User, groupRow(m.Addon, m.Resource, m.User, m.Due)}] = true
		default:
			rows[[2]string{m.User, thingRow(m.ThingID, m.User)}] = true
		}
	}
	var errs []error
	for row := range rows {
		errs = append(errs, r.removeRow(ctx, row[0], row[1]))
	}
	return errors.Join(errs...)
}

// WithdrawPerson removes every notice of a person about a resource. It changes
// no record and needs only the Store and the Inbox.
func (r *Runner) WithdrawPerson(ctx context.Context, s Setting) error {
	marks, err := r.Store.Marks(ctx, s.User, s.Addon, s.Resource)
	if err != nil {
		return err
	}
	return errors.Join(r.Withdraw(ctx, marks),
		r.removeRow(ctx, s.User, summaryRow(s.Addon, s.Resource, s.User)),
		r.removeRow(ctx, s.User, testRow(s.Addon, s.Resource, s.User)))
}

// TestsPerHour is how many test messages a person may ask for in an hour.
const TestsPerHour = 5

// TestResult is the answer to a person who asked for a test message.
type TestResult struct {
	Inbox bool
	Chats int
	// NotSaved means the person has no saved setting for the resource, so
	// nothing was sent: only a saved setting has its access checked later.
	NotSaved bool
	// RetryAfter is set when the person asked too often; nothing was sent.
	RetryAfter time.Duration
}

// TestFor sends the test message that a person asked for. The count is kept in
// this process: only the add-on owner sends, so every request passes here, and
// a restart starts the hour again.
func (r *Runner) TestFor(ctx context.Context, user, addon, resource string) (TestResult, error) {
	s, ok, err := r.Store.Setting(ctx, user, addon, resource)
	if err != nil || !ok || !s.Saved {
		return TestResult{NotSaved: err == nil}, err
	}
	if wait := r.countTest(user); wait > 0 {
		return TestResult{RetryAfter: wait}, nil
	}
	inbox, chats, err := r.Test(ctx, s)
	// Turned off while the message went out: take it back.
	if now, ok, e := r.Store.Setting(ctx, user, addon, resource); e == nil && (!ok || !now.Saved) {
		err = errors.Join(err, r.removeRow(ctx, user, testRow(addon, resource, user)))
	}
	if err != nil && (inbox || chats > 0) {
		xlog.Warn("add-on reminders: part of a test was not sent", "addon", addon, "error", err)
		err = nil
	}
	return TestResult{Inbox: inbox, Chats: chats}, err
}

// countTest counts one test of the person, or says how long to wait.
func (r *Runner) countTest(user string) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	recent := slices.DeleteFunc(r.tested[user], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(recent) >= TestsPerHour {
		r.tested[user] = recent
		return time.Hour - now.Sub(recent[0])
	}
	if r.tested == nil {
		r.tested = map[string][]time.Time{}
	}
	r.tested[user] = append(recent, now)
	return 0
}

// Test sends a message that shows the person where reminders arrive. It
// reports whether the inbox got it and how many chats did.
func (r *Runner) Test(ctx context.Context, s Setting) (inbox bool, chats int, err error) {
	access, err := r.Host.Access(ctx, s.User, s.Addon, s.Resource)
	if err != nil || access != AccessOK {
		return false, 0, err
	}
	consent, err := r.Host.Consent(ctx, s.User, s.Addon, PurposeReminders)
	if err != nil || consent.none() {
		return false, 0, err
	}
	d, ok, err := r.delivery(ctx, s, nil)
	if err != nil || !ok {
		return false, 0, err
	}
	title, body := d.words.v.T("thing.test"), d.words.v.T("thing.test_body", "resource", d.words.resource)
	var errs []error
	if consent.Inbox {
		err := d.post(ctx, testRow(s.Addon, s.Resource, s.User), title, body, d.page, notify.ModeKeyedRenew)
		inbox = err == nil
		errs = append(errs, err)
	}
	text := lines(d.words.header(d.name), title, body)
	for _, chat := range consent.Chats {
		if err := r.Host.Send(ctx, chat, text, nil, ""); err != nil {
			errs = append(errs, err)
			continue
		}
		chats++
	}
	return inbox, chats, errors.Join(errs...)
}
