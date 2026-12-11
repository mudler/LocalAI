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

// PassHost is a Host that can answer for one pass: what ForPass returns may
// remember what it read, and is dropped at the end of the pass.
type PassHost interface {
	Host
	ForPass() Host
}

// Inbox is the inbox of the host. A notice is read before a quiet rewrite, so
// that it is written only when it changes.
type Inbox interface {
	hostops.Inbox
	List(ctx context.Context, principal string, unreadOnly bool, limit int) ([]notify.Notification, error)
}

// Runner sends the reminders that are due. One process of a deployment runs
// it. It keeps the count of the test messages (see TestFor), the sends that
// have not returned (see send) and the time of its last sweep (see Pass), and
// nothing else.
type Runner struct {
	Store Store
	Host  Host
	Inbox Inbox
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// SendTimeout bounds one send to a chat; zero is 15 seconds.
	SendTimeout time.Duration
	// Tick is the time between two passes; zero is 30 seconds.
	Tick time.Duration

	mu     sync.Mutex
	tested map[string][]time.Time // by person
	stuck  map[string]int         // sends past their bound, by binding
	swept  time.Time
}

const (
	defaultTick        = 30 * time.Second
	defaultSendTimeout = 15 * time.Second
	tokenLength        = 20
	// sweepEvery is the time between two looks at every resource.
	sweepEvery = 10 * time.Minute
)

var errNoAnswer = errors.New("the connection did not answer in time")

// send is Host.Send with a bound, so that one chat holds up nobody else. A
// call that goes on past the end of its context is left behind, and its
// connection is refused until it returns, so such calls do not pile up.
func (r *Runner) send(ctx context.Context, binding, text string, actions []contract.MessageAction, hintKey string) error {
	r.mu.Lock()
	stuck := r.stuck[binding] > 0
	r.mu.Unlock()
	if stuck {
		return errNoAnswer
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(r.SendTimeout, defaultSendTimeout))
	done := make(chan error, 1)
	go func() {
		defer cancel()
		done <- r.Host.Send(ctx, binding, text, actions, hintKey)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	// The call may have returned and ended the context itself.
	select {
	case err := <-done:
		return err
	default:
	}
	r.mu.Lock()
	if r.stuck == nil {
		r.stuck = map[string]int{}
	}
	r.stuck[binding]++
	r.mu.Unlock()
	go func() {
		<-done
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.stuck[binding]--; r.stuck[binding] == 0 {
			delete(r.stuck, binding)
		}
	}()
	return errNoAnswer
}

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

// pass is what one pass read once and uses for all.
type pass struct {
	host     Host
	settings []Setting
	marks    map[personKey][]Mark
	things   map[ResourceRef][]Thing // see resourceThings
}

type personKey struct{ user, addon, resource string }

func (r *Runner) newPass(ctx context.Context) (*pass, error) {
	p := &pass{host: r.Host, marks: map[personKey][]Mark{}, things: map[ResourceRef][]Thing{}}
	if h, ok := r.Host.(PassHost); ok {
		p.host = h.ForPass()
	}
	// Settings first: a person who saves in between has no mark yet.
	var err error
	if p.settings, err = r.Store.Settings(ctx); err != nil {
		return nil, err
	}
	marks, err := r.Store.AllMarks(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range marks {
		k := personKey{m.User, m.Addon, m.Resource}
		p.marks[k] = append(p.marks[k], m)
	}
	return p, nil
}

// resourceThings reads the things of a resource once in a pass. They may be
// old by the time they are used, so they only tell whether there is anything to
// do; the caller must not change the list.
func (r *Runner) resourceThings(ctx context.Context, p *pass, ref ResourceRef) ([]Thing, error) {
	if things, ok := p.things[ref]; ok {
		return things, nil
	}
	things, err := r.Store.Things(ctx, ref.Addon, ref.Resource)
	if err != nil {
		return nil, err
	}
	p.things[ref] = things
	return things, nil
}

// Pass removes what belongs to nothing any more and sends what is due for every
// saved setting. Its cost follows the settings and marks. A resource that has
// only things is looked at by a sweep, every sweepEvery, which also drops the
// things that are past keeping. A person who fails does not stop the others.
func (r *Runner) Pass(ctx context.Context) error {
	p, err := r.newPass(ctx)
	if err != nil {
		return err
	}
	now := r.now()
	r.mu.Lock()
	sweep := r.swept.IsZero() || now.Sub(r.swept).Abs() >= sweepEvery
	r.mu.Unlock()
	// A sweep looks at every resource that has a record.
	var all []ResourceRef
	var listErr error
	if sweep {
		all, listErr = r.Store.Resources(ctx)
	}
	// What could not be removed now must not stop the reminders of others.
	removed, cleanupErr := r.cleanup(ctx, p, all)
	cleanupErr = errors.Join(listErr, cleanupErr)
	if cleanupErr != nil && ctx.Err() == nil {
		xlog.Warn("add-on reminders: old records not removed", "error", cleanupErr)
	}
	for _, s := range p.settings {
		if !s.Saved || removed[ResourceRef{s.Addon, s.Resource}] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.person(ctx, p, s); err != nil {
			xlog.Warn("add-on reminders not handled", "addon", s.Addon, "resource", s.Resource, "error", err)
		}
	}
	if !sweep {
		return nil
	}
	if err := r.expire(ctx, all); err != nil {
		return err
	}
	// A sweep that could not finish is made again at the next pass.
	if cleanupErr == nil {
		r.mu.Lock()
		r.swept = now
		r.mu.Unlock()
	}
	return nil
}

// cleanup removes the records of resources that are gone and of add-ons that
// no longer declare a reminder source, notices first, and returns the
// resources it removed. It looks at those with a setting or a mark, and at
// swept.
func (r *Runner) cleanup(ctx context.Context, p *pass, swept []ResourceRef) (map[ResourceRef]bool, error) {
	var resources []ResourceRef
	seen := map[ResourceRef]bool{}
	add := func(ref ResourceRef) {
		if !seen[ref] {
			seen[ref] = true
			resources = append(resources, ref)
		}
	}
	settings := map[ResourceRef][]Setting{}
	saved := map[personKey]bool{}
	for _, s := range p.settings {
		ref := ResourceRef{s.Addon, s.Resource}
		add(ref)
		settings[ref] = append(settings[ref], s)
		if s.Saved {
			saved[personKey{s.User, s.Addon, s.Resource}] = true
		}
	}
	// stray marks a resource with marks of a person who has no saved setting.
	stray := map[ResourceRef]bool{}
	for k := range p.marks {
		ref := ResourceRef{k.addon, k.resource}
		add(ref)
		stray[ref] = stray[ref] || !saved[k]
	}
	for _, ref := range swept {
		add(ref)
	}
	var errs []error
	silent := map[string]bool{}
	asked := map[string]bool{}
	for _, ref := range resources {
		if asked[ref.Addon] {
			continue
		}
		asked[ref.Addon] = true
		reminds, err := p.host.Reminds(ctx, ref.Addon)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		silent[ref.Addon] = !reminds
	}
	// An add-on keeps its records until every notice of it is withdrawn.
	failed := map[string]bool{}
	removed := map[ResourceRef]bool{}
	for _, ref := range resources {
		if !silent[ref.Addon] {
			gone, err := p.host.ResourceGone(ctx, ref.Addon, ref.Resource)
			if err != nil || !gone {
				errs = append(errs, err)
				// Strays are few: they are read again before they go.
				if stray[ref] {
					errs = append(errs, r.turnedOff(ctx, ref))
					continue
				}
				for _, s := range settings[ref] {
					if !s.Saved {
						errs = append(errs, r.removeRow(ctx, s.User, testRow(s.Addon, s.Resource, s.User)))
					}
				}
				continue
			}
		}
		if err := r.forget(ctx, ref); err != nil {
			errs = append(errs, err)
			failed[ref.Addon] = true
			continue
		}
		removed[ref] = true
	}
	for addon, drop := range silent {
		if drop && !failed[addon] {
			errs = append(errs, r.Store.DeleteAddon(ctx, addon))
		}
	}
	return removed, errors.Join(errs...)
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

func (r *Runner) expire(ctx context.Context, resources []ResourceRef) error {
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

// own keeps, of the things of a resource, those that are for this person. It
// changes the list.
func (r *Runner) own(s Setting, things []Thing) []Thing {
	if r.Host.EveryoneIsOwner() {
		return things
	}
	return slices.DeleteFunc(things, func(t Thing) bool { return !slices.Contains(t.Recipients, s.User) })
}

// idle reports whether there is nothing to send, rewrite or prune.
func (r *Runner) idle(s Setting, things []Thing, marks []Mark) bool {
	if s.Summary || !postedSummary(marks).IsZero() || len(staleMarks(marks, things)) > 0 {
		return false
	}
	sends, summary := Plan(r.now(), s, things, marks)
	return len(sends) == 0 && summary == nil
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
	read  bool   // see readName
}

// delivery is false when the add-on has no record, so nothing can be sent.
func (r *Runner) delivery(ctx context.Context, host Host, s Setting, things []Thing) (delivery, bool, error) {
	facts, ok, err := host.Facts(ctx, s.Addon)
	if err != nil || !ok {
		return delivery{}, false, err
	}
	d := delivery{r: r, s: s, name: cmp.Or(facts.Name, s.Addon), pages: facts.Pages,
		words: newWords(s, s.ResourceName, things, r.now())}
	if len(facts.Pages) > 0 {
		d.page = d.link(facts.Pages[0])
	}
	return d, true, nil
}

// readName asks the add-on once for the name of the resource as it is now.
// That is a call into the add-on, so it comes only before a text is written;
// until then, and when it fails, the words have the saved name.
func (d *delivery) readName(ctx context.Context) {
	if d.read {
		return
	}
	d.read = true
	if name, err := d.r.Host.ResourceName(ctx, d.s.User, d.s.Addon, d.s.Resource); err == nil && name != "" {
		d.words.resource = name
	}
}

func (d delivery) link(route string) string {
	link, err := hostops.InboxLink(d.s.Addon, route, d.pages)
	if err != nil {
		return ""
	}
	return link
}

func (r *Runner) person(ctx context.Context, p *pass, s Setting) error {
	// Nothing of a thing is read for a person who may not see it.
	access, err := p.host.Access(ctx, s.User, s.Addon, s.Resource)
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
	all, err := r.resourceThings(ctx, p, ResourceRef{s.Addon, s.Resource})
	if err != nil {
		return err
	}
	if r.idle(s, r.own(s, slices.Clone(all)), p.marks[personKey{s.User, s.Addon, s.Resource}]) {
		return nil
	}
	// There is something to do, so it is decided on what is stored now.
	things, err := r.Store.Things(ctx, s.Addon, s.Resource)
	if err != nil {
		return err
	}
	things = r.own(s, things)
	marks, err := r.Store.Marks(ctx, s.User, s.Addon, s.Resource)
	if err != nil {
		return err
	}
	if stale := staleMarks(marks, things); len(stale) > 0 {
		if err := r.Store.DeleteMarks(ctx, stale...); err != nil {
			return err
		}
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
	d, ok, err := r.delivery(ctx, p.host, s, things)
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

// staleMarks bounds the marks that no stored thing accounts for: it returns the
// tokens of those that go. It keeps the newest
// summary mark, which says what the summary notice lists, the marks of as many
// grouped notices as an inbox keeps, and one mark for as many things that are
// gone, to find their notices.
func staleMarks(marks []Mark, things []Thing) []string {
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
	return stale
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

func (d *delivery) single(ctx context.Context, send Send, consent Consent, covered []string) error {
	chats := chatsFor(send, consent)
	token := newToken()
	if won, err := d.claim(ctx, d.mark(send), token); err != nil || !won {
		return err
	}
	d.readName(ctx)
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
		if err := d.r.send(ctx, chat, text, actions, "thing.hint"); err != nil {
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
func (d *delivery) group(ctx context.Context, sends []Send, consent Consent, covered []string) error {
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
	d.readName(ctx)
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
			errs = append(errs, d.r.send(ctx, chat, d.words.groupMessage(d.name, said), nil, ""))
		}
	}
	return errors.Join(errs...)
}

// summary sends the morning list and returns the chats that got it.
func (d *delivery) summary(ctx context.Context, sum *Summary, consent Consent) ([]string, error) {
	d.readName(ctx)
	var errs []error
	if consent.Inbox {
		title, body := d.words.summaryNotice(sum)
		errs = append(errs, d.post(ctx, d.summaryRow(), title, body, d.page, notify.ModeKeyedRenew))
	}
	text := d.words.summaryMessage(d.name, sum)
	var reached []string
	for _, chat := range consent.Chats {
		if err := d.r.send(ctx, chat, text, nil, ""); err != nil {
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
func (d *delivery) refreshSummary(ctx context.Context, things []Thing, posted time.Time, consent Consent) error {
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
	_, body := d.words.summaryNotice(sum)
	if stale, err := d.stale(ctx, d.summaryRow(), d.words.v.T("thing.today"), body); err != nil || !stale {
		return err
	}
	d.readName(ctx)
	title, body := d.words.summaryNotice(sum)
	return d.post(ctx, d.summaryRow(), title, body, d.page, notify.ModeKeyedEdit)
}

// stale reports whether the person has a notice at key that no longer says
// body under a title that starts with head. The name of the resource alone does
// not make it stale: to learn it takes a call into the add-on.
func (d delivery) stale(ctx context.Context, key, head, body string) (bool, error) {
	rows, err := d.r.Inbox.List(ctx, d.s.User, false, 0)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(rows, func(n notify.Notification) bool { return n.Key == key })
	body = notify.Clean(notify.Notification{Body: body}).Body
	return i >= 0 && (rows[i].Body != body || !strings.HasPrefix(rows[i].Title, head)), nil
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
	d, ok, err := r.delivery(ctx, r.Host, s, nil)
	if err != nil || !ok {
		return false, 0, err
	}
	d.readName(ctx)
	title, body := d.words.v.T("thing.test"), d.words.v.T("thing.test_body", "resource", d.words.resource)
	var errs []error
	if consent.Inbox {
		err := d.post(ctx, testRow(s.Addon, s.Resource, s.User), title, body, d.page, notify.ModeKeyedRenew)
		inbox = err == nil
		errs = append(errs, err)
	}
	text := lines(d.words.header(d.name), title, body)
	for _, chat := range consent.Chats {
		if err := r.send(ctx, chat, text, nil, ""); err != nil {
			errs = append(errs, err)
			continue
		}
		chats++
	}
	return inbox, chats, errors.Join(errs...)
}
